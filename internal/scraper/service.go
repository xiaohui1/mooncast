package scraper

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/httpx"
	"mooncast/internal/scraper/fnos"
	"mooncast/internal/scraper/rules"
	"mooncast/internal/scraper/tmdb"
)

type ScrapedMetadata struct {
	SourceID      string  `json:"source_id,omitempty"`
	SeasonCount   int     `json:"season_count,omitempty"`
	TMDBID        int     `json:"tmdb_id"`
	DoubanID      string  `json:"douban_id,omitempty"`
	Source        string  `json:"source,omitempty"`
	MediaType     string  `json:"media_type"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"original_title"`
	Year          string  `json:"year"`
	Overview      string  `json:"overview"`
	PosterPath    string  `json:"poster_path"`
	BackdropPath  string  `json:"backdrop_path"`
	Cast          string  `json:"cast,omitempty"`
	Director      string  `json:"director,omitempty"`
	Rating        float64 `json:"rating"`
	Genres        string  `json:"genres"`
}

type TMDBSearchHit struct {
	DoubanID      string  `json:"douban_id,omitempty"`
	Source        string  `json:"source,omitempty"`
	TMDBID        int     `json:"tmdb_id"`
	MediaType     string  `json:"media_type"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"original_title"`
	Year          string  `json:"year"`
	Overview      string  `json:"overview"`
	PosterURL     string  `json:"poster_url"`
	Rating        float64 `json:"rating"`
}

type Service struct {
	health              sourceHealth
	posterUse           sync.RWMutex
	fn                  *fnos.Client
	candidates          candidateCache
	db                  *database.DB
	dataDir             string
	log                 *slog.Logger
	posterHTTP          *http.Client
	quickPosterCooldown sync.Map
}

type quickPosterCooldownEntry struct {
	poster    string
	expiresAt time.Time
}

func NewService(db *database.DB, dataDir string, log *slog.Logger) *Service {
	postersDir := filepath.Join(dataDir, "posters")
	_ = os.MkdirAll(postersDir, 0o700)
	if removed := httpx.PurgeInvalidPosterFiles(postersDir); removed > 0 && log != nil {
		log.Info("scraper startup purged invalid poster files", "count", removed)
	}
	return &Service{
		fn:         fnos.New(),
		db:         db,
		dataDir:    dataDir,
		log:        log,
		posterHTTP: httpx.NewBrowserTLSClient(httpx.ClientOptions{Timeout: 10 * time.Second}),
	}
}

func (s *Service) scraperSettings(ctx context.Context) (settings map[string]string, lang string, digest string) {
	if s != nil && s.db != nil {
		settings, _ = s.db.GetAllSettings(ctx)
	}
	if settings == nil {
		settings = map[string]string{}
	}
	if s != nil && s.fn != nil {
		s.fn.Configure(fnos.Config{
			LocalURL: settings["fnos_media_url"],
			Cookie:   settings["fnos_cookie"],
			CloudURL: settings["fnos_cloud_url"],
		})
	}
	lang = strings.TrimSpace(settings["tmdb_language"])
	if lang == "" {
		lang = "zh-CN"
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		settings["scraper_source_order"],
		settings["fnos_media_url"],
		settings["fnos_cookie"],
		settings["fnos_cloud_url"],
		settings["tmdb_api_key"],
		settings["tmdb_api_host"],
		settings["tmdb_image_host"],
		lang,
		settings["tmdb_proxy_url"],
	}, "\x00")))
	digest = hex.EncodeToString(sum[:8])
	return settings, lang, digest
}

// InvalidateCaches clears cached source health, candidate details, and poster cooldowns
// whenever scraper configuration changes or an admin requests a fresh probe.
func (s *Service) InvalidateCaches() {
	if s == nil {
		return
	}
	s.health.mu.Lock()
	s.health.expires = time.Time{}
	s.health.mu.Unlock()

	s.candidates.mu.Lock()
	s.candidates.entries = nil
	s.candidates.mu.Unlock()

	s.quickPosterCooldown.Range(func(k, _ any) bool {
		s.quickPosterCooldown.Delete(k)
		return true
	})

	if s.fn != nil {
		s.fn.InvalidateCache()
	}
}

func (s *Service) FnosOAuthURL(ctx context.Context, reqScheme, reqHost string) *fnos.OAuthInfo {
	_, _, _ = s.scraperSettings(ctx)
	return s.fn.OAuthURL(ctx, reqScheme, reqHost)
}

func (s *Service) ValidateFnosCookie(ctx context.Context, rawToken string) (string, error) {
	_, _, _ = s.scraperSettings(ctx)
	return s.fn.ValidateCookie(ctx, rawToken)
}

func (s *Service) logScraperError(stage, source, target string, err error) {
	if s == nil || s.log == nil || err == nil {
		return
	}
	s.log.Warn("元数据刮削请求失败",
		"module", "元数据刮削",
		"stage", stage,
		"source", source,
		"target", target,
		"err", err.Error(),
	)
}

