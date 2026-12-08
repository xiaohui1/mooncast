package fnmedia

import (
	"bufio"
	"bytes"
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hlsSignTTL         = 8 * time.Hour
	hlsM3U8MaxBytes    = 4 << 20
	hlsM3U8FetchTO     = 10 * time.Second
	hlsBridgeTimeout   = 20 * time.Second
	m3u8CacheTTL       = 120 * time.Second
	segCacheMaxBytes   = 64 * 1024 * 1024
	segCacheMaxEntries = 48
	segCacheMaxSegSize = 8 * 1024 * 1024
	prefetchTimeout    = 15 * time.Second
	segProxyPath       = "/v/media/mc/seg.ts"
	m3u8FetchUA        = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
)

var (
	errInvalidM3U8 = errors.New("invalid m3u8 response")
	uriAttrRe      = regexp.MustCompile(`URI="([^"]*)"`)
)

type m3u8CacheEntry struct {
	body       []byte
	segURLs    []string
	expiresAt  time.Time
	refreshing bool
}

type segLRUEntry struct {
	key         string
	data        []byte
	contentType string
	elem        *list.Element
}

type segLRUCache struct {
	mu          sync.Mutex
	maxBytes    int
	maxEntries  int
	maxSegBytes int
	entries     map[string]*segLRUEntry
	order       *list.List
	totalBytes  int
}

func newSegLRUCache() *segLRUCache {
	return &segLRUCache{
		maxBytes:    segCacheMaxBytes,
		maxEntries:  segCacheMaxEntries,
		maxSegBytes: segCacheMaxSegSize,
		entries:     make(map[string]*segLRUEntry),
		order:       list.New(),
	}
}

func (c *segLRUCache) Get(key string) ([]byte, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.entries[key]
	if !ok {
		return nil, "", false
	}
	c.order.MoveToFront(ent.elem)
	return ent.data, ent.contentType, true
}

func (c *segLRUCache) Set(key string, data []byte, contentType string) {
	if len(data) == 0 || len(data) > c.maxSegBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.entries[key]; ok {
		c.totalBytes -= len(ent.data)
		ent.data = data
		ent.contentType = contentType
		c.totalBytes += len(data)
		c.order.MoveToFront(ent.elem)
		c.evict()
		return
	}
	ent := &segLRUEntry{
		key:         key,
		data:        data,
		contentType: contentType,
		elem:        c.order.PushFront(key),
	}
	c.entries[key] = ent
	c.totalBytes += len(data)
	c.evict()
}

func (c *segLRUCache) evict() {
	for (c.totalBytes > c.maxBytes || len(c.entries) > c.maxEntries) && c.order.Len() > 0 {
		back := c.order.Back()
		if back == nil {
			break
		}
		k := back.Value.(string)
		c.order.Remove(back)
		if ent, ok := c.entries[k]; ok {
			c.totalBytes -= len(ent.data)
			delete(c.entries, k)
		}
	}
}

type HLSBridge struct {
	secret      []byte
	client      *http.Client
	mu          sync.Mutex
	m3u8Cache   map[string]*m3u8CacheEntry
	m3u8Flights map[string]chan struct{}
	segCache        *segLRUCache
	segFlights      map[string]chan struct{}
	prefetchEnabled bool
}

func NewHLSBridge() (*HLSBridge, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       32,
		IdleConnTimeout:       90 * time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
	}
	return &HLSBridge{
		secret:      secret,
		client:      &http.Client{Transport: tr},
		m3u8Cache:   make(map[string]*m3u8CacheEntry),
		m3u8Flights: make(map[string]chan struct{}),
		segCache:        newSegLRUCache(),
		segFlights:      make(map[string]chan struct{}),
		prefetchEnabled: true,
	}, nil
}

func (b *HLSBridge) SetPrefetchEnabled(enabled bool) {
	b.mu.Lock()
	b.prefetchEnabled = enabled
	b.mu.Unlock()
}

func (b *HLSBridge) ClearCaches() {
	b.mu.Lock()
	b.m3u8Cache = make(map[string]*m3u8CacheEntry)
	b.mu.Unlock()
	if b.segCache != nil {
		b.segCache.mu.Lock()
		b.segCache.entries = make(map[string]*segLRUEntry)
		b.segCache.order.Init()
		b.segCache.totalBytes = 0
		b.segCache.mu.Unlock()
	}
}

