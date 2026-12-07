package pansou

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchSingleflightAndGlobalCap(t *testing.T) {
	f := NewFacade(nil, "", nil)

	// 1. 10 个并发搜同一个词，只真正执行 1 次
	var hits atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := f.runGuardedSearch(context.Background(), "两京十五日", false, true, func(ctx context.Context) (*SearchOutput, error) {
				hits.Add(1)
				time.Sleep(80 * time.Millisecond)
				return &SearchOutput{Stats: SearchStats{Total: 7}}, nil
			})
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if out == nil || out.Stats.Total != 7 {
				t.Errorf("unexpected output: %+v", out)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight 1 execution, got %d", got)
	}

	// 2. 全站并发硬顶 = 6：6 个不同词阻塞执行时，第 7 个不同词立刻返回 ErrSearchBusy
	release := make(chan struct{})
	started := make(chan struct{}, maxGlobalInflightSearch)
	var wg2 sync.WaitGroup
	for i := 0; i < maxGlobalInflightSearch; i++ {
		kw := fmt.Sprintf("kw_%d", i)
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			_, _ = f.runGuardedSearch(context.Background(), kw, false, true, func(ctx context.Context) (*SearchOutput, error) {
				started <- struct{}{}
				<-release
				return &SearchOutput{}, nil
			})
		}()
	}
	for i := 0; i < maxGlobalInflightSearch; i++ {
		<-started
	}

	_, err7 := f.runGuardedSearch(context.Background(), "kw_overflow", false, true, func(ctx context.Context) (*SearchOutput, error) {
		return &SearchOutput{}, nil
	})
	if !errors.Is(err7, ErrSearchBusy) {
		t.Fatalf("expected ErrSearchBusy on 7th concurrent distinct keyword, got %v", err7)
	}

	close(release)
	wg2.Wait()
}

func TestAnalyzeTagsAndScoreQualityPriority(t *testing.T) {
	now := time.Now()
	_, score4K60HQ := analyzeTagsAndScore("测试剧集 4K 60Hz 高码率", "", now)
	_, score4K60 := analyzeTagsAndScore("测试剧集 4K 60fps", "", now)
	_, score4KHDR := analyzeTagsAndScore("测试剧集 4K HDR", "", now)
	_, score4KPlain := analyzeTagsAndScore("测试剧集 4K", "", now)
	tagsDV, scorePureDV := analyzeTagsAndScore("测试剧集 4K 杜比视界", "", now)
	tagsDDP, scoreDDP := analyzeTagsAndScore("测试剧集 4K DDP5.1", "", now)
	tagsAtmos, scoreAtmos := analyzeTagsAndScore("测试电影 4K HDR10&杜比全景声国英双音轨", "", now)
	tagsDolbyWorld, _ := analyzeTagsAndScore("测试剧集 4K 杜比世界", "", now)
	tagsDolbyShort, _ := analyzeTagsAndScore("测试剧集 4K 杜比", "", now)
	tagsDVShort, _ := analyzeTagsAndScore("测试剧集 4K DV", "", now)

	if !(score4K60HQ > score4K60 && score4K60 > score4KHDR && score4KHDR > score4KPlain && score4KPlain > scorePureDV) {
		t.Fatalf("unexpected score ranking: 4K60HQ=%d, 4K60=%d, 4KHDR=%d, 4K=%d, pureDV=%d",
			score4K60HQ, score4K60, score4KHDR, score4KPlain, scorePureDV)
	}
	hasTag := func(tags []string, target string) bool {
		for _, tg := range tags {
			if tg == target {
				return true
			}
		}
		return false
	}
	if !hasTag(tagsDV, "杜比") || !hasTag(tagsDolbyWorld, "杜比") || !hasTag(tagsDolbyShort, "杜比") || !hasTag(tagsDVShort, "杜比") {
		t.Fatalf("expected 杜比 display tag on Dolby Vision items, got dv=%v world=%v short=%v dvShort=%v",
			tagsDV, tagsDolbyWorld, tagsDolbyShort, tagsDVShort)
	}
	if hasTag(tagsDDP, "杜比") {
		t.Fatalf("DDP5.1 audio tag must not be tagged/penalized as 杜比, got %v", tagsDDP)
	}
	if hasTag(tagsAtmos, "杜比") {
		t.Fatalf("杜比全景声 audio tag must not be tagged/penalized as 杜比, got %v", tagsAtmos)
	}
	if scoreDDP != score4KPlain {
		t.Fatalf("expected DDP5.1 score %d to equal plain 4K %d", scoreDDP, score4KPlain)
	}
	if scoreAtmos != score4KHDR {
		t.Fatalf("expected HDR10+杜比全景声 score %d to equal 4K HDR %d", scoreAtmos, score4KHDR)
	}
}

