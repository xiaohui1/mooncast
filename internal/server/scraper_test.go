package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"mooncast/internal/database"
)

func TestScraperSelectionAndLocalPoster(t *testing.T) {
	var details atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			return
		case "/v/api/v1/scrap/search":
			fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tt84958","type":"TV","title":"洛基","first_air_date":"2021-06-09","poster_link":"/cover.png"}]}`)
		case "/detail/tv":
			details.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"tv":{"name":"洛基","overview":"简介","backdrop_path":"back.png"}}}`)
		case "/v/api/v1/sys/img/cover.png", "/v/api/v1/sys/img/back.png":
			_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 2, 2)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	t.Setenv("MOONCAST_FNOS_GATEWAY", gateway.URL)
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")
	db, _, handler, router, admin, user := setupV163TestServer(t, true)
	ctx := context.Background()
	call := func(method, path, token, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		res := doJSONReq(router, method, "/api/v1/"+path, token, body)
		if res.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		return res
	}
	call("PUT", "settings", admin, `{"scraper_source_order":["fnos","fnos"]}`, 400)
	call("PUT", "settings", admin, `{"scraper_source_order":["fnos","tmdb"]}`, 200)
	call("PUT", "settings", admin, `{"tmdb_language":"zh-CN"}`, 200)
	list := call("GET", "scraper/sources", admin, "", 200)
	if !strings.Contains(list.Body.String(), `"order":["fnos","tmdb"]`) {
		t.Fatal("lost source order")
	}
	result := call("GET", "scraper/search?q=123&keyword_type=tmdb_id&type=tv", admin, "", 200)
	if !strings.Contains(result.Body.String(), `"source_id":"tt84958"`) || details.Load() != 0 {
		t.Fatal(result.Body.String())
	}
	path := "scraper/detail?source=fnos&source_id=tt84958&media_type=tv"
	call("GET", path, user, "", 409)
	call("GET", path, admin, "", 200)
	id, err := db.InsertMediaItem(ctx, &database.MediaItem{UserID: 1, Title: "旧标题", MediaType: "tv"})
	if err != nil {
		t.Fatal(err)
	}
	save := fmt.Sprintf("library/%d/scrape", id)
	call("POST", save, admin, `{"source":"fnos","source_id":"tt84958","media_type":"tv","tmdb_id":123}`, 400)
	res := call("POST", save, admin, `{"source":"fnos","source_id":"tt84958","media_type":"tv"}`, 200)
	var payload struct {
		Data database.MediaItem `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	item := payload.Data
	if item.MetadataSourceID != "tt84958" || item.TMDBID != 0 || item.Year != "2021" || details.Load() != 1 {
		t.Fatalf("bad selection %+v", item)
	}
	gateway.Close()
	protected, _ := handler.collectProtectedPosters(ctx)
	for _, url := range []string{item.PosterPath, item.BackdropPath} {
		name, ok := strings.CutPrefix(url, "/api/v1/posters/")
		if !ok {
			t.Fatalf("nonlocal image %q", url)
		}
		if _, ok := protected[name]; !ok {
			t.Fatalf("unprotected %s", name)
		}
		img := call("GET", "posters/"+name, "", "", 200)
		if img.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("wrong image type: %v", img.Header())
		}
	}
}

