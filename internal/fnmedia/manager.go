package fnmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Manager is the sole public entry point of the isolated fnmedia package.
type Manager struct {
	deps         Deps
	cfg          FnMediaConfig
	store        *virtualStore
	stateStore   *StateStore
	chartsCache  *ChartsCache
	orchestrator *PlayOrchestrator
	hlsBridge    *HLSBridge
	eventLog     *EventLog
	socketMgr    *SocketManager
	bridge       *bridgeRouter
	mainSock     string
	upstreamSock string

	mu sync.Mutex
}

func NewManager(deps Deps) *Manager {
	envOpts := defaultEnvOptions(deps.EnvOpts)
	mainSock := envOpts.MainSockPath
	upstreamSock := envOpts.UpstreamSockPath

	if deps.Settings != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if v, err := deps.Settings.GetSetting(ctx, SettingMainSock); err == nil && strings.TrimSpace(v) != "" {
			mainSock = strings.TrimSpace(v)
		}
		if v, err := deps.Settings.GetSetting(ctx, SettingUpstreamSock); err == nil && strings.TrimSpace(v) != "" {
			upstreamSock = strings.TrimSpace(v)
		}
		cancel()
	}
	cfg := LoadConfig(context.Background(), deps.Settings)
	envOpts.MainSockPath = mainSock
	envOpts.UpstreamSockPath = upstreamSock
	envOpts.AllowCoexist = cfg.CoexistUpstream
	deps.EnvOpts = envOpts

	store := newVirtualStore(2000)
	stateStore := newStateStore(deps.DataDir)
	if snap := stateStore.LoadTitlesSnapshot(); len(snap) > 0 {
		store.ImportSnapshot(snap)
	}
	store.SetOnMutate(stateStore.ScheduleTitlesSave)
	charts := newChartsCache(deps.DataDir, deps.Chart)
	evLog := NewEventLog(200)
	hlsBr, _ := NewHLSBridge()
	if hlsBr != nil {
		hlsBr.SetPrefetchEnabled(cfg.EnableHLSPrefetch)
	}
	mgr := &Manager{
		deps:         deps,
		cfg:          cfg,
		store:        store,
		stateStore:   stateStore,
		chartsCache:  charts,
		hlsBridge:    hlsBr,
		eventLog:     evLog,
		mainSock:     mainSock,
		upstreamSock: upstreamSock,
	}

	orch := NewPlayOrchestrator(mgr.resolveMedia4K, OrchestratorConfig{
		ShortWait:           time.Duration(cfg.ShortWaitSec) * time.Second,
		MaxRetries:          4,
		MaxFallbackAttempts: 3,
		FailCooldown:        60 * time.Second,
		CacheTTL:            25 * time.Minute,
		HLSBridge:           hlsBr,
		EventLog:            evLog,
	})
	orch.ApplyConfig(cfg)
	mgr.orchestrator = orch

	upstream := NewUpstreamProxy(upstreamSock)
	mgr.bridge = newBridgeRouter(upstream, store, orch, hlsBr, evLog, stateStore, charts, mgr.GetConfig, deps)
	mgr.socketMgr = NewSocketManager(mainSock, upstreamSock, envOpts, mgr.bridge)
	return mgr
}

func (m *Manager) GetConfig() FnMediaConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

func (m *Manager) UpdateConfig(ctx context.Context, next FnMediaConfig) (FnMediaConfig, error) {
	saved, err := SaveConfig(ctx, m.deps.Settings, next)
	if err != nil {
		return m.GetConfig(), err
	}
	m.mu.Lock()
	m.cfg = saved
	m.deps.EnvOpts.AllowCoexist = saved.CoexistUpstream
	if m.socketMgr != nil {
		m.socketMgr.envOpts.AllowCoexist = saved.CoexistUpstream
	}
	m.mu.Unlock()
	if m.orchestrator != nil {
		m.orchestrator.ApplyConfig(saved)
	}
	if m.hlsBridge != nil {
		m.hlsBridge.SetPrefetchEnabled(saved.EnableHLSPrefetch)
	}
	return saved, nil
}

func (m *Manager) RefreshCharts(ctx context.Context) int {
	if m.chartsCache == nil {
		return 0
	}
	cfg := m.GetConfig()
	return m.chartsCache.RefreshTabs(ctx, cfg.EnabledChartLibs)
}