func TestExtractEpisodeCount(t *testing.T) {
	cases := []struct {
		title        string
		wantCount    int
		wantComplete bool
	}{
		{
			title:        "两京十五日 (2026) 4K高码率【4K.HDR.60fps】【内封简中】【更10集】【剧情",
			wantCount:    10,
			wantComplete: false,
		},
		{
			title:        "两京十五日 (2026)【4K.HDR.60fps】【内封简中】【更16集】【剧情/古装】",
			wantCount:    16,
			wantComplete: false,
		},
		{
			title:        "两京十五日 更新至12集 4K HDR 高码率",
			wantCount:    12,
			wantComplete: false,
		},
		{
			title:        "两京十五日 更新至10集（共40集）",
			wantCount:    10,
			wantComplete: false,
		},
		{
			title:        "两京十五日 更10集/全40集 4K",
			wantCount:    10,
			wantComplete: false,
		},
		{
			title:        "谷雨 全30集 4K HDR",
			wantCount:    30,
			wantComplete: true,
		},
		{
			title:        "某剧 40集全 4K 60fps",
			wantCount:    40,
			wantComplete: true,
		},
		{
			title:        "两京十五日 EP01-16 4K",
			wantCount:    16,
			wantComplete: false,
		},
		{
			title:        "两京十五日 1-14集 4K",
			wantCount:    14,
			wantComplete: false,
		},
		{
			title:        "两京十五日 第16集 4K",
			wantCount:    0,
			wantComplete: false,
		},
		{
			title:        "流浪地球2 (2023) 4K 60fps DDP5.1",
			wantCount:    0,
			wantComplete: false,
		},
	}

	for _, tc := range cases {
		gotCount, gotComplete := extractEpisodeCount(tc.title)
		if gotCount != tc.wantCount || gotComplete != tc.wantComplete {
			t.Errorf("extractEpisodeCount(%q) = (%d, %v), want (%d, %v)",
				tc.title, gotCount, gotComplete, tc.wantCount, tc.wantComplete)
		}
	}
}

func TestSearchRankingEpisodeCountFirst(t *testing.T) {
	now := time.Now()
	makeItem := func(title, dt string) SearchItem {
		epCount, _ := extractEpisodeCount(title)
		tags, score := analyzeTagsAndScore(title, "tg:test", now)
		return SearchItem{
			Title:        title,
			Datetime:     dt,
			Tags:         tags,
			Score:        score,
			EpisodeCount: epCount,
			VideoTier:    extractVideoTier(title),
		}
	}

	// 1. 集数优先：更16集 (4K HDR 60fps, 11-27) > 更12集 (4K HDR 高码) > 更10集 (4K 高码 60fps, 11-24)
	item10 := makeItem("两京十五日 (2026) 4K高码率【4K.HDR.60fps】【内封简中】【更10集】【剧情", "2026-11-24 12:00")
	item12 := makeItem("两京十五日 更新至12集 4K HDR 高码率", "2026-11-26 12:00")
	item16 := makeItem("两京十五日 (2026)【4K.HDR.60fps】【内封简中】【更16集】【剧情/古装】", "2026-11-27 12:00")

	if item16.EpisodeCount != 16 || item12.EpisodeCount != 12 || item10.EpisodeCount != 10 {
		t.Fatalf("unexpected episode counts: 16=%d 12=%d 10=%d", item16.EpisodeCount, item12.EpisodeCount, item10.EpisodeCount)
	}
	if !compareSearchItems(item16, item12) || !compareSearchItems(item12, item10) || !compareSearchItems(item16, item10) {
		t.Fatalf("expected episode count order 16 > 12 > 10")
	}

	// 2. 同集数（更16集）按画质排序：4K 60Hz 高码 > 4K 60Hz > 纯杜比
	same16HQ := makeItem("两京十五日 更16集 4K 60Hz 高码率", "2026-11-27 10:00")
	same16Mid := makeItem("两京十五日 更16集 4K 60fps", "2026-11-27 10:00")
	same16DV := makeItem("两京十五日 更16集 4K 杜比视界", "2026-11-27 10:00")
	if !compareSearchItems(same16HQ, same16Mid) || !compareSearchItems(same16Mid, same16DV) {
		t.Fatalf("expected same-episode quality order: 4K60HQ(%d) > 4K60(%d) > DV(%d)",
			same16HQ.Score, same16Mid.Score, same16DV.Score)
	}

	// 3. 电影（EpisodeCount == 0）仍按画质排序
	movieHQ := makeItem("流浪地球2 (2023) 4K 60fps 高码率", "2026-11-20 10:00")
	movieHDR := makeItem("流浪地球2 (2023) 4K HDR", "2026-11-20 10:00")
	movie1080 := makeItem("流浪地球2 (2023) 1080P", "2026-11-20 10:00")
	if movieHQ.EpisodeCount != 0 || movieHDR.EpisodeCount != 0 || movie1080.EpisodeCount != 0 {
		t.Fatalf("expected movie episode counts to be 0")
	}
	if !compareSearchItems(movieHQ, movieHDR) || !compareSearchItems(movieHDR, movie1080) {
		t.Fatalf("expected movie quality order: HQ(%d) > HDR(%d) > 1080P(%d)",
			movieHQ.Score, movieHDR.Score, movie1080.Score)
	}

	// 4. FilterAndVerify 内使用 compareSearchItems 保持集数优先（同为 verified 状态）
	checker := NewQuarkLinkChecker(nil)
	checker.setCached("id10", "", checkStateOK, "ok")
	checker.setCached("id12", "", checkStateOK, "ok")
	checker.setCached("id16", "", checkStateOK, "ok")
	item10.URL = "https://pan.quark.cn/s/id10"
	item12.URL = "https://pan.quark.cn/s/id12"
	item16.URL = "https://pan.quark.cn/s/id16"

	kept, verified, invalid := checker.FilterAndVerify(context.Background(), []SearchItem{item10, item12, item16}, 10, 2, time.Second)
	if verified != 3 || invalid != 0 || len(kept) != 3 {
		t.Fatalf("unexpected FilterAndVerify stats: kept=%d verified=%d invalid=%d", len(kept), verified, invalid)
	}
	if kept[0].EpisodeCount != 16 || kept[1].EpisodeCount != 12 || kept[2].EpisodeCount != 10 {
		t.Fatalf("expected FilterAndVerify order [16, 12, 10], got [%d, %d, %d]",
			kept[0].EpisodeCount, kept[1].EpisodeCount, kept[2].EpisodeCount)
	}
}

