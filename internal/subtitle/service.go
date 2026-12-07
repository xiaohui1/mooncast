package subtitle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"mooncast/internal/database"
	"mooncast/internal/quark"
)

const (
	defaultXunleiEndpoint = "https://api-shoulei-ssl.xunlei.com/oracle/subtitle"
	defaultBrowserUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	searchCacheTTL        = 5 * time.Minute
	maxSubtitleBytes      = 5 << 20 // 5 MB
	maxSearchResults      = 25
	maxCachedRecs         = 10
)

var (
	ErrInvalidSubtitleURL = errors.New("不被允许的字幕下载地址")
	ErrSubtitleNotFound   = errors.New("在线字幕缓存不存在或已被清理")
	ErrSubtitleFetch      = errors.New("拉取在线字幕内容失败")
)

type MediaSignature struct {
	NormTitle  string `json:"norm_title"`
	Year       string `json:"year"`
	SeasonEp   string `json:"season_ep"`
	ReleaseTag string `json:"release_tag"`
}

type Candidate struct {
	Name         string `json:"name"`
	SubtitleName string `json:"subtitle_name"`
	Ext          string `json:"ext"`
	Language     string `json:"language"`
	Provider     string `json:"provider"`
	URL          string `json:"url"`
	ReleaseTag   string `json:"release_tag"`
	VersionMatch bool   `json:"version_match"`
	Score        int    `json:"score"`
}

type SearchRequest struct {
	KW       string
	Filename string
	Title    string
	Year     string
	SeasonEp string
}

type AdoptRequest struct {
	URL          string  `json:"url"`
	Name         string  `json:"name"`
	SubtitleName string  `json:"subtitle_name"`
	Ext          string  `json:"ext"`
	Language     string  `json:"language"`
	Provider     string  `json:"provider"`
	Title        string  `json:"title"`
	Filename     string  `json:"filename"`
	OffsetSec    float64 `json:"offset_sec"`
}

type AdoptedSubtitle struct {
	ID           int64   `json:"id"`
	SubtitleName string  `json:"subtitle_name"`
	Ext          string  `json:"ext"`
	Language     string  `json:"language"`
	ReleaseTag   string  `json:"release_tag"`
	Provider     string  `json:"provider"`
	OffsetSec    float64 `json:"offset_sec"`
	Content      string  `json:"content"`
}

type CachedRecommendation struct {
	ID           int64   `json:"id"`
	SubtitleName string  `json:"subtitle_name"`
	Ext          string  `json:"ext"`
	Language     string  `json:"language"`
	ReleaseTag   string  `json:"release_tag"`
	Provider     string  `json:"provider"`
	OffsetSec    float64 `json:"offset_sec"`
	UseCount     int     `json:"use_count"`
	VersionMatch bool    `json:"version_match"`
	UpdatedAt    int64   `json:"updated_at"`
}

type Provider interface {
	Name() string
	Search(ctx context.Context, query string) ([]Candidate, error)
}

type XunleiProvider struct {
	endpoint string
	client   *http.Client
}

func NewXunleiProvider() *XunleiProvider {
	return &XunleiProvider{
		endpoint: defaultXunleiEndpoint,
		client:   &http.Client{Timeout: 8 * time.Second},
	}
}

func (p *XunleiProvider) Name() string {
	return "xunlei"
}

