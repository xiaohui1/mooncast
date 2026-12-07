package database

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestListRecentHistoryProtectedKeys(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	now := time.Now().Unix()

	// 1. 近期记录（含空格、尾部斜杠、大小写域名及查询参数）
	if err := db.UpsertWatchHistory(ctx, &WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/recent1",
		Title:    "测试剧集 A",
		QuarkFID: " fid_recent_1 ",
		ShareURL: "  HTTPS://Pan.Quark.CN/s/recent1/?entry=fun#/list/share  ",
	}); err != nil {
		t.Fatalf("upsert recent 1: %v", err)
	}

	// 2. 仅通过 media_key="share:..." 记录且 share_url 为空的近期历史
	if err := db.UpsertWatchHistory(ctx, &WatchHistoryItem{
		UserID:   2,
		MediaKey: "share:https://pan.quark.cn/s/recent2/",
		Title:    "测试电影 B",
		QuarkFID: "fid_recent_2",
	}); err != nil {
		t.Fatalf("upsert recent 2: %v", err)
	}

	// 3. 超过 7 天（8 天前）的老记录，不应出现在保护集合中
	if err := db.UpsertWatchHistory(ctx, &WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/old8d",
		Title:    "过期剧集 C",
		QuarkFID: "fid_old_8d",
		ShareURL: "https://pan.quark.cn/s/old8d",
	}); err != nil {
		t.Fatalf("upsert old 8d: %v", err)
	}
	oldTS := now - 8*24*3600
	if err := db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/old8d", oldTS); err != nil {
		t.Fatalf("backdate old 8d: %v", err)
	}

	since := now - 7*24*3600
	set, err := db.ListRecentHistoryProtectedKeys(ctx, since)
	if err != nil {
		t.Fatalf("ListRecentHistoryProtectedKeys failed: %v", err)
	}

	if ts := set.QuarkFIDs["fid_recent_1"]; ts < since {
		t.Fatalf("expected fid_recent_1 protected, got ts=%d", ts)
	}
	if ts := set.QuarkFIDs["fid_recent_2"]; ts < since {
		t.Fatalf("expected fid_recent_2 protected, got ts=%d", ts)
	}
	if ts := set.ShareURLs["https://pan.quark.cn/s/recent1"]; ts < since {
		t.Fatalf("expected normalized recent1 share url protected, got %+v", set.ShareURLs)
	}
	if ts := set.ShareURLs["https://pan.quark.cn/s/recent2"]; ts < since {
		t.Fatalf("expected fallback media_key share url protected, got %+v", set.ShareURLs)
	}
	if _, ok := set.QuarkFIDs["fid_old_8d"]; ok {
		t.Fatalf("expected 8d-old quark_fid excluded from protection set")
	}
	if _, ok := set.ShareURLs["https://pan.quark.cn/s/old8d"]; ok {
		t.Fatalf("expected 8d-old share_url excluded from protection set")
	}
}
