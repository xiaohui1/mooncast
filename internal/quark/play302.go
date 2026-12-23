package quark

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"mooncast/internal/domain"
	"mooncast/internal/httpx"
)

type OriginalStream struct {
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers,omitempty"`
	WebPlayable    bool              `json:"web_playable"`
	DirectNoCookie bool              `json:"direct_no_cookie,omitempty"`
	Stream302URL   string            `json:"stream_302_url"`
	DirectURL      string            `json:"direct_url,omitempty"`
	DirectHeaders  map[string]string `json:"direct_headers,omitempty"`
}

type TranscodeStream struct {
	Resolution   string  `json:"resolution"`
	Label        string  `json:"label"`
	Format       string  `json:"format"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	Size         int64   `json:"size"`
	Bitrate      float64 `json:"bitrate"`
	URL          string  `json:"url"`
	Stream302URL string  `json:"stream_302_url"`
	M3U8URL      string  `json:"m3u8_url,omitempty"`
}

type PlayResponse struct {
	FileID          string            `json:"file_id"`
	FileName        string            `json:"file_name"`
	FileSize        int64             `json:"file_size"`
	Container       string            `json:"container"`
	RecommendedMode string            `json:"recommended_mode"`
	RecommendedRes  string            `json:"recommended_resolution,omitempty"`
	Original        *OriginalStream   `json:"original,omitempty"`
	Transcodes      []TranscodeStream `json:"transcodes"`
}

// SignStreamToken 生成短期有效的流签名 Token（HMAC-SHA256，用于外网 302 播放与外部播放器直连）。
func SignStreamToken(secret, fid string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	msg := fmt.Sprintf("%s:%d", fid, exp)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	sig := hex.EncodeToString(mac.Sum(nil))[:24]
	return fmt.Sprintf("%d.%s", exp, sig)
}

func VerifyStreamToken(secret, fid, token string) bool {
	parts := strings.SplitN(strings.TrimSpace(token), ".", 2)
	if len(parts) != 2 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	msg := fmt.Sprintf("%s:%d", fid, exp)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	expected := hex.EncodeToString(mac.Sum(nil))[:24]
	return hmac.Equal([]byte(expected), []byte(parts[1]))
}

func SignSegmentToken(secret, rawURL string, ttl time.Duration) string {
	return SignStreamToken(secret, "ts:"+rawURL, ttl)
}

func VerifySegmentToken(secret, rawURL, token string) bool {
	return VerifyStreamToken(secret, "ts:"+rawURL, token)
}

func isAllowedQuarkMediaURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "quark.cn" || strings.HasSuffix(host, ".quark.cn")
}

const m3u8RefreshDebounce = 15 * time.Second

var sensitiveQueryParamRe = regexp.MustCompile(`(?i)(\b(?:access_token|auth_key|token)=)([^&\s"'#<>]+)`)

func sanitizeErrURL(err error) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	sanitized := sensitiveQueryParamRe.ReplaceAllString(orig, "${1}<redacted>")
	if sanitized == orig {
		return err
	}
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return &domain.AppError{
			Code:    ae.Code,
			Message: sanitized,
		}
	}
	return errors.New(sanitized)
}

type cachedM3U8Segments struct {
	segments  []string
	updatedAt time.Time
}

type PlayService struct {
	client *Client
	tv     *TVService

	streamOnce   sync.Once
	streamClient *http.Client

	m3u8Mu        sync.Mutex
	m3u8Cache     map[string]cachedM3U8Segments
	m3u8FailCache map[string]time.Time
	m3u8KeyLock   map[string]*sync.Mutex
	m3u8Fetcher   func(ctx context.Context, fid, res string, wantHTTPS bool) ([]string, error)
}

func NewPlayService(client *Client, tv *TVService) *PlayService {
	return &PlayService{
		client:        client,
		tv:            tv,
		m3u8Cache:     make(map[string]cachedM3U8Segments),
		m3u8FailCache: make(map[string]time.Time),
		m3u8KeyLock:   make(map[string]*sync.Mutex),
	}
}

func (p *PlayService) originalStreamMode(ctx context.Context) string {
	if p == nil || p.client == nil || p.client.db == nil {
		return OriginalStreamModePCDirect
	}
	v, _ := p.client.db.GetSetting(ctx, "original_stream_mode")
	return NormalizeOriginalStreamMode(v)
}

func (p *PlayService) getStreamClient() *http.Client {
	p.streamOnce.Do(func() {
		var base *http.Client
		if p.client != nil {
			base = p.client.http
		}
		p.streamClient = httpx.NewStreamingClient(base, 20*time.Second)
	})
	return p.streamClient
}

func (p *PlayService) streamSecret(ctx context.Context) string {
	if p.client == nil || p.client.db == nil {
		return "mooncast-default"
	}
	s, _ := p.client.db.GetSetting(ctx, "stream_hmac_secret")
	if s == "" {
		return "mooncast-default"
	}
	return s
}

func (p *PlayService) ResolvePlay(ctx context.Context, fid, clientType, ua string) (*PlayResponse, error) {
	return p.ResolvePlayWithHint(ctx, fid, clientType, ua, "", 0)
}

// ResolvePlayForNative 给已登录 APK/TV 签发 dl-pc-zb 直链 JSON（不含视频字节）。
func (p *PlayService) ResolvePlayForNative(ctx context.Context, fid, clientType, ua string, trustedDirect bool) (*PlayResponse, error) {
	return p.resolvePlay(ctx, fid, clientType, ua, "", 0, trustedDirect)
}

func isNativeClientType(clientType string) bool {
	switch strings.ToLower(strings.TrimSpace(clientType)) {
	case "apk", "android", "tv", "desktop":
		return true
	default:
		return false
	}
}

func (p *PlayService) ResolvePlayWithHint(ctx context.Context, fid, clientType, ua, knownName string, knownSize int64) (*PlayResponse, error) {
	return p.resolvePlay(ctx, fid, clientType, ua, knownName, knownSize, false)
}

func (p *PlayService) resolvePlay(ctx context.Context, fid, clientType, ua, knownName string, knownSize int64, trustedDirect bool) (*PlayResponse, error) {
	fid = strings.TrimSpace(fid)
	if fid == "" {
		return nil, domain.Errorf(domain.CodeValidation, "file_id 不能为空")
	}

	fileName := strings.TrimSpace(knownName)
	fileSize := knownSize
	secret := p.streamSecret(ctx)
	tok := SignStreamToken(secret, fid, 8*time.Hour)

	var qualities []StreamingQuality
	var tvErr error
	if p.tv != nil {
		qualities, _, tvErr = p.tv.ResolveQualities(ctx, fid)
		if tvErr != nil && IsRateLimitOrBanError(tvErr) {
			return nil, tvErr
		}
	}

	if fileName == "" && p.client != nil {
		if info, infoErr := p.client.GetFileInfo(ctx, fid); infoErr == nil && info != nil {
			fileName = info.Name
			fileSize = info.Size
		}
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(fileName)), ".")

	var transcodes []TranscodeStream
	for _, q := range qualities {
		u302 := fmt.Sprintf("/api/v1/stream/302/%s?res=%s&mode=transcode&token=%s",
			url.PathEscape(fid), url.QueryEscape(q.Resolution), url.QueryEscape(tok))
		ts := TranscodeStream{
			Resolution:   q.Resolution,
			Label:        q.Label,
			Format:       q.Format,
			Width:        q.Width,
			Height:       q.Height,
			Size:         q.Size,
			Bitrate:      q.Bitrate,
			URL:          q.URL,
			Stream302URL: u302,
		}
		if q.Format == "m3u8" || q.Format == "hls" || strings.Contains(strings.ToLower(q.URL), ".m3u8") {
			ts.M3U8URL = fmt.Sprintf("/api/v1/stream/m3u8/%s?res=%s&token=%s",
				url.PathEscape(fid), url.QueryEscape(q.Resolution), url.QueryEscape(tok))
		}
		transcodes = append(transcodes, ts)
	}

	var orig *OriginalStream
	var tvOrigErr, dlErr error
	nativeClient := isNativeClientType(clientType)
	needOrig := nativeClient || len(transcodes) == 0
	if needOrig {
		if p.tv != nil {
			var tvOrigInfo *domain.DownloadInfo
			tvOrigInfo, tvOrigErr = p.tv.ResolveOriginalDownload(ctx, fid)
			if tvOrigErr != nil && IsRateLimitOrBanError(tvOrigErr) {
				return nil, tvOrigErr
			}
			if tvOrigErr == nil && tvOrigInfo != nil && strings.TrimSpace(tvOrigInfo.URL) != "" {
				if fileName == "" && tvOrigInfo.FileName != "" {
					fileName = tvOrigInfo.FileName
					ext = strings.TrimPrefix(strings.ToLower(filepath.Ext(fileName)), ".")
				}
				if fileSize == 0 && tvOrigInfo.Size > 0 {
					fileSize = tvOrigInfo.Size
				}
				orig = &OriginalStream{
					URL:            "",
					Headers:        nil,
					WebPlayable:    false,
					DirectNoCookie: true,
					Stream302URL:   fmt.Sprintf("/api/v1/stream/302/%s?mode=original&token=%s", url.PathEscape(fid), url.QueryEscape(tok)),
				}
			}
		}

		// 已登录原生客户端：默认 pc_direct 模式签发 PC 高速直链（带 Cookie）。
		// 切换为 tv_nocookie 模式后不签发 DirectURL/Cookie，统一走 TV 免 Cookie 原画直链（stream_302_url）。
		if trustedDirect && nativeClient && p.client != nil && p.originalStreamMode(ctx) == OriginalStreamModePCDirect {
			if dlInfo, pcErr := p.client.ResolvePCDownload(ctx, fid); pcErr == nil && dlInfo != nil && strings.TrimSpace(dlInfo.URL) != "" {
				if fileName == "" && dlInfo.FileName != "" {
					fileName = dlInfo.FileName
					ext = strings.TrimPrefix(strings.ToLower(filepath.Ext(fileName)), ".")
				}
				if fileSize == 0 && dlInfo.Size > 0 {
					fileSize = dlInfo.Size
				}
				if orig == nil {
					orig = &OriginalStream{WebPlayable: false}
				}
				orig.DirectURL = strings.TrimSpace(dlInfo.URL)
				orig.DirectNoCookie = false
				orig.DirectHeaders = map[string]string{
					"User-Agent": clientUA,
					"Referer":    referer + "/",
					"Cookie":     p.client.CurrentCookie(),
				}
			} else if pcErr != nil {
				dlErr = pcErr
			}
		}

		if orig == nil && p.client != nil && !nativeClient {
			var dlInfo *domain.DownloadInfo
			dlInfo, dlErr = p.client.ResolveDownload(ctx, fid, clientUA)
			if dlErr == nil && dlInfo != nil {
				if fileName == "" && dlInfo.FileName != "" {
					fileName = dlInfo.FileName
					ext = strings.TrimPrefix(strings.ToLower(filepath.Ext(fileName)), ".")
				}
				if fileSize == 0 && dlInfo.Size > 0 {
					fileSize = dlInfo.Size
				}
				orig = &OriginalStream{
					URL:            "",
					Headers:        nil,
					WebPlayable:    false,
					DirectNoCookie: false,
					Stream302URL:   fmt.Sprintf("/api/v1/stream/original/%s?token=%s", url.PathEscape(fid), url.QueryEscape(tok)),
				}
			}
		}
	}

	if len(transcodes) == 0 && orig == nil {
		if tvErr != nil {
			return nil, tvErr
		}
		if tvOrigErr != nil {
			return nil, tvOrigErr
		}
		if dlErr != nil {
			return nil, dlErr
		}
		return nil, domain.Errorf(domain.CodeDriverError, "未获取到任何可用播放流")
	}

	recMode := "transcode"
	recRes := ""
	if len(transcodes) > 0 {
		recRes = transcodes[0].Resolution
	}
	if (nativeClient || len(transcodes) == 0) && orig != nil {
		recMode = "original"
		recRes = "original"
	}

	return &PlayResponse{
		FileID:          fid,
		FileName:        fileName,
		FileSize:        fileSize,
		Container:       ext,
		RecommendedMode: recMode,
		RecommendedRes:  recRes,
		Original:        orig,
		Transcodes:      transcodes,
	}, nil
}

