package tracker

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/quark"
)

func TestIsDeadShareError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{ErrShareInvalid, true},
		{fmt.Errorf("wrapped: %w", ErrShareInvalid), true},
		{errors.New("夸克接口异常 (41012): 好友已取消了分享"), true},
		{errors.New("分享链接已失效"), true},
		{errors.New("分享已取消"), true},
		{errors.New("文件不存在或已失效"), true},
		{errors.New("HTTP 404 Not Found"), true},
		{errors.New("context deadline exceeded"), false},
	}
	for _, tc := range cases {
		if got := IsDeadShareError(tc.err); got != tc.want {
			t.Fatalf("IsDeadShareError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestIsDolbyVision(t *testing.T) {
	positives := []string{
		"S01E01 杜比视界 4K.mp4",
		"S01E01 杜比世界 4K.mp4",
		"杜比/S01E01.mp4",
		"4K 杜比.mp4",
		"4K DV.mp4",
		"Show.S01E01.Dolby.Vision.2160p.mkv",
		"Show.S01E01.DolbyVision.2160p.mkv",
		"Show S01E01 Dolby Vision.mp4",
		"Show.S01E01.DV.2160p.mp4",
		"Show_DV_2160p.mp4",
		"[DV] Show E01.mp4",
		"Season 1 (DoVi)",
		"Show.S01E01.DoVi.2160p.mkv",
	}
	for _, s := range positives {
		if !IsDolbyVision(s) {
			t.Fatalf("expected IsDolbyVision(%q) == true", s)
		}
	}

	negatives := []string{
		"Show.S01E01.2160p.WEB-DL.H265.DDP5.1.mp4",
		"Show.S01E01.4K.60fps.DD+.mp4",
		"Show.S01E01.4K.Dolby.Atmos.DDP5.1.mp4",
		"HDR10&杜比全景声国英双音轨.mkv",
		"4K 杜比音效 杜比环绕.mp4",
		"Show.S01E01.Dolby TrueHD.mp4",
		"Show.S01E01.DVDRip.mp4",
		"Show.S01E01.4K.60Hz.HQ.mp4",
	}
	for _, s := range negatives {
		if IsDolbyVision(s) {
			t.Fatalf("expected IsDolbyVision(%q) == false", s)
		}
	}
}

func TestQualityPriority(t *testing.T) {
	p4K60HQ := QualityPriority("4K 60Hz 高码率 S01E01.mp4")
	p4K60 := QualityPriority("4K 60fps S01E01.mp4")
	p4KHQ := QualityPriority("4K 原盘 S01E01.mp4")
	p4KHDR := QualityPriority("4K HDR S01E01.mp4")
	p4K := QualityPriority("2160p S01E01.mp4")
	p1080 := QualityPriority("1080p S01E01.mp4")
	pOther := QualityPriority("S01E01.mp4")
	pDV := QualityPriority("4K 60fps 杜比视界 S01E01.mp4")

	if !(p4K60HQ > p4K60 && p4K60 > p4KHQ && p4KHQ > p4KHDR && p4KHDR > p4K && p4K > p1080 && p1080 > pOther && pOther > pDV) {
		t.Fatalf("unexpected priority order: 4K60HQ=%d 4K60=%d 4KHQ=%d 4KHDR=%d 4K=%d 1080=%d other=%d DV=%d",
			p4K60HQ, p4K60, p4KHQ, p4KHDR, p4K, p1080, pOther, pDV)
	}
}

func TestSelectTrackCandidates(t *testing.T) {
	// 1. 混合资源：过滤杜比视界，并按 4K 60Hz 高码率 > 4K 60Hz > 4K 排序
	mixed := []quark.ShareFileItem{
		{FID: "dv1", RelPath: "杜比视界", FileName: "S01E01.DV.2160p.mp4", IsVideo: true},
		{FID: "4k1", RelPath: "4K", FileName: "S01E01.2160p.DDP5.1.mp4", IsVideo: true},
		{FID: "4k60", RelPath: "4K_60fps", FileName: "S01E01.4K.60fps.mp4", IsVideo: true},
		{FID: "4k60hq", RelPath: "4K_60Hz_高码", FileName: "S01E01.4K.60Hz.HQ.mp4", IsVideo: true},
		{FID: "sub1", RelPath: "", FileName: "S01E01.srt", IsVideo: false},
	}
	got := selectTrackCandidates(mixed, "", nil)
	if len(got) != 3 {
		t.Fatalf("expected 3 non-Dolby video candidates, got %d (%+v)", len(got), got)
	}
	if got[0].FID != "4k60hq" || got[1].FID != "4k60" || got[2].FID != "4k1" {
		t.Fatalf("unexpected priority order: %+v", got)
	}

	// 2. 纯杜比分享兜底：100% 为杜比时不返回空切片
	pureDV := []quark.ShareFileItem{
		{FID: "dv1", RelPath: "杜比视界", FileName: "S01E01.DV.2160p.mp4", IsVideo: true},
		{FID: "dv2", RelPath: "杜比视界", FileName: "S01E02.Dolby.Vision.2160p.mp4", IsVideo: true},
	}
	gotDV := selectTrackCandidates(pureDV, "", nil)
	if len(gotDV) != 2 {
		t.Fatalf("expected pure-Dolby fallback to keep 2 items, got %d", len(gotDV))
	}

	// 3. 显式指定杜比子目录时不过滤
	gotExplicit := selectTrackCandidates(mixed, "杜比视界", nil)
	if len(gotExplicit) != 1 || gotExplicit[0].FID != "dv1" {
		t.Fatalf("expected explicit subPrefix to keep Dolby item, got %+v", gotExplicit)
	}

	// 4. 同档位非杜比 4K HDR 候选按单集 Size 从大到小优先保留（且过滤 Season 1 (DoVi)）
	sameTier := []quark.ShareFileItem{
		{FID: "dovi", RelPath: "Season 1 (DoVi)", FileName: "S01E01.DoVi.2160p.mkv", IsVideo: true, Size: 8 << 30},
		{FID: "hdr_small", RelPath: "4K_HDR", FileName: "S01E01.4K.HDR.mkv", IsVideo: true, Size: 2 << 30},
		{FID: "hdr_large", RelPath: "4K_HDR_HQ", FileName: "S01E01.4K.HDR.mkv", IsVideo: true, Size: 5 << 30},
		{FID: "hdr_mid", RelPath: "4K_HDR_MID", FileName: "S01E01.4K.HDR.mkv", IsVideo: true, Size: 3 << 30},
	}
	gotSame := selectTrackCandidates(sameTier, "", nil)
	if len(gotSame) != 3 {
		t.Fatalf("expected 3 non-DoVi candidates, got %d (%+v)", len(gotSame), gotSame)
	}
	if gotSame[0].FID != "hdr_large" || gotSame[1].FID != "hdr_mid" || gotSame[2].FID != "hdr_small" {
		t.Fatalf("expected descending size order [hdr_large, hdr_mid, hdr_small], got %+v", gotSame)
	}
}

func TestDedupeTrackCandidates(t *testing.T) {
	candidates := selectTrackCandidates([]quark.ShareFileItem{
		{FID: "e1_1080", RelPath: "1080p", FileName: "Show.S01E01.1080p.mp4", IsVideo: true, Size: 1 << 30},
		{FID: "e1_4k", RelPath: "4K", FileName: "Show.S01E01.2160p.mp4", IsVideo: true, Size: 3 << 30},
		{FID: "e1_dup_name", RelPath: "4K_bak", FileName: "Show.S01E01.2160p.mp4", IsVideo: true, Size: 2 << 30},
		{FID: "e2_small", RelPath: "4K", FileName: "Show.S01E02.2160p.mp4", IsVideo: true, Size: 2 << 30},
		{FID: "e2_large", RelPath: "4K_HQ", FileName: "Show.S01E02.2160p.mp4", IsVideo: true, Size: 4 << 30},
		{FID: "sp1", RelPath: "SP", FileName: "Special_Trailer.mp4", IsVideo: true, Size: 100 << 20},
		{FID: "sp2", RelPath: "SP2", FileName: "Special_Trailer.mp4", IsVideo: true, Size: 90 << 20},
	}, "", nil)

	got := dedupeTrackCandidates(candidates, "", nil, nil, nil)
	if len(got) != 3 {
		t.Fatalf("expected 3 deduped candidates (E01, E02, Trailer), got %d (%+v)", len(got), got)
	}
	if got[0].FID != "e2_large" || got[1].FID != "e1_4k" || got[2].FID != "sp1" {
		t.Fatalf("unexpected deduped candidates: %+v", got)
	}

	// 验证传入已有集合时跳过已存在的集数和文件名
	existingRootNames := map[string]struct{}{"Special_Trailer.mp4": {}}
	existingEpKeys := map[string]struct{}{"S01E01": {}}
	gotIncremental := dedupeTrackCandidates(candidates, "", nil, existingEpKeys, existingRootNames)
	if len(gotIncremental) != 1 || gotIncremental[0].FID != "e2_large" {
		t.Fatalf("expected only e2_large for incremental dedupe, got %+v", gotIncremental)
	}
}

func TestDatabaseReplaceSourceHelpers(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("database.Open failed: %v", err)
	}
	defer db.Close()

	itemID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID:       1,
		MediaType:    "tv",
		Title:        "测试剧集",
		QuarkDirFID:  "old_dir_fid",
		ShareURL:     "https://pan.quark.cn/s/old",
		SharePwd:     "1111",
		ShareSubPath: "old_sub",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}

	_, err = db.InsertMediaEpisode(ctx, &database.MediaEpisode{
		MediaItemID: itemID,
		SeasonNum:   1,
		EpisodeNum:  1,
		Title:       "第 1 集",
		QuarkFID:    "old_ep1",
		FileName:    "S01E01.mp4",
	})
	if err != nil {
		t.Fatalf("InsertMediaEpisode failed: %v", err)
	}

	mediaKey := fmt.Sprintf("lib:%d", itemID)
	if err := db.UpsertSubtitleBinding(ctx, &database.SubtitleBinding{
		UserID:       1,
		MediaKey:     mediaKey,
		VideoFID:     "old_ep1",
		SubtitleFID:  "old_sub1",
		SubtitleName: "S01E01.srt",
		Source:       "quark",
	}); err != nil {
		t.Fatalf("UpsertSubtitleBinding failed: %v", err)
	}

	// 验证 UpdateMediaItemSourceAndDir
	if err := db.UpdateMediaItemSourceAndDir(ctx, itemID, "https://pan.quark.cn/s/new", "2222", "new_sub", "new_dir_fid"); err != nil {
		t.Fatalf("UpdateMediaItemSourceAndDir failed: %v", err)
	}
	gotItem, err := db.GetMediaItem(ctx, itemID)
	if err != nil || gotItem == nil {
		t.Fatalf("GetMediaItem failed: %v", err)
	}
	if gotItem.ShareURL != "https://pan.quark.cn/s/new" || gotItem.SharePwd != "2222" || gotItem.ShareSubPath != "new_sub" || gotItem.QuarkDirFID != "new_dir_fid" {
		t.Fatalf("unexpected updated item: %+v", gotItem)
	}

	// 验证 DeleteMediaEpisodesByItem
	if err := db.DeleteMediaEpisodesByItem(ctx, itemID); err != nil {
		t.Fatalf("DeleteMediaEpisodesByItem failed: %v", err)
	}
	eps, err := db.ListMediaEpisodes(ctx, itemID)
	if err != nil {
		t.Fatalf("ListMediaEpisodes failed: %v", err)
	}
	if len(eps) != 0 {
		t.Fatalf("expected 0 episodes after DeleteMediaEpisodesByItem, got %d", len(eps))
	}

	// 验证 DeleteSubtitleBindingsByMediaKey
	if err := db.DeleteSubtitleBindingsByMediaKey(ctx, 1, mediaKey); err != nil {
		t.Fatalf("DeleteSubtitleBindingsByMediaKey failed: %v", err)
	}
	binding, err := db.GetSubtitleBinding(ctx, 1, mediaKey, "old_ep1")
	if err != nil {
		t.Fatalf("GetSubtitleBinding failed: %v", err)
	}
	if binding != nil {
		t.Fatalf("expected nil subtitle binding after delete, got %+v", binding)
	}
}