// LookupOverviewFallback 按片名 + 年份从 TMDB 补全简介（先 zh-CN 再 en-US），不下载海报。
func (s *Service) LookupOverviewFallback(ctx context.Context, title, yearStr, mediaType string) (overview, genres string, rating float64, backdropPath string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", "", 0, ""
	}
	settings, _ := s.db.GetAllSettings(ctx)
	apiKey := strings.TrimSpace(settings["tmdb_api_key"])
	if apiKey == "" {
		return "", "", 0, ""
	}
	if mediaType != "tv" && mediaType != "movie" {
		mediaType = "movie"
	}
	var yearPtr *int
	if y, err := strconv.Atoi(strings.TrimSpace(yearStr)); err == nil && y > 0 {
		yearPtr = &y
	}
	proxyURL := strings.TrimSpace(settings["tmdb_proxy_url"])
	apiHost := strings.TrimSpace(settings["tmdb_api_host"])
	imgHost := strings.TrimSpace(settings["tmdb_image_host"])
	for _, lang := range []string{"zh-CN", "en-US"} {
		c := tmdb.NewClient(tmdb.Options{
			APIKey:        apiKey,
			Language:      lang,
			ProxyURL:      proxyURL,
			APIBaseHost:   apiHost,
			ImageBaseHost: imgHost,
			Timeout:       8 * time.Second,
			MaxRetries:    0,
		})
		raws, err := c.Search(ctx, title, yearPtr, mediaType)
		if err != nil || len(raws) == 0 {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raws[0], &m) != nil {
			continue
		}
		hit := decodeHit(m, mediaType)
		if hit.TMDBID <= 0 {
			continue
		}
		if strings.TrimSpace(hit.Overview) != "" {
			return strings.TrimSpace(hit.Overview), "", hit.Rating, ""
		}
		detailRaw, err := c.Lookup(ctx, strconv.Itoa(hit.TMDBID), mediaType)
		if err != nil || len(detailRaw) == 0 {
			continue
		}
		meta := decodeDetail(detailRaw, mediaType)
		if meta != nil && strings.TrimSpace(meta.Overview) != "" {
			return strings.TrimSpace(meta.Overview), meta.Genres, meta.Rating, ""
		}
	}
	return "", "", 0, ""
}

func (s *Service) newClient(ctx context.Context) (*tmdb.Client, string) {
	settings, _ := s.db.GetAllSettings(ctx)
	return tmdbClient(settings)
}

func tmdbClient(settings map[string]string) (*tmdb.Client, string) {
	apiKey := strings.TrimSpace(settings["tmdb_api_key"])
	apiHost := strings.TrimSpace(settings["tmdb_api_host"])
	imgHost := strings.TrimSpace(settings["tmdb_image_host"])
	lang := strings.TrimSpace(settings["tmdb_language"])
	if lang == "" {
		lang = "zh-CN"
	}
	proxyURL := strings.TrimSpace(settings["tmdb_proxy_url"])
	c := tmdb.NewClient(tmdb.Options{
		APIKey:        apiKey,
		Language:      lang,
		ProxyURL:      proxyURL,
		APIBaseHost:   apiHost,
		ImageBaseHost: imgHost,
		Timeout:       5 * time.Second,
		MaxRetries:    0,
	})
	return c, apiKey
}

func ParseEpisodeNumbers(filename string) (season, episode int) {
	p := rules.NormalizeParsedMedia(rules.ParseFilenameStrict(filename))
	season = 1
	if p.Season != nil && *p.Season > 0 {
		season = *p.Season
	}
	if p.Episode != nil && *p.Episode > 0 {
		episode = *p.Episode
	}
	return season, episode
}

var (
	reCleanupHint       = regexp.MustCompile(`(?i)\b(2160p|1080p|720p|4k|hdr|dv|dolby|web-dl|webrip|bluray|remux|x265|x264|h265|h264|aac|ddp|atmos|hevc|hq|ddp5\.1)\b.*`)
	rePrefixNoise       = regexp.MustCompile(`(?i)(?:更新至|更至|全)\s*\d+\s*(?:[集话話期季部]|$|[^0-9A-Za-z])|杜比视界|高码率|高码|超清|国语中字|中字|内封中字|连载|完结`)
	reBracketNoise      = regexp.MustCompile(`[【\[][^】\]]*(?:更新|更至|4K|1080|HDR|DV|高码|超清|国语|中字|剧情|古装|动作|悬疑|喜剧|爱情|豆瓣|评分)[^】\]]*[】\]]`)
	reDoubanScoreNoise  = regexp.MustCompile(`豆瓣评分\s*[：:]\s*[\d.]+\s*分?`)
	reQualityEditionZH  = regexp.MustCompile(`蓝光珍藏版?|全\s*(?:\d+(?:\s*[-~～至到]\s*\d+)?|[一二三四五六七八九十百]+(?:\s*[-~～至到]\s*[一二三四五六七八九十百]+)?)\s*部`)
	reSeasonCountNoise  = regexp.MustCompile(`(^|[^0-9A-Za-z第全\-~～至到])((?:(?:第|全)\s*(?:\d+(?:\s*[-~～至到]\s*\d+)?|[一二三四五六七八九十百]+(?:\s*[-~～至到]\s*[一二三四五六七八九十百]+)?)|(?:\d+(?:\s*[-~～至到]\s*\d+)?))\s*季)($|[^度])`)
	reSizeSuffixNoise   = regexp.MustCompile(`(?i)(^|[^0-9A-Za-z])(\d+(?:\.\d+)?(?:\s*[GT]B|G))($|[^0-9A-Za-z])`)
	reLeadingAlphaIndex = regexp.MustCompile(`^[A-Z]\s+([\p{Han}])`)
	reEmptyParens       = regexp.MustCompile(`\(\s*\)|（\s*）`)
	reStandaloneYear    = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	reEmojiSymbols      = regexp.MustCompile(`[\p{So}\p{Sk}]+`)
	reYearExtract       = regexp.MustCompile(`(?:19|20)\d{2}`)
)

func isSoftDelimiterByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '.' || c == '_' || c == '-'
}

func stripNoiseTokenWithBoundaries(s string, re *regexp.Regexp, shouldSkip func(token string) bool) string {
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		loc := re.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			b.WriteString(s[pos:])
			break
		}
		tokenStart := pos + loc[4]
		tokenEnd := pos + loc[5]
		token := s[tokenStart:tokenEnd]
		if shouldSkip != nil && shouldSkip(token) {
			b.WriteString(s[pos:tokenEnd])
			pos = tokenEnd
			continue
		}
		prefix := s[pos:tokenStart]
		if len(prefix) > 0 && isSoftDelimiterByte(prefix[len(prefix)-1]) {
			prefix = strings.TrimRight(prefix, " \t._-")
		}
		b.WriteString(prefix)
		b.WriteByte(' ')
		nextPos := tokenEnd
		if nextPos < len(s) && isSoftDelimiterByte(s[nextPos]) {
			nextPos++
		}
		pos = nextPos
	}
	return b.String()
}

func sanitizeTitleHint(raw string) string {
	s := reEmojiSymbols.ReplaceAllString(raw, " ")
	s = reBracketNoise.ReplaceAllString(s, " ")
	s = reDoubanScoreNoise.ReplaceAllString(s, " ")
	s = reQualityEditionZH.ReplaceAllString(s, " ")
	s = stripNoiseTokenWithBoundaries(s, reSeasonCountNoise, nil)
	s = stripNoiseTokenWithBoundaries(s, reSizeSuffixNoise, func(token string) bool {
		return strings.EqualFold(strings.TrimSpace(token), "5G")
	})
	s = rePrefixNoise.ReplaceAllString(s, " ")
	s = reCleanupHint.ReplaceAllString(s, " ")
	s = reStandaloneYear.ReplaceAllString(s, " ")
	s = reEmptyParens.ReplaceAllString(s, " ")
	s = strings.NewReplacer("【", " ", "】", " ", "[", " ", "]", " ", "《", " ", "》", " ").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " ._-()（）")
	s = reLeadingAlphaIndex.ReplaceAllString(s, "$1")
	return strings.Trim(strings.Join(strings.Fields(s), " "), " ._-()（）")
}

func ExtractTitleAndYear(hint string, filenames []string) (string, *int) {
	var fallbackYear *int
	if ym := reYearExtract.FindString(hint); ym != "" {
		if yv, err := strconv.Atoi(ym); err == nil && yv >= 1900 && yv <= 2035 {
			fallbackYear = &yv
		}
	}
	cleanHint := sanitizeTitleHint(hint)
	candidates := []string{cleanHint, hint}
	candidates = append(candidates, filenames...)
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		p := rules.NormalizeParsedMedia(rules.ParseDirName(raw))
		if t := sanitizeTitleHint(p.Title); t != "" {
			y := p.Year
			if y == nil {
				y = fallbackYear
			}
			return t, y
		}
		p2 := rules.NormalizeParsedMedia(rules.ParseFilenameStrict(raw))
		if t := sanitizeTitleHint(p2.Title); t != "" {
			y := p2.Year
			if y == nil {
				y = fallbackYear
			}
			return t, y
		}
	}
	if cleanHint != "" {
		return cleanHint, fallbackYear
	}
	return strings.TrimSpace(hint), fallbackYear
}