// writeDynamicRedirectHeaders 照搬 LitePan internal/playback/redirect.go。
func writeDynamicRedirectHeaders(header http.Header) {
	header.Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	header.Set("Pragma", "no-cache")
	header.Set("Expires", "0")
	header.Set("Referrer-Policy", "no-referrer")
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	if proto == "https" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Origin"))), "https://")
}

func normalizeRedirectScheme(target string, wantHTTPS bool) string {
	if wantHTTPS && strings.HasPrefix(target, "http://") {
		return "https://" + strings.TrimPrefix(target, "http://")
	}
	return target
}

func (p *PlayService) VerifyToken(ctx context.Context, fid, tok string) bool {
	return VerifyStreamToken(p.streamSecret(ctx), fid, tok)
}

type StreamRouteInfo struct {
	LinkKind   string
	DetailKind string
	Resolution string
	Format     string
	TargetHost string
}

func shortStreamFormat(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "":
		return ""
	case strings.Contains(s, "mp4"):
		return "mp4"
	case strings.Contains(s, "m3u8"), strings.Contains(s, "hls"):
		return "m3u8"
	default:
		return s
	}
}

func targetHostOf(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (p *PlayService) Serve302(w http.ResponseWriter, r *http.Request, fid, resolution, mode string) error {
	_, err := p.Serve302WithRoute(w, r, fid, resolution, mode)
	return err
}

func (p *PlayService) Serve302WithRoute(w http.ResponseWriter, r *http.Request, fid, resolution, mode string) (StreamRouteInfo, error) {
	ctx := r.Context()
	if strings.EqualFold(mode, "original") {
		if p.tv != nil {
			if dl, err := p.tv.ResolveOriginalDownload(ctx, fid); err == nil && dl != nil && strings.TrimSpace(dl.URL) != "" {
				redirectURL := normalizeRedirectScheme(dl.URL, isHTTPSRequest(r))
				writeDynamicRedirectHeaders(w.Header())
				http.Redirect(w, r, redirectURL, http.StatusFound)
				ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(dl.FileName)), ".")
				if ext == "" {
					ext = "original"
				}
				return StreamRouteInfo{
					LinkKind:   "直连",
					DetailKind: "免Cookie 302原画",
					Resolution: "original",
					Format:     ext,
					TargetHost: targetHostOf(redirectURL),
				}, nil
			}
		}
		return p.ServeOriginalProxyWithRoute(w, r, fid)
	}

	if p.tv == nil {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeInternal, "TV 服务未初始化")
	}
	qualities, best, err := p.tv.ResolveQualities(ctx, fid)
	if err != nil {
		return StreamRouteInfo{}, err
	}
	var targetURL, matchedRes, matchedFmt string
	wantRes := strings.ToLower(strings.TrimSpace(resolution))
	if wantRes != "" {
		for _, q := range qualities {
			if q.Resolution == wantRes {
				targetURL = q.URL
				matchedRes = q.Resolution
				matchedFmt = q.Format
				break
			}
		}
	}
	if targetURL == "" && best != nil && best.Info != nil {
		targetURL = best.Info.URL
		matchedFmt = best.Format
	}
	if targetURL == "" && len(qualities) > 0 {
		targetURL = qualities[0].URL
		matchedRes = qualities[0].Resolution
		matchedFmt = qualities[0].Format
	}
	if targetURL == "" {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeDriverError, "未找到可用的云端播放流")
	}
	if matchedRes == "" {
		matchedRes = wantRes
	}
	fmtTag := shortStreamFormat(matchedFmt)
	detail := "302 转码"
	if fmtTag != "" {
		detail = "302 " + strings.ToUpper(fmtTag)
	}
	redirectURL := normalizeRedirectScheme(targetURL, isHTTPSRequest(r))
	writeDynamicRedirectHeaders(w.Header())
	http.Redirect(w, r, redirectURL, http.StatusFound)
	return StreamRouteInfo{
		LinkKind:   "直连",
		DetailKind: detail,
		Resolution: matchedRes,
		Format:     fmtTag,
		TargetHost: targetHostOf(redirectURL),
	}, nil
}

