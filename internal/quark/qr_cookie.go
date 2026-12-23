package quark

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"mooncast/internal/domain"
)

// 夸克网页端 CAS 扫码登录获取完整 Cookie（移植自 LitePan drivers/Quark/qrlogin.go）。
const (
	qrClientID = "532"
	qrBaseURL  = "https://su.quark.cn/4_eMHBJ"

	casHost      = "https://uop.quark.cn"
	casGetToken  = "/cas/ajax/getTokenForQrcodeLogin"
	casGetTicket = "/cas/ajax/getServiceTicketByQrcodeToken"

	panHost        = "https://pan.quark.cn"
	panAccountInfo = "/account/info"
	panHomeReferer = "https://pan.quark.cn/"

	qrCodeTimeoutSec = 300
	casStatusOK      = 2000000

	qrLoginUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"
)

var casStatusFail = map[int]bool{50004002: true, 50004003: true, 50004004: true}

type CookieQRStartResult struct {
	Token     string `json:"token"`
	QRImage   string `json:"qr_image"`
	QRURL     string `json:"qr_url"`
	ExpiresIn int    `json:"expires_in"`
}

type CookieQRPollResult struct {
	Status  string                 `json:"status"`
	Message string                 `json:"message,omitempty"`
	Profile *domain.AccountProfile `json:"profile,omitempty"`
}

type casResp struct {
	Status  int    `json:"status"`
	Message string `json:"message"`
	Data    struct {
		Members struct {
			Token         string `json:"token"`
			ServiceTicket string `json:"service_ticket"`
		} `json:"members"`
	} `json:"data"`
}

type cookieQRSession struct {
	Token   string `json:"t"`
	Cookie  string `json:"c"`
	Created int64  `json:"ts"`
}

func newCookieQRHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        20,
			MaxIdleConnsPerHost: 10,
			ForceAttemptHTTP2:   true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Client) StartCookieQRLogin(ctx context.Context) (*CookieQRStartResult, error) {
	httpClient := newCookieQRHTTPClient()
	col := newCookieCollector()

	q := url.Values{"client_id": {qrClientID}, "v": {"1.2"}, "request_id": {qrRequestID()}}
	headers := map[string]string{"Accept": "application/json, text/plain, */*", "Referer": panHomeReferer}
	_, body, err := qrFetch(ctx, httpClient, casHost+casGetToken+"?"+q.Encode(), headers, col)
	if err != nil {
		return nil, err
	}

	var resp casResp
	if e := json.Unmarshal(body, &resp); e != nil {
		return nil, domain.Errorf(domain.CodeDriverError, "夸克二维码接口返回异常")
	}
	if resp.Status != casStatusOK || resp.Data.Members.Token == "" {
		msg := resp.Message
		if msg == "" {
			msg = fmt.Sprintf("status %d", resp.Status)
		}
		return nil, domain.Errorf(domain.CodeDriverError, "获取夸克扫码二维码失败：%s", msg)
	}

	token := resp.Data.Members.Token
	qrURL := fmt.Sprintf(
		"%s?token=%s&client_id=%s&ssb=weblogin&uc_param_str=&uc_biz_str=S%%3Acustom%%7COPT%%3ASAREA%%400%%7COPT%%3AIMMERSIVE%%401%%7COPT%%3ABACK_BTN_STYLE%%400",
		qrBaseURL, token, qrClientID,
	)
	png, err := qrcode.Encode(qrURL, qrcode.Medium, 256)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, err)
	}

	opaque := encodeCookieQRSession(cookieQRSession{
		Token:   token,
		Cookie:  col.string(),
		Created: time.Now().Unix(),
	})
	return &CookieQRStartResult{
		Token:     opaque,
		QRImage:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		QRURL:     qrURL,
		ExpiresIn: qrCodeTimeoutSec,
	}, nil
}

