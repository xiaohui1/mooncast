package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestExtractTrustedClientIPAntiSpoof(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/douban/home", nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("True-Client-IP", "9.9.9.9")
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 175.10.8.87")
	if got := extractTrustedClientIP(req); got != "175.10.8.87" {
		t.Fatalf("expected rightmost trusted IP 175.10.8.87, got %q", got)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/douban/home", nil)
	req2.RemoteAddr = "172.18.0.1:50000"
	req2.Header.Set("X-Forwarded-For", "8.8.8.8, 116.162.0.150, 127.0.0.1")
	if got := extractTrustedClientIP(req2); got != "116.162.0.150" {
		t.Fatalf("expected 116.162.0.150, got %q", got)
	}

	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/douban/home", nil)
	req3.RemoteAddr = "203.0.113.55:12345"
	req3.Header.Set("X-Forwarded-For", "1.1.1.1")
	req3.Header.Set("X-Real-IP", "2.2.2.2")
	if got := extractTrustedClientIP(req3); got != "203.0.113.55" {
		t.Fatalf("expected direct peer 203.0.113.55, got %q", got)
	}
}

func TestIPRateLimiterTiersSearchIsolationAndAutoBan(t *testing.T) {
	now := time.Now()
	lim := newIPRateLimiter(nil)
	lim.nowFn = func() time.Time { return now }

	handler := trustedRealIPMiddleware(lim.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	// 1. 搜片接口 /api/v1/search：单 IP 突发桶 3，第 4 次触发 429；不同 IP 互不影响
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/search?kw=test", nil)
		req.RemoteAddr = "127.0.0.1:10000"
		req.Header.Set("X-Forwarded-For", "175.10.8.87")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("search burst #%d expected 200, got %d", i+1, rec.Code)
		}
	}
	reqSearch4 := httptest.NewRequest(http.MethodGet, "/api/v1/search?kw=test", nil)
	reqSearch4.RemoteAddr = "127.0.0.1:10000"
	reqSearch4.Header.Set("X-Forwarded-For", "175.10.8.87")
	recSearch4 := httptest.NewRecorder()
	handler.ServeHTTP(recSearch4, reqSearch4)
	if recSearch4.Code != http.StatusTooManyRequests {
		t.Fatalf("search request #4 expected 429, got %d", recSearch4.Code)
	}

	// 不同 IP 独立计数：IP B 搜片完全正常
	reqOtherIP := httptest.NewRequest(http.MethodGet, "/api/v1/search?kw=test", nil)
	reqOtherIP.RemoteAddr = "127.0.0.1:10000"
	reqOtherIP.Header.Set("X-Forwarded-For", "222.247.75.236")
	recOtherIP := httptest.NewRecorder()
	handler.ServeHTTP(recOtherIP, reqOtherIP)
	if recOtherIP.Code != http.StatusOK {
		t.Fatalf("different IP search expected 200, got %d", recOtherIP.Code)
	}

	// 2. 单 IP 同时在途搜片并发上限 = 2
	rel1, ok1 := lim.AcquireSearchSlot("175.10.8.87")
	rel2, ok2 := lim.AcquireSearchSlot("175.10.8.87")
	_, ok3 := lim.AcquireSearchSlot("175.10.8.87")
	if !ok1 || !ok2 || ok3 {
		t.Fatalf("expected per-IP search slots (true, true, false), got (%v, %v, %v)", ok1, ok2, ok3)
	}
	// 不同 IP 不受影响
	relOther, okOther := lim.AcquireSearchSlot("222.247.75.236")
	if !okOther {
		t.Fatalf("different IP should acquire search slot independently")
	}
	rel1()
	rel3, ok3After := lim.AcquireSearchSlot("175.10.8.87")
	if !ok3After {
		t.Fatalf("expected slot available after release")
	}
	rel2()
	rel3()
	relOther()

	// 3. 首页 /api/v1/douban/home 突发桶 5，第 6 次（哪怕伪造左侧 XFF）触发 429
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/douban/home", nil)
		req.RemoteAddr = "127.0.0.1:10001"
		req.Header.Set("X-Forwarded-For", "116.162.0.150")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("home burst #%d expected 200, got %d", i+1, rec.Code)
		}
	}
	req6 := httptest.NewRequest(http.MethodGet, "/api/v1/douban/home", nil)
	req6.RemoteAddr = "127.0.0.1:10002"
	req6.Header.Set("X-Forwarded-For", "9.9.9.9, 116.162.0.150")
	rec6 := httptest.NewRecorder()
	handler.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusTooManyRequests {
		t.Fatalf("home request #6 expected 429, got %d", rec6.Code)
	}

	// 4. 播放解析接口 /api/v1/play/fid 较宽松（突发桶 30）
	for i := 0; i < 25; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/play/fid123", nil)
		req.RemoteAddr = "127.0.0.1:10003"
		req.Header.Set("X-Forwarded-For", "120.228.114.18")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("play request #%d expected 200, got %d", i+1, rec.Code)
		}
	}

	// 5. 压测升级短封：10 秒内连续触发 25 次 429 后封禁 60 秒，且不影响其他 IP
	for i := 0; i < 25; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/douban/home", nil)
		req.RemoteAddr = "127.0.0.1:10004"
		req.Header.Set("X-Forwarded-For", "116.162.0.150")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
	}
	reqBanned := httptest.NewRequest(http.MethodGet, "/api/v1/public/stats", nil)
	reqBanned.RemoteAddr = "127.0.0.1:10005"
	reqBanned.Header.Set("X-Forwarded-For", "116.162.0.150")
	recBanned := httptest.NewRecorder()
	handler.ServeHTTP(recBanned, reqBanned)
	if recBanned.Code != http.StatusTooManyRequests {
		t.Fatalf("expected banned IP blocked with 429, got %d", recBanned.Code)
	}

	reqInnocent := httptest.NewRequest(http.MethodGet, "/api/v1/public/stats", nil)
	reqInnocent.RemoteAddr = "127.0.0.1:10006"
	reqInnocent.Header.Set("X-Forwarded-For", "120.228.114.18")
	recInnocent := httptest.NewRecorder()
	handler.ServeHTTP(recInnocent, reqInnocent)
	if recInnocent.Code != http.StatusOK {
		t.Fatalf("innocent IP should stay unaffected (200), got %d", recInnocent.Code)
	}

	now = now.Add(61 * time.Second)
	recAfter := httptest.NewRecorder()
	handler.ServeHTTP(recAfter, reqBanned)
	if recAfter.Code != http.StatusOK {
		t.Fatalf("expected unbanned after 61s, got %d", recAfter.Code)
	}
}

func TestScraperThumbTierClassification(t *testing.T) {
	if got := classifyRateTier(http.MethodGet, "/api/v1/scraper/thumb/abc123"); got != tierMedia {
		t.Fatalf("expected /api/v1/scraper/thumb/ classified as tierMedia, got %q", got)
	}
}