// ServeOriginalProxy 在服务端代持管理员 Cookie 代理原画文件流（支持 Range 206 透传），避免向客户端泄露 Cookie。
func (p *PlayService) ServeOriginalProxy(w http.ResponseWriter, r *http.Request, fid string) error {
	_, err := p.ServeOriginalProxyWithRoute(w, r, fid)
	return err
}

func (p *PlayService) ServeOriginalProxyWithRoute(w http.ResponseWriter, r *http.Request, fid string) (StreamRouteInfo, error) {
	if p.client == nil {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeInternal, "夸克客户端未初始化")
	}
	ctx := r.Context()
	dl, err := p.client.ResolveDownload(ctx, fid, clientUA)
	if err != nil {
		return StreamRouteInfo{}, sanitizeErrURL(err)
	}
	if dl == nil || strings.TrimSpace(dl.URL) == "" {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeDriverError, "夸克未返回原画下载链接")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dl.URL, nil)
	if err != nil {
		return StreamRouteInfo{}, domain.Wrap(domain.CodeInternal, sanitizeErrURL(err))
	}
	for k, vals := range dl.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if rng := strings.TrimSpace(r.Header.Get("Range")); rng != "" {
		req.Header.Set("Range", rng)
	}

	resp, err := p.getStreamClient().Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return StreamRouteInfo{}, nil
		}
		return StreamRouteInfo{}, domain.Wrap(domain.CodeDriverError, sanitizeErrURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return StreamRouteInfo{}, domain.Errorf(domain.CodeDriverError, "夸克原画拉取失败 HTTP %d", resp.StatusCode)
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	if ar := resp.Header.Get("Accept-Ranges"); ar != "" {
		w.Header().Set("Accept-Ranges", ar)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(resp.StatusCode)

	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(dl.FileName)), ".")
	if ext == "" {
		ext = "original"
	}
	return StreamRouteInfo{
		LinkKind:   "NAS代理",
		DetailKind: "Cookie原画流",
		Resolution: "original",
		Format:     ext,
		TargetHost: targetHostOf(dl.URL),
	}, nil
}

