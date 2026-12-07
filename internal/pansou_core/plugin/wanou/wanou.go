package wanou

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mooncast/internal/pansou_core/model"
	"mooncast/internal/pansou_core/plugin"
	"mooncast/internal/pansou_core/util"
)

const (
	defaultWoggBaseURL = "https://woggpan.888484.xyz"

	// DefaultTimeout 搜索总超时时间
	DefaultTimeout    = 8 * time.Second
	detailPageTimeout = 5 * time.Second
	detailCacheTTL    = 30 * time.Minute
	maxDetailPages    = 8
	detailConcurrency = 4

	// HTTP连接池配置
	MaxIdleConns        = 200
	MaxIdleConnsPerHost = 50
	MaxConnsPerHost     = 100
	IdleConnTimeout     = 90 * time.Second

	chrome120UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
)

// 性能统计（原子操作）
var (
	searchRequests  int64 = 0
	totalSearchTime int64 = 0 // 纳秒
)

func init() {
	plugin.RegisterGlobalPlugin(NewWanouPlugin())
}

// 预编译的正则表达式
var (
	// 搜索页与详情页 HTML 解析正则
	anchorTagRegex   = regexp.MustCompile(`(?is)<a\b[^>]*?/voddetail/(\d+)\.html[^>]*>`)
	anchorTitleRegex = regexp.MustCompile(`(?is)\btitle\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	detailTitleRegex = regexp.MustCompile(`(?is)<h1[^>]*>([^<]+)</h1>`)
	remarksRegex     = regexp.MustCompile(`(?is)备注：\s*</span>\s*<div[^>]*class=["'][^"']*video-info-item[^"']*["'][^>]*>\s*([^<]+)`)
	yearLabelRegex   = regexp.MustCompile(`(?is)(?:年份|年代)[：:]\s*</span>\s*(?:<[^>]+>\s*)*((?:19[5-9]\d|20[0-3]\d))`)
	yearLinkRegex    = regexp.MustCompile(`(?is)<a[^>]*>\s*((?:19[5-9]\d|20[0-3]\d))\s*</a>`)
	yearAuxRegex     = regexp.MustCompile(`(?is)<div[^>]*class=["'][^"']*video-info-aux[^"']*["'][^>]*>.*?((?:19[5-9]\d|20[0-3]\d))`)

	// 密码提取正则表达式
	passwordRegex = regexp.MustCompile(`[?&]pwd=([0-9a-zA-Z]+)`)

	// 常见网盘链接的正则表达式
	quarkLinkRegex  = regexp.MustCompile(`https?://pan\.quark\.cn/s/[0-9a-zA-Z]+(\?pwd=[0-9a-zA-Z]+)?`)
	ucLinkRegex     = regexp.MustCompile(`https?://drive\.uc\.cn/s/[0-9a-zA-Z]+(\?[^"'\s<>]*)?`)
	baiduLinkRegex  = regexp.MustCompile(`https?://pan\.baidu\.com/s/[0-9a-zA-Z_\-]+(\?pwd=[0-9a-zA-Z]+)?`)
	aliyunLinkRegex = regexp.MustCompile(`https?://(www\.)?(aliyundrive\.com|alipan\.com)/s/[0-9a-zA-Z]+`)
	xunleiLinkRegex = regexp.MustCompile(`https?://pan\.xunlei\.com/s/[0-9a-zA-Z_\-]+(\?pwd=[0-9a-zA-Z]+)?`)
	tianyiLinkRegex = regexp.MustCompile(`https?://cloud\.189\.cn/t/[0-9a-zA-Z]+`)
	link115Regex    = regexp.MustCompile(`https?://115\.com/s/[0-9a-zA-Z]+`)
	mobileLinkRegex = regexp.MustCompile(`https?://caiyun\.feixin\.10086\.cn/[0-9a-zA-Z]+`)
	link123Regex    = regexp.MustCompile(`https?://123pan\.com/s/[0-9a-zA-Z]+`)
	pikpakLinkRegex = regexp.MustCompile(`https?://mypikpak\.com/s/[0-9a-zA-Z]+`)
	magnetLinkRegex = regexp.MustCompile(`magnet:\?xt=urn:btih:[0-9a-fA-F]{40}`)
	ed2kLinkRegex   = regexp.MustCompile(`ed2k://\|file\|[^|"<>\r\n]+\|\d+\|[0-9a-fA-F]{32}\|/`)

	linkPatterns = []struct {
		linkType string
		regex    *regexp.Regexp
	}{
		{linkType: "quark", regex: quarkLinkRegex},
		{linkType: "uc", regex: ucLinkRegex},
		{linkType: "baidu", regex: baiduLinkRegex},
		{linkType: "aliyun", regex: aliyunLinkRegex},
		{linkType: "xunlei", regex: xunleiLinkRegex},
		{linkType: "tianyi", regex: tianyiLinkRegex},
		{linkType: "115", regex: link115Regex},
		{linkType: "mobile", regex: mobileLinkRegex},
		{linkType: "123", regex: link123Regex},
		{linkType: "pikpak", regex: pikpakLinkRegex},
		{linkType: "magnet", regex: magnetLinkRegex},
		{linkType: "ed2k", regex: ed2kLinkRegex},
	}
)

type searchHit struct {
	vodID string
	title string
}

type cachedDetail struct {
	title    string
	remarks  string
	year     string
	links    []model.Link
	cachedAt time.Time
}

// WanouAsyncPlugin Wanou异步插件
type WanouAsyncPlugin struct {
	*plugin.BaseAsyncPlugin
	optimizedClient *http.Client
	detailCache     sync.Map
}

// createOptimizedHTTPClient 创建优化的HTTP客户端
func createOptimizedHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:               util.ProxyFuncForTransport(),
		MaxIdleConns:        MaxIdleConns,
		MaxIdleConnsPerHost: MaxIdleConnsPerHost,
		MaxConnsPerHost:     MaxConnsPerHost,
		IdleConnTimeout:     IdleConnTimeout,
		DisableKeepAlives:   false,
	}

	return &http.Client{
		Transport: transport,
		Timeout:   DefaultTimeout,
	}
}