func (p *XunleiProvider) Search(ctx context.Context, query string) ([]Candidate, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	endpoint := p.endpoint
	if endpoint == "" {
		endpoint = defaultXunleiEndpoint
	}
	reqURL := endpoint + "?name=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultBrowserUA)
	req.Header.Set("Accept", "application/json, text/plain, */*")

	client := p.client
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xunlei status %d", resp.StatusCode)
	}

	var payload struct {
		Code int `json:"code"`
		Data []struct {
			Name      string   `json:"name"`
			Ext       string   `json:"ext"`
			URL       string   `json:"url"`
			Languages []string `json:"languages"`
			Language  string   `json:"language"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}

	out := make([]Candidate, 0, len(payload.Data))
	for _, item := range payload.Data {
		rawURL := strings.TrimSpace(item.URL)
		if rawURL == "" {
			continue
		}
		name := strings.TrimSpace(item.Name)
		ext := normalizeSubtitleExt(item.Ext, name, rawURL)
		lang := normalizeCandidateLanguage(item.Languages, item.Language, name)
		if name == "" {
			name = filepath.Base(rawURL)
		}
		out = append(out, Candidate{
			Name:         name,
			SubtitleName: name,
			Ext:          ext,
			Language:     lang,
			Provider:     p.Name(),
			URL:          rawURL,
			ReleaseTag:   extractReleaseTag(name),
		})
	}
	return out, nil
}

type searchCacheEntry struct {
	items     []Candidate
	expiresAt time.Time
}

type Service struct {
	db         *database.DB
	cacheDir   string
	providers  []Provider
	httpClient *http.Client
	log        *slog.Logger

	searchMu    sync.RWMutex
	searchCache map[string]searchCacheEntry
}

func NewService(db *database.DB, dataDir string, log *slog.Logger) *Service {
	cacheDir := filepath.Join(dataDir, "cache", "subtitles")
	_ = os.MkdirAll(cacheDir, 0o700)
	return &Service{
		db:        db,
		cacheDir:  cacheDir,
		providers: []Provider{NewXunleiProvider()},
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				if !isAllowedSubtitleURL(req.URL.String()) {
					return ErrInvalidSubtitleURL
				}
				return nil
			},
		},
		log:         log,
		searchCache: make(map[string]searchCacheEntry),
	}
}

var (
	reSeasonEpStandard = regexp.MustCompile(`(?i)(?:^|[^a-zA-Z])S(\d{1,2})\s*[.\-_ ]?\s*E(\d{1,3})(?:[^0-9a-zA-Z]|$)`)
	reSeasonEpCross    = regexp.MustCompile(`(?i)(?:^|[^a-zA-Z0-9])(\d{1,2})x(\d{1,3})(?:[^0-9a-zA-Z]|$)`)
	reSeasonEpZH       = regexp.MustCompile(`(?:第\s*(\d{1,2})\s*季\s*)?第\s*(\d{1,3})\s*[集话話]`)
	reSeasonEpEP       = regexp.MustCompile(`(?i)(?:^|[^a-zA-Z])(?:EP?|Episode)\s*0*(\d{1,3})(?:[^0-9a-zA-Z]|$)`)
	reSeasonEpOnly     = regexp.MustCompile(`(?i)(?:^|[^a-zA-Z])(?:S\d{1,2}\s*[.\-_ ]?\s*E\d{1,3}|(?:EP?|Episode)\s*\d{1,3})(?:[^0-9a-zA-Z]|$)|(?:第\s*\d{1,2}\s*季\s*)?第\s*\d{1,3}\s*[集话話]`)

	reParenYear = regexp.MustCompile(`[\(\[【（]\s*((?:19|20)\d{2})\s*[\)\]】）]`)
	reAnyYear   = regexp.MustCompile(`(?:19|20)\d{2}`)

	reStripExt      = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|ts|mov|rmvb|flv|webm|iso|m4v|wmv|srt|ass|ssa|vtt)$`)
	reQualityTags   = regexp.MustCompile(`(?i)\b(2160p|1080p|720p|480p|4k|8k|uhd|hdr10\+?|hdr|dv|dolby|vision|atmos|truehd|dts(?:-?hd)?|ddp\d*(?:\.\d)?|dd\d*(?:\.\d)?|aac|ac3|eac3|flac|remux|bluray|blu-ray|bdrip|bdremux|imax|web-?dl|web-?rip|hdtv|hdrip|dvdrip|x264|x265|h264|h265|hevc|avc|av1|10bit|8bit|60fps|30fps|24fps|hq|chs|cht|eng|sub|subs|srt|ass|ssa|vtt|nf|netflix|amzn|dsnp|itunes|atvp|hbo|max|hulu)\b`)
	reQualityTagsZH = regexp.MustCompile(`(?:\d+\s*帧|高帧率|高码率|高码|超清|高清|蓝光|原盘|杜比视界|杜比|国语|粤语|中字|双语|简英|繁英|简中|繁中|内封|外挂|特效|完结|连载)`)

	reCamPenalty = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(hdcam|cam|hdts|ts|tc|scr|dvdscr|r5|trailer|teaser|sample|cd1|cd2)(?:[^a-z0-9]|$)`)
	reCamZH      = regexp.MustCompile(`(?:枪版|抢先版|花絮|预告)`)

	reBilingual = regexp.MustCompile(`(?i)(简英|双语|简繁|chs\s*[&._+\-/]\s*eng|sc\s*[&._+\-/]\s*en|chs\s*[&._+\-/]\s*cht|bilingual)`)
	reSimpZH    = regexp.MustCompile(`(?i)(简中|简体|(?:^|[^a-z])(?:chs|sc|gb|gbk)(?:[^a-z]|$))`)
	reTradZH    = regexp.MustCompile(`(?i)(繁中|繁体|(?:^|[^a-z])(?:cht|tc|big5)(?:[^a-z]|$))`)
	reEngLang   = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:eng|english)(?:[^a-z]|$)|英文|英语`)

	reRemux  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:bd)?remux(?:[^a-z0-9]|$)`)
	reBluRay = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(blu-?ray|bdrip)(?:[^a-z0-9]|$)`)
	reIMAX   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])imax(?:[^a-z0-9]|$)`)
	reWebDL  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])web-?dl(?:[^a-z0-9]|$)`)
	reWebRip = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])web-?rip(?:[^a-z0-9]|$)`)
	reHDTV   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])hdtv(?:[^a-z0-9]|$)`)

	reDiscGroup = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(remux|bdremux|blu-?ray|bdrip|uhd|imax)(?:[^a-z0-9]|$)`)
	reWebGroup  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(web-?dl|web-?rip|nf|netflix|amzn|itunes|dsnp|atvp|hbo|max|hulu)(?:[^a-z0-9]|$)`)
)