func m3u8CacheKey(fid, wantRes string, wantHTTPS bool) string {
	return fid + "|" + wantRes + "|" + strconv.FormatBool(wantHTTPS)
}

func (p *PlayService) m3u8LockFor(key string) *sync.Mutex {
	p.m3u8Mu.Lock()
	defer p.m3u8Mu.Unlock()
	if p.m3u8KeyLock == nil {
		p.m3u8KeyLock = make(map[string]*sync.Mutex)
	}
	lk, ok := p.m3u8KeyLock[key]
	if !ok {
		lk = &sync.Mutex{}
		p.m3u8KeyLock[key] = lk
	}
	return lk
}

func (p *PlayService) getM3U8Cache(key string) (cachedM3U8Segments, bool) {
	p.m3u8Mu.Lock()
	defer p.m3u8Mu.Unlock()
	if p.m3u8Cache == nil {
		return cachedM3U8Segments{}, false
	}
	entry, ok := p.m3u8Cache[key]
	return entry, ok
}

func (p *PlayService) setM3U8Cache(key string, segments []string) {
	copied := make([]string, len(segments))
	copy(copied, segments)

	p.m3u8Mu.Lock()
	defer p.m3u8Mu.Unlock()
	if p.m3u8Cache == nil {
		p.m3u8Cache = make(map[string]cachedM3U8Segments)
	}
	if len(p.m3u8Cache) > 1024 {
		cutoff := time.Now().Add(-8 * time.Hour)
		for k, v := range p.m3u8Cache {
			if v.updatedAt.Before(cutoff) {
				delete(p.m3u8Cache, k)
			}
		}
	}
	p.m3u8Cache[key] = cachedM3U8Segments{
		segments:  copied,
		updatedAt: time.Now(),
	}
}

