package pansou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"mooncast/internal/database"
	"mooncast/internal/logger"
	"mooncast/internal/netutil"
	psconfig "mooncast/internal/pansou_core/config"
	"mooncast/internal/pansou_core/model"
	psplugin "mooncast/internal/pansou_core/plugin"
	psservice "mooncast/internal/pansou_core/service"
	psutil "mooncast/internal/pansou_core/util"
	"mooncast/internal/pansou_core/util/cache"
)

type SearchItem struct {
	URL              string   `json:"url"`
	Password         string   `json:"password"`
	Title            string   `json:"title"`
	Source           string   `json:"source"`
	Datetime         string   `json:"datetime"`
	Tags             []string `json:"tags"`
	Score            int      `json:"score"`
	EpisodeCount     int      `json:"episode_count,omitempty"`
	SeasonSpan       int      `json:"season_span,omitempty"`
	ShareSize        int64    `json:"share_size,omitempty"`
	UnitSizeBytes    int64    `json:"unit_size_bytes,omitempty"`
	VideoTier        int      `json:"-"`
	TitleMatchTier   int      `json:"-"`
	IsShortDrama     bool     `json:"-"`
	Verified         bool     `json:"verified"`
	CheckStatus      string   `json:"check_status,omitempty"`
	sizeBoostApplied bool
	sizeBoostDelta   int
}

type SearchStats struct {
	Total           int    `json:"total"`
	PluginCount     int    `json:"plugin_count"`
	ChannelCount    int    `json:"channel_count"`
	TGReachable     bool   `json:"tg_reachable"`
	TGReason        string `json:"tg_reason"`
	VerifiedCount   int    `json:"verified_count"`
	FilteredInvalid int    `json:"filtered_invalid"`
	FilteredNoise   int    `json:"filtered_noise,omitempty"`
}

type SearchOutput struct {
	Items      []SearchItem `json:"items"`
	Stats      SearchStats  `json:"stats"`
	NextCursor int          `json:"next_cursor"`
	HasMore    bool         `json:"has_more"`
}

var ErrSearchBusy = errors.New("当前搜片人数较多，请稍后再试")

const (
	maxGlobalInflightSearch = 6
	searchPoolTTL           = 10 * time.Minute
	maxSearchPools          = 80
)

type cachedSearchPool struct {
	items         []SearchItem
	filteredNoise int
	expiresAt     time.Time
}

type searchInflight struct {
	done chan struct{}
	out  *SearchOutput
	err  error
}

type Facade struct {
	db            *database.DB
	dataDir       string
	log           *slog.Logger
	checker       *QuarkLinkChecker
	mu            sync.RWMutex
	searchService *psservice.SearchService
	cacheWriter   *cache.DelayedBatchWriteManager
	plugins       []string
	channels      []string
	initOnce      sync.Once

	searchMu    sync.Mutex
	searchCalls map[string]*searchInflight
	searchSem   chan struct{}

	poolMu sync.RWMutex
	pools  map[string]*cachedSearchPool
}

func NewFacade(db *database.DB, dataDir string, log *slog.Logger) *Facade {
	return &Facade{
		db:          db,
		dataDir:     dataDir,
		log:         log,
		checker:     NewQuarkLinkChecker(log),
		searchCalls: make(map[string]*searchInflight, 16),
		searchSem:   make(chan struct{}, maxGlobalInflightSearch),
		pools:       make(map[string]*cachedSearchPool, 16),
	}
}

func (f *Facade) MarkLinkInvalid(rawURL, password, reason string) {
	if f.checker != nil {
		f.checker.MarkInvalid(rawURL, password, reason)
	}
}

// defaultExcludedNonQuarkPlugins 列出源码证实 100% 仅产非夸克链接（纯磁力 BT / 天翼 / UC）的插件，默认跳过以避免无效超时拖慢冷搜。
var defaultExcludedNonQuarkPlugins = map[string]struct{}{
	"clxiong":      {},
	"5266ys":       {},
	"dygang":       {},
	"javdb":        {},
	"nyaa":         {},
	"thepiratebay": {},
	"u3c3":         {},
	"wuji":         {},
	"xb6v":         {},
	"yuhuage":      {},
	"cldi":         {},
	"clmao":        {},
	"leijing":      {},
	"shandian":     {},
}

func filterQuarkCapablePlugins(names []string) []string {
	if len(names) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, excluded := defaultExcludedNonQuarkPlugins[strings.ToLower(name)]; excluded {
			continue
		}
		out = append(out, name)
	}
	return out
}

func (f *Facade) resolveEffectivePlugins(configured []string) []string {
	if len(configured) > 0 {
		return filterQuarkCapablePlugins(configured)
	}
	return filterQuarkCapablePlugins(f.ListAllRegisteredPluginNames())
}

func (f *Facade) Init(ctx context.Context) error {
	var initErr error
	f.initOnce.Do(func() {
		if err := f.applyEnvFromDB(ctx); err != nil {
			initErr = err
			return
		}
		psconfig.Init()
		psutil.InitHTTPClient()

		cw, err := cache.NewDelayedBatchWriteManager()
		if err != nil {
			initErr = err
			return
		}
		if err := cw.Initialize(); err != nil {
			initErr = err
			return
		}
		f.cacheWriter = cw
		psservice.SetGlobalCacheWriteManager(cw)
		psservice.InitCache()

		go func() {
			time.Sleep(100 * time.Millisecond)
			if mainCache := psservice.GetEnhancedTwoLevelCache(); mainCache != nil {
				cw.SetMainCacheUpdater(func(key string, data []byte, ttl time.Duration) error {
					return mainCache.SetBothLevels(key, data, ttl)
				})
			}
		}()

		psplugin.InitAsyncPluginSystem()
		psservice.StartTGReachabilityProbe()

		f.mu.RLock()
		plugs := f.plugins
		f.mu.RUnlock()
		filtered := f.resolveEffectivePlugins(plugs)

		pm := psplugin.NewPluginManager()
		pm.RegisterGlobalPluginsWithFilter(filtered)
		f.mu.Lock()
		f.plugins = filtered
		f.searchService = psservice.NewSearchService(pm)
		f.mu.Unlock()

		if f.log != nil {
			f.log.Info("PanSou 搜索引擎初始化完成",
				"registered_plugins", len(pm.GetPlugins()),
				"channels", len(f.channels),
			)
		}
	})
	return initErr
}