func isValidReleaseYear(s string) bool {
	y, err := strconv.Atoi(s)
	if err != nil {
		return false
	}
	return y >= 1900 && y <= 2030
}

func extractReleaseYear(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if matches := reParenYear.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			if isValidReleaseYear(matches[i][1]) {
				return matches[i][1]
			}
		}
	}
	idxs := reAnyYear.FindAllStringIndex(text, -1)
	for i := len(idxs) - 1; i >= 0; i-- {
		s, e := idxs[i][0], idxs[i][1]
		if s > 0 && text[s-1] >= '0' && text[s-1] <= '9' {
			continue
		}
		if e < len(text) && ((text[e] >= '0' && text[e] <= '9') || (text[e] >= 'a' && text[e] <= 'z') || (text[e] >= 'A' && text[e] <= 'Z')) {
			continue
		}
		cand := text[s:e]
		if isValidReleaseYear(cand) {
			return cand
		}
	}
	return ""
}

func extractSeasonEp(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if m := reSeasonEpStandard.FindStringSubmatch(text); len(m) >= 3 {
		s, err1 := strconv.Atoi(m[1])
		e, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil && s >= 0 && s <= 99 && e > 0 && e < 2000 {
			return fmt.Sprintf("S%02dE%02d", s, e)
		}
	}
	if m := reSeasonEpZH.FindStringSubmatch(text); len(m) >= 3 {
		s := 1
		if m[1] != "" {
			if sv, err := strconv.Atoi(m[1]); err == nil && sv > 0 && sv <= 99 {
				s = sv
			}
		}
		if e, err := strconv.Atoi(m[2]); err == nil && e > 0 && e < 2000 {
			return fmt.Sprintf("S%02dE%02d", s, e)
		}
	}
	if m := reSeasonEpCross.FindStringSubmatch(text); len(m) >= 3 {
		s, err1 := strconv.Atoi(m[1])
		e, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil && s > 0 && s <= 50 && e > 0 && e < 500 {
			return fmt.Sprintf("S%02dE%02d", s, e)
		}
	}
	if m := reSeasonEpEP.FindStringSubmatch(text); len(m) >= 2 {
		if e, err := strconv.Atoi(m[1]); err == nil && e > 0 && e < 2000 {
			return fmt.Sprintf("S01E%02d", e)
		}
	}
	return ""
}

