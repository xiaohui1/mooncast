// Package fnos connects to local fnOS trim.media (search & images) and fnOS cloud metadata service (detail & fallback search).
package fnos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	DefaultLocalURL = "http://127.0.0.1:8005"
	DefaultCloudURL = "https://mediasvc.fnnas.com"
)

var (
	ErrCookieExpired = errors.New("飞牛 Cookie 已过期，请重新填写 Trim-MC-token")
	ErrImageNotFound = errors.New("飞牛本机暂无该图片缓存")
)

type Config struct {
	LocalURL string
	Cookie   string
	CloudURL string
}

type gateway struct {
	root   string
	cloud  bool
	cookie string
	http   *http.Client
}

type Client struct {
	host       string
	sharedHTTP *http.Client

	mu      sync.Mutex
	cfg     Config
	local   gateway
	detail  gateway
	envMode bool
	status  Status
	expires time.Time
}

func newDirectHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil, // Explicitly bypass http.DefaultTransport / proxy settings for direct fnOS local & cloud access.
			DialContext: (&net.Dialer{
				Timeout:   3 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout: 4 * time.Second,
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
			ForceAttemptHTTP2:   true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func New() *Client {
	c := &Client{
		host:       DetectHost(),
		sharedHTTP: newDirectHTTPClient(8 * time.Second),
	}
	c.Configure(Config{})
	return c
}

// NormalizeCookieToken extracts Trim-MC-token from either a raw cookie header or a bare token string.
func NormalizeCookieToken(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "cookie:") {
		s = strings.TrimSpace(s[len("cookie:"):])
	}
	for _, part := range strings.Split(s, ";") {
		kv := strings.TrimSpace(part)
		if kv == "" {
			continue
		}
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			key := strings.TrimSpace(kv[:idx])
			val := strings.TrimSpace(kv[idx+1:])
			if strings.EqualFold(key, "Trim-MC-token") {
				s = val
				break
			}
		}
	}
	s = strings.Trim(s, "\"' ")
	if s == "" || strings.ContainsAny(s, "\r\n\t ") {
		return ""
	}
	return s
}

func MaskCookie(raw string) string {
	tok := NormalizeCookieToken(raw)
	if tok == "" {
		return ""
	}
	if len(tok) > 12 {
		return tok[:6] + "****" + tok[len(tok)-4:]
	}
	return "已配置"
}

func (c *Client) Configure(cfg Config) {
	c.mu.Lock()
	defer c.mu.Unlock()

	norm := Config{
		LocalURL: strings.TrimSpace(cfg.LocalURL),
		Cookie:   NormalizeCookieToken(cfg.Cookie),
		CloudURL: strings.TrimSpace(cfg.CloudURL),
	}

	envLocal := strings.TrimSpace(os.Getenv("MOONCAST_FNOS_GATEWAY"))
	envCloud := strings.TrimSpace(os.Getenv("MOONCAST_FNOS_DETAIL_GATEWAY"))

	localRoot := envLocal
	envMode := localRoot != ""
	if localRoot == "" {
		localRoot = norm.LocalURL
	}
	if localRoot == "" && (c.host == "fpk" || c.host == "fnos") {
		localRoot = DefaultLocalURL
	}

	cloudRoot := envCloud
	if cloudRoot == "" {
		cloudRoot = norm.CloudURL
	}
	if cloudRoot == "" {
		if envLocal != "" {
			cloudRoot = envLocal
		} else {
			cloudRoot = DefaultCloudURL
		}
	}

	if norm == c.cfg && c.local.root == strings.TrimRight(localRoot, "/") && c.detail.root == strings.TrimRight(cloudRoot, "/") && c.envMode == envMode {
		return
	}
	c.cfg = norm
	c.envMode = envMode
	c.local = newGateway(localRoot, false, norm.Cookie, c.sharedHTTP)
	c.detail = newGateway(cloudRoot, true, "", c.sharedHTTP)
	c.expires = time.Time{}
}

func (c *Client) InvalidateCache() {
	c.mu.Lock()
	c.expires = time.Time{}
	c.mu.Unlock()
}

func (c *Client) endpoints() (local gateway, detail gateway, envMode bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.local, c.detail, c.envMode
}

func isAllowedLocalOrLAN(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func newGateway(root string, cloud bool, cookie string, httpClient *http.Client) gateway {
	root = strings.TrimSpace(root)
	if root == "" {
		return gateway{}
	}
	u, err := url.Parse(root)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return gateway{}
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isAllowedLocalOrLAN(u.Hostname())) {
		return gateway{}
	}
	if httpClient == nil {
		httpClient = newDirectHTTPClient(8 * time.Second)
	}
	return gateway{
		root:   strings.TrimRight(root, "/"),
		cloud:  cloud,
		cookie: cookie,
		http:   httpClient,
	}
}

func encodeCompactJSON(fields map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func (g gateway) request(ctx context.Context, path string, query url.Values, fields map[string]any, limit int64) ([]byte, int, error) {
	if g.root == "" {
		return nil, 0, errors.New("飞牛影视服务地址未配置或无效")
	}
	method := http.MethodGet
	var bodyReader io.Reader
	var paramBytes []byte
	fullURL := g.root + path
	if fields != nil {
		method = http.MethodPost
		data, err := encodeCompactJSON(fields)
		if err != nil {
			return nil, 0, err
		}
		paramBytes = data
		bodyReader = bytes.NewReader(data)
	} else if len(query) > 0 {
		fullURL += "?" + query.Encode()
		paramBytes = []byte(sortedUnquotedQuery(query))
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, 0, errors.New("飞牛请求参数无效")
	}
	if fields != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authx := buildAuthXHeader(path, paramBytes, effectiveSigner(g.cloud)); authx != "" {
		req.Header.Set("authx", authx)
	}
	if !g.cloud && g.cookie != "" {
		req.Header.Set("Cookie", "Trim-MC-token="+g.cookie)
	}

	resp, err := g.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, errors.New("飞牛服务连接失败")
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, resp.StatusCode, ErrCookieExpired
	}
	b, rerr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode != http.StatusOK {
		return b, resp.StatusCode, fmt.Errorf("飞牛服务状态异常 (%d)", resp.StatusCode)
	}
	if rerr != nil || int64(len(b)) > limit {
		return nil, resp.StatusCode, errors.New("飞牛响应读取失败或超出限制")
	}
	return b, resp.StatusCode, nil
}

func isExpiredBizError(code int, msg string) bool {
	if code == 401 || code == 403 {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(msg))
	return strings.Contains(lower, "expired") ||
		strings.Contains(lower, "invalid token") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(msg, "过期") ||
		strings.Contains(msg, "未登录")
}

func (g gateway) post(ctx context.Context, path string, fields map[string]any, out any) error {
	b, _, err := g.request(ctx, path, nil, fields, 4<<20)
	if err != nil {
		return err
	}
	var result struct {
		Code *int            `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &result) != nil || result.Code == nil {
		return errors.New("飞牛数据格式异常")
	}
	if *result.Code != 0 {
		if !g.cloud && isExpiredBizError(*result.Code, result.Msg) {
			return ErrCookieExpired
		}
		return errors.New("飞牛服务响应异常")
	}
	if out == nil {
		return nil
	}
	if len(bytes.TrimSpace(result.Data)) == 0 || json.Unmarshal(result.Data, out) != nil {
		return errors.New("飞牛数据格式异常")
	}
	return nil
}