func (f *Facade) applyEnvFromDB(ctx context.Context) error {
	settings, err := f.db.GetAllSettings(ctx)
	if err != nil {
		return err
	}
	var plugs []string
	if raw := strings.TrimSpace(settings["pansou_plugins"]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &plugs)
	}
	plugs = f.resolveEffectivePlugins(plugs)

	var chans []string
	if raw := strings.TrimSpace(settings["pansou_channels"]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &chans)
	}
	f.mu.Lock()
	f.plugins = plugs
	f.channels = chans
	f.mu.Unlock()

	cacheDir := filepath.Join(f.dataDir, "pansou-cache")
	_ = os.MkdirAll(cacheDir, 0o700)

	_ = os.Setenv("CACHE_ENABLED", "true")
	_ = os.Setenv("CACHE_PATH", cacheDir)
	if v := settings["pansou_cache_ttl"]; v != "" {
		_ = os.Setenv("CACHE_TTL", v)
	} else {
		_ = os.Setenv("CACHE_TTL", "60")
	}
	if len(plugs) > 0 {
		_ = os.Setenv("ENABLED_PLUGINS", strings.Join(plugs, ","))
	} else {
		_ = os.Unsetenv("ENABLED_PLUGINS")
	}
	if len(chans) > 0 {
		_ = os.Setenv("CHANNELS", strings.Join(chans, ","))
	}
	if v := strings.TrimSpace(settings["pansou_proxy"]); v != "" {
		_ = os.Setenv("PROXY", netutil.ResolveDockerProxyURL(v))
	}
	if v := strings.TrimSpace(settings["pansou_max_concurrency"]); v != "" {
		_ = os.Setenv("MAX_CONCURRENCY", v)
	} else {
		_ = os.Setenv("MAX_CONCURRENCY", "200")
	}
	if v := strings.TrimSpace(settings["pansou_max_pages"]); v != "" {
		_ = os.Setenv("MAX_PAGES", v)
	} else {
		_ = os.Setenv("MAX_PAGES", "30")
	}
	_ = os.Setenv("ASYNC_PLUGIN_ENABLED", "true")
	return nil
}

func (f *Facade) ReloadConfig(ctx context.Context) error {
	if err := f.applyEnvFromDB(ctx); err != nil {
		return err
	}
	psconfig.Init()
	psutil.InitHTTPClient()
	f.mu.RLock()
	ss := f.searchService
	plugs := f.plugins
	f.mu.RUnlock()
	if ss != nil {
		filtered := f.resolveEffectivePlugins(plugs)
		pm := psplugin.NewPluginManager()
		pm.RegisterGlobalPluginsWithFilter(filtered)
		f.mu.Lock()
		f.plugins = filtered
		f.searchService = psservice.NewSearchService(pm)
		f.mu.Unlock()
	}
	f.poolMu.Lock()
	f.pools = make(map[string]*cachedSearchPool, 16)
	f.poolMu.Unlock()
	return nil
}

func (f *Facade) Stats() SearchStats {
	f.mu.RLock()
	ss := f.searchService
	chans := f.channels
	f.mu.RUnlock()
	pCount := 0
	if ss != nil && ss.GetPluginManager() != nil {
		pCount = len(ss.GetPluginManager().GetPlugins())
	}
	tg := psservice.TGReachabilitySnapshot()
	tgOK, _ := tg["reachable"].(bool)
	tgReason, _ := tg["reason"].(string)
	return SearchStats{
		PluginCount:  pCount,
		ChannelCount: len(chans),
		TGReachable:  tgOK,
		TGReason:     tgReason,
	}
}

type SearchCacheStat struct {
	DiskBytes    int64 `json:"disk_bytes"`
	DiskFiles    int   `json:"disk_files"`
	PoolCount    int   `json:"pool_count"`
	CheckerCount int   `json:"checker_count"`
}

// SearchCacheStats 统计搜片磁盘缓存、10 分钟净化候选池与夸克验活缓存占用。
func (f *Facade) SearchCacheStats() SearchCacheStat {
	var stat SearchCacheStat
	if f == nil {
		return stat
	}
	f.poolMu.RLock()
	stat.PoolCount = len(f.pools)
	f.poolMu.RUnlock()
	if f.checker != nil {
		stat.CheckerCount = f.checker.CacheCount()
	}
	if strings.TrimSpace(f.dataDir) != "" {
		cacheDir := filepath.Join(f.dataDir, "pansou-cache")
		_ = filepath.WalkDir(cacheDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			stat.DiskFiles++
			stat.DiskBytes += info.Size()
			return nil
		})
	}
	return stat
}

// ClearSearchCache 并发安全地清空搜片候选池、夸克验活缓存以及底层两级内存/磁盘缓存。
func (f *Facade) ClearSearchCache() error {
	if f == nil {
		return nil
	}
	f.poolMu.Lock()
	f.pools = make(map[string]*cachedSearchPool, 16)
	f.poolMu.Unlock()

	if f.checker != nil {
		f.checker.ClearCache()
	}

	if mainCache := psservice.GetEnhancedTwoLevelCache(); mainCache != nil {
		if err := mainCache.Clear(); err != nil {
			return err
		}
	}

	if strings.TrimSpace(f.dataDir) != "" {
		cacheDir := filepath.Join(f.dataDir, "pansou-cache")
		var firstErr error
		_ = filepath.WalkDir(cacheDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) && firstErr == nil {
				firstErr = rerr
			}
			return nil
		})
		if firstErr != nil {
			return firstErr
		}
		_ = os.MkdirAll(cacheDir, 0o700)
	}
	return nil
}

func (f *Facade) ListAllRegisteredPluginNames() []string {
	pm := psplugin.NewPluginManager()
	pm.RegisterAllGlobalPlugins()
	ps := pm.GetPlugins()
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Name())
	}
	sort.Strings(out)
	return out
}

func (f *Facade) SearchQuark(ctx context.Context, keyword string, forceRefresh bool, verifyLinks bool) (*SearchOutput, error) {
	return f.SearchQuarkPaged(ctx, keyword, forceRefresh, verifyLinks, 0, 20)
}

func (f *Facade) getCachedPool(poolKey string) *cachedSearchPool {
	f.poolMu.RLock()
	defer f.poolMu.RUnlock()
	if f.pools == nil {
		return nil
	}
	p, ok := f.pools[poolKey]
	if !ok || time.Now().After(p.expiresAt) {
		return nil
	}
	return p
}