func TestTMDBExternalIDAndAutoFallback(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	db, _, h, router, admin, _ := setupV163TestServer(t, true)
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/find/tt00123":
			fmt.Fprint(w, `{"movie_results":[{"id":42,"title":"示例电影"}]}`)
		case "/3/movie/42":
			fmt.Fprint(w, `{"id":42,"title":"示例电影","release_date":"2020-01-01"}`)
		case "/3/search/movie":
			fmt.Fprint(w, `{"results":[{"id":42,"title":"示例电影","release_date":"2020-01-01"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tmdb.Close()
	ctx := context.Background()
	if err := db.SetSettingsBatch(ctx, map[string]string{"tmdb_api_key": "test", "tmdb_api_host": tmdb.URL, "scraper_source_order": `["fnos","tmdb"]`}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"keyword_type=imdb_id&q=tt00123", "keyword_type=tmdb_id&q=42"} {
		res := doJSONReq(router, "GET", "/api/v1/scraper/search?type=movie&"+q, admin, "")
		if res.Code != 200 || !strings.Contains(res.Body.String(), `"source_id":"42"`) {
			t.Fatal(res.Body.String())
		}
	}
	meta, err := h.scraper.Scrape(ctx, "示例电影", nil, "movie", 0)
	if err != nil || meta.TMDBID != 42 {
		t.Fatalf("fallback: %+v %v", meta, err)
	}
}

func TestSourceHealthOrderAndRecovery(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "http://127.0.0.1:1")
	db, _, h, router, admin, _ := setupV163TestServer(t, true)
	ctx := context.Background()
	var calls atomic.Int32
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"results":[{"id":42,"title":"Avatar"}]}`)
	}))
	defer tmdb.Close()
	if err := db.SetSettingsBatch(ctx, map[string]string{"scraper_source_order": `["fnos","tmdb"]`, "tmdb_api_host": tmdb.URL}); err != nil {
		t.Fatal(err)
	}
	check := func(want bool, count int32) {
		t.Helper()
		list := h.scraper.Sources(ctx)
		for _, src := range list.Sources {
			if src.Available != (src.ID == "tmdb" && want) {
				t.Fatalf("unexpected status %+v", src)
			}
		}
		if calls.Load() != count {
			t.Fatalf("got %d probes, expected %d", calls.Load(), count)
		}
	}
	check(false, 0)
	if err := db.SetSetting(ctx, "tmdb_api_key", "test"); err != nil {
		t.Fatal(err)
	}
	check(false, 1)
	check(false, 1)
	res := doJSONReq(router, "POST", "/api/v1/settings/scraper/test", admin, "")
	if res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	check(true, 2)
}