func (s *Service) SearchTMDB(ctx context.Context, query, mediaType string) ([]TMDBSearchHit, error) {
	qTrim := strings.TrimSpace(query)
	client, apiKey := s.newClient(ctx)
	if apiKey == "" {
		return s.searchDoubanHits(ctx, qTrim, mediaType), nil
	}
	if _, numErr := strconv.Atoi(qTrim); numErr == nil && qTrim != "" {
		var out []TMDBSearchHit
		tryTypes := []string{"tv", "movie"}
		if mediaType == "movie" || mediaType == "tv" {
			tryTypes = []string{mediaType}
		}
		for _, mt := range tryTypes {
			if raw, lerr := client.Lookup(ctx, qTrim, mt); lerr == nil && len(raw) > 0 {
				var m map[string]any
				if json.Unmarshal(raw, &m) == nil {
					h := decodeHit(m, mt)
					h.Source = "tmdb"
					if h.TMDBID > 0 {
						out = append(out, h)
					}
				}
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	if mediaType == "" {
		mediaType = "auto"
	}
	title, year := ExtractTitleAndYear(query, nil)
	if title == "" {
		title = query
	}
	raws, err := client.Search(ctx, title, year, mediaType)
	if (err != nil || len(raws) == 0) && year != nil {
		raws, err = client.Search(ctx, title, nil, mediaType)
	}
	if err != nil || len(raws) == 0 {
		dHits := s.searchDoubanHits(ctx, qTrim, mediaType)
		if len(dHits) > 0 {
			return dHits, nil
		}
		if err != nil {
			return nil, err
		}
	}
	out := make([]TMDBSearchHit, 0, len(raws))
	for _, r := range raws {
		var m map[string]any
		if json.Unmarshal(r, &m) != nil {
			continue
		}
		mt := mediaType
		if mt == "auto" {
			if _, ok := m["first_air_date"]; ok {
				mt = "tv"
			} else {
				mt = "movie"
			}
		}
		hit := decodeHit(m, mt)
		if hit.TMDBID > 0 {
			out = append(out, hit)
		}
	}
	return out, nil
}

func decodeHit(m map[string]any, mediaType string) TMDBSearchHit {
	id, _ := m["id"].(float64)
	title := strField(m, "title", "name")
	orig := strField(m, "original_title", "original_name")
	date := strField(m, "release_date", "first_air_date")
	year := ""
	if len(date) >= 4 {
		year = date[:4]
	}
	overview, _ := m["overview"].(string)
	rating, _ := m["vote_average"].(float64)
	poster, _ := m["poster_path"].(string)
	posterURL := ""
	if poster != "" {
		posterURL = "https://image.tmdb.org/t/p/w342" + poster
	}
	return TMDBSearchHit{
		TMDBID:        int(id),
		MediaType:     mediaType,
		Title:         title,
		OriginalTitle: orig,
		Year:          year,
		Overview:      overview,
		PosterURL:     posterURL,
		Rating:        rating,
	}
}

func decodeDetail(raw json.RawMessage, mediaType string) *ScrapedMetadata {
	var d struct {
		ID            int     `json:"id"`
		Title         string  `json:"title"`
		Name          string  `json:"name"`
		OriginalTitle string  `json:"original_title"`
		OriginalName  string  `json:"original_name"`
		ReleaseDate   string  `json:"release_date"`
		FirstAirDate  string  `json:"first_air_date"`
		Overview      string  `json:"overview"`
		PosterPath    string  `json:"poster_path"`
		BackdropPath  string  `json:"backdrop_path"`
		VoteAverage   float64 `json:"vote_average"`
		Genres        []struct {
			Name string `json:"name"`
		} `json:"genres"`
		Credits struct {
			Cast []struct {
				Name string `json:"name"`
			} `json:"cast"`
			Crew []struct {
				Name       string `json:"name"`
				Job        string `json:"job"`
				Department string `json:"department"`
			} `json:"crew"`
		} `json:"credits"`
		Seasons int `json:"number_of_seasons"`
	}
	_ = json.Unmarshal(raw, &d)
	title := d.Title
	if title == "" {
		title = d.Name
	}
	orig := d.OriginalTitle
	if orig == "" {
		orig = d.OriginalName
	}
	date := d.ReleaseDate
	if date == "" {
		date = d.FirstAirDate
	}
	year := ""
	if len(date) >= 4 {
		year = date[:4]
	}
	var gs []string
	for _, g := range d.Genres {
		if g.Name != "" {
			gs = append(gs, g.Name)
		}
	}
	var castNames []string
	seenCast := map[string]bool{}
	for _, c := range d.Credits.Cast {
		n := strings.TrimSpace(c.Name)
		if n == "" || seenCast[n] {
			continue
		}
		seenCast[n] = true
		castNames = append(castNames, n)
		if len(castNames) >= 6 {
			break
		}
	}
	var dirNames []string
	seenDir := map[string]bool{}
	for _, cr := range d.Credits.Crew {
		n := strings.TrimSpace(cr.Name)
		if n == "" || seenDir[n] {
			continue
		}
		job := strings.ToLower(strings.TrimSpace(cr.Job))
		dept := strings.ToLower(strings.TrimSpace(cr.Department))
		if job == "director" || dept == "directing" || strings.Contains(cr.Job, "导演") {
			seenDir[n] = true
			dirNames = append(dirNames, n)
			if len(dirNames) >= 3 {
				break
			}
		}
	}
	return &ScrapedMetadata{
		TMDBID:        d.ID,
		MediaType:     mediaType,
		SeasonCount:   d.Seasons,
		Title:         title,
		OriginalTitle: orig,
		Year:          year,
		Overview:      d.Overview,
		PosterPath:    d.PosterPath,
		BackdropPath:  d.BackdropPath,
		Cast:          strings.Join(castNames, " / "),
		Director:      strings.Join(dirNames, " / "),
		Rating:        d.VoteAverage,
		Genres:        strings.Join(gs, " / "),
	}
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (s *Service) downloadURLPoster(ctx context.Context, hc *http.Client, rawURL, prefix string) (string, error) {
	filename := prefix + ".jpg"
	dest := filepath.Join(s.dataDir, "posters", filename)
	if httpx.IsValidImageFile(dest) {
		return filename, nil
	}
	_ = os.Remove(dest)
	_ = os.MkdirAll(filepath.Dir(dest), 0o700)

	candidates := []string{rawURL}
	client := hc
	if u, uerr := url.Parse(strings.TrimSpace(rawURL)); uerr == nil && httpx.IsDoubanPosterHost(u.Hostname()) {
		candidates = httpx.DoubanPosterCandidates(rawURL)
		if s.posterHTTP != nil {
			client = s.posterHTTP
		}
	}
	if client == nil {
		client = s.posterHTTP
	}

	var lastErr error
	for _, candidate := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate, nil)
		if err != nil {
			lastErr = err
			continue
		}
		httpx.ApplyDoubanPosterHeaders(req, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36", "https://movie.douban.com/")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("status %d on %s", resp.StatusCode, candidate)
			continue
		}
		if rerr != nil || len(data) == 0 || len(data) > 4<<20 {
			lastErr = fmt.Errorf("empty poster on %s", candidate)
			continue
		}
		if !httpx.IsValidImageBytes(data) {
			lastErr = fmt.Errorf("non-image response on %s", candidate)
			continue
		}
		if err := httpx.WriteFileAtomic(dest, data, 0o600); err != nil {
			return "", err
		}
		return filename, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("poster unavailable")
	}
	return "", lastErr
}

func (s *Service) TestTMDB(ctx context.Context) (int64, string, error) {
	settings, err := s.db.GetAllSettings(ctx)
	if err != nil {
		return 0, "", ErrUnavailable
	}
	start := time.Now()
	reason := checkTMDB(ctx, settings)
	if reason != "" {
		return 0, "", errors.New(reason)
	}
	return time.Since(start).Milliseconds(), "TMDB 搜索连通正常", nil
}

func (s *Service) searchDoubanHits(ctx context.Context, query, mediaType string) []TMDBSearchHit {
	hits, _ := s.doubanHits(ctx, query, mediaType)
	return hits
}

func rawDoubanPosterURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "/api/v1/douban/poster?") {
		if parsed, err := url.Parse(raw); err == nil {
			if u := strings.TrimSpace(parsed.Query().Get("u")); u != "" {
				return u
			}
			if u := strings.TrimSpace(parsed.Query().Get("url")); u != "" {
				return u
			}
		}
	}
	return raw
}