func (f *Facade) setCachedPool(poolKey string, p *cachedSearchPool) {
	now := time.Now()
	f.poolMu.Lock()
	defer f.poolMu.Unlock()
	if f.pools == nil {
		f.pools = make(map[string]*cachedSearchPool, 16)
	}
	for k, existing := range f.pools {
		if now.After(existing.expiresAt) {
			delete(f.pools, k)
		}
	}
	for len(f.pools) >= maxSearchPools {
		var oldestKey string
		var oldestTime time.Time
		for k, existing := range f.pools {
			if oldestKey == "" || existing.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = existing.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(f.pools, oldestKey)
	}
	f.pools[poolKey] = p
}

// SearchQuarkPaged 支持 10 分钟净化候选池缓存与游标分页按需验活。
func (f *Facade) SearchQuarkPaged(ctx context.Context, keyword string, forceRefresh bool, verifyLinks bool, cursor, limit int) (*SearchOutput, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 60 {
		limit = 60
	}
	if cursor < 0 {
		cursor = 0
	}

	poolKey := strings.ToLower(strings.TrimSpace(keyword))
	var pool *cachedSearchPool
	if !forceRefresh {
		pool = f.getCachedPool(poolKey)
	}

	if pool == nil {
		guardedOut, err := f.runGuardedSearch(ctx, keyword, forceRefresh, false, func(runCtx context.Context) (*SearchOutput, error) {
			if !forceRefresh {
				if cached := f.getCachedPool(poolKey); cached != nil {
					return &SearchOutput{
						Items: cached.items,
						Stats: SearchStats{
							Total:         len(cached.items),
							FilteredNoise: cached.filteredNoise,
						},
					}, nil
				}
			}
			items, filteredNoise, err := f.buildSearchPool(runCtx, keyword, forceRefresh)
			if err != nil {
				return nil, err
			}
			f.setCachedPool(poolKey, &cachedSearchPool{
				items:         items,
				filteredNoise: filteredNoise,
				expiresAt:     time.Now().Add(searchPoolTTL),
			})
			return &SearchOutput{
				Items: items,
				Stats: SearchStats{
					Total:         len(items),
					FilteredNoise: filteredNoise,
				},
			}, nil
		})
		if err != nil {
			return nil, err
		}
		pool = &cachedSearchPool{
			items:         guardedOut.Items,
			filteredNoise: guardedOut.Stats.FilteredNoise,
		}
	}

	st := f.Stats()
	st.Total = len(pool.items)
	st.FilteredNoise = pool.filteredNoise

	if cursor >= len(pool.items) {
		return &SearchOutput{
			Items:      []SearchItem{},
			Stats:      st,
			NextCursor: len(pool.items),
			HasMore:    false,
		}, nil
	}

	if verifyLinks && f.checker != nil {
		t0 := time.Now()
		batch, nextCursor, verifiedCount, filteredInvalid := f.checker.VerifyBatch(ctx, pool.items, cursor, limit, 8, 5*time.Second)
		if f.log != nil {
			actor, ip := logger.RequestActorFromContext(ctx)
			if actor == "" {
				actor = "system"
			}
			if ip == "" {
				ip = "local"
			}
			f.log.Info("夸克搜索分页验活完成",
				"module", "搜片验活",
				"user", actor,
				"ip", ip,
				"keyword", keyword,
				"pool_total", len(pool.items),
				"cursor", cursor,
				"next_cursor", nextCursor,
				"kept", len(batch),
				"verified_ok", verifiedCount,
				"filtered_invalid", filteredInvalid,
				"filtered_noise", pool.filteredNoise,
				"elapsed_ms", time.Since(t0).Milliseconds(),
			)
		}
		st.VerifiedCount = verifiedCount
		st.FilteredInvalid = filteredInvalid
		return &SearchOutput{
			Items:      batch,
			Stats:      st,
			NextCursor: nextCursor,
			HasMore:    nextCursor < len(pool.items),
		}, nil
	}

	end := cursor + limit
	if end > len(pool.items) {
		end = len(pool.items)
	}
	batch := make([]SearchItem, end-cursor)
	copy(batch, pool.items[cursor:end])
	return &SearchOutput{
		Items:      batch,
		Stats:      st,
		NextCursor: end,
		HasMore:    end < len(pool.items),
	}, nil
}

func (f *Facade) runGuardedSearch(
	ctx context.Context,
	keyword string,
	forceRefresh bool,
	verifyLinks bool,
	fn func(context.Context) (*SearchOutput, error),
) (*SearchOutput, error) {
	key := strings.ToLower(strings.TrimSpace(keyword)) + "|" + strconv.FormatBool(forceRefresh) + "|" + strconv.FormatBool(verifyLinks)

	f.searchMu.Lock()
	if f.searchCalls == nil {
		f.searchCalls = make(map[string]*searchInflight, 16)
	}
	if f.searchSem == nil {
		f.searchSem = make(chan struct{}, maxGlobalInflightSearch)
	}
	// 同关键词并发合并（singleflight）：多个 IP/用户同时搜同一片名只跑 1 次，不重复占全局名额
	if existing, ok := f.searchCalls[key]; ok {
		f.searchMu.Unlock()
		select {
		case <-existing.done:
			return existing.out, existing.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	// 全站同时在途真实搜片硬顶（默认 6 个），防多 IP 联合压测拖垮飞牛和夸克验活
	select {
	case f.searchSem <- struct{}{}:
	default:
		f.searchMu.Unlock()
		return nil, ErrSearchBusy
	}

	call := &searchInflight{done: make(chan struct{})}
	f.searchCalls[key] = call
	f.searchMu.Unlock()

	go func() {
		defer func() {
			<-f.searchSem
			f.searchMu.Lock()
			delete(f.searchCalls, key)
			f.searchMu.Unlock()
			close(call.done)
		}()
		// 独立 35s 上限上下文，避免首个客户端取消连累同词合并等待的其他用户
		runCtx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		call.out, call.err = fn(runCtx)
	}()

	select {
	case <-call.done:
		return call.out, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *Facade) buildSearchPool(ctx context.Context, keyword string, forceRefresh bool) ([]SearchItem, int, error) {
	f.mu.RLock()
	ss := f.searchService
	chans := f.channels
	plugs := f.plugins
	f.mu.RUnlock()

	if ss == nil {
		if err := f.Init(ctx); err != nil {
			return nil, 0, err
		}
		f.mu.RLock()
		ss = f.searchService
		chans = f.channels
		plugs = f.plugins
		f.mu.RUnlock()
	}

	resp, err := ss.Search(keyword, chans, 0, forceRefresh, "merge", "all", plugs, []string{"quark"}, nil)
	if err != nil {
		return nil, 0, err
	}

	links := resp.MergedByType["quark"]
	items := make([]SearchItem, 0, len(links))
	seen := make(map[string]struct{}, len(links))
	filteredNoise := 0

	for _, lk := range links {
		u := strings.TrimSpace(lk.URL)
		if u == "" || !strings.Contains(u, "pan.quark.cn") {
			continue
		}
		key := canonicalQuarkKey(u)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		title := cleanSearchTitle(lk.Note)
		if title == "" {
			title = cleanSearchTitle(keyword)
		}
		videoTier := extractVideoTier(title)
		if videoTier == -1 || !isRelevantSearchTitle(title, keyword) {
			filteredNoise++
			continue
		}
		epCount, _ := extractEpisodeCount(title)
		seasonSpan := extractSeasonSpan(title)
		titleMatchTier := computeTitleMatchTier(title, keyword)
		isShortDrama := isShortDramaTitle(title)
		tags, score := analyzeTagsAndScore(title, lk.Source, lk.Datetime)
		dt := ""
		if !lk.Datetime.IsZero() {
			dt = lk.Datetime.Format("2006-01-02 15:04")
		}
		items = append(items, SearchItem{
			URL:            u,
			Password:       strings.TrimSpace(lk.Password),
			Title:          title,
			Source:         lk.Source,
			Datetime:       dt,
			Tags:           tags,
			Score:          score,
			EpisodeCount:   epCount,
			SeasonSpan:     seasonSpan,
			VideoTier:      videoTier,
			TitleMatchTier: titleMatchTier,
			IsShortDrama:   isShortDrama,
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		return compareSearchItems(items[i], items[j])
	})
	return items, filteredNoise, nil
}

var reQuarkKey = regexp.MustCompile(`/s/([A-Za-z0-9]+)`)

func canonicalQuarkKey(raw string) string {
	if m := reQuarkKey.FindStringSubmatch(raw); len(m) >= 2 {
		return m[1]
	}
	return raw
}

var (
	rePanSouDolbyAudio  = regexp.MustCompile(`(?i)(?:杜比全景声|杜比音效|杜比数字|杜比声|杜比环绕|杜比视听|dolby[\s._-]*(?:atmos|digital|audio|truehd|surround))`)
	rePanSouDolbyVision = regexp.MustCompile(`(?i)(杜比视界|杜比世界|杜比|dolby[\s._-]*vision|(?:^|[^a-z0-9])(?:dv|dovi)(?:[^a-z0-9]|$))`)
)

const maxValidEpisodeCount = 1500

var (
	reEpOngoingUpdate   = regexp.MustCompile(`(?:更新至|更至|更新到|更新|更)\s*(?:第)?\s*0*(\d{1,4})\s*(?:[集话期話]|$|[\s\]】)）|/|,，])`)
	reEpOngoingTo       = regexp.MustCompile(`(?:至|到)\s*(?:第)?\s*0*(\d{1,4})\s*[集话期話]`)
	reEpOngoingEPRange  = regexp.MustCompile(`(?i)(?:EP|E)\s*0*(\d{1,4})\s*[-~～至到]\s*(?:EP|E)?\s*0*(\d{1,4})(?:[集话期話]|$|[^0-9A-Za-z])`)
	reEpOngoingNumRange = regexp.MustCompile(`(?:^|[^0-9])(?:第)?\s*0*1\s*[-~～至到]\s*(?:第)?\s*0*(\d{1,4})\s*[集话期話]`)

	reEpCompletePrefix = regexp.MustCompile(`(?:全|共)\s*0*(\d{1,4})\s*[集话期話]`)
	reEpCompleteSuffix = regexp.MustCompile(`(?:^|[^0-9])0*(\d{1,4})\s*[集话期話]\s*(?:全|完结|合集)`)
)

// isLikelyMMDDDate 识别综艺/晚会等标题中以 4 位月日 MMDD（如 更1126、更新至1120期）出现的更新日期，避免误判为千集长剧。
func isLikelyMMDDDate(n int, title string) bool {
	if n < 101 || n > 1231 {
		return false
	}
	mm := n / 100
	dd := n % 100
	if mm < 1 || mm > 12 || dd < 1 || dd > 31 {
		return false
	}
	for _, kw := range []string{"综艺", "真人秀", "晚会", "盛典", "期"} {
		if strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

// extractEpisodeCount 解析分享标题中的当前已更新/完结集数；连载标记优先于总集数，避免"更新至10集（共40集）"误判为40集。
func extractEpisodeCount(title string) (count int, isComplete bool) {
	maxOngoing := 0
	checkOngoing := func(re *regexp.Regexp, groupIdx int) {
		for _, m := range re.FindAllStringSubmatch(title, -1) {
			if len(m) <= groupIdx {
				continue
			}
			n, err := strconv.Atoi(m[groupIdx])
			if err != nil || n <= 0 || n > maxValidEpisodeCount || isLikelyMMDDDate(n, title) {
				continue
			}
			if n > maxOngoing {
				maxOngoing = n
			}
		}
	}

	checkOngoing(reEpOngoingUpdate, 1)
	checkOngoing(reEpOngoingTo, 1)
	checkOngoing(reEpOngoingNumRange, 1)

	for _, m := range reEpOngoingEPRange.FindAllStringSubmatch(title, -1) {
		if len(m) < 3 {
			continue
		}
		start, err1 := strconv.Atoi(m[1])
		end, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil || start < 0 || start > end || end <= 0 || end > maxValidEpisodeCount || isLikelyMMDDDate(end, title) {
			continue
		}
		if end > maxOngoing {
			maxOngoing = end
		}
	}

	if maxOngoing > 0 {
		return maxOngoing, false
	}

	maxComplete := 0
	for _, re := range []*regexp.Regexp{reEpCompletePrefix, reEpCompleteSuffix} {
		for _, m := range re.FindAllStringSubmatch(title, -1) {
			if len(m) < 2 {
				continue
			}
			n, err := strconv.Atoi(m[1])
			if err != nil || n <= 0 || n > maxValidEpisodeCount || isLikelyMMDDDate(n, title) {
				continue
			}
			if n > maxComplete {
				maxComplete = n
			}
		}
	}
	if maxComplete > 0 {
		return maxComplete, true
	}
	return 0, false
}

var (
	reNonVideoSignal     = regexp.MustCompile(`(?i)(?:有声书|有声小说|听书|评书|广播剧|相声|电子书|小说文学|演播|白夜剧场|全[一二三四五六七八九十两\d]+册|上下册|合订本|书籍|书单|精装|平装|实体书|喜马拉雅|aac[\s._-]*\d+kbps|(?:^|[^a-z0-9])(?:epub|mobi|azw3|pdf|txt|mp3|flac|wav)(?:[^a-z0-9]|$))`)
	reSoftNonVideoSignal = regexp.MustCompile(`(?i)(?:原著|小说|全本|完本)`)
	reVideoSignal        = regexp.MustCompile(`(?i)(?:4k|2160|1080|720|uhd|hdr|60fps|60帧|60hz|高码|蓝光|原盘|remux|中字|简中|繁中|双语|内封|内嵌|国语|粤语|mkv|mp4|web-dl|webrip|h265|hevc|x265|x264|杜比|dolby|\bdv\b|\bdovi\b|电视剧|电影|剧集|短剧|动漫|综艺|纪录片)`)
)

func normalizeTitleForMatch(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '\t', '\r', '\n', '\u3000',
			'|', '/', '·', '.', '_', '-', '@', '#', '&',
			'【', '】', '[', ']', '(', ')', '（', '）':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isGenericSearchTitle(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return false
	}
	for _, kw := range []string{
		"影视更新", "今日更新", "今日影视", "每日更新",
		"资源汇总", "日更", "每日分享", "更新合集",
		"合集更新", "每日资源",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// isRelevantSearchTitle 第 2 层相关度净化：剔除泛汇总标题与无关链接，保留防和谐分隔标题及合理别名。
func isRelevantSearchTitle(title, keyword string) bool {
	if strings.TrimSpace(keyword) == "" {
		return true
	}
	if isGenericSearchTitle(title) {
		return false
	}

	normTitle := normalizeTitleForMatch(title)
	normKw := normalizeTitleForMatch(keyword)
	if normKw == "" {
		return true
	}
	if strings.Contains(normTitle, normKw) {
		return true
	}

	qualityModifiers := map[string]struct{}{
		"4k": {}, "2160p": {}, "2160": {}, "1080p": {}, "1080": {}, "720p": {}, "720": {},
		"uhd": {}, "hdr": {}, "hdr10": {}, "60fps": {}, "60帧": {}, "60hz": {},
		"高码": {}, "高码率": {}, "蓝光": {}, "原盘": {}, "杜比": {}, "杜比视界": {},
		"dv": {}, "dovi": {}, "国语": {}, "粤语": {}, "中字": {}, "双语": {},
	}
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(keyword)))
	var coreTokens []string
	for _, f := range fields {
		if _, isMod := qualityModifiers[f]; isMod {
			continue
		}
		nf := normalizeTitleForMatch(f)
		if nf != "" {
			coreTokens = append(coreTokens, nf)
		}
	}

	coreKw := normKw
	if len(coreTokens) > 0 {
		primary := coreTokens[0]
		for _, tok := range coreTokens[1:] {
			if utf8.RuneCountInString(tok) > utf8.RuneCountInString(primary) {
				primary = tok
			}
		}
		if utf8.RuneCountInString(primary) >= 2 && strings.Contains(normTitle, primary) {
			return true
		}
		coreKw = strings.Join(coreTokens, "")
	}

	var hanRunes []rune
	for _, r := range coreKw {
		if unicode.Is(unicode.Han, r) {
			hanRunes = append(hanRunes, r)
		}
	}
	if len(hanRunes) >= 3 {
		// 1. 有序子序列命中（应对插字/数字替代分隔）
		idx := 0
		titleSet := make(map[rune]struct{}, utf8.RuneCountInString(normTitle))
		for _, r := range normTitle {
			titleSet[r] = struct{}{}
			if idx < len(hanRunes) && r == hanRunes[idx] {
				idx++
			}
		}
		if idx == len(hanRunes) {
			return true
		}
		// 2. 汉字命中率 >= 75% 且至少命中 2 个核心汉字（防极少数谐音误杀）
		hits := 0
		for _, r := range hanRunes {
			if _, ok := titleSet[r]; ok {
				hits++
			}
		}
		if hits >= 2 && hits*4 >= len(hanRunes)*3 {
			return true
		}
	}

	return false
}

// applyShareSizeBoost 根据验活阶段顺带采集的分享总体积对画质分进行客观加权（幂等防重）。
func applyShareSizeBoost(it *SearchItem) {
	if it == nil || it.ShareSize <= 0 || it.sizeBoostApplied {
		return
	}
	it.sizeBoostApplied = true
	prevScore := it.Score

	const gb = 1024.0 * 1024.0 * 1024.0
	if it.EpisodeCount > 0 {
		divisor := float64(it.EpisodeCount)
		low := strings.ToLower(it.Title)
		if strings.Contains(low, "dv&hdr") ||
			strings.Contains(low, "dv+hdr") ||
			strings.Contains(low, "hdr&dv") ||
			strings.Contains(low, "hdr+dv") ||
			strings.Contains(low, "双版") ||
			strings.Contains(low, "多版") ||
			strings.Contains(low, "全版本") ||
			strings.Contains(low, "三版") {
			divisor *= 2.0
		}
		it.UnitSizeBytes = int64(float64(it.ShareSize) / divisor)
		perEpGB := float64(it.ShareSize) / divisor / gb
		if it.EpisodeCount >= 5 && perEpGB < 0.15 {
			it.IsShortDrama = true
		}
		switch {
		case perEpGB >= 4.0:
			it.Score += 60
		case perEpGB >= 2.5:
			it.Score += 38
		case perEpGB >= 1.5:
			it.Score += 15
		}
		it.sizeBoostDelta = it.Score - prevScore
		return
	}

	it.UnitSizeBytes = it.ShareSize
	totalGB := float64(it.ShareSize) / gb
	switch {
	case totalGB >= 25.0:
		it.Score += 60
	case totalGB >= 15.0:
		it.Score += 38
	case totalGB >= 8.0:
		it.Score += 15
	}
	it.sizeBoostDelta = it.Score - prevScore
}

var reEpisodeDisplayTag = regexp.MustCompile(`^(?:全|更|实)\d+集$`)

// reconcileEpisodeCap 用 detail 返回的真实文件数上限纠正标题虚标集数，并刷新标签与体积均分。
// 多季合集（SeasonSpan >= 2）顶层目录内通常按季分子目录（如 8 个季文件夹），不适用单季文件数上限。
func reconcileEpisodeCap(it *SearchItem, itemCap int) {
	if it == nil || itemCap <= 0 || it.SeasonSpan >= 2 || it.EpisodeCount <= itemCap {
		return
	}
	wasBoosted := it.sizeBoostApplied
	if wasBoosted {
		it.Score -= it.sizeBoostDelta
		it.sizeBoostDelta = 0
		it.sizeBoostApplied = false
	}

	it.EpisodeCount = itemCap
	realTag := fmt.Sprintf("实%d集", itemCap)
	replaced := false
	for idx, tg := range it.Tags {
		if reEpisodeDisplayTag.MatchString(tg) {
			it.Tags[idx] = realTag
			replaced = true
			break
		}
	}
	if !replaced {
		it.Tags = append(it.Tags, realTag)
	}

	if wasBoosted && it.ShareSize > 0 {
		applyShareSizeBoost(it)
	}
}

var (
	zeroWidthReplacer  = strings.NewReplacer("\u200e", "", "\u200f", "", "\u200b", "", "\ufeff", "")
	reTrailingQuarkURL = regexp.MustCompile(`(?i)(?:\|(?:电视剧|电影|短剧|动漫|综艺|纪录片|资源|夸克|网盘))?\s*\|?\s*https?://pan\.quark\.cn/\S*$`)

	reSeasonExplicitRange = regexp.MustCompile(`(?i)(?:第)?\s*0*(\d{1,2})\s*[-~～至到]\s*(?:第)?\s*0*(\d{1,2})\s*季`)
	reSeasonSRange        = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z])S0*(\d{1,2})\s*[-~～至到]\s*S?0*(\d{1,2})(?:$|[^0-9A-Za-z])`)
	reSeasonTotalPrefix   = regexp.MustCompile(`(?:全|共)\s*([0-9]{1,2}|[一二三四五六七八九十两]{1,3})\s*季`)
	reSeasonTotalSuffix   = regexp.MustCompile(`(?:^|[^第0-9一二三四五六七八九十两])([0-9]{1,2}|[一二三四五六七八九十两]{1,3})\s*季\s*(?:全(?:$|[^0-9一二三四五六七八九十两集话期話])|完结|合集)`)
	reSeasonBareRange     = regexp.MustCompile(`(?:^|[^0-9A-Za-z.\-/])1\s*[-~～至到+＋]\s*([2-3])(?:$|[^0-9A-Za-z集话期話部年月日kKpPgGmM帧])`)

	reShortDramaTitle    = regexp.MustCompile(`(?i)(?:微短剧|短剧|竖屏)`)
	reNonShortDramaGuard = regexp.MustCompile(`(?:电视剧|电影|长剧)`)

	reMovieCollection = regexp.MustCompile(`(?:1\s*[-~～至到]\s*[2-9]\s*部|(?:全|共)?\s*[2-9一二三四五六七八九十两]\s*部(?:合集|曲|全)?|[2-9一二三四五六七八九十两]\s*部曲)`)

	reQuarkVIPAdBracket = regexp.MustCompile(`(?i)[（(\[【][^（()）\[\]【】]*(?:会员可切换|svip[^（()）\[\]【】]*(?:60帧|60fps|hdr|超高清))[^（()）\[\]【】]*[）)\]】]`)
	reQuarkVIPAdInline  = regexp.MustCompile(`(?i)(?:svip|vip)\s*会员可切换[^)）】\]\n]*`)

	reDecorativePrefix = regexp.MustCompile(`^(?:Top\s*\d+[.、:\s]*|(?:标题|片名|资源)[:：]\s*|【(?:国产剧|国剧|港剧|台剧|日剧|韩剧|美剧|欧美剧|海外剧|电视剧|电影|动漫|动画|番剧|综艺|纪录片|短剧|微短剧|热门|精选|资源|推荐|更新|夸克|4K|1080P|原盘|蓝光|高码|合集|完结|高分|经典|豆瓣|最新)[^】]*】\s*)+`)
	reExactAfterWhite  = regexp.MustCompile(`(?i)^(?:4k|2160|1080|720|uhd|hdr|dv|dovi|s\d+|ep?\d+|season|part|vol|remux|bluray|bd|web|h265|hevc|imax|3d|第[0-9一二三四五六七八九十百]+[季部集期话話]|全[0-9一二三四五六七八九十两]*[季部集期话話]?|共[0-9一二三四五六七八九十两]+[季部集期话話]|[一二三四五六七八九十两]+部(?:合集|曲|全)?|系列|全系列|全套|全部|合集|全集|完结|更[新至到]?|重映版?|典藏版?|收藏版?|珍藏版?|纪念版?|加长版?|导演剪辑版?|未删减版?|修复版?|完整版?|高码|蓝光|原盘|杜比|国英|中英|简繁|简中|繁中|国语|粤语|英语|日语|韩语|中字|双语|多音轨|双音轨|内封|内嵌|外挂|特效|无损|无水印|超高清|高清|超清|剧情|科幻|动作|悬疑|爱情|古装|喜剧|犯罪|动画|冒险|奇幻|战争|惊悚|灾难)`)
	reDerivativeWords  = []string{"前传", "番外", "衍生", "解说", "幕后", "花絮", "纪录片"}
)

// cleanSearchTitle 反转义 HTML 实体、清除零宽字符及混入标题末尾的夸克链接。
func cleanSearchTitle(raw string) string {
	s := html.UnescapeString(raw)
	s = zeroWidthReplacer.Replace(s)
	s = reTrailingQuarkURL.ReplaceAllString(s, "")
	s = strings.TrimRight(s, " |\t\r\n")
	return strings.TrimSpace(s)
}

func parseCNOrArabInt(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	cnDigits := map[rune]int{
		'一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	rs := []rune(s)
	if len(rs) == 1 {
		if rs[0] == '十' {
			return 10
		}
		return cnDigits[rs[0]]
	}
	if len(rs) == 2 {
		if rs[0] == '十' {
			return 10 + cnDigits[rs[1]]
		}
		if rs[1] == '十' {
			return cnDigits[rs[0]] * 10
		}
	}
	if len(rs) == 3 && rs[1] == '十' {
		return cnDigits[rs[0]]*10 + cnDigits[rs[2]]
	}
	return 0
}

// extractSeasonSpan 识别多季合集季数（如 1-8季/S01-S08/全八季/庆余年1-2）；单季返回 0。
func extractSeasonSpan(title string) int {
	best := 0
	update := func(n int) {
		if n >= 2 && n <= 50 && n > best {
			best = n
		}
	}

	for _, re := range []*regexp.Regexp{reSeasonExplicitRange, reSeasonSRange} {
		for _, m := range re.FindAllStringSubmatch(title, -1) {
			if len(m) < 3 {
				continue
			}
			s, err1 := strconv.Atoi(m[1])
			e, err2 := strconv.Atoi(m[2])
			if err1 == nil && err2 == nil && s >= 1 && e >= s && e <= 50 {
				update(e - s + 1)
			}
		}
	}
	for _, re := range []*regexp.Regexp{reSeasonTotalPrefix, reSeasonTotalSuffix} {
		for _, m := range re.FindAllStringSubmatch(title, -1) {
			if len(m) < 2 {
				continue
			}
			update(parseCNOrArabInt(m[1]))
		}
	}
	if !strings.Contains(title, "电影") && !reMovieCollection.MatchString(title) {
		for _, m := range reSeasonBareRange.FindAllStringSubmatch(title, -1) {
			if len(m) < 2 {
				continue
			}
			if e, err := strconv.Atoi(m[1]); err == nil {
				update(e)
			}
		}
	}
	return best
}

func isShortDramaTitle(title string) bool {
	return reShortDramaTitle.MatchString(title) && !reNonShortDramaGuard.MatchString(title)
}

func stripDecorativeLeading(title string) string {
	s := strings.TrimSpace(title)
	for {
		trimmed := strings.TrimLeftFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.Is(unicode.So, r) || unicode.Is(unicode.Sk, r) ||
				r == '━' || r == '─' || r == '★' || r == '☆' || r == '•' || r == '·'
		})
		trimmed = reDecorativePrefix.ReplaceAllString(trimmed, "")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == s {
			break
		}
		s = trimmed
	}
	return s
}

func stripKeywordQualityModifiers(keyword string) string {
	qualityModifiers := map[string]struct{}{
		"4k": {}, "2160p": {}, "2160": {}, "1080p": {}, "1080": {}, "720p": {}, "720": {},
		"uhd": {}, "hdr": {}, "hdr10": {}, "60fps": {}, "60帧": {}, "60hz": {},
		"高码": {}, "高码率": {}, "蓝光": {}, "原盘": {}, "杜比": {}, "杜比视界": {},
		"dv": {}, "dovi": {}, "国语": {}, "粤语": {}, "中字": {}, "双语": {},
	}
	fields := strings.Fields(strings.TrimSpace(keyword))
	kept := make([]string, 0, len(fields))
	for _, f := range fields {
		if _, isMod := qualityModifiers[strings.ToLower(f)]; isMod {
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) == 0 {
		return keyword
	}
	return strings.Join(kept, " ")
}

// computeTitleMatchTier 区分精确主片名（2）与延伸/衍生/前传/整句夹杂标题（1）。
func computeTitleMatchTier(title, keyword string) int {
	coreKw := stripKeywordQualityModifiers(keyword)
	normKw := normalizeTitleForMatch(coreKw)
	if normKw == "" {
		return 2
	}

	kwHasMovieVer := strings.Contains(keyword, "剧场版")
	titleHasNianFan := strings.Contains(title, "年番")
	titleHasMovieVer := strings.Contains(title, "剧场版")
	if (kwHasMovieVer && titleHasNianFan && !titleHasMovieVer) || (!kwHasMovieVer && titleHasMovieVer) {
		return 1
	}
	for _, dw := range reDerivativeWords {
		if strings.Contains(title, dw) && !strings.Contains(keyword, dw) {
			return 1
		}
	}

	cleaned := stripDecorativeLeading(title)
	cleanRunes := []rune(cleaned)
	normRunes := make([]rune, 0, len(cleanRunes))
	normToOrig := make([]int, 0, len(cleanRunes))
	for i, r := range cleanRunes {
		lr := unicode.ToLower(r)
		switch lr {
		case ' ', '\t', '\r', '\n', '\u3000',
			'|', '/', '·', '.', '_', '-', '@', '#', '&',
			'【', '】', '[', ']', '(', ')', '（', '）':
			continue
		default:
			normRunes = append(normRunes, lr)
			normToOrig = append(normToOrig, i)
		}
	}

	kwRunes := []rune(normKw)
	matchIdx := -1
	for i := 0; i+len(kwRunes) <= len(normRunes); i++ {
		ok := true
		for j := 0; j < len(kwRunes); j++ {
			if normRunes[i+j] != kwRunes[j] {
				ok = false
				break
			}
		}
		if ok {
			matchIdx = i
			break
		}
	}
	if matchIdx < 0 {
		return 1
	}

	origStart := normToOrig[matchIdx]
	origEnd := normToOrig[matchIdx+len(kwRunes)-1] + 1

	beforeStr := strings.TrimRight(string(cleanRunes[:origStart]), " \t《「【\"'")
	beforeRunes := []rune(beforeStr)
	trailingHan := 0
	for i := len(beforeRunes) - 1; i >= 0; i-- {
		if unicode.Is(unicode.Han, beforeRunes[i]) {
			trailingHan++
		} else {
			break
		}
	}
	if trailingHan >= 3 {
		return 1
	}

	rawAfter := string(cleanRunes[origEnd:])
	after := strings.TrimLeft(rawAfter, "》」】\"'")
	if strings.TrimSpace(after) == "" {
		return 2
	}

	if strings.HasPrefix(after, "：") || strings.HasPrefix(after, ":") {
		afterColon := strings.TrimLeft(after, "：: \t")
		if afterColon != "" && checkExactAfter(afterColon, true) {
			return 2
		}
		return 1
	}

	trimmedSep := strings.TrimLeft(after, " \t.|/·-_—+&,，")
	hadSep := trimmedSep != after
	if trimmedSep == "" {
		return 2
	}
	if checkExactAfter(trimmedSep, hadSep) {
		return 2
	}

	return 1
}

func checkExactAfter(after string, hadSep bool) bool {
	if after == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(after)
	switch r {
	case '(', '（', '[', '【':
		return true
	}
	if r >= '0' && r <= '9' {
		return true
	}
	if hadSep && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
		return true
	}
	return reExactAfterWhite.MatchString(after)
}

// demoteCloneDuplicates 将同批精确克隆链接（分享字节体积完全相同）沉底至批末保留兜底。
func demoteCloneDuplicates(items []SearchItem) []SearchItem {
	if len(items) <= 1 {
		return items
	}
	primary := make([]SearchItem, 0, len(items))
	clones := make([]SearchItem, 0)
	seen := make(map[int64]struct{}, len(items))
	for _, it := range items {
		if it.ShareSize <= 0 {
			primary = append(primary, it)
			continue
		}
		if _, dup := seen[it.ShareSize]; dup {
			clones = append(clones, it)
			continue
		}
		seen[it.ShareSize] = struct{}{}
		primary = append(primary, it)
	}
	if len(clones) == 0 {
		return primary
	}
	return append(primary, clones...)
}

// extractVideoTier 识别资源媒体类型层级：1=明确视频信号，0=无明确视频信号（如未标注的书籍/杂项），-1=明确非视频（有声书/电子书/音频）。
func extractVideoTier(title string) int {
	if reNonVideoSignal.MatchString(title) {
		return -1
	}
	if reVideoSignal.MatchString(title) {
		return 1
	}
	if reSoftNonVideoSignal.MatchString(title) {
		return -1
	}
	return 0
}

func isPureDolbyItem(it SearchItem) bool {
	hasDolby := false
	for _, tg := range it.Tags {
		switch tg {
		case "杜比":
			hasDolby = true
		case "60帧", "高码", "HDR":
			return false
		}
	}
	return hasDolby
}

func effectiveUnitSize(it SearchItem) int64 {
	if it.UnitSizeBytes > 0 {
		return it.UnitSizeBytes
	}
	if it.ShareSize <= 0 {
		return 0
	}
	if it.EpisodeCount > 0 {
		return it.ShareSize / int64(it.EpisodeCount)
	}
	return it.ShareSize
}

// compareSearchItems 按"非短剧、视频信号、精确片名、多季完整度、集数、画质/体积得分、同分破平局"统一排序。
func compareSearchItems(a, b SearchItem) bool {
	if a.IsShortDrama != b.IsShortDrama {
		return !a.IsShortDrama
	}
	if a.VideoTier != b.VideoTier {
		return a.VideoTier > b.VideoTier
	}
	if a.TitleMatchTier != b.TitleMatchTier {
		return a.TitleMatchTier > b.TitleMatchTier
	}
	aMulti := a.SeasonSpan >= 2
	bMulti := b.SeasonSpan >= 2
	if aMulti != bMulti {
		return aMulti
	}
	if aMulti && a.SeasonSpan != b.SeasonSpan {
		return a.SeasonSpan > b.SeasonSpan
	}
	if a.EpisodeCount != b.EpisodeCount {
		return a.EpisodeCount > b.EpisodeCount
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	aDolby := isPureDolbyItem(a)
	bDolby := isPureDolbyItem(b)
	if aDolby != bDolby {
		return !aDolby
	}
	ua, ub := effectiveUnitSize(a), effectiveUnitSize(b)
	if ua != ub {
		return ua > ub
	}
	if a.ShareSize != b.ShareSize {
		return a.ShareSize > b.ShareSize
	}
	return a.Datetime > b.Datetime
}

func analyzeTagsAndScore(title, source string, dt time.Time) ([]string, int) {
	cleanedTitle := reQuarkVIPAdBracket.ReplaceAllString(title, " ")
	cleanedTitle = reQuarkVIPAdInline.ReplaceAllString(cleanedTitle, " ")
	low := strings.ToLower(cleanedTitle)
	var tags []string
	score := 0

	add := func(tag string, pts int) {
		tags = append(tags, tag)
		score += pts
	}
	if strings.Contains(low, "4k") || strings.Contains(low, "2160") || strings.Contains(low, "uhd") {
		add("4K", 40)
	} else if strings.Contains(low, "1080") {
		add("1080P", 20)
	}
	has60Hz := strings.Contains(low, "60帧") || strings.Contains(low, "60fps") || strings.Contains(low, "60hz")
	if has60Hz {
		add("60帧", 35)
	}
	hasHDR := strings.Contains(low, "hdr")
	if hasHDR {
		add("HDR", 18)
	}
	hasHighBitrate := strings.Contains(low, "高码") || strings.Contains(low, "remux") || strings.Contains(low, "蓝光") || strings.Contains(low, "原盘")
	if hasHighBitrate {
		add("高码", 22)
	}
	cleanedDolby := rePanSouDolbyAudio.ReplaceAllString(cleanedTitle, " ")
	if rePanSouDolbyVision.MatchString(cleanedDolby) {
		if !has60Hz && !hasHighBitrate && !hasHDR {
			add("杜比", -20)
		} else {
			add("杜比", 0)
		}
	} else if strings.Contains(strings.ToLower(cleanedDolby), "dolby") {
		add("杜比", 0)
	}

	epCount, isComplete := extractEpisodeCount(title)
	if epCount > 0 {
		if isComplete {
			add(fmt.Sprintf("全%d集", epCount), 15)
		} else {
			add(fmt.Sprintf("更%d集", epCount), 12)
		}
	} else {
		isMovieCol := reMovieCollection.MatchString(title)
		if isMovieCol {
			add("合集", 35)
		} else if strings.Contains(low, "全集") || strings.Contains(low, "全季") || strings.Contains(low, "完结") || strings.Contains(low, "合集") {
			add("合集", 15)
		}
		if strings.Contains(low, "更新") || strings.Contains(low, "更至") {
			add("连载", 12)
		}
	}
	if strings.HasPrefix(source, "tg:") {
		score += 5
	}
	if !dt.IsZero() {
		days := int(time.Since(dt).Hours() / 24)
		if days < 7 {
			score += 20
		} else if days < 30 {
			score += 10
		}
	}
	_ = strconv.Itoa(0)
	_ = model.Link{}
	return tags, score
}
