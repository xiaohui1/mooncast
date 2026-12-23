package quark

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/time/rate"

	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/httpx"
)

const (
	baseURL           = "https://drive.quark.cn/1/clouddrive"
	profileMemberURL  = "https://drive-pc.quark.cn/1/clouddrive"
	profileAccountURL = "https://pan.quark.cn"
	referer           = "https://pan.quark.cn"
	clientUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) quark-cloud-drive/2.5.20 Chrome/100.0.4896.160 Electron/18.3.5.4-b478491100 Safari/537.36 Channel/pckk_other_ch"

	pathList        = "/file/sort"
	pathInfo        = "/file/info"
	pathDownload    = "/file/download"
	pathCreate      = "/file"
	pathRename      = "/file/rename"
	pathMove        = "/file/move"
	pathCopy        = "/file/copy"
	pathTask        = "/task"
	pathTrash       = "/file/delete"
	pathRecycleList = "/file/recycle/list"
	pathRecycleDel  = "/file/recycle/remove"

	listPageSize          = 100
	convergeDelayMS       = 500
	downloadURLTTLSeconds = 300
)

type Client struct {
	http    *http.Client
	db      *database.DB
	log     *slog.Logger
	limiter *rate.Limiter
	cb      *CircuitBreaker

	mu                sync.RWMutex
	cookie            string
	lastCookieChanged bool
	cookieStatus      string
	cookieReason      string
	dirCache          map[string]string

	shareCacheMu   sync.RWMutex
	shareCache     map[string]cachedShareInspect
	shareDirsByPwd map[string]map[string]ShareFileItem
}

type cachedShareInspect struct {
	title     string
	pwdID     string
	stoken    string
	items     []ShareFileItem
	dirs      map[string]ShareFileItem
	expiresAt time.Time
}

func NewClient(db *database.DB, log *slog.Logger) (*Client, error) {
	c := &Client{
		http:           httpx.NewClient(httpx.ClientOptions{Timeout: 30 * time.Second}),
		db:             db,
		log:            log,
		limiter:        rate.NewLimiter(rate.Limit(12), 24),
		cb:             NewCircuitBreaker(log),
		dirCache:       make(map[string]string),
		shareCache:     make(map[string]cachedShareInspect),
		shareDirsByPwd: make(map[string]map[string]ShareFileItem),
	}
	if db != nil {
		ck, err := db.GetSetting(context.Background(), "quark_cookie")
		if err != nil {
			return nil, err
		}
		c.cookie = strings.TrimSpace(ck)
	}
	return c, nil
}

// SetHTTPClient 替换底层 HTTP 客户端（主要用于测试注入自定义 Transport）。
func (c *Client) SetHTTPClient(hc *http.Client) {
	if hc != nil {
		c.http = hc
	}
}

func (c *Client) SetCookie(ctx context.Context, cookie string) error {
	ck := strings.TrimSpace(cookie)
	c.mu.Lock()
	c.cookie = ck
	if ck == "" {
		c.cookieStatus = "missing"
		c.cookieReason = "尚未配置夸克 Cookie"
	} else {
		c.cookieStatus = "ok"
		c.cookieReason = ""
	}
	c.dirCache = make(map[string]string)
	c.mu.Unlock()
	if c.db != nil && ctx != nil {
		return c.db.SetSetting(ctx, "quark_cookie", ck)
	}
	return nil
}

func (c *Client) CookieHealth() (status, reason string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if strings.TrimSpace(c.cookie) == "" {
		return "missing", "尚未配置夸克 Cookie"
	}
	if c.cookieStatus == "" {
		return "ok", ""
	}
	return c.cookieStatus, c.cookieReason
}

func (c *Client) CircuitBreaker() *CircuitBreaker {
	if c == nil {
		return nil
	}
	return c.cb
}

func (c *Client) LightweightProbe(ctx context.Context) error {
	return c.Ping(WithCircuitProbe(ctx))
}

func (c *Client) ProbeCookieHealth(ctx context.Context) {
	if c.cb != nil && c.cb.IsOpen() {
		return
	}
	if c.CurrentCookie() == "" {
		c.mu.Lock()
		c.cookieStatus = "missing"
		c.cookieReason = "尚未配置夸克 Cookie"
		c.mu.Unlock()
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := c.GetAccountProfile(probeCtx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.cookieStatus = "ok"
		c.cookieReason = ""
		return
	}
	if domain.IsAuthExpiredError(err) || strings.Contains(err.Error(), "失效") || strings.Contains(err.Error(), "401") {
		c.cookieStatus = "expired"
		c.cookieReason = err.Error()
		if c.log != nil {
			c.log.Warn("夸克 PC Cookie 探测已失效，请重新扫码更新", "err", err)
		}
	}
}

// StartCookieKeepalive 定期低频探测夸克 PC Cookie 并借响应 Set-Cookie 自动滚动续期。
func (c *Client) StartCookieKeepalive(ctx context.Context) {
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
			c.ProbeCookieHealth(ctx)
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if c.cb != nil && c.cb.IsOpen() {
					continue
				}
				c.ProbeCookieHealth(ctx)
			}
		}
	}()
}