func (s *Service) doubanHTTPClient() *http.Client {
	if s != nil && s.posterHTTP != nil {
		return s.posterHTTP
	}
	return httpx.NewBrowserTLSClient(httpx.ClientOptions{Timeout: 8 * time.Second})
}

func randomDoubanBID() string {
	const charset = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var out [11]byte
	for i := range out {
		n, err := crand.Int(crand.Reader, big.NewInt(int64(len(charset))))
		if err != nil {
			out[i] = charset[(int(time.Now().UnixNano())+i)%len(charset)]
			continue
		}
		out[i] = charset[n.Int64()]
	}
	return string(out[:])
}

var (
	doubanSuggestURL      = "https://movie.douban.com/j/subject_suggest?q="
	doubanRexxarSearchURL = "https://m.douban.com/rexxar/api/v2/search/movie?count=15&q="
)

type doubanSuggestHit struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	SubTitle string `json:"sub_title"`
	Year     string `json:"year"`
	Img      string `json:"img"`
	Type     string `json:"type"`
}

func fetchDoubanSuggest(ctx context.Context, hc *http.Client, qURL string) ([]doubanSuggestHit, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://movie.douban.com/")
	req.Header.Set("Origin", "https://movie.douban.com")
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Cookie", "bid="+randomDoubanBID())

	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("douban suggest request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("douban suggest http %d", resp.StatusCode)
	}
	var hits []doubanSuggestHit
	if err := json.NewDecoder(resp.Body).Decode(&hits); err != nil {
		return nil, fmt.Errorf("douban suggest decode: %w", err)
	}
	return hits, nil
}