func TestFnosCookieSettingsPosterSyncAndCompat(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	db, _, handler, router, admin, _ := setupV163TestServer(t, true)
	ctx := context.Background()

	localFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/api/v1/scrap/search":
			if r.Header.Get("Cookie") != "Trim-MC-token=my-fnos-token-9988" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tm1305781","type":"Movie","title":"镖人","first_air_date":"2026-02-17","poster_link":"/fn_cover.png"}]}`)
		case "/v/api/v1/sys/img/fn_cover.png":
			_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 2, 2)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer localFnos.Close()

	cloudFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/detail/movie" {
			fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"镖人：风起大漠","overview":"简介内容","release_date":"2026-02-17","genres":[{"name":"动作"}],"poster_path":"/fn_cover.png"}}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer cloudFnos.Close()
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", cloudFnos.URL)

	// 1. Save Cookie & check masking + cache invalidation
	res := doJSONReq(router, "PUT", "/api/v1/settings", admin, fmt.Sprintf(`{"scraper_source_order":["fnos","tmdb"],"fnos_media_url":%q,"fnos_cookie":"Cookie: Trim-MC-token=my-fnos-token-9988; x=1"}`, localFnos.URL))
	if res.Code != 200 {
		t.Fatalf("save fnos settings: %d %s", res.Code, res.Body.String())
	}
	getSet := doJSONReq(router, "GET", "/api/v1/settings", admin, "")
	if getSet.Code != 200 || !strings.Contains(getSet.Body.String(), `"has_fnos_cookie":true`) || strings.Contains(getSet.Body.String(), "my-fnos-token-9988") {
		t.Fatalf("cookie leak or missing mask: %s", getSet.Body.String())
	}

	// 2. Old poster in library + watch_history should both update on rescrape
	oldPosterName := "old_movie_poster.png"
	itemID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID:     1,
		MediaType:  "movie",
		Title:      "旧片",
		PosterPath: "/api/v1/posters/" + oldPosterName,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, mk := range []string{fmt.Sprintf("lib:%d", itemID), fmt.Sprintf("media:%d", itemID)} {
		if err := db.UpsertWatchHistory(ctx, &database.WatchHistoryItem{
			UserID:     1,
			MediaKey:   mk,
			Title:      "旧片",
			PosterPath: "/api/v1/posters/" + oldPosterName,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Search & verify language isolation
	sr := doJSONReq(router, "GET", "/api/v1/scraper/search?q=%E9%95%96%E4%BA%BA&type=movie&source=fnos", admin, "")
	if sr.Code != 200 || !strings.Contains(sr.Body.String(), `"source_id":"tm1305781"`) {
		t.Fatalf("fnos search failed: %d %s", sr.Code, sr.Body.String())
	}
	doJSONReq(router, "PUT", "/api/v1/settings", admin, `{"tmdb_language":"en-US"}`)
	dr := doJSONReq(router, "GET", "/api/v1/scraper/detail?source=fnos&source_id=tm1305781&media_type=movie", admin, "")
	if dr.Code != 409 {
		t.Fatalf("expected 409 expired after language change, got %d %s", dr.Code, dr.Body.String())
	}
	doJSONReq(router, "GET", "/api/v1/scraper/search?q=%E9%95%96%E4%BA%BA&type=movie&source=fnos", admin, "")
	dr2 := doJSONReq(router, "GET", "/api/v1/scraper/detail?source=fnos&source_id=tm1305781&media_type=movie", admin, "")
	if dr2.Code != 200 {
		t.Fatalf("detail failed: %d %s", dr2.Code, dr2.Body.String())
	}

	sc := doJSONReq(router, "POST", fmt.Sprintf("/api/v1/library/%d/scrape", itemID), admin, `{"source":"fnos","source_id":"tm1305781","media_type":"movie"}`)
	if sc.Code != 200 {
		t.Fatalf("rescrape failed: %d %s", sc.Code, sc.Body.String())
	}
	updated, err := db.GetMediaItem(ctx, itemID)
	if err != nil || updated == nil || updated.PosterPath == "/api/v1/posters/"+oldPosterName || !strings.HasPrefix(updated.PosterPath, "/api/v1/posters/fnos_movie_w500_") {
		t.Fatalf("poster not replaced cleanly: %+v err=%v", updated, err)
	}
	for _, mk := range []string{fmt.Sprintf("lib:%d", itemID), fmt.Sprintf("media:%d", itemID)} {
		hist, err := db.GetWatchHistory(ctx, 1, mk)
		if err != nil || hist == nil || hist.PosterPath != updated.PosterPath || hist.Title != updated.Title {
			t.Fatalf("watch_history (%s) did not sync new poster/title: %+v err=%v", mk, hist, err)
		}
	}
	protected, _ := handler.collectProtectedPosters(ctx)
	if _, stillProtected := protected[oldPosterName]; stillProtected {
		t.Fatalf("obsolete poster %s should no longer be protected", oldPosterName)
	}
	newFile := strings.TrimPrefix(updated.PosterPath, "/api/v1/posters/")
	if _, ok := protected[newFile]; !ok {
		t.Fatalf("new poster %s should be protected", newFile)
	}

	// 3. Test OAuth URL & syncing Trim-MC-token automatically from HTTP Cookie header
	oauthRes := doJSONReq(router, "GET", "/api/v1/settings/fnos/oauth-url", admin, "")
	if oauthRes.Code != 200 || !strings.Contains(oauthRes.Body.String(), "signin?app_name=") {
		t.Fatalf("oauth-url failed: %d %s", oauthRes.Code, oauthRes.Body.String())
	}

	clr := doJSONReq(router, "PUT", "/api/v1/settings", admin, `{"clear_fnos_cookie":true}`)
	if clr.Code != 200 {
		t.Fatalf("clear cookie failed: %d %s", clr.Code, clr.Body.String())
	}
	getSet2 := doJSONReq(router, "GET", "/api/v1/settings", admin, "")
	if !strings.Contains(getSet2.Body.String(), `"has_fnos_cookie":false`) {
		t.Fatalf("expected has_fnos_cookie false, got %s", getSet2.Body.String())
	}

	reqSync, _ := http.NewRequest("POST", "/api/v1/settings/fnos/sync-cookie", strings.NewReader(`{}`))
	reqSync.Header.Set("Authorization", "Bearer "+admin)
	reqSync.Header.Set("Cookie", "Trim-MC-token=my-fnos-token-9988")
	syncRec := httptest.NewRecorder()
	router.ServeHTTP(syncRec, reqSync)
	if syncRec.Code != 200 || !strings.Contains(syncRec.Body.String(), `"fnos_cookie_preview"`) {
		t.Fatalf("sync-cookie via header failed: %d %s", syncRec.Code, syncRec.Body.String())
	}
}

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncLogBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncLogBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestScraperMultiSourceSearchAndAuditLog(t *testing.T) {
	var logs syncLogBuffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prevLogger)

	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	var failUpstream atomic.Bool
	localFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failUpstream.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"code":500,"msg":"fnos down"}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tt106449","type":"TV","title":"凡人修仙传","first_air_date":"2020-07-25","poster_link":"/fn_tv.png"}]}`)
	}))
	defer localFnos.Close()

	cloudFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failUpstream.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/movie") {
			fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"测试电影","overview":"ok"}}}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":{"tv":{"name":"凡人修仙传","overview":"修仙"}}}`)
	}))
	defer cloudFnos.Close()
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", cloudFnos.URL)

	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failUpstream.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `{"results":[{"id":106449,"name":"凡人修仙传 TMDB","first_air_date":"2020-07-25"}]}`)
	}))
	defer tmdb.Close()

	_, _, _, router, admin, _ := setupV163TestServer(t, true)
	cfg := fmt.Sprintf(`{"scraper_source_order":["fnos","tmdb"],"fnos_media_url":%q,"fnos_cookie":"Trim-MC-token=tok-multi-123","tmdb_api_key":"k1","tmdb_api_host":%q}`, localFnos.URL, tmdb.URL)
	if res := doJSONReq(router, "PUT", "/api/v1/settings", admin, cfg); res.Code != 200 {
		t.Fatalf("put settings failed: %d %s", res.Code, res.Body.String())
	}

	// Parallel source=auto search merges candidates from fnos and tmdb.
	resAll := doJSONReq(router, "GET", "/api/v1/scraper/search?q=%E5%87%A1%E4%BA%BA&source=auto", admin, "")
	if resAll.Code != 200 {
		t.Fatalf("source=auto failed: %d %s", resAll.Code, resAll.Body.String())
	}
	body := resAll.Body.String()
	if !strings.Contains(body, `"source":"fnos"`) || !strings.Contains(body, `"source":"tmdb"`) {
		t.Fatalf("expected merged multi-source results, got: %s", body)
	}

	// When all enabled sources fail, endpoint returns 502 and logs module=元数据刮削.
	failUpstream.Store(true)
	resFail := doJSONReq(router, "GET", "/api/v1/scraper/search?q=%E5%A4%B1%E8%B4%A5&source=auto", admin, "")
	if resFail.Code != 502 {
		t.Fatalf("expected 502 when all sources fail, got %d %s", resFail.Code, resFail.Body.String())
	}
	logText := logs.String()
	if !strings.Contains(logText, "module=元数据刮削") || !strings.Contains(logText, "stage=search") {
		t.Fatalf("expected structured 元数据刮削 search error log, got: %s", logText)
	}
}