// NewWanouPlugin 创建新的Wanou异步插件
func NewWanouPlugin() *WanouAsyncPlugin {
	return &WanouAsyncPlugin{
		BaseAsyncPlugin: plugin.NewBaseAsyncPlugin("wanou", 1),
		optimizedClient: createOptimizedHTTPClient(),
	}
}

func getBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("WOGG_BASE_URL")), "/"); v != "" {
		return v
	}
	return defaultWoggBaseURL
}

func setHTMLHeaders(req *http.Request, baseURL string) {
	req.Header.Set("User-Agent", chrome120UA)
	req.Header.Set("Referer", baseURL+"/")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
}

// Search 同步搜索接口
func (p *WanouAsyncPlugin) Search(keyword string, ext map[string]interface{}) ([]model.SearchResult, error) {
	result, err := p.SearchWithResult(keyword, ext)
	if err != nil {
		return nil, err
	}
	return result.Results, nil
}

// SearchWithResult 带结果统计的搜索接口
func (p *WanouAsyncPlugin) SearchWithResult(keyword string, ext map[string]interface{}) (model.PluginSearchResult, error) {
	return p.AsyncSearchWithResult(keyword, p.searchImpl, p.MainCacheKey, ext)
}

// searchImpl 搜索实现
func (p *WanouAsyncPlugin) searchImpl(client *http.Client, keyword string, ext map[string]interface{}) ([]model.SearchResult, error) {
	start := time.Now()
	atomic.AddInt64(&searchRequests, 1)
	defer func() {
		duration := time.Since(start).Nanoseconds()
		atomic.AddInt64(&totalSearchTime, duration)
	}()

	trimmedKW := strings.TrimSpace(keyword)
	if trimmedKW == "" {
		return nil, nil
	}

	if p.optimizedClient != nil {
		client = p.optimizedClient
	}

	baseURL := getBaseURL()
	searchURL := fmt.Sprintf("%s/index.php/vodsearch/-------------.html?wd=%s", baseURL, url.QueryEscape(trimmedKW))

	parentCtx := plugin.ContextFromExt(ext)
	ctx, cancel := context.WithTimeout(parentCtx, DefaultTimeout)
	defer cancel()

	body, err := p.fetchHTML(ctx, client, searchURL, baseURL)
	if err != nil {
		return nil, fmt.Errorf("[%s] 搜索请求失败: %w", p.Name(), err)
	}

	hits := parseSearchHits(body)
	if len(hits) == 0 {
		return nil, nil
	}

	results := make([]model.SearchResult, len(hits))
	valid := make([]bool, len(hits))

	sem := make(chan struct{}, detailConcurrency)
	var wg sync.WaitGroup

	for i, hit := range hits {
		wg.Add(1)
		go func(idx int, h searchHit) {
			defer wg.Done()

			detail, ok := p.loadDetailFromCache(baseURL, h.vodID)
			if !ok {
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				fetched, fetchErr := p.fetchAndCacheDetail(ctx, client, baseURL, h)
				<-sem
				if fetchErr != nil {
					return
				}
				detail = fetched
			}

			res := p.buildSearchResult(h, detail)
			if res.Title != "" && len(res.Links) > 0 {
				results[idx] = res
				valid[idx] = true
			}
		}(i, hit)
	}

	wg.Wait()

	var finalResults []model.SearchResult
	for i := range results {
		if valid[i] {
			finalResults = append(finalResults, results[i])
		}
	}
	return finalResults, nil
}