func extractReleaseTag(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	switch {
	case reRemux.MatchString(text):
		return "remux"
	case reBluRay.MatchString(text):
		return "bluray"
	case reIMAX.MatchString(text):
		return "imax"
	case reWebDL.MatchString(text):
		return "web-dl"
	case reWebRip.MatchString(text):
		return "webrip"
	case reHDTV.MatchString(text):
		return "hdtv"
	default:
		return ""
	}
}

func alnumLower(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func cleanTitleText(raw string, isFilename bool, releaseYear string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if isFilename {
		s = reStripExt.ReplaceAllString(s, "")
	}
	s = reSeasonEpOnly.ReplaceAllString(s, " ")
	s = reQualityTags.ReplaceAllString(s, " ")
	s = reQualityTagsZH.ReplaceAllString(s, " ")
	if releaseYear != "" {
		reParenSpecific := regexp.MustCompile(`[\(\[【（]\s*` + regexp.QuoteMeta(releaseYear) + `\s*[\)\]】）]`)
		withoutParenYear := reParenSpecific.ReplaceAllString(s, " ")
		if alnumLower(withoutParenYear) != "" {
			s = withoutParenYear
		}
		reBareYear := regexp.MustCompile(`(?:^|[^0-9])` + regexp.QuoteMeta(releaseYear) + `(?:[^0-9]|$)`)
		withoutBareYear := reBareYear.ReplaceAllString(s, " ")
		if alnumLower(withoutBareYear) != "" {
			s = withoutBareYear
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

func cleanNormTitle(raw string, isFilename bool, releaseYear string) string {
	return alnumLower(cleanTitleText(raw, isFilename, releaseYear))
}

// ExtractMediaSignature 提取归一化片名、年份、季集（S01E01）与片源版本标签。
func ExtractMediaSignature(title, filename string) MediaSignature {
	title = strings.TrimSpace(title)
	filename = strings.TrimSpace(filename)

	// 年份优先从括号标注或文件名提取，再回退标题本身
	year := ""
	if m := reParenYear.FindStringSubmatch(title); len(m) >= 2 && isValidReleaseYear(m[1]) {
		year = m[1]
	}
	if year == "" {
		year = extractReleaseYear(filename)
	}
	if year == "" {
		year = extractReleaseYear(title)
	}

	seasonEp := extractSeasonEp(filename)
	if seasonEp == "" {
		seasonEp = extractSeasonEp(title)
	}

	releaseTag := extractReleaseTag(filename)
	if releaseTag == "" {
		releaseTag = extractReleaseTag(title)
	}

	normTitle := cleanNormTitle(title, false, year)
	if normTitle == "" {
		normTitle = cleanNormTitle(filename, true, year)
	}

	return MediaSignature{
		NormTitle:  normTitle,
		Year:       year,
		SeasonEp:   seasonEp,
		ReleaseTag: releaseTag,
	}
}

func normalizeSubtitleExt(rawExt, name, rawURL string) string {
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rawExt)), ".")
	if ext != "" {
		return ext
	}
	if name != "" {
		if e := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), "."); e != "" {
			return e
		}
	}
	if u, err := url.Parse(rawURL); err == nil {
		if e := strings.TrimPrefix(strings.ToLower(filepath.Ext(u.Path)), "."); e != "" {
			return e
		}
	}
	return ""
}

func isAllowedTextSubtitleExt(ext string) bool {
	switch ext {
	case "srt", "ass", "ssa", "vtt":
		return true
	default:
		return false
	}
}