func (m *Manager) ClearCache(scope string) map[string]any {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "hls":
		if m.hlsBridge != nil {
			m.hlsBridge.ClearCaches()
		}
		if m.orchestrator != nil {
			m.orchestrator.ClearCache()
		}
	case "charts":
		if m.chartsCache != nil {
			m.chartsCache.Clear()
		}
		if m.bridge != nil && m.bridge.suggester != nil {
			m.bridge.suggester.Clear()
		}
	default:
		if m.hlsBridge != nil {
			m.hlsBridge.ClearCaches()
		}
		if m.orchestrator != nil {
			m.orchestrator.ClearCache()
		}
		if m.chartsCache != nil {
			m.chartsCache.Clear()
		}
		if m.bridge != nil && m.bridge.suggester != nil {
			m.bridge.suggester.Clear()
		}
	}
	return m.CacheStats()
}

func (m *Manager) CacheStats() map[string]any {
	chartsCount := 0
	if m.chartsCache != nil {
		chartsCount = m.chartsCache.TotalCachedCount()
	}
	segBytes := 0
	if m.hlsBridge != nil {
		segBytes = m.hlsBridge.SegCacheBytes()
	}
	favCount := 0
	histCount := 0
	if m.stateStore != nil {
		favCount = len(m.stateStore.ListFavorites())
		histCount = len(m.stateStore.ListPlayRecords())
	}
	return map[string]any{
		"titles_count":    m.store.Count(),
		"charts_count":    chartsCount,
		"favorites_count": favCount,
		"history_count":   histCount,
		"seg_cache_bytes": segBytes,
	}
}

