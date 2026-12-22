package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"mooncast/internal/logger"
)

type realIPCtxKey struct{}

// isTrustedProxyIP 判断底层 TCP 对端是否为本机或内网代理（如 SakuraFrp frpc / Docker 网桥 / 本地 Nginx）。
// 仅当连接来自可信代理时，才解析 X-Forwarded-For / X-Real-IP，彻底阻断公网直连伪造头。
func isTrustedProxyIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

func parseHostIP(addr string) string {
	s := strings.TrimSpace(addr)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.Trim(s, "[]")
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return s
}

// extractTrustedClientIP 防伪造真实 IP 提取：
// 1. 底层 TCP 非可信内网代理时，直接取 TCP RemoteAddr（无视一切客户端伪造头）。
// 2. 底层 TCP 为可信代理（如 127.0.0.1 的 SakuraFrp）时，忽略可伪造的 True-Client-IP，
//    从 X-Forwarded-For 右侧向左找第一个非内网公网 IP（由外层可信代理追加，客户端无法篡改）。
func extractTrustedClientIP(r *http.Request) string {
	peerIP := parseHostIP(r.RemoteAddr)
	if !isTrustedProxyIP(peerIP) {
		return peerIP
	}

	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		var rightmostValid string
		for i := len(parts) - 1; i >= 0; i-- {
			cand := parseHostIP(parts[i])
			if cand == "" || net.ParseIP(cand) == nil {
				continue
			}
			if rightmostValid == "" {
				rightmostValid = cand
			}
			if !isTrustedProxyIP(cand) {
				return cand
			}
		}
		if rightmostValid != "" {
			return rightmostValid
		}
	}

	if xr := parseHostIP(r.Header.Get("X-Real-IP")); xr != "" && net.ParseIP(xr) != nil {
		return xr
	}
	return peerIP
}

func trustedRealIPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		realIP := extractTrustedClientIP(r)
		if realIP != "" {
			r.RemoteAddr = realIP
			ctx := context.WithValue(r.Context(), realIPCtxKey{}, realIP)
			ctx = logger.WithRequestActor(ctx, "", realIP)
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

func resolvedClientIP(r *http.Request) string {
	if v, ok := r.Context().Value(realIPCtxKey{}).(string); ok && v != "" {
		return v
	}
	return extractTrustedClientIP(r)
}

// ---- 分档 IP 令牌桶限流 + 高频压测自动短封 ----

type rateTier string

const (
	tierExempt rateTier = "exempt"
	tierHome   rateTier = "home"
	tierSearch rateTier = "search"
	tierAuth   rateTier = "auth"
	tierHeavy  rateTier = "heavy"
	tierPlay   rateTier = "play"
	tierStream rateTier = "stream"
	tierMedia  rateTier = "media"
	tierAPI    rateTier = "api"
)

type tierConfig struct {
	ratePerSec float64
	burst      float64
}

var defaultTierConfigs = map[rateTier]tierConfig{
	tierHome:   {ratePerSec: 2.0, burst: 5},   // 首页豆瓣榜单/分类（防狂刷首页）
	tierSearch: {ratePerSec: 0.5, burst: 3},   // 搜片接口（慢阻塞重IO，单IP独立计数）
	tierAuth:   {ratePerSec: 0.5, burst: 5},   // 登录/注册/验证码敏感接口
	tierHeavy:  {ratePerSec: 2.0, burst: 6},   // 分享解析/刮削/开房/追更执行
	tierPlay:   {ratePerSec: 12.0, burst: 30}, // 播放解析/预览/选集/房间（放宽，保障切集顺畅）
	tierStream: {ratePerSec: 40.0, burst: 90}, // 302/M3U8/TS分片/字幕流（最宽松，4K拖拽无感）
	tierMedia:  {ratePerSec: 40.0, burst: 120}, // 静态页面资源、候选缩略图与海报图片（多源并发无感）
	tierAPI:    {ratePerSec: 8.0, burst: 20},  // 其余常规业务 API
}

const (
	ipRateMaxTracked   = 10000
	ipRateIdleEvict    = 5 * time.Minute
	ipBanWindow            = 10 * time.Second
	ipBanRejectTrigger     = 25
	ipBanDuration          = 60 * time.Second
	maxPerIPInflightSearch = 2
	ipAlertWindow          = 10 * time.Second
)

type alertWindow struct {
	lastLogged time.Time
	suppressed int
}

type tokenBucket struct {
	tokens     float64
	lastRefill time.Time
}

type ipClientState struct {
	buckets      map[rateTier]*tokenBucket
	rejects      []time.Time
	bannedUntil  time.Time
	lastSeen     time.Time
	activeSearch int
}

type ipRateLimiter struct {
	mu          sync.Mutex
	clients     map[string]*ipClientState
	alerts      map[string]*alertWindow
	configs     map[rateTier]tierConfig
	log         *slog.Logger
	logMgr      *logger.Manager
	lastCleanup time.Time
	nowFn       func() time.Time
}

func newIPRateLimiter(log *slog.Logger) *ipRateLimiter {
	cfg := make(map[rateTier]tierConfig, len(defaultTierConfigs))
	for k, v := range defaultTierConfigs {
		cfg[k] = v
	}
	return &ipRateLimiter{
		clients:     make(map[string]*ipClientState, 256),
		alerts:      make(map[string]*alertWindow, 128),
		configs:     cfg,
		log:         log,
		lastCleanup: time.Now(),
		nowFn:       time.Now,
	}
}

func (l *ipRateLimiter) SetLogManager(m *logger.Manager) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.logMgr = m
	l.mu.Unlock()
}