func TestSearchRankingVideoTierAboveAudiobook(t *testing.T) {
	now := time.Now()
	makeItem := func(title, dt string) SearchItem {
		epCount, _ := extractEpisodeCount(title)
		tags, score := analyzeTagsAndScore(title, "tg:test", now)
		return SearchItem{
			Title:        title,
			Datetime:     dt,
			Tags:         tags,
			Score:        score,
			EpisodeCount: epCount,
			VideoTier:    extractVideoTier(title),
		}
	}

	video16 := makeItem("两京十五日（2026）【4K.HDR.60fps】【内封简中】【更16集】", "2026-11-27 12:00")
	video10 := makeItem("两京十五日 4K高码率 更10集", "2026-11-24 12:00")
	ambiguous132 := makeItem("两京十五日 马伯庸 全132集", "2026-11-27 12:00")
	audiobook132 := makeItem("两京十五日 有声书 全132集", "2026-11-27 12:00")

	if video16.VideoTier != 1 || video10.VideoTier != 1 {
		t.Fatalf("expected video tier 1, got video16=%d video10=%d", video16.VideoTier, video10.VideoTier)
	}
	if ambiguous132.VideoTier != 0 {
		t.Fatalf("expected ambiguous tier 0 for %q, got %d", ambiguous132.Title, ambiguous132.VideoTier)
	}
	if audiobook132.VideoTier != -1 {
		t.Fatalf("expected non-video tier -1 for %q, got %d", audiobook132.Title, audiobook132.VideoTier)
	}

	items := []SearchItem{audiobook132, ambiguous132, video10, video16}
	sort.SliceStable(items, func(i, j int) bool {
		return compareSearchItems(items[i], items[j])
	})
	if items[0].Title != video16.Title || items[1].Title != video10.Title || items[2].Title != ambiguous132.Title || items[3].Title != audiobook132.Title {
		t.Fatalf("unexpected sorted order: got [%q, %q, %q, %q]",
			items[0].Title, items[1].Title, items[2].Title, items[3].Title)
	}
}

func TestIsRelevantSearchTitle(t *testing.T) {
	cases := []struct {
		title   string
		keyword string
		want    bool
	}{
		{"两|京|十|五|日 (2026) 4K", "两京十五日", true},
		{"复仇者联盟四部合集", "复仇者联盟 4K", true},
		{"影视更新", "两京十五日", false},
		{"11/23 今日影视更新", "两京十五日", false},
		{"疯狂动物城2 4K 60fps", "两京十五日", false},
	}
	for _, tc := range cases {
		if got := isRelevantSearchTitle(tc.title, tc.keyword); got != tc.want {
			t.Errorf("isRelevantSearchTitle(%q, %q) = %v, want %v", tc.title, tc.keyword, got, tc.want)
		}
	}
}

func TestExtractVideoTierNonVideoExtensions(t *testing.T) {
	cases := []string{
		"两京十五日.马伯庸.演播白夜剧场.2021.AAC.96kbps",
		"标题：两京十五日 [小说文学]",
	}
	for _, title := range cases {
		if got := extractVideoTier(title); got != -1 {
			t.Errorf("extractVideoTier(%q) = %d, want -1", title, got)
		}
	}
}