func (p *PlayService) resolveM3U8TargetURL(ctx context.Context, fid, wantRes string) (string, error) {
	if p.tv == nil {
		return "", domain.Errorf(domain.CodeInternal, "TV 服务未初始化")
	}
	qualities, best, err := p.tv.ResolveQualities(ctx, fid)
	if err != nil {
		return "", sanitizeErrURL(err)
	}
	var targetURL string
	for _, q := range qualities {
		if strings.EqualFold(q.Resolution, wantRes) {
			targetURL = q.URL
			break
		}
	}
	if targetURL == "" && best != nil && best.Info != nil {
		targetURL = best.Info.URL
	}
	if targetURL == "" && len(qualities) > 0 {
		targetURL = qualities[0].URL
	}
	if targetURL == "" {
		return "", domain.Errorf(domain.CodeNotFound, "未找到 M3U8 地址")
	}
	return targetURL, nil
}

func (p *PlayService) fetchM3U8Raw(ctx context.Context, fid, wantRes string) ([]byte, *url.URL, error) {
	targetURL, err := p.resolveM3U8TargetURL(ctx, fid, wantRes)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, nil, sanitizeErrURL(err)
	}
	req.Header.Set("User-Agent", userAgent)
	httpClient := p.getStreamClient()
	if p.client != nil && p.client.http != nil {
		httpClient = p.client.http
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil, domain.Wrap(domain.CodeDriverError, sanitizeErrURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, nil, domain.Errorf(domain.CodeDriverError, "拉取 M3U8 失败 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, domain.Wrap(domain.CodeDriverError, sanitizeErrURL(err))
	}
	baseParsed, _ := url.Parse(targetURL)
	return raw, baseParsed, nil
}

func resolveM3U8LineURL(trimmed string, baseParsed *url.URL, wantHTTPS bool) string {
	abs := trimmed
	if baseParsed != nil {
		if ref, err := url.Parse(trimmed); err == nil {
			abs = baseParsed.ResolveReference(ref).String()
		}
	}
	return normalizeRedirectScheme(abs, wantHTTPS)
}

func parseM3U8Segments(raw []byte, baseParsed *url.URL, wantHTTPS bool) []string {
	var segments []string
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		segments = append(segments, resolveM3U8LineURL(trimmed, baseParsed, wantHTTPS))
	}
	return segments
}