func fetchDoubanRexxarSearch(ctx context.Context, hc *http.Client, title, mediaType string) ([]TMDBSearchHit, error) {
	qURL := doubanRexxarSearchURL + url.QueryEscape(title)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 MicroMessenger/8.0.50")
	req.Header.Set("Referer", "https://servicewechat.com/wx2f9b06c1de1ccfca/91/page-frame.html")
	req.Header.Set("Accept", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("douban rexxar request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("douban rexxar http %d", resp.StatusCode)
	}
	var payload struct {
		Items []struct {
			TargetType string `json:"target_type"`
			TypeName   string `json:"type_name"`
			Target     struct {
				ID       string `json:"id"`
				Title    string `json:"title"`
				Year     string `json:"year"`
				CoverURL string `json:"cover_url"`
				Rating   struct {
					Value float64 `json:"value"`
				} `json:"rating"`
			} `json:"target"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("douban rexxar decode: %w", err)
	}
	out := make([]TMDBSearchHit, 0, len(payload.Items))
	for _, item := range payload.Items {
		id := strings.TrimSpace(item.Target.ID)
		tTitle := strings.TrimSpace(item.Target.Title)
		if id == "" || tTitle == "" {
			continue
		}
		mt := strings.ToLower(strings.TrimSpace(item.TargetType))
		if mt != "movie" && mt != "tv" {
			continue
		}
		if (mediaType == "movie" || mediaType == "tv") && mt != mediaType {
			continue
		}
		poster := ""
		if u := strings.TrimSpace(item.Target.CoverURL); u != "" {
			poster = "/api/v1/douban/poster?u=" + url.QueryEscape(u)
		}
		out = append(out, TMDBSearchHit{
			DoubanID:  id,
			Source:    "douban",
			MediaType: mt,
			Title:     tTitle,
			Year:      strings.TrimSpace(item.Target.Year),
			PosterURL: poster,
			Rating:    item.Target.Rating.Value,
		})
	}
	return out, nil
}

func (s *Service) doubanHits(ctx context.Context, query, mediaType string) ([]TMDBSearchHit, error) {
	title, _ := ExtractTitleAndYear(query, nil)
	if title == "" {
		title = strings.TrimSpace(query)
	}
	if title == "" {
		return nil, ErrUnavailable
	}
	hc := s.doubanHTTPClient()
	qURL := doubanSuggestURL + url.QueryEscape(title)

	hits, suggestErr := fetchDoubanSuggest(ctx, hc, qURL)
	if suggestErr != nil && ctx.Err() == nil {
		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		hits, suggestErr = fetchDoubanSuggest(ctx, hc, qURL)
	}
	if suggestErr == nil {
		var out []TMDBSearchHit
		for _, h := range hits {
			if h.ID == "" || (h.Type != "" && h.Type != "movie" && h.Type != "tv") {
				continue
			}
			mt := mediaType
			if mt == "" || mt == "auto" {
				mt = "movie"
				if h.Type == "tv" {
					mt = "tv"
				}
			}
			poster := ""
			if h.Img != "" {
				poster = "/api/v1/douban/poster?u=" + url.QueryEscape(h.Img)
			}
			out = append(out, TMDBSearchHit{
				DoubanID:      h.ID,
				Source:        "douban",
				MediaType:     mt,
				Title:         h.Title,
				OriginalTitle: h.SubTitle,
				Year:          h.Year,
				PosterURL:     poster,
			})
		}
		if len(out) > 0 {
			return out, nil
		}
	}

	// 通道 2：PC suggest 限流返回空数组或请求异常时，自动切换移动端 Rexxar 搜索接口
	rexxarHits, rexxarErr := fetchDoubanRexxarSearch(ctx, hc, title, mediaType)
	if rexxarErr == nil {
		return rexxarHits, nil
	}
	if suggestErr != nil {
		return nil, fmt.Errorf("suggest: %w; rexxar: %v", suggestErr, rexxarErr)
	}
	return nil, rexxarErr
}

func (s *Service) ScrapeByDoubanID(ctx context.Context, doubanID, mediaType, fallbackTitle, fallbackYear, fallbackPosterURL string) *ScrapedMetadata {
	return s.doubanDetail(ctx, doubanID, mediaType, fallbackTitle, fallbackYear, fallbackPosterURL, true)
}

func (s *Service) doubanDetail(ctx context.Context, doubanID, mediaType, fallbackTitle, fallbackYear, fallbackPosterURL string, legacy bool) *ScrapedMetadata {
	if !numericID.MatchString(doubanID) {
		return &ScrapedMetadata{}
	}
	hc := s.doubanHTTPClient()
	detailKind := "movie"
	if mediaType == "tv" {
		detailKind = "tv"
	}
	meta := &ScrapedMetadata{
		MediaType: mediaType,
		Title:     fallbackTitle,
		Year:      fallbackYear,
	}
	if dReq, derr := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://m.douban.com/rexxar/api/v2/%s/%s", detailKind, doubanID), nil); derr == nil {
		dReq.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15")
		dReq.Header.Set("Referer", "https://m.douban.com/")
		if dResp, derr2 := hc.Do(dReq); derr2 == nil {
			if dResp.StatusCode == http.StatusOK {
				var det struct {
					Title  string   `json:"title"`
					Year   string   `json:"year"`
					Intro  string   `json:"intro"`
					Genres []string `json:"genres"`
					Pic    struct {
						Large  string `json:"large"`
						Normal string `json:"normal"`
					} `json:"pic"`
					Rating struct {
						Value float64 `json:"value"`
					} `json:"rating"`
				}
				if json.NewDecoder(dResp.Body).Decode(&det) == nil {
					if det.Title != "" {
						meta.Source = "douban"
						meta.SourceID = doubanID
						meta.DoubanID = doubanID
						meta.Title = det.Title
					}
					if det.Year != "" {
						meta.Year = det.Year
					}
					meta.Overview = strings.TrimSpace(det.Intro)
					meta.Rating = det.Rating.Value
					if len(det.Genres) > 0 {
						meta.Genres = strings.Join(det.Genres, " / ")
					}
					if det.Pic.Large != "" {
						fallbackPosterURL = det.Pic.Large
					} else if det.Pic.Normal != "" && fallbackPosterURL == "" {
						fallbackPosterURL = det.Pic.Normal
					}
				}
			}
			dResp.Body.Close()
		}
	}
	if legacy && strings.TrimSpace(meta.Overview) == "" {
		o, g, r, b := s.LookupOverviewFallback(ctx, meta.Title, meta.Year, mediaType)
		meta.Overview = o
		if g != "" {
			meta.Genres = g
		}
		if r > 0 {
			meta.Rating = r
		}
		if b != "" && strings.TrimSpace(meta.BackdropPath) == "" {
			meta.BackdropPath = b
		}
	}
	if rawU := rawDoubanPosterURL(fallbackPosterURL); rawU != "" {
		u, err := url.Parse(rawU)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !httpx.IsDoubanPosterHost(u.Hostname()) {
			return meta
		}
		if localName, derr := s.downloadURLPoster(ctx, hc, rawU, imageKey("douban", mediaType, doubanID, "poster", rawU)); derr == nil {
			meta.PosterPath = "/api/v1/posters/" + localName
		}
	}
	return meta
}

var (
	rePosterNoiseTokens = regexp.MustCompile(`(?i)\b(2160p|1080p|720p|480p|4k|8k|hdr10\+?|hdr|dv|dolby|vision|atmos|truehd|dts(?:-?hd)?|ddp\d*(?:\.\d)?|aac|ac3|flac|web-?dl|web-?rip|bluray|blu-ray|bdrip|remux|imax|hdtv|x264|x265|h264|h265|hevc|avc|av1|10bit|8bit|60fps|30fps|24fps|hq|chs|cht|eng|mkv|mp4|avi|ts|s\d{1,2}e\d{1,3}|ep?\d{1,3})\b`)
	rePosterNoiseZH     = regexp.MustCompile(`(?:\d+\s*帧|高帧率|高码率|高码|超清|高清|蓝光|原盘|杜比视界|杜比|国语|粤语|双语|中字|简英|内封|外挂|特效|合集|全集|完结|连载|第\s*\d+\s*[集话期季])`)
	rePosterOnlyDigits  = regexp.MustCompile(`^[\d\s._\-]+$`)
)

func cleanPosterKeyword(keyword string) string {
	raw := strings.TrimSpace(keyword)
	if raw == "" {
		return ""
	}
	s := sanitizeTitleHint(raw)
	s = rePosterNoiseTokens.ReplaceAllString(s, " ")
	s = rePosterNoiseZH.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " ._-()（）[]【】《》")
	if s == "" {
		return ""
	}
	// 纯数字（如 "60" 来自 "60帧"）或单字符非汉字不盲目刮削
	if rePosterOnlyDigits.MatchString(s) && len(s) != 4 {
		return ""
	}
	return s
}

// IsPosterFilePresent 校验海报路径是否有效且本地缓存文件存在（大于 0 字节）。
func (s *Service) IsPosterFilePresent(posterPath string) bool {
	p := strings.TrimSpace(posterPath)
	if p == "" {
		return false
	}
	if strings.HasPrefix(p, "/api/v1/posters/") {
		if idx := strings.IndexByte(p, '?'); idx >= 0 {
			p = p[:idx]
		}
		name := filepath.Base(p)
		if name == "" || name == "." || name == ".." || strings.Contains(name, "..") {
			return false
		}
		if s == nil || strings.TrimSpace(s.dataDir) == "" {
			return false
		}
		fullPath := filepath.Join(s.dataDir, "posters", name)
		info, err := os.Stat(fullPath)
		return err == nil && !info.IsDir() && info.Size() > 0 && !httpx.IsPoisonedWebFile(fullPath)
	}
	return false
}

// RepairMediaPoster 自动修复缺失的影库海报/背景图，仅补缺失项，已完好的保持不变。
func (s *Service) RepairMediaPoster(ctx context.Context, userID int64, item *database.MediaItem) (posterPath, backdropPath string) {
	if s == nil || item == nil {
		return "", ""
	}
	hasPoster := s.IsPosterFilePresent(item.PosterPath)
	hasBackdrop := s.IsPosterFilePresent(item.BackdropPath)
	if hasPoster {
		posterPath = strings.TrimSpace(item.PosterPath)
	}
	if hasBackdrop {
		backdropPath = strings.TrimSpace(item.BackdropPath)
	}
	if hasPoster && hasBackdrop {
		return posterPath, backdropPath
	}

	if item.MetadataSourceID != "" && s.Sources(ctx).enabled(item.MetadataSource, "title") {
		meta, err := s.resolve(ctx, Candidate{SourceID: item.MetadataSourceID, TMDBSearchHit: TMDBSearchHit{Source: item.MetadataSource, MediaType: item.MediaType}})
		if err == nil {
			if !hasPoster && meta.PosterPath != "" {
				posterPath = meta.PosterPath
				hasPoster = true
			}
			if !hasBackdrop && meta.BackdropPath != "" {
				backdropPath = meta.BackdropPath
				hasBackdrop = true
			}
		}
		if hasPoster && hasBackdrop {
			return posterPath, backdropPath
		}
	}
	if item.TMDBID > 0 && s.Sources(ctx).enabled("tmdb", "title") {
		if meta, err := s.Scrape(ctx, item.Title, nil, item.MediaType, item.TMDBID); err == nil && meta != nil {
			if !hasPoster && s.IsPosterFilePresent(meta.PosterPath) {
				posterPath = strings.TrimSpace(meta.PosterPath)
				hasPoster = true
			}
			if !hasBackdrop && s.IsPosterFilePresent(meta.BackdropPath) {
				backdropPath = strings.TrimSpace(meta.BackdropPath)
				hasBackdrop = true
			}
		}
	}

	if !hasPoster && strings.TrimSpace(item.Title) != "" {
		if qp := s.QuickPosterByKeyword(ctx, userID, item.Title); qp != "" && s.IsPosterFilePresent(qp) {
			posterPath = qp
		}
	}
	return posterPath, backdropPath
}

// QuickPosterByKeyword 根据观看历史标题/搜索关键词快速补全海报：
// 1. 优先复用当前用户 media_items / watch_history 已有海报（0 外部网络请求，且验证磁盘文件真实存在）；
// 2. 未命中或磁盘文件已缺失则按设置顺序刮削（带 10 分钟且绑定配置版本的冷却缓存）。
func (s *Service) QuickPosterByKeyword(ctx context.Context, userID int64, keyword string) string {
	if s == nil || s.db == nil {
		return ""
	}
	cleanKW := cleanPosterKeyword(keyword)
	if cleanKW == "" {
		return ""
	}

	// 第 1 步：库内现成海报复用（0 外部请求）
	if reused := s.db.FindReusablePosterByTitle(ctx, userID, cleanKW); reused != "" && s.IsPosterFilePresent(reused) {
		return reused
	}

	_, _, digest := s.scraperSettings(ctx)
	// 10 分钟进程内冷却缓存（含配置摘要，改Cookie或源排序自动失效）
	cacheKey := digest + ":" + strings.ToLower(cleanKW)
	now := time.Now()
	if val, ok := s.quickPosterCooldown.Load(cacheKey); ok {
		if entry, ok2 := val.(quickPosterCooldownEntry); ok2 && now.Before(entry.expiresAt) {
			if entry.poster == "" {
				return ""
			}
			if s.IsPosterFilePresent(entry.poster) {
				return entry.poster
			}
		}
	}

	var poster string
	list := s.Sources(ctx)
	for _, id := range list.Order {
		if !list.enabled(id, "title") || ctx.Err() != nil {
			continue
		}
		for _, mt := range []string{"movie", "tv"} {
			if ctx.Err() != nil {
				break
			}
			sub, cancel := context.WithTimeout(ctx, 6*time.Second)
			hits, err := s.searchOne(sub, id, Query{Text: cleanKW, Type: mt, KeywordType: "title"})
			if err == nil && len(hits) > 0 {
				cand := uniqueMatch(hits, cleanKW)
				if cand == nil {
					for i := range hits {
						if strings.EqualFold(strings.TrimSpace(hits[i].Title), cleanKW) || strings.EqualFold(strings.TrimSpace(hits[i].OriginalTitle), cleanKW) {
							cand = &hits[i]
							break
						}
					}
					if cand == nil {
						cand = &hits[0]
					}
				}
				if meta, e := s.resolve(sub, *cand); e == nil && meta != nil && s.IsPosterFilePresent(meta.PosterPath) {
					poster = meta.PosterPath
					cancel()
					break
				}
			}
			cancel()
		}
		if poster != "" {
			break
		}
	}
	s.quickPosterCooldown.Store(cacheKey, quickPosterCooldownEntry{
		poster:    poster,
		expiresAt: now.Add(10 * time.Minute),
	})
	return poster
}

// KeepaliveFnosOnce performs a lightweight read-only local fnOS request to refresh the 30-day sliding Trim-MC-token.
func (s *Service) KeepaliveFnosOnce(ctx context.Context) (bool, error) {
	if s == nil || s.fn == nil {
		return false, nil
	}
	_, _, _ = s.scraperSettings(ctx)
	ok, err := s.fn.KeepaliveLocal(ctx)
	if err != nil {
		s.logScraperError("keepalive", "fnos", "item_list", err)
		if errors.Is(err, fnos.ErrCookieExpired) {
			s.fn.InvalidateCache()
		}
		return false, err
	}
	if ok && s.log != nil {
		s.log.Info("飞牛 Cookie 滑动保活成功", "module", "元数据刮削")
	}
	return ok, nil
}

// StartFnosCookieKeepalive refreshes the fnOS Trim-MC-token every 24h while the server is running.
func (s *Service) StartFnosCookieKeepalive(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.KeepaliveFnosOnce(ctx)
			}
		}
	}()
}
