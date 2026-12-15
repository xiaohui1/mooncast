package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/httpx"
	"mooncast/internal/scraper/rules"
	"mooncast/internal/scraper/tmdb"
)

type ScrapedMetadata struct {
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
		db:         db,
		dataDir:    dataDir,
		log:        log,
		posterHTTP: httpx.NewBrowserTLSClient(httpx.ClientOptions{Timeout: 10 * time.Second}),
	}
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
			return strings.TrimSpace(meta.Overview), meta.Genres, meta.Rating, meta.BackdropPath
		}
	}
	return "", "", 0, ""
}

func (s *Service) newClient(ctx context.Context) (*tmdb.Client, string) {
	settings, _ := s.db.GetAllSettings(ctx)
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

func (s *Service) Scrape(ctx context.Context, titleHint string, filenames []string, mediaType string, manualTMDBID int) (*ScrapedMetadata, error) {
	title, year := ExtractTitleAndYear(titleHint, filenames)
	if mediaType != "tv" && mediaType != "movie" {
		mediaType = "movie"
	}
	fallback := &ScrapedMetadata{
		MediaType: mediaType,
		Title:     title,
	}
	if fallback.Title == "" {
		fallback.Title = titleHint
	}
	if year != nil {
		fallback.Year = strconv.Itoa(*year)
	}

	client, apiKey := s.newClient(ctx)
	if apiKey == "" {
		if dbMeta := s.scrapeFromDouban(ctx, title, fallback.Year, mediaType); dbMeta != nil {
			return dbMeta, nil
		}
		return fallback, nil
	}

	var detailRaw json.RawMessage
	var err error
	if manualTMDBID > 0 {
		detailRaw, err = client.Lookup(ctx, strconv.Itoa(manualTMDBID), mediaType)
	} else {
		results, serr := client.Search(ctx, title, year, mediaType)
		if (serr != nil || len(results) == 0) && year != nil {
			results, serr = client.Search(ctx, title, nil, mediaType)
		}
		if serr == nil && len(results) > 0 {
			maps := rules.RawJSONListToMaps(results)
			best := rules.PickTMDBSearchMatchForYear(maps, year, mediaType, title)
			if best == nil {
				best = maps[0]
			}
			if idVal, ok := best["id"].(float64); ok && idVal > 0 {
				detailRaw, err = client.Lookup(ctx, strconv.Itoa(int(idVal)), mediaType)
			}
		} else {
			err = serr
		}
	}

	if err != nil || len(detailRaw) == 0 {
		if dbMeta := s.scrapeFromDouban(ctx, title, fallback.Year, mediaType); dbMeta != nil {
			return dbMeta, nil
		}
		if s.log != nil && err != nil {
			s.log.Warn("TMDB 与豆瓣刮削均未命中，使用文件名兜底", "title", title, "err", err)
		}
		return fallback, nil
	}

	meta := decodeDetail(detailRaw, mediaType)
	if meta.Title == "" {
		meta.Title = fallback.Title
	}
	if meta.PosterPath != "" {
		if localName, derr := s.downloadPoster(ctx, client, meta.PosterPath, "w500", fmt.Sprintf("%s_%d_poster", mediaType, meta.TMDBID)); derr == nil {
			meta.PosterPath = "/api/v1/posters/" + localName
		}
	}
	if meta.BackdropPath != "" {
		if localName, derr := s.downloadPoster(ctx, client, meta.BackdropPath, "w1280", fmt.Sprintf("%s_%d_backdrop", mediaType, meta.TMDBID)); derr == nil {
			meta.BackdropPath = "/api/v1/posters/" + localName
		}
	}
	return meta, nil
}

func (s *Service) downloadPoster(ctx context.Context, client *tmdb.Client, tmdbPath, size, prefix string) (string, error) {
	ext := filepath.Ext(tmdbPath)
	if ext == "" {
		ext = ".jpg"
	}
	filename := prefix + ext
	dest := filepath.Join(s.dataDir, "posters", filename)
	if httpx.IsValidImageFile(dest) {
		return filename, nil
	}
	_ = os.Remove(dest)
	_ = os.MkdirAll(filepath.Dir(dest), 0o700)
	data, err := client.DownloadImage(ctx, tmdbPath, size)
	if err != nil {
		return "", err
	}
	if !httpx.IsValidImageBytes(data) {
		return "", fmt.Errorf("invalid image response for %s", tmdbPath)
	}
	if err := httpx.WriteFileAtomic(dest, data, 0o600); err != nil {
		return "", err
	}
	return filename, nil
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
	return &ScrapedMetadata{
		TMDBID:        d.ID,
		MediaType:     mediaType,
		Title:         title,
		OriginalTitle: orig,
		Year:          year,
		Overview:      d.Overview,
		PosterPath:    d.PosterPath,
		BackdropPath:  d.BackdropPath,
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

func (s *Service) scrapeFromDouban(ctx context.Context, title, yearHint, mediaType string) *ScrapedMetadata {
	if strings.TrimSpace(title) == "" {
		return nil
	}
	hc := &http.Client{Timeout: 8 * time.Second}
	qURL := "https://movie.douban.com/j/subject_suggest?q=" + url.QueryEscape(title)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
	req.Header.Set("Referer", "https://movie.douban.com/")
	resp, err := hc.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var hits []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Year  string `json:"year"`
		Img   string `json:"img"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hits); err != nil || len(hits) == 0 {
		return nil
	}
	best := hits[0]
	if yearHint != "" {
		for _, h := range hits {
			if h.Year == yearHint {
				best = h
				break
			}
		}
	}
	meta := &ScrapedMetadata{
		MediaType: mediaType,
		Title:     best.Title,
		Year:      best.Year,
	}
	if meta.Year == "" {
		meta.Year = yearHint
	}
	// Try fetching rating/overview/genres from Douban mobile detail endpoint
	detailKind := "movie"
	if mediaType == "tv" {
		detailKind = "tv"
	}
	if dReq, derr := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://m.douban.com/rexxar/api/v2/%s/%s", detailKind, best.ID), nil); derr == nil {
		dReq.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15")
		dReq.Header.Set("Referer", "https://m.douban.com/")
		if dResp, derr2 := hc.Do(dReq); derr2 == nil {
			if dResp.StatusCode == http.StatusOK {
				var det struct {
					Intro  string   `json:"intro"`
					Genres []string `json:"genres"`
					Rating struct {
						Value float64 `json:"value"`
					} `json:"rating"`
				}
				if json.NewDecoder(dResp.Body).Decode(&det) == nil {
					meta.Overview = strings.TrimSpace(det.Intro)
					meta.Rating = det.Rating.Value
					if len(det.Genres) > 0 {
						meta.Genres = strings.Join(det.Genres, " / ")
					}
				}
			}
			dResp.Body.Close()
		}
	}
	if strings.TrimSpace(meta.Overview) == "" {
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
	if best.Img != "" {
		if localName, derr := s.downloadURLPoster(ctx, hc, best.Img, "douban_"+best.ID); derr == nil {
			meta.PosterPath = "/api/v1/posters/" + localName
		}
	}
	return meta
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
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("status %d on %s", resp.StatusCode, candidate)
			continue
		}
		if rerr != nil || len(data) == 0 {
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
	client, apiKey := s.newClient(ctx)
	var tmdbErr error
	if apiKey != "" {
		t0 := time.Now()
		_, tmdbErr = client.Search(ctx, "Avatar", nil, "movie")
		if tmdbErr == nil {
			return time.Since(t0).Milliseconds(), "TMDB 接口直连/代理连通正常", nil
		}
	}
	t1 := time.Now()
	hits := s.searchDoubanHits(ctx, "两京十五日", "tv")
	if len(hits) > 0 {
		ms := time.Since(t1).Milliseconds()
		if apiKey == "" {
			return ms, "豆瓣直连刮削源可用（未填 TMDB Key，自动使用豆瓣）", nil
		}
		return ms, "豆瓣直连刮削源可用（TMDB 当前网络超时，系统自动降级豆瓣正常刮削）", nil
	}
	if tmdbErr != nil {
		return 0, "", tmdbErr
	}
	return 0, "", fmt.Errorf("TMDB 与豆瓣刮削源均不可达")
}

func (s *Service) searchDoubanHits(ctx context.Context, query, mediaType string) []TMDBSearchHit {
	title, _ := ExtractTitleAndYear(query, nil)
	if title == "" {
		title = strings.TrimSpace(query)
	}
	if title == "" {
		return nil
	}
	hc := &http.Client{Timeout: 8 * time.Second}
	qURL := "https://movie.douban.com/j/subject_suggest?q=" + url.QueryEscape(title)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36")
	req.Header.Set("Referer", "https://movie.douban.com/")
	resp, err := hc.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var hits []struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		SubTitle string `json:"sub_title"`
		Year     string `json:"year"`
		Img      string `json:"img"`
		Type     string `json:"type"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hits); err != nil {
		return nil
	}
	var out []TMDBSearchHit
	for _, h := range hits {
		if h.ID == "" {
			continue
		}
		mt := mediaType
		if mt == "" || mt == "auto" {
			mt = "tv"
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
	return out
}

func (s *Service) ScrapeByDoubanID(ctx context.Context, doubanID, mediaType, fallbackTitle, fallbackYear, fallbackPosterURL string) *ScrapedMetadata {
	hc := &http.Client{Timeout: 8 * time.Second}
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
					if fallbackPosterURL == "" {
						if det.Pic.Large != "" {
							fallbackPosterURL = det.Pic.Large
						} else if det.Pic.Normal != "" {
							fallbackPosterURL = det.Pic.Normal
						}
					}
				}
			}
			dResp.Body.Close()
		}
	}
	if strings.TrimSpace(meta.Overview) == "" {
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
	if rawU := strings.TrimSpace(fallbackPosterURL); rawU != "" {
		if strings.HasPrefix(rawU, "/api/v1/douban/poster?u=") {
			if parsed, perr := url.QueryUnescape(strings.TrimPrefix(rawU, "/api/v1/douban/poster?u=")); perr == nil {
				rawU = parsed
			}
		}
		if localName, derr := s.downloadURLPoster(ctx, hc, rawU, "douban_"+doubanID); derr == nil {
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
	if strings.HasPrefix(p, "/api/v1/douban/poster") || strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		return true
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

	if item.TMDBID > 0 {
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
// 2. 未命中或磁盘文件已缺失则走 TMDB / 豆瓣双源刮削（带 10 分钟同词冷却缓存）。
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

	// 10 分钟进程内冷却缓存，防止同一关键词短时间反复请求外部源
	cacheKey := strings.ToLower(cleanKW)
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
	client, apiKey := s.newClient(ctx)
	if apiKey != "" {
		for _, mt := range []string{"movie", "tv"} {
			results, err := client.Search(ctx, cleanKW, nil, mt)
			if err != nil || len(results) == 0 {
				continue
			}
			maps := rules.RawJSONListToMaps(results)
			best := rules.PickTMDBSearchMatchForYear(maps, nil, mt, cleanKW)
			if best == nil {
				continue
			}
			posterPath, _ := best["poster_path"].(string)
			idFloat, _ := best["id"].(float64)
			tmdbID := int(idFloat)
			if strings.TrimSpace(posterPath) != "" && tmdbID > 0 {
				if localName, derr := s.downloadPoster(ctx, client, posterPath, "w500", fmt.Sprintf("%s_%d_poster", mt, tmdbID)); derr == nil && localName != "" {
					poster = "/api/v1/posters/" + localName
					break
				}
			}
		}
	}
	if poster == "" {
		if dbMeta := s.scrapeFromDouban(ctx, cleanKW, "", ""); dbMeta != nil && s.IsPosterFilePresent(dbMeta.PosterPath) {
			poster = strings.TrimSpace(dbMeta.PosterPath)
		}
	}

	s.quickPosterCooldown.Store(cacheKey, quickPosterCooldownEntry{
		poster:    poster,
		expiresAt: now.Add(10 * time.Minute),
	})
	return poster
}
