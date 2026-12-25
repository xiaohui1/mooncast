package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStaticAssetCacheHeaders(t *testing.T) {
	_, _, _, router, _, _ := setupV163TestServer(t, false)

	// 1. GET / 与 SPA 路由：严格不缓存
	for _, p := range []string{"/", "/settings"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", p, rec.Code)
		}
		cc := rec.Header().Get("Cache-Control")
		if !strings.Contains(cc, "no-store") || !strings.Contains(cc, "no-cache") {
			t.Fatalf("GET %s expected no-store/no-cache, got %q", p, cc)
		}
		if rec.Header().Get("Pragma") != "no-cache" {
			t.Fatalf("GET %s expected Pragma: no-cache, got %q", p, rec.Header().Get("Pragma"))
		}
	}

	// 2. 找到 dist/assets 下实际存在的一个 .js 文件，校验 GET 与 HEAD 的 immutable 缓存头
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		t.Fatalf("fs.Sub(dist) failed: %v", err)
	}
	var sampleAsset string
	_ = fs.WalkDir(sub, "assets", func(p string, d fs.DirEntry, werr error) error {
		if werr == nil && !d.IsDir() && strings.HasSuffix(p, ".js") && sampleAsset == "" {
			sampleAsset = "/" + p
		}
		return nil
	})
	if sampleAsset == "" {
		t.Fatalf("expected at least one .js file in dist/assets")
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, sampleAsset, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s expected 200, got %d", method, sampleAsset, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("%s %s expected immutable Cache-Control, got %q", method, sampleAsset, got)
		}
	}

	// 3. 缺失的 /assets/* 必须返回 404 + no-store，禁止回退 index.html
	{
		req := httptest.NewRequest(http.MethodGet, "/assets/non-existent-12345.js", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing asset expected 404, got %d (content-type=%q)", rec.Code, rec.Header().Get("Content-Type"))
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("missing asset expected Cache-Control: no-store, got %q", got)
		}
	}

	// 4. 无哈希静态文件 /favicon.svg：短缓存 + ETag + 304 协商
	{
		req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /favicon.svg expected 200, got %d", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=3600" {
			t.Fatalf("GET /favicon.svg expected max-age=3600, got %q", got)
		}
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("GET /favicon.svg expected non-empty ETag")
		}

		req304 := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
		req304.Header.Set("If-None-Match", etag)
		rec304 := httptest.NewRecorder()
		router.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("GET /favicon.svg with If-None-Match expected 304, got %d", rec304.Code)
		}
	}
}
