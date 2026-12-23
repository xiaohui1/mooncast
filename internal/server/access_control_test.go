package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
	"mooncast/internal/logger"
	"mooncast/internal/quark"
)

func openACTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newACTestHandler(db *database.DB) *Handler {
	return &Handler{db: db, auth: NewAuth(db)}
}

func doACRequest(router http.Handler, method, path, body, bearer, visitorID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if visitorID != "" {
		req.AddCookie(&http.Cookie{Name: visitorCookieName, Value: visitorID})
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func assertACStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status=%d want=%d body=%s", rec.Code, want, rec.Body.String())
	}
}

func assertACErrCode(t *testing.T, rec *httptest.ResponseRecorder, wantCode string) {
	t.Helper()
	var m struct {
		ErrCode string `json:"errCode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("unmarshal error json: %v body=%s", err, rec.Body.String())
	}
	if m.ErrCode != wantCode {
		t.Fatalf("errCode=%q want=%q body=%s", m.ErrCode, wantCode, rec.Body.String())
	}
}

func createACUser(t *testing.T, ctx context.Context, db *database.DB, username, password, role string) *database.User {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	u := &database.User{
		Username:     username,
		DisplayName:  username,
		PasswordHash: string(hash),
		Role:         role,
	}
	if _, err := db.CreateUser(ctx, u); err != nil {
		t.Fatalf("create user %s: %v", username, err)
	}
	return u
}

func mustACToken(t *testing.T, ctx context.Context, auth *Auth, u *database.User) string {
	t.Helper()
	tok, err := auth.IssueToken(ctx, u)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

func mustACPreviewSession(t *testing.T, ctx context.Context, db *database.DB, s *database.PreviewSession) {
	t.Helper()
	now := time.Now().Unix()
	if s.Status == "" {
		s.Status = "active"
	}
	if s.LastHeartbeat == 0 {
		s.LastHeartbeat = now
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	if s.ShareFIDMap == nil {
		s.ShareFIDMap = map[string]database.SavedPreviewFile{}
	}
	if err := db.CreatePreviewSession(ctx, s); err != nil {
		t.Fatalf("create preview %s: %v", s.ID, err)
	}
}

func TestRequireLoginBlocksAllGuestBusinessRoutes(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	if err := db.SetSetting(ctx, "require_login", "1"); err != nil {
		t.Fatalf("set require_login: %v", err)
	}
	router := NewRouter(h)

	guestRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/public/stats", ""},
		{http.MethodGet, "/api/v1/douban/home", ""},
		{http.MethodGet, "/api/v1/douban/category", ""},
		{http.MethodGet, "/api/v1/search?kw=test", ""},
		{http.MethodPost, "/api/v1/share/inspect", `{"share_url":"https://pan.quark.cn/s/x"}`},
		{http.MethodPost, "/api/v1/preview/prepare", `{"share_url":"https://pan.quark.cn/s/x"}`},
		{http.MethodPost, "/api/v1/preview/s1/heartbeat", ""},
		{http.MethodGet, "/api/v1/play/f1", ""},
		{http.MethodPost, "/api/v1/logs/player", `{}`},
		{http.MethodGet, "/api/v1/subtitles/online/search?kw=test", ""},
		{http.MethodGet, "/api/v1/subtitles/cached", ""},
	}
	for _, tc := range guestRoutes {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := doACRequest(router, tc.method, tc.path, tc.body, "", "")
			assertACStatus(t, rec, http.StatusUnauthorized)
			assertACErrCode(t, rec, "login_required")
		})
	}

	rec := doACRequest(router, http.MethodGet, "/api/v1/health", "", "", "")
	assertACStatus(t, rec, http.StatusOK)

	rec = doACRequest(router, http.MethodGet, "/api/v1/auth/me", "", "", "")
	assertACStatus(t, rec, http.StatusOK)
	var meGuest struct {
		Data struct {
			Authenticated bool `json:"authenticated"`
			RequireLogin  bool `json:"require_login"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &meGuest); err != nil {
		t.Fatalf("me guest json: %v", err)
	}
	if meGuest.Data.Authenticated || !meGuest.Data.RequireLogin {
		t.Fatalf("unexpected guest me: %+v", meGuest.Data)
	}

	u := createACUser(t, ctx, db, "user_ok", "pass1234", "user")
	tok := mustACToken(t, ctx, h.auth, u)

	rec = doACRequest(router, http.MethodGet, "/api/v1/auth/me", "", tok, "")
	assertACStatus(t, rec, http.StatusOK)
	var meUser struct {
		Data struct {
			Authenticated bool `json:"authenticated"`
			RequireLogin  bool `json:"require_login"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &meUser); err != nil {
		t.Fatalf("me user json: %v", err)
	}
	if !meUser.Data.Authenticated || !meUser.Data.RequireLogin {
		t.Fatalf("unexpected user me: %+v", meUser.Data)
	}

	rec = doACRequest(router, http.MethodPost, "/api/v1/preview/s1/heartbeat", "", tok, "")
	assertACStatus(t, rec, http.StatusNotFound)

	disabled := createACUser(t, ctx, db, "user_off", "pass1234", "user")
	disabled.Disabled = true
	if err := db.UpdateUser(ctx, disabled); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	disTok := mustACToken(t, ctx, h.auth, disabled)
	rec = doACRequest(router, http.MethodGet, "/api/v1/public/stats", "", disTok, "")
	assertACStatus(t, rec, http.StatusUnauthorized)
}

func TestGuestSearchDisabledBlocksGuestSearchAndInspect(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	if err := db.SetSetting(ctx, "require_login", "0"); err != nil {
		t.Fatalf("set require_login: %v", err)
	}
	if err := db.SetSetting(ctx, "guest_search_enabled", "0"); err != nil {
		t.Fatalf("set guest_search_enabled: %v", err)
	}
	router := NewRouter(h)

	guestBlocked := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/search?kw=test", ""},
		{http.MethodPost, "/api/v1/share/inspect", `{"share_url":"https://pan.quark.cn/s/x"}`},
		{http.MethodGet, "/api/v1/subtitles/online/search?kw=test", ""},
		{http.MethodPost, "/api/v1/subtitles/online/adopt", `{"url":"https://example.com/s.srt"}`},
	}
	for _, tc := range guestBlocked {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := doACRequest(router, tc.method, tc.path, tc.body, "", "")
			assertACStatus(t, rec, http.StatusForbidden)
			assertACErrCode(t, rec, "guest_search_disabled")
		})
	}

	u := createACUser(t, ctx, db, "searcher", "pass1234", "user")
	tok := mustACToken(t, ctx, h.auth, u)

	rec := doACRequest(router, http.MethodGet, "/api/v1/search", "", tok, "")
	assertACStatus(t, rec, http.StatusBadRequest)

	rec = doACRequest(router, http.MethodPost, "/api/v1/share/inspect", `{`, tok, "")
	assertACStatus(t, rec, http.StatusBadRequest)
}

func TestHeartbeatPreviewOwnershipIDOR(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	router := NewRouter(h)

	u1 := createACUser(t, ctx, db, "u1", "pass1234", "user")
	u2 := createACUser(t, ctx, db, "u2", "pass1234", "user")
	admin := createACUser(t, ctx, db, "adm", "pass1234", "admin")

	tokU1 := mustACToken(t, ctx, h.auth, u1)
	tokU2 := mustACToken(t, ctx, h.auth, u2)
	tokAdmin := mustACToken(t, ctx, h.auth, admin)

	mustACPreviewSession(t, ctx, db, &database.PreviewSession{
		ID:             "sess_guest_a",
		UserID:         0,
		VisitorID:      "vis_a",
		ShareURL:       "https://pan.quark.cn/s/guest",
		QuarkTmpDirFID: "tmp_a",
		PrimaryFID:     "fid_a",
		FileName:       "a.mp4",
	})
	mustACPreviewSession(t, ctx, db, &database.PreviewSession{
		ID:             "sess_user_1",
		UserID:         u1.ID,
		VisitorID:      "",
		ShareURL:       "https://pan.quark.cn/s/u1",
		QuarkTmpDirFID: "tmp_u1",
		PrimaryFID:     "fid_u1",
		FileName:       "u1.mp4",
	})

	cases := []struct {
		name   string
		sessID string
		bearer string
		vis    string
		want   int
	}{
		{"guest_b_other_session", "sess_guest_a", "", "vis_b", http.StatusForbidden},
		{"guest_a_own_session", "sess_guest_a", "", "vis_a", http.StatusOK},
		{"user2_other_session", "sess_user_1", tokU2, "", http.StatusForbidden},
		{"user1_own_session", "sess_user_1", tokU1, "", http.StatusOK},
		{"admin_user_session", "sess_user_1", tokAdmin, "", http.StatusOK},
		{"admin_guest_session", "sess_guest_a", tokAdmin, "", http.StatusOK},
		{"missing_session", "sess_none", "", "vis_a", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doACRequest(router, http.MethodPost, "/api/v1/preview/"+tc.sessID+"/heartbeat", "", tc.bearer, tc.vis)
			assertACStatus(t, rec, tc.want)
		})
	}
}

func TestUpdateTrackScheduleAdminOnly(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	router := NewRouter(h)

	uNorm := createACUser(t, ctx, db, "norm", "pass1234", "user")
	admin := createACUser(t, ctx, db, "root", "pass1234", "admin")
	tokUser := mustACToken(t, ctx, h.auth, uNorm)
	tokAdmin := mustACToken(t, ctx, h.auth, admin)

	body := `{"enabled":false}`

	rec := doACRequest(router, http.MethodPut, "/api/v1/subscriptions/schedule", body, tokUser, "")
	assertACStatus(t, rec, http.StatusForbidden)

	rec = doACRequest(router, http.MethodPut, "/api/v1/subscriptions/schedule", body, tokAdmin, "")
	assertACStatus(t, rec, http.StatusOK)

	got, err := db.GetSetting(ctx, "track_schedule_enabled")
	if err != nil {
		t.Fatalf("get setting: %v", err)
	}
	if got != "0" {
		t.Fatalf("track_schedule_enabled=%q want 0", got)
	}
}

func TestUpdateCachedSubtitleOffsetRequiresUser(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	router := NewRouter(h)

	body := `{"offset_sec":1.5}`
	path := "/api/v1/subtitles/cached/1/offset"

	rec := doACRequest(router, http.MethodPatch, path, body, "", "")
	assertACStatus(t, rec, http.StatusUnauthorized)
	assertACErrCode(t, rec, "unauthorized")

	u := createACUser(t, ctx, db, "subuser", "pass1234", "user")
	tok := mustACToken(t, ctx, h.auth, u)
	rec = doACRequest(router, http.MethodPatch, path, body, tok, "")
	assertACStatus(t, rec, http.StatusNotFound)
}

func TestSecurityAndRateLimitLogsIncludeIPAndAggregate(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	logsDir := filepath.Join(t.TempDir(), "logs")
	logMgr, sl, err := logger.NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(logMgr.Close)

	auth := NewAuth(db)
	h := NewHandler(db, t.TempDir(), auth, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, logMgr, sl)
	now := time.Now()
	h.ipLimiter.nowFn = func() time.Time { return now }
	router := NewRouter(h)

	// 1. 强制登录模式拦截日志带真实 IP，且 10s 内聚合成 1 条
	if err := db.SetSetting(ctx, "require_login", "1"); err != nil {
		t.Fatalf("set require_login: %v", err)
	}
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/public/stats", nil)
		req.RemoteAddr = "127.0.0.1:45001"
		req.Header.Set("X-Forwarded-For", "198.51.100.77")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assertACStatus(t, rec, http.StatusUnauthorized)
	}

	// 推进 11 秒后再次触发应输出 hits=3（前两次被抑制累加）
	now = now.Add(11 * time.Second)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/public/stats", nil)
	req.RemoteAddr = "127.0.0.1:45001"
	req.Header.Set("X-Forwarded-For", "198.51.100.77")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assertACStatus(t, rec, http.StatusUnauthorized)

	// 2. 高频刷搜片触发 429 限流并记入安全防护日志且带 IP
	if err := db.SetSetting(ctx, "require_login", "0"); err != nil {
		t.Fatalf("unset require_login: %v", err)
	}
	if err := db.SetSetting(ctx, "guest_search_enabled", "0"); err != nil {
		t.Fatalf("set guest_search_enabled: %v", err)
	}
	for i := 0; i < 4; i++ {
		reqS := httptest.NewRequest(http.MethodGet, "/api/v1/search?kw=attack", nil)
		reqS.RemoteAddr = "127.0.0.1:45002"
		reqS.Header.Set("X-Forwarded-For", "203.0.113.88")
		recS := httptest.NewRecorder()
		router.ServeHTTP(recS, reqS)
		if i < 3 {
			assertACStatus(t, recS, http.StatusForbidden)
		} else {
			assertACStatus(t, recS, http.StatusTooManyRequests)
		}
	}

	today := time.Now().Format("2006-01-02")
	qr, err := logMgr.ReadStructuredRange(logger.LogQueryOptions{
		StartDate: today,
		EndDate:   today,
		Category:  "server",
		Module:    "安全防护",
		Limit:     100,
	})
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if qr.Total < 4 {
		t.Fatalf("expected >=4 security log records, got %d (%+v)", qr.Total, qr.Records)
	}
	sawLoginBlockIP := false
	sawAggregateHits := false
	sawRateLimitIP := false
	sawGuestSearchIP := false
	for _, r := range qr.Records {
		if !strings.HasPrefix(r.Detail, "ip=") {
			t.Fatalf("expected detail starting with ip=, got %q", r.Detail)
		}
		if strings.Contains(r.Detail, "ip=198.51.100.77") && strings.Contains(r.Title, "强制登录") {
			sawLoginBlockIP = true
			if strings.Contains(r.Detail, "hits=3") {
				sawAggregateHits = true
			}
		}
		if strings.Contains(r.Detail, "ip=203.0.113.88") && strings.Contains(r.Title, "限流") {
			sawRateLimitIP = true
		}
		if strings.Contains(r.Detail, "ip=203.0.113.88") && strings.Contains(r.Title, "游客搜片") {
			sawGuestSearchIP = true
		}
	}
	if !sawLoginBlockIP || !sawAggregateHits || !sawRateLimitIP || !sawGuestSearchIP {
		t.Fatalf("missing expected flags: loginIP=%v aggHits=%v rateIP=%v guestSearchIP=%v records=%+v",
			sawLoginBlockIP, sawAggregateHits, sawRateLimitIP, sawGuestSearchIP, qr.Records)
	}
}

func TestEnableRequireLoginRotatesSecretAndInvalidatesAllSessions(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	logMgr, _, err := logger.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("new log manager: %v", err)
	}
	t.Cleanup(logMgr.Close)
	h.logMgr = logMgr
	router := NewRouter(h)

	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		t.Fatalf("ensure secrets: %v", err)
	}
	initialSecret, err := db.GetSetting(ctx, "jwt_secret")
	if err != nil || len(initialSecret) != 64 {
		t.Fatalf("unexpected initial jwt_secret len=%d err=%v", len(initialSecret), err)
	}

	admin := createACUser(t, ctx, db, "adm_rot", "pass1234", "admin")
	user := createACUser(t, ctx, db, "usr_rot", "pass1234", "user")
	oldAdminTok := mustACToken(t, ctx, h.auth, admin)
	oldUserTok := mustACToken(t, ctx, h.auth, user)

	// 1. Enable require_login (false -> true) as admin: rotates secret, clears cookie, returns relogin_required=true.
	reqEnable := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader([]byte(`{"require_login":true}`)))
	reqEnable.Header.Set("Content-Type", "application/json")
	reqEnable.AddCookie(&http.Cookie{Name: authCookieName, Value: oldAdminTok})
	recEnable := httptest.NewRecorder()
	router.ServeHTTP(recEnable, reqEnable)
	assertACStatus(t, recEnable, http.StatusOK)

	var enableResp struct {
		Data struct {
			OK              bool `json:"ok"`
			ReloginRequired bool `json:"relogin_required"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recEnable.Body.Bytes(), &enableResp); err != nil {
		t.Fatalf("unmarshal enable resp: %v body=%s", err, recEnable.Body.String())
	}
	if !enableResp.Data.OK || !enableResp.Data.ReloginRequired {
		t.Fatalf("expected ok=true relogin_required=true, got %+v", enableResp.Data)
	}
	assertClearedAuthCookie(t, recEnable)

	rotatedSecret, err := db.GetSetting(ctx, "jwt_secret")
	if err != nil || len(rotatedSecret) != 64 || rotatedSecret == initialSecret {
		t.Fatalf("expected rotated 64-char jwt_secret != initial; got len=%d same=%v err=%v", len(rotatedSecret), rotatedSecret == initialSecret, err)
	}

	// 2. Old admin Bearer token on /api/v1/settings -> 401 unauthorized with clear message.
	rec := doACRequest(router, http.MethodGet, "/api/v1/settings", "", oldAdminTok, "")
	assertACStatus(t, rec, http.StatusUnauthorized)
	assertACErrCode(t, rec, "unauthorized")
	if !strings.Contains(rec.Body.String(), "重新登录") || !strings.Contains(rec.Body.String(), "电视端") {
		t.Fatalf("expected re-login & TV hint in admin 401 body, got %s", rec.Body.String())
	}

	// Old admin Cookie on /api/v1/settings -> 401 unauthorized + Set-Cookie clears mooncast_token.
	reqOldAdmCookie := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	reqOldAdmCookie.AddCookie(&http.Cookie{Name: authCookieName, Value: oldAdminTok})
	recOldAdmCookie := httptest.NewRecorder()
	router.ServeHTTP(recOldAdmCookie, reqOldAdmCookie)
	assertACStatus(t, recOldAdmCookie, http.StatusUnauthorized)
	assertACErrCode(t, recOldAdmCookie, "unauthorized")
	assertClearedAuthCookie(t, recOldAdmCookie)

	// 3. Old user Bearer token on /api/v1/douban/home -> 401 login_required with clear message.
	rec = doACRequest(router, http.MethodGet, "/api/v1/douban/home", "", oldUserTok, "")
	assertACStatus(t, rec, http.StatusUnauthorized)
	assertACErrCode(t, rec, "login_required")
	if !strings.Contains(rec.Body.String(), "重新登录") || !strings.Contains(rec.Body.String(), "电视端") {
		t.Fatalf("expected re-login & TV hint in user 401 body, got %s", rec.Body.String())
	}

	// 4. Old user Cookie on /api/v1/auth/me -> 200, authenticated=false, require_login=true, session_expired=true, clears cookie.
	reqOldUserMe := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	reqOldUserMe.AddCookie(&http.Cookie{Name: authCookieName, Value: oldUserTok})
	recOldUserMe := httptest.NewRecorder()
	router.ServeHTTP(recOldUserMe, reqOldUserMe)
	assertACStatus(t, recOldUserMe, http.StatusOK)
	assertClearedAuthCookie(t, recOldUserMe)
	var meResp struct {
		Data struct {
			Authenticated  bool `json:"authenticated"`
			RequireLogin   bool `json:"require_login"`
			SessionExpired bool `json:"session_expired"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recOldUserMe.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("unmarshal me resp: %v", err)
	}
	if meResp.Data.Authenticated || !meResp.Data.RequireLogin || !meResp.Data.SessionExpired {
		t.Fatalf("unexpected meResp after rotation: %+v", meResp.Data)
	}

	// 5. Admin logs in again -> gets new token -> /api/v1/admin/users returns 200.
	recLogin := doACRequest(router, http.MethodPost, "/api/v1/auth/login", `{"username":"adm_rot","password":"pass1234"}`, "", "")
	assertACStatus(t, recLogin, http.StatusOK)
	var loginResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recLogin.Body.Bytes(), &loginResp); err != nil || loginResp.Data.Token == "" {
		t.Fatalf("login failed: err=%v body=%s", err, recLogin.Body.String())
	}
	newAdminTok := loginResp.Data.Token
	rec = doACRequest(router, http.MethodGet, "/api/v1/admin/users", "", newAdminTok, "")
	assertACStatus(t, rec, http.StatusOK)

	// 6. Saving settings again while require_login is ALREADY true does NOT rotate jwt_secret.
	recSaveAgain := doACRequest(router, http.MethodPut, "/api/v1/settings", `{"require_login":true,"guest_search_enabled":false}`, newAdminTok, "")
	assertACStatus(t, recSaveAgain, http.StatusOK)
	var saveAgainResp struct {
		Data struct {
			ReloginRequired bool `json:"relogin_required"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recSaveAgain.Body.Bytes(), &saveAgainResp); err != nil {
		t.Fatalf("unmarshal saveAgainResp: %v", err)
	}
	if saveAgainResp.Data.ReloginRequired {
		t.Fatalf("expected relogin_required=false when require_login already on")
	}
	if s, _ := db.GetSetting(ctx, "jwt_secret"); s != rotatedSecret {
		t.Fatalf("jwt_secret rotated unexpectedly on redundant save")
	}
	rec = doACRequest(router, http.MethodGet, "/api/v1/admin/users", "", newAdminTok, "")
	assertACStatus(t, rec, http.StatusOK)

	// 7. Disabling require_login (true -> false) does NOT rotate jwt_secret.
	recDisable := doACRequest(router, http.MethodPut, "/api/v1/settings", `{"require_login":false}`, newAdminTok, "")
	assertACStatus(t, recDisable, http.StatusOK)
	var disableResp struct {
		Data struct {
			ReloginRequired bool `json:"relogin_required"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recDisable.Body.Bytes(), &disableResp); err != nil {
		t.Fatalf("unmarshal disableResp: %v", err)
	}
	if disableResp.Data.ReloginRequired {
		t.Fatalf("expected relogin_required=false when disabling require_login")
	}
	if s, _ := db.GetSetting(ctx, "jwt_secret"); s != rotatedSecret {
		t.Fatalf("jwt_secret rotated unexpectedly when disabling require_login")
	}
	rec = doACRequest(router, http.MethodGet, "/api/v1/admin/users", "", newAdminTok, "")
	assertACStatus(t, rec, http.StatusOK)
}

func assertClearedAuthCookie(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == authCookieName {
			if c.MaxAge < 0 || c.Value == "" {
				return
			}
			t.Fatalf("expected cleared %s cookie, got value=%q maxAge=%d", authCookieName, c.Value, c.MaxAge)
		}
	}
	t.Fatalf("expected Set-Cookie clearing %s, got %v", authCookieName, rec.Header().Values("Set-Cookie"))
}

func TestClearQuarkCredentialsEndpoint(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	if err := db.SetSettingsBatch(ctx, map[string]string{
		"quark_cookie":                 "__pus=abc123; __kp=xyz",
		"quarktv_device_id":            "dev-keep-01",
		"quarktv_refresh_token":        "tv-ref-token",
		"quarktv_access_token":         "tv-acc-token",
		"quarktv_token_expires_at":     "1999999999",
		"quarktv_uid":                  "uid-123",
		"quarktv_nickname":             "TestTV",
		"quarktv_preferred_resolution": "2k",
		"quarktv_allow_dolby":          "1",
		"original_stream_mode":         "tv_nocookie",
	}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	qc, err := quark.NewClient(db, nil)
	if err != nil {
		t.Fatalf("new quark client: %v", err)
	}
	tvSvc := quark.NewTVService(db, nil)
	tvSvc.SetCircuitBreaker(qc.CircuitBreaker())
	logMgr, _, err := logger.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("new log manager: %v", err)
	}
	t.Cleanup(logMgr.Close)

	// Trip the circuit breaker to verify clearing resets it.
	qc.CircuitBreaker().RecordTrip(errors.New("HTTP 421: acc forbid: [acc_forbid_stage_2]"), "test")
	if !qc.CircuitBreaker().IsOpen() {
		t.Fatalf("expected circuit breaker to be open")
	}

	h := &Handler{
		db:     db,
		auth:   NewAuth(db),
		quark:  qc,
		tv:     tvSvc,
		logMgr: logMgr,
	}
	router := NewRouter(h)

	admin := createACUser(t, ctx, db, "adm_clr", "pass1234", "admin")
	user := createACUser(t, ctx, db, "usr_clr", "pass1234", "user")
	adminTok := mustACToken(t, ctx, h.auth, admin)
	userTok := mustACToken(t, ctx, h.auth, user)

	// Guest -> 401
	rec := doACRequest(router, http.MethodDelete, "/api/v1/settings/cookie", "", "", "")
	assertACStatus(t, rec, http.StatusUnauthorized)

	// Non-admin -> 403
	rec = doACRequest(router, http.MethodDelete, "/api/v1/settings/cookie", "", userTok, "")
	assertACStatus(t, rec, http.StatusForbidden)

	// Admin -> 200
	rec = doACRequest(router, http.MethodDelete, "/api/v1/settings/cookie", "", adminTok, "")
	assertACStatus(t, rec, http.StatusOK)

	if qc.HasCookie() {
		t.Fatalf("expected quark client cookie to be cleared")
	}
	if ck, _ := db.GetSetting(ctx, "quark_cookie"); ck != "" {
		t.Fatalf("expected quark_cookie cleared, got %q", ck)
	}
	for _, k := range []string{"quarktv_refresh_token", "quarktv_access_token", "quarktv_uid", "quarktv_nickname"} {
		if v, _ := db.GetSetting(ctx, k); v != "" {
			t.Fatalf("expected %s cleared, got %q", k, v)
		}
	}
	if v, _ := db.GetSetting(ctx, "quarktv_token_expires_at"); v != "0" {
		t.Fatalf("expected quarktv_token_expires_at=0, got %q", v)
	}
	if qc.CircuitBreaker().IsOpen() {
		t.Fatalf("expected circuit breaker to be reset to closed")
	}
	if v, _ := db.GetSetting(ctx, "quarktv_device_id"); v != "dev-keep-01" {
		t.Fatalf("expected quarktv_device_id preserved, got %q", v)
	}
	if v, _ := db.GetSetting(ctx, "quarktv_preferred_resolution"); v != "2k" {
		t.Fatalf("expected quarktv_preferred_resolution preserved, got %q", v)
	}
	if v, _ := db.GetSetting(ctx, "quarktv_allow_dolby"); v != "1" {
		t.Fatalf("expected quarktv_allow_dolby preserved, got %q", v)
	}
	if v, _ := db.GetSetting(ctx, "original_stream_mode"); v != "tv_nocookie" {
		t.Fatalf("expected original_stream_mode preserved, got %q", v)
	}
}

func TestAdminPatchUserEditUsernameAndOptionalPassword(t *testing.T) {
	ctx := context.Background()
	db := openACTestDB(t)
	h := newACTestHandler(db)
	router := NewRouter(h)

	admin := createACUser(t, ctx, db, "adm_edit", "pass1234", "admin")
	target := createACUser(t, ctx, db, "old_name", "orig5678", "user")
	other := createACUser(t, ctx, db, "taken_name", "other123", "user")
	adminTok := mustACToken(t, ctx, h.auth, admin)

	// 1. Duplicate username -> 400
	rec := doACRequest(router, http.MethodPatch, "/api/v1/admin/users/"+strconv.FormatInt(target.ID, 10), `{"username":"`+other.Username+`"}`, adminTok, "")
	assertACStatus(t, rec, http.StatusBadRequest)

	// 2. Blank username -> 400
	rec = doACRequest(router, http.MethodPatch, "/api/v1/admin/users/"+strconv.FormatInt(target.ID, 10), `{"username":"   "}`, adminTok, "")
	assertACStatus(t, rec, http.StatusBadRequest)

	// 3. Edit username + display_name with NO password -> password hash unchanged
	oldHash := target.PasswordHash
	rec = doACRequest(router, http.MethodPatch, "/api/v1/admin/users/"+strconv.FormatInt(target.ID, 10), `{"username":"new_name","display_name":"新昵称"}`, adminTok, "")
	assertACStatus(t, rec, http.StatusOK)

	updated, err := db.GetUserByID(ctx, target.ID)
	if err != nil || updated == nil {
		t.Fatalf("get updated user: %v", err)
	}
	if updated.Username != "new_name" || updated.DisplayName != "新昵称" {
		t.Fatalf("unexpected updated fields: %+v", updated)
	}
	if updated.PasswordHash != oldHash {
		t.Fatalf("expected password hash unchanged when password omitted")
	}

	// 4. Edit with new password -> password hash updated
	rec = doACRequest(router, http.MethodPatch, "/api/v1/admin/users/"+strconv.FormatInt(target.ID, 10), `{"new_password":"newpass99"}`, adminTok, "")
	assertACStatus(t, rec, http.StatusOK)
	updated2, _ := db.GetUserByID(ctx, target.ID)
	if updated2.PasswordHash == oldHash {
		t.Fatalf("expected password hash updated")
	}
}