func segmentTokenPayload(rawURL, fid, res string, idx int) string {
	return rawURL + "|" + fid + "|" + res + "|" + strconv.Itoa(idx)
}

func rewriteM3U8Manifest(raw []byte, baseParsed *url.URL, fid, wantRes, secret string, wantHTTPS, directTS bool) (string, []string) {
	formatProxyURL := func(norm string, segIdx int) string {
		if directTS {
			return norm
		}
		enc := base64.RawURLEncoding.EncodeToString([]byte(norm))
		tokenSubject := norm
		if segIdx >= 0 {
			tokenSubject = segmentTokenPayload(norm, fid, wantRes, segIdx)
		}
		sig := SignSegmentToken(secret, tokenSubject, 8*time.Hour)
		u := "/api/v1/stream/seg.ts?u=" + enc + "&sig=" + url.QueryEscape(sig)
		if segIdx >= 0 {
			u += "&fid=" + url.QueryEscape(fid) + "&res=" + url.QueryEscape(wantRes) + "&idx=" + strconv.Itoa(segIdx)
		}
		return u
	}
	formatKeyURL := func(absURL string) string {
		return formatProxyURL(normalizeRedirectScheme(absURL, wantHTTPS), -1)
	}

	var out strings.Builder
	var segments []string
	segIdx := 0
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if strings.Contains(trimmed, "URI=\"") && baseParsed != nil {
				line = rewriteKeyURI(trimmed, baseParsed, wantHTTPS, formatKeyURL)
			}
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		norm := resolveM3U8LineURL(trimmed, baseParsed, wantHTTPS)
		segments = append(segments, norm)
		out.WriteString(formatProxyURL(norm, segIdx))
		out.WriteByte('\n')
		segIdx++
	}
	return out.String(), segments
}

func (p *PlayService) fetchM3U8Segments(ctx context.Context, fid, wantRes string, wantHTTPS bool) ([]string, error) {
	if p.m3u8Fetcher != nil {
		return p.m3u8Fetcher(ctx, fid, wantRes, wantHTTPS)
	}
	raw, baseParsed, err := p.fetchM3U8Raw(ctx, fid, wantRes)
	if err != nil {
		return nil, err
	}
	return parseM3U8Segments(raw, baseParsed, wantHTTPS), nil
}

func (p *PlayService) refreshSegmentURL(ctx context.Context, fid, wantRes string, wantHTTPS bool, idx int, failedURL string) (string, error) {
	if fid == "" || idx < 0 {
		return "", nil
	}
	key := m3u8CacheKey(fid, wantRes, wantHTTPS)
	kl := p.m3u8LockFor(key)
	kl.Lock()
	defer kl.Unlock()

	if entry, ok := p.getM3U8Cache(key); ok && time.Since(entry.updatedAt) < m3u8RefreshDebounce {
		if idx < len(entry.segments) {
			if cand := entry.segments[idx]; cand != "" && cand != failedURL {
				return cand, nil
			}
		}
	}

	p.m3u8Mu.Lock()
	if failedAt, ok := p.m3u8FailCache[key]; ok && time.Since(failedAt) < m3u8RefreshDebounce {
		p.m3u8Mu.Unlock()
		return "", ErrCircuitOpen
	}
	p.m3u8Mu.Unlock()

	segments, err := p.fetchM3U8Segments(ctx, fid, wantRes, wantHTTPS)
	if err != nil {
		if IsRateLimitOrBanError(err) {
			p.m3u8Mu.Lock()
			if p.m3u8FailCache == nil {
				p.m3u8FailCache = make(map[string]time.Time)
			}
			p.m3u8FailCache[key] = time.Now()
			p.m3u8Mu.Unlock()
		}
		return "", err
	}
	p.m3u8Mu.Lock()
	delete(p.m3u8FailCache, key)
	p.m3u8Mu.Unlock()
	for i := range segments {
		segments[i] = normalizeRedirectScheme(segments[i], wantHTTPS)
	}
	p.setM3U8Cache(key, segments)
	if idx >= len(segments) {
		return "", nil
	}
	return segments[idx], nil
}