func (b *HLSBridge) SegCacheBytes() int {
	if b.segCache == nil {
		return 0
	}
	b.segCache.mu.Lock()
	defer b.segCache.mu.Unlock()
	return b.segCache.totalBytes
}

func plKeyFrom(m3u8URL string) string {
	sum := md5.Sum([]byte(m3u8URL))
	return hex.EncodeToString(sum[:])[:12]
}

func (b *HLSBridge) NeedsWebHLSProxy(r *http.Request) bool {
	ua := strings.ToLower(r.UserAgent())
	if !strings.Contains(ua, "mozilla/") {
		return false
	}
	deny := []string{
		"com.trim", "fnmedia", "exoplayer", "media3", "lavf", "mpv",
		"cfnetwork", "avfoundation", "darwin", "dart:", "flutter", "okhttp", "vlc",
	}
	for _, token := range deny {
		if strings.Contains(ua, token) {
			return false
		}
	}
	return true
}

func (b *HLSBridge) SignURL(rawURL string) string {
	exp := time.Now().Add(hlsSignTTL).Unix()
	return b.signAt(rawURL, exp)
}

func (b *HLSBridge) VerifyURL(rawURL, sig string) bool {
	dot := strings.IndexByte(sig, '.')
	if dot <= 0 || dot == len(sig)-1 {
		return false
	}
	expStr := sig[:dot]
	sigHex := sig[dot+1:]
	if len(sigHex) != 24 {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return false
	}
	if time.Now().Unix() > exp {
		return false
	}
	expected := b.signAt(rawURL, exp)
	expectedHex := expected[strings.IndexByte(expected, '.')+1:]
	return subtle.ConstantTimeCompare([]byte(sigHex), []byte(expectedHex)) == 1
}

func (b *HLSBridge) signAt(rawURL string, exp int64) string {
	mac := hmac.New(sha256.New, b.secret)
	mac.Write([]byte(strconv.FormatInt(exp, 10)))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(rawURL))
	sum := hex.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("%d.%s", exp, sum[:24])
}

func (b *HLSBridge) proxyURL(rawURL string) string {
	enc := base64.RawURLEncoding.EncodeToString([]byte(rawURL))
	sig := b.SignURL(rawURL)
	return segProxyPath + "?u=" + enc + "&sig=" + sig
}

func (b *HLSBridge) proxyURLWithMeta(rawURL, plKey string, idx int) string {
	enc := base64.RawURLEncoding.EncodeToString([]byte(rawURL))
	sig := b.SignURL(rawURL)
	return fmt.Sprintf("%s?u=%s&sig=%s&pl=%s&idx=%d", segProxyPath, enc, sig, plKey, idx)
}

func (b *HLSBridge) rewriteM3U8(body []byte, m3u8URL, plKey string) ([]byte, []string) {
	base, _ := url.Parse(m3u8URL)
	resolve := func(ref string) string {
		u, err := url.Parse(ref)
		if err != nil {
			return ref
		}
		return base.ResolveReference(u).String()
	}

	var out strings.Builder
	var segURLs []string
	segIdx := 0
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), hlsM3U8MaxBytes)
	for sc.Scan() {
		line := sc.Text()
		trim := strings.TrimSpace(line)
		if trim == "" {
			out.WriteString(line)
			out.WriteByte('\n')
			continue
		}
		if strings.HasPrefix(trim, "#") {
			if strings.Contains(trim, `URI="`) {
				rewritten := uriAttrRe.ReplaceAllStringFunc(line, func(seg string) string {
					m := uriAttrRe.FindStringSubmatch(seg)
					if len(m) < 2 {
						return seg
					}
					abs := resolve(m[1])
					return `URI="` + b.proxyURL(abs) + `"`
				})
				out.WriteString(rewritten)
			} else {
				out.WriteString(line)
			}
			out.WriteByte('\n')
			continue
		}
		abs := resolve(trim)
		segURLs = append(segURLs, abs)
		out.WriteString(b.proxyURLWithMeta(abs, plKey, segIdx))
		segIdx++
		out.WriteByte('\n')
	}
	return []byte(out.String()), segURLs
}

func (b *HLSBridge) fetchAndRewriteM3U8(ctx context.Context, m3u8URL, plKey string) (*m3u8CacheEntry, error) {
	body, err := b.fetchM3U8(ctx, m3u8URL)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(body))
	if !strings.HasPrefix(trimmed, "#EXTM3U") {
		return nil, errInvalidM3U8
	}
	rewritten, segURLs := b.rewriteM3U8(body, m3u8URL, plKey)
	ent := &m3u8CacheEntry{
		body:      rewritten,
		segURLs:   segURLs,
		expiresAt: time.Now().Add(m3u8CacheTTL),
	}
	b.mu.Lock()
	b.m3u8Cache[plKey] = ent
	b.mu.Unlock()
	return ent, nil
}

