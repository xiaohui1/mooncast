package database

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSettingsDefaultsAndV163Migration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")

	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if v, _ := db.GetSetting(ctx, "preview_cache_hours"); v != "72" {
		t.Fatalf("expected preview_cache_hours=72 on fresh install, got %q", v)
	}
	if v, _ := db.GetSetting(ctx, "track_schedule_enabled"); v != "1" {
		t.Fatalf("expected track_schedule_enabled=1, got %q", v)
	}
	if v, _ := db.GetSetting(ctx, "preview_cache_hours_v163_migrated"); v != "1" {
		t.Fatalf("expected preview_cache_hours_v163_migrated=1, got %q", v)
	}

	// User changes preview_cache_hours to 0 -> must persist across reopen
	if err := db.SetSetting(ctx, "preview_cache_hours", "0"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}
	_ = db.Close()

	db2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	if v, _ := db2.GetSetting(ctx, "preview_cache_hours"); v != "0" {
		t.Fatalf("expected user edit preview_cache_hours=0 to persist, got %q", v)
	}

	// Simulate pre-v1.6.3 upgrade (old value 12, migration flag absent)
	if _, err := db2.sql.Exec(`DELETE FROM app_settings WHERE key='preview_cache_hours_v163_migrated'`); err != nil {
		t.Fatalf("delete flag failed: %v", err)
	}
	if err := db2.SetSetting(ctx, "preview_cache_hours", "12"); err != nil {
		t.Fatalf("SetSetting 12 failed: %v", err)
	}
	_ = db2.Close()

	db3, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen upgrade failed: %v", err)
	}
	defer db3.Close()
	if v, _ := db3.GetSetting(ctx, "preview_cache_hours"); v != "72" {
		t.Fatalf("expected one-time v1.6.3 migration to reset 12 -> 72, got %q", v)
	}
	if v, _ := db3.GetSetting(ctx, "preview_cache_hours_v163_migrated"); v != "1" {
		t.Fatalf("expected migration flag set to 1, got %q", v)
	}
}

func TestEpisodeParentDirFIDAndHasOtherMediaItem(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	id1, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, MediaType: "tv", Title: "Show A", QuarkDirFID: "dir_a",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem 1 failed: %v", err)
	}
	id2, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, MediaType: "tv", Title: "Show B", QuarkDirFID: "dir_b",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem 2 failed: %v", err)
	}

	if _, err := db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID:  id2,
		SeasonNum:    2,
		EpisodeNum:   1,
		Title:        "第1集",
		QuarkFID:     "ep_fid_shared",
		ParentDirFID: "dir_shared_sub",
		FileName:     "S02E01.mp4",
	}); err != nil {
		t.Fatalf("InsertMediaEpisode failed: %v", err)
	}

	got, err := db.GetMediaItem(ctx, id2)
	if err != nil || got == nil || len(got.Episodes) != 1 {
		t.Fatalf("GetMediaItem failed: item=%+v err=%v", got, err)
	}
	if got.Episodes[0].ParentDirFID != "dir_shared_sub" {
		t.Fatalf("expected ParentDirFID=dir_shared_sub, got %q", got.Episodes[0].ParentDirFID)
	}

	used, err := db.HasOtherMediaItemByQuarkDir(ctx, "dir_shared_sub", id1)
	if err != nil || !used {
		t.Fatalf("expected dir_shared_sub referenced by id2, got used=%v err=%v", used, err)
	}
	used, err = db.HasOtherMediaItemByQuarkDir(ctx, "dir_shared_sub", id2)
	if err != nil || used {
		t.Fatalf("expected dir_shared_sub not referenced when excluding id2, got used=%v err=%v", used, err)
	}

	// Legacy user 1 stored item.QuarkDirFID="dir_root" with empty ep.ParentDirFID;
	// upgraded user 2 stores QuarkDirFID="dir_root" and ep.ParentDirFID="dir_root".
	legacyID, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, MediaType: "tv", Title: "Legacy MultiSeason", QuarkDirFID: "dir_root",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem legacy failed: %v", err)
	}
	if _, err := db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: legacyID, SeasonNum: 1, EpisodeNum: 1, Title: "第1集", QuarkFID: "legacy_ep1", ParentDirFID: "", FileName: "S01E01.mp4",
	}); err != nil {
		t.Fatalf("InsertMediaEpisode legacy failed: %v", err)
	}
	newUserID, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 2, MediaType: "tv", Title: "New MultiSeason", QuarkDirFID: "dir_root",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem new user failed: %v", err)
	}
	if _, err := db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: newUserID, SeasonNum: 1, EpisodeNum: 1, Title: "第1季 第1集", QuarkFID: "new_ep1", ParentDirFID: "dir_root", FileName: "S01E01.mp4",
	}); err != nil {
		t.Fatalf("InsertMediaEpisode new user failed: %v", err)
	}
	stillProtected, err := db.HasOtherMediaItemByQuarkDir(ctx, "dir_root", newUserID)
	if err != nil || !stillProtected {
		t.Fatalf("expected dir_root protected by legacy user item, got stillProtected=%v err=%v", stillProtected, err)
	}
}