func (p *WanouAsyncPlugin) fetchHTML(ctx context.Context, client *http.Client, targetURL, baseURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	setHTMLHeaders(req, baseURL)

	resp, err := p.doRequestWithRetry(req, client)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := util.ReadAllLimited(resp.Body, util.MaxUpstreamResponseBytes)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func parseSearchHits(htmlBody string) []searchHit {
	matches := anchorTagRegex.FindAllStringSubmatch(htmlBody, -1)
	if len(matches) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, maxDetailPages)
	var hits []searchHit

	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		vodID := m[1]
		if _, exists := seen[vodID]; exists {
			continue
		}

		tm := anchorTitleRegex.FindStringSubmatch(m[0])
		if len(tm) < 2 {
			continue
		}
		rawTitle := tm[1]
		if rawTitle == "" && len(tm) > 2 {
			rawTitle = tm[2]
		}
		title := strings.TrimSpace(html.UnescapeString(rawTitle))
		if title == "" || strings.HasPrefix(title, "下载") {
			continue
		}

		seen[vodID] = struct{}{}
		hits = append(hits, searchHit{
			vodID: vodID,
			title: title,
		})
		if len(hits) >= maxDetailPages {
			break
		}
	}
	return hits
}

func detailCacheKey(baseURL, vodID string) string {
	return baseURL + "|" + vodID
}

func (p *WanouAsyncPlugin) loadDetailFromCache(baseURL, vodID string) (cachedDetail, bool) {
	key := detailCacheKey(baseURL, vodID)
	v, ok := p.detailCache.Load(key)
	if !ok {
		return cachedDetail{}, false
	}
	entry, ok := v.(cachedDetail)
	if !ok || time.Since(entry.cachedAt) >= detailCacheTTL {
		p.detailCache.Delete(key)
		return cachedDetail{}, false
	}
	return entry, true
}

func (p *WanouAsyncPlugin) fetchAndCacheDetail(ctx context.Context, client *http.Client, baseURL string, hit searchHit) (cachedDetail, error) {
	detailURL := fmt.Sprintf("%s/voddetail/%s.html", baseURL, hit.vodID)
	detailCtx, cancel := context.WithTimeout(ctx, detailPageTimeout)
	defer cancel()

	body, err := p.fetchHTML(detailCtx, client, detailURL, baseURL)
	if err != nil {
		return cachedDetail{}, err
	}

	detail := p.parseDetailPage(body, hit.title)
	p.detailCache.Store(detailCacheKey(baseURL, hit.vodID), detail)
	return detail, nil
}

