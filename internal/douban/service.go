package douban

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"mooncast/internal/httpx"
)

const (
	frodoAPI     = "https://frodo.douban.com/api/v2"
	frodoAPIKey  = "0ac44ae016490db2204ce0a042db2916"
	frodoUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/53.0.2785.143 Safari/537.36 MicroMessenger/7.0.9.501 NetType/WIFI MiniProgramEnv/Windows WindowsWechat"
	frodoReferer = "https://servicewechat.com/wx2f9b06c1de1ccfca/84/page-frame.html"

	posterUA      = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"
	posterReferer = "https://movie.douban.com/"

	pageSize           = 24
	cacheOKTTL         = 30 * time.Minute
	cacheStaleRetryTTL = 2 * time.Minute
	maxFetchAttempts   = 2
)

var reYear4 = regexp.MustCompile(`\b(19|20)\d{2}\b`)

type Tab struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var defaultTabs = []Tab{
	{ID: "tv_hot", Name: "热播剧集"},
	{ID: "movie_hot", Name: "热播电影"},
	{ID: "show_hot", Name: "热播综艺"},
	{ID: "tv_animation", Name: "热门动漫"},
	{ID: "tv_chinese_best_weekly", Name: "华语口碑剧"},
	{ID: "tv_global_best_weekly", Name: "全球口碑剧"},
	{ID: "movie_weekly_best", Name: "一周口碑电影"},
	{ID: "tv_domestic", Name: "国产剧"},
	{ID: "tv_american", Name: "欧美剧"},
	{ID: "tv_japanese", Name: "日剧"},
	{ID: "tv_korean", Name: "韩剧"},
	{ID: "tv_documentary", Name: "纪录片"},
}

type Item struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	PosterURL string  `json:"poster_url"`
	Rating    float64 `json:"rating"`
	Remarks   string  `json:"remarks"`
	Year      string  `json:"year"`
	Subtitle  string  `json:"subtitle"`
	MediaType string  `json:"media_type"`
}

type CategoryResult struct {
	TabID   string `json:"tab_id"`
	Page    int    `json:"page"`
	Total   int    `json:"total"`
	HasMore bool   `json:"has_more"`
	Items   []Item `json:"items"`
}

type HomeResponse struct {
	Tabs      []Tab          `json:"tabs"`
	ActiveTab string         `json:"active_tab"`
	Category  CategoryResult `json:"category"`
}

type cacheEntry struct {
	res       *CategoryResult
	expiresAt time.Time
}

type diskCachePayload struct {
	SavedAt int64           `json:"saved_at"`
	Result  *CategoryResult `json:"result"`
}

type inflightCall struct {
	wg  sync.WaitGroup
	res *CategoryResult
	err error
}

type Service struct {
	http        *http.Client
	posterHTTP  *http.Client
	apiBase     string
	posterDir   string
	cacheDir    string
	log         *slog.Logger
	posterGroup singleflight.Group

	mu       sync.RWMutex
	cache    map[string]cacheEntry
	inflight map[string]*inflightCall
}

func NewService(dataDir string, log *slog.Logger) *Service {
	pDir := filepath.Join(dataDir, "posters", "douban")
	cDir := filepath.Join(dataDir, "cache", "douban")
	_ = os.MkdirAll(pDir, 0o700)
	_ = os.MkdirAll(cDir, 0o700)
	if removed := httpx.PurgeInvalidPosterFiles(pDir); removed > 0 && log != nil {
		log.Info("douban startup purged invalid poster cache files", "count", removed)
	}
	return &Service{
		http:       httpx.NewClient(httpx.ClientOptions{Timeout: 10 * time.Second}),
		posterHTTP: httpx.NewBrowserTLSClient(httpx.ClientOptions{Timeout: 6 * time.Second}),
		apiBase:    frodoAPI,
		posterDir:  pDir,
		cacheDir:   cDir,
		log:        log,
		cache:      make(map[string]cacheEntry, 64),
		inflight:   make(map[string]*inflightCall, 16),
	}
}

func (s *Service) Tabs() []Tab {
	out := make([]Tab, len(defaultTabs))
	copy(out, defaultTabs)
	return out
}

