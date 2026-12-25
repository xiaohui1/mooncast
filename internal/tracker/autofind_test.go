package tracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"mooncast/internal/database"
	"mooncast/internal/pansou"
	"mooncast/internal/quark"
)

type staticSourceSearcher struct {
	queries []string
	out     *pansou.SearchOutput
	err     error
}

func (s *staticSourceSearcher) SearchQuark(_ context.Context, keyword string, forceRefresh, verifyLinks bool) (*pansou.SearchOutput, error) {
	s.queries = append(s.queries, keyword)
	if s.err != nil {
		return nil, s.err
	}
	return s.out, nil
}

func TestAutoHealDeadShareOnlyAddsMissingEpisodes(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open failed: %v", err)
	}
	defer db.Close()

	srv := newMockQuarkServer()
	srv.deadShares["oldsrc"] = "好友已取消了分享"
	srv.shareTitles["newsrc"] = "测试剧集"
	srv.cloudDirs["target_root_fid"] = []mockCloudNode{
		{FID: "old_e1", FileName: "测试剧集.S01E01.4K.mkv", Size: 1001, FileType: 1, PdirFID: "target_root_fid"},
		{FID: "old_e2", FileName: "测试剧集.S01E02.4K.mkv", Size: 1002, FileType: 1, PdirFID: "target_root_fid"},
	}
	for i := 1; i <= 4; i++ {
		srv.addShareDir("0", mockShareEntry{
			FID:      fmt.Sprintf("new_ep_%d", i),
			FileName: fmt.Sprintf("测试剧集.S01E%02d.4K.mkv", i),
			Size:     int64(2000 + i),
			FileType: 1,
			Token:    fmt.Sprintf("new_tk_%d", i),
		})
	}

	qClient, err := quark.NewClient(db, nil)
	if err != nil {
		t.Fatalf("quark.NewClient failed: %v", err)
	}
	_ = qClient.SetCookie(ctx, "test=1")
	qClient.SetHTTPClient(&http.Client{Transport: srv})

	itemID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 1, MediaType: "tv", Title: "测试剧集", QuarkDirFID: "target_root_fid",
		ShareURL: "https://pan.quark.cn/s/oldsrc",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}
	subID, err := db.UpsertSubscription(ctx, &database.TVSubscription{
		UserID:       1,
		MediaItemID:  itemID,
		TaskName:     "测试剧集",
		ShareURL:     "https://pan.quark.cn/s/oldsrc",
		TargetDirFID: "target_root_fid",
		TargetPath:   "/MoonCast_Library/TV/TestShow",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription failed: %v", err)
	}

	searcher := &staticSourceSearcher{
		out: &pansou.SearchOutput{Items: []pansou.SearchItem{
			{URL: "https://pan.quark.cn/s/newsrc", Title: "测试剧集 4K 更新至04集", Verified: true},
		}},
	}
	if err := db.SetSetting(ctx, "track_auto_find_enabled", "1"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}
	sched := NewScheduler(db, qClient, nil, nil)
	sched.SetSourceSearcher(searcher)

	res, err := sched.RunOne(ctx, subID)
	if err != nil {
		t.Fatalf("RunOne auto-heal failed: %v", err)
	}
	if res.AddedCount != 2 {
		t.Fatalf("expected only 2 missing episodes added, got %d (%v)", res.AddedCount, res.AddedFiles)
	}
	if len(searcher.queries) == 0 || searcher.queries[0] != "测试剧集" {
		t.Fatalf("expected search query 测试剧集, got %v", searcher.queries)
	}

	srv.mu.Lock()
	saveCalls := srv.saveCalls
	rootFiles := append([]mockCloudNode(nil), srv.cloudDirs["target_root_fid"]...)
	srv.mu.Unlock()
	if saveCalls != 1 {
		t.Fatalf("expected 1 incremental save call, got %d", saveCalls)
	}
	if len(rootFiles) != 4 {
		t.Fatalf("expected 4 videos in existing target folder after increment, got %d", len(rootFiles))
	}

	updatedSub, err := db.GetSubscription(ctx, subID)
	if err != nil || updatedSub == nil {
		t.Fatalf("GetSubscription failed: %v", err)
	}
	if updatedSub.ShareURL != "https://pan.quark.cn/s/newsrc" {
		t.Fatalf("expected subscription to bind new source, got %q", updatedSub.ShareURL)
	}
	if !updatedSub.Enabled {
		t.Fatalf("expected subscription stay enabled after auto-heal")
	}
	if !strings.Contains(updatedSub.LastStatus, "已自动换源并更新 2 集") {
		t.Fatalf("unexpected auto-heal status: %q", updatedSub.LastStatus)
	}
	updatedItem, err := db.GetMediaItem(ctx, itemID)
	if err != nil || updatedItem == nil {
		t.Fatalf("GetMediaItem failed: %v", err)
	}
	if updatedItem.ShareURL != "https://pan.quark.cn/s/newsrc" || updatedItem.QuarkDirFID != "target_root_fid" {
		t.Fatalf("unexpected media item after auto-heal: share=%q dir=%q", updatedItem.ShareURL, updatedItem.QuarkDirFID)
	}
	eps, err := db.ListMediaEpisodes(ctx, itemID)
	if err != nil {
		t.Fatalf("ListMediaEpisodes failed: %v", err)
	}
	if len(eps) != 4 {
		t.Fatalf("expected 4 episodes in DB after auto-heal, got %d", len(eps))
	}
}

