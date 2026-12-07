package database

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOnlineSubtitleCacheCRUD(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	rec1, err := db.UpsertOnlineSubtitleCache(ctx, &OnlineSubtitleCacheRecord{
		NormTitle:    "庆余年",
		Year:         "2024",
		SeasonEp:     "S02E01",
		ReleaseTag:   "web-dl",
		SubtitleName: "QingYuNian.S02E01.WEB-DL.srt",
		Ext:          "srt",
		Language:     "简体中文",
		Provider:     "xunlei",
		RemoteURL:    "https://subtitle.v.geilijiasu.com/1.srt",
		ContentHash:  "hash_abc",
		FilePath:     "/tmp/hash_abc.srt",
		FileSize:     1234,
		OffsetSec:    1.5,
	})
	if err != nil {
		t.Fatalf("UpsertOnlineSubtitleCache insert failed: %v", err)
	}
	if rec1.ID <= 0 || rec1.UseCount != 1 || rec1.OffsetSec != 1.5 {
		t.Fatalf("unexpected inserted record: %+v", rec1)
	}

	// 同 key 再次 upsert：use_count 自增，offset_sec=0 时保留已有 1.5
	rec2, err := db.UpsertOnlineSubtitleCache(ctx, &OnlineSubtitleCacheRecord{
		NormTitle:    "庆余年",
		SeasonEp:     "S02E01",
		SubtitleName: "QingYuNian.S02E01.WEB-DL.srt",
		ContentHash:  "hash_abc",
		FilePath:     "/tmp/hash_abc.srt",
		OffsetSec:    0,
	})
	if err != nil {
		t.Fatalf("UpsertOnlineSubtitleCache conflict update failed: %v", err)
	}
	if rec2.ID != rec1.ID || rec2.UseCount != 2 || rec2.OffsetSec != 1.5 {
		t.Fatalf("expected use_count=2 and preserved offset=1.5, got %+v", rec2)
	}

	list, err := db.ListOnlineSubtitleCacheByKey(ctx, "庆余年", "S02E01", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListOnlineSubtitleCacheByKey failed: len=%d err=%v", len(list), err)
	}
	// 电影查询（seasonEp=""）不应匹配 S02E01
	movieList, err := db.ListOnlineSubtitleCacheByKey(ctx, "庆余年", "", 10)
	if err != nil || len(movieList) != 0 {
		t.Fatalf("expected 0 records for empty seasonEp, got len=%d err=%v", len(movieList), err)
	}

	if err := db.UpdateOnlineSubtitleCacheOffset(ctx, rec1.ID, -2.5); err != nil {
		t.Fatalf("UpdateOnlineSubtitleCacheOffset failed: %v", err)
	}
	got, err := db.GetOnlineSubtitleCacheByID(ctx, rec1.ID)
	if err != nil || got == nil || got.OffsetSec != -2.5 {
		t.Fatalf("expected offset -2.5, got %+v err=%v", got, err)
	}

	cnt, err := db.CountOnlineSubtitleCache(ctx)
	if err != nil || cnt != 1 {
		t.Fatalf("expected count 1, got %d err=%v", cnt, err)
	}
	if err := db.ClearOnlineSubtitleCache(ctx); err != nil {
		t.Fatalf("ClearOnlineSubtitleCache failed: %v", err)
	}
	cnt, _ = db.CountOnlineSubtitleCache(ctx)
	if cnt != 0 {
		t.Fatalf("expected count 0 after clear, got %d", cnt)
	}
}

func TestWatchHistoryPosterHelpers(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	// 用户 1 影库有现成海报（带标点符号），用户 2 不可跨用户复用
	if _, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID:     1,
		MediaType:  "movie",
		Title:      "银翼杀手：2049",
		PosterPath: "/api/v1/posters/movie_335984_poster.jpg",
	}); err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}

	if got := db.FindReusablePosterByTitle(ctx, 1, "银翼杀手 2049"); got != "/api/v1/posters/movie_335984_poster.jpg" {
		t.Fatalf("expected normalized match poster for user 1, got %q", got)
	}
	if got := db.FindReusablePosterByTitle(ctx, 2, "银翼杀手 2049"); got != "" {
		t.Fatalf("expected empty poster for isolated user 2, got %q", got)
	}

	// 测试 watch_history 仅在 poster_path='' 时更新
	if err := db.UpsertWatchHistory(ctx, &WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:abc",
		Title:    "银翼杀手 2049",
	}); err != nil {
		t.Fatalf("UpsertWatchHistory failed: %v", err)
	}
	if err := db.UpdateWatchHistoryPoster(ctx, 1, "share:abc", "/api/v1/posters/p1.jpg"); err != nil {
		t.Fatalf("UpdateWatchHistoryPoster failed: %v", err)
	}
	// 再次尝试覆盖非空 poster_path 应保持原值
	if err := db.UpdateWatchHistoryPoster(ctx, 1, "share:abc", "/api/v1/posters/p2.jpg"); err != nil {
		t.Fatalf("UpdateWatchHistoryPoster 2nd failed: %v", err)
	}
	h, err := db.GetWatchHistory(ctx, 1, "share:abc")
	if err != nil || h == nil || h.PosterPath != "/api/v1/posters/p1.jpg" {
		t.Fatalf("expected poster_path=/api/v1/posters/p1.jpg, got %+v err=%v", h, err)
	}
}
