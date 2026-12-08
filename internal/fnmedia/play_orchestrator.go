package fnmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type ResolveFunc func(ctx context.Context, mediaGUID string, attempt int) (QualityStream, error)

type OrchestratorConfig struct {
	ShortWait           time.Duration
	MaxRetries          int
	MaxFallbackAttempts int
	FailCooldown        time.Duration
	CacheTTL            time.Duration
	Now                 func() time.Time
	HLSBridge           *HLSBridge
	EventLog            *EventLog
}

type PlayOrchestrator struct {
	mu        sync.Mutex
	config    OrchestratorConfig
	resolve   ResolveFunc
	hlsBridge *HLSBridge
	eventLog  *EventLog

	cache          map[string]cacheEntry
	flights        map[string]*flightEntry
	cooldowns      map[string]cooldownEntry
	selectedSource map[string]int
	sourceGen      map[string]int
	preferDirect   bool

	statPrearm        atomic.Int64
	statResolveRuns   atomic.Int64
	statHits302       atomic.Int64
	statRetries302    atomic.Int64
	statHLSPlace      atomic.Int64
	statFallbackSw    atomic.Int64
	statLastResolveMs atomic.Int64
}

type cacheEntry struct {
	stream    QualityStream
	expiresAt time.Time
}

type flightEntry struct {
	done   chan struct{}
	result QualityStream
	err    error
}

type cooldownEntry struct {
	until time.Time
}

var (
	errNoSourceAvailable = errors.New("no source available")
	errResolveFailed     = errors.New("resolve failed")
)

func NewPlayOrchestrator(resolve ResolveFunc, cfg OrchestratorConfig) *PlayOrchestrator {
	cfg = withDefaults(cfg)
	return &PlayOrchestrator{
		config:    cfg,
		resolve:   resolve,
		hlsBridge: cfg.HLSBridge,
		eventLog:  cfg.EventLog,
		cache:          make(map[string]cacheEntry),
		flights:        make(map[string]*flightEntry),
		cooldowns:      make(map[string]cooldownEntry),
		selectedSource: make(map[string]int),
		sourceGen:      make(map[string]int),
		preferDirect:   true,
	}
}

func (o *PlayOrchestrator) ApplyConfig(cfg FnMediaConfig) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if cfg.ShortWaitSec >= 3 && cfg.ShortWaitSec <= 30 {
		o.config.ShortWait = time.Duration(cfg.ShortWaitSec) * time.Second
	}
	if cfg.AutoFallbackOnError {
		o.config.MaxFallbackAttempts = 3
	} else {
		o.config.MaxFallbackAttempts = 1
	}
	o.preferDirect = cfg.PreferDirectOriginal
}

func (o *PlayOrchestrator) SelectSourceByBitrate(mediaGUID string, bitrate int) (int, bool) {
	idx, ok := sourceIndexFromBitrate(bitrate)
	if !ok || strings.TrimSpace(mediaGUID) == "" {
		return 0, false
	}
	o.mu.Lock()
	o.selectedSource[mediaGUID] = idx
	o.sourceGen[mediaGUID]++
	delete(o.cache, mediaGUID)
	delete(o.cooldowns, mediaGUID)
	delete(o.flights, mediaGUID)
	o.mu.Unlock()
	return idx, true
}

func (o *PlayOrchestrator) GetSelectedSource(mediaGUID string) (int, bool) {
	o.mu.Lock()
	idx, ok := o.selectedSource[mediaGUID]
	o.mu.Unlock()
	return idx, ok
}

func (o *PlayOrchestrator) ClearCache() {
	o.mu.Lock()
	o.cache = make(map[string]cacheEntry)
	o.cooldowns = make(map[string]cooldownEntry)
	o.mu.Unlock()
}