func (c *Client) PollCookieQRLogin(ctx context.Context, opaque string) (*CookieQRPollResult, error) {
	sess, err := decodeCookieQRSession(opaque)
	if err != nil || sess.Token == "" {
		return nil, domain.Errorf(domain.CodeValidation, "扫码会话无效，请重新获取二维码")
	}
	if time.Now().Unix()-sess.Created > qrCodeTimeoutSec {
		return &CookieQRPollResult{Status: "expired", Message: "二维码已过期，请重新获取"}, nil
	}

	httpClient := newCookieQRHTTPClient()
	col := newCookieCollector()
	col.absorbPlain(sess.Cookie, 0)

	q := url.Values{"client_id": {qrClientID}, "v": {"1.2"}, "token": {sess.Token}, "request_id": {qrRequestID()}}
	headers := map[string]string{"Accept": "application/json, text/plain, */*", "Referer": panHomeReferer}
	resp, body, err := qrFetch(ctx, httpClient, casHost+casGetTicket+"?"+q.Encode(), headers, col)
	if err != nil || resp.StatusCode != http.StatusOK {
		return &CookieQRPollResult{Status: "waiting", Message: "请使用夸克 App 扫码并确认登录"}, nil
	}

	var cr casResp
	if e := json.Unmarshal(body, &cr); e != nil {
		return &CookieQRPollResult{Status: "waiting", Message: "请使用夸克 App 扫码并确认登录"}, nil
	}

	ticket := cr.Data.Members.ServiceTicket
	switch {
	case cr.Status == casStatusOK && ticket != "":
		return c.finalizeCookieQRLogin(ctx, httpClient, col, ticket), nil
	case casStatusFail[cr.Status]:
		msg := strings.TrimSpace(cr.Message)
		if cr.Status == 50004002 {
			if msg == "" {
				msg = "二维码已过期，请重新获取"
			}
			return &CookieQRPollResult{Status: "expired", Message: msg}, nil
		}
		if msg == "" {
			msg = "扫码登录失败"
		}
		return &CookieQRPollResult{Status: "failed", Message: msg}, nil
	default:
		return &CookieQRPollResult{Status: "waiting", Message: "请使用夸克 App 扫码并确认登录"}, nil
	}
}

func (c *Client) finalizeCookieQRLogin(ctx context.Context, httpClient *http.Client, col *cookieCollector, ticket string) *CookieQRPollResult {
	q := url.Values{"st": {ticket}, "lw": {"scan"}}
	headers := map[string]string{"Accept": "application/json, text/plain, */*", "Referer": panHomeReferer}
	resp, _, err := qrFetch(ctx, httpClient, panHost+panAccountInfo+"?"+q.Encode(), headers, col)
	if err != nil {
		return &CookieQRPollResult{Status: "failed", Message: "获取登录 Cookie 失败"}
	}
	if resp.StatusCode >= 400 {
		return &CookieQRPollResult{Status: "failed", Message: fmt.Sprintf("获取登录 Cookie 失败，HTTP %d", resp.StatusCode)}
	}

	homeHeaders := map[string]string{
		"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Upgrade-Insecure-Requests": "1",
	}
	_, _, _ = qrFetch(ctx, httpClient, panHost+"/", homeHeaders, col)

	bootQ := url.Values{
		"pr": {"ucpro"}, "fr": {"pc"},
		"pdir_fid": {"0"}, "_page": {"1"}, "_size": {"1"}, "_fetch_total": {"1"},
	}
	bootHeaders := map[string]string{
		"User-Agent": clientUA,
		"Referer":    referer + "/",
		"Origin":     referer,
		"Accept":     "application/json, text/plain, */*",
	}
	_, _, _ = qrFetch(ctx, httpClient, baseURL+pathList+"?"+bootQ.Encode(), bootHeaders, col)

	newCookie := strings.TrimSpace(col.string())
	if newCookie == "" {
		return &CookieQRPollResult{Status: "failed", Message: "登录完成但未获取到 Cookie，请重试"}
	}

	oldCookie := c.CurrentCookie()
	if err := c.SetCookie(ctx, newCookie); err != nil {
		return &CookieQRPollResult{Status: "failed", Message: "保存 Cookie 失败：" + err.Error()}
	}
	prof, err := c.GetAccountProfile(ctx)
	if err != nil {
		_ = c.SetCookie(ctx, oldCookie)
		return &CookieQRPollResult{Status: "failed", Message: "Cookie 校验失败：" + err.Error()}
	}
	if c.cb != nil {
		c.cb.Reset("cookie_qr_updated")
	}
	if c.log != nil {
		c.log.Info("夸克网页 Cookie 扫码更新成功", "nickname", prof.Nickname, "membership", prof.Membership)
	}
	return &CookieQRPollResult{
		Status:  "confirmed",
		Message: fmt.Sprintf("扫码成功，夸克 Cookie 已自动更新（%s · %s）", prof.Nickname, prof.Membership),
		Profile: prof,
	}
}