func (b *HLSBridge) loadM3U8Entry(ctx context.Context, m3u8URL, plKey string) (*m3u8CacheEntry, error) {
	flightKey := m3u8URL
	b.mu.Lock()
	if ch, ok := b.m3u8Flights[flightKey]; ok {
		b.mu.Unlock()
		<-ch
		b.mu.Lock()
		ent := b.m3u8Cache[plKey]
		b.mu.Unlock()
		if ent != nil {
			return ent, nil
		}
		return nil, errInvalidM3U8
	}
	ch := make(chan struct{})
	b.m3u8Flights[flightKey] = ch
	b.mu.Unlock()

	ent, err := b.fetchAndRewriteM3U8(ctx, m3u8URL, plKey)

	b.mu.Lock()
	delete(b.m3u8Flights, flightKey)
	close(ch)
	b.mu.Unlock()
	return ent, err
}

func (b *HLSBridge) triggerM3U8Refresh(m3u8URL, plKey string) {
	b.mu.Lock()
	ent := b.m3u8Cache[plKey]
	if ent == nil || ent.refreshing {
		b.mu.Unlock()
		return
	}
	ent.refreshing = true
	b.mu.Unlock()

	go func() {
		defer func() {
			b.mu.Lock()
			if e := b.m3u8Cache[plKey]; e != nil {
				e.refreshing = false
			}
			b.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), hlsM3U8FetchTO)
		defer cancel()
		_, _ = b.loadM3U8Entry(ctx, m3u8URL, plKey)
	}()
}

func (b *HLSBridge) warmPrefetch(segURLs []string, count int) {
	b.mu.Lock()
	enabled := b.prefetchEnabled
	b.mu.Unlock()
	if !enabled {
		return
	}
	n := count
	if n > len(segURLs) {
		n = len(segURLs)
	}
	for i := 0; i < n; i++ {
		url := segURLs[i]
		go b.prefetchSegment(url)
	}
}

func (b *HLSBridge) keepaheadPrefetch(plKey string, idx int) {
	b.mu.Lock()
	if !b.prefetchEnabled {
		b.mu.Unlock()
		return
	}
	ent := b.m3u8Cache[plKey]
	if ent == nil {
		b.mu.Unlock()
		return
	}
	segURLs := ent.segURLs
	b.mu.Unlock()
	for _, off := range []int{1, 2} {
		i := idx + off
		if i >= 0 && i < len(segURLs) {
			go b.prefetchSegment(segURLs[i])
		}
	}
}

func (b *HLSBridge) writeM3U8Response(w http.ResponseWriter, body []byte) error {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(body)
	return err
}

func (b *HLSBridge) ServeRewrittenM3U8(w http.ResponseWriter, r *http.Request, m3u8URL string) error {
	plKey := plKeyFrom(m3u8URL)

	b.mu.Lock()
	ent := b.m3u8Cache[plKey]
	if ent != nil {
		if time.Now().Before(ent.expiresAt) {
			body := ent.body
			segURLs := ent.segURLs
			b.mu.Unlock()
			go b.warmPrefetch(segURLs, 3)
			return b.writeM3U8Response(w, body)
		}
		body := ent.body
		segURLs := ent.segURLs
		b.mu.Unlock()
		go b.triggerM3U8Refresh(m3u8URL, plKey)
		go b.warmPrefetch(segURLs, 3)
		return b.writeM3U8Response(w, body)
	}
	b.mu.Unlock()

	loaded, err := b.loadM3U8Entry(r.Context(), m3u8URL, plKey)
	if err != nil {
		return err
	}
	go b.warmPrefetch(loaded.segURLs, 3)
	return b.writeM3U8Response(w, loaded.body)
}

