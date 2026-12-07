package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"mooncast/internal/database"
)

func TestSweepExpiredHistoryProtection(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	svc := NewService(db, nil, nil, nil, nil)
	now := time.Now().Unix()

	// 1. 非历史临时会话（48h 前） -> 超过 12h 应被正常清理
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-non-hist-expired",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/temp1",
		PrimaryFID:    "fid-temp-1",
		FileName:      "临时预览片.mp4",
		Status:        "cached",
		LastHeartbeat: now - 48*3600,
		CreatedAt:     now - 48*3600,
	}); err != nil {
		t.Fatalf("create sess-non-hist-expired: %v", err)
	}

	// 2. 非历史临时会话（2h 前） -> 未超 12h 应保留
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-non-hist-fresh",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/temp2",
		PrimaryFID:    "fid-temp-2",
		FileName:      "刚看过预览片.mp4",
		Status:        "cached",
		LastHeartbeat: now - 2*3600,
		CreatedAt:     now - 2*3600,
	}); err != nil {
		t.Fatalf("create sess-non-hist-fresh: %v", err)
	}

	// 3. 命中近 7 天观看历史的会话（通过 PrimaryFID / Files / ShareURL 任意之一命中），已超 48h 仍应保留
	if err := db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/hist48h",
		Title:    "近两天看过的剧集",
		QuarkFID: "fid-hist-ep1",
		ShareURL: "https://pan.quark.cn/s/hist48h",
	}); err != nil {
		t.Fatalf("upsert recent history 1: %v", err)
	}
	if err := db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/hist48h", now-48*3600); err != nil {
		t.Fatalf("set history 48h ts: %v", err)
	}
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-hist-48h-fid",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/other-mirror",
		PrimaryFID:    "fid-other",
		Files:         []database.SavedPreviewFile{{FID: "fid-hist-ep1", FileName: "EP01.mp4", IsVideo: true}},
		FileName:      "近两天看过的剧集",
		Status:        "cached",
		LastHeartbeat: now - 48*3600,
		CreatedAt:     now - 48*3600,
	}); err != nil {
		t.Fatalf("create sess-hist-48h-fid: %v", err)
	}

	// 3b. 通过 ShareURL（含尾部斜杠/参数归一化）命中近 7 天历史的会话（72h 前）也应保留
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-hist-72h-url",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/hist48h/?pwd=abcd",
		PrimaryFID:    "fid-hist-ep2",
		FileName:      "同分享另一集",
		Status:        "cached",
		LastHeartbeat: now - 72*3600,
		CreatedAt:     now - 72*3600,
	}); err != nil {
		t.Fatalf("create sess-hist-72h-url: %v", err)
	}

	// 4. 历史记录已超过 7 天（8 天前）且会话过期 -> 应正常清理
	if err := db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/hist8d",
		Title:    "一周前看过的老片",
		QuarkFID: "fid-hist-8d",
		ShareURL: "https://pan.quark.cn/s/hist8d",
	}); err != nil {
		t.Fatalf("upsert old history 8d: %v", err)
	}
	if err := db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/hist8d", now-8*24*3600); err != nil {
		t.Fatalf("set history 8d ts: %v", err)
	}
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-hist-8d-expired",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/hist8d",
		PrimaryFID:    "fid-hist-8d",
		FileName:      "一周前看过的老片",
		Status:        "cached",
		LastHeartbeat: now - 8*24*3600,
		CreatedAt:     now - 8*24*3600,
	}); err != nil {
		t.Fatalf("create sess-hist-8d-expired: %v", err)
	}

	svc.SweepExpired(ctx)

	assertStatus := func(id, want string) {
		t.Helper()
		s, gerr := db.GetPreviewSession(ctx, id)
		if gerr != nil || s == nil {
			t.Fatalf("GetPreviewSession(%s) failed: s=%v err=%v", id, s, gerr)
		}
		if s.Status != want {
			t.Fatalf("session %s status = %q, want %q", id, s.Status, want)
		}
	}

	assertStatus("sess-non-hist-expired", "destroyed")
	assertStatus("sess-non-hist-fresh", "cached")
	assertStatus("sess-hist-48h-fid", "cached")
	assertStatus("sess-hist-72h-url", "cached")
	assertStatus("sess-hist-8d-expired", "destroyed")
}

func TestSweepExpiredCapacityPrefersNonHistoryEviction(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	// 容量上限设为 1 GB
	if err := db.SetSetting(ctx, "preview_cache_max_gb", "1"); err != nil {
		t.Fatalf("set max gb: %v", err)
	}
	svc := NewService(db, nil, nil, nil, nil)
	now := time.Now().Unix()

	// 历史受保护会话（3 天前观看，700MB）
	if err := db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/cap-hist",
		Title:    "受保护剧集",
		QuarkFID: "fid-cap-hist",
		ShareURL: "https://pan.quark.cn/s/cap-hist",
	}); err != nil {
		t.Fatalf("upsert history: %v", err)
	}
	if err := db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/cap-hist", now-3*24*3600); err != nil {
		t.Fatalf("backdate history: %v", err)
	}
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-cap-hist",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/cap-hist",
		PrimaryFID:    "fid-cap-hist",
		TotalBytes:    700 * 1024 * 1024,
		Status:        "cached",
		LastHeartbeat: now - 3*24*3600,
		CreatedAt:     now - 3*24*3600,
	}); err != nil {
		t.Fatalf("create sess-cap-hist: %v", err)
	}

	// 非历史缓存（1 小时前，700MB），总计 1.4GB > 1GB
	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-cap-nonhist",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/cap-nonhist",
		PrimaryFID:    "fid-cap-nonhist",
		TotalBytes:    700 * 1024 * 1024,
		Status:        "cached",
		LastHeartbeat: now - 3600,
		CreatedAt:     now - 3600,
	}); err != nil {
		t.Fatalf("create sess-cap-nonhist: %v", err)
	}

	svc.SweepExpired(ctx)

	nonHist, _ := db.GetPreviewSession(ctx, "sess-cap-nonhist")
	hist, _ := db.GetPreviewSession(ctx, "sess-cap-hist")
	if nonHist == nil || nonHist.Status != "destroyed" {
		t.Fatalf("expected non-history session evicted first, got %+v", nonHist)
	}
	if hist == nil || hist.Status != "cached" {
		t.Fatalf("expected recent history session preserved under capacity eviction, got %+v", hist)
	}
}