func TestAutoHealDeadShareNoCandidateStatusAndToggle(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open failed: %v", err)
	}
	defer db.Close()

	srv := newMockQuarkServer()
	srv.deadShares["oldsrc"] = "好友已取消了分享"
	qClient, err := quark.NewClient(db, nil)
	if err != nil {
		t.Fatalf("quark.NewClient failed: %v", err)
	}
	_ = qClient.SetCookie(ctx, "test=1")
	qClient.SetHTTPClient(&http.Client{Transport: srv})

	itemID, _ := db.InsertMediaItem(ctx, &database.MediaItem{UserID: 1, MediaType: "tv", Title: "测试剧集"})
	subID, err := db.UpsertSubscription(ctx, &database.TVSubscription{
		UserID:       1,
		MediaItemID:  itemID,
		TaskName:     "测试剧集",
		ShareURL:     "https://pan.quark.cn/s/oldsrc",
		TargetDirFID: "target_root_fid",
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("UpsertSubscription failed: %v", err)
	}

	if err := db.SetSetting(ctx, "track_auto_find_enabled", "1"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}
	sched := NewScheduler(db, qClient, nil, nil)
	sched.SetSourceSearcher(&staticSourceSearcher{out: &pansou.SearchOutput{}})
	_, err = sched.RunOne(ctx, subID)
	if err == nil || !errors.Is(err, ErrShareInvalid) {
		t.Fatalf("expected ErrShareInvalid when auto-find finds nothing, got %v", err)
	}
	sub, _ := db.GetSubscription(ctx, subID)
	if sub == nil || !sub.Enabled {
		t.Fatalf("expected enabled subscription kept for next auto-find retry, got %+v", sub)
	}
	if !strings.Contains(sub.LastStatus, "自动找源未找到可用新源") {
		t.Fatalf("unexpected status when auto-find finds nothing: %q", sub.LastStatus)
	}

	// 关闭自动找源后回到旧的暂停等待手动换源逻辑
	if err := db.SetSetting(ctx, "track_auto_find_enabled", "0"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}
	_, err = sched.RunOne(ctx, subID)
	if err == nil || !errors.Is(err, ErrShareInvalid) {
		t.Fatalf("expected ErrShareInvalid with auto-find disabled, got %v", err)
	}
	sub, _ = db.GetSubscription(ctx, subID)
	if sub == nil || sub.Enabled {
		t.Fatalf("expected subscription paused when auto-find disabled, got %+v", sub)
	}
	if sub.LastStatus != "源链接已失效，请换源续追" {
		t.Fatalf("unexpected legacy dead-source status: %q", sub.LastStatus)
	}
}

func TestCandidateAcceptableRules(t *testing.T) {
	existing := newEpisodeState()
	existing.videos = 2
	existing.addEpisode(1, 1)
	existing.addEpisode(1, 2)

	subset := newEpisodeState()
	subset.videos = 1
	subset.addEpisode(1, 1)
	if candidateAcceptable(autoFindModeDead, subset, existing, subset.missingCount(existing)) {
		t.Fatalf("dead-heal must reject a subset source that only covers E01")
	}

	same := newEpisodeState()
	same.videos = 2
	same.addEpisode(1, 1)
	same.addEpisode(1, 2)
	if !candidateAcceptable(autoFindModeDead, same, existing, same.missingCount(existing)) {
		t.Fatalf("dead-heal should accept a full replacement covering E01-E02")
	}
	if candidateAcceptable(autoFindModeProactive, same, existing, same.missingCount(existing)) {
		t.Fatalf("proactive auto-find must not switch when there is no missing episode")
	}

	newer := newEpisodeState()
	newer.videos = 4
	for i := 1; i <= 4; i++ {
		newer.addEpisode(1, i)
	}
	if !candidateAcceptable(autoFindModeDead, newer, existing, newer.missingCount(existing)) {
		t.Fatalf("dead-heal should accept newer source")
	}
	if !candidateAcceptable(autoFindModeProactive, newer, existing, newer.missingCount(existing)) {
		t.Fatalf("proactive auto-find should accept source with new episodes")
	}

	wrongSeason := newEpisodeState()
	wrongSeason.videos = 2
	wrongSeason.addEpisode(2, 1)
	wrongSeason.addEpisode(2, 2)
	if candidateAcceptable(autoFindModeDead, wrongSeason, existing, wrongSeason.missingCount(existing)) {
		t.Fatalf("auto-find must reject a candidate from another season")
	}
}

func TestTitleMatchHelpers(t *testing.T) {
	keys := expectedNameKeys("凡人修仙传", "测试剧集 第二季")
	if !titleMatchesAny("凡人修仙传 4K 60帧 更新至120集", keys) {
		t.Fatalf("expected exact show name in search title to match")
	}
	if !titleMatchesAny("凡人修仙传第二季 4K", keys) {
		t.Fatalf("expected base show name match")
	}
	if titleMatchesAny("完全无关的综艺 2026", keys) {
		t.Fatalf("unrelated title should not match")
	}
	if got := cleanSearchQuery("测试剧集 第二季 (2026) 4K 更新至10集"); got != "测试剧集" {
		t.Fatalf("unexpected cleaned query: %q", got)
	}
}