func (s *Service) Home(ctx context.Context) (*HomeResponse, error) {
	cat, err := s.Category(ctx, "tv_hot", 1)
	if err != nil {
		return nil, err
	}
	return &HomeResponse{
		Tabs:      s.Tabs(),
		ActiveTab: "tv_hot",
		Category:  *cat,
	}, nil
}

func (s *Service) Category(ctx context.Context, tabID string, page int) (*CategoryResult, error) {
	tid := strings.TrimSpace(tabID)
	if tid == "" {
		tid = "tv_hot"
	}
	validTab := false
	for _, t := range defaultTabs {
		if t.ID == tid {
			validTab = true
			break
		}
	}
	if !validTab {
		tid = "tv_hot"
	}
	if page < 1 {
		page = 1
	}

	cKey := fmt.Sprintf("%s:%d", tid, page)
	now := time.Now()

	// 1. 先查内存缓存；同时保留已过期但有效的旧数据作为 stale-if-error 兜底
	var stale *CategoryResult
	s.mu.RLock()
	ent, ok := s.cache[cKey]
	s.mu.RUnlock()
	if ok && ent.res != nil && len(ent.res.Items) > 0 {
		if now.Before(ent.expiresAt) {
			return ent.res, nil
		}
		stale = ent.res
	}

	// 2. 内存无命中时查磁盘缓存（服务重启后也能秒出首页）
	if stale == nil {
		if diskRes, fresh := s.loadDiskCache(tid, page, now); diskRes != nil && len(diskRes.Items) > 0 {
			if fresh {
				s.putCache(cKey, diskRes, cacheOKTTL)
				return diskRes, nil
			}
			stale = diskRes
		}
	}

	// 3. 并发合并（singleflight）：同榜单同页并发请求只向上游发出 1 次调用，防缓存击穿和豆瓣限流
	s.mu.Lock()
	if call, running := s.inflight[cKey]; running {
		s.mu.Unlock()
		call.wg.Wait()
		return call.res, call.err
	}
	call := &inflightCall{}
	call.wg.Add(1)
	s.inflight[cKey] = call
	s.mu.Unlock()

	defer func() {
		call.wg.Done()
		s.mu.Lock()
		delete(s.inflight, cKey)
		s.mu.Unlock()
	}()

	// 使用独立超时上下文，避免首个客户端取消导致所有合并等待的请求一起失败
	fetchCtx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
	defer cancel()

	parsed, err := s.fetchCategoryWithRetry(fetchCtx, tid, page)
	if err == nil && parsed != nil && len(parsed.Items) > 0 {
		s.putCache(cKey, parsed, cacheOKTTL)
		s.saveDiskCache(tid, page, parsed)
		call.res, call.err = parsed, nil
		return parsed, nil
	}

	// 4. 上游超时 / 限流 / 返回空数据时：绝不写入 60s 空列表毒缓存！
	//    有旧数据则直接回退旧榜单（延长 2 分钟冷却后再尝试刷新），保证首页永不白屏报错
	if stale != nil && len(stale.Items) > 0 {
		s.putCache(cKey, stale, cacheStaleRetryTTL)
		if s.log != nil {
			s.log.Warn("获取豆瓣榜单失败，已回退旧缓存兜底", "tab", tid, "page", page, "items", len(stale.Items), "err", err)
		}
		call.res, call.err = stale, nil
		return stale, nil
	}

	if s.log != nil {
		s.log.Warn("获取豆瓣榜单失败且无可用缓存", "tab", tid, "page", page, "err", err)
	}
	if err != nil {
		call.res, call.err = nil, err
		return nil, err
	}
	empty := &CategoryResult{TabID: tid, Page: page, Items: []Item{}}
	call.res, call.err = empty, nil
	return empty, nil
}