func TestQuarkInvalidateDirCache(t *testing.T) {
	c, err := quark.NewClient(nil, nil)
	if err != nil {
		t.Fatalf("quark.NewClient failed: %v", err)
	}
	c.InvalidateDirCache("/MoonCast_Library/TV/测试剧集")
	c.InvalidateDirCache("MoonCast_Library/TV/测试剧集/")
	c.InvalidateDirCache("")
}

func TestDedupeTrackCandidatesMultiSeasonAndSpecial(t *testing.T) {
	candidates := []quark.ShareFileItem{
		{FID: "s1e1", RelPath: "Season 1/01.mp4", FileName: "01.mp4", IsVideo: true, Size: 2 << 30},
		{FID: "s2e1", RelPath: "Season 2/01.mp4", FileName: "01.mp4", IsVideo: true, Size: 2 << 30},
		{FID: "s2e1_unique", RelPath: "Season 2/E01.mp4", FileName: "E01.mp4", IsVideo: true, Size: 2 << 30},
		{FID: "sp_pilot", RelPath: "Season 1/先导片.mp4", FileName: "先导片.mp4", IsVideo: true, Size: 500 << 20},
		{FID: "sp_bts", RelPath: "Season 1/花絮SP01.mp4", FileName: "花絮SP01.mp4", IsVideo: true, Size: 400 << 20},
		{FID: "s1e1_named", RelPath: "Season 1/Show.S01E01.mp4", FileName: "Show.S01E01.mp4", IsVideo: true, Size: 1 << 30},
	}

	// s1e1 and s1e1_named share S01E01; s2e1 ("Season 2/01.mp4") has distinct subdir and key S02E01 so it is kept,
	// while s2e1_unique ("Season 2/E01.mp4") collides on S02E01 with s2e1.
	// sp_pilot and sp_bts have ep=0 so they do NOT collide with S01E01 or each other.
	got := dedupeTrackCandidates(candidates, "", nil, nil, nil)
	if len(got) != 4 {
		t.Fatalf("expected 4 candidates (s1e1, s2e1, sp_pilot, sp_bts), got %d (%+v)", len(got), got)
	}
	if got[0].FID != "s1e1" || got[1].FID != "s2e1" || got[2].FID != "sp_pilot" || got[3].FID != "sp_bts" {
		t.Fatalf("unexpected candidates: %+v", got)
	}

	// If S02E01 already exists in library, Season 2/E01.mp4 is skipped while Season 1/E01.mp4 is kept
	existingEpKeys := map[string]struct{}{"S02E01": {}}
	got2 := dedupeTrackCandidates([]quark.ShareFileItem{
		{FID: "s2", RelPath: "Season 2/E01.mp4", FileName: "E01.mp4", IsVideo: true},
		{FID: "s1", RelPath: "Season 1/E01.mp4", FileName: "E01.mp4", IsVideo: true},
	}, "", nil, existingEpKeys, nil)
	if len(got2) != 1 || got2[0].FID != "s1" {
		t.Fatalf("expected only Season 1 E01 kept, got %+v", got2)
	}
}

func TestShouldRunNowRespectsEnabledFlag(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	sched := NewScheduler(db, nil, nil, nil)
	matchTime := time.Date(2026, 5, 1, 3, 0, 0, 0, time.Local)

	if !sched.shouldRunNow(ctx, matchTime) {
		t.Fatalf("expected default track_schedule_enabled=1 to allow 03:00 run")
	}

	_ = db.SetSetting(ctx, "track_schedule_enabled", "0")
	if sched.shouldRunNow(ctx, matchTime) {
		t.Fatalf("expected track_schedule_enabled=0 to disable run")
	}

	_ = db.SetSetting(ctx, "track_schedule_enabled", "false")
	if sched.shouldRunNow(ctx, matchTime) {
		t.Fatalf("expected track_schedule_enabled=false to disable run")
	}

	_ = db.SetSetting(ctx, "track_schedule_enabled", "1")
	if !sched.shouldRunNow(ctx, matchTime) {
		t.Fatalf("expected track_schedule_enabled=1 to re-enable run")
	}
}
