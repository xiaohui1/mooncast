package fnmedia

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memSettings struct {
	mu   sync.Mutex
	data map[string]string
}

func (s *memSettings) GetSetting(_ context.Context, k string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[k], nil
}

func (s *memSettings) SetSetting(_ context.Context, k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = make(map[string]string)
	}
	s.data[k] = v
	return nil
}

type fakeSearch struct {
	items []SearchCandidate
}

func (f *fakeSearch) SearchQuarkForFnMedia(_ context.Context, keyword string, _ int) ([]SearchCandidate, error) {
	return f.items, nil
}

type fakeResolver struct {
	fn func(ctx context.Context, shareURL, passcode, fileID, titleHint, mediaType string) (QualityStream, error)
}

func (f *fakeResolver) Resolve4K302ForFnMedia(ctx context.Context, shareURL, passcode, fileID, titleHint, mediaType string) (QualityStream, error) {
	return f.fn(ctx, shareURL, passcode, fileID, titleHint, mediaType)
}

func startTestUnixServer(t *testing.T, sockPath string, h http.Handler) func() {
	t.Helper()
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen %s: %v", sockPath, err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}
}

func doUnixHTTP(t *testing.T, sockPath, method, reqPath string, headers map[string]string, body []byte) (int, string, http.Header) {
	t.Helper()
	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		t.Fatalf("dial unix %s: %v", sockPath, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n", method, reqPath)
	if len(body) > 0 {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	}
	for k, v := range headers {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	b.WriteString("\r\n")
	b.Write(body)
	if _, err := conn.Write(b.Bytes()); err != nil {
		t.Fatalf("write unix req: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		t.Fatalf("read unix resp: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, string(data), resp.Header
}

func validTestEnv(mainSock, upstreamSock string) EnvOptions {
	return EnvOptions{
		GOOS:             "linux",
		EUID:             func() int { return 0 },
		IsContainer:      func() bool { return false },
		IsFnOSHost:       func() bool { return true },
		MainSockPath:     mainSock,
		UpstreamSockPath: upstreamSock,
		ProbeTimeout:     300 * time.Millisecond,
	}
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", desc)
}

var releaseDatePattern = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}|)$`)

func assertClientListCardFields(t *testing.T, body string, uaLabel string) {
	t.Helper()
	var parsed struct {
		Data struct {
			List []map[string]any `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("%s: parse item/list body: %v", uaLabel, err)
	}
	if len(parsed.Data.List) == 0 {
		t.Fatalf("%s: expected non-empty list", uaLabel)
	}
	for i, item := range parsed.Data.List {
		va, ok := item["vote_average"]
		if !ok {
			t.Fatalf("%s: item[%d] missing vote_average", uaLabel, i)
		}
		if _, isStr := va.(string); !isStr {
			t.Fatalf("%s: item[%d] vote_average must be string, got %T (%v)", uaLabel, i, va, va)
		}

		rd, ok := item["release_date"]
		if !ok {
			t.Fatalf("%s: item[%d] missing release_date", uaLabel, i)
		}
		rdStr, isStr := rd.(string)
		if !isStr {
			t.Fatalf("%s: item[%d] release_date must be string, got %T", uaLabel, i, rd)
		}
		if !releaseDatePattern.MatchString(rdStr) {
			t.Fatalf("%s: item[%d] release_date %q must be yyyy-MM-dd or empty", uaLabel, i, rdStr)
		}

		vg, ok := item["video_guid"]
		if !ok {
			t.Fatalf("%s: item[%d] missing video_guid", uaLabel, i)
		}
		vgStr, isStr := vg.(string)
		if !isStr || strings.TrimSpace(vgStr) == "" {
			t.Fatalf("%s: item[%d] video_guid must be non-empty string, got %v", uaLabel, i, vg)
		}

		if _, ok := item["path"]; !ok {
			t.Fatalf("%s: item[%d] missing path", uaLabel, i)
		}
		if _, isStr := item["path"].(string); !isStr {
			t.Fatalf("%s: item[%d] path must be string", uaLabel, i)
		}

		rt, ok := item["runtime"]
		if !ok {
			t.Fatalf("%s: item[%d] missing runtime", uaLabel, i)
		}
		switch rt.(type) {
		case float64, int, int64:
		default:
			t.Fatalf("%s: item[%d] runtime must be numeric, got %T", uaLabel, i, rt)
		}

		st, ok := item["status"]
		if !ok {
			t.Fatalf("%s: item[%d] missing status", uaLabel, i)
		}
		if _, isStr := st.(string); !isStr {
			t.Fatalf("%s: item[%d] status must be string, got %T", uaLabel, i, st)
		}

		if _, ok := item["media_stream"]; !ok {
			t.Fatalf("%s: item[%d] missing media_stream", uaLabel, i)
		}

		cp, ok := item["can_play"]
		if !ok {
			t.Fatalf("%s: item[%d] missing can_play", uaLabel, i)
		}
		switch v := cp.(type) {
		case float64, int, int64:
		default:
			t.Fatalf("%s: item[%d] can_play must be numeric, got %T (%v)", uaLabel, i, v, v)
		}
	}
}

func TestDetectEnv_HardGates(t *testing.T) {
	tmp := t.TempDir()
	mainSock := filepath.Join(tmp, "trim_media.sock")
	upSock := filepath.Join(tmp, "trim_media_upstream.sock")
	stop := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer stop()

	base := validTestEnv(mainSock, upSock)

	cases := []struct {
		name   string
		mutate func(*EnvOptions)
	}{
		{"darwin", func(o *EnvOptions) { o.GOOS = "darwin" }},
		{"windows", func(o *EnvOptions) { o.GOOS = "windows" }},
		{"docker", func(o *EnvOptions) { o.IsContainer = func() bool { return true } }},
		{"non_fnos", func(o *EnvOptions) { o.IsFnOSHost = func() bool { return false } }},
		{"non_root", func(o *EnvOptions) { o.EUID = func() int { return 1000 } }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := base
			tc.mutate(&opts)
			rep := DetectEnv(context.Background(), opts)
			if rep.CanEnable || rep.Supported {
				t.Fatalf("%s: expected CanEnable=false Supported=false, got %+v", tc.name, rep)
			}
			if strings.TrimSpace(rep.Reason) == "" {
				t.Fatalf("%s: expected non-empty Reason", tc.name)
			}
		})
	}
}

func TestDetectEnv_RejectsThirdPartyPlugin(t *testing.T) {
	tmp := t.TempDir()
	mainSock := filepath.Join(tmp, "trim_media.sock")
	upSock := filepath.Join(tmp, "trim_media_upstream.sock")
	stop := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ext/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer stop()

	opts := validTestEnv(mainSock, upSock)
	rep := DetectEnv(context.Background(), opts)
	if rep.Owner != "third_party" || rep.CanEnable {
		t.Fatalf("expected third_party rejection, got owner=%q canEnable=%v", rep.Owner, rep.CanEnable)
	}
	mgr := NewManager(Deps{EnvOpts: opts})
	if _, err := mgr.Enable(context.Background()); err == nil {
		t.Fatalf("expected Enable to fail when third-party plugin occupies socket")
	}
}