func TestApplyShareSizeBoostAndDoVi(t *testing.T) {
	now := time.Now()
	const gb = 1024 * 1024 * 1024

	// 1. 同为更16集：4K 高码率 [DV&HDR]（135.66 GB -> 单集约 4.24 GB）得分高于 4K.HDR.60fps（27.77 GB -> 单集约 1.73 GB）
	titleHQ := "两京十五日 4K 高码率 [DV&HDR] 更16集"
	tagsHQ, scoreHQ := analyzeTagsAndScore(titleHQ, "tg:test", now)
	epHQ, _ := extractEpisodeCount(titleHQ)
	itemHQ := SearchItem{
		Title:        titleHQ,
		Tags:         tagsHQ,
		Score:        scoreHQ,
		EpisodeCount: epHQ,
		ShareSize:    int64(13566) * gb / 100,
	}
	applyShareSizeBoost(&itemHQ)
	// 验证幂等性：重复调用不重复加分
	beforeDup := itemHQ.Score
	applyShareSizeBoost(&itemHQ)
	if itemHQ.Score != beforeDup {
		t.Fatalf("applyShareSizeBoost should be idempotent: got %d after second call, want %d", itemHQ.Score, beforeDup)
	}

	title60 := "两京十五日 4K.HDR.60fps 更16集"
	tags60, score60 := analyzeTagsAndScore(title60, "tg:test", now)
	ep60, _ := extractEpisodeCount(title60)
	item60 := SearchItem{
		Title:        title60,
		Tags:         tags60,
		Score:        score60,
		EpisodeCount: ep60,
		ShareSize:    int64(2777) * gb / 100,
	}
	applyShareSizeBoost(&item60)

	if itemHQ.Score <= item60.Score {
		t.Fatalf("expected 135.66GB [DV&HDR] score (%d) > 27.77GB 4K.HDR.60fps score (%d)", itemHQ.Score, item60.Score)
	}

	// 2. DoVi 识别
	if !rePanSouDolbyVision.MatchString("Season 1 (DoVi)") {
		t.Fatalf("expected rePanSouDolbyVision to match 'Season 1 (DoVi)'")
	}
	tagsDoVi, scoreDoVi := analyzeTagsAndScore("两京十五日 Season 1 (DoVi) 4K", "tg:test", now)
	_, scorePlain4K := analyzeTagsAndScore("两京十五日 Season 1 4K", "tg:test", now)
	hasDolbyTag := false
	for _, tg := range tagsDoVi {
		if tg == "杜比" {
			hasDolbyTag = true
			break
		}
	}
	if !hasDolbyTag || scoreDoVi >= scorePlain4K {
		t.Fatalf("expected DoVi item to get 杜比 tag and lower score (%d < %d), tags=%v", scoreDoVi, scorePlain4K, tagsDoVi)
	}
}

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (fn mockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestQuarkLinkCheckerRateLimitCooldown(t *testing.T) {
	var netCalls atomic.Int32
	checker := NewQuarkLinkChecker(nil)
	checker.http = &http.Client{
		Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
			netCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Body:       io.NopCloser(strings.NewReader(`{"status":429,"code":429,"message":"请求过于频繁"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	// 1. 单个 403 违规分享直接判 bad，绝不触发全局熔断
	checker403 := NewQuarkLinkChecker(nil)
	checker403.http = &http.Client{
		Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Body:       io.NopCloser(strings.NewReader(`{"status":403,"code":41011,"message":"该分享已违规"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	st403, _, _, _ := checker403.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/ban403a", "")
	if st403 != checkStateBad {
		t.Fatalf("expected bad on 403 copyright violation, got %s", st403)
	}
	if checker403.isRateLimited(time.Now()) {
		t.Fatalf("HTTP 403 share ban must NOT trigger global rate-limit cooldown")
	}

	// 2. 连续 2 次真正 429 后才进入冷却，冷却期内不发网络请求
	st1, _, sz1, _ := checker.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/rate429a", "")
	st2, _, sz2, _ := checker.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/rate429b", "")
	if st1 != checkStateUncertain || sz1 != 0 || st2 != checkStateUncertain || sz2 != 0 {
		t.Fatalf("expected uncertain on 429, got st1=%s st2=%s", st1, st2)
	}
	if netCalls.Load() != 2 {
		t.Fatalf("expected 2 network calls before cooldown triggers, got %d", netCalls.Load())
	}

	st3, reason3, sz3, _ := checker.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/rate429c", "")
	if st3 != checkStateUncertain || sz3 != 0 || reason3 == "" {
		t.Fatalf("expected uncertain during cooldown, got state=%s reason=%q size=%d", st3, reason3, sz3)
	}
	if netCalls.Load() != 2 {
		t.Fatalf("expected 0 extra network calls during rateLimitUntil cooldown, total=%d", netCalls.Load())
	}
}

func TestQuarkLinkCheckerVerifyBatchPagination(t *testing.T) {
	checker := NewQuarkLinkChecker(nil)
	checker.setCachedWithSize("bad1", "", checkStateBad, "失效", 0)
	checker.setCachedWithSize("ok1", "", checkStateOK, "ok", 140*1024*1024*1024)
	checker.setCachedWithSize("ok2", "", checkStateOK, "ok", 20*1024*1024*1024)
	checker.setCachedWithSize("ok3", "", checkStateOK, "ok", 10*1024*1024*1024)

	pool := []SearchItem{
		{URL: "https://pan.quark.cn/s/bad1", Title: "两京十五日 更16集 4K"},
		{URL: "https://pan.quark.cn/s/ok1", Title: "两京十五日 更16集 4K 高码率 [DV&HDR]", EpisodeCount: 16, VideoTier: 1, Score: 74},
		{URL: "https://pan.quark.cn/s/ok2", Title: "两京十五日 更16集 4K.HDR.60fps", EpisodeCount: 16, VideoTier: 1, Score: 105},
		{URL: "https://pan.quark.cn/s/ok3", Title: "两京十五日 更16集 1080P", EpisodeCount: 16, VideoTier: 1, Score: 32},
	}

	batch1, next1, ver1, inv1 := checker.VerifyBatch(context.Background(), pool, 0, 2, 4, time.Second)
	if len(batch1) != 2 || ver1 != 2 || inv1 != 1 || next1 != 3 {
		t.Fatalf("unexpected page 1: len=%d ver=%d inv=%d next=%d", len(batch1), ver1, inv1, next1)
	}
	if batch1[0].URL != "https://pan.quark.cn/s/ok1" || batch1[0].ShareSize == 0 {
		t.Fatalf("expected ok1 boosted to top, got %+v", batch1[0])
	}

	batch2, next2, ver2, inv2 := checker.VerifyBatch(context.Background(), pool, next1, 2, 4, time.Second)
	if len(batch2) != 1 || ver2 != 1 || inv2 != 0 || next2 != len(pool) {
		t.Fatalf("unexpected page 2: len=%d ver=%d inv=%d next=%d", len(batch2), ver2, inv2, next2)
	}
}

func TestSearchOptimizationReconcileAndCheckerMeta(t *testing.T) {
	// 1. reconcileEpisodeCap: 虚标更18集碰到 include_items=13 下修为 实13集；include_items=3 不下修
	now := time.Now()
	const gb = int64(1024 * 1024 * 1024)
	tags, score := analyzeTagsAndScore("两京十五日 4K更至18", "tg:test", now)
	it := SearchItem{
		Title:        "两京十五日 4K更至18",
		Tags:         tags,
		Score:        score,
		EpisodeCount: 18,
		ShareSize:    52 * gb,
	}
	applyShareSizeBoost(&it)
	reconcileEpisodeCap(&it, 13)
	if it.EpisodeCount != 13 {
		t.Fatalf("expected EpisodeCount capped to 13, got %d", it.EpisodeCount)
	}
	hasRealTag := false
	for _, tg := range it.Tags {
		if tg == "实13集" {
			hasRealTag = true
		}
		if tg == "更18集" {
			t.Fatalf("expected stale tag 更18集 to be replaced, tags=%v", it.Tags)
		}
	}
	if !hasRealTag {
		t.Fatalf("expected 实13集 tag, got %v", it.Tags)
	}
	if it.UnitSizeBytes != 4*gb {
		t.Fatalf("expected recomputed UnitSizeBytes = 4GB, got %d", it.UnitSizeBytes)
	}

	// 多季合集（8个季目录）不应被 include_items=8 误压成 8 集
	gotMulti := SearchItem{
		Title:        "权力的游戏1-8季 全73集 4K",
		SeasonSpan:   8,
		EpisodeCount: 73,
		ShareSize:    250 * gb,
	}
	reconcileEpisodeCap(&gotMulti, 8)
	if gotMulti.EpisodeCount != 73 {
		t.Fatalf("multi-season collection must NOT be capped by season folder count: got %d, want 73", gotMulti.EpisodeCount)
	}

	// 2. CheckOneWithMeta: single dir include_items=13 vs 3 subdirs include_items=3, plus share.size=0 fallback
	makeMockChecker := func(detailJSON string) *QuarkLinkChecker {
		c := NewQuarkLinkChecker(nil)
		c.http = &http.Client{
			Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"status":200,"code":0,"data":{"stoken":"tok123"}}`)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(detailJSON)),
					Header:     make(http.Header),
				}, nil
			}),
		}
		return c
	}

	c13 := makeMockChecker(`{"status":200,"code":0,"data":{"list":[{"file_name":"两京十五日","dir":true,"file_type":0,"include_items":13}],"share":{"status":1,"size":50000000000,"file_num":13},"is_expire":false}}`)
	st, _, sz, cap13 := c13.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/cap13test", "")
	if st != checkStateOK || sz != 50000000000 || cap13 != 13 {
		t.Fatalf("expected ok size=50G cap=13, got st=%s sz=%d cap=%d", st, sz, cap13)
	}

	c3 := makeMockChecker(`{"status":200,"code":0,"data":{"list":[{"file_name":"两京十五日","dir":true,"file_type":0,"include_items":3}],"share":{"status":1,"size":50000000000,"file_num":3},"is_expire":false}}`)
	_, _, _, cap3 := c3.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/cap3test", "")
	if cap3 != 0 {
		t.Fatalf("expected itemCap=0 when single dir has include_items=3 (<5), got %d", cap3)
	}

	cZeroSize := makeMockChecker(`{"status":200,"code":0,"data":{"list":[{"file_name":"ep01.mkv","dir":false,"file_type":1,"category":1,"size":2000000000},{"file_name":"ep02.mkv","dir":false,"file_type":1,"category":1,"size":3000000000}],"share":{"status":1,"size":0,"file_num":2},"is_expire":false}}`)
	stZ, _, szZ, capZ := cZeroSize.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/zerosizetest", "")
	if stZ != checkStateOK || szZ != 5000000000 || capZ != 2 {
		t.Fatalf("expected size=0 fallback sum=5000000000 cap=2, got st=%s sz=%d cap=%d", stZ, szZ, capZ)
	}
}

func TestExtractSeasonSpanAndMultiSeasonPriority(t *testing.T) {
	if got := extractSeasonSpan("权力的游戏1-8季 4K"); got != 8 {
		t.Fatalf("extractSeasonSpan 1-8季 = %d, want 8", got)
	}
	if got := extractSeasonSpan("权力的游戏 第五季 全10集"); got != 0 {
		t.Fatalf("extractSeasonSpan 第五季 全10集 = %d, want 0", got)
	}
	if got := extractSeasonSpan("权力的游戏 第五季 完结"); got != 0 {
		t.Fatalf("extractSeasonSpan 第五季 完结 = %d, want 0", got)
	}
	if got := extractSeasonSpan("权力的游戏 八季合集 4K"); got != 8 {
		t.Fatalf("extractSeasonSpan 八季合集 = %d, want 8", got)
	}
	if got := extractSeasonSpan("庆余年1-2 4K"); got != 2 {
		t.Fatalf("extractSeasonSpan 庆余年1-2 = %d, want 2", got)
	}
	if got := extractSeasonSpan("庆余年 第一季 全46集"); got != 0 {
		t.Fatalf("extractSeasonSpan 第一季 = %d, want 0", got)
	}
	if got := extractSeasonSpan("权力的游戏 S01-S08 全八季"); got != 8 {
		t.Fatalf("extractSeasonSpan S01-S08 全八季 = %d, want 8", got)
	}
	if got := extractSeasonSpan("复仇者联盟1-4部 4K"); got != 0 {
		t.Fatalf("extractSeasonSpan 1-4部 must be 0, got %d", got)
	}
	if got := extractSeasonSpan("复仇者联盟1-4 4K（2026）蓝光原盘REMUX"); got != 0 {
		t.Fatalf("extractSeasonSpan 复仇者联盟1-4 must be 0, got %d", got)
	}
	if got := extractSeasonSpan("两京十五日 1-14 4K"); got != 0 {
		t.Fatalf("extractSeasonSpan 两京十五日 1-14 must be 0, got %d", got)
	}
	if got := extractSeasonSpan("两京十五日 01-03 4K"); got != 0 {
		t.Fatalf("extractSeasonSpan 01-03 leading-zero episodes must be 0, got %d", got)
	}

	gotMulti := SearchItem{Title: "权力的游戏1-8季", VideoTier: 1, TitleMatchTier: 2, SeasonSpan: 8, EpisodeCount: 0, Score: 100}
	gotSingle := SearchItem{Title: "权力的游戏 第五季 全10集", VideoTier: 1, TitleMatchTier: 2, SeasonSpan: 0, EpisodeCount: 10, Score: 150}
	if !compareSearchItems(gotMulti, gotSingle) {
		t.Fatalf("expected multi-season 1-8季 to rank above single-season 第五季")
	}

	qyMulti := SearchItem{Title: "庆余年1-2", VideoTier: 1, TitleMatchTier: 2, SeasonSpan: 2, EpisodeCount: 0, Score: 90}
	qySingle := SearchItem{Title: "庆余年 第一季 全46集", VideoTier: 1, TitleMatchTier: 2, SeasonSpan: 0, EpisodeCount: 46, Score: 160}
	if !compareSearchItems(qyMulti, qySingle) {
		t.Fatalf("expected 庆余年1-2 to rank above 庆余年 第一季 全46集")
	}
}

func TestComputeTitleMatchTierAndShortDrama(t *testing.T) {
	cases := []struct {
		title   string
		keyword string
		want    int
	}{
		{"庆余年 (2019) 4K", "庆余年", 2},
		{"庆余年之帝王业 (短剧)", "庆余年", 1},
		{"突如其来 (2026) 4K", "突如其来", 2},
		{"突如其来的假期 4K", "突如其来", 1},
		{"突如其来的婚姻 4K", "突如其来", 1},
		{"泰坦尼克号 4K 重映版", "泰坦尼克号", 2},
		{"泰坦尼克号：沉没之夜", "泰坦尼克号", 1},
		{"一个不愿观看《泰坦尼克号》的盲人", "泰坦尼克号", 1},
		{"权力的游戏前传：龙之家族", "权力的游戏", 1},
		{"斗破苍穹 年番", "斗破苍穹剧场版 双帝之战", 1},
		{"复仇者联盟四部合集 4K", "复仇者联盟 4K", 2},
		{"复仇者联盟系列.4部合集.4K", "复仇者联盟", 2},
		{"复仇者联盟4：终局之战 4K", "复仇者联盟", 2},
		{"后宫·甄嬛传 全76集", "甄嬛传", 2},
		{"盗梦空间 Inception (2010) 4K REMUX", "盗梦空间", 2},
		{"星际穿越.Interstellar.2014.IMAX.4K.REMUX", "星际穿越", 2},
		{"泰坦尼克号 国英双语 4K 原盘", "泰坦尼克号", 2},
		{"权力的游戏 Game of Thrones S01-S08 4K", "权力的游戏", 2},
	}
	for _, tc := range cases {
		if got := computeTitleMatchTier(tc.title, tc.keyword); got != tc.want {
			t.Errorf("computeTitleMatchTier(%q, %q) = %d, want %d", tc.title, tc.keyword, got, tc.want)
		}
	}

	// 短剧：0.73 GB / 52 集 (< 0.15 GB/集) 强制置 IsShortDrama = true 并排在正剧之后
	const gb = int64(1024 * 1024 * 1024)
	shortItem := SearchItem{
		Title:          "庆余年之帝王业 全52集",
		VideoTier:      1,
		TitleMatchTier: computeTitleMatchTier("庆余年之帝王业 全52集", "庆余年"),
		EpisodeCount:   52,
		ShareSize:      73 * gb / 100,
		Score:          120,
	}
	applyShareSizeBoost(&shortItem)
	if !shortItem.IsShortDrama {
		t.Fatalf("expected 0.73GB/52ep item to be marked IsShortDrama=true")
	}
	mainItem := SearchItem{
		Title:          "庆余年 (2019) 更16集 4K",
		VideoTier:      1,
		TitleMatchTier: computeTitleMatchTier("庆余年 (2019) 更16集 4K", "庆余年"),
		EpisodeCount:   16,
		ShareSize:      40 * gb,
		Score:          100,
	}
	applyShareSizeBoost(&mainItem)
	if !compareSearchItems(mainItem, shortItem) {
		t.Fatalf("expected main drama to rank above short drama")
	}
}

func TestAnalyzeTagsAndScoreStripVIPAd(t *testing.T) {
	now := time.Now()
	tagsAd, scoreAd := analyzeTagsAndScore("肖申克的救赎 4K（SVIP会员可切换/超高清/60帧/HDR）", "tg:test", now)
	tagsAd2, scoreAd2 := analyzeTagsAndScore("盗梦空间 4K【SVIP会员可切换/60帧/HDR】", "tg:test", now)
	tagsPlain, scorePlain := analyzeTagsAndScore("肖申克的救赎 4K", "tg:test", now)
	if scoreAd != scorePlain || scoreAd2 != scorePlain {
		t.Fatalf("expected VIP ad text stripped so score(%d, %d) == plain 4K(%d), tagsAd=%v tagsAd2=%v", scoreAd, scoreAd2, scorePlain, tagsAd, tagsAd2)
	}
	for _, tg := range tagsAd {
		if tg == "60帧" || tg == "HDR" {
			t.Fatalf("expected no 60帧/HDR tag from VIP ad text, got %v (plain=%v)", tagsAd, tagsPlain)
		}
	}
}

func TestTieBreakByUnitSizeAndDemoteClones(t *testing.T) {
	const gb = int64(1024 * 1024 * 1024)
	a := SearchItem{URL: "https://pan.quark.cn/s/a", Title: "盗梦空间 4K 原盘", VideoTier: 1, TitleMatchTier: 2, Score: 160, ShareSize: 753 * gb / 10, UnitSizeBytes: 753 * gb / 10}
	b := SearchItem{URL: "https://pan.quark.cn/s/b", Title: "盗梦空间 4K HDR", VideoTier: 1, TitleMatchTier: 2, Score: 160, ShareSize: 435 * gb / 10, UnitSizeBytes: 435 * gb / 10}
	if !compareSearchItems(a, b) {
		t.Fatalf("expected 75.3GB item to beat 43.5GB item when Score=160 ties")
	}

	c1 := SearchItem{URL: "https://pan.quark.cn/s/c1", ShareSize: 31 * gb, EpisodeCount: 16, SeasonSpan: 0}
	c2 := SearchItem{URL: "https://pan.quark.cn/s/c2", ShareSize: 31 * gb, EpisodeCount: 0, SeasonSpan: 0}
	d1 := SearchItem{URL: "https://pan.quark.cn/s/d1", ShareSize: 28 * gb, EpisodeCount: 16, SeasonSpan: 0}
	out := demoteCloneDuplicates([]SearchItem{c1, c2, d1})
	if len(out) != 3 || out[0].URL != c1.URL || out[1].URL != d1.URL || out[2].URL != c2.URL {
		t.Fatalf("unexpected demoteCloneDuplicates order: [%s, %s, %s]", out[0].URL, out[1].URL, out[2].URL)
	}
}

func TestCleanSearchTitle(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"两京十五日&lrm; 4K", "两京十五日 4K"},
		{"\u200e\u200f庆余年\u200b\ufeff (2019)", "庆余年 (2019)"},
		{"突如其来|电视剧|https://pan.quark.cn/s/abcdef123456", "突如其来"},
		{"泰坦尼克号 4K https://pan.quark.cn/s/xyz987", "泰坦尼克号 4K"},
	}
	for _, tc := range cases {
		if got := cleanSearchTitle(tc.raw); got != tc.want {
			t.Errorf("cleanSearchTitle(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestCheckOneWithMetaLayerAndFileOnlyNum(t *testing.T) {
	makeMockChecker := func(detailJSON string) *QuarkLinkChecker {
		c := NewQuarkLinkChecker(nil)
		c.http = &http.Client{
			Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"status":200,"code":0,"data":{"stoken":"tok123"}}`)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(detailJSON)),
					Header:     make(http.Header),
				}, nil
			}),
		}
		return c
	}

	// 1. 单层目录（all_file_num=17, file_only_num=16 -> dirCount=1）+ include_items=4 -> cap=4，压制和谐虚标《两京十五日 4K更至18》为 实4集
	cSingle4 := makeMockChecker(`{"status":200,"code":0,"data":{"list":[{"file_name":"两京十五日","dir":true,"file_type":0,"include_items":4}],"share":{"status":1,"size":31535797043,"file_num":1,"file_only_num":16,"all_file_num":17},"is_expire":false}}`)
	st1, _, _, cap1 := cSingle4.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/single4", "")
	if st1 != checkStateOK || cap1 != 4 {
		t.Fatalf("expected ok cap=4 for single-layer dir, got st=%s cap=%d", st1, cap1)
	}
	it := SearchItem{Title: "两京十五日 4K更至18", EpisodeCount: 18, Tags: []string{"4K", "更18集"}}
	reconcileEpisodeCap(&it, cap1)
	if it.EpisodeCount != 4 || it.Tags[1] != "实4集" {
		t.Fatalf("expected 实4集 after cap=4 reconcile, got ep=%d tags=%v", it.EpisodeCount, it.Tags)
	}

	// 2. 多画质子目录（all_file_num=45, file_only_num=40 -> dirCount=5 > 1）+ include_items=6 -> cap=40（160GB 多子目录合集不被误压为 6 集）
	cMulti6 := makeMockChecker(`{"status":200,"code":0,"data":{"list":[{"file_name":"两京十五日 合集","dir":true,"file_type":0,"include_items":6}],"share":{"status":1,"size":171671450419,"file_num":1,"file_only_num":40,"all_file_num":45},"is_expire":false}}`)
	st2, _, _, cap2 := cMulti6.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/multi6", "")
	if st2 != checkStateOK || cap2 != 40 {
		t.Fatalf("expected ok cap=40 for multi-subfolder dir, got st=%s cap=%d", st2, cap2)
	}
	multiItem := SearchItem{Title: "两京十五日 (2026) 4K HDR 更16集", EpisodeCount: 16, Tags: []string{"4K", "更16集"}}
	reconcileEpisodeCap(&multiItem, cap2)
	if multiItem.EpisodeCount != 16 {
		t.Fatalf("expected 16 episodes preserved when cap=40, got %d", multiItem.EpisodeCount)
	}

	// 3. 3 画质子目录（all_file_num=47, file_only_num=43 -> dirCount=4 > 1）+ include_items=3 -> cap=43（162GB 合集不被误压为 实3集）
	cMulti3 := makeMockChecker(`{"status":200,"code":0,"data":{"list":[{"file_name":"两京十五日 4K DV","dir":true,"file_type":0,"include_items":3}],"share":{"status":1,"size":174313255116,"file_num":1,"file_only_num":43,"all_file_num":47},"is_expire":false}}`)
	st3, _, _, cap3 := cMulti3.CheckOneWithMeta(context.Background(), "https://pan.quark.cn/s/multi3", "")
	if st3 != checkStateOK || cap3 != 43 {
		t.Fatalf("expected ok cap=43 for 3-subfolder dir, got st=%s cap=%d", st3, cap3)
	}
	multiItem3 := SearchItem{Title: "两京十五日 (2026) 4K HDR DV杜比视界 更16集", EpisodeCount: 16, Tags: []string{"4K", "更16集"}}
	reconcileEpisodeCap(&multiItem3, cap3)
	if multiItem3.EpisodeCount != 16 {
		t.Fatalf("expected 16 episodes preserved when cap=43, got %d", multiItem3.EpisodeCount)
	}
}