func (l *ipRateLimiter) LogSecurityEvent(ip, user, reason, reqPath, title, detail string, force bool) {
	if l == nil {
		return
	}
	ipStr := strings.TrimSpace(ip)
	if ipStr == "" {
		ipStr = "unknown"
	}
	u := strings.TrimSpace(user)
	if u == "" {
		u = "guest"
	}
	now := l.nowFn()
	key := ipStr + "|" + reason

	l.mu.Lock()
	if l.alerts == nil {
		l.alerts = make(map[string]*alertWindow, 64)
	}
	aw, ok := l.alerts[key]
	if !ok {
		aw = &alertWindow{}
		l.alerts[key] = aw
	}
	emit := force || aw.lastLogged.IsZero() || now.Sub(aw.lastLogged) >= ipAlertWindow
	hits := 1
	if emit {
		hits = 1 + aw.suppressed
		aw.lastLogged = now
		aw.suppressed = 0
	} else {
		aw.suppressed++
	}
	logMgr := l.logMgr
	slogLog := l.log
	l.mu.Unlock()

	if !emit {
		return
	}
	var parts []string
	if reason != "" {
		parts = append(parts, "reason="+reason)
	}
	if reqPath != "" {
		parts = append(parts, "path="+reqPath)
	}
	if d := strings.TrimSpace(detail); d != "" {
		parts = append(parts, d)
	}
	parts = append(parts, fmt.Sprintf("hits=%d", hits))
	fullDetail := strings.Join(parts, " ")
	if logMgr != nil {
		logMgr.LogWarnAction("安全防护", u, ipStr, title, fullDetail)
	} else if slogLog != nil {
		slogLog.Warn(title, "module", "安全防护", "user", u, "ip", ipStr, "detail", fullDetail)
	}
}

