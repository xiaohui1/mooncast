package subtitle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"

	"mooncast/internal/database"
)

type rewriteHostTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t *rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

func TestExtractMediaSignature(t *testing.T) {
	tests := []struct {
		name     string
		title    string
		filename string
		want     MediaSignature
	}{
		{
			name:     "chinese_title_with_2049_and_bluray_filename",
			title:    "银翼杀手2049 (2017)",
			filename: "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv",
			want: MediaSignature{
				NormTitle:  "银翼杀手2049",
				Year:       "2017",
				SeasonEp:   "",
				ReleaseTag: "bluray",
			},
		},
		{
			name:     "english_title_and_bluray",
			title:    "Blade Runner 2049",
			filename: "Blade.Runner.2049.2017.BluRay.1080p.mkv",
			want: MediaSignature{
				NormTitle:  "bladerunner2049",
				Year:       "2017",
				SeasonEp:   "",
				ReleaseTag: "bluray",
			},
		},
		{
			name:     "quality_only_title_falls_back_to_filename_tv",
			title:    "4K HDR 高码率",
			filename: "庆余年.第二季.S02E12.2024.WEB-DL.2160p.mp4",
			want: MediaSignature{
				NormTitle:  "庆余年第二季",
				Year:       "2024",
				SeasonEp:   "S02E12",
				ReleaseTag: "web-dl",
			},
		},
		{
			name:     "chinese_episode_format",
			title:    "庆余年 第12集",
			filename: "",
			want: MediaSignature{
				NormTitle:  "庆余年",
				Year:       "",
				SeasonEp:   "S01E12",
				ReleaseTag: "",
			},
		},
		{
			name:     "ep_format_and_remux",
			title:    "三体",
			filename: "Three.Body.EP5.2023.REMUX.2160p.mkv",
			want: MediaSignature{
				NormTitle:  "三体",
				Year:       "2023",
				SeasonEp:   "S01E05",
				ReleaseTag: "remux",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractMediaSignature(tc.title, tc.filename)
			if got != tc.want {
				t.Fatalf("ExtractMediaSignature(%q, %q) = %+v, want %+v", tc.title, tc.filename, got, tc.want)
			}
		})
	}
}

func TestScoreAndRankCandidates(t *testing.T) {
	sig := ExtractMediaSignature("银翼杀手2049 (2017)", "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv")
	raw := []Candidate{
		{
			SubtitleName: "Blade.Runner.2049.2017.HDCAM.chs.srt",
			Ext:          "srt",
			URL:          "https://subtitle.v.geilijiasu.com/cam.srt",
		},
		{
			SubtitleName: "Blade.Runner.1982.BluRay.chs.srt",
			Ext:          "srt",
			URL:          "https://subtitle.v.geilijiasu.com/1982.srt",
		},
		{
			SubtitleName: "Blade.Runner.2049.2017.BluRay.cht.srt",
			Ext:          "srt",
			URL:          "https://subtitle.v.geilijiasu.com/cht.srt",
		},
		{
			SubtitleName: "Blade.Runner.2049.2017.WEB-DL.chs.srt",
			Ext:          "srt",
			URL:          "https://subtitle.v.geilijiasu.com/web.srt",
		},
		{
			SubtitleName: "Blade.Runner.2049.2017.BluRay.chs&eng.ass",
			Ext:          "ass",
			URL:          "https://subtitle.v.geilijiasu.com/best.ass",
		},
		{
			SubtitleName: "Blade.Runner.2049.2017.BluRay.chs.sup",
			Ext:          "sup",
			URL:          "https://subtitle.v.geilijiasu.com/ignored.sup",
		},
		{
			SubtitleName: "Blade.Runner.2049.2017.BluRay.chs&eng.ass",
			Ext:          "ass",
			URL:          "https://subtitle.v.geilijiasu.com/best.ass", // duplicate URL
		},
	}

	ranked := ScoreAndRankCandidates(raw, sig, "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv")
	if len(ranked) != 5 {
		t.Fatalf("expected 5 ranked text subtitles (sup & duplicate excluded), got %d", len(ranked))
	}
	if ranked[0].URL != "https://subtitle.v.geilijiasu.com/best.ass" || !ranked[0].VersionMatch {
		t.Fatalf("expected BluRay bilingual .ass first with version_match=true, got %+v", ranked[0])
	}
	if ranked[len(ranked)-1].URL != "https://subtitle.v.geilijiasu.com/cam.srt" {
		t.Fatalf("expected HDCAM ranked last, got %+v", ranked[len(ranked)-1])
	}

	// 验证 1982 老版比同年份版本分数低
	var idx1982, idx2017Cht int
	for i, c := range ranked {
		if c.URL == "https://subtitle.v.geilijiasu.com/1982.srt" {
			idx1982 = i
		}
		if c.URL == "https://subtitle.v.geilijiasu.com/cht.srt" {
			idx2017Cht = i
		}
	}
	if idx1982 <= idx2017Cht {
		t.Fatalf("expected 1982 version (idx=%d) to rank below 2017 BluRay (idx=%d)", idx1982, idx2017Cht)
	}

	// 验证季集过滤：S01E01 应剔除 S01E02
	tvSig := ExtractMediaSignature("庆余年", "QingYuNian.S01E01.WEB-DL.mp4")
	tvRanked := ScoreAndRankCandidates([]Candidate{
		{SubtitleName: "QingYuNian.S01E02.WEB-DL.chs.srt", Ext: "srt", URL: "https://subtitle.v.geilijiasu.com/e02.srt"},
		{SubtitleName: "QingYuNian.S01E01.WEB-DL.chs.ass", Ext: "ass", URL: "https://subtitle.v.geilijiasu.com/e01.ass"},
	}, tvSig, "QingYuNian.S01E01.WEB-DL.mp4")
	if len(tvRanked) != 1 || tvRanked[0].URL != "https://subtitle.v.geilijiasu.com/e01.ass" {
		t.Fatalf("expected only S01E01 candidate, got %+v", tvRanked)
	}

	// 验证语言识别不会被 Avengers 中的 "eng" 误判为双语
	avSig := ExtractMediaSignature("Avengers", "Avengers.2012.BluRay.mkv")
	avRanked := ScoreAndRankCandidates([]Candidate{
		{SubtitleName: "Avengers.2012.BluRay.chs.srt", Ext: "srt", URL: "https://subtitle.v.geilijiasu.com/av.srt"},
	}, avSig, "Avengers.2012.BluRay.mkv")
	if len(avRanked) != 1 || avRanked[0].Language != "简体中文" {
		t.Fatalf("expected 简体中文 (not bilingual) for Avengers.2012.BluRay.chs.srt, got %+v", avRanked)
	}
}