func TestExtractEpisodeCountVarietyMMDDGuard(t *testing.T) {
	cases := []struct {
		title        string
		wantCount    int
		wantComplete bool
	}{
		{"后会友期 更1126 [2026][综艺]", 0, false},
		{"后会友期 更新至1120期 4K HDR 高码率", 0, false},
		{"某跨年晚会 更新至1231期", 0, false},
		{"两京十五日 更16集", 16, false},
		{"甄嬛传 全76集", 76, true},
		{"某长剧 全120集", 120, true},
	}
	for _, tc := range cases {
		gotCount, gotComplete := extractEpisodeCount(tc.title)
		if gotCount != tc.wantCount || gotComplete != tc.wantComplete {
			t.Errorf("extractEpisodeCount(%q) = (%d, %v), want (%d, %v)",
				tc.title, gotCount, gotComplete, tc.wantCount, tc.wantComplete)
		}
	}
}

func TestFilterQuarkCapablePlugins(t *testing.T) {
	all := (&Facade{}).ListAllRegisteredPluginNames()
	if len(all) == 0 {
		t.Fatalf("expected registered global plugins > 0")
	}
	filtered := filterQuarkCapablePlugins(all)
	filteredSet := make(map[string]struct{}, len(filtered))
	for _, name := range filtered {
		filteredSet[name] = struct{}{}
	}

	excluded := []string{
		"clxiong", "5266ys", "dygang", "javdb", "nyaa", "thepiratebay",
		"u3c3", "wuji", "xb6v", "yuhuage", "cldi", "clmao", "leijing", "shandian",
	}
	for _, name := range excluded {
		if _, exists := filteredSet[name]; exists {
			t.Fatalf("expected non-quark plugin %q to be excluded", name)
		}
	}

	kept := []string{"btbtlb", "feikuai", "488run", "haitunsou", "xiaokupan", "yingso"}
	for _, name := range kept {
		if _, exists := filteredSet[name]; !exists {
			t.Fatalf("expected quark-capable plugin %q to be preserved", name)
		}
	}
}

