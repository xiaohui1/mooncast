package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mooncast/internal/database"
	"mooncast/internal/logger"
	"mooncast/internal/quark"
)

func TestFormatShareShortAndSubject(t *testing.T) {
	if got := formatShareShort("https://pan.quark.cn/s/8a3b4c5d?pwd=1234#/list/share", ""); got != "pan.quark.cn/s/8a3b4c5d" {
		t.Fatalf("formatShareShort = %q, want pan.quark.cn/s/8a3b4c5d", got)
	}
	if got := formatShareShort("", "99xxyy"); got != "pan.quark.cn/s/99xxyy" {
		t.Fatalf("formatShareShort fallback = %q, want pan.quark.cn/s/99xxyy", got)
	}
	if got := formatPlaySubject("环太平洋", "Pacific.Rim.mkv", "fid123456"); got != "《环太平洋》 Pacific.Rim.mkv" {
		t.Fatalf("formatPlaySubject = %q", got)
	}
	if got := formatPlaySubject("两京十五日", "两京十五日", "fid123456"); got != "《两京十五日》" {
		t.Fatalf("formatPlaySubject same = %q", got)
	}
}

func TestRecordPlaybackLog_EntryDedupAndLinkKinds(t *testing.T) {
	logsDir := t.TempDir()
	mgr, _, err := logger.NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	db, err := database.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	defer db.Close()

	h := &Handler{
		db:     db,
		logMgr: mgr,
	}

	h.rememberPlayMeta("fid_direct_1", playAuditMeta{
		Title:      "环太平洋",
		FileName:   "Pacific.Rim.Uprising.mkv",
		ShareURL:   "https://pan.quark.cn/s/pacific01?pwd=abcd",
		SourceType: "影库",
		Username:   "hui",
		ClientType: "web",
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/stream/302/fid_direct_1", nil)
	req.RemoteAddr = "192.168.3.4:51234"
	routeDirect := quark.StreamRouteInfo{
		LinkKind:   "直连",
		DetailKind: "302 MP4",
		Resolution: "4k",
		Format:     "mp4",
		TargetHost: "video-play-p-zb.drive.quark.cn",
	}

	// Same route repeated within 60s should dedup to 1 entry; switching to proxy logs a second entry.
	h.recordPlaybackLog(req, "fid_direct_1", "", "", routeDirect)
	h.recordPlaybackLog(req, "fid_direct_1", "", "", routeDirect)

	reqM3U8 := httptest.NewRequest(http.MethodGet, "/api/v1/stream/m3u8/fid_direct_1?res=super", nil)
	reqM3U8.RemoteAddr = "192.168.3.4:51234"
	h.recordPlaybackLog(reqM3U8, "fid_direct_1", "", "", quark.StreamRouteInfo{
		LinkKind:   "NAS代理",
		DetailKind: "M3U8分片转发",
		Resolution: "super",
		Format:     "m3u8",
		TargetHost: "dl-tv-cdn.quark.cn",
	})

	// HEAD requests must not log.
	reqHead := httptest.NewRequest(http.MethodHead, "/api/v1/stream/302/fid_other", nil)
	h.recordPlaybackLog(reqHead, "fid_other", "hui", "web", routeDirect)

	res, err := mgr.ReadStructuredRange(logger.LogQueryOptions{
		Module: "播放记录",
	})
	if err != nil {
		t.Fatalf("ReadStructuredRange: %v", err)
	}
	if len(res.Records) != 2 {
		t.Fatalf("expected 2 播放记录 records (1 deduped direct + 1 proxy), got %d: %+v", len(res.Records), res.Records)
	}

	// Records are ordered newest first.
	proxyRec := res.Records[0]
	directRec := res.Records[1]
	if !strings.HasPrefix(directRec.Title, "[直连 · 302 MP4] ") || !strings.Contains(directRec.Title, "《环太平洋》 Pacific.Rim.Uprising.mkv") {
		t.Fatalf("unexpected direct record title: %q", directRec.Title)
	}
	if !strings.Contains(directRec.Detail, "分享=pan.quark.cn/s/pacific01") || !strings.Contains(directRec.Detail, "节点=video-play-p-zb.drive.quark.cn") {
		t.Fatalf("unexpected direct record detail: %q", directRec.Detail)
	}
	if strings.Contains(directRec.Detail, "pwd=abcd") {
		t.Fatalf("share password leaked into detail: %q", directRec.Detail)
	}
	if !strings.HasPrefix(proxyRec.Title, "[NAS代理 · M3U8分片转发] ") || !strings.Contains(proxyRec.Detail, "清晰度=super") {
		t.Fatalf("unexpected proxy record: title=%q detail=%q", proxyRec.Title, proxyRec.Detail)
	}
	_ = context.Background()
}
