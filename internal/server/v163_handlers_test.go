package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/lifecycle"
	"mooncast/internal/pansou"
	"mooncast/internal/quark"
	"mooncast/internal/scraper"
)

func setupV163TestServer(t *testing.T, withScraper bool) (*database.DB, *Auth, *Handler, http.Handler, string, string) {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	db, err := database.Open(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		t.Fatalf("EnsureSecuritySecrets: %v", err)
	}

	auth := NewAuth(db)
	adminUser := &database.User{
		Username:     "admin",
		DisplayName:  "Admin",
		PasswordHash: "x",
		Role:         "admin",
	}
	if _, err := db.CreateUser(ctx, adminUser); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	normalUser := &database.User{
		Username:     "alice",
		DisplayName:  "Alice",
		PasswordHash: "x",
		Role:         "user",
	}
	if _, err := db.CreateUser(ctx, normalUser); err != nil {
		t.Fatalf("create user: %v", err)
	}
	adminTok, err := auth.IssueToken(ctx, adminUser)
	if err != nil {
		t.Fatalf("issue admin token: %v", err)
	}
	userTok, err := auth.IssueToken(ctx, normalUser)
	if err != nil {
		t.Fatalf("issue user token: %v", err)
	}

	qCli, _ := quark.NewClient(db, slog.Default())
	tvSvc := quark.NewTVService(db, slog.Default())
	ps := pansou.NewFacade(db, tmpDir, slog.Default())
	var sc *scraper.Service
	if withScraper {
		sc = scraper.NewService(db, tmpDir, slog.Default())
	}
	lc := lifecycle.NewService(db, qCli, nil, sc, slog.Default())

	h := NewHandler(db, tmpDir, auth, qCli, tvSvc, nil, ps, nil, sc, lc, nil, nil, nil, nil, slog.Default())
	return db, auth, h, NewRouter(h), adminTok, userTok
}

func doJSONReq(router http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestExtractEpisodeNumMultiSeason(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"第2季 第5集", 5},
		{"第10季 第12集", 12},
		{"第 12 集", 12},
		{"Show.S02E05.2160p.mkv", 5},
		{"148 4K.mp4", 148},
	}
	for _, tc := range cases {
		if got := extractEpisodeNum(tc.in); got != tc.want {
			t.Fatalf("extractEpisodeNum(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestDestroyPreviewForceFlagAndAdminNormalClose(t *testing.T) {
	ctx := context.Background()
	db, _, _, router, adminTok, userTok := setupV163TestServer(t, false)
	now := time.Now().Unix()

	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-adm", UserID: 1, ShareURL: "https://pan.quark.cn/s/adm",
		Status: "active", LastHeartbeat: now, CreatedAt: now,
	})
	// Admin normal close (no ?force=1) with default 72h -> cached, NOT destroyed!
	rec := doJSONReq(router, http.MethodDelete, "/api/v1/preview/s-adm", adminTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin normal close status=%d body=%s", rec.Code, rec.Body.String())
	}
	s, _ := db.GetPreviewSession(ctx, "s-adm")
	if s.Status != "cached" {
		t.Fatalf("expected admin normal close -> cached, got %q", s.Status)
	}

	// Non-admin with ?force=1 cannot force destroy admin's session (403)
	rec = doJSONReq(router, http.MethodDelete, "/api/v1/preview/s-adm?force=1", userTok, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin force close of other's session, got %d", rec.Code)
	}

	// Non-admin with ?force=1 on own session still treats force=false -> cached!
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-usr", UserID: 2, ShareURL: "https://pan.quark.cn/s/usr",
		Status: "active", LastHeartbeat: now, CreatedAt: now,
	})
	rec = doJSONReq(router, http.MethodDelete, "/api/v1/preview/s-usr?force=1", userTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("user close status=%d body=%s", rec.Code, rec.Body.String())
	}
	su, _ := db.GetPreviewSession(ctx, "s-usr")
	if su.Status != "cached" {
		t.Fatalf("expected non-admin ?force=1 ignored (cached), got %q", su.Status)
	}

	// Admin with ?force=1 -> destroyed!
	rec = doJSONReq(router, http.MethodDelete, "/api/v1/preview/s-adm?force=1", adminTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin force close status=%d body=%s", rec.Code, rec.Body.String())
	}
	s, _ = db.GetPreviewSession(ctx, "s-adm")
	if s.Status != "destroyed" {
		t.Fatalf("expected admin ?force=1 -> destroyed, got %q", s.Status)
	}
}