func normalizeCandidateLanguage(langs []string, singleLang, name string) string {
	joined := strings.TrimSpace(strings.Join(langs, "/"))
	if joined == "" {
		joined = strings.TrimSpace(singleLang)
	}
	combined := strings.ToLower(joined + " " + name)
	hasSimp := strings.Contains(joined, "简") || reSimpZH.MatchString(combined)
	hasTrad := strings.Contains(joined, "繁") || reTradZH.MatchString(combined)
	hasEng := reEngLang.MatchString(combined)

	if reBilingual.MatchString(combined) || (hasSimp && hasEng) {
		return "简英双语"
	}
	if hasSimp {
		return "简体中文"
	}
	if hasTrad {
		return "繁体中文"
	}
	if hasEng {
		return "英文"
	}
	if joined != "" {
		return joined
	}
	return "未知"
}

func detectReleaseGroup(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if reDiscGroup.MatchString(text) {
		return "disc"
	}
	if reWebGroup.MatchString(text) {
		return "web"
	}
	if reHDTV.MatchString(text) {
		return "hdtv"
	}
	return ""
}

func ScoreAndRankCandidates(raw []Candidate, sig MediaSignature, rawFilename string) []Candidate {
	if len(raw) == 0 {
		return []Candidate{}
	}

	videoGroup := detectReleaseGroup(sig.ReleaseTag + " " + rawFilename)
	seenURL := make(map[string]struct{}, len(raw))
	ranked := make([]Candidate, 0, len(raw))

	for _, c := range raw {
		u := strings.TrimSpace(c.URL)
		if u == "" {
			continue
		}
		if _, dup := seenURL[u]; dup {
			continue
		}

		ext := normalizeSubtitleExt(c.Ext, c.SubtitleName, u)
		if ext == "" {
			ext = normalizeSubtitleExt(c.Ext, c.Name, u)
		}
		if !isAllowedTextSubtitleExt(ext) {
			continue
		}
		seenURL[u] = struct{}{}

		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = strings.TrimSpace(c.SubtitleName)
		}
		c.Name = name
		c.SubtitleName = name
		candSeasonEp := extractSeasonEp(name)
		if sig.SeasonEp != "" && candSeasonEp != "" && candSeasonEp != sig.SeasonEp {
			// 明确属于其他季/集的字幕直接剔除
			continue
		}

		score := 0

		// 1. 季集匹配
		if sig.SeasonEp != "" && candSeasonEp == sig.SeasonEp {
			score += 50
		}

		// 2. 枪版与残片强降权
		if reCamPenalty.MatchString(name) || reCamZH.MatchString(name) {
			score -= 80
		}

		// 3. 年份匹配
		candYear := extractReleaseYear(name)
		if sig.Year != "" && candYear != "" {
			if candYear == sig.Year {
				score += 30
			} else {
				score -= 45
			}
		}

		// 4. 片源版本对齐
		candTag := strings.TrimSpace(c.ReleaseTag)
		if candTag == "" {
			candTag = extractReleaseTag(name)
		}
		candGroup := detectReleaseGroup(candTag + " " + name)
		versionMatch := false
		if videoGroup != "" && candGroup != "" && videoGroup == candGroup {
			score += 25
			versionMatch = true
		}

		// 5. 语言与格式加权
		langCombined := strings.ToLower(c.Language + " " + name)
		hasSimp := strings.Contains(c.Language, "简") || reSimpZH.MatchString(langCombined)
		hasTrad := strings.Contains(c.Language, "繁") || reTradZH.MatchString(langCombined)
		hasEng := reEngLang.MatchString(langCombined)

		switch {
		case reBilingual.MatchString(langCombined) || (hasSimp && hasEng):
			score += 35
		case hasSimp:
			score += 25
		case hasTrad:
			score += 12
		}

		switch ext {
		case "ass", "ssa":
			score += 12
		case "srt":
			score += 6
		}

		c.URL = u
		c.Ext = ext
		c.ReleaseTag = candTag
		c.VersionMatch = versionMatch
		c.Score = score
		if strings.TrimSpace(c.Language) == "" {
			c.Language = normalizeCandidateLanguage(nil, "", name)
		}
		ranked = append(ranked, c)
	}

	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Score != ranked[j].Score {
			return ranked[i].Score > ranked[j].Score
		}
		if ranked[i].VersionMatch != ranked[j].VersionMatch {
			return ranked[i].VersionMatch
		}
		return ranked[i].Name < ranked[j].Name
	})

	if len(ranked) > maxSearchResults {
		ranked = ranked[:maxSearchResults]
	}
	return ranked
}

func isAllowedSubtitleURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if u.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	allowedDomains := []string{"geilijiasu.com", "xunlei.com", "sandai.net"}
	for _, domain := range allowedDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func ClampOffset(offsetSec float64) float64 {
	if math.IsNaN(offsetSec) || math.IsInf(offsetSec, 0) {
		return 0
	}
	if offsetSec < -60 {
		return -60
	}
	if offsetSec > 60 {
		return 60
	}
	return offsetSec
}

func (s *Service) Search(ctx context.Context, req SearchRequest) (string, []Candidate, error) {
	sig := ExtractMediaSignature(req.Title, req.Filename)
	if y := strings.TrimSpace(req.Year); isValidReleaseYear(y) {
		sig.Year = y
	}
	if se := extractSeasonEp(req.SeasonEp); se != "" {
		sig.SeasonEp = se
	}

	query := strings.TrimSpace(req.KW)
	if query == "" {
		query = cleanTitleText(req.Title, false, sig.Year)
	}
	if query == "" {
		query = cleanTitleText(req.Filename, true, sig.Year)
	}
	if query == "" {
		return "", []Candidate{}, nil
	}

	cacheKey := strings.ToLower(query)
	now := time.Now()
	var rawCandidates []Candidate
	var cacheHit bool

	s.searchMu.RLock()
	if entry, ok := s.searchCache[cacheKey]; ok && now.Before(entry.expiresAt) {
		rawCandidates = append([]Candidate(nil), entry.items...)
		cacheHit = true
	}
	s.searchMu.RUnlock()

	if !cacheHit {
		var firstErr error
		for _, p := range s.providers {
			items, err := p.Search(ctx, query)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				if s.log != nil {
					s.log.Warn("在线字幕搜索源失败", "provider", p.Name(), "query", query, "err", err)
				}
				continue
			}
			rawCandidates = append(rawCandidates, items...)
		}
		if len(rawCandidates) == 0 && firstErr != nil {
			return query, []Candidate{}, firstErr
		}
		s.searchMu.Lock()
		s.searchCache[cacheKey] = searchCacheEntry{
			items:     append([]Candidate(nil), rawCandidates...),
			expiresAt: now.Add(searchCacheTTL),
		}
		s.searchMu.Unlock()
	}

	ranked := ScoreAndRankCandidates(rawCandidates, sig, req.Filename)
	return query, ranked, nil
}