func (m *Manager) resolveMedia4K(ctx context.Context, mediaGUID string, attempt int) (QualityStream, error) {
	if m.deps.Resolver == nil {
		return QualityStream{}, errors.New("4K 302 解析器未配置")
	}
	vt, ref, ok := m.store.ResolveMedia(mediaGUID)
	if !ok || vt == nil {
		return QualityStream{}, errors.New("未找到对应的在线影片映射")
	}

	shareURL := vt.ShareURL
	sharePwd := vt.SharePwd
	fileID := ref.FileID

	// Respect manual mid-play source selection from player's qualities[] menu (media.resetQuality).
	if m.orchestrator != nil {
		if selIdx, ok := m.orchestrator.GetSelectedSource(mediaGUID); ok && attempt == 0 {
			var sources []*VirtualTitle
			if vt.FromChart && len(vt.Sources) > 0 {
				sources = vt.Sources
			} else if vt.ParentChartGUID != "" {
				if parent := m.store.GetTitle(vt.ParentChartGUID); parent != nil {
					sources = parent.Sources
				}
			}
			if selIdx >= 0 && selIdx < len(sources) && sources[selIdx] != nil {
				chosen := sources[selIdx]
				shareURL = chosen.ShareURL
				sharePwd = chosen.SharePwd
				fileID = ""
				if !chosen.Inspected && chosen.ShareURL != "" && m.deps.Inspector != nil {
					iCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
					_, files, err := m.deps.Inspector.InspectShareForFnMedia(iCtx, chosen.ShareURL, chosen.SharePwd)
					cancel()
					if err == nil && len(files) > 0 {
						m.store.SetEpisodes(chosen.GUID, files)
					}
				}
				if len(chosen.Episodes) > 0 {
					epIdx := ref.EpIndex
					if epIdx < 0 {
						epIdx = 0
					}
					if epIdx >= len(chosen.Episodes) {
						epIdx = len(chosen.Episodes) - 1
					}
					fileID = chosen.Episodes[epIdx].FileID
				}
			}
		}
	}

	// If this item came from the virtual Douban poster wall, resolve its best Quark share link on demand.
	if shareURL == "" && attempt == 0 && m.deps.Search != nil {
		cands, err := m.deps.Search.SearchQuarkForFnMedia(ctx, vt.Title, 8)
		if err != nil {
			return QualityStream{}, fmt.Errorf("海报墙片源《%s》自动搜片失败: %w", vt.Title, err)
		}
		var valid []SearchCandidate
		for _, c := range cands {
			if strings.TrimSpace(c.URL) != "" && !isNoiseTitle(c.Title) {
				valid = append(valid, c)
			}
		}
		if len(valid) == 0 {
			return QualityStream{}, fmt.Errorf("海报墙片源《%s》未搜到可用夸克影视源", vt.Title)
		}
		shareURL = valid[0].URL
		sharePwd = valid[0].Password
		vt.ShareURL = shareURL
		vt.SharePwd = sharePwd
		if len(valid) > 1 {
			maxFB := len(valid)
			if maxFB > 3 {
				maxFB = 3
			}
			vt.FallbackURLs = valid[1:maxFB]
		}
	}

	if attempt > 0 {
		// Build a deduplicated fallback candidate list from parent.Sources + vt.FallbackURLs.
		var sources []*VirtualTitle
		if vt.FromChart && len(vt.Sources) > 0 {
			sources = vt.Sources
		} else if vt.ParentChartGUID != "" {
			if parent := m.store.GetTitle(vt.ParentChartGUID); parent != nil {
				sources = parent.Sources
			}
		}
		primaryURL := strings.TrimSpace(shareURL)
		seen := map[string]struct{}{}
		if primaryURL != "" {
			seen[primaryURL] = struct{}{}
		}
		type fbCand struct {
			vt  *VirtualTitle
			url string
			pwd string
		}
		var pool []fbCand
		for _, s := range sources {
			if s == nil {
				continue
			}
			u := strings.TrimSpace(s.ShareURL)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			pool = append(pool, fbCand{vt: s, url: u, pwd: s.SharePwd})
		}
		for _, fb := range vt.FallbackURLs {
			u := strings.TrimSpace(fb.URL)
			if u == "" {
				continue
			}
			if _, dup := seen[u]; dup {
				continue
			}
			seen[u] = struct{}{}
			pool = append(pool, fbCand{url: u, pwd: fb.Password})
		}
		idx := attempt - 1
		if idx >= len(pool) {
			return QualityStream{}, errors.New("无更多候补夸克分享源")
		}
		chosen := pool[idx]
		shareURL = chosen.url
		sharePwd = chosen.pwd
		fileID = ""
		if chosen.vt != nil {
			if !chosen.vt.Inspected && chosen.vt.ShareURL != "" && m.deps.Inspector != nil {
				iCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				_, files, err := m.deps.Inspector.InspectShareForFnMedia(iCtx, chosen.vt.ShareURL, chosen.vt.SharePwd)
				cancel()
				if err == nil && len(files) > 0 {
					m.store.SetEpisodes(chosen.vt.GUID, files)
				}
			}
			if len(chosen.vt.Episodes) > 0 {
				epIdx := ref.EpIndex
				if epIdx < 0 {
					epIdx = 0
				}
				if epIdx >= len(chosen.vt.Episodes) {
					epIdx = len(chosen.vt.Episodes) - 1
				}
				fileID = chosen.vt.Episodes[epIdx].FileID
			}
		}
	}
	if strings.TrimSpace(shareURL) == "" {
		return QualityStream{}, errors.New("缺少可用的夸克分享链接")
	}
	mediaType := "movie"
	if vt.IsTV {
		mediaType = "tv"
	}
	return m.deps.Resolver.Resolve4K302ForFnMedia(ctx, shareURL, sharePwd, fileID, vt.Title, mediaType)
}

func (m *Manager) persistedEnabled(ctx context.Context) bool {
	if m.deps.Settings == nil {
		return false
	}
	v, err := m.deps.Settings.GetSetting(ctx, SettingEnabled)
	if err != nil {
		return false
	}
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "true" || v == "1" || v == "yes"
}

// AutoRestore attempts to re-enable takeover on boot if the user had explicitly enabled it earlier.
// It fails safely without blocking or crashing MoonCast on non-fnOS hosts.
func (m *Manager) AutoRestore(ctx context.Context) {
	if !m.persistedEnabled(ctx) {
		return
	}
	go func() {
		waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		for {
			report := DetectEnv(waitCtx, m.deps.EnvOpts)
			if report.CanEnable {
				if err := m.socketMgr.Enable(waitCtx); err != nil {
					if m.deps.Logger != nil {
						m.deps.Logger.Warn("飞牛影视开机自动恢复接管失败", "err", err)
					}
				} else if m.deps.Logger != nil {
					m.deps.Logger.Info("飞牛影视接管已随服务自动恢复", "socket", m.mainSock)
				}
				return
			}
			// If platform/privilege fails permanently, stop waiting immediately.
			for _, c := range report.Checks {
				if (c.Key == "platform" || c.Key == "privilege") && c.Status == StatusFail {
					if m.deps.Logger != nil {
						m.deps.Logger.Warn("当前环境不支持飞牛影视接管，已跳过自动恢复", "reason", report.Reason)
					}
					return
				}
			}
			select {
			case <-waitCtx.Done():
				return
			case <-time.After(1 * time.Second):
			}
		}
	}()
}