func (s *Service) fetchCategoryWithRetry(ctx context.Context, tid string, page int) (*CategoryResult, error) {
	start := (page - 1) * pageSize
	base := strings.TrimRight(s.apiBase, "/")
	if base == "" {
		base = frodoAPI
	}
	apiURL := fmt.Sprintf(
		"%s/subject_collection/%s/items?start=%d&count=%d&apikey=%s",
		base, url.PathEscape(tid), start, pageSize, frodoAPIKey,
	)

	var lastErr error
	for attempt := 0; attempt < maxFetchAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return nil, err
		}
		if base == frodoAPI {
			req.Host = "frodo.douban.com"
		}
		req.Header.Set("Referer", frodoReferer)
		req.Header.Set("User-Agent", frodoUA)
		req.Header.Set("Accept", "application/json")

		resp, body, err := httpx.Execute(s.http, req, 4<<20)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("douban HTTP %d", resp.StatusCode)
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				continue
			}
			return nil, lastErr
		}
		parsed := parseCollection(tid, page, start, body)
		return parsed, nil
	}
	return nil, lastErr
}

func walkRegularFiles(dir string) (diskBytes int64, diskFiles int, latestMod int64) {
	if strings.TrimSpace(dir) == "" {
		return 0, 0, 0
	}
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		diskFiles++
		diskBytes += info.Size()
		if mt := info.ModTime().Unix(); mt > latestMod {
			latestMod = mt
		}
		return nil
	})
	return diskBytes, diskFiles, latestMod
}

func clearRegularFilesInDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	var firstErr error
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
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
	return firstErr
}

// ListCacheStats 返回豆瓣榜单磁盘与内存缓存统计信息。
func (s *Service) ListCacheStats() (diskBytes int64, diskFiles int, memCount int, updatedAt int64) {
	if s == nil {
		return 0, 0, 0, 0
	}
	s.mu.RLock()
	memCount = len(s.cache)
	s.mu.RUnlock()
	diskBytes, diskFiles, updatedAt = walkRegularFiles(s.cacheDir)
	return diskBytes, diskFiles, memCount, updatedAt
}

// ClearListCache 仅清空豆瓣榜单内存缓存与榜单磁盘 JSON 文件，绝不触碰海报缓存目录。
func (s *Service) ClearListCache() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.cache = make(map[string]cacheEntry, 64)
	s.mu.Unlock()
	return clearRegularFilesInDir(s.cacheDir)
}

// PosterCacheStats 返回豆瓣海报缓存目录的磁盘占用统计。
func (s *Service) PosterCacheStats() (diskBytes int64, diskFiles int) {
	if s == nil {
		return 0, 0
	}
	diskBytes, diskFiles, _ = walkRegularFiles(s.posterDir)
	return diskBytes, diskFiles
}

// ClearPosterCacheProtected 清理豆瓣海报缓存文件，跳过 protectedNames 白名单中的文件。
func (s *Service) ClearPosterCacheProtected(protectedNames map[string]struct{}) (deleted int, kept int, err error) {
	if s == nil || strings.TrimSpace(s.posterDir) == "" {
		return 0, 0, nil
	}
	var firstErr error
	walkErr := filepath.WalkDir(s.posterDir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			if os.IsNotExist(werr) {
				return nil
			}
			return werr
		}
		if d == nil || d.IsDir() {
			return nil
		}
		if len(protectedNames) > 0 {
			if _, ok := protectedNames[d.Name()]; ok && !httpx.IsPoisonedWebFile(path) {
				kept++
				return nil
			}
		}
		if rerr := os.Remove(path); rerr != nil {
			if !os.IsNotExist(rerr) && firstErr == nil {
				firstErr = rerr
			}
			return nil
		}
		deleted++
		return nil
	})
	if walkErr != nil && !os.IsNotExist(walkErr) {
		return deleted, kept, walkErr
	}
	return deleted, kept, firstErr
}

// ClearPosterCache 仅清空豆瓣海报缓存文件，绝不触碰榜单缓存。
func (s *Service) ClearPosterCache() error {
	if s == nil {
		return nil
	}
	_, _, err := s.ClearPosterCacheProtected(nil)
	return err
}

func (s *Service) diskCachePath(tid string, page int) string {
	if s.cacheDir == "" {
		return ""
	}
	return filepath.Join(s.cacheDir, fmt.Sprintf("%s_p%d.json", tid, page))
}

