package lifecycle

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"mooncast/internal/database"
)

func TestCachePolicyAllowsZeroAndDefaults72(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	svc := NewService(db, nil, nil, nil, nil)

	h, maxB := svc.cachePolicy(ctx)
	if h != 72 || maxB != 500*1024*1024*1024 {
		t.Fatalf("unexpected default cachePolicy: hours=%d maxBytes=%d", h, maxB)
	}

	_ = db.SetSetting(ctx, "preview_cache_hours", "0")
	h, _ = svc.cachePolicy(ctx)
	if h != 0 {
		t.Fatalf("expected 0 hours allowed, got %d", h)
	}

	_ = db.SetSetting(ctx, "preview_cache_hours", "-5")
	h, _ = svc.cachePolicy(ctx)
	if h != 72 {
		t.Fatalf("expected negative hours fallback to 72, got %d", h)
	}

	_ = db.SetSetting(ctx, "preview_cache_hours", "not-a-num")
	h, _ = svc.cachePolicy(ctx)
	if h != 72 {
		t.Fatalf("expected invalid hours fallback to 72, got %d", h)
	}
}

func TestInferMediaTypeAndParseSeasonAndEpisode(t *testing.T) {
	if got := inferMediaType("movie", "狂飙", []string{"S01E01.mp4", "S01E02.mp4"}, 2); got != "movie" {
		t.Fatalf("explicit movie should be preserved, got %q", got)
	}
	if got := inferMediaType("tv", "单文件", []string{"movie.mp4"}, 1); got != "tv" {
		t.Fatalf("explicit tv should be preserved, got %q", got)
	}
	if got := inferMediaType("", "漫威电影合集", []string{"IronMan.2008.mp4", "Thor.2011.mp4"}, 2); got != "movie" {
		t.Fatalf("multi-video collection hint without episode pattern should infer movie, got %q", got)
	}
	if got := inferMediaType("auto", "某剧合集", []string{"Show.S01E01.mp4", "Show.S01E02.mp4"}, 2); got != "tv" {
		t.Fatalf("explicit TV episode pattern should infer tv even with collection title, got %q", got)
	}
	if got := inferMediaType("", "狂飙", []string{"01.mp4", "02.mp4"}, 2); got != "tv" {
		t.Fatalf("multi-video non-collection should infer tv, got %q", got)
	}

	se, ep, sp := parseSeasonAndEpisode("Season 2/01.mp4", "01.mp4")
	if se != 2 || ep != 1 || sp {
		t.Fatalf("expected Season 2 Ep 1 non-special, got se=%d ep=%d sp=%v", se, ep, sp)
	}
	se, ep, sp = parseSeasonAndEpisode("第二季/先导片.mp4", "先导片.mp4")
	if se != 2 || ep != 0 || !sp {
		t.Fatalf("expected Season 2 Ep 0 special, got se=%d ep=%d sp=%v", se, ep, sp)
	}
	se, ep, sp = parseSeasonAndEpisode("S03/Show.S03E05.mkv", "Show.S03E05.mkv")
	if se != 3 || ep != 5 || sp {
		t.Fatalf("expected Season 3 Ep 5, got se=%d ep=%d sp=%v", se, ep, sp)
	}
}