func (p *WanouAsyncPlugin) parseDetailPage(htmlBody, fallbackTitle string) cachedDetail {
	title := ""
	if m := detailTitleRegex.FindStringSubmatch(htmlBody); len(m) > 1 {
		title = strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if title == "" {
		title = fallbackTitle
	}

	remarks := ""
	if m := remarksRegex.FindStringSubmatch(htmlBody); len(m) > 1 {
		remarks = strings.TrimSpace(html.UnescapeString(m[1]))
	}

	year := extractYear(htmlBody)
	links := p.extractUniqueLinks(htmlBody)

	return cachedDetail{
		title:    title,
		remarks:  remarks,
		year:     year,
		links:    links,
		cachedAt: time.Now(),
	}
}

func extractYear(htmlBody string) string {
	for _, re := range []*regexp.Regexp{yearLabelRegex, yearLinkRegex, yearAuxRegex} {
		if m := re.FindStringSubmatch(htmlBody); len(m) > 1 {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

func normalizeLinkKey(rawURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if strings.HasPrefix(trimmed, "magnet:") || strings.HasPrefix(trimmed, "ed2k:") {
		return trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	q := parsed.Query()
	if q.Has("pwd") {
		q.Del("pwd")
		parsed.RawQuery = q.Encode()
	}
	return parsed.String()
}

func (p *WanouAsyncPlugin) extractUniqueLinks(htmlBody string) []model.Link {
	var links []model.Link
	seenIdx := make(map[string]int)

	for _, pat := range linkPatterns {
		matches := pat.regex.FindAllString(htmlBody, -1)
		for _, raw := range matches {
			urlStr := strings.TrimRight(strings.TrimSpace(html.UnescapeString(raw)), "/")
			if urlStr == "" {
				continue
			}
			key := normalizeLinkKey(urlStr)
			password := p.extractPassword(urlStr)

			if idx, exists := seenIdx[key]; exists {
				if links[idx].Password == "" && password != "" {
					links[idx].URL = urlStr
					links[idx].Password = password
				}
				continue
			}

			seenIdx[key] = len(links)
			links = append(links, model.Link{
				Type:     pat.linkType,
				URL:      urlStr,
				Password: password,
			})
		}
	}

	return links
}

func (p *WanouAsyncPlugin) buildSearchResult(hit searchHit, detail cachedDetail) model.SearchResult {
	title := strings.TrimSpace(detail.title)
	if title == "" {
		title = hit.title
	}
	if title == "" {
		return model.SearchResult{}
	}
	if detail.remarks != "" && !strings.Contains(title, detail.remarks) {
		title = fmt.Sprintf("%s [%s]", title, detail.remarks)
	}

	var contentParts []string
	if detail.year != "" {
		contentParts = append(contentParts, fmt.Sprintf("年份: %s", detail.year))
	}
	if detail.remarks != "" {
		contentParts = append(contentParts, fmt.Sprintf("状态: %s", detail.remarks))
	}

	var tags []string
	if detail.year != "" {
		tags = append(tags, detail.year)
	}

	linksCopy := append([]model.Link(nil), detail.links...)

	return model.SearchResult{
		UniqueID: fmt.Sprintf("%s-%s", p.Name(), hit.vodID),
		Title:    title,
		Content:  strings.Join(contentParts, " | "),
		Links:    linksCopy,
		Tags:     tags,
		Channel:  "",
		Datetime: time.Time{},
	}
}

// extractPassword 从URL中提取密码
func (p *WanouAsyncPlugin) extractPassword(urlStr string) string {
	matches := passwordRegex.FindStringSubmatch(urlStr)
	if len(matches) > 1 {
		return matches[1]
	}
	return ""
}

// doRequestWithRetry 带重试的HTTP请求
func (p *WanouAsyncPlugin) doRequestWithRetry(req *http.Request, client *http.Client) (*http.Response, error) {
	maxRetries := 2
	var lastErr error

	for i := 0; i < maxRetries; i++ {
		attemptReq := req.Clone(req.Context())
		resp, err := client.Do(attemptReq)
		if err == nil {
			if resp.StatusCode == http.StatusOK {
				return resp, nil
			}
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP状态码: %d", resp.StatusCode)
		} else {
			lastErr = err
		}

		if i < maxRetries-1 {
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	return nil, fmt.Errorf("[%s] 请求失败，重试%d次后仍失败: %w", p.Name(), maxRetries, lastErr)
}

// GetPerformanceStats 获取性能统计信息
func (p *WanouAsyncPlugin) GetPerformanceStats() map[string]interface{} {
	totalRequests := atomic.LoadInt64(&searchRequests)
	totalTime := atomic.LoadInt64(&totalSearchTime)

	var avgTime float64
	if totalRequests > 0 {
		avgTime = float64(totalTime) / float64(totalRequests) / 1e6 // 转换为毫秒
	}

	return map[string]interface{}{
		"search_requests":      totalRequests,
		"avg_search_time_ms":   avgTime,
		"total_search_time_ns": totalTime,
	}
}