func (c *Client) CurrentCookie() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cookie
}

func (c *Client) HasCookie() bool {
	return c.CurrentCookie() != ""
}

func (c *Client) consumeCookieChanged() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.lastCookieChanged
	c.lastCookieChanged = false
	return changed
}

func (c *Client) absorbSetCookie(ctx context.Context, h http.Header) {
	setCookies := h.Values("Set-Cookie")
	if len(setCookies) == 0 {
		return
	}
	updates := make(map[string]string)
	for _, raw := range setCookies {
		semi := strings.SplitN(raw, ";", 2)
		kv := strings.SplitN(strings.TrimSpace(semi[0]), "=", 2)
		if len(kv) == 2 && strings.TrimSpace(kv[0]) != "" {
			updates[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	if len(updates) == 0 {
		return
	}
	c.mu.Lock()
	merged, changed := mergeCookieString(c.cookie, updates)
	if changed {
		c.cookie = merged
		c.lastCookieChanged = true
	}
	c.mu.Unlock()
	if changed && c.db != nil {
		_ = c.db.SetSetting(context.Background(), "quark_cookie", merged)
	}
}

func mergeCookieString(existing string, updates map[string]string) (string, bool) {
	if existing == "" {
		return "", false
	}
	parts := strings.Split(existing, ";")
	order := make([]string, 0, len(parts))
	vals := make(map[string]string, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if _, seen := vals[k]; !seen {
			order = append(order, k)
		}
		vals[k] = v
	}
	changed := false
	for k, v := range updates {
		if old, ok := vals[k]; ok && old != v {
			vals[k] = v
			changed = true
		} else if !ok && k == "__puus" && v != "" {
			order = append(order, k)
			vals[k] = v
			changed = true
		}
	}
	if !changed {
		return existing, false
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+vals[k])
	}
	return strings.Join(out, "; "), true
}

func (c *Client) waitLimit(ctx context.Context) error {
	if c.limiter == nil {
		return nil
	}
	return c.limiter.Wait(ctx)
}

func (c *Client) converge(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(convergeDelayMS * time.Millisecond):
	}
}

type quarkEnvelope struct {
	Status   int             `json:"status"`
	Code     int             `json:"code"`
	Message  string          `json:"message"`
	Data     json.RawMessage `json:"data"`
	Metadata json.RawMessage `json:"metadata"`
}

func (c *Client) apiRequest(ctx context.Context, method, path string, query url.Values, body, out any) (*quarkEnvelope, error) {
	return c.apiRequestTo(ctx, baseURL, method, path, query, body, out)
}

func isRetryableQuarkPath(method, path string) bool {
	return method == http.MethodGet ||
		path == pathShareToken ||
		path == pathShareDetail ||
		path == pathDownload
}

func isTransientNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "use of closed network connection")
}

func (c *Client) apiRequestTo(ctx context.Context, apiBase, method, path string, query url.Values, body, out any) (*quarkEnvelope, error) {
	if c.cb != nil && !IsCircuitProbe(ctx) {
		if err := c.cb.Allow(); err != nil {
			return nil, err
		}
	}
	if err := c.waitLimit(ctx); err != nil {
		return nil, err
	}
	ck := c.CurrentCookie()
	if ck == "" {
		return nil, domain.Errorf(domain.CodeValidation, "请先在设置中配置夸克 Cookie")
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("pr", "ucpro")
	query.Set("fr", "pc")

	maxAttempts := 1
	if isRetryableQuarkPath(method, path) {
		maxAttempts = 3
	}
	retryDelays := [2]time.Duration{150 * time.Millisecond, 350 * time.Millisecond}

	var resp *http.Response
	var data []byte
	var execErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		req, err := httpx.NewJSONRequest(ctx, method, apiBase+path, query, body)
		if err != nil {
			return nil, domain.Wrap(domain.CodeInternal, err)
		}
		httpx.SetHeaders(req, map[string]string{
			"User-Agent": clientUA,
			"Referer":    referer,
			"Accept":     "application/json, text/plain, */*",
			"Cookie":     ck,
		})

		resp, data, execErr = httpx.Execute(c.http, req, 16<<20)
		if execErr == nil {
			break
		}
		if attempt+1 >= maxAttempts || !isTransientNetErr(execErr) || ctx.Err() != nil {
			return nil, domain.Wrap(domain.CodeDriverError, execErr)
		}
		c.http.CloseIdleConnections()
		timer := time.NewTimer(retryDelays[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, domain.Wrap(domain.CodeDriverError, execErr)
		case <-timer.C:
		}
	}
	c.absorbSetCookie(ctx, resp.Header)

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, domain.Errorf(domain.CodeAuthExpired, "夸克 Cookie 认证失败，请重新获取 Cookie")
	case resp.StatusCode == http.StatusForbidden:
		return nil, domain.Errorf(domain.CodePermissionDenied, "夸克访问被拒绝，Cookie 权限不足")
	case resp.StatusCode >= 400:
		err := domain.Errorf(domain.CodeDriverError, "夸克 HTTP %d: %s", resp.StatusCode, httpx.Truncate(data, 300))
		if c.cb != nil && IsRateLimitOrBanResponse(resp.StatusCode, data) {
			c.cb.RecordTrip(err, "pc:"+path)
		}
		return nil, err
	}

	var env quarkEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, domain.Errorf(domain.CodeDriverError, "夸克返回非 JSON 内容: %s", httpx.Truncate(data, 300))
	}
	if env.Status >= 400 || env.Code != 0 {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "未知错误"
		}
		switch env.Status {
		case http.StatusUnauthorized:
			return nil, domain.Errorf(domain.CodeAuthExpired, "夸克 Cookie 认证失败：%s", msg)
		case http.StatusForbidden:
			return nil, domain.Errorf(domain.CodePermissionDenied, "夸克访问被拒绝：%s", msg)
		}
		err := domain.Errorf(domain.CodeDriverError, "夸克接口错误(%d)：%s", env.Code, msg)
		if c.cb != nil && (env.Code == 15009 || IsRateLimitOrBanResponse(env.Status, data) || IsRateLimitOrBanError(err)) {
			c.cb.RecordTrip(err, "pc:"+path)
		}
		return nil, err
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return nil, domain.Wrap(domain.CodeDriverError, err)
		}
	}
	return &env, nil
}