func TestNormalizeMergeAndSplitTV(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	targetID, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, TMDBID: 999, MediaType: "tv", Title: "庆余年", QuarkDirFID: "dir_s1",
	})
	if err != nil {
		t.Fatalf("insert target: %v", err)
	}
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: targetID, SeasonNum: 1, EpisodeNum: 1, Title: "raw1", QuarkFID: "f_s1e1", ParentDirFID: "dir_s1", FileName: "S01E01.mp4",
	})
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: targetID, SeasonNum: 1, EpisodeNum: 0, Title: "先导片", QuarkFID: "f_sp", ParentDirFID: "dir_s1", FileName: "先导片.mp4",
	})
	if err := db.NormalizeTVEpisodeTitles(ctx, targetID); err != nil {
		t.Fatalf("NormalizeTVEpisodeTitles single-season failed: %v", err)
	}
	tItem, _ := db.GetMediaItem(ctx, targetID)
	if tItem.Episodes[0].Title != "先导片" || tItem.Episodes[1].Title != "第1集" {
		t.Fatalf("unexpected single-season titles: %+v", tItem.Episodes)
	}

	fromID, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, TMDBID: 999, MediaType: "tv", Title: "庆余年 第二季", QuarkDirFID: "dir_s2",
	})
	if err != nil {
		t.Fatalf("insert from: %v", err)
	}
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: fromID, SeasonNum: 1, EpisodeNum: 1, Title: "dup", QuarkFID: "f_s1e1", FileName: "dup.mp4",
	})
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: fromID, SeasonNum: 2, EpisodeNum: 1, Title: "raw_s2e1", QuarkFID: "f_s2e1", FileName: "S02E01.mp4",
	})
	if _, err := db.UpsertSubscription(ctx, &TVSubscription{
		UserID: 1, MediaItemID: fromID, TaskName: "庆余年 S2", ShareURL: "https://pan.quark.cn/s/s2", Enabled: true,
	}); err != nil {
		t.Fatalf("upsert sub: %v", err)
	}

	found, err := db.FindMergeTargetTV(ctx, 1, 999, "unrelated", fromID)
	if err != nil || found == nil || found.ID != targetID {
		t.Fatalf("FindMergeTargetTV by tmdbID failed: found=%+v err=%v", found, err)
	}
	if otherUser, _ := db.FindMergeTargetTV(ctx, 2, 999, "庆余年", fromID); otherUser != nil {
		t.Fatalf("expected user isolation in FindMergeTargetTV")
	}

	merged, err := db.MergeMediaItemInto(ctx, fromID, targetID)
	if err != nil {
		t.Fatalf("MergeMediaItemInto failed: %v", err)
	}
	if merged.EpisodeCount != 3 {
		t.Fatalf("expected 3 deduped episodes after merge (sp, s1e1, s2e1), got %d", merged.EpisodeCount)
	}
	if gone, _ := db.GetMediaItem(ctx, fromID); gone != nil {
		t.Fatalf("expected fromID deleted after merge")
	}
	var sawS2E1 bool
	for _, ep := range merged.Episodes {
		if ep.QuarkFID == "f_s2e1" {
			sawS2E1 = true
			if ep.ParentDirFID != "dir_s2" {
				t.Fatalf("expected backfilled ParentDirFID=dir_s2, got %q", ep.ParentDirFID)
			}
			if ep.Title != "第2季 第1集" {
				t.Fatalf("expected multi-season title 第2季 第1集, got %q", ep.Title)
			}
		}
		if ep.QuarkFID == "f_s1e1" && ep.Title != "第1季 第1集" {
			t.Fatalf("expected multi-season title 第1季 第1集, got %q", ep.Title)
		}
		if ep.QuarkFID == "f_sp" && ep.Title != "先导片" {
			t.Fatalf("expected special episode title untouched, got %q", ep.Title)
		}
	}
	if !sawS2E1 {
		t.Fatalf("missing s2e1 after merge")
	}
	migratedSub, err := db.GetSubscriptionByMediaItem(ctx, 1, targetID)
	if err != nil || migratedSub == nil {
		t.Fatalf("expected subscription migrated to targetID, got %+v err=%v", migratedSub, err)
	}

	splitItem, err := db.SplitSeasonToNewMediaItem(ctx, targetID, 2, "庆余年2")
	if err != nil {
		t.Fatalf("SplitSeasonToNewMediaItem failed: %v", err)
	}
	if splitItem.Title != "庆余年2" || splitItem.ShareURL != "" || splitItem.EpisodeCount != 1 {
		t.Fatalf("unexpected split item: %+v", splitItem)
	}
	if splitItem.Episodes[0].SeasonNum != 1 || splitItem.Episodes[0].Title != "第1集" || splitItem.Episodes[0].ParentDirFID != "dir_s2" {
		t.Fatalf("unexpected split episode: %+v", splitItem.Episodes[0])
	}
	srcAfterSplit, _ := db.GetMediaItem(ctx, targetID)
	for _, ep := range srcAfterSplit.Episodes {
		if ep.EpisodeNum > 0 && ep.Title != "第1集" {
			t.Fatalf("expected src normalized back to single-season title 第1集, got %q", ep.Title)
		}
	}

	if _, serr := db.SplitSeasonToNewMediaItem(ctx, splitItem.ID, 1, "bad"); !errors.Is(serr, ErrSplitValidation) {
		t.Fatalf("expected ErrSplitValidation for single-season split, got %v", serr)
	}

	// Merging when target already has a subscription removes fromID's duplicate subscription safely
	fromDupSubID, _ := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, TMDBID: 999, MediaType: "tv", Title: "庆余年 重复源", QuarkDirFID: "dir_dup_sub",
	})
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: fromDupSubID, SeasonNum: 3, EpisodeNum: 1, QuarkFID: "f_s3e1", FileName: "S03E01.mp4",
	})
	_, _ = db.UpsertSubscription(ctx, &TVSubscription{
		UserID: 1, MediaItemID: fromDupSubID, TaskName: "dup", ShareURL: "https://pan.quark.cn/s/dup", Enabled: true,
	})
	mergedAgain, err := db.MergeMediaItemInto(ctx, fromDupSubID, targetID)
	if err != nil || mergedAgain.EpisodeCount != 3 {
		t.Fatalf("MergeMediaItemInto with existing target sub failed: %+v err=%v", mergedAgain, err)
	}
	subs, _ := db.ListSubscriptionsByUser(ctx, 1)
	if len(subs) != 1 || subs[0].MediaItemID != targetID {
		t.Fatalf("expected exactly 1 subscription on targetID after merge, got %+v", subs)
	}
	if same, err := db.MergeMediaItemInto(ctx, targetID, targetID); err != nil || same == nil || same.ID != targetID {
		t.Fatalf("expected MergeMediaItemInto self no-op, got %+v err=%v", same, err)
	}
}