// ServeM3U8Manifest 改写 M3U8 清单：Safari 原生 HLS 可加 direct_ts=1 直连分片；hls.js 浏览器默认改写为同源 CORS /api/v1/stream/ts 解决夸克 CDN 无 ACAO 跨域限制。
func (p *PlayService) ServeM3U8Manifest(w http.ResponseWriter, r *http.Request, fid, resolution string) error {
	_, err := p.ServeM3U8ManifestWithRoute(w, r, fid, resolution)
	return err
}

func (p *PlayService) ServeM3U8ManifestWithRoute(w http.ResponseWriter, r *http.Request, fid, resolution string) (StreamRouteInfo, error) {
	ctx := r.Context()
	wantRes := strings.ToLower(strings.TrimSpace(resolution))
	raw, baseParsed, err := p.fetchM3U8Raw(ctx, fid, wantRes)
	if err != nil {
		return StreamRouteInfo{}, err
	}

	wantHTTPS := isHTTPSRequest(r)
	directTS := r.URL.Query().Get("direct_ts") == "1"
	secret := p.streamSecret(ctx)
	manifest, segments := rewriteM3U8Manifest(raw, baseParsed, fid, wantRes, secret, wantHTTPS, directTS)
	p.setM3U8Cache(m3u8CacheKey(fid, wantRes, wantHTTPS), segments)

	writeDynamicRedirectHeaders(w.Header())
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_, _ = io.WriteString(w, manifest)

	host := ""
	if baseParsed != nil {
		host = baseParsed.Hostname()
	}
	if len(segments) > 0 {
		if sh := targetHostOf(segments[0]); sh != "" {
			host = sh
		}
	}
	route := StreamRouteInfo{
		LinkKind:   "NAS代理",
		DetailKind: "M3U8分片转发",
		Resolution: wantRes,
		Format:     "m3u8",
		TargetHost: host,
	}
	if directTS {
		route.LinkKind = "直连"
		route.DetailKind = "Safari HLS直连"
	}
	return route, nil
}

func (p *PlayService) doSegmentRequest(ctx context.Context, r *http.Request, targetURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, domain.Wrap(domain.CodeInternal, sanitizeErrURL(err))
	}
	req.Header.Set("User-Agent", userAgent)
	if rng := strings.TrimSpace(r.Header.Get("Range")); rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := p.getStreamClient().Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return nil, context.Canceled
		}
		return nil, domain.Wrap(domain.CodeDriverError, sanitizeErrURL(err))
	}
	return resp, nil
}