func (m *Manager) Enable(ctx context.Context) (StatusSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.socketMgr.Enable(ctx); err != nil {
		m.eventLog.Add(LogEntry{Level: "error", Stage: "socket", Client: "System", Status: 412, Message: "开启接管失败: " + err.Error()})
		snap := m.buildStatusLocked(ctx)
		return snap, err
	}
	if m.deps.Settings != nil {
		_ = m.deps.Settings.SetSetting(ctx, SettingEnabled, "true")
	}
	m.eventLog.Add(LogEntry{Level: "info", Stage: "socket", Client: "System", Status: 200, Message: "已开启飞牛影视接管 (" + m.mainSock + ")"})
	if m.deps.Logger != nil {
		m.deps.Logger.Info("飞牛影视接管已开启", "main_sock", m.mainSock, "upstream_sock", m.upstreamSock)
	}
	return m.buildStatusLocked(ctx), nil
}

func (m *Manager) Disable(ctx context.Context) (StatusSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	err := m.socketMgr.Disable(ctx)
	if m.deps.Settings != nil {
		_ = m.deps.Settings.SetSetting(ctx, SettingEnabled, "false")
	}
	m.eventLog.Add(LogEntry{Level: "info", Stage: "socket", Client: "System", Status: 200, Message: "已关闭飞牛影视接管并还原官方 socket"})
	if m.deps.Logger != nil {
		m.deps.Logger.Info("飞牛影视接管已关闭并还原官方 socket", "main_sock", m.mainSock)
	}
	return m.buildStatusLocked(ctx), err
}

func (m *Manager) Rebind(ctx context.Context) (StatusSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_ = m.socketMgr.Disable(ctx)
	if err := m.socketMgr.Enable(ctx); err != nil {
		return m.buildStatusLocked(ctx), err
	}
	if m.deps.Settings != nil {
		_ = m.deps.Settings.SetSetting(ctx, SettingEnabled, "true")
	}
	return m.buildStatusLocked(ctx), nil
}

func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stateStore != nil {
		m.stateStore.ScheduleTitlesSave(m.store.ExportSnapshot())
		m.stateStore.FlushNow()
	}
	if m.socketMgr.IsActive() {
		_ = m.socketMgr.Disable(ctx)
		if m.deps.Logger != nil {
			m.deps.Logger.Info("优雅停机：已自动还原飞牛影视官方 socket", "main_sock", m.mainSock)
		}
	}
}

func (m *Manager) Status(ctx context.Context) StatusSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.buildStatusLocked(ctx)
}

func (m *Manager) Logs(level string, limit int) []LogEntry {
	if m.eventLog == nil {
		return nil
	}
	return m.eventLog.List(level, limit)
}

func (m *Manager) ClearLogs() {
	if m.eventLog != nil {
		m.eventLog.Clear()
	}
}

