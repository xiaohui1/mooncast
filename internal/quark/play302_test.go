package quark

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mooncast/internal/domain"
)

func newTestQuarkClientForServer(srv *httptest.Server) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	return &Client{http: &http.Client{Transport: tr}}
}

func buildSegmentProxyReqURL(secret, rawURL, fid, res string, idx int) string {
	enc := base64.RawURLEncoding.EncodeToString([]byte(rawURL))
	payload := rawURL
	if idx >= 0 {
		payload = segmentTokenPayload(rawURL, fid, res, idx)
	}
	sig := SignSegmentToken(secret, payload, 8*time.Hour)
	u := fmt.Sprintf("/api/v1/stream/ts?u=%s&sig=%s", enc, url.QueryEscape(sig))
	if fid != "" && idx >= 0 {
		u += fmt.Sprintf("&fid=%s&res=%s&idx=%d", url.QueryEscape(fid), url.QueryEscape(res), idx)
	}
	return u
}

func TestServeTSSegment_NoStoreAndPassthrough(t *testing.T) {
	const payload = "FAKE-TS-SEGMENT-PAYLOAD"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/video/seg0.ts" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/MP2T")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	p := NewPlayService(newTestQuarkClientForServer(srv), nil)
	rawURL := "http://cdn.quark.cn/video/seg0.ts?auth_key=valid_key"
	reqURL := buildSegmentProxyReqURL("mooncast-default", rawURL, "", "", -1)

	req := httptest.NewRequest(http.MethodGet, reqURL, nil)
	rec := httptest.NewRecorder()
	if err := p.ServeTSSegment(rec, req); err != nil {
		t.Fatalf("ServeTSSegment failed: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status mismatch: got %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control mismatch: got %q, want %q", got, "no-store")
	}
	if got := rec.Header().Get("Content-Type"); got != "video/MP2T" {
		t.Fatalf("Content-Type mismatch: got %q, want %q", got, "video/MP2T")
	}
	if got := rec.Body.String(); got != payload {
		t.Fatalf("body mismatch: got %q, want %q", got, payload)
	}
}

func TestStreamAndSegmentToken_8HourTTL(t *testing.T) {
	const secret = "test-secret"
	const fid = "file_12345"
	const segURL = "https://cdn.quark.cn/path/seg0.ts?auth_key=abc"

	before := time.Now()
	streamTok := SignStreamToken(secret, fid, 8*time.Hour)
	segTok := SignSegmentToken(secret, segURL, 8*time.Hour)

	if !VerifyStreamToken(secret, fid, streamTok) {
		t.Fatal("expected valid 8h stream token to verify")
	}
	if VerifyStreamToken("wrong-secret", fid, streamTok) {
		t.Fatal("expected stream token with wrong secret to fail")
	}
	if VerifyStreamToken(secret, "other-fid", streamTok) {
		t.Fatal("expected stream token with wrong fid to fail")
	}

	if !VerifySegmentToken(secret, segURL, segTok) {
		t.Fatal("expected valid 8h segment token to verify")
	}
	if VerifySegmentToken(secret, segURL+"1", segTok) {
		t.Fatal("expected segment token with mismatched URL to fail")
	}

	for _, tok := range []string{streamTok, segTok} {
		parts := strings.SplitN(tok, ".", 2)
		if len(parts) != 2 {
			t.Fatalf("unexpected token format: %q", tok)
		}
		expUnix, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			t.Fatalf("parse token exp failed: %v", err)
		}
		ttl := time.Unix(expUnix, 0).Sub(before)
		if ttl < 8*time.Hour-5*time.Second || ttl > 8*time.Hour+5*time.Second {
			t.Fatalf("expected ~8h TTL, got %v", ttl)
		}
	}

	expiredTok := SignStreamToken(secret, fid, -2*time.Second)
	if VerifyStreamToken(secret, fid, expiredTok) {
		t.Fatal("expected expired stream token to fail verification")
	}
}