func TestCacheCountAndClearSearchCache(t *testing.T) {
	tmpDir := t.TempDir()
	cacheDir := filepath.Join(tmpDir, "pansou-cache", "shard_0")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "sample.cache"), []byte("cached-payload"), 0o600); err != nil {
		t.Fatalf("write cache file failed: %v", err)
	}

	f := NewFacade(nil, tmpDir, nil)
	f.setCachedPool("两京十五日", &cachedSearchPool{
		items:     []SearchItem{{Title: "两京十五日 4K"}},
		expiresAt: time.Now().Add(5 * time.Minute),
	})
	f.checker.setCached("abc123", "", checkStateOK, "ok")
	f.checker.recordRateLimitHit(time.Minute)
	f.checker.recordRateLimitHit(time.Minute)
	if !f.checker.isRateLimited(time.Now()) {
		t.Fatalf("expected checker rate limit to be active before ClearCache")
	}

	before := f.SearchCacheStats()
	if before.DiskFiles != 1 || before.DiskBytes != int64(len("cached-payload")) || before.PoolCount != 1 || before.CheckerCount != 1 {
		t.Fatalf("unexpected before stats: %+v", before)
	}

	if cleared := f.checker.ClearCache(); cleared != 1 {
		t.Fatalf("expected checker.ClearCache() = 1, got %d", cleared)
	}
	if f.checker.CacheCount() != 0 || f.checker.isRateLimited(time.Now()) {
		t.Fatalf("expected checker cache=0 and rate limit reset after ClearCache")
	}

	// 再次写入后通过 Facade.ClearSearchCache 一键清零磁盘、pool 与 checker
	f.checker.setCached("def456", "", checkStateOK, "ok")
	if err := f.ClearSearchCache(); err != nil {
		t.Fatalf("ClearSearchCache failed: %v", err)
	}

	after := f.SearchCacheStats()
	if after.DiskFiles != 0 || after.DiskBytes != 0 || after.PoolCount != 0 || after.CheckerCount != 0 {
		t.Fatalf("expected all search cache stats zero after ClearSearchCache, got %+v", after)
	}
}