func TestSettingsAndTrackScheduleEndpoints(t *testing.T) {
	ctx := context.Background()
	db, _, h, router, adminTok, userTok := setupV163TestServer(t, false)

	// getSettings omits preview_ttl_minutes and shows preview_cache_hours=72
	rec := doJSONReq(router, http.MethodGet, "/api/v1/settings", adminTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("getSettings failed: %d %s", rec.Code, rec.Body.String())
	}
	var settingsResp struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &settingsResp)
	if _, exists := settingsResp.Data["preview_ttl_minutes"]; exists {
		t.Fatalf("expected preview_ttl_minutes removed from getSettings")
	}
	if settingsResp.Data["preview_cache_hours"] != "72" {
		t.Fatalf("expected preview_cache_hours=72, got %v", settingsResp.Data["preview_cache_hours"])
	}

	// updateSettings: 0 and 720 accepted; -1, 721, abc rejected
	for _, valid := range []string{"0", "720", "24"} {
		rec = doJSONReq(router, http.MethodPut, "/api/v1/settings", adminTok, `{"preview_cache_hours":"`+valid+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected preview_cache_hours=%s accepted, got %d %s", valid, rec.Code, rec.Body.String())
		}
		if got, _ := db.GetSetting(ctx, "preview_cache_hours"); got != valid {
			t.Fatalf("expected stored preview_cache_hours=%s, got %q", valid, got)
		}
	}
	for _, bad := range []string{"-1", "721", "abc"} {
		rec = doJSONReq(router, http.MethodPut, "/api/v1/settings", adminTok, `{"preview_cache_hours":"`+bad+`"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected preview_cache_hours=%s rejected with 400, got %d", bad, rec.Code)
		}
	}

	// Track schedule enabled toggle + schedule preservation
	rec = doJSONReq(router, http.MethodGet, "/api/v1/subscriptions/schedule", userTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("getTrackSchedule failed: %d", rec.Code)
	}
	var schedGet struct {
		Data struct {
			Enabled  bool `json:"enabled"`
			AutoFind bool `json:"auto_find"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &schedGet)
	if !schedGet.Data.Enabled {
		t.Fatalf("expected default track schedule enabled=true")
	}
	if !schedGet.Data.AutoFind {
		t.Fatalf("expected default track auto_find=true")
	}

	rec = doJSONReq(router, http.MethodPut, "/api/v1/subscriptions/schedule", userTok, `{"schedules":[{"mode":"daily","time":"04:30"}]}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected non-admin updateTrackSchedule rejected with 403, got %d", rec.Code)
	}

	rec = doJSONReq(router, http.MethodPut, "/api/v1/subscriptions/schedule", adminTok, `{"schedules":[{"mode":"daily","time":"04:30"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("updateTrackSchedule schedules failed: %d", rec.Code)
	}
	rec = doJSONReq(router, http.MethodPut, "/api/v1/subscriptions/schedule", adminTok, `{"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("updateTrackSchedule toggle failed: %d", rec.Code)
	}
	var schedPut struct {
		Data struct {
			Enabled   bool `json:"enabled"`
			Schedules []struct {
				Time string `json:"time"`
			} `json:"schedules"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &schedPut)
	if schedPut.Data.Enabled || len(schedPut.Data.Schedules) == 0 || schedPut.Data.Schedules[0].Time != "04:30" {
		t.Fatalf("expected enabled=false and preserved 04:30 schedule, got %+v", schedPut.Data)
	}

	// Empty schedules array while toggling enabled must also preserve existing 04:30 schedule
	rec = doJSONReq(router, http.MethodPut, "/api/v1/subscriptions/schedule", adminTok, `{"enabled":true,"schedules":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("updateTrackSchedule toggle with empty schedules failed: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &schedPut)
	if !schedPut.Data.Enabled || len(schedPut.Data.Schedules) == 0 || schedPut.Data.Schedules[0].Time != "04:30" {
		t.Fatalf("expected enabled=true and preserved 04:30 schedule, got %+v", schedPut.Data)
	}

	// Auto-find toggle persisted independently of schedule enabled flag
	rec = doJSONReq(router, http.MethodPut, "/api/v1/subscriptions/schedule", adminTok, `{"auto_find":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("updateTrackSchedule auto_find toggle failed: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := db.GetSetting(ctx, "track_auto_find_enabled"); got != "0" {
		t.Fatalf("expected stored track_auto_find_enabled=0, got %q", got)
	}
	rec = doJSONReq(router, http.MethodPut, "/api/v1/subscriptions/schedule", adminTok, `{"auto_find":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("updateTrackSchedule auto_find re-enable failed: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := db.GetSetting(ctx, "track_auto_find_enabled"); got != "1" {
		t.Fatalf("expected stored track_auto_find_enabled=1, got %q", got)
	}

	// buildCacheStatsPayload includes preview_pool
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "p1", UserID: 1, ShareURL: "u1", QuarkTmpDirFID: "d1", TotalBytes: 1024, Status: "cached",
		LastHeartbeat: time.Now().Unix(), CreatedAt: time.Now().Unix(),
	})
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "p2", UserID: 2, ShareURL: "u1", QuarkTmpDirFID: "d1", TotalBytes: 1024, Status: "active",
		LastHeartbeat: time.Now().Unix(), CreatedAt: time.Now().Unix(),
	})
	stats := h.buildCacheStatsPayload()
	pool, ok := stats["preview_pool"].(lifecycle.PreviewCachePoolStats)
	if !ok {
		t.Fatalf("expected preview_pool in buildCacheStatsPayload, got %T", stats["preview_pool"])
	}
	if pool.TotalBytes != 1024 || pool.ActiveCount != 1 || pool.NormalCachedCount != 1 {
		t.Fatalf("unexpected deduplicated preview_pool: %+v", pool)
	}
}

func TestRescrapeAutoMergeAndSplitSeasonHandlers(t *testing.T) {
	ctx := context.Background()
	db, _, _, router, adminTok, userTok := setupV163TestServer(t, true)

	// Mock TMDB server
	tmdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/tv/555") {
			_, _ = w.Write([]byte(`{"id":555,"name":"庆余年","original_name":"Joy of Life","first_air_date":"2019-11-26","overview":"desc","vote_average":8.5,"genres":[{"name":"剧情"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"id":555,"name":"庆余年","original_name":"Joy of Life","first_air_date":"2019-11-26","overview":"desc","vote_average":8.5}]}`))
	}))
	defer tmdbSrv.Close()
	_ = db.SetSetting(ctx, "tmdb_api_key", "dummy-key")
	_ = db.SetSetting(ctx, "tmdb_api_host", tmdbSrv.URL)

	// Target TV item (Season 1)
	id1, _ := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 1, TMDBID: 555, MediaType: "tv", Title: "庆余年", QuarkDirFID: "dir_s1",
	})
	_, _ = db.InsertMediaEpisode(ctx, &database.MediaEpisode{
		MediaItemID: id1, SeasonNum: 1, EpisodeNum: 1, Title: "第1集", QuarkFID: "f1", ParentDirFID: "dir_s1", FileName: "S01E01.mp4",
	})

	// Second TV item (Season 2) belonging to admin (UserID=1)
	id2, _ := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 1, TMDBID: 0, MediaType: "tv", Title: "庆余年 第二季", QuarkDirFID: "dir_s2",
	})
	_, _ = db.InsertMediaEpisode(ctx, &database.MediaEpisode{
		MediaItemID: id2, SeasonNum: 2, EpisodeNum: 1, Title: "第1集", QuarkFID: "f2", ParentDirFID: "dir_s2", FileName: "S02E01.mp4",
	})

	// Rescrape id2 -> matches TMDB 555 -> auto-merges into id1!
	rec := doJSONReq(router, http.MethodPost, "/api/v1/library/2/scrape", adminTok, `{"tmdb_id":555,"media_type":"tv"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rescrapeLibraryItem failed: %d %s", rec.Code, rec.Body.String())
	}
	var mergeResp struct {
		Data struct {
			ID           int64 `json:"id"`
			Merged       bool  `json:"merged"`
			EpisodeCount int   `json:"episode_count"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &mergeResp)
	if !mergeResp.Data.Merged || mergeResp.Data.ID != id1 || mergeResp.Data.EpisodeCount != 2 {
		t.Fatalf("expected merged=true into id1 with 2 eps, got %+v", mergeResp.Data)
	}

	// Non-owner cannot split
	rec = doJSONReq(router, http.MethodPost, "/api/v1/library/1/split-season", userTok, `{"season_num":2,"title":"庆余年2"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on split by non-owner, got %d", rec.Code)
	}

	// Owner splits Season 2 back out
	rec = doJSONReq(router, http.MethodPost, "/api/v1/library/1/split-season", adminTok, `{"season_num":2,"title":"庆余年2"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("splitLibrarySeason failed: %d %s", rec.Code, rec.Body.String())
	}
	var splitResp struct {
		Data database.MediaItem `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &splitResp)
	if splitResp.Data.ID == id1 || splitResp.Data.EpisodeCount != 1 || splitResp.Data.Episodes[0].SeasonNum != 1 {
		t.Fatalf("unexpected split response: %+v", splitResp.Data)
	}

	// Splitting single-season item returns 400
	rec = doJSONReq(router, http.MethodPost, "/api/v1/library/1/split-season", adminTok, `{"season_num":1,"title":"bad"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when splitting <2 seasons, got %d %s", rec.Code, rec.Body.String())
	}

	// deleteLibraryItem when shared QuarkDirFID exists: should not fail and should keep shared item intact
	rec = doJSONReq(router, http.MethodDelete, "/api/v1/library/1", adminTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("deleteLibraryItem failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminStorageDetailsEndpoint(t *testing.T) {
	ctx := context.Background()
	db, _, _, router, adminTok, userTok := setupV163TestServer(t, false)
	now := time.Now().Unix()

	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-active", UserID: 0, VisitorID: "v1", FileName: "活跃大片.mp4",
		ShareURL: "https://pan.quark.cn/s/act", QuarkTmpDirFID: "tmp_act",
		PrimaryFID: "fid_act", TotalBytes: 2 << 30, Status: "active", LastHeartbeat: now, CreatedAt: now,
	})
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-hist", UserID: 1, FileName: "历史剧集.mp4",
		ShareURL: "https://pan.quark.cn/s/hist", QuarkTmpDirFID: "tmp_hist",
		PrimaryFID: "fid_hist", TotalBytes: 4 << 30, Status: "cached", LastHeartbeat: now - 100, CreatedAt: now - 100,
	})
	_ = db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID: "s-norm", UserID: 2, FileName: "普通缓存.mp4",
		ShareURL: "https://pan.quark.cn/s/norm", QuarkTmpDirFID: "tmp_norm",
		PrimaryFID: "fid_norm", TotalBytes: 1 << 30, Status: "cached", LastHeartbeat: now - 200, CreatedAt: now - 200,
	})
	_ = db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
		UserID: 1, MediaKey: "share:https://pan.quark.cn/s/hist", Title: "历史剧集",
		QuarkFID: "fid_hist", ShareURL: "https://pan.quark.cn/s/hist", PositionSec: 120, DurationSec: 2400,
	})
	m1, _ := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 1, MediaType: "movie", Title: "星际穿越", Year: "2014", QuarkDirFID: "lib_d1",
	})
	_, _ = db.InsertMediaEpisode(ctx, &database.MediaEpisode{
		MediaItemID: m1, SeasonNum: 1, EpisodeNum: 1, Title: "正片", QuarkFID: "lib_f1", FileName: "interstellar.mp4", FileSize: 5 << 30,
	})

	// Non-admin -> 403
	rec := doJSONReq(router, http.MethodGet, "/api/v1/admin/storage-details?scope=active", userTok, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rec.Code)
	}

	// Bad scope -> 400
	rec = doJSONReq(router, http.MethodGet, "/api/v1/admin/storage-details?scope=unknown", adminTok, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid scope, got %d", rec.Code)
	}

	for _, tc := range []struct {
		scope     string
		wantCount int
	}{
		{"active", 1},
		{"history_cached", 1},
		{"normal_cached", 1},
		{"library", 1},
	} {
		rec = doJSONReq(router, http.MethodGet, "/api/v1/admin/storage-details?scope="+tc.scope, adminTok, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("scope=%s status=%d body=%s", tc.scope, rec.Code, rec.Body.String())
		}
		var resp struct {
			Data struct {
				Scope string `json:"scope"`
				Items []any  `json:"items"`
			} `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Data.Scope != tc.scope || len(resp.Data.Items) != tc.wantCount {
			t.Fatalf("scope=%s unexpected items: got %+v", tc.scope, resp.Data)
		}
	}
}