func withDefaults(cfg OrchestratorConfig) OrchestratorConfig {
	if cfg.ShortWait <= 0 {
		cfg.ShortWait = 2500 * time.Millisecond
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 4
	}
	if cfg.MaxFallbackAttempts <= 0 {
		cfg.MaxFallbackAttempts = 3
	}
	if cfg.FailCooldown <= 0 {
		cfg.FailCooldown = 60 * time.Second
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = 25 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return cfg
}

func (o *PlayOrchestrator) now() time.Time {
	return o.config.Now()
}

func (o *PlayOrchestrator) LastResolveMs() int64 {
	return o.statLastResolveMs.Load()
}

func (o *PlayOrchestrator) Stats() map[string]int64 {
	return map[string]int64{
		"prearm_calls":      o.statPrearm.Load(),
		"resolve_runs":      o.statResolveRuns.Load(),
		"hits_302":          o.statHits302.Load(),
		"retries_302":       o.statRetries302.Load(),
		"hls_placeholders":  o.statHLSPlace.Load(),
		"fallback_switches": o.statFallbackSw.Load(),
	}
}

func (o *PlayOrchestrator) PreArm(mediaGUID string) {
	o.statPrearm.Add(1)

	o.mu.Lock()
	now := o.now()
	if ent, ok := o.cache[mediaGUID]; ok && now.Before(ent.expiresAt) {
		o.mu.Unlock()
		return
	}
	if cd, ok := o.cooldowns[mediaGUID]; ok && now.Before(cd.until) {
		o.mu.Unlock()
		return
	}
	if _, ok := o.flights[mediaGUID]; ok {
		o.mu.Unlock()
		return
	}

	done := make(chan struct{})
	flight := &flightEntry{done: done}
	o.flights[mediaGUID] = flight
	o.mu.Unlock()

	go o.runResolve(mediaGUID, flight)
}

func (o *PlayOrchestrator) runResolve(mediaGUID string, flight *flightEntry) {
	started := time.Now()
	o.mu.Lock()
	startGen := o.sourceGen[mediaGUID]
	o.mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			o.mu.Lock()
			if o.sourceGen[mediaGUID] == startGen {
				o.cooldowns[mediaGUID] = cooldownEntry{until: o.now().Add(o.config.FailCooldown)}
			}
			flight.err = errors.New("resolve panic recovered")
			if o.flights[mediaGUID] == flight {
				delete(o.flights, mediaGUID)
			}
			o.mu.Unlock()
		}
		close(flight.done)
	}()

	if o.resolve == nil {
		o.mu.Lock()
		o.cooldowns[mediaGUID] = cooldownEntry{until: o.now().Add(o.config.FailCooldown)}
		flight.err = errors.New("resolver not configured")
		delete(o.flights, mediaGUID)
		o.mu.Unlock()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var lastErr error

	for attempt := 0; attempt < o.config.MaxFallbackAttempts; attempt++ {
		if attempt > 0 {
			o.statFallbackSw.Add(1)
			o.logEvent("warn", "play", "", http.StatusOK, 0, fmt.Sprintf("主源解析失败，切换第 %d 顺位备源 (mg=%s)", attempt+1, shortMG(mediaGUID)))
		}
		o.statResolveRuns.Add(1)

		stream, err := o.resolve(ctx, mediaGUID, attempt)
		if err == nil && strings.TrimSpace(stream.URL) == "" {
			err = errors.New("empty stream url")
		}
		if err == nil {
			elapsed := time.Since(started).Milliseconds()
			o.statLastResolveMs.Store(elapsed)
			o.logEvent("info", "play", "", http.StatusOK, elapsed, fmt.Sprintf("4K 流解析就绪 [%s/%s] (mg=%s)", stream.Resolution, stream.Format, shortMG(mediaGUID)))
			o.mu.Lock()
			if o.sourceGen[mediaGUID] == startGen {
				exp := o.now().Add(o.config.CacheTTL)
				if !stream.ExpiresAt.IsZero() && stream.ExpiresAt.Before(exp) {
					exp = stream.ExpiresAt
				}
				o.cache[mediaGUID] = cacheEntry{
					stream:    stream,
					expiresAt: exp,
				}
				delete(o.cooldowns, mediaGUID)
			}
			flight.result = stream
			flight.err = nil
			if o.flights[mediaGUID] == flight {
				delete(o.flights, mediaGUID)
			}
			o.mu.Unlock()
			return
		}
		lastErr = err
		o.logEvent("warn", "play", "", http.StatusBadGateway, time.Since(started).Milliseconds(), fmt.Sprintf("第 %d 次转存/解析失败 (mg=%s): %v", attempt+1, shortMG(mediaGUID), err))
	}

	o.logEvent("error", "play", "", http.StatusBadGateway, time.Since(started).Milliseconds(), fmt.Sprintf("所有候补源均失败，进入 %ds 冷却 (mg=%s): %v", int(o.config.FailCooldown.Seconds()), shortMG(mediaGUID), lastErr))
	o.mu.Lock()
	o.cooldowns[mediaGUID] = cooldownEntry{until: o.now().Add(o.config.FailCooldown)}
	flight.err = lastErr
	delete(o.flights, mediaGUID)
	o.mu.Unlock()
}