func TestCloseAndDestroyPreviewForceAndCacheHours(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	svc := NewService(db, nil, nil, nil, nil)
	now := time.Now().Unix()

	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-admin-normal", UserID: 1, ShareURL: "u1", QuarkTmpDirFID: "dir1",
		Status: "active", LastHeartbeat: now, CreatedAt: now,
	})
	// Admin normal close (force=false) with cacheHours=72 -> cached (NOT destroyed!)
	if err := svc.ClosePreviewAsync(ctx, "s-admin-normal", 1, "", true, false); err != nil {
		t.Fatalf("ClosePreviewAsync normal failed: %v", err)
	}
	s, _ := db.GetPreviewSession(ctx, "s-admin-normal")
	if s.Status != "cached" {
		t.Fatalf("expected admin normal close -> cached, got %q", s.Status)
	}

	// Non-admin cannot force close
	if err := svc.ClosePreviewAsync(ctx, "s-admin-normal", 1, "", false, true); err == nil {
		t.Fatalf("expected non-admin force=true rejected")
	}

	// Admin force=true -> destroyed
	if err := svc.ClosePreviewAsync(ctx, "s-admin-normal", 1, "", true, true); err != nil {
		t.Fatalf("ClosePreviewAsync force failed: %v", err)
	}
	s, _ = db.GetPreviewSession(ctx, "s-admin-normal")
	if s.Status != "destroyed" {
		t.Fatalf("expected admin force close -> destroyed, got %q", s.Status)
	}

	// cacheHours=0 (即播即焚): normal close -> destroyed immediately
	_ = db.SetSetting(ctx, "preview_cache_hours", "0")
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-burn", UserID: 2, ShareURL: "u2", QuarkTmpDirFID: "dir2",
		Status: "active", LastHeartbeat: now, CreatedAt: now,
	})
	if err := svc.ClosePreviewAsync(ctx, "s-burn", 2, "", false, false); err != nil {
		t.Fatalf("ClosePreviewAsync burn failed: %v", err)
	}
	sb, _ := db.GetPreviewSession(ctx, "s-burn")
	if sb.Status != "destroyed" {
		t.Fatalf("expected cacheHours=0 normal close -> destroyed, got %q", sb.Status)
	}

	// promoted session must not be overwritten to destroyed even with force=true or cacheHours=0
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-promoted", UserID: 1, ShareURL: "u3", QuarkTmpDirFID: "dir3",
		Status: "promoted", LastHeartbeat: now, CreatedAt: now,
	})
	if err := svc.ClosePreviewAsync(ctx, "s-promoted", 1, "", true, true); err != nil {
		t.Fatalf("ClosePreviewAsync on promoted failed: %v", err)
	}
	sp, _ := db.GetPreviewSession(ctx, "s-promoted")
	if sp.Status != "promoted" {
		t.Fatalf("expected promoted session untouched, got %q", sp.Status)
	}
}