func TestGetStreamClient_Singleton(t *testing.T) {
	pWithClient := NewPlayService(&Client{http: &http.Client{Timeout: 10 * time.Second}}, nil)
	c1 := pWithClient.getStreamClient()
	c2 := pWithClient.getStreamClient()
	if c1 == nil {
		t.Fatal("expected non-nil streamClient")
	}
	if c1 != c2 {
		t.Fatalf("expected getStreamClient to return identical singleton pointer, got %p vs %p", c1, c2)
	}

	// Verify p.client == nil fallback works safely under concurrent access.
	pNilClient := NewPlayService(nil, nil)
	const workers = 8
	results := make([]*http.Client, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = pNilClient.getStreamClient()
		}(i)
	}
	wg.Wait()
	if results[0] == nil {
		t.Fatal("expected non-nil streamClient when p.client is nil")
	}
	for i := 1; i < workers; i++ {
		if results[i] != results[0] {
			t.Fatalf("concurrent getStreamClient returned different instances: %p vs %p", results[i], results[0])
		}
	}
}

func TestServeTSSegment_RefreshOn403AndRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authKey := r.URL.Query().Get("auth_key")
		switch {
		case r.URL.Path == "/seg0.ts" && authKey == "expired":
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/seg0.ts" && authKey == "fresh":
			w.Header().Set("Content-Type", "video/MP2T")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("fresh-seg0-data"))
		case r.URL.Path == "/seg1.ts" && authKey == "expired":
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/seg1.ts" && authKey == "fresh":
			w.Header().Set("Content-Type", "video/MP2T")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("fresh-seg1-data"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewPlayService(newTestQuarkClientForServer(srv), nil)
	var fetchCalls atomic.Int32
	p.m3u8Fetcher = func(_ context.Context, fid, res string, _ bool) ([]string, error) {
		fetchCalls.Add(1)
		if fid != "fid_1" || res != "super" {
			return nil, fmt.Errorf("unexpected fid/res: %s/%s", fid, res)
		}
		return []string{
			"http://cdn.quark.cn/seg0.ts?auth_key=fresh",
			"http://cdn.quark.cn/seg1.ts?auth_key=fresh",
		}, nil
	}

	// Pre-populate stale cache (within 15s) to verify refresh still hits upstream when cached URL == failedURL.
	oldSeg0 := "http://cdn.quark.cn/seg0.ts?auth_key=expired"
	oldSeg1 := "http://cdn.quark.cn/seg1.ts?auth_key=expired"
	p.setM3U8Cache(m3u8CacheKey("fid_1", "super", false), []string{oldSeg0, oldSeg1})

	req0 := httptest.NewRequest(http.MethodGet, buildSegmentProxyReqURL("mooncast-default", oldSeg0, "fid_1", "super", 0), nil)
	rec0 := httptest.NewRecorder()
	if err := p.ServeTSSegment(rec0, req0); err != nil {
		t.Fatalf("ServeTSSegment seg0 retry failed: %v", err)
	}
	if rec0.Code != http.StatusOK {
		t.Fatalf("seg0 status mismatch: got %d, want %d", rec0.Code, http.StatusOK)
	}
	if got := rec0.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("seg0 Cache-Control mismatch: got %q, want %q", got, "no-store")
	}
	if got := rec0.Body.String(); got != "fresh-seg0-data" {
		t.Fatalf("seg0 body mismatch: got %q, want %q", got, "fresh-seg0-data")
	}
	if fetchCalls.Load() != 1 {
		t.Fatalf("expected 1 upstream M3U8 refresh, got %d", fetchCalls.Load())
	}

	// Subsequent 403 on seg1 within 15s should reuse the refreshed cache without calling m3u8Fetcher again.
	req1 := httptest.NewRequest(http.MethodGet, buildSegmentProxyReqURL("mooncast-default", oldSeg1, "fid_1", "super", 1), nil)
	rec1 := httptest.NewRecorder()
	if err := p.ServeTSSegment(rec1, req1); err != nil {
		t.Fatalf("ServeTSSegment seg1 cached retry failed: %v", err)
	}
	if rec1.Code != http.StatusOK || rec1.Body.String() != "fresh-seg1-data" {
		t.Fatalf("seg1 unexpected response: code=%d body=%q", rec1.Code, rec1.Body.String())
	}
	if fetchCalls.Load() != 1 {
		t.Fatalf("expected debounced cache reuse (still 1 fetch), got %d", fetchCalls.Load())
	}
}