// HandlePlayHandshake waits briefly for the pre-armed stream so it can pick the exact wrapper
// ("MP4" + /direct for transcoded MP4 or playable originals; "HLS" + /main.m3u8 for HLS streams),
// eliminating first-click freezes and Web hls.js/MP4 CORS mismatches.
func (o *PlayOrchestrator) HandlePlayHandshake(w http.ResponseWriter, r *http.Request, mediaGUID, videoGUID, wrapper string) {
	if strings.TrimSpace(mediaGUID) == "" {
		writeJSON(w, http.StatusOK, buildPlayResponse("", videoGUID, "", wrapper))
		return
	}
	prof := parseClientProfile(r.UserAgent())
	o.mu.Lock()
	preferDirect := o.preferDirect
	o.mu.Unlock()

	stream, pending, err := o.resolveStreamForRequest(r, mediaGUID)
	if err == nil && !pending {
		isHLS := strings.EqualFold(stream.Format, "hls") || strings.Contains(strings.ToLower(stream.URL), ".m3u8")
		// Prefer /direct + MP4 wrapper when:
		// 1) OriginalURL is ready & compatible with this client, OR
		// 2) Quark transcode stream itself is progressive MP4 (not .m3u8) — crucial for Web browsers!
		if (preferDirect && stream.OriginalURL != "" && (!prof.IsWeb || stream.WebPlayable)) || !isHLS {
			playLink := formatPlayLinkForClient(r, "/v/media/mc/"+mediaGUID+"/direct")
			writeJSON(w, http.StatusOK, buildPlayResponse(mediaGUID, videoGUID, playLink, "MP4"))
			return
		}
		playLink := formatPlayLinkForClient(r, "/v/media/mc/"+mediaGUID+"/main.m3u8?q=4k&mode=hls")
		writeJSON(w, http.StatusOK, buildPlayResponse(mediaGUID, videoGUID, playLink, "HLS"))
		return
	}

	if wrapper == "" {
		wrapper = "HLS"
	}
	playLink := "/v/media/mc/" + mediaGUID + "/main.m3u8?q=4k&mode=hls"
	if strings.EqualFold(wrapper, "MP4") {
		playLink = "/v/media/mc/" + mediaGUID + "/play?q=4k&mode=mp4"
	}
	playLink = formatPlayLinkForClient(r, playLink)
	writeJSON(w, http.StatusOK, buildPlayResponse(mediaGUID, videoGUID, playLink, wrapper))
}

