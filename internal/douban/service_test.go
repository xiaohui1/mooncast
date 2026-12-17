package douban

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func makeTestResponse(status int, ct string, body []byte) *http.Response {
	hdr := make(http.Header)
	if ct != "" {
		hdr.Set("Content-Type", ct)
	}
	return &http.Response{
		StatusCode: status,
		Header:     hdr,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func TestDoubanSingleflightDiskAndStaleFallback(t *testing.T) {
	var hits atomic.Int32
	var failUpstream atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if failUpstream.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"total":1,"subject_collection_items":[{"id":"123","title":"测试剧集","type":"tv","cover_url":"https://img1.doubanio.com/test.jpg","rating":{"value":8.8},"year":"2026"}]}`))
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	svc := NewService(dataDir, nil)
	svc.apiBase = srv.URL

	// 1. 并发 10 个请求应合并为 1 次上游请求
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := svc.Category(context.Background(), "tv_hot", 1)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if len(res.Items) != 1 || res.Items[0].Title != "测试剧集" {
				t.Errorf("unexpected items: %+v", res.Items)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight 1 upstream hit, got %d", got)
	}

	// 2. 模拟缓存过期且上游 429 限流 -> 必须回退旧缓存而非报错或返回空列表
	svc.mu.Lock()
	ent := svc.cache["tv_hot:1"]
	ent.expiresAt = time.Now().Add(-time.Minute)
	svc.cache["tv_hot:1"] = ent
	svc.mu.Unlock()

	failUpstream.Store(true)
	res, err := svc.Category(context.Background(), "tv_hot", 1)
	if err != nil {
		t.Fatalf("expected stale fallback without error, got %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "测试剧集" {
		t.Fatalf("expected stale item preserved, got %+v", res.Items)
	}

	// 3. 模拟服务重启（新 Service 实例无内存缓存），但磁盘缓存仍存在 -> 秒回且不打挂
	svc2 := NewService(dataDir, nil)
	svc2.apiBase = srv.URL
	res2, err := svc2.Category(context.Background(), "tv_hot", 1)
	if err != nil {
		t.Fatalf("expected disk cache hit after restart, got %v", err)
	}
	if len(res2.Items) != 1 || res2.Items[0].Title != "测试剧集" {
		t.Fatalf("expected disk cached item, got %+v", res2.Items)
	}
}

func TestServePosterAntiBotMirrorAndSelfHealing(t *testing.T) {
	validJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00}
	eoScript := []byte(`<script>function a(){document.cookie="__tst_status=123#;";document.cookie="EO_Bot_Ssid=872022016;";}</script>`)
	rawURL := "https://img9.doubanio.com/view/photo/s_ratio_poster/public/p2937733355.jpg"
	cacheName := PosterCacheFilename(rawURL)

	dataDir := t.TempDir()
	// Pre-seed a poisoned HTML file to verify NewService startup purges it automatically.
	startupBadPath := filepath.Join(dataDir, "posters", "douban", "startup_poisoned.jpg")
	if err := os.MkdirAll(filepath.Dir(startupBadPath), 0o700); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(startupBadPath, eoScript, 0o600); err != nil {
		t.Fatalf("seed startup bad file failed: %v", err)
	}

	svc := NewService(dataDir, nil)
	if _, err := os.Stat(startupBadPath); !os.IsNotExist(err) {
		t.Fatalf("expected startup PurgeInvalidPosterFiles to delete %s", startupBadPath)
	}

	var blockAll atomic.Bool
	var seenHosts []string
	var mu sync.Mutex
	svc.posterHTTP = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			seenHosts = append(seenHosts, req.URL.Host)
			mu.Unlock()
			if req.Header.Get("Accept") == "" || req.Header.Get("Referer") == "" {
				t.Errorf("expected browser Accept & Referer headers, got %v", req.Header)
			}
			if blockAll.Load() || req.URL.Hostname() == "img9.doubanio.com" {
				return makeTestResponse(http.StatusOK, "text/html; charset=utf-8", eoScript), nil
			}
			if req.URL.Hostname() == "img1.doubanio.com" {
				return makeTestResponse(http.StatusOK, "image/jpeg", validJPEG), nil
			}
			return makeTestResponse(http.StatusBadGateway, "text/plain", []byte("err")), nil
		}),
	}

	// 1. All mirrors blocked -> 502 + no-store + nothing written to disk.
	blockAll.Store(true)
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/douban/poster", nil)
	svc.ServePoster(rec1, req1, rawURL)
	if rec1.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 when all mirrors return HTML, got %d", rec1.Code)
	}
	if cc := rec1.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on failure, got %q", cc)
	}
	cachePath := filepath.Join(svc.posterDir, cacheName)
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("expected no cache file written on anti-bot HTML, err=%v", err)
	}

	// 2. Pre-seed poisoned HTML at cachePath, allow img1 mirror -> self-heals on hit & caches real JPEG.
	blockAll.Store(false)
	mu.Lock()
	seenHosts = nil
	mu.Unlock()
	if err := os.WriteFile(cachePath, eoScript, 0o600); err != nil {
		t.Fatalf("seed poisoned cache failed: %v", err)
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/douban/poster", nil)
	svc.ServePoster(rec2, req2, rawURL)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 after mirror fallback & self-heal, got %d", rec2.Code)
	}
	if ct := rec2.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("expected Content-Type image/jpeg, got %q", ct)
	}
	if !bytes.Equal(rec2.Body.Bytes(), validJPEG) {
		t.Fatalf("expected valid JPEG bytes, got %x", rec2.Body.Bytes())
	}
	diskData, err := os.ReadFile(cachePath)
	if err != nil || !bytes.Equal(diskData, validJPEG) {
		t.Fatalf("expected valid JPEG healed on disk, err=%v data=%x", err, diskData)
	}
	mu.Lock()
	hostsSummary := strings.Join(seenHosts, ",")
	mu.Unlock()
	if hostsSummary != "img9.doubanio.com,img1.doubanio.com" {
		t.Fatalf("expected img9 fallback to img1, saw %s", hostsSummary)
	}

	// 3. ClearPosterCacheProtected deletes poisoned files even when listed in protectedNames.
	protectedBadName := "protected_bad.jpg"
	protectedBadPath := filepath.Join(svc.posterDir, protectedBadName)
	if err := os.WriteFile(protectedBadPath, eoScript, 0o600); err != nil {
		t.Fatalf("write protected bad failed: %v", err)
	}
	deleted, kept, err := svc.ClearPosterCacheProtected(map[string]struct{}{
		cacheName:        {},
		protectedBadName: {},
	})
	if err != nil {
		t.Fatalf("ClearPosterCacheProtected error: %v", err)
	}
	if deleted != 1 || kept != 1 {
		t.Fatalf("expected deleted=1 (poisoned) kept=1 (valid), got deleted=%d kept=%d", deleted, kept)
	}
	if _, err := os.Stat(protectedBadPath); !os.IsNotExist(err) {
		t.Fatalf("expected poisoned protected file removed")
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected valid protected JPEG kept, err=%v", err)
	}
}

func TestDoubanServiceClientsNeverUseProxy(t *testing.T) {
	svc := NewService(t.TempDir(), nil)
	for _, tc := range []struct {
		name   string
		client *http.Client
	}{
		{name: "http", client: svc.http},
		{name: "posterHTTP", client: svc.posterHTTP},
	} {
		tr, ok := tc.client.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("%s: expected *http.Transport, got %T", tc.name, tc.client.Transport)
		}
		if tr == http.DefaultTransport {
			t.Fatalf("%s: douban HTTP transport must be isolated from http.DefaultTransport", tc.name)
		}
		if tr.Proxy != nil {
			t.Fatalf("%s: douban HTTP transport Proxy must be nil", tc.name)
		}
	}
}