func (b *HLSBridge) prefetchSegment(segURL string) {
	b.mu.Lock()
	if ch, ok := b.segFlights[segURL]; ok {
		b.mu.Unlock()
		<-ch
		return
	}
	ch := make(chan struct{})
	b.segFlights[segURL] = ch
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.segFlights, segURL)
		close(ch)
		b.mu.Unlock()
	}()

	if data, _, hit := b.segCache.Get(segURL); hit && len(data) > 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), prefetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, segURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", m3u8FetchUA)
	resp, err := b.client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	limited := io.LimitReader(resp.Body, segCacheMaxSegSize+1)
	data, err := io.ReadAll(limited)
	if err != nil || len(data) == 0 || len(data) > segCacheMaxSegSize {
		return
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "video/mp2t"
	}
	b.segCache.Set(segURL, data, ct)
}

func (b *HLSBridge) fetchM3U8(parent context.Context, m3u8URL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, hlsM3U8FetchTO)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m3u8URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", m3u8FetchUA)
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("m3u8 upstream status %d", resp.StatusCode)
	}
	limited := io.LimitReader(resp.Body, hlsM3U8MaxBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(body) > hlsM3U8MaxBytes {
		return nil, errors.New("m3u8 response too large")
	}
	return body, nil
}

func (b *HLSBridge) ServeSegment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Range, If-Range")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawEnc := r.URL.Query().Get("u")
	sig := r.URL.Query().Get("sig")
	if rawEnc == "" || sig == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(rawEnc)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	target := string(rawBytes)
	if !b.VerifyURL(target, sig) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	pl := r.URL.Query().Get("pl")
	if pl != "" {
		if idxStr := r.URL.Query().Get("idx"); idxStr != "" {
			if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 0 {
				go b.keepaheadPrefetch(pl, idx)
			}
		}
	}

	noRange := r.Header.Get("Range") == ""
	if r.Method == http.MethodGet && noRange {
		if data, ct, hit := b.segCache.Get(target); hit {
			if ct == "" {
				ct = "video/mp2t"
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
	}

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, target, nil)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	upReq.Header.Set("User-Agent", m3u8FetchUA)
	if v := r.Header.Get("Range"); v != "" {
		upReq.Header.Set("Range", v)
	}
	if v := r.Header.Get("If-Range"); v != "" {
		upReq.Header.Set("If-Range", v)
	}

	resp, err := b.client.Do(upReq)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	canCache := r.Method == http.MethodGet && noRange && resp.StatusCode == http.StatusOK
	var cacheBuf []byte
	if canCache {
		cacheBuf = make([]byte, 0, 256*1024)
	}

	if r.Method == http.MethodGet && resp.Body != nil {
		flusher, canFlush := w.(http.Flusher)
		buf := make([]byte, 256*1024)
		flushedFirst := false
		for {
			if r.Context().Err() != nil {
				break
			}
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					break
				}
				if canFlush && !flushedFirst {
					flusher.Flush()
					flushedFirst = true
				}
				if canCache {
					if len(cacheBuf)+n > segCacheMaxSegSize {
						canCache = false
						cacheBuf = nil
					} else {
						cacheBuf = append(cacheBuf, buf[:n]...)
					}
				}
			}
			if readErr != nil {
				if readErr == io.EOF && canCache && len(cacheBuf) > 0 {
					ct := resp.Header.Get("Content-Type")
					if ct == "" {
						ct = "video/mp2t"
					}
					b.segCache.Set(target, cacheBuf, ct)
				}
				break
			}
		}
	}
}

func (b *HLSBridge) ServeDirect(w http.ResponseWriter, r *http.Request, rawURL string, headers map[string]string) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Range, If-Range")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
	w.Header().Set("Cache-Control", "no-store")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, rawURL, nil)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	hasUA := false
	for k, v := range headers {
		upReq.Header.Set(k, v)
		if strings.EqualFold(k, "User-Agent") {
			hasUA = true
		}
	}
	if !hasUA {
		upReq.Header.Set("User-Agent", m3u8FetchUA)
	}
	if v := r.Header.Get("Range"); v != "" {
		upReq.Header.Set("Range", v)
	}
	if v := r.Header.Get("If-Range"); v != "" {
		upReq.Header.Set("If-Range", v)
	}

	resp, err := b.client.Do(upReq)
	if err != nil {
		http.Error(w, "bad gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	if r.Method == http.MethodGet && resp.Body != nil {
		flusher, canFlush := w.(http.Flusher)
		buf := make([]byte, 256*1024)
		flushedFirst := false
		for {
			if r.Context().Err() != nil {
				break
			}
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					break
				}
				if canFlush && !flushedFirst {
					flusher.Flush()
					flushedFirst = true
				}
			}
			if readErr != nil {
				break
			}
		}
	}
}