func (p *PlayService) ServeTSSegment(w http.ResponseWriter, r *http.Request) error {
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Range")
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	q := r.URL.Query()
	uParam := strings.TrimSpace(q.Get("u"))
	sig := strings.TrimSpace(q.Get("sig"))
	if uParam == "" || sig == "" {
		return domain.Errorf(domain.CodeValidation, "分片参数缺失")
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(uParam)
	if err != nil {
		return domain.Errorf(domain.CodeValidation, "分片地址编码无效")
	}
	rawURL := string(rawBytes)
	if !isAllowedQuarkMediaURL(rawURL) {
		return domain.Errorf(domain.CodeValidation, "非法的媒体分片域名")
	}

	fid := strings.TrimSpace(q.Get("fid"))
	wantRes := strings.ToLower(strings.TrimSpace(q.Get("res")))
	idxStr := strings.TrimSpace(q.Get("idx"))
	segIdx := -1
	if idxStr != "" {
		if parsedIdx, convErr := strconv.Atoi(idxStr); convErr == nil && parsedIdx >= 0 {
			segIdx = parsedIdx
		}
	}

	tokenPayload := rawURL
	if fid != "" || segIdx >= 0 || idxStr != "" {
		tokenPayload = segmentTokenPayload(rawURL, fid, wantRes, segIdx)
	}
	if !VerifySegmentToken(p.streamSecret(r.Context()), tokenPayload, sig) {
		return domain.Errorf(domain.CodeAuthExpired, "分片播放凭证无效或已过期")
	}

	resp, err := p.doSegmentRequest(r.Context(), r, rawURL)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}

	if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone) &&
		fid != "" && segIdx >= 0 {
		newURL, refreshErr := p.refreshSegmentURL(r.Context(), fid, wantRes, isHTTPSRequest(r), segIdx, rawURL)
		if refreshErr == nil && newURL != "" && newURL != rawURL && isAllowedQuarkMediaURL(newURL) {
			_ = resp.Body.Close()
			retryResp, retryErr := p.doSegmentRequest(r.Context(), r, newURL)
			if retryErr != nil {
				if errors.Is(retryErr, context.Canceled) {
					return nil
				}
				return retryErr
			}
			resp = retryResp
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return domain.Errorf(domain.CodeDriverError, "夸克分片拉取失败 HTTP %d", resp.StatusCode)
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "video/MP2T"
	}
	w.Header().Set("Content-Type", ct)
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		w.Header().Set("Content-Range", cr)
	}
	if ar := resp.Header.Get("Accept-Ranges"); ar != "" {
		w.Header().Set("Accept-Ranges", ar)
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(resp.StatusCode)

	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
	return nil
}

func rewriteKeyURI(line string, base *url.URL, wantHTTPS bool, formatter func(string) string) string {
	idx := strings.Index(line, `URI="`)
	if idx < 0 {
		return line
	}
	rest := line[idx+5:]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return line
	}
	rawURI := rest[:end]
	ref, err := url.Parse(rawURI)
	if err != nil {
		return line
	}
	abs := normalizeRedirectScheme(base.ResolveReference(ref).String(), wantHTTPS)
	if formatter != nil {
		abs = formatter(abs)
	}
	return line[:idx+5] + abs + rest[end:]
}


func (p *PlayService) SignSubtitleURL(ctx context.Context, fid string) string {
	tok := SignStreamToken(p.streamSecret(ctx), fid, 4*time.Hour)
	return fmt.Sprintf("/api/v1/stream/subtitle/%s?token=%s", url.PathEscape(fid), url.QueryEscape(tok))
}

func (p *PlayService) ServeSubtitleFile(w http.ResponseWriter, r *http.Request, fid string) error {
	dl, err := p.client.ResolveDownload(r.Context(), fid, r.UserAgent())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, dl.URL, nil)
	if err != nil {
		return domain.Wrap(domain.CodeInternal, err)
	}
	for k, vals := range dl.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := p.client.http.Do(req)
	if err != nil {
		return domain.Wrap(domain.CodeDriverError, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return domain.Errorf(domain.CodeDriverError, "拉取字幕文件失败 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return domain.Wrap(domain.CodeDriverError, err)
	}
	data = DecodeSubtitleToUTF8(data)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "private, max-age=600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

// CapPlayForMaxRes restricts guest playback according to admin-configured max resolution ("4k"=unrestricted).
func CapPlayForMaxRes(resp *PlayResponse, maxRes string) {
	if resp == nil {
		return
	}
	rank := func(r string) int {
		switch strings.ToLower(strings.TrimSpace(r)) {
		case "low":
			return 1
		case "high":
			return 2
		case "super":
			return 3
		case "4k":
			return 4
		default:
			return 4
		}
	}
	maxRank := rank(maxRes)
	if maxRank >= 4 {
		return
	}
	resp.Original = nil
	var filtered []TranscodeStream
	for _, t := range resp.Transcodes {
		if rank(t.Resolution) <= maxRank {
			filtered = append(filtered, t)
		}
	}
	resp.Transcodes = filtered
	if rank(resp.RecommendedRes) > maxRank || strings.EqualFold(resp.RecommendedMode, "original") {
		if len(filtered) > 0 {
			resp.RecommendedMode = "transcode"
			resp.RecommendedRes = filtered[0].Resolution
		}
	}
}