func TestScraperKeywordTypesFnosAndCloudFallback(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	var localMode atomic.Value
	localMode.Store("ok")

	localFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch localMode.Load().(string) {
		case "null":
			fmt.Fprint(w, `{"code":0,"msg":"","data":null}`)
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"code":500,"msg":"local error"}`)
		default:
			fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tt106449","type":"TV","title":"凡人修仙传","first_air_date":"2020-07-25","number_of_seasons":4,"poster_link":"/fn_tv.png"}]}`)
		}
	}))
	defer localFnos.Close()

	cloudFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/detail/movie":
			fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"测试电影","overview":"ok"}}}`)
		case "/search/multi":
			fmt.Fprint(w, `{"code":0,"data":{"list":[{"sourceId":"tt106449","type":"tv","name":"凡人修仙传","releaseDate":"2020-07-25","numberOfSeasons":4}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cloudFnos.Close()
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", cloudFnos.URL)

	_, _, _, router, admin, _ := setupV163TestServer(t, true)
	cfg := fmt.Sprintf(`{"scraper_source_order":["fnos"],"fnos_media_url":%q,"fnos_cookie":"Trim-MC-token=tok-kw-http"}`, localFnos.URL)
	if res := doJSONReq(router, "PUT", "/api/v1/settings", admin, cfg); res.Code != 200 {
		t.Fatalf("put settings: %d %s", res.Code, res.Body.String())
	}

	// All 3 keyword types work via source=fnos
	for _, q := range []string{
		"source=fnos&type=tv&keyword_type=title&q=%E5%87%A1%E4%BA%BA%E4%BF%AE%E4%BB%99%E4%BC%A0",
		"source=fnos&type=tv&keyword_type=imdb_id&q=tt106449",
		"source=fnos&type=tv&keyword_type=tmdb_id&q=106449",
	} {
		res := doJSONReq(router, "GET", "/api/v1/scraper/search?"+q, admin, "")
		if res.Code != 200 || !strings.Contains(res.Body.String(), `"source_id":"tt106449"`) {
			t.Fatalf("fnos keyword search %s failed: %d %s", q, res.Code, res.Body.String())
		}
	}

	// Invalid keyword format rejected cleanly with 400
	badRes := doJSONReq(router, "GET", "/api/v1/scraper/search?source=fnos&keyword_type=imdb_id&q=invalid", admin, "")
	if badRes.Code != 400 {
		t.Fatalf("expected 400 for invalid imdb_id, got %d %s", badRes.Code, badRes.Body.String())
	}

	// Null slice data returns 200 [] instead of 502
	localMode.Store("null")
	nullRes := doJSONReq(router, "GET", "/api/v1/scraper/search?source=fnos&type=tv&keyword_type=title&q=%E5%87%A1%E4%BA%BA%E4%BF%AE%E4%BB%99%E4%BC%A0", admin, "")
	if nullRes.Code != 200 || !strings.Contains(nullRes.Body.String(), `"data":[]`) {
		t.Fatalf("expected 200 empty array on null data, got %d %s", nullRes.Code, nullRes.Body.String())
	}

	// Local 500 falls back to cloud /search/multi seamlessly
	localMode.Store("500")
	fbRes := doJSONReq(router, "GET", "/api/v1/scraper/search?source=fnos&type=tv&keyword_type=title&q=%E5%87%A1%E4%BA%BA%E4%BF%AE%E4%BB%99%E4%BC%A0", admin, "")
	if fbRes.Code != 200 || !strings.Contains(fbRes.Body.String(), `"source_id":"tt106449"`) {
		t.Fatalf("expected cloud fallback 200 on local 500, got %d %s", fbRes.Code, fbRes.Body.String())
	}

	// Clearing cookie still allows cloud keyword search
	if clr := doJSONReq(router, "PUT", "/api/v1/settings", admin, `{"clear_fnos_cookie":true}`); clr.Code != 200 {
		t.Fatalf("clear cookie failed: %d", clr.Code)
	}
	noCookieRes := doJSONReq(router, "GET", "/api/v1/scraper/search?source=fnos&type=tv&keyword_type=title&q=%E5%87%A1%E4%BA%BA%E4%BF%AE%E4%BB%99%E4%BC%A0", admin, "")
	if noCookieRes.Code != 200 || !strings.Contains(noCookieRes.Body.String(), `"source_id":"tt106449"`) {
		t.Fatalf("expected no-cookie cloud search 200, got %d %s", noCookieRes.Code, noCookieRes.Body.String())
	}
}

func TestThumbnailFallbackAndQuickPosterPriorityOrder(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	var mismatchImgHits atomic.Int32
	localFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v/api/v1/scrap/search" {
			fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tt106449","type":"TV","title":"凡人修仙传","first_air_date":"2020-07-25","number_of_seasons":1,"poster_link":"/missing.webp"},{"source_id":"tt999001","type":"TV","title":"凡人修仙传有声小说","first_air_date":"2022-01-01","number_of_seasons":1,"poster_link":"/missing_audio.webp"}]}`)
			return
		}
		if r.URL.Path == "/v/api/v1/sys/img/missing_audio.webp" {
			mismatchImgHits.Add(1)
		}
		// Simulate uncached fnOS local poster returning 404
		http.NotFound(w, r)
	}))
	defer localFnos.Close()

	cloudFnos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/movie") {
			fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"测试电影","overview":"ok"}}}`)
			return
		}
		// Return 500 on tv detail during QuickPoster test to force falling down to TMDB
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cloudFnos.Close()
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", cloudFnos.URL)

	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/3/search/movie") || r.URL.Path == "/search/movie":
			fmt.Fprint(w, `{"results":[{"id":535167,"title":"Avatar","release_date":"2009-12-18","poster_path":"/tmdb_cover.png"}]}`)
		case strings.HasPrefix(r.URL.Path, "/3/search/tv") || r.URL.Path == "/search/tv":
			fmt.Fprint(w, `{"results":[{"id":106449,"name":"凡人修仙传","first_air_date":"2020-07-25","poster_path":"/tmdb_cover.png"}]}`)
		case strings.HasPrefix(r.URL.Path, "/3/tv/106449") || r.URL.Path == "/tv/106449":
			fmt.Fprint(w, `{"id":106449,"name":"凡人修仙传","first_air_date":"2020-07-25","poster_path":"/tmdb_cover.png"}`)
		case strings.HasSuffix(r.URL.Path, "/tmdb_cover.png"):
			_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 2, 2)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tmdb.Close()

	_, _, h, router, admin, _ := setupV163TestServer(t, true)
	cfg := fmt.Sprintf(`{"scraper_source_order":["fnos","tmdb"],"fnos_media_url":%q,"fnos_cookie":"Trim-MC-token=tok-fb-1","tmdb_api_key":"k1","tmdb_api_host":%q,"tmdb_image_host":%q}`, localFnos.URL, tmdb.URL, tmdb.URL)
	if res := doJSONReq(router, "PUT", "/api/v1/settings", admin, cfg); res.Code != 200 {
		t.Fatalf("put settings failed: %d %s", res.Code, res.Body.String())
	}

	// 1. Candidate list thumbnail for fnos 404 falls back to TMDB in configured order.
	sr := doJSONReq(router, "GET", "/api/v1/scraper/search?source=fnos&type=tv&q=%E5%87%A1%E4%BA%BA%E4%BF%AE%E4%BB%99%E4%BC%A0", admin, "")
	if sr.Code != 200 {
		t.Fatalf("search failed: %d %s", sr.Code, sr.Body.String())
	}
	var srBody struct {
		Data []struct {
			PosterURL string `json:"poster_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(sr.Body.Bytes(), &srBody); err != nil || len(srBody.Data) == 0 || srBody.Data[0].PosterURL == "" {
		t.Fatalf("expected thumb poster_url, got: %s", sr.Body.String())
	}
	thumbRes := doJSONReq(router, "GET", srBody.Data[0].PosterURL, admin, "")
	if thumbRes.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect on fallback thumbnail, got %d %s", thumbRes.Code, thumbRes.Body.String())
	}
	loc := thumbRes.Header().Get("Location")
	if !strings.HasPrefix(loc, "/api/v1/posters/") {
		t.Fatalf("unexpected thumb redirect location: %q", loc)
	}
	imgRes := doJSONReq(router, "GET", loc, "", "")
	if imgRes.Code != 200 || imgRes.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected cached png at %s, got %d %s", loc, imgRes.Code, imgRes.Header().Get("Content-Type"))
	}
	// Mismatched item ("凡人修仙传有声小说") must NOT borrow "凡人修仙传" poster.
	if len(srBody.Data) < 2 || srBody.Data[1].PosterURL == "" {
		t.Fatalf("expected second candidate with thumb url, got %+v", srBody.Data)
	}
	mismatchThumb := doJSONReq(router, "GET", srBody.Data[1].PosterURL, admin, "")
	if mismatchThumb.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for mismatched item thumb (strict consistency), got %d %s", mismatchThumb.Code, mismatchThumb.Header().Get("Location"))
	}
	hitsAfterFirst := mismatchImgHits.Load()
	if hitsAfterFirst == 0 {
		t.Fatal("expected at least one upstream image probe on first request")
	}
	mismatchThumb2 := doJSONReq(router, "GET", srBody.Data[1].PosterURL, admin, "")
	if mismatchThumb2.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on repeated mismatched item thumb, got %d", mismatchThumb2.Code)
	}
	if mismatchImgHits.Load() != hitsAfterFirst {
		t.Fatalf("expected negative cache hit without extra upstream fetches: first=%d second=%d", hitsAfterFirst, mismatchImgHits.Load())
	}

	// 2. Watch history QuickPosterByKeyword walks priority order when fnos yields no poster.
	qp := h.scraper.QuickPosterByKeyword(context.Background(), 1, "凡人修仙传")
	if qp == "" || !h.scraper.IsPosterFilePresent(qp) {
		t.Fatalf("expected QuickPosterByKeyword to fall through fnos to tmdb, got %q", qp)
	}
}
