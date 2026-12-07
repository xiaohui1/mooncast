package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mooncast/internal/database"
	"mooncast/internal/douban"
	"mooncast/internal/scraper"
)

func writeTestPosterFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
}

func TestPosterCacheProtectionAndMissingCheck(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()

	db, err := database.Open(filepath.Join(tempDir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	doubanSvc := douban.NewService(tempDir, slog.Default())
	scraperSvc := scraper.NewService(db, tempDir, slog.Default())
	h := NewHandler(db, tempDir, nil, nil, nil, nil, nil, doubanSvc, scraperSvc, nil, nil, nil, nil, nil, slog.Default())

	// 1. 写入影库记录（含本地 poster + backdrop）与观看历史记录（含本地 poster 与豆瓣代理 poster）
	mediaID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID:       1,
		TMDBID:       101,
		MediaType:    "movie",
		Title:        "保护测试电影",
		Overview:     "原始简介",
		PosterPath:   "/api/v1/posters/movie_1_poster.jpg",
		BackdropPath: "/api/v1/posters/movie_1_backdrop.jpg",
	})
	if err != nil {
		t.Fatalf("insert media item: %v", err)
	}

	if err := db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:     2,
		MediaKey:   "share:hist_local",
		Title:      "历史记录本地封面",
		PosterPath: "/api/v1/posters/hist_2_poster.jpg",
	}); err != nil {
		t.Fatalf("upsert watch history local: %v", err)
	}

	doubanRawURL := "https://img1.doubanio.com/view/photo/s_ratio_poster/public/p123456.jpg"
	if err := db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:     2,
		MediaKey:   "share:hist_douban",
		Title:      "历史记录豆瓣封面",
		PosterPath: "/api/v1/douban/poster?url=" + url.QueryEscape(doubanRawURL),
	}); err != nil {
		t.Fatalf("upsert watch history douban: %v", err)
	}

	// 在磁盘上创建受保护文件与未引用孤儿文件
	postersDir := filepath.Join(tempDir, "posters")
	doubanDir := filepath.Join(postersDir, "douban")
	doubanProtectedName := douban.PosterCacheFilename(doubanRawURL)
	if doubanProtectedName == "" {
		t.Fatalf("expected non-empty douban cache filename")
	}

	protectedFiles := []string{
		filepath.Join(postersDir, "movie_1_poster.jpg"),
		filepath.Join(postersDir, "movie_1_backdrop.jpg"),
		filepath.Join(postersDir, "hist_2_poster.jpg"),
		filepath.Join(doubanDir, doubanProtectedName),
	}
	for _, p := range protectedFiles {
		writeTestPosterFile(t, p, []byte("valid-poster-bytes"))
	}

	orphanFiles := []string{
		filepath.Join(postersDir, "orphan_root_1.jpg"),
		filepath.Join(postersDir, "orphan_root_2.jpg"),
		filepath.Join(doubanDir, "orphan_douban_1.jpg"),
	}
	for _, p := range orphanFiles {
		writeTestPosterFile(t, p, []byte("orphan-poster-bytes"))
	}

	// 清理前校验统计数据
	statsBefore := h.buildCacheStatsPayload()
	postersBefore, ok := statsBefore["posters"].(map[string]any)
	if !ok {
		t.Fatalf("expected posters stats map, got %T", statsBefore["posters"])
	}
	if postersBefore["disk_files"] != 7 || postersBefore["protected_files"] != 4 || postersBefore["clearable_files"] != 3 {
		t.Fatalf("unexpected stats before clear: %+v", postersBefore)
	}

	// 2. 执行 adminCacheClear("posters")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/cache-clear", strings.NewReader(`{"scope":"posters"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.adminCacheClear(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200 from adminCacheClear, got %d: %s", rec.Code, rec.Body.String())
	}

	var clearResp struct {
		Code int `json:"code"`
		Data struct {
			Cleared bool           `json:"cleared"`
			Scope   string         `json:"scope"`
			Stats   map[string]any `json:"stats"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clearResp); err != nil {
		t.Fatalf("decode clear response: %v", err)
	}
	if clearResp.Code != 0 || !clearResp.Data.Cleared || clearResp.Data.Scope != "posters" {
		t.Fatalf("unexpected clear response: %+v", clearResp)
	}

	// 断言受保护海报 100% 保留
	for _, p := range protectedFiles {
		if info, err := os.Stat(p); err != nil || info.Size() == 0 {
			t.Fatalf("expected protected poster %s to remain intact, err=%v", p, err)
		}
	}
	// 断言孤儿海报全部被清理
	for _, p := range orphanFiles {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected orphan poster %s to be deleted, err=%v", p, err)
		}
	}

	// 断言清理后 buildCacheStatsPayload 返回正确的 protected_files 与 clearable_files
	statsAfter := h.buildCacheStatsPayload()
	postersAfter, ok := statsAfter["posters"].(map[string]any)
	if !ok {
		t.Fatalf("expected posters stats map after clear, got %T", statsAfter["posters"])
	}
	if postersAfter["disk_files"] != 4 || postersAfter["protected_files"] != 4 || postersAfter["clearable_files"] != 0 {
		t.Fatalf("unexpected stats after clear: %+v", postersAfter)
	}

	// 3. 验证 isLocalPosterMissing 与 scraper.IsPosterFilePresent
	okPath := filepath.Join(postersDir, "ok.jpg")
	writeTestPosterFile(t, okPath, []byte("ok-image"))
	emptyPath := filepath.Join(postersDir, "empty.jpg")
	writeTestPosterFile(t, emptyPath, []byte{})

	if !h.isLocalPosterMissing("") {
		t.Fatalf("expected empty poster path to be missing")
	}
	if !h.isLocalPosterMissing("/api/v1/posters/xxx.jpg") {
		t.Fatalf("expected deleted local poster to be missing")
	}
	if !h.isLocalPosterMissing("/api/v1/posters/empty.jpg") {
		t.Fatalf("expected 0-byte local poster to be missing")
	}
	if h.isLocalPosterMissing("/api/v1/posters/ok.jpg") {
		t.Fatalf("expected existing local poster ok.jpg not to be missing")
	}
	if h.isLocalPosterMissing("/api/v1/douban/poster?u=" + url.QueryEscape(doubanRawURL)) {
		t.Fatalf("expected douban proxy poster not to be marked locally missing")
	}

	if scraperSvc.IsPosterFilePresent("/api/v1/posters/xxx.jpg") {
		t.Fatalf("expected IsPosterFilePresent false for missing file")
	}
	if !scraperSvc.IsPosterFilePresent("/api/v1/posters/ok.jpg") {
		t.Fatalf("expected IsPosterFilePresent true for ok.jpg")
	}

	// 4. 验证 UpdateMediaItemPoster 仅更新海报字段而不覆盖标题与简介
	if err := db.UpdateMediaItemPoster(ctx, mediaID, "/api/v1/posters/ok.jpg", ""); err != nil {
		t.Fatalf("UpdateMediaItemPoster failed: %v", err)
	}
	updatedItem, err := db.GetMediaItem(ctx, mediaID)
	if err != nil || updatedItem == nil {
		t.Fatalf("GetMediaItem failed: %v", err)
	}
	if updatedItem.PosterPath != "/api/v1/posters/ok.jpg" ||
		updatedItem.BackdropPath != "/api/v1/posters/movie_1_backdrop.jpg" ||
		updatedItem.Title != "保护测试电影" ||
		updatedItem.Overview != "原始简介" {
		t.Fatalf("UpdateMediaItemPoster corrupted fields: %+v", updatedItem)
	}
}