func TestSweepExpiredUnifiedCacheHoursAndStaleActive(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	svc := NewService(db, nil, nil, nil, nil)
	now := time.Now().Unix()

	// 1. 非历史临时会话（80h 前） -> 超过默认 72h 应被清理
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-non-hist-expired",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/temp1",
		PrimaryFID:    "fid-temp-1",
		FileName:      "临时预览片.mp4",
		Status:        "cached",
		LastHeartbeat: now - 80*3600,
		CreatedAt:     now - 80*3600,
	})

	// 2. 非历史临时会话（48h 前） -> 未超 72h 应保留
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-non-hist-fresh",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/temp2",
		PrimaryFID:    "fid-temp-2",
		FileName:      "两天前看过的预览片.mp4",
		Status:        "cached",
		LastHeartbeat: now - 48*3600,
		CreatedAt:     now - 48*3600,
	})

	// 3. 心跳已超 80h，但观看历史 updated_at 在 48h 内 -> max(LastHeartbeat, lastWatchAt) >= cutoff -> 保留
	_ = db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/hist48h",
		Title:    "近两天看过的剧集",
		QuarkFID: "fid-hist-ep1",
		ShareURL: "https://pan.quark.cn/s/hist48h",
	})
	_ = db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/hist48h", now-48*3600)
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-hist-rescued",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/hist48h/?pwd=abcd",
		PrimaryFID:    "fid-hist-ep1",
		Files:         []database.SavedPreviewFile{{FID: "fid-hist-ep1", FileName: "EP01.mp4", IsVideo: true}},
		FileName:      "近两天看过的剧集",
		Status:        "cached",
		LastHeartbeat: now - 80*3600,
		CreatedAt:     now - 80*3600,
	})

	// 4. 观看历史与心跳均超过 72h（80h 前） -> 统一参数下过期清理
	_ = db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/hist80h",
		Title:    "四天前看过的老片",
		QuarkFID: "fid-hist-80h",
		ShareURL: "https://pan.quark.cn/s/hist80h",
	})
	_ = db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/hist80h", now-80*3600)
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-hist-expired",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/hist80h",
		PrimaryFID:    "fid-hist-80h",
		FileName:      "四天前看过的老片",
		Status:        "cached",
		LastHeartbeat: now - 80*3600,
		CreatedAt:     now - 80*3600,
	})

	// 5. 僵尸 active（心跳超过 15 分钟但未超 72h）-> 降级为 cached，不销毁
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-zombie-recent",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/zombie1",
		PrimaryFID:    "fid-z1",
		Status:        "active",
		LastHeartbeat: now - 30*60,
		CreatedAt:     now - 30*60,
	})

	// 6. 僵尸 active（心跳超过 80h）-> 先降级为 cached 再因超时被清理
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-zombie-old",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/zombie2",
		PrimaryFID:    "fid-z2",
		Status:        "active",
		LastHeartbeat: now - 80*3600,
		CreatedAt:     now - 80*3600,
	})

	// 7. 正常播放中 active（心跳 2 分钟前）-> 保持 active
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:            "sess-playing",
		UserID:        1,
		ShareURL:      "https://pan.quark.cn/s/playing",
		PrimaryFID:    "fid-playing",
		Status:        "active",
		LastHeartbeat: now - 120,
		CreatedAt:     now - 120,
	})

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
	assertStatus("sess-hist-rescued", "cached")
	assertStatus("sess-hist-expired", "destroyed")
	assertStatus("sess-zombie-recent", "cached")
	assertStatus("sess-zombie-old", "destroyed")
	assertStatus("sess-playing", "active")

	// 8. cacheHours = 0 时：所有 cached 立即过期，但正在播放的 active 保留
	_ = db.SetSetting(ctx, "preview_cache_hours", "0")
	svc.SweepExpired(ctx)
	assertStatus("sess-non-hist-fresh", "destroyed")
	assertStatus("sess-hist-rescued", "destroyed")
	assertStatus("sess-zombie-recent", "destroyed")
	assertStatus("sess-playing", "active")
}