func classifyRateTier(method, p string) rateTier {
	if method == http.MethodOptions {
		return tierExempt
	}
	// 非 API 静态页面与前端资源
	if !strings.HasPrefix(p, "/api/") {
		return tierMedia
	}

	// 健康检查免限流
	if p == "/api/v1/health" {
		return tierExempt
	}

	// 搜片接口（单 IP 令牌桶 + 单 IP 在途并发上限 2 + 同词单飞合并 + 全站并发上限 6）
	if p == "/api/v1/search" {
		return tierSearch
	}

	// 首页榜单（重点防刷新压测）
	if p == "/api/v1/douban/home" || p == "/api/v1/douban/category" {
		return tierHome
	}

	// 海报与刮削候选缩略图（多源一次返回 30-40 条 + 302 重定向，需走宽松媒体通道）
	if p == "/api/v1/douban/poster" || strings.HasPrefix(p, "/api/v1/posters/") || strings.HasPrefix(p, "/api/v1/scraper/thumb/") {
		return tierMedia
	}

	// 音视频流与分片（宽松）
	if strings.HasPrefix(p, "/api/v1/stream/") {
		return tierStream
	}

	// 播放解析 / 预览 / 房间观影（放宽）
	if strings.HasPrefix(p, "/api/v1/play/") ||
		strings.HasPrefix(p, "/api/v1/preview/") ||
		p == "/api/v1/history/resume" ||
		(strings.HasPrefix(p, "/api/v1/rooms/") && (strings.HasSuffix(p, "/play") || strings.HasSuffix(p, "/subtitles") || strings.HasSuffix(p, "/ws"))) ||
		(strings.HasPrefix(p, "/api/v1/library/") && strings.HasSuffix(p, "/subtitles")) {
		return tierPlay
	}

	// 登录 / 注册 / 验证码 / TV 配对启动
	if p == "/api/v1/auth/login" || p == "/api/v1/auth/register" || p == "/api/v1/auth/captcha" || p == "/api/v1/auth/tv-qr/start" {
		return tierAuth
	}

	// 高消耗外部解析 / 刮削 / 开房 / 追更运行
	if p == "/api/v1/share/inspect" ||
		p == "/api/v1/share/collect" ||
		(p == "/api/v1/rooms" && method == http.MethodPost) ||
		p == "/api/v1/tmdb/search" ||
		p == "/api/v1/source/recommend" ||
		p == "/api/v1/source/switch" ||
		p == "/api/v1/subscriptions/run-all" ||
		(strings.HasPrefix(p, "/api/v1/library/") && (strings.HasSuffix(p, "/scrape") || strings.HasSuffix(p, "/check-update"))) ||
		(strings.HasPrefix(p, "/api/v1/subscriptions/") && strings.HasSuffix(p, "/run")) {
		return tierHeavy
	}

	return tierAPI
}

// Allow 返回是否放行、拒绝时建议的 Retry-After 秒数、以及是否处于自动封禁状态。
func (l *ipRateLimiter) Allow(ip string, tier rateTier) (allowed bool, retryAfterSec int, banned bool) {
	allowed, retryAfterSec, banned, _ = l.allowDetailed(ip, tier)
	return
}

func (l *ipRateLimiter) allowDetailed(ip string, tier rateTier) (allowed bool, retryAfterSec int, banned bool, justBanned bool) {
	if tier == tierExempt || ip == "" {
		return true, 0, false, false
	}
	cfg, ok := l.configs[tier]
	if !ok {
		cfg = l.configs[tierAPI]
	}

	now := l.nowFn()
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastCleanup) >= 2*time.Minute || len(l.clients) >= ipRateMaxTracked {
		l.evictLocked(now)
	}

	st, exists := l.clients[ip]
	if !exists {
		st = &ipClientState{
			buckets:  make(map[rateTier]*tokenBucket, 4),
			lastSeen: now,
		}
		l.clients[ip] = st
	}
	st.lastSeen = now

	// 1. 若处于压测短封黑名单，零开销直接拦截
	if !st.bannedUntil.IsZero() && now.Before(st.bannedUntil) {
		rem := int(math.Ceil(st.bannedUntil.Sub(now).Seconds()))
		if rem < 1 {
			rem = 1
		}
		return false, rem, true, false
	}

	// 2. 令牌桶补充与扣减
	b, ok := st.buckets[tier]
	if !ok {
		b = &tokenBucket{tokens: cfg.burst, lastRefill: now}
		st.buckets[tier] = b
	} else {
		elapsed := now.Sub(b.lastRefill).Seconds()
		if elapsed > 0 {
			b.tokens = math.Min(cfg.burst, b.tokens+elapsed*cfg.ratePerSec)
			b.lastRefill = now
		}
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0, false, false
	}

	// 3. 令牌耗尽：计算等待秒数，并统计 10 秒内连续触发次数以识别自动化压测
	waitSec := int(math.Ceil((1.0 - b.tokens) / cfg.ratePerSec))
	if waitSec < 1 {
		waitSec = 1
	}

	cutoff := now.Add(-ipBanWindow)
	kept := st.rejects[:0]
	for _, t := range st.rejects {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	st.rejects = kept

	if len(st.rejects) >= ipBanRejectTrigger {
		st.bannedUntil = now.Add(ipBanDuration)
		st.rejects = nil
		return false, int(ipBanDuration.Seconds()), true, true
	}

	return false, waitSec, false, false
}