func TestIsAllowedSubtitleURL(t *testing.T) {
	allowed := []string{
		"https://subtitle.v.geilijiasu.com/abc.srt",
		"http://sub.xunlei.com/sub/1.ass",
		"https://cdn.sandai.net/test.vtt",
		"https://geilijiasu.com/root.srt",
	}
	for _, u := range allowed {
		if !isAllowedSubtitleURL(u) {
			t.Fatalf("expected allowed URL: %s", u)
		}
	}

	blocked := []string{
		"http://127.0.0.1/a.srt",
		"http://127.0.0.1:8080/a.srt",
		"http://169.254.169.254/latest/meta-data",
		"http://localhost/a.srt",
		"https://evil.com/a.srt",
		"https://geilijiasu.com.evil.com/a.srt",
		"file:///etc/passwd",
		"https://user@subtitle.v.geilijiasu.com/a.srt",
		"http://[::1]/a.srt",
		"",
	}
	for _, u := range blocked {
		if isAllowedSubtitleURL(u) {
			t.Fatalf("expected blocked URL: %s", u)
		}
	}
}

func TestEndToEndAdoptCacheStatsClear(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	db, err := database.Open(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	gbkText := "1\n00:00:01,000 --> 00:00:03,000\n你好世界 GBK 字幕\n"
	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(gbkText))
	if err != nil {
		t.Fatalf("encode gbk: %v", err)
	}
	assText := "[Script Info]\nTitle: 双语特效\n"
	utf16Bytes, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(assText))
	if err != nil {
		t.Fatalf("encode utf16: %v", err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oracle/subtitle":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{
						"name":      "Blade.Runner.2049.2017.BluRay.chs.srt",
						"ext":       "srt",
						"url":       "https://subtitle.v.geilijiasu.com/sub-gbk.srt",
						"languages": []string{"简体"},
					},
					{
						"name":      "Blade.Runner.2049.2017.WEB-DL.chs&eng.ass",
						"ext":       "ass",
						"url":       "https://subtitle.v.geilijiasu.com/sub-utf16.ass",
						"languages": []string{"简体", "英文"},
					},
				},
			})
		case "/sub-gbk.srt":
			_, _ = w.Write(gbkBytes)
		case "/sub-utf16.ass":
			_, _ = w.Write(utf16Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	targetURL, _ := url.Parse(ts.URL)
	mockClient := &http.Client{
		Transport: &rewriteHostTransport{
			target: targetURL,
			base:   ts.Client().Transport,
		},
	}

	svc := NewService(db, tmpDir, nil)
	svc.httpClient = mockClient
	svc.providers = []Provider{
		&XunleiProvider{
			endpoint: "https://api-shoulei-ssl.xunlei.com/oracle/subtitle",
			client:   mockClient,
		},
	}

	// 1. 搜索与重排
	q, items, err := svc.Search(ctx, SearchRequest{
		Title:    "银翼杀手2049 (2017)",
		Filename: "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv",
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if q != "银翼杀手2049" || len(items) != 2 {
		t.Fatalf("unexpected Search result: query=%q len=%d", q, len(items))
	}

	// 2. SSRF 拒绝非法 URL
	if _, err := svc.AdoptOnlineSubtitle(ctx, AdoptRequest{
		URL: "http://127.0.0.1/evil.srt",
	}); !errors.Is(err, ErrInvalidSubtitleURL) {
		t.Fatalf("expected ErrInvalidSubtitleURL, got %v", err)
	}

	// 3. 采纳 GBK 字幕 -> UTF-8 转换与落盘
	adopted1, err := svc.AdoptOnlineSubtitle(ctx, AdoptRequest{
		URL:          "https://subtitle.v.geilijiasu.com/sub-gbk.srt",
		SubtitleName: "Blade.Runner.2049.2017.BluRay.chs.srt",
		Ext:          "srt",
		Language:     "简体中文",
		Provider:     "xunlei",
		Title:        "银翼杀手2049 (2017)",
		Filename:     "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv",
	})
	if err != nil {
		t.Fatalf("AdoptOnlineSubtitle gbk failed: %v", err)
	}
	if !utf8.ValidString(adopted1.Content) || adopted1.Content != gbkText {
		t.Fatalf("expected decoded UTF-8 text %q, got %q", gbkText, adopted1.Content)
	}

	// 4. 采纳 UTF-16 LE BOM 字幕 -> UTF-8 转换与落盘
	adopted2, err := svc.AdoptOnlineSubtitle(ctx, AdoptRequest{
		URL:          "https://subtitle.v.geilijiasu.com/sub-utf16.ass",
		SubtitleName: "Blade.Runner.2049.2017.WEB-DL.chs&eng.ass",
		Ext:          "ass",
		Language:     "简英双语",
		Provider:     "xunlei",
		Title:        "银翼杀手2049 (2017)",
		Filename:     "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv",
	})
	if err != nil {
		t.Fatalf("AdoptOnlineSubtitle utf16 failed: %v", err)
	}
	if !utf8.ValidString(adopted2.Content) || adopted2.Content != assText {
		t.Fatalf("expected decoded UTF-8 ass %q, got %q", assText, adopted2.Content)
	}

	// 5. 偏移更新与范围钳制
	if err := svc.UpdateOffset(ctx, adopted1.ID, 120); err != nil {
		t.Fatalf("UpdateOffset clamp high failed: %v", err)
	}
	read1, err := svc.ReadCachedContent(ctx, adopted1.ID)
	if err != nil {
		t.Fatalf("ReadCachedContent failed: %v", err)
	}
	if read1.OffsetSec != 60 || read1.Content != gbkText {
		t.Fatalf("expected clamped offset=60 and gbkText, got offset=%v content=%q", read1.OffsetSec, read1.Content)
	}
	if err := svc.UpdateOffset(ctx, adopted1.ID, -90); err != nil {
		t.Fatalf("UpdateOffset clamp low failed: %v", err)
	}
	read1b, _ := svc.ReadCachedContent(ctx, adopted1.ID)
	if read1b.OffsetSec != -60 {
		t.Fatalf("expected clamped offset=-60, got %v", read1b.OffsetSec)
	}

	// 6. 条件推荐重排（BluRay 匹配应排在 WEB-DL 前面）
	recs, err := svc.FindCachedRecommendations(ctx, "银翼杀手2049 (2017)", "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv")
	if err != nil {
		t.Fatalf("FindCachedRecommendations failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 cached recommendations, got %d", len(recs))
	}
	if recs[0].ID != adopted1.ID || !recs[0].VersionMatch {
		t.Fatalf("expected BluRay cached sub first with version_match=true, got %+v", recs[0])
	}

	// 删除一条磁盘文件后应自动过滤脏记录
	rec2DB, err := db.GetOnlineSubtitleCacheByID(ctx, adopted2.ID)
	if err != nil || rec2DB == nil {
		t.Fatalf("GetOnlineSubtitleCacheByID failed: %v", err)
	}
	_ = os.Remove(rec2DB.FilePath)
	recsAfterDelete, err := svc.FindCachedRecommendations(ctx, "银翼杀手2049 (2017)", "Blade.Runner.2049.2017.2160p.BluRay.x265.mkv")
	if err != nil {
		t.Fatalf("FindCachedRecommendations after file delete failed: %v", err)
	}
	if len(recsAfterDelete) != 1 || recsAfterDelete[0].ID != adopted1.ID {
		t.Fatalf("expected missing-file record filtered out, got %+v", recsAfterDelete)
	}

	// 7. CacheStats & ClearCache
	bytes, files, count := svc.CacheStats(ctx)
	if bytes <= 0 || files != 1 || count != 2 {
		t.Fatalf("unexpected CacheStats: bytes=%d files=%d count=%d", bytes, files, count)
	}
	if err := svc.ClearCache(ctx); err != nil {
		t.Fatalf("ClearCache failed: %v", err)
	}
	bytes, files, count = svc.CacheStats(ctx)
	if bytes != 0 || files != 0 || count != 0 {
		t.Fatalf("expected empty CacheStats after ClearCache, got bytes=%d files=%d count=%d", bytes, files, count)
	}
	if entries, err := os.ReadDir(svc.cacheDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				t.Fatalf("expected no regular files left in %s, found %s", svc.cacheDir, e.Name())
			}
		}
	}
	if _, err := svc.ReadCachedContent(ctx, adopted1.ID); !errors.Is(err, ErrSubtitleNotFound) {
		t.Fatalf("expected ErrSubtitleNotFound after ClearCache, got %v", err)
	}
}