func TestSweepExpiredCapacityDeduplicatedAndTiered(t *testing.T) {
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

	// 共享同一 QuarkTmpDirFID ("shared-dir", 700MB) 的两个用户会话，应仅计 700MB（非 1.4GB）
	_ = db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID:   1,
		MediaKey: "share:https://pan.quark.cn/s/cap-hist",
		Title:    "受保护剧集",
		QuarkFID: "fid-cap-hist",
		ShareURL: "https://pan.quark.cn/s/cap-hist",
	})
	_ = db.SetWatchHistoryUpdatedAt(ctx, 1, "share:https://pan.quark.cn/s/cap-hist", now-24*3600)
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess-cap-hist-u1",
		UserID:         1,
		ShareURL:       "https://pan.quark.cn/s/cap-hist",
		QuarkTmpDirFID: "shared-dir",
		PrimaryFID:     "fid-cap-hist",
		TotalBytes:     700 * 1024 * 1024,
		Status:         "cached",
		LastHeartbeat:  now - 24*3600,
		CreatedAt:      now - 24*3600,
	})
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess-cap-hist-u2",
		UserID:         2,
		ShareURL:       "https://pan.quark.cn/s/cap-hist",
		QuarkTmpDirFID: "shared-dir",
		PrimaryFID:     "fid-cap-hist",
		TotalBytes:     700 * 1024 * 1024,
		Status:         "cached",
		LastHeartbeat:  now - 10*3600,
		CreatedAt:      now - 10*3600,
	})

	// 另加一个 200MB 非历史缓存（总计去重后 900MB <= 1GB，不应触发淘汰）
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess-cap-small",
		UserID:         3,
		ShareURL:       "https://pan.quark.cn/s/cap-small",
		QuarkTmpDirFID: "small-dir",
		PrimaryFID:     "fid-cap-small",
		TotalBytes:     200 * 1024 * 1024,
		Status:         "cached",
		LastHeartbeat:  now - 7200,
		CreatedAt:      now - 7200,
	})

	svc.SweepExpired(ctx)
	if s, _ := db.GetPreviewSession(ctx, "sess-cap-small"); s.Status != "cached" {
		t.Fatalf("expected deduplicated 900MB <= 1GB not evicted, got %+v", s)
	}

	// 再加一个 700MB 非历史缓存（总计去重后 1.6GB > 1GB，优先淘汰最老无历史 Tier 1: sess-cap-small，随后仍超 1GB 再淘汰 sess-cap-nonhist）
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess-cap-nonhist",
		UserID:         1,
		ShareURL:       "https://pan.quark.cn/s/cap-nonhist",
		QuarkTmpDirFID: "nonhist-dir",
		PrimaryFID:     "fid-cap-nonhist",
		TotalBytes:     700 * 1024 * 1024,
		Status:         "cached",
		LastHeartbeat:  now - 3600,
		CreatedAt:      now - 3600,
	})

	statsBefore := svc.GetPreviewCachePoolStats(ctx)
	if statsBefore.TotalBytes != 1600*1024*1024 {
		t.Fatalf("expected deduplicated TotalBytes=1600MB, got %d", statsBefore.TotalBytes)
	}

	svc.SweepExpired(ctx)

	small, _ := db.GetPreviewSession(ctx, "sess-cap-small")
	nonHist, _ := db.GetPreviewSession(ctx, "sess-cap-nonhist")
	hist, _ := db.GetPreviewSession(ctx, "sess-cap-hist-u1")
	if small == nil || small.Status != "destroyed" {
		t.Fatalf("expected oldest Tier 1 session evicted first, got %+v", small)
	}
	if nonHist == nil || nonHist.Status != "destroyed" {
		t.Fatalf("expected second Tier 1 session evicted to get below 1GB, got %+v", nonHist)
	}
	if hist == nil || hist.Status != "cached" {
		t.Fatalf("expected Tier 2 history session preserved once <= 1GB, got %+v", hist)
	}

	statsAfter := svc.GetPreviewCachePoolStats(ctx)
	if statsAfter.TotalBytes != 700*1024*1024 || statsAfter.HistoryCachedCount != 2 || statsAfter.HistoryCachedBytes != 700*1024*1024 {
		t.Fatalf("unexpected deduplicated statsAfter: %+v", statsAfter)
	}

	// 若 shared-dir 上另有一个 active 会话，即使再新增无历史 cached 会话 sharing shared-dir，也不应单独销毁该 cached 会话（释放 0 字节）
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess-cap-active-on-shared",
		UserID:         4,
		ShareURL:       "https://pan.quark.cn/s/cap-hist",
		QuarkTmpDirFID: "shared-dir",
		PrimaryFID:     "fid-cap-hist",
		TotalBytes:     700 * 1024 * 1024,
		Status:         "active",
		LastHeartbeat:  now - 60,
		CreatedAt:      now - 60,
	})
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess-cap-evict-other",
		UserID:         5,
		ShareURL:       "https://pan.quark.cn/s/cap-other",
		QuarkTmpDirFID: "other-dir",
		PrimaryFID:     "fid-cap-other",
		TotalBytes:     400 * 1024 * 1024,
		Status:         "cached",
		LastHeartbeat:  now - 100,
		CreatedAt:      now - 100,
	})
	svc.SweepExpired(ctx)
	if sOther, _ := db.GetPreviewSession(ctx, "sess-cap-evict-other"); sOther.Status != "destroyed" {
		t.Fatalf("expected other-dir evicted when shared-dir has active session, got %+v", sOther)
	}
	if sHistU1, _ := db.GetPreviewSession(ctx, "sess-cap-hist-u1"); sHistU1.Status != "cached" {
		t.Fatalf("expected shared-dir cached session kept while active session exists on shared-dir, got %+v", sHistU1)
	}
}