func (s *Service) loadDiskCache(tid string, page int, now time.Time) (*CategoryResult, bool) {
	p := s.diskCachePath(tid, page)
	if p == "" {
		return nil, false
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	var payload diskCachePayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Result == nil || len(payload.Result.Items) == 0 {
		return nil, false
	}
	savedAt := time.Unix(payload.SavedAt, 0)
	fresh := payload.SavedAt > 0 && now.Sub(savedAt) < cacheOKTTL
	return payload.Result, fresh
}

func (s *Service) saveDiskCache(tid string, page int, res *CategoryResult) {
	p := s.diskCachePath(tid, page)
	if p == "" || res == nil || len(res.Items) == 0 {
		return
	}
	raw, err := json.Marshal(diskCachePayload{
		SavedAt: time.Now().Unix(),
		Result:  res,
	})
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

func (s *Service) putCache(key string, res *CategoryResult, ttl time.Duration) {
	if res == nil || len(res.Items) == 0 {
		return
	}
	now := time.Now()
	s.mu.Lock()
	if len(s.cache) >= 200 {
		for k, v := range s.cache {
			if now.After(v.expiresAt) {
				delete(s.cache, k)
			}
		}
		if len(s.cache) >= 200 {
			s.cache = make(map[string]cacheEntry, 64)
		}
	}
	s.cache[key] = cacheEntry{res: res, expiresAt: now.Add(ttl)}
	s.mu.Unlock()
}

type frodoCollectionResp struct {
	Total                  int             `json:"total"`
	SubjectCollectionItems []frodoRawEntry `json:"subject_collection_items"`
	Items                  []frodoRawEntry `json:"items"`
}

type frodoRawEntry struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Type         string `json:"type"`
	ItemType     string `json:"item_type"`
	CardSubtitle string `json:"card_subtitle"`
	EpisodesInfo string `json:"episodes_info"`
	Year         string `json:"year"`
	CoverURL     string `json:"cover_url"`
	Pic          *struct {
		Normal string `json:"normal"`
		Large  string `json:"large"`
	} `json:"pic"`
	Cover *struct {
		URL string `json:"url"`
	} `json:"cover"`
	Rating *struct {
		Value float64 `json:"value"`
	} `json:"rating"`
}

func parseCollection(tabID string, page, start int, body []byte) *CategoryResult {
	var raw frodoCollectionResp
	_ = json.Unmarshal(body, &raw)

	entries := raw.SubjectCollectionItems
	if len(entries) == 0 {
		entries = raw.Items
	}

	items := make([]Item, 0, len(entries))
	for _, it := range entries {
		id := strings.TrimSpace(it.ID)
		title := strings.TrimSpace(it.Title)
		if id == "" || title == "" {
			continue
		}
		tp := strings.ToLower(strings.TrimSpace(it.Type))
		if tp == "" {
			tp = strings.ToLower(strings.TrimSpace(it.ItemType))
		}
		if tp == "playlist" || tp == "ad" || tp == "ads" {
			continue
		}

		picURL := ""
		if it.Pic != nil {
			picURL = strings.TrimSpace(it.Pic.Normal)
			if picURL == "" {
				picURL = strings.TrimSpace(it.Pic.Large)
			}
		}
		if picURL == "" {
			picURL = strings.TrimSpace(it.CoverURL)
		}
		if picURL == "" && it.Cover != nil {
			picURL = strings.TrimSpace(it.Cover.URL)
		}
		if picURL == "" {
			continue
		}

		var rating float64
		if it.Rating != nil && it.Rating.Value > 0 {
			rating = it.Rating.Value
		}

		year := strings.TrimSpace(it.Year)
		if year == "" {
			year = reYear4.FindString(it.CardSubtitle)
		}
		mt := "tv"
		if strings.HasPrefix(tabID, "movie_") || tp == "movie" {
			mt = "movie"
		}

		items = append(items, Item{
			ID:        id,
			Title:     title,
			PosterURL: "/api/v1/douban/poster?u=" + url.QueryEscape(picURL),
			Rating:    rating,
			Remarks:   strings.TrimSpace(it.EpisodesInfo),
			Year:      year,
			Subtitle:  strings.TrimSpace(it.CardSubtitle),
			MediaType: mt,
		})
	}

	hasMore := false
	if raw.Total > 0 {
		hasMore = start+len(entries) < raw.Total
	} else {
		hasMore = len(entries) >= pageSize
	}

	return &CategoryResult{
		TabID:   tabID,
		Page:    page,
		Total:   raw.Total,
		HasMore: hasMore,
		Items:   items,
	}
}

func isAllowedDoubanPosterURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return httpx.IsDoubanPosterHost(u.Hostname())
}