func (m *Manager) buildStatusLocked(ctx context.Context) StatusSnapshot {
	report := DetectEnv(ctx, m.deps.EnvOpts)
	active := m.socketMgr.IsActive()
	enabled := m.persistedEnabled(ctx) || active
	enabledAt := m.socketMgr.EnabledAt()

	var enabledAtStr string
	var enabledAtUnix int64
	if !enabledAt.IsZero() {
		enabledAtStr = enabledAt.Format("01/02 15:04")
		enabledAtUnix = enabledAt.Unix()
	}

	statusText := "未开启飞牛影视接管，点击上方开关即可在飞牛搜索框注入【在线】片源"
	if active {
		if enabledAtStr != "" {
			statusText = fmt.Sprintf("自 %s 起，飞牛影视搜索框可直接搜到在线片源并播放夸克 4K", enabledAtStr)
		} else {
			statusText = "飞牛影视接管运行中，搜索框可直接搜到在线片源"
		}
	} else if !report.CanEnable {
		statusText = report.Reason
	}

	var diag strings.Builder
	diag.WriteString("MoonCast 飞牛影视接管诊断报告\n")
	diag.WriteString(fmt.Sprintf("接管状态: active=%v enabled=%v supported=%v owner=%s\n", active, enabled, report.Supported, report.Owner))
	diag.WriteString(fmt.Sprintf("主 Socket: %s\n暂存 Socket: %s\n", m.mainSock, m.upstreamSock))
	diag.WriteString("画质策略: 夸克 TV 4K 转码流 · HTTP 302 直连（非原画，0 NAS 流量）\n")
	for _, c := range report.Checks {
		diag.WriteString(fmt.Sprintf("- [%s] %s: %s\n", c.Status, c.Label, c.Detail))
	}

	return StatusSnapshot{
		Enabled:         enabled,
		Active:          active,
		Supported:       report.Supported,
		CanEnable:       report.CanEnable,
		StatusText:      statusText,
		Reason:          report.Reason,
		Owner:           report.Owner,
		EnabledAt:       enabledAtStr,
		EnabledAtUnix:   enabledAtUnix,
		MainSockPath:    m.mainSock,
		UpstreamSock:    m.upstreamSock,
		InjectedCount:   m.store.Count(),
		QualityStrategy: "夸克 4K · 302 直连",
		LastResolveMs:   m.orchestrator.LastResolveMs(),
		Checks:          report.Checks,
		Stats:           m.orchestrator.Stats(),
		DiagnosticsText: strings.TrimSpace(diag.String()),
	}
}

// SelfCheck executes an end-to-end search injection self-check against the live hijacked socket
// (or directly against the in-memory bridge handler if takeover is currently inactive).
func (m *Manager) SelfCheck(ctx context.Context, keyword string) SelfCheckResult {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		keyword = "庆余年"
	}
	started := time.Now()
	qURL := "/v/api/v1/search/list?q=" + url.QueryEscape(keyword)

	var body []byte
	var statusCode int
	var reqErr error

	if m.socketMgr.IsActive() {
		client := &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				DialContext: dialUnix(m.mainSock),
			},
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+qURL, nil)
		resp, err := client.Do(req)
		if err != nil {
			reqErr = err
		} else {
			statusCode = resp.StatusCode
			body, reqErr = io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
			_ = resp.Body.Close()
		}
	} else {
		// Dry probe directly through bridgeRouter using an empty official upstream stub.
		stubUpstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, fnOK([]any{}))
		})
		probeRouter := newBridgeRouter(stubUpstream, m.store, m.orchestrator, m.hlsBridge, m.eventLog, m.stateStore, m.chartsCache, m.GetConfig, m.deps)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, qURL, nil).WithContext(ctx)
		probeRouter.ServeHTTP(rec, req)
		statusCode = rec.Code
		body = rec.Body.Bytes()
	}

	elapsed := time.Since(started).Milliseconds()
	if reqErr != nil || statusCode != http.StatusOK {
		msg := "搜索链路自检失败"
		if reqErr != nil {
			msg = fmt.Sprintf("搜索链路自检失败：%v", reqErr)
		} else {
			msg = fmt.Sprintf("搜索链路自检返回异常状态码 HTTP %d", statusCode)
		}
		return SelfCheckResult{
			OK:        false,
			Keyword:   keyword,
			ElapsedMs: elapsed,
			Message:   msg,
		}
	}

	var parsed struct {
		Data []struct {
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return SelfCheckResult{
			OK:        false,
			Keyword:   keyword,
			ElapsedMs: elapsed,
			Message:   "搜索响应 JSON 解析失败：" + err.Error(),
		}
	}

	total := len(parsed.Data)
	online := 0
	samples := make([]string, 0, 4)
	for _, row := range parsed.Data {
		if strings.HasPrefix(row.Title, onlineTag) {
			online++
			if len(samples) < 4 {
				samples = append(samples, row.Title)
			}
		}
	}

	if online == 0 {
		return SelfCheckResult{
			OK:          false,
			Keyword:     keyword,
			ElapsedMs:   elapsed,
			TotalCount:  total,
			OnlineCount: 0,
			Samples:     samples,
			Message:     fmt.Sprintf("搜索链路连通（%d ms），但未返回【在线】卡片（请检查 PanSou 插件或夸克配置）", elapsed),
		}
	}

	return SelfCheckResult{
		OK:          true,
		Keyword:     keyword,
		ElapsedMs:   elapsed,
		TotalCount:  total,
		OnlineCount: online,
		Samples:     samples,
		Message:     fmt.Sprintf("注入正常 · %d ms", elapsed),
	}
}