func (s *Service) AdoptOnlineSubtitle(ctx context.Context, req AdoptRequest) (*AdoptedSubtitle, error) {
	rawURL := strings.TrimSpace(req.URL)
	if !isAllowedSubtitleURL(rawURL) {
		return nil, ErrInvalidSubtitleURL
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSubtitleFetch, err)
	}
	httpReq.Header.Set("User-Agent", defaultBrowserUA)

	resp, err := s.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSubtitleFetch, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: HTTP %d", ErrSubtitleFetch, resp.StatusCode)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxSubtitleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSubtitleFetch, err)
	}
	if len(rawBytes) == 0 {
		return nil, fmt.Errorf("%w: 字幕内容为空", ErrSubtitleFetch)
	}
	if len(rawBytes) > maxSubtitleBytes {
		return nil, fmt.Errorf("%w: 字幕文件超过 5MB 上限", ErrSubtitleFetch)
	}

	subNameHint := strings.TrimSpace(req.SubtitleName)
	if subNameHint == "" {
		subNameHint = strings.TrimSpace(req.Name)
	}

	utf8Bytes := quark.DecodeSubtitleToUTF8(rawBytes)
	ext := normalizeSubtitleExt(req.Ext, subNameHint, rawURL)
	if !isAllowedTextSubtitleExt(ext) {
		ext = "srt"
	}

	sum := sha256.Sum256(utf8Bytes)
	contentHash := hex.EncodeToString(sum[:])

	if err := os.MkdirAll(s.cacheDir, 0o700); err != nil {
		return nil, err
	}
	filePath := filepath.Join(s.cacheDir, contentHash[:24]+"."+ext)
	if _, err := os.Stat(filePath); err != nil {
		tmpFile, terr := os.CreateTemp(s.cacheDir, "sub_*.tmp")
		if terr != nil {
			return nil, terr
		}
		tmpName := tmpFile.Name()
		_, werr := tmpFile.Write(utf8Bytes)
		cerr := tmpFile.Close()
		if werr != nil || cerr != nil {
			_ = os.Remove(tmpName)
			if werr != nil {
				return nil, werr
			}
			return nil, cerr
		}
		if rerr := os.Rename(tmpName, filePath); rerr != nil {
			_ = os.Remove(tmpName)
			return nil, rerr
		}
	}

	sig := ExtractMediaSignature(req.Title, req.Filename)
	if sig.NormTitle == "" {
		sig.NormTitle = cleanNormTitle(subNameHint, true, sig.Year)
	}
	if sig.NormTitle == "" {
		sig.NormTitle = contentHash[:16]
	}

	subName := subNameHint
	if subName == "" {
		subName = "online_" + contentHash[:8] + "." + ext
	}
	releaseTag := extractReleaseTag(subName)
	if releaseTag == "" {
		releaseTag = sig.ReleaseTag
	}
	language := strings.TrimSpace(req.Language)
	if language == "" {
		language = normalizeCandidateLanguage(nil, "", subName)
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		provider = "xunlei"
	}

	var offsetSec float64
	if req.OffsetSec != 0 {
		offsetSec = ClampOffset(req.OffsetSec)
	}

	rec, err := s.db.UpsertOnlineSubtitleCache(ctx, &database.OnlineSubtitleCacheRecord{
		NormTitle:    sig.NormTitle,
		Year:         sig.Year,
		SeasonEp:     sig.SeasonEp,
		ReleaseTag:   releaseTag,
		SubtitleName: subName,
		Ext:          ext,
		Language:     language,
		Provider:     provider,
		RemoteURL:    rawURL,
		ContentHash:  contentHash,
		FilePath:     filePath,
		FileSize:     int64(len(utf8Bytes)),
		OffsetSec:    offsetSec,
	})
	if err != nil {
		return nil, err
	}

	return &AdoptedSubtitle{
		ID:           rec.ID,
		SubtitleName: rec.SubtitleName,
		Ext:          rec.Ext,
		Language:     rec.Language,
		ReleaseTag:   rec.ReleaseTag,
		Provider:     rec.Provider,
		OffsetSec:    rec.OffsetSec,
		Content:      string(utf8Bytes),
	}, nil
}