func TestManager_TakeoverSearchInjectionPassthroughAndRestore(t *testing.T) {
	tmp, err := os.MkdirTemp("", "mc-fn-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	mainSock := filepath.Join(tmp, "tm.sock")
	upSock := filepath.Join(tmp, "tm_up.sock")

	officialVideo := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	stopOfficial := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/api/v1/search/list":
			writeJSON(w, http.StatusOK, fnOK([]map[string]any{{"guid": "local-1", "title": "本地电影"}}))
		case "/v/api/v1/media/range/local-hash":
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-9/%d", len(officialVideo)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(officialVideo[:10])
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("official-ok"))
		}
	}))
	defer stopOfficial()

	settings := &memSettings{}
	mgr := NewManager(Deps{
		Settings: settings,
		Search: &fakeSearch{items: []SearchCandidate{
			{URL: "https://pan.quark.cn/s/demo1", Title: "庆余年 第一季 (2024) 4K", Source: "plugin:yingso", EpisodeCount: 46},
		}},
		Resolver: &fakeResolver{fn: func(_ context.Context, shareURL, _, _, _, _ string) (QualityStream, error) {
			return QualityStream{
				URL:        "https://quark-tv-cdn.example/4k/demo.m3u8?auth_key=abc",
				Resolution: "4k",
				Format:     "hls",
				ExpiresAt:  time.Now().Add(20 * time.Minute),
			}, nil
		}},
		EnvOpts: validTestEnv(mainSock, upSock),
	})

	snap, err := mgr.Enable(context.Background())
	if err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if !snap.Active || snap.Owner != "mooncast" {
		t.Fatalf("unexpected status after Enable: %+v", snap)
	}

	code, body, hdr := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/media/range/local-hash", map[string]string{"Range": "bytes=0-9"}, nil)
	if code != http.StatusPartialContent || body != "0123456789" || hdr.Get("Content-Range") == "" {
		t.Fatalf("official passthrough broken: code=%d body=%q range=%q", code, body, hdr.Get("Content-Range"))
	}

	sc := mgr.SelfCheck(context.Background(), "庆余年")
	if !sc.OK || sc.OnlineCount != 1 || sc.TotalCount != 2 {
		t.Fatalf("self-check unexpected: %+v", sc)
	}

	var mg string
	mgr.store.mu.RLock()
	for _, vt := range mgr.store.titles {
		mg = vt.MediaGUID
		break
	}
	mgr.store.mu.RUnlock()
	if mg == "" {
		t.Fatalf("expected virtual title stored after search")
	}

	playReq, _ := json.Marshal(map[string]string{"media_guid": mg})
	code, playBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/play", map[string]string{"Content-Type": "application/json"}, playReq)
	if code != http.StatusOK {
		t.Fatalf("play/play code=%d body=%s", code, playBody)
	}
	var playResp struct {
		Data struct {
			PlayLink string `json:"play_link"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(playBody), &playResp); err != nil {
		t.Fatalf("unmarshal play/play: %v", err)
	}
	if !strings.HasPrefix(playResp.Data.PlayLink, "/v/media/mc/") || !strings.Contains(playResp.Data.PlayLink, "/main.m3u8") || strings.Contains(playResp.Data.PlayLink, "http") {
		t.Fatalf("play_link must be relative .m3u8 path, got %q", playResp.Data.PlayLink)
	}

	code, _, hdr = doUnixHTTP(t, mainSock, http.MethodGet, playResp.Data.PlayLink, nil, nil)
	if code != http.StatusFound || hdr.Get("Location") != "https://quark-tv-cdn.example/4k/demo.m3u8?auth_key=abc" {
		t.Fatalf("expected 302 to 4K URL, got code=%d loc=%q", code, hdr.Get("Location"))
	}

	snap, err = mgr.Disable(context.Background())
	if err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if snap.Active {
		t.Fatalf("expected inactive after Disable")
	}
	if _, err := os.Stat(upSock); !os.IsNotExist(err) {
		t.Fatalf("expected upstream sock removed after atomic restore")
	}
	code, body, _ = doUnixHTTP(t, mainSock, http.MethodGet, "/_mooncast/healthz", nil, nil)
	if code != http.StatusOK || body != "official-ok" {
		t.Fatalf("expected mainSock restored to official server, got code=%d body=%q", code, body)
	}
}

func TestPlayOrchestrator_AntiTimeoutRetryPlaceholderFallback(t *testing.T) {
	var runs atomic.Int64
	orch := NewPlayOrchestrator(func(_ context.Context, mg string, attempt int) (QualityStream, error) {
		runs.Add(1)
		if mg == "mg-slow-mp4" {
			time.Sleep(180 * time.Millisecond)
			return QualityStream{URL: "https://cdn.example/4k.mp4", Resolution: "4k", Format: "mp4"}, nil
		}
		if mg == "mg-slow-hls" {
			time.Sleep(180 * time.Millisecond)
			return QualityStream{URL: "https://cdn.example/4k.m3u8", Resolution: "4k", Format: "hls"}, nil
		}
		if mg == "mg-fallback" {
			if attempt == 0 {
				return QualityStream{}, errors.New("primary dead")
			}
			return QualityStream{URL: "https://cdn.example/backup-4k.m3u8", Resolution: "4k", Format: "hls"}, nil
		}
		return QualityStream{}, errors.New("all dead")
	}, OrchestratorConfig{
		ShortWait:           60 * time.Millisecond,
		MaxRetries:          4,
		MaxFallbackAttempts: 2,
		FailCooldown:        30 * time.Second,
	})

	rec1 := httptest.NewRecorder()
	orch.HandleMediaDeliver(rec1, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-slow-mp4/play?q=4k&mode=mp4", nil), "mg-slow-mp4")
	if rec1.Code != http.StatusFound || rec1.Header().Get("X-MoonCast-Retry") != "1" {
		t.Fatalf("expected retry=1 302, got code=%d retry=%q", rec1.Code, rec1.Header().Get("X-MoonCast-Retry"))
	}
	time.Sleep(200 * time.Millisecond)
	rec2 := httptest.NewRecorder()
	orch.HandleMediaDeliver(rec2, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-slow-mp4/play?q=4k&mode=mp4&retry=1", nil), "mg-slow-mp4")
	if rec2.Code != http.StatusFound || rec2.Header().Get("Location") != "https://cdn.example/4k.mp4" {
		t.Fatalf("expected final 4K 302, got code=%d loc=%q", rec2.Code, rec2.Header().Get("Location"))
	}

	recH1 := httptest.NewRecorder()
	orch.HandleMediaDeliver(recH1, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-slow-hls/play?q=4k&mode=hls", nil), "mg-slow-hls")
	if recH1.Code != http.StatusOK || recH1.Header().Get("X-MoonCast-Placeholder") != "1" {
		t.Fatalf("expected HLS placeholder 200, got code=%d", recH1.Code)
	}
	if strings.Contains(recH1.Body.String(), "#EXT-X-ENDLIST") || !strings.HasSuffix(recH1.Body.String(), "\n") {
		t.Fatalf("invalid live HLS placeholder: %q", recH1.Body.String())
	}
	time.Sleep(200 * time.Millisecond)
	recH2 := httptest.NewRecorder()
	orch.HandleMediaDeliver(recH2, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-slow-hls/play?q=4k&mode=hls", nil), "mg-slow-hls")
	if recH2.Code != http.StatusFound || recH2.Header().Get("Location") != "https://cdn.example/4k.m3u8" {
		t.Fatalf("expected HLS 4K 302 after ready, got code=%d loc=%q", recH2.Code, recH2.Header().Get("Location"))
	}

	recF := httptest.NewRecorder()
	orch.HandleMediaDeliver(recF, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-fallback/play?q=4k", nil), "mg-fallback")
	if recF.Code != http.StatusFound || recF.Header().Get("Location") != "https://cdn.example/backup-4k.m3u8" {
		t.Fatalf("expected backup 4K 302, got code=%d loc=%q", recF.Code, recF.Header().Get("Location"))
	}

	recD1 := httptest.NewRecorder()
	orch.HandleMediaDeliver(recD1, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-dead/play?q=4k", nil), "mg-dead")
	if recD1.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 on resolve failure, got %d", recD1.Code)
	}
	beforeRuns := runs.Load()
	recD2 := httptest.NewRecorder()
	orch.HandleMediaDeliver(recD2, httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-dead/play?q=4k", nil), "mg-dead")
	if recD2.Code != http.StatusServiceUnavailable || recD2.Header().Get("X-MoonCast-Cooldown") != "1" || runs.Load() != beforeRuns {
		t.Fatalf("expected cooldown 503 with zero extra resolves, got code=%d runsDelta=%d", recD2.Code, runs.Load()-beforeRuns)
	}
}

type fakeChart struct {
	items []HotMediaItem
}

func (f *fakeChart) ListHotItemsForFnMedia(_ context.Context) ([]HotMediaItem, error) {
	return f.items, nil
}

func (f *fakeChart) ListTabItemsForFnMedia(_ context.Context, _ string) ([]HotMediaItem, error) {
	return f.items, nil
}

func (f *fakeChart) ServePosterForFnMedia(w http.ResponseWriter, _ *http.Request, rawURL string) {
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write([]byte("POSTER:" + rawURL))
}

func TestVLibNoiseFilterAndPosterPath(t *testing.T) {
	if !isNoiseTitle("凡人修仙传-梅凝4K精美壁纸") || !isNoiseTitle("某某小说电子书全集") || isNoiseTitle("凡人修仙传 (2025) 4K") {
		t.Fatalf("noise filter classification failed")
	}
	p := posterTokenPath("https://img3.doubanio.com/view/photo/s_ratio_poster/public/p12345.jpg")
	if !strings.HasPrefix(p, "/mc-poster/") || strings.Contains(p, "/v/api/v1/sys/img") {
		t.Fatalf("posterTokenPath must be relative without /v/api/v1/sys/img prefix, got %q", p)
	}
	if got := decodePosterToken(strings.TrimPrefix(p, "/mc-poster/")); got != "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p12345.jpg" {
		t.Fatalf("decodePosterToken mismatch: %q", got)
	}

	tmp, err := os.MkdirTemp("", "mc-vlib-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	mainSock := filepath.Join(tmp, "tm.sock")
	upSock := filepath.Join(tmp, "tm_up.sock")

	stopOfficial := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v/api/v1/mediadb/list" {
			writeJSON(w, http.StatusOK, fnOK([]map[string]any{
				{"guid": "local-lib", "title": "本地影库", "sort_num": 100},
			}))
			return
		}
		if r.URL.Path == "/v/api/v1/mediadb/sum" {
			writeJSON(w, http.StatusOK, fnOK(map[string]any{
				"local-lib": 6,
				"total":     6,
			}))
			return
		}
		if r.URL.Path == "/v/api/v1/search/list" {
			writeJSON(w, http.StatusOK, fnOK([]any{}))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer stopOfficial()

	allowedShares := map[string]struct{}{
		"https://pan.quark.cn/s/real1": {},
		"https://pan.quark.cn/s/real2": {},
	}

	mgr := NewManager(Deps{
		Settings: &memSettings{},
		Chart: &fakeChart{items: []HotMediaItem{
			{ID: "d1", Title: "凡人修仙传", PosterURL: "https://img3.doubanio.com/p1.jpg", Rating: 8.9, Year: "2025", MediaType: "tv"},
		}},
		Search: &fakeSearch{items: []SearchCandidate{
			{URL: "https://pan.quark.cn/s/wallpaper", Title: "凡人修仙传-梅凝4K精美壁纸", Source: "plugin:test"},
			{URL: "https://pan.quark.cn/s/real1", Title: "凡人修仙传 (2025) 4K HDR 更24集", Source: "plugin:yingso", EpisodeCount: 24},
			{URL: "https://pan.quark.cn/s/real2", Title: "凡人修仙传 (2025) 1080P 全40集", Source: "plugin:test2", EpisodeCount: 40},
		}},
		Resolver: &fakeResolver{fn: func(_ context.Context, shareURL, _, _, _, _ string) (QualityStream, error) {
			if _, ok := allowedShares[shareURL]; !ok {
				return QualityStream{}, fmt.Errorf("unexpected shareURL: %s", shareURL)
			}
			return QualityStream{URL: "https://cdn.example/4k.m3u8", Resolution: "4k", Format: "hls"}, nil
		}},
		EnvOpts: validTestEnv(mainSock, upSock),
	})
	if _, err := mgr.Enable(context.Background()); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	defer func() { _, _ = mgr.Disable(context.Background()) }()

	code, dbBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/mediadb/list", nil, nil)
	if code != http.StatusOK || !strings.Contains(dbBody, "mc-vlib-tv_hot") || !strings.Contains(dbBody, "热播剧集") || !strings.Contains(dbBody, "热门动漫") {
		t.Fatalf("mediadb/list missing Douban virtual libraries: code=%d body=%s", code, dbBody)
	}

	code, mdbBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/mdb/mc-vlib-tv_hot", nil, nil)
	if code != http.StatusOK || !strings.Contains(mdbBody, "热播剧集") {
		t.Fatalf("mdb/{guid} missing virtual library detail: code=%d body=%s", code, mdbBody)
	}
	code, rootItemBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/item/mc-vlib-tv_hot", nil, nil)
	if code != http.StatusOK || !strings.Contains(rootItemBody, `"type":"MediaDB"`) || !strings.Contains(rootItemBody, "热播剧集") {
		t.Fatalf("item/{vlib_guid} missing MediaDB root: code=%d body=%s", code, rootItemBody)
	}

	code, sumBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/mediadb/sum", nil, nil)
	if code != http.StatusOK || !strings.Contains(sumBody, "mc-vlib-tv_hot") {
		t.Fatalf("mediadb/sum missing virtual library count: code=%d body=%s", code, sumBody)
	}

	// 1d. user/getData intercepts virtual library guid & key (prevents mobile "网络异常")
	for _, field := range []string{"guid", "key"} {
		udReq, _ := json.Marshal(map[string]string{field: "mc-vlib-tv_hot"})
		code, udBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/user/getData", map[string]string{"Content-Type": "application/json"}, udReq)
		if code != http.StatusOK || !strings.Contains(udBody, `"code":0`) {
			t.Fatalf("user/getData(%s) failed: code=%d body=%s", field, code, udBody)
		}
	}

	// Default inline mode: poster wall returns TV card directly (no duplicate folder wall)
	ilReq, _ := json.Marshal(map[string]any{"ancestor_guid": "mc-vlib-tv_hot", "page": 1, "page_size": 24})
	code, ilBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/item/list", map[string]string{"Content-Type": "application/json"}, ilReq)
	if code != http.StatusOK || !strings.Contains(ilBody, "/mc-poster/") || !strings.Contains(ilBody, "凡人修仙传") || !strings.Contains(ilBody, `"type":"TV"`) {
		t.Fatalf("item/list inline poster wall unexpected: code=%d body=%s", code, ilBody)
	}

	var ilParsed struct {
		Data struct {
			List []struct {
				GUID string `json:"guid"`
				Type string `json:"type"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(ilBody), &ilParsed); err != nil || len(ilParsed.Data.List) == 0 {
		t.Fatalf("failed to parse poster wall list: err=%v body=%s", err, ilBody)
	}
	chartGUID := ilParsed.Data.List[0].GUID

	const (
		androidUA = "Dalvik/2.1.0 (Linux; U; Android 14; Pixel 8 Build/AP2A.240805.005) okhttp/4.9.0"
		tvUA      = "1.4.2 (com.trim.tv; build:14209; Android 35) okHttp/4.9.0"
	)
	for _, tc := range []struct {
		label string
		ua    string
	}{
		{"android", androidUA},
		{"tv", tvUA},
	} {
		code, uaBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/item/list",
			map[string]string{"Content-Type": "application/json", "User-Agent": tc.ua}, ilReq)
		if code != http.StatusOK {
			t.Fatalf("%s item/list code=%d body=%s", tc.label, code, uaBody)
		}
		assertClientListCardFields(t, uaBody, tc.label)
	}

	// 2. Single-season TV detail + Season list (1 season with poster) + Episode list + PlayInfo + StreamList qualities[]
	code, seasonBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/season/list/"+chartGUID, map[string]string{"User-Agent": tvUA}, nil)
	if code != http.StatusOK || !strings.Contains(seasonBody, "/mc-poster/") {
		t.Fatalf("season/list code=%d body=%s", code, seasonBody)
	}
	var seasonParsed struct {
		Data []struct {
			GUID  string `json:"guid"`
			Title string `json:"title"`
			Type  string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(seasonBody), &seasonParsed); err != nil || len(seasonParsed.Data) != 1 {
		t.Fatalf("season/list inline expected 1 season, err=%v body=%s", err, seasonBody)
	}
	firstSeasonGUID := seasonParsed.Data[0].GUID

	// Top blue play button sends play/info with season_guid -> must NOT return 404 / "资源不存在"
	piReq, _ := json.Marshal(map[string]string{"item_guid": firstSeasonGUID})
	code, piBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/info", map[string]string{"Content-Type": "application/json"}, piReq)
	if code != http.StatusOK || !strings.Contains(piBody, `"code":0`) || !strings.Contains(piBody, `"media_guid"`) {
		t.Fatalf("play/info by season_guid failed: code=%d body=%s", code, piBody)
	}

	// Stream list returns multi-Quark qualities[] for mid-play switching
	code, slBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/stream/list/"+firstSeasonGUID, nil, nil)
	if code != http.StatusOK || !strings.Contains(slBody, "源1 · ") || !strings.Contains(slBody, "源2 · ") {
		t.Fatalf("stream/list missing multi-source qualities: code=%d body=%s", code, slBody)
	}

	code, epListBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/episode/list/"+firstSeasonGUID, map[string]string{"User-Agent": tvUA}, nil)
	if code != http.StatusOK {
		t.Fatalf("episode/list code=%d body=%s", code, epListBody)
	}
	var epParsed struct {
		Data []struct {
			GUID string `json:"guid"`
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(epListBody), &epParsed); err != nil || len(epParsed.Data) == 0 {
		t.Fatalf("episode/list expected non-empty, err=%v body=%s", err, epListBody)
	}
	firstEpGUID := epParsed.Data[0].GUID
	if firstEpGUID == "" || epParsed.Data[0].Type != "Episode" {
		t.Fatalf("unexpected first episode: %+v", epParsed.Data[0])
	}

	code, epItemBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/item/"+firstEpGUID, map[string]string{"User-Agent": tvUA}, nil)
	if code != http.StatusOK {
		t.Fatalf("item/{ep_guid} code=%d body=%s", code, epItemBody)
	}
	var epItem struct {
		Code int `json:"code"`
		Data struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(epItemBody), &epItem); err != nil {
		t.Fatalf("parse item/{ep_guid}: %v", err)
	}
	if epItem.Code != 0 || epItem.Data.Type != "Episode" {
		t.Fatalf("item/{ep_guid} expected code=0 type=Episode, got code=%d type=%q body=%s", epItem.Code, epItem.Data.Type, epItemBody)
	}

	code, sBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/search/list?q=%E5%87%A1%E4%BA%BA", nil, nil)
	if code != http.StatusOK || strings.Contains(sBody, "壁纸") || !strings.Contains(sBody, "/mc-poster/") {
		t.Fatalf("search noise filter or poster enrichment failed: code=%d body=%s", code, sBody)
	}

	recReq, _ := json.Marshal(map[string]string{"item_guid": "mc-chart-123"})
	code, recBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/record", map[string]string{"Content-Type": "application/json"}, recReq)
	if code != http.StatusOK || !strings.Contains(recBody, `"code":0`) {
		t.Fatalf("play/record absorb failed: code=%d body=%s", code, recBody)
	}
}

func TestWebHLSBridge_CORSRewriteAndNative302(t *testing.T) {
	upstreamCDN := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/master.m3u8" {
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:5.0,\nseg1.ts\n#EXT-X-ENDLIST\n"))
			return
		}
		if r.URL.Path == "/seg1.ts" {
			_, _ = w.Write([]byte("TS-SEGMENT-BYTES"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstreamCDN.Close()

	br, err := NewHLSBridge()
	if err != nil {
		t.Fatalf("NewHLSBridge: %v", err)
	}
	evLog := NewEventLog(20)
	orch := NewPlayOrchestrator(func(_ context.Context, _ string, _ int) (QualityStream, error) {
		return QualityStream{URL: upstreamCDN.URL + "/master.m3u8", Resolution: "4k", Format: "hls"}, nil
	}, OrchestratorConfig{
		ShortWait: 200 * time.Millisecond,
		HLSBridge: br,
		EventLog:  evLog,
	})

	webReq := httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-web/main.m3u8?q=4k&mode=hls", nil)
	webReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0.0.0 Safari/537.36")
	wRec := httptest.NewRecorder()
	orch.HandleMediaDeliver(wRec, webReq, "mg-web")
	if wRec.Code != http.StatusOK || wRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("expected 200 CORS m3u8 for Web UA, got code=%d acao=%q", wRec.Code, wRec.Header().Get("Access-Control-Allow-Origin"))
	}
	if !strings.Contains(wRec.Body.String(), "/v/media/mc/seg.ts?u=") {
		t.Fatalf("expected rewritten seg.ts URL in manifest: %s", wRec.Body.String())
	}

	var segURL string
	for _, line := range strings.Split(wRec.Body.String(), "\n") {
		if strings.HasPrefix(line, "/v/media/mc/seg.ts?") {
			segURL = line
			break
		}
	}
	segRec := httptest.NewRecorder()
	br.ServeSegment(segRec, httptest.NewRequest(http.MethodGet, segURL, nil))
	if segRec.Code != http.StatusOK || segRec.Body.String() != "TS-SEGMENT-BYTES" || segRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("ServeSegment failed: code=%d body=%q", segRec.Code, segRec.Body.String())
	}

	tvReq := httptest.NewRequest(http.MethodGet, "/v/media/mc/mg-web/main.m3u8?q=4k&mode=hls", nil)
	tvReq.Header.Set("User-Agent", "com.trim.tv/1.1.0 (AndroidTV)")
	tvRec := httptest.NewRecorder()
	orch.HandleMediaDeliver(tvRec, tvReq, "mg-web")
	if tvRec.Code != http.StatusFound || tvRec.Header().Get("Location") != upstreamCDN.URL+"/master.m3u8" {
		t.Fatalf("expected 302 for TV UA, got code=%d loc=%q", tvRec.Code, tvRec.Header().Get("Location"))
	}

	if len(evLog.List("all", 10)) < 2 {
		t.Fatalf("expected EventLog entries recorded")
	}
	evLog.Add(LogEntry{Level: "error", Stage: "play", Message: "err-sample"})
	errs := evLog.List("error", 10)
	if len(errs) != 1 || errs[0].Message != "err-sample" {
		t.Fatalf("EventLog error filter mismatch: %+v", errs)
	}
}

func TestHLSBridge_SWRKeepaheadAndDirect206(t *testing.T) {
	var (
		m3u8Hits     atomic.Int32
		segHits      [4]atomic.Int32
		rawHits      atomic.Int32
		lastRawRange atomic.Value
		lastRawCookie atomic.Value
	)
	segPayload := func(i int) []byte {
		return []byte(fmt.Sprintf("SEGMENT-%d-BYTES", i))
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/playlist.m3u8":
			m3u8Hits.Add(1)
			body := "#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:5.0,\nseg0.ts\n#EXTINF:5.0,\nseg1.ts\n#EXTINF:5.0,\nseg2.ts\n#EXTINF:5.0,\nseg3.ts\n#EXT-X-ENDLIST\n"
			_, _ = w.Write([]byte(body))
			return
		case "/seg0.ts":
			segHits[0].Add(1)
			_, _ = w.Write(segPayload(0))
			return
		case "/seg1.ts":
			segHits[1].Add(1)
			_, _ = w.Write(segPayload(1))
			return
		case "/seg2.ts":
			segHits[2].Add(1)
			_, _ = w.Write(segPayload(2))
			return
		case "/seg3.ts":
			segHits[3].Add(1)
			_, _ = w.Write(segPayload(3))
			return
		case "/raw.mp4":
			rawHits.Add(1)
			lastRawRange.Store(r.Header.Get("Range"))
			lastRawCookie.Store(r.Header.Get("Cookie"))
			if r.Header.Get("Cookie") != "k=v" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.Header.Get("Range") != "bytes=10-19" {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", "bytes 10-19/100")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("0123456789"))
			return
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	br, err := NewHLSBridge()
	if err != nil {
		t.Fatalf("NewHLSBridge: %v", err)
	}

	manifestURL := upstream.URL + "/playlist.m3u8"
	req1 := httptest.NewRequest(http.MethodGet, "/v/media/mc/main.m3u8", nil)
	rec1 := httptest.NewRecorder()
	if err := br.ServeRewrittenM3U8(rec1, req1, manifestURL); err != nil {
		t.Fatalf("ServeRewrittenM3U8 #1: %v", err)
	}
	if rec1.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(rec1.Body.String()), "#EXTM3U") {
		t.Fatalf("ServeRewrittenM3U8 #1 bad response: code=%d body=%q", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodGet, "/v/media/mc/main.m3u8", nil)
	rec2 := httptest.NewRecorder()
	if err := br.ServeRewrittenM3U8(rec2, req2, manifestURL); err != nil {
		t.Fatalf("ServeRewrittenM3U8 #2: %v", err)
	}
	if m3u8Hits.Load() != 1 {
		t.Fatalf("expected SWR m3u8 upstream hits=1, got %d", m3u8Hits.Load())
	}

	waitUntil(t, 2*time.Second, "prefetch first 3 segments", func() bool {
		return segHits[0].Load() >= 1 && segHits[1].Load() >= 1 && segHits[2].Load() >= 1
	})
	if segHits[3].Load() != 0 {
		t.Fatalf("prefetch should not fetch seg3 yet, got %d", segHits[3].Load())
	}

	var seg0URL, seg1URL string
	for _, line := range strings.Split(rec1.Body.String(), "\n") {
		if strings.HasPrefix(line, segProxyPath+"?") {
			if seg0URL == "" {
				seg0URL = line
			} else if seg1URL == "" {
				seg1URL = line
				break
			}
		}
	}
	if seg0URL == "" || seg1URL == "" {
		t.Fatalf("rewritten manifest missing proxied seg URLs: %q", rec1.Body.String())
	}

	beforeSeg0 := segHits[0].Load()
	segRec := httptest.NewRecorder()
	br.ServeSegment(segRec, httptest.NewRequest(http.MethodGet, seg0URL, nil))
	if segRec.Code != http.StatusOK || segRec.Body.String() != string(segPayload(0)) {
		t.Fatalf("ServeSegment seg0 failed: code=%d body=%q", segRec.Code, segRec.Body.String())
	}
	if segHits[0].Load() != beforeSeg0 {
		t.Fatalf("ServeSegment seg0 should hit cache, upstream hits changed %d -> %d", beforeSeg0, segHits[0].Load())
	}

	// Request seg1 (idx=1) to trigger keepahead for idx+2 = seg3
	seg1Rec := httptest.NewRecorder()
	br.ServeSegment(seg1Rec, httptest.NewRequest(http.MethodGet, seg1URL, nil))
	if seg1Rec.Code != http.StatusOK || seg1Rec.Body.String() != string(segPayload(1)) {
		t.Fatalf("ServeSegment seg1 failed: code=%d body=%q", seg1Rec.Code, seg1Rec.Body.String())
	}

	waitUntil(t, 2*time.Second, "keepahead seg3", func() bool {
		return segHits[3].Load() >= 1
	})

	directReq := httptest.NewRequest(http.MethodGet, "/v/media/mc/direct", nil)
	directReq.Header.Set("Range", "bytes=10-19")
	directRec := httptest.NewRecorder()
	br.ServeDirect(directRec, directReq, upstream.URL+"/raw.mp4", map[string]string{"Cookie": "k=v"})
	if directRec.Code != http.StatusPartialContent {
		t.Fatalf("ServeDirect expected 206, got %d body=%q", directRec.Code, directRec.Body.String())
	}
	if directRec.Header().Get("Content-Range") != "bytes 10-19/100" {
		t.Fatalf("ServeDirect Content-Range=%q", directRec.Header().Get("Content-Range"))
	}
	if directRec.Body.String() != "0123456789" {
		t.Fatalf("ServeDirect body=%q", directRec.Body.String())
	}
	if rawHits.Load() != 1 {
		t.Fatalf("expected one raw.mp4 upstream hit, got %d", rawHits.Load())
	}
	if v, _ := lastRawRange.Load().(string); v != "bytes=10-19" {
		t.Fatalf("ServeDirect Range=%q", v)
	}
	if v, _ := lastRawCookie.Load().(string); v != "k=v" {
		t.Fatalf("ServeDirect Cookie=%q", v)
	}
}

func TestClientProfile_FiveClientsAndPlayLink(t *testing.T) {
	cases := []struct {
		ua     string
		kind   string
		strict bool
	}{
		{"1.0 (com.trim.media.ohar; Unknown) Flutter/3.11", ClientHarmony, false},
		{"FnTV/1.0 (com.fn.tv; tvOS 18) Alamofire/5.9", ClientTV, true},
		{"1.4.2 (com.trim.tv; build:14209; Android 35) okHttp/4.9.0", ClientTV, true},
		{"Runner/1.12.2 (com.trim.media.ios; iOS 18) Alamofire/5.11", ClientIOS, false},
		{"Dalvik/2.1.0 (Linux; U; Android 14) okhttp/4.9.0", ClientAndroid, false},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X) trimemedia-web", ClientWeb, false},
	}
	for _, tc := range cases {
		p := parseClientProfile(tc.ua)
		if p.Kind != tc.kind || p.StrictCard != tc.strict {
			t.Fatalf("ua=%q got kind=%s strict=%v, want kind=%s strict=%v", tc.ua, p.Kind, p.StrictCard, tc.kind, tc.strict)
		}
	}

	// Harmony gets absolute play_link; iOS keeps relative
	hReq := httptest.NewRequest(http.MethodPost, "http://192.0.2.10:5666/v/api/v1/play/play", nil)
	hReq.Header.Set("User-Agent", "1.0 (com.trim.media.ohar; OpenHarmony) Flutter/3.11")
	if got := formatPlayLinkForClient(hReq, "/v/media/mc/abc/direct"); got != "http://192.0.2.10:5666/v/media/mc/abc/direct" {
		t.Fatalf("harmony play_link=%q", got)
	}
	iReq := httptest.NewRequest(http.MethodPost, "http://192.0.2.10:5666/v/api/v1/play/play", nil)
	iReq.Header.Set("User-Agent", "Runner/1.12.2 (com.trim.media.ios; iOS 18) Alamofire/5.11")
	if got := formatPlayLinkForClient(iReq, "/v/media/mc/abc/direct"); got != "/v/media/mc/abc/direct" {
		t.Fatalf("ios play_link=%q", got)
	}

	// iOS native prefers /direct even when WebPlayable=false (MKV/HEVC)
	orch := NewPlayOrchestrator(func(_ context.Context, _ string, _ int) (QualityStream, error) {
		return QualityStream{
			URL:         "https://cdn.example/4k.m3u8",
			Format:      "hls",
			OriginalURL: "https://cdn.example/raw.mkv",
			WebPlayable: false,
		}, nil
	}, OrchestratorConfig{ShortWait: 500 * time.Millisecond})
	orch.cache["mg1"] = cacheEntry{
		stream: QualityStream{
			URL:         "https://cdn.example/4k.m3u8",
			Format:      "hls",
			OriginalURL: "https://cdn.example/raw.mkv",
			WebPlayable: false,
		},
		expiresAt: time.Now().Add(time.Minute),
	}
	iosRec := httptest.NewRecorder()
	orch.HandlePlayHandshake(iosRec, iReq, "mg1", "vg1", "HLS")
	if !strings.Contains(iosRec.Body.String(), `"/v/media/mc/mg1/direct"`) || !strings.Contains(iosRec.Body.String(), `"wrapper":"MP4"`) {
		t.Fatalf("iOS should prefer /direct MP4, got %s", iosRec.Body.String())
	}
	webReq := httptest.NewRequest(http.MethodPost, "http://192.0.2.10:5666/v/api/v1/play/play", nil)
	webReq.Header.Set("User-Agent", "Mozilla/5.0 Chrome/120.0.0.0")
	webRec := httptest.NewRecorder()
	orch.HandlePlayHandshake(webRec, webReq, "mg1", "vg1", "HLS")
	if !strings.Contains(webRec.Body.String(), `"/v/media/mc/mg1/main.m3u8`) {
		t.Fatalf("Web with WebPlayable=false should fallback to HLS, got %s", webRec.Body.String())
	}

	// TV normalizeDetailForClient keeps all fields and normalizes nested dates/status
	rawDetail := map[string]any{
		"title":        "test",
		"can_play":     1,
		"release_date": "2026",
		"status":       "在线",
		"item": map[string]any{
			"air_date": "2025",
			"status":   "在线",
		},
	}
	norm := normalizeDetailForClient(rawDetail, "FnTV/1.0 (com.fn.tv; tvOS 18)").(map[string]any)
	if norm["release_date"] != "2026-01-01" || norm["status"] != "1" || norm["can_play"] != 1 {
		t.Fatalf("TV detail normalization failed: %+v", norm)
	}
	nested := norm["item"].(map[string]any)
	if nested["air_date"] != "2025-01-01" || nested["status"] != "1" {
		t.Fatalf("TV nested detail normalization failed: %+v", nested)
	}
}

func TestPhase1_StatePersistenceEdgeAPIsAndNonOKDiag(t *testing.T) {
	tmp, err := os.MkdirTemp("", "mc-p1-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	mainSock := filepath.Join(tmp, "tm.sock")
	upSock := filepath.Join(tmp, "tm_up.sock")
	dataDir := filepath.Join(tmp, "data")

	stopOfficial := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/api/v1/favorite/list":
			writeJSON(w, http.StatusOK, fnOK(map[string]any{"list": []any{}, "total": 0}))
		case "/v/api/v1/play/list":
			writeJSON(w, http.StatusOK, fnOK([]any{}))
		case "/v/api/v1/item/unknown-official-guid":
			writeJSON(w, http.StatusOK, map[string]any{"code": -6, "msg": "资源不存在", "data": nil})
		default:
			writeJSON(w, http.StatusOK, fnOK([]any{}))
		}
	}))
	defer stopOfficial()

	deps := Deps{
		DataDir:  dataDir,
		Settings: &memSettings{},
		Chart: &fakeChart{items: []HotMediaItem{
			{ID: "d99", Title: "三体", PosterURL: "https://img3.doubanio.com/santi.jpg", Rating: 8.7, Year: "2023", Subtitle: "2023 / 中国大陆 / 科幻 / 张鲁一 于和伟", MediaType: "tv"},
		}},
		Search: &fakeSearch{items: []SearchCandidate{
			{URL: "https://pan.quark.cn/s/santi1", Title: "三体 (2023) 4K 全30集", Source: "tg:test", EpisodeCount: 30},
		}},
		Resolver: &fakeResolver{fn: func(_ context.Context, _, _, _, _, _ string) (QualityStream, error) {
			return QualityStream{URL: "https://cdn.example/santi.m3u8", Resolution: "4k", Format: "hls"}, nil
		}},
		EnvOpts: validTestEnv(mainSock, upSock),
	}

	mgr := NewManager(deps)
	if _, err := mgr.Enable(context.Background()); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	// Populate search item
	code, sBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/search/list?q=%E4%B8%89%E4%BD%93", nil, nil)
	if code != http.StatusOK || !strings.Contains(sBody, "三体") {
		t.Fatalf("search failed: code=%d body=%s", code, sBody)
	}
	var sParsed struct {
		Data []struct {
			GUID string `json:"guid"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(sBody), &sParsed); err != nil || len(sParsed.Data) == 0 {
		t.Fatalf("parse search failed: %v body=%s", err, sBody)
	}
	vtGUID := sParsed.Data[0].GUID

	// 1. person/list
	code, pBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/person/list/"+vtGUID, nil, nil)
	if code != http.StatusOK || !strings.Contains(pBody, `"code":0`) {
		t.Fatalf("person/list failed: code=%d body=%s", code, pBody)
	}

	// 2. favorite PUT + favorite/list
	favReq, _ := json.Marshal(map[string]string{"item_guid": vtGUID})
	code, favBody, _ := doUnixHTTP(t, mainSock, http.MethodPut, "/v/api/v1/item/favorite", map[string]string{"Content-Type": "application/json"}, favReq)
	if code != http.StatusOK || !strings.Contains(favBody, `"code":0`) {
		t.Fatalf("item/favorite PUT failed: code=%d body=%s", code, favBody)
	}
	code, flBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/favorite/list", map[string]string{"Content-Type": "application/json"}, []byte(`{}`))
	if code != http.StatusOK || !strings.Contains(flBody, vtGUID) {
		t.Fatalf("favorite/list missing virtual item: code=%d body=%s", code, flBody)
	}

	// 3. watched + play/setConfigByItem
	code, wBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/item/watched", map[string]string{"Content-Type": "application/json"}, favReq)
	if code != http.StatusOK || !strings.Contains(wBody, `"code":0`) {
		t.Fatalf("item/watched failed: code=%d body=%s", code, wBody)
	}
	code, cfgBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/setConfigByItem", map[string]string{"Content-Type": "application/json"}, favReq)
	if code != http.StatusOK || !strings.Contains(cfgBody, `"code":0`) {
		t.Fatalf("play/setConfigByItem failed: code=%d body=%s", code, cfgBody)
	}

	// 4. play/record + play/list (continue watching)
	recReq, _ := json.Marshal(map[string]any{"item_guid": vtGUID, "ts": 120, "duration": 2400})
	code, _ , _ = doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/record", map[string]string{"Content-Type": "application/json"}, recReq)
	if code != http.StatusOK {
		t.Fatalf("play/record failed: %d", code)
	}
	code, plBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/play/list", nil, nil)
	if code != http.StatusOK || !strings.Contains(plBody, vtGUID) || !strings.Contains(plBody, `"ts":120`) {
		t.Fatalf("play/list missing virtual progress: code=%d body=%s", code, plBody)
	}

	// 5. play/play with item_guid ONLY (no media_guid)
	ppReq, _ := json.Marshal(map[string]string{"item_guid": vtGUID})
	code, ppBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/play", map[string]string{"Content-Type": "application/json"}, ppReq)
	if code != http.StatusOK || !strings.Contains(ppBody, "/v/media/mc/") {
		t.Fatalf("play/play item_guid fallback failed: code=%d body=%s", code, ppBody)
	}

	// 6. api nonok transparent diagnostic log
	code, _, _ = doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/item/unknown-official-guid", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("nonok passthrough code=%d", code)
	}
	foundNonOK := false
	for _, entry := range mgr.Logs("all", 50) {
		if entry.Stage == "nonok" && strings.Contains(entry.Message, "code=-6") {
			foundNonOK = true
			break
		}
	}
	if !foundNonOK {
		t.Fatalf("expected nonok diagnostic log for upstream code=-6")
	}

	// 7. Shutdown persists snapshot; new Manager restores vtGUID & playstate after restart!
	mgr.Shutdown(context.Background())

	mgr2 := NewManager(deps)
	if _, err := mgr2.Enable(context.Background()); err != nil {
		t.Fatalf("mgr2 Enable failed: %v", err)
	}
	defer mgr2.Shutdown(context.Background())

	code, restoredItem, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/item/"+vtGUID, nil, nil)
	if code != http.StatusOK || !strings.Contains(restoredItem, "三体") || !strings.Contains(restoredItem, `"is_favorite":1`) {
		t.Fatalf("restored item after restart failed: code=%d body=%s", code, restoredItem)
	}
}

func TestPhase23_DoubanLibsFilterCoexistAndMidPlaySwitch(t *testing.T) {
	tmp, err := os.MkdirTemp("", "mc-p23-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	mainSock := filepath.Join(tmp, "tm.sock")
	upSock := filepath.Join(tmp, "tm_up.sock")

	// Simulate an upstream third-party plugin (e.g., hongguo-ext) occupying mainSock
	stopUpstream := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v/api/ext/whoami" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"app":"hongguo-ext"}`))
			return
		}
		writeJSON(w, http.StatusOK, fnOK([]any{}))
	}))
	defer stopUpstream()

	// Without AllowCoexist -> blocked; with AllowCoexist -> allowed!
	opts := validTestEnv(mainSock, upSock)
	if rep := DetectEnv(context.Background(), opts); rep.CanEnable {
		t.Fatalf("expected third-party conflict to block when AllowCoexist=false")
	}
	opts.AllowCoexist = true
	if rep := DetectEnv(context.Background(), opts); !rep.CanEnable || rep.Owner != "third_party_coexist" {
		t.Fatalf("expected AllowCoexist=true to permit single-chain takeover, got %+v", rep)
	}

	var resolvedShares []string
	mgr := NewManager(Deps{
		DataDir:  filepath.Join(tmp, "data"),
		Settings: &memSettings{},
		Chart: &fakeChart{items: []HotMediaItem{
			{ID: "a1", Title: "三体", PosterURL: "https://img3.doubanio.com/a1.jpg", Rating: 8.7, Year: "2023", Subtitle: "2023 / 中国大陆 / 科幻 悬疑 / 杨磊 / 张鲁一", MediaType: "tv"},
			{ID: "a2", Title: "漫长的季节", PosterURL: "https://img3.doubanio.com/a2.jpg", Rating: 9.4, Year: "2023", Subtitle: "2023 / 中国大陆 / 剧情 犯罪 / 辛爽 / 范伟", MediaType: "tv"},
		}},
		Search: &fakeSearch{items: []SearchCandidate{
			{URL: "https://pan.quark.cn/s/src1", Title: "三体 (2023) 4K DV 全30集", Source: "tg:src1", EpisodeCount: 30},
			{URL: "https://pan.quark.cn/s/src2", Title: "三体 (2023) 4K HDR 全30集", Source: "tg:src2", EpisodeCount: 30},
		}},
		Resolver: &fakeResolver{fn: func(_ context.Context, shareURL, _, _, _, _ string) (QualityStream, error) {
			resolvedShares = append(resolvedShares, shareURL)
			return QualityStream{URL: "https://cdn.example/" + filepath.Base(shareURL) + ".m3u8", Resolution: "4k", Format: "hls"}, nil
		}},
		EnvOpts: opts,
	})
	cfg := mgr.GetConfig()
	cfg.CoexistUpstream = true
	if _, err := mgr.UpdateConfig(context.Background(), cfg); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if _, err := mgr.Enable(context.Background()); err != nil {
		t.Fatalf("Enable with CoexistUpstream failed: %v", err)
	}
	defer mgr.Shutdown(context.Background())

	// Warm charts + verify tag/genres & filter
	mgr.RefreshCharts(context.Background())
	code, tgBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/tag/genres?ancestor_guid=mc-vlib-tv_hot", nil, nil)
	if code != http.StatusOK || !strings.Contains(tgBody, "科幻") || !strings.Contains(tgBody, "2023") {
		t.Fatalf("tag/genres failed: code=%d body=%s", code, tgBody)
	}
	fltReq, _ := json.Marshal(map[string]any{"ancestor_guid": "mc-vlib-tv_hot", "genre": "科幻", "page": 1, "page_size": 10})
	code, fltBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/item/list", map[string]string{"Content-Type": "application/json"}, fltReq)
	if code != http.StatusOK || !strings.Contains(fltBody, "三体") || strings.Contains(fltBody, "漫长的季节") {
		t.Fatalf("native genre filter failed: code=%d body=%s", code, fltBody)
	}

	// Verify mid-play source switch via POST /v/api/v1/media/p (media.resetQuality -> source index 1)
	var listParsed struct {
		Data struct {
			List []struct {
				GUID string `json:"guid"`
			} `json:"list"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(fltBody), &listParsed)
	chartGUID := listParsed.Data.List[0].GUID

	piReq, _ := json.Marshal(map[string]string{"item_guid": chartGUID})
	_, piBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/info", map[string]string{"Content-Type": "application/json"}, piReq)
	var piParsed struct {
		Data struct {
			MediaGUID string `json:"media_guid"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(piBody), &piParsed)
	mg := piParsed.Data.MediaGUID

	// Switch to source index 1 (sourceBitrate(1)) via media/p
	mpReq, _ := json.Marshal(map[string]any{
		"req":      "media.resetQuality",
		"reqid":    "r1",
		"playLink": "/v/media/mc/" + mg + "/main.m3u8?q=4k&mode=hls",
		"quality":  map[string]any{"bitrate": sourceBitrate(1)},
	})
	code, mpBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/media/p", map[string]string{"Content-Type": "application/json"}, mpReq)
	if code != http.StatusOK || !strings.Contains(mpBody, `"result":"succ"`) {
		t.Fatalf("media/p resetQuality failed: code=%d body=%s", code, mpBody)
	}

	// Deliver stream -> should resolve src2!
	code, _, hdr := doUnixHTTP(t, mainSock, http.MethodGet, "/v/media/mc/"+mg+"/main.m3u8?q=4k&mode=hls", nil, nil)
	if code != http.StatusFound || !strings.Contains(hdr.Get("Location"), "src2.m3u8") {
		t.Fatalf("expected switched source src2.m3u8, got code=%d loc=%q resolved=%v", code, hdr.Get("Location"), resolvedShares)
	}
}