func TestServeTSSegment_RejectsTamperedFidOrIdx(t *testing.T) {
	p := NewPlayService(nil, nil)
	const secret = "mooncast-default"
	rawURL := "http://cdn.quark.cn/seg0.ts?auth_key=expired"
	enc := base64.RawURLEncoding.EncodeToString([]byte(rawURL))
	validSegSig := SignSegmentToken(secret, segmentTokenPayload(rawURL, "fid_owner", "super", 0), 8*time.Hour)
	legacySig := SignSegmentToken(secret, rawURL, 8*time.Hour)

	cases := []struct {
		name   string
		reqURL string
	}{
		{
			name:   "tampered fid",
			reqURL: fmt.Sprintf("/api/v1/stream/ts?u=%s&sig=%s&fid=fid_victim&res=super&idx=0", enc, url.QueryEscape(validSegSig)),
		},
		{
			name:   "tampered idx",
			reqURL: fmt.Sprintf("/api/v1/stream/ts?u=%s&sig=%s&fid=fid_owner&res=super&idx=1", enc, url.QueryEscape(validSegSig)),
		},
		{
			name:   "tampered res",
			reqURL: fmt.Sprintf("/api/v1/stream/ts?u=%s&sig=%s&fid=fid_owner&res=4k&idx=0", enc, url.QueryEscape(validSegSig)),
		},
		{
			name:   "legacy rawURL sig with injected fid and idx",
			reqURL: fmt.Sprintf("/api/v1/stream/ts?u=%s&sig=%s&fid=fid_victim&res=4k&idx=0", enc, url.QueryEscape(legacySig)),
		},
		{
			name:   "legacy rawURL sig with injected fid only",
			reqURL: fmt.Sprintf("/api/v1/stream/ts?u=%s&sig=%s&fid=fid_victim", enc, url.QueryEscape(legacySig)),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.reqURL, nil)
			rec := httptest.NewRecorder()
			err := p.ServeTSSegment(rec, req)
			if !domain.IsAuthExpiredError(err) {
				t.Fatalf("expected CodeAuthExpired, got err=%v", err)
			}
		})
	}
}

func TestRewriteM3U8Manifest_IdxAndKeyHandling(t *testing.T) {
	rawM3U8 := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-TARGETDURATION:10",
		`#EXT-X-KEY:METHOD=AES-128,URI="https://cdn.quark.cn/key.bin?auth_key=k1"`,
		"#EXTINF:10.0,",
		"seg0.ts?auth_key=s0",
		"#EXTINF:10.0,",
		"https://cdn.quark.cn/seg1.ts?auth_key=s1",
		"#EXT-X-ENDLIST",
	}, "\n")
	baseParsed, _ := url.Parse("https://cdn.quark.cn/hls/index.m3u8")

	manifest, segments := rewriteM3U8Manifest([]byte(rawM3U8), baseParsed, "fid_abc", "4k", "sec", true, false)
	if len(segments) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(segments))
	}
	if segments[0] != "https://cdn.quark.cn/hls/seg0.ts?auth_key=s0" {
		t.Fatalf("unexpected segment[0]: %q", segments[0])
	}
	if segments[1] != "https://cdn.quark.cn/seg1.ts?auth_key=s1" {
		t.Fatalf("unexpected segment[1]: %q", segments[1])
	}

	var keyLine, segLine0, segLine1 string
	for _, line := range strings.Split(strings.TrimSpace(manifest), "\n") {
		if strings.HasPrefix(line, "#EXT-X-KEY:") {
			keyLine = line
		} else if !strings.HasPrefix(line, "#") && line != "" {
			if segLine0 == "" {
				segLine0 = line
			} else {
				segLine1 = line
			}
		}
	}
	if strings.Contains(keyLine, "&idx=") {
		t.Fatalf("EXT-X-KEY URI must not contain idx, got %q", keyLine)
	}
	if !strings.Contains(segLine0, "&fid=fid_abc&res=4k&idx=0") {
		t.Fatalf("seg0 proxy URL missing fid/res/idx=0: %q", segLine0)
	}
	if !strings.Contains(segLine1, "&fid=fid_abc&res=4k&idx=1") {
		t.Fatalf("seg1 proxy URL missing fid/res/idx=1: %q", segLine1)
	}

	parsed0, err := url.Parse(segLine0)
	if err != nil {
		t.Fatalf("parse seg0 URL failed: %v", err)
	}
	sig0 := parsed0.Query().Get("sig")
	if !VerifySegmentToken("sec", segmentTokenPayload(segments[0], "fid_abc", "4k", 0), sig0) {
		t.Fatal("expected seg0 token to be bound to (url, fid, res, idx=0)")
	}
	if VerifySegmentToken("sec", segments[0], sig0) {
		t.Fatal("seg0 token must not verify against bare URL without fid/res/idx binding")
	}
}