func (c *Client) Ping(ctx context.Context) error {
	params := url.Values{
		"pdir_fid":     {"0"},
		"_page":        {"1"},
		"_size":        {"1"},
		"_fetch_total": {"1"},
	}
	_, err := c.apiRequest(ctx, http.MethodGet, pathList, params, nil, nil)
	return err
}

func (c *Client) GetAccountProfile(ctx context.Context) (*domain.AccountProfile, error) {
	if c.cb != nil && !IsCircuitProbe(ctx) {
		if err := c.cb.Allow(); err != nil {
			return nil, err
		}
	}
	if err := c.waitLimit(ctx); err != nil {
		return nil, err
	}
	ck := c.CurrentCookie()
	if ck == "" {
		return nil, domain.Errorf(domain.CodeValidation, "未配置夸克 Cookie")
	}
	query := url.Values{"platform": {"pc"}, "fr": {"pc"}}
	req, err := httpx.NewJSONRequest(ctx, http.MethodGet, profileAccountURL+"/account/info", query, nil)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}
	httpx.SetHeaders(req, map[string]string{
		"User-Agent": clientUA,
		"Referer":    referer,
		"Accept":     "application/json, text/plain, */*",
		"Cookie":     ck,
	})
	resp, body, err := httpx.Execute(c.http, req, 16<<20)
	if err != nil {
		return nil, domain.Wrap(domain.CodeDriverError, err)
	}
	c.absorbSetCookie(ctx, resp.Header)
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, domain.Errorf(domain.CodeAuthExpired, "夸克 Cookie 已失效")
	}
	if IsRateLimitOrBanResponse(resp.StatusCode, body) {
		err := domain.Errorf(domain.CodeDriverError, "夸克 HTTP %d: %s", resp.StatusCode, httpx.Truncate(body, 200))
		if c.cb != nil {
			c.cb.RecordTrip(err, "pc:/account/info")
		}
		return nil, err
	}
	var env struct {
		Success bool `json:"success"`
		Data    struct {
			UID      json.RawMessage `json:"uid"`
			Nickname string          `json:"nickname"`
		} `json:"data"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil || !env.Success {
		return nil, domain.Errorf(domain.CodeDriverError, "获取夸克账号信息失败")
	}

	var member struct {
		MemberType    string `json:"member_type"`
		UsedCapacity  int64  `json:"use_capacity"`
		TotalCapacity int64  `json:"total_capacity"`
	}
	if _, err := c.apiRequestTo(ctx, profileMemberURL, http.MethodGet, "/member", nil, nil, &member); err != nil {
		return nil, err
	}
	return &domain.AccountProfile{
		UserID:     strings.Trim(strings.TrimSpace(string(env.Data.UID)), "\""),
		Nickname:   strings.TrimSpace(env.Data.Nickname),
		Membership: quarkMembership(member.MemberType),
		UsedBytes:  member.UsedCapacity,
		TotalBytes: member.TotalCapacity,
	}, nil
}

func quarkMembership(memberType string) string {
	switch strings.ToUpper(strings.TrimSpace(memberType)) {
	case "VIP":
		return "VIP"
	case "SUPER_VIP":
		return "SVIP"
	case "Z_VIP":
		return "SVIP+"
	case "EXP_SVIP":
		return "88VIP"
	case "MINI_VIP":
		return "迷你 VIP"
	default:
		return "普通用户"
	}
}