func qrFetch(ctx context.Context, client *http.Client, rawURL string, extraHeaders map[string]string, col *cookieCollector) (*http.Response, []byte, error) {
	cur := rawURL
	for hop := 0; hop < 6; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return nil, nil, domain.Wrap(domain.CodeInternal, err)
		}
		req.Header.Set("User-Agent", qrLoginUA)
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		if ck := col.string(); ck != "" {
			req.Header.Set("Cookie", ck)
		}

		resp, err := client.Do(req)
		if err != nil {
			return nil, nil, domain.Wrap(domain.CodeDriverError, err)
		}
		col.absorb(req.URL.Hostname(), resp.Header)

		if isRedirectStatus(resp.StatusCode) {
			loc := resp.Header.Get("Location")
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if loc == "" {
				return resp, nil, nil
			}
			next, err := req.URL.Parse(loc)
			if err != nil {
				return nil, nil, domain.Wrap(domain.CodeDriverError, err)
			}
			cur = next.String()
			continue
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		return resp, body, nil
	}
	return nil, nil, domain.Errorf(domain.CodeDriverError, "夸克扫码请求重定向过多")
}

func isRedirectStatus(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

type cookieCollector struct {
	best  map[string]cookieCand
	order []string
}

type cookieCand struct {
	value string
	score int
}

func newCookieCollector() *cookieCollector {
	return &cookieCollector{best: map[string]cookieCand{}}
}

func (c *cookieCollector) put(name, value string, score int) {
	if name == "" || value == "" || qrCookieSkip(name) {
		return
	}
	cur, ok := c.best[name]
	if !ok {
		c.order = append(c.order, name)
	}
	if !ok || score >= cur.score {
		c.best[name] = cookieCand{value: value, score: score}
	}
}

func (c *cookieCollector) absorb(reqHost string, header http.Header) {
	cookies := (&http.Response{Header: header}).Cookies()
	for _, ck := range cookies {
		dom := strings.ToLower(ck.Domain)
		if dom == "" {
			dom = strings.ToLower(reqHost)
		}
		if !strings.Contains(dom, "quark") {
			continue
		}
		c.put(ck.Name, ck.Value, domScore(dom))
	}
}

func (c *cookieCollector) absorbPlain(s string, score int) {
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.Index(part, "=")
		if i < 0 {
			continue
		}
		c.put(strings.TrimSpace(part[:i]), strings.TrimSpace(part[i+1:]), score)
	}
}

func (c *cookieCollector) string() string {
	keys := append([]string(nil), c.order...)
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+c.best[k].value)
	}
	return strings.Join(parts, "; ")
}

func domScore(dom string) int {
	score := len(dom)
	switch {
	case strings.Contains(dom, "drive-pc"):
		score += 80
	case strings.Contains(dom, "pan.quark"):
		score += 40
	}
	if strings.HasPrefix(dom, ".") {
		score += 5
	}
	return score
}

func qrCookieSkip(name string) bool {
	switch name {
	case "_gid", "isg", "l":
		return true
	}
	return strings.HasPrefix(name, "_ga")
}

func encodeCookieQRSession(s cookieQRSession) string {
	b, _ := json.Marshal(s)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCookieQRSession(s string) (cookieQRSession, error) {
	var out cookieQRSession
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

func qrRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