func (s *Service) FindCachedRecommendations(ctx context.Context, title, filename string) ([]CachedRecommendation, error) {
	sig := ExtractMediaSignature(title, filename)
	if sig.NormTitle == "" {
		return []CachedRecommendation{}, nil
	}
	rows, err := s.db.ListOnlineSubtitleCacheByKey(ctx, sig.NormTitle, sig.SeasonEp, 50)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []CachedRecommendation{}, nil
	}

	videoGroup := detectReleaseGroup(sig.ReleaseTag + " " + filename)

	type scoredRec struct {
		rec          CachedRecommendation
		versionMatch bool
		yearMatch    bool
	}
	valid := make([]scoredRec, 0, len(rows))
	for _, r := range rows {
		if strings.TrimSpace(r.FilePath) == "" {
			continue
		}
		if info, serr := os.Stat(r.FilePath); serr != nil || info.IsDir() {
			continue
		}
		candGroup := detectReleaseGroup(r.ReleaseTag + " " + r.SubtitleName)
		vMatch := videoGroup != "" && candGroup != "" && videoGroup == candGroup
		yMatch := sig.Year != "" && r.Year != "" && r.Year == sig.Year

		valid = append(valid, scoredRec{
			rec: CachedRecommendation{
				ID:           r.ID,
				SubtitleName: r.SubtitleName,
				Ext:          r.Ext,
				Language:     r.Language,
				ReleaseTag:   r.ReleaseTag,
				Provider:     r.Provider,
				OffsetSec:    r.OffsetSec,
				UseCount:     r.UseCount,
				VersionMatch: vMatch,
				UpdatedAt:    r.UpdatedAt,
			},
			versionMatch: vMatch,
			yearMatch:    yMatch,
		})
	}

	sort.SliceStable(valid, func(i, j int) bool {
		if valid[i].versionMatch != valid[j].versionMatch {
			return valid[i].versionMatch
		}
		if valid[i].yearMatch != valid[j].yearMatch {
			return valid[i].yearMatch
		}
		if valid[i].rec.UseCount != valid[j].rec.UseCount {
			return valid[i].rec.UseCount > valid[j].rec.UseCount
		}
		return valid[i].rec.UpdatedAt > valid[j].rec.UpdatedAt
	})

	if len(valid) > maxCachedRecs {
		valid = valid[:maxCachedRecs]
	}
	out := make([]CachedRecommendation, len(valid))
	for i := range valid {
		out[i] = valid[i].rec
	}
	return out, nil
}

func (s *Service) ReadCachedContent(ctx context.Context, id int64) (*AdoptedSubtitle, error) {
	if id <= 0 {
		return nil, ErrSubtitleNotFound
	}
	rec, err := s.db.GetOnlineSubtitleCacheByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if rec == nil || strings.TrimSpace(rec.FilePath) == "" {
		return nil, ErrSubtitleNotFound
	}
	data, err := os.ReadFile(rec.FilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrSubtitleNotFound
		}
		return nil, err
	}
	return &AdoptedSubtitle{
		ID:           rec.ID,
		SubtitleName: rec.SubtitleName,
		Ext:          rec.Ext,
		Language:     rec.Language,
		ReleaseTag:   rec.ReleaseTag,
		Provider:     rec.Provider,
		OffsetSec:    rec.OffsetSec,
		Content:      string(data),
	}, nil
}

func (s *Service) UpdateOffset(ctx context.Context, id int64, offsetSec float64) error {
	if id <= 0 {
		return ErrSubtitleNotFound
	}
	rec, err := s.db.GetOnlineSubtitleCacheByID(ctx, id)
	if err != nil {
		return err
	}
	if rec == nil {
		return ErrSubtitleNotFound
	}
	return s.db.UpdateOnlineSubtitleCacheOffset(ctx, id, ClampOffset(offsetSec))
}

func (s *Service) CacheStats(ctx context.Context) (diskBytes int64, diskFiles int, recordCount int) {
	if strings.TrimSpace(s.cacheDir) != "" {
		_ = filepath.WalkDir(s.cacheDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			diskFiles++
			diskBytes += info.Size()
			return nil
		})
	}
	if s.db != nil {
		recordCount, _ = s.db.CountOnlineSubtitleCache(ctx)
	}
	return diskBytes, diskFiles, recordCount
}

func (s *Service) ClearCache(ctx context.Context) error {
	if strings.TrimSpace(s.cacheDir) != "" {
		var firstErr error
		err := filepath.WalkDir(s.cacheDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if d == nil || d.IsDir() {
				return nil
			}
			if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) && firstErr == nil {
				firstErr = rerr
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if firstErr != nil {
			return firstErr
		}
	}
	if s.db != nil {
		if err := s.db.ClearOnlineSubtitleCache(ctx); err != nil {
			return err
		}
	}
	s.searchMu.Lock()
	s.searchCache = make(map[string]searchCacheEntry)
	s.searchMu.Unlock()
	return nil
}