// AcquireSearchSlot 限制单个 IP 同时在途阻塞执行的搜片请求数量（默认最多 2 个），防止慢请求堆叠。
func (l *ipRateLimiter) AcquireSearchSlot(ip string) (func(), bool) {
	if ip == "" {
		return func() {}, true
	}
	now := l.nowFn()
	l.mu.Lock()
	defer l.mu.Unlock()
	st, exists := l.clients[ip]
	if !exists {
		st = &ipClientState{
			buckets:  make(map[rateTier]*tokenBucket, 4),
			lastSeen: now,
		}
		l.clients[ip] = st
	}
	st.lastSeen = now
	if st.activeSearch >= maxPerIPInflightSearch {
		return nil, false
	}
	st.activeSearch++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			if cur, ok := l.clients[ip]; ok && cur.activeSearch > 0 {
				cur.activeSearch--
			}
			l.mu.Unlock()
		})
	}, true
}

func (l *ipRateLimiter) evictLocked(now time.Time) {
	l.lastCleanup = now
	for ip, st := range l.clients {
		if st.activeSearch > 0 || (!st.bannedUntil.IsZero() && now.Before(st.bannedUntil)) {
			continue
		}
		if now.Sub(st.lastSeen) > ipRateIdleEvict {
			delete(l.clients, ip)
		}
	}
	for k, aw := range l.alerts {
		if aw.lastLogged.IsZero() || now.Sub(aw.lastLogged) > ipRateIdleEvict {
			delete(l.alerts, k)
		}
	}
	// 极端洪峰场景下硬上限兜底，防止 OOM
	if len(l.clients) >= ipRateMaxTracked {
		for ip, st := range l.clients {
			if st.bannedUntil.IsZero() || now.After(st.bannedUntil) {
				delete(l.clients, ip)
				if len(l.clients) < ipRateMaxTracked*8/10 {
					break
				}
			}
		}
	}
}

func (l *ipRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tier := classifyRateTier(r.Method, r.URL.Path)
		if tier == tierExempt {
			next.ServeHTTP(w, r)
			return
		}
		ip := resolvedClientIP(r)
		allowed, retryAfter, banned, justBanned := l.allowDetailed(ip, tier)
		if allowed {
			next.ServeHTTP(w, r)
			return
		}

		if justBanned {
			l.LogSecurityEvent(
				ip,
				"guest",
				"ip_banned",
				r.URL.Path,
				"触发高频压测保护，已临时封禁 IP",
				fmt.Sprintf("method=%s tier=%s ban=%ds", r.Method, string(tier), retryAfter),
				true,
			)
		} else {
			l.LogSecurityEvent(
				ip,
				"guest",
				"rate_limit_"+string(tier),
				r.URL.Path,
				"高频请求触发限流拦截",
				fmt.Sprintf("method=%s tier=%s banned=%v retry_after=%ds", r.Method, string(tier), banned, retryAfter),
				false,
			)
		}

		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		if strings.HasPrefix(r.URL.Path, "/api/") {
			msg := "请求过于频繁，请稍后再试"
			if banned {
				msg = "检测到高频异常访问，该 IP 已被临时限制 60 秒"
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":        http.StatusTooManyRequests,
				"err_code":    "rate_limited",
				"message":     msg,
				"retry_after": retryAfter,
			})
			return
		}
		http.Error(w, "429 Too Many Requests - 请求过于频繁，请稍后再试", http.StatusTooManyRequests)
	})
}