func TestRound2_EpisodePlayInfoMP4HandshakeAndDoubanSuggest(t *testing.T) {
	if !isIncompleteIMEQuery("f") || !isIncompleteIMEQuery("f'r") || isIncompleteIMEQuery("凡人") || isIncompleteIMEQuery("007") {
		t.Fatalf("isIncompleteIMEQuery classification failed")
	}

	// Mock Douban instant suggest server + mock Quark MP4 stream server
	mp4Payload := []byte("0000ftypisom0000moov_mock_mp4_bytes_for_range_test")
	mp4Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(mp4Payload)-1, len(mp4Payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(mp4Payload)
	}))
	defer mp4Srv.Close()

	suggestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, []map[string]any{
			{
				"id":        "37457082",
				"title":     "凡人修仙传 年番4",
				"sub_title": "凡人修仙传 年番4",
				"img":       "https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2937733578.jpg",
				"year":      "2026",
				"episode":   "52",
				"type":      "movie",
			},
		})
	}))
	defer suggestSrv.Close()

	tmp, err := os.MkdirTemp("", "mc-r2-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	mainSock := filepath.Join(tmp, "tm.sock")
	upSock := filepath.Join(tmp, "tm_up.sock")
	stopOfficial := startTestUnixServer(t, mainSock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, fnOK([]any{}))
	}))
	defer stopOfficial()

	var searchCalls atomic.Int32
	var resolveAttempts atomic.Int32
	mgr := NewManager(Deps{
		DataDir:  filepath.Join(tmp, "data"),
		Settings: &memSettings{},
		Chart:    &fakeChart{},
		Search: &fakeSearchCounted{
			onCall: func() { searchCalls.Add(1) },
			items: []SearchCandidate{
				{URL: "https://pan.quark.cn/s/bad1", Title: "凡人修仙传 年番4 4K", Source: "tg:bad1", EpisodeCount: 52},
				{URL: "https://pan.quark.cn/s/good2", Title: "凡人修仙传 年番4 1080P", Source: "tg:good2", EpisodeCount: 52},
			},
		},
		Resolver: &fakeResolver{fn: func(_ context.Context, shareURL, _, _, _, _ string) (QualityStream, error) {
			resolveAttempts.Add(1)
			if strings.Contains(shareURL, "bad1") {
				return QualityStream{}, errors.New("primary source expired")
			}
			// Return a Quark transcoded MP4 stream (like "我的有罪之人")!
			return QualityStream{
				URL:        mp4Srv.URL + "/transcode.mp4?flag=ho",
				Resolution: "1080p",
				Format:     "mp4",
				ExpiresAt:  time.Now().Add(20 * time.Minute),
			}, nil
		}},
		EnvOpts: validTestEnv(mainSock, upSock),
	})
	mgr.bridge.suggester.endpoint = suggestSrv.URL
	if _, err := mgr.Enable(context.Background()); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	defer mgr.Shutdown(context.Background())

	// 1. IME incomplete query "f'r" must NOT hit PanSou
	code, _, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/search/list?q=f%27r", nil, nil)
	if code != http.StatusOK || searchCalls.Load() != 0 {
		t.Fatalf("IME guard failed: code=%d searchCalls=%d", code, searchCalls.Load())
	}

	// 2. Instant Douban suggest search returns card immediately
	code, srBody, _ := doUnixHTTP(t, mainSock, http.MethodGet, "/v/api/v1/search/list?q=%E5%87%A1%E4%BA%BA", nil, nil)
	if code != http.StatusOK || !strings.Contains(srBody, "凡人修仙传") {
		t.Fatalf("instant search failed: code=%d body=%s", code, srBody)
	}
	var srParsed struct {
		Data []struct {
			GUID string `json:"guid"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(srBody), &srParsed)
	if len(srParsed.Data) == 0 {
		t.Fatalf("expected >=1 search card")
	}
	cardGUID := srParsed.Data[0].GUID

	// 3. play/info must return type=="Episode" and non-empty parent_guid so fnOS renders the bottom-right episode button!
	piReq, _ := json.Marshal(map[string]string{"item_guid": cardGUID})
	code, piBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/info", map[string]string{"Content-Type": "application/json"}, piReq)
	var piParsed struct {
		Data struct {
			Type       string `json:"type"`
			ParentGUID string `json:"parent_guid"`
			MediaGUID  string `json:"media_guid"`
			Item       struct {
				Type       string `json:"type"`
				ParentGUID string `json:"parent_guid"`
			} `json:"item"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(piBody), &piParsed)
	if code != http.StatusOK || piParsed.Data.Type != "Episode" || piParsed.Data.ParentGUID == "" || piParsed.Data.Item.Type != "Episode" {
		t.Fatalf("play/info missing Episode/parent_guid for episode button: code=%d body=%s", code, piBody)
	}

	// 4. play/play for Web Chrome must auto-fallback bad1 -> good2 AND return wrapper=="MP4" + /direct play_link!
	ppReq, _ := json.Marshal(map[string]string{"media_guid": piParsed.Data.MediaGUID})
	code, ppBody, _ := doUnixHTTP(t, mainSock, http.MethodPost, "/v/api/v1/play/play", map[string]string{
		"Content-Type": "application/json",
		"User-Agent":   "Mozilla/5.0 Chrome/120.0",
	}, ppReq)
	var ppParsed struct {
		Data struct {
			Wrapper  string `json:"wrapper"`
			PlayLink string `json:"play_link"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(ppBody), &ppParsed)
	if code != http.StatusOK || ppParsed.Data.Wrapper != "MP4" || !strings.Contains(ppParsed.Data.PlayLink, "/direct") {
		t.Fatalf("expected MP4 + /direct handshake after fallback, got code=%d body=%s", code, ppBody)
	}

	// 5. Fetching play_link (/direct) must return 206 Range MP4 with CORS header (not 302 to CORS-blocked Quark)!
	code, directBody, hdr := doUnixHTTP(t, mainSock, http.MethodGet, ppParsed.Data.PlayLink, map[string]string{
		"User-Agent": "Mozilla/5.0 Chrome/120.0",
		"Range":      "bytes=0-15",
	}, nil)
	if code != http.StatusPartialContent || hdr.Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(directBody, "ftypisom") {
		t.Fatalf("expected 206 same-origin MP4 proxy, got code=%d cors=%q body=%q", code, hdr.Get("Access-Control-Allow-Origin"), directBody)
	}
}

type fakeSearchCounted struct {
	onCall func()
	items  []SearchCandidate
}

func (f *fakeSearchCounted) SearchQuarkForFnMedia(_ context.Context, _ string, _ int) ([]SearchCandidate, error) {
	if f.onCall != nil {
		f.onCall()
	}
	return f.items, nil
}