// PosterCacheFilename 计算豆瓣海报 URL 对应的本地缓存文件名（与 ServePoster 保持一致）。
func PosterCacheFilename(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	sum := sha1.Sum([]byte(rawURL))
	return hex.EncodeToString(sum[:]) + ".jpg"
}

type fetchedPoster struct {
	data        []byte
	contentType string
}

func (s *Service) posterClient() *http.Client {
	if s.posterHTTP != nil {
		return s.posterHTTP
	}
	return s.http
}

func (s *Service) fetchPosterImage(ctx context.Context, rawURL string) (*fetchedPoster, error) {
	candidates := httpx.DoubanPosterCandidates(rawURL)
	client := s.posterClient()
	var lastErr error

	for _, candidate := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, candidate, nil)
		if err != nil {
			lastErr = err
			continue
		}
		httpx.ApplyDoubanPosterHeaders(req, posterUA, posterReferer)

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("upstream status %d on %s", resp.StatusCode, candidate)
			continue
		}
		if rerr != nil || len(data) == 0 {
			lastErr = fmt.Errorf("empty poster body on %s", candidate)
			continue
		}
		detected := httpx.DetectImageContentType(data)
		if detected == "" {
			if s.log != nil {
				s.log.Warn("douban poster blocked or non-image response",
					"candidate", candidate,
					"status", resp.StatusCode,
					"resp_ct", resp.Header.Get("Content-Type"),
					"bytes", len(data))
			}
			lastErr = fmt.Errorf("non-image response on %s (%s)", candidate, resp.Header.Get("Content-Type"))
			continue
		}
		return &fetchedPoster{data: data, contentType: detected}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("poster unavailable")
	}
	return nil, lastErr
}

func writePosterResponse(w http.ResponseWriter, data []byte, contentType string) {
	if contentType == "" {
		contentType = httpx.DetectImageContentType(data)
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (s *Service) ServePoster(w http.ResponseWriter, r *http.Request, rawURL string) {
	if !isAllowedDoubanPosterURL(rawURL) {
		http.Error(w, "invalid poster host", http.StatusBadRequest)
		return
	}
	cachePath := filepath.Join(s.posterDir, PosterCacheFilename(rawURL))
	if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
		if detected := httpx.DetectImageContentType(data); detected != "" {
			writePosterResponse(w, data, detected)
			return
		}
		if s.log != nil {
			s.log.Warn("removing poisoned douban poster cache on hit", "file", filepath.Base(cachePath), "bytes", len(data))
		}
		_ = os.Remove(cachePath)
	}

	val, err, _ := s.posterGroup.Do(cachePath, func() (any, error) {
		if data, rerr := os.ReadFile(cachePath); rerr == nil && len(data) > 0 {
			if detected := httpx.DetectImageContentType(data); detected != "" {
				return &fetchedPoster{data: data, contentType: detected}, nil
			}
			_ = os.Remove(cachePath)
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 18*time.Second)
		defer cancel()

		res, ferr := s.fetchPosterImage(fetchCtx, rawURL)
		if ferr != nil {
			return nil, ferr
		}
		if werr := httpx.WriteFileAtomic(cachePath, res.data, 0o600); werr != nil && s.log != nil {
			s.log.Warn("write douban poster cache failed", "file", filepath.Base(cachePath), "err", werr)
		}
		return res, nil
	})
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "poster unavailable", http.StatusBadGateway)
		return
	}
	res := val.(*fetchedPoster)
	writePosterResponse(w, res.data, res.contentType)
}