func TestPreviewStaleReactivateAndDirRef(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	now := time.Now().Unix()
	_ = db.CreatePreviewSession(ctx, &PreviewSession{
		ID: "s1", UserID: 1, ShareURL: "u1", QuarkTmpDirFID: "tmp1",
		Status: "active", LastHeartbeat: now - 1200, CreatedAt: now - 1200,
	})
	_ = db.CreatePreviewSession(ctx, &PreviewSession{
		ID: "s2", UserID: 2, ShareURL: "u1", QuarkTmpDirFID: "tmp1",
		Status: "active", LastHeartbeat: now - 60, CreatedAt: now - 60,
	})

	used, err := db.HasOtherActiveOrCachedPreviewByDirFID(ctx, "tmp1", "s1")
	if err != nil || !used {
		t.Fatalf("expected tmp1 used by s2, got used=%v err=%v", used, err)
	}

	n, err := db.DowngradeStaleActivePreviews(ctx, now-900)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 stale downgraded, got n=%d err=%v", n, err)
	}
	s1, _ := db.GetPreviewSession(ctx, "s1")
	s2, _ := db.GetPreviewSession(ctx, "s2")
	if s1.Status != "cached" || s2.Status != "active" {
		t.Fatalf("unexpected statuses: s1=%s s2=%s", s1.Status, s2.Status)
	}

	if err := db.ReactivatePreviewSession(ctx, "s1"); err != nil {
		t.Fatalf("ReactivatePreviewSession failed: %v", err)
	}
	s1After, _ := db.GetPreviewSession(ctx, "s1")
	if s1After.Status != "active" || s1After.LastHeartbeat < now-5 {
		t.Fatalf("expected s1 reactivated, got %+v", s1After)
	}
}