func TestSanitizeErrURL(t *testing.T) {
	if sanitizeErrURL(nil) != nil {
		t.Fatal("expected nil for nil error")
	}

	plain := errors.New("connection reset by peer")
	if got := sanitizeErrURL(plain); got != plain {
		t.Fatalf("expected non-sensitive error unchanged, got %v", got)
	}

	rawErr := errors.New(`Get "https://cdn.quark.cn/seg0.ts?access_token=sec_access&auth_key=sec_auth&token=sec_tok&expires=999": dial tcp: i/o timeout`)
	sanitized := sanitizeErrURL(rawErr)
	msg := sanitized.Error()
	for _, leaked := range []string{"sec_access", "sec_auth", "sec_tok"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("expected %q to be redacted in %q", leaked, msg)
		}
	}
	for _, expected := range []string{"access_token=<redacted>", "auth_key=<redacted>", "token=<redacted>", "expires=999"} {
		if !strings.Contains(msg, expected) {
			t.Fatalf("expected %q in sanitized error %q", expected, msg)
		}
	}

	appErr := domain.Wrap(domain.CodeDriverError, errors.New(`Get "https://cdn.quark.cn/m.m3u8?auth_key=secret_key": EOF`))
	sanitizedApp := sanitizeErrURL(appErr)
	ae, ok := domain.AsAppError(sanitizedApp)
	if !ok || ae.Code != domain.CodeDriverError {
		t.Fatalf("expected CodeDriverError preserved, got %v", sanitizedApp)
	}
	if strings.Contains(ae.Error(), "secret_key") || !strings.Contains(ae.Error(), "auth_key=<redacted>") {
		t.Fatalf("expected AppError message redacted, got %q", ae.Error())
	}
}

func TestRewriteM3U8Manifest_UsesSegTsExtension(t *testing.T) {
	rawM3U8 := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-TARGETDURATION:10",
		"#EXTINF:10.0,",
		"seg0.ts?auth_key=s0",
		"#EXTINF:10.0,",
		"https://cdn.quark.cn/seg1.ts?auth_key=s1",
		"#EXT-X-ENDLIST",
	}, "\n")
	baseParsed, _ := url.Parse("https://cdn.quark.cn/hls/index.m3u8")

	manifest, segments := rewriteM3U8Manifest([]byte(rawM3U8), baseParsed, "fid_seg", "super", "test-secret", true, false)
	if len(segments) != 2 {
		t.Fatalf("expected 2 segments, got %d", len(segments))
	}

	var proxyLines []string
	for _, line := range strings.Split(strings.TrimSpace(manifest), "\n") {
		if strings.HasPrefix(line, "#") || line == "" {
			continue
		}
		proxyLines = append(proxyLines, line)
	}
	if len(proxyLines) != 2 {
		t.Fatalf("expected 2 proxy segment lines, got %d", len(proxyLines))
	}

	for i, line := range proxyLines {
		if !strings.HasPrefix(line, "/api/v1/stream/seg.ts?") {
			t.Fatalf("segment[%d] must use seg.ts path prefix, got %q", i, line)
		}
		if !strings.Contains(line, ".ts") {
			t.Fatalf("segment[%d] must contain .ts extension for FFmpeg/mpv, got %q", i, line)
		}
		if !strings.Contains(line, "&fid=fid_seg&res=super&idx="+strconv.Itoa(i)) {
			t.Fatalf("segment[%d] missing fid/res/idx binding: %q", i, line)
		}
	}

	parsed0, err := url.Parse(proxyLines[0])
	if err != nil {
		t.Fatalf("parse proxy URL failed: %v", err)
	}
	sig0 := parsed0.Query().Get("sig")
	if !VerifySegmentToken("test-secret", segmentTokenPayload(segments[0], "fid_seg", "super", 0), sig0) {
		t.Fatal("seg0 token must verify against bound (url, fid, res, idx)")
	}
}