func (o *PlayOrchestrator) HandleMediaDeliver(w http.ResponseWriter, r *http.Request, mediaGUID string) {
	stream, pending, err := o.resolveStreamForRequest(r, mediaGUID)
	if err != nil {
		if errors.Is(err, errNoSourceAvailable) {
			o.logEvent("warn", "play", r.UserAgent(), http.StatusServiceUnavailable, 0, fmt.Sprintf("命中失败冷却拦截 503 (mg=%s)", shortMG(mediaGUID)))
			w.Header().Set("X-MoonCast-Cooldown", "1")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "no source available", http.StatusServiceUnavailable)
			return
		}
		if errors.Is(err, errResolveFailed) {
			o.logEvent("error", "play", r.UserAgent(), http.StatusBadGateway, 0, fmt.Sprintf("播放解析未就绪 (mg=%s)", shortMG(mediaGUID)))
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "resolve failed", http.StatusBadGateway)
			return
		}
		return
	}
	if pending {
		if isHLSRequest(r) {
			o.logEvent("info", "hls", r.UserAgent(), http.StatusOK, o.config.ShortWait.Milliseconds(), fmt.Sprintf("转存耗时超短窗，下发 1.5s 动态占位 M3U8 保活 (mg=%s)", shortMG(mediaGUID)))
			o.serveHLSPlaceholder(w)
			return
		}
		retry := parseRetry(r)
		if retry < o.config.MaxRetries {
			next := retry + 1
			o.statRetries302.Add(1)
			o.logEvent("info", "302", r.UserAgent(), http.StatusFound, o.config.ShortWait.Milliseconds(), fmt.Sprintf("转存中，302 retry=%d 续跳保活 (mg=%s)", next, shortMG(mediaGUID)))
			loc := "/v/media/mc/" + mediaGUID + "/play?q=4k&retry=" + strconv.Itoa(next)
			w.Header().Set("Location", loc)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-MoonCast-Retry", strconv.Itoa(next))
			w.WriteHeader(http.StatusFound)
			return
		}
		o.logEvent("error", "play", r.UserAgent(), http.StatusGatewayTimeout, o.config.ShortWait.Milliseconds(), fmt.Sprintf("超过最大保活重试次数 %d，返回 504 (mg=%s)", o.config.MaxRetries, shortMG(mediaGUID)))
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "gateway timeout", http.StatusGatewayTimeout)
		return
	}
	o.deliverReadyStream(w, r, mediaGUID, stream)
}

func (o *PlayOrchestrator) HandleDirectDeliver(w http.ResponseWriter, r *http.Request, mediaGUID string) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Range, If-Range")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if o.hlsBridge == nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "direct delivery unavailable", http.StatusServiceUnavailable)
		return
	}

	stream, pending, err := o.resolveStreamForRequest(r, mediaGUID)
	if err != nil {
		if errors.Is(err, errNoSourceAvailable) {
			o.logEvent("warn", "direct", r.UserAgent(), http.StatusServiceUnavailable, 0, fmt.Sprintf("直出命中失败冷却 503 (mg=%s)", shortMG(mediaGUID)))
			w.Header().Set("X-MoonCast-Cooldown", "1")
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "no source available", http.StatusServiceUnavailable)
			return
		}
		if errors.Is(err, errResolveFailed) {
			o.logEvent("error", "direct", r.UserAgent(), http.StatusServiceUnavailable, 0, fmt.Sprintf("直出解析失败 503 (mg=%s)", shortMG(mediaGUID)))
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "resolve failed", http.StatusServiceUnavailable)
			return
		}
		return
	}
	if pending {
		retry := parseRetry(r)
		if retry < o.config.MaxRetries {
			next := retry + 1
			o.statRetries302.Add(1)
			o.logEvent("info", "direct", r.UserAgent(), http.StatusFound, o.config.ShortWait.Milliseconds(), fmt.Sprintf("直出转存中，302 retry=%d (mg=%s)", next, shortMG(mediaGUID)))
			loc := "/v/media/mc/" + mediaGUID + "/direct?retry=" + strconv.Itoa(next)
			w.Header().Set("Location", loc)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-MoonCast-Retry", strconv.Itoa(next))
			w.WriteHeader(http.StatusFound)
			return
		}
		o.logEvent("error", "direct", r.UserAgent(), http.StatusServiceUnavailable, o.config.ShortWait.Milliseconds(), fmt.Sprintf("直出超过最大重试 %d，返回 503 (mg=%s)", o.config.MaxRetries, shortMG(mediaGUID)))
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "no source available", http.StatusServiceUnavailable)
		return
	}

	o.deliverDirectStream(w, r, mediaGUID, stream)
}