func TestGetLibraryPoolStatsDeduplicated(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	m1, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, MediaType: "movie", Title: "Movie A", QuarkDirFID: "dir_m1",
	})
	if err != nil {
		t.Fatalf("insert m1: %v", err)
	}
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: m1, SeasonNum: 1, EpisodeNum: 1, Title: "正片", QuarkFID: "fid_movie_1", FileName: "m1.mp4", FileSize: 2 << 30,
	})

	tv1, _ := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 1, MediaType: "tv", Title: "Show 1", QuarkDirFID: "dir_tv1",
	})
	tv2, _ := db.InsertMediaItem(ctx, &MediaItem{
		UserID: 2, MediaType: "tv", Title: "Show 1", QuarkDirFID: "dir_tv1",
	})
	// Shared quark_fid across User 1 and User 2 must only be counted once.
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: tv1, SeasonNum: 1, EpisodeNum: 1, Title: "第1集", QuarkFID: "fid_shared_ep1", FileName: "ep1.mp4", FileSize: 3 << 30,
	})
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: tv2, SeasonNum: 1, EpisodeNum: 1, Title: "第1集", QuarkFID: "fid_shared_ep1", FileName: "ep1.mp4", FileSize: 3 << 30,
	})
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: tv2, SeasonNum: 1, EpisodeNum: 2, Title: "第2集", QuarkFID: "fid_ep2", FileName: "ep2.mp4", FileSize: 1 << 30,
	})

	stats, err := db.GetLibraryPoolStats(ctx)
	if err != nil {
		t.Fatalf("GetLibraryPoolStats failed: %v", err)
	}
	wantBytes := int64(6 << 30)
	if stats.TotalBytes != wantBytes || stats.UniqueFiles != 3 || stats.ItemCount != 3 || stats.MovieCount != 1 || stats.TVCount != 2 {
		t.Fatalf("unexpected library pool stats: got=%+v wantBytes=%d", stats, wantBytes)
	}

	details, err := db.ListAllMediaStorageDetails(ctx)
	if err != nil {
		t.Fatalf("ListAllMediaStorageDetails failed: %v", err)
	}
	if len(details) != 3 {
		t.Fatalf("expected 3 library detail rows, got %d", len(details))
	}
	if details[0].TotalBytes != int64(4<<30) || details[0].EpisodeCount != 2 || details[0].QuarkDirFID != "dir_tv1" {
		t.Fatalf("unexpected top library detail row: %+v", details[0])
	}
}