func (o *PlayOrchestrator) resolveStreamForRequest(r *http.Request, mediaGUID string) (QualityStream, bool, error) {
	now := o.now()

	if stream, ok := o.getReadyStream(mediaGUID, now); ok {
		return stream, false, nil
	}

	if o.inCooldown(mediaGUID, now) {
		return QualityStream{}, false, errNoSourceAvailable
	}

	done := o.prearmAndGetDone(mediaGUID)

	if stream, ok := o.getReadyStream(mediaGUID, o.now()); ok {
		return stream, false, nil
	}

	if done == nil {
		if o.inCooldown(mediaGUID, o.now()) {
			return QualityStream{}, false, errNoSourceAvailable
		}
		return QualityStream{}, false, errResolveFailed
	}

	timer := time.NewTimer(o.config.ShortWait)
	defer timer.Stop()

	select {
	case <-done:
		if stream, ok := o.getReadyStream(mediaGUID, o.now()); ok {
			return stream, false, nil
		}
		o.logEvent("error", "play", r.UserAgent(), http.StatusBadGateway, 0, fmt.Sprintf("短窗等待后解析失败 (mg=%s)", shortMG(mediaGUID)))
		return QualityStream{}, false, errResolveFailed

	case <-timer.C:
		return QualityStream{}, true, nil

	case <-r.Context().Done():
		return QualityStream{}, false, r.Context().Err()
	}
}

func (o *PlayOrchestrator) deliverDirectStream(w http.ResponseWriter, r *http.Request, mediaGUID string, stream QualityStream) {
	prof := parseClientProfile(r.UserAgent())
	o.mu.Lock()
	preferDirect := o.preferDirect
	o.mu.Unlock()
	if preferDirect && stream.OriginalURL != "" && (!prof.IsWeb || stream.WebPlayable) {
		if stream.DirectNoCookie && !prof.IsWeb {
			o.statHits302.Add(1)
			o.logEvent("info", "direct", r.UserAgent(), http.StatusFound, 0, fmt.Sprintf("直出无 Cookie 302 CDN (mg=%s)", shortMG(mediaGUID)))
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, stream.OriginalURL, http.StatusFound)
			return
		}
		o.logEvent("info", "direct", r.UserAgent(), http.StatusOK, 0, fmt.Sprintf("直出服务端注入 Cookie 透传 (mg=%s)", shortMG(mediaGUID)))
		o.hlsBridge.ServeDirect(w, r, stream.OriginalURL, stream.OriginalHeaders)
		return
	}

	isHLS := strings.EqualFold(stream.Format, "hls") || strings.Contains(strings.ToLower(stream.URL), ".m3u8")
	if isHLS && o.hlsBridge.NeedsWebHLSProxy(r) {
		started := time.Now()
		if err := o.hlsBridge.ServeRewrittenM3U8(w, r, stream.URL); err != nil {
			o.logEvent("error", "hls", r.UserAgent(), http.StatusBadGateway, time.Since(started).Milliseconds(), fmt.Sprintf("直出 Web M3U8 代理失败 (mg=%s): %v", shortMG(mediaGUID), err))
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "hls manifest failed", http.StatusBadGateway)
			return
		}
		o.statHits302.Add(1)
		o.logEvent("info", "hls", r.UserAgent(), http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("直出 Web 同源 M3U8 (mg=%s)", shortMG(mediaGUID)))
		return
	}
	if strings.EqualFold(stream.Format, "hls") {
		o.statHits302.Add(1)
		o.logEvent("info", "direct", r.UserAgent(), http.StatusFound, 0, fmt.Sprintf("直出原生 HLS 302 (mg=%s)", shortMG(mediaGUID)))
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, stream.URL, http.StatusFound)
		return
	}
	o.logEvent("info", "direct", r.UserAgent(), http.StatusOK, 0, fmt.Sprintf("直出 MP4 透传 (mg=%s)", shortMG(mediaGUID)))
	o.hlsBridge.ServeDirect(w, r, stream.URL, nil)
}

func (o *PlayOrchestrator) ServePlaceholderTS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(placeholderTSPacket())
}

func (o *PlayOrchestrator) prearmAndGetDone(mediaGUID string) chan struct{} {
	o.PreArm(mediaGUID)
	o.mu.Lock()
	defer o.mu.Unlock()
	if f, ok := o.flights[mediaGUID]; ok {
		return f.done
	}
	return nil
}

func (o *PlayOrchestrator) getReadyStream(mediaGUID string, now time.Time) (QualityStream, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	ent, ok := o.cache[mediaGUID]
	if !ok || !now.Before(ent.expiresAt) {
		return QualityStream{}, false
	}
	return ent.stream, true
}

func (o *PlayOrchestrator) inCooldown(mediaGUID string, now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	cd, ok := o.cooldowns[mediaGUID]
	return ok && now.Before(cd.until)
}

func (o *PlayOrchestrator) deliverReadyStream(w http.ResponseWriter, r *http.Request, mediaGUID string, stream QualityStream) {
	isHLS := strings.EqualFold(stream.Format, "hls") || strings.Contains(strings.ToLower(stream.URL), ".m3u8")
	if isHLS && o.hlsBridge != nil && o.hlsBridge.NeedsWebHLSProxy(r) {
		started := time.Now()
		if err := o.hlsBridge.ServeRewrittenM3U8(w, r, stream.URL); err != nil {
			o.logEvent("error", "hls", r.UserAgent(), http.StatusBadGateway, time.Since(started).Milliseconds(), fmt.Sprintf("Web 同源 M3U8 代理拉取失败 (mg=%s): %v", shortMG(mediaGUID), err))
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "hls manifest failed", http.StatusBadGateway)
			return
		}
		o.statHits302.Add(1)
		o.logEvent("info", "hls", r.UserAgent(), http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("Web 浏览器走同源 M3U8+CORS 代理出画 [%s] (mg=%s)", stream.Resolution, shortMG(mediaGUID)))
		return
	}

	if !isHLS && o.hlsBridge != nil && o.hlsBridge.NeedsWebHLSProxy(r) {
		o.logEvent("info", "direct", r.UserAgent(), http.StatusOK, 0, fmt.Sprintf("Web 浏览器非 HLS 流降级同源 206 Range 透传 [%s] (mg=%s)", stream.Resolution, shortMG(mediaGUID)))
		o.hlsBridge.ServeDirect(w, r, stream.URL, nil)
		return
	}

	o.statHits302.Add(1)
	o.logEvent("info", "302", r.UserAgent(), http.StatusFound, 0, fmt.Sprintf("原生端 302 直连夸克 %s 流 (mg=%s)", stream.Resolution, shortMG(mediaGUID)))
	w.Header().Set("Location", stream.URL)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-MoonCast-Delivery", "302-4k")
	w.WriteHeader(http.StatusFound)
}

func (o *PlayOrchestrator) logEvent(level, stage, ua string, status int, elapsedMs int64, msg string) {
	if o.eventLog == nil {
		return
	}
	client := "System"
	if ua != "" {
		client = DetectClient(ua)
	}
	o.eventLog.Add(LogEntry{
		Level:     level,
		Stage:     stage,
		Client:    client,
		Status:    status,
		ElapsedMs: elapsedMs,
		Message:   msg,
	})
}

func shortMG(mg string) string {
	if len(mg) > 10 {
		return mg[:10]
	}
	return mg
}

func (o *PlayOrchestrator) serveHLSPlaceholder(w http.ResponseWriter) {
	o.statHLSPlace.Add(1)
	body := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-TARGETDURATION:2",
		"#EXT-X-MEDIA-SEQUENCE:0",
		"#EXTINF:2.0,",
		"/v/media/mc/placeholder.ts",
		"",
	}, "\n")
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("X-MoonCast-Placeholder", "1")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}

func isHLSRequest(r *http.Request) bool {
	if strings.EqualFold(r.URL.Query().Get("mode"), "hls") {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	if strings.Contains(accept, "mpegurl") {
		return true
	}
	lowerPath := strings.ToLower(r.URL.Path)
	if strings.Contains(lowerPath, "/hls/") || strings.HasSuffix(lowerPath, ".m3u8") {
		return true
	}
	return false
}

func parseRetry(r *http.Request) int {
	v := r.URL.Query().Get("retry")
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func placeholderTSPacket() []byte {
	pkt := make([]byte, 188)
	pkt[0] = 0x47
	pkt[1] = 0x1F
	pkt[2] = 0xFF
	pkt[3] = 0x10
	return pkt
}
