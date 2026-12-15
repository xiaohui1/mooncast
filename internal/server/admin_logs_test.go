package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mooncast/internal/database"
	"mooncast/internal/logger"
)

type adminLogsEnvelope struct {
	Code    int    `json:"code"`
	ErrCode string `json:"errCode"`
	Message string `json:"message"`
	Data    struct {
		Date        string                `json:"date"`
		StartDate   string                `json:"start_date"`
		EndDate     string                `json:"end_date"`
		MatchedDays int                   `json:"matched_days"`
		Category    string                `json:"category"`
		Level       string                `json:"level"`
		Total       int                   `json:"total"`
		Offset      int                   `json:"offset"`
		Limit       int                   `json:"limit"`
		HasMore     bool                  `json:"has_more"`
		Truncated   bool                  `json:"truncated"`
		Counts      logger.LogLevelCounts `json:"counts"`
		Facets      logger.LogFacets      `json:"facets"`
		Records     []logger.LogRecord    `json:"records"`
	} `json:"data"`
}

func setupAdminLogsTestServer(t *testing.T, withLogMgr bool) (http.Handler, string, string) {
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
	adminTok, err := auth.IssueToken(ctx, adminUser)
	if err != nil {
		t.Fatalf("issue admin token: %v", err)
	}

	var logMgr *logger.Manager
	var logsDir string
	if withLogMgr {
		logsDir = filepath.Join(tmpDir, "logs")
		logMgr, _, err = logger.NewManager(logsDir)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		t.Cleanup(logMgr.Close)
	}

	h := NewHandler(db, tmpDir, auth, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, logMgr, slog.Default())
	return NewRouter(h), adminTok, logsDir
}

func writeTestDayLog(t *testing.T, logsDir, date, category, body string) {
	t.Helper()
	dir := filepath.Join(logsDir, date)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, category+".log"), []byte(body), 0o640); err != nil {
		t.Fatalf("write %s.log: %v", category, err)
	}
}

func decodeAdminLogsResp(t *testing.T, body string) adminLogsEnvelope {
	t.Helper()
	var env adminLogsEnvelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("unmarshal response: %v (body=%s)", err, body)
	}
	return env
}

func TestAdminReadLog_NilManager(t *testing.T) {
	router, adminTok, _ := setupAdminLogsTestServer(t, false)
	rec := doJSONReq(router, http.MethodGet, "/api/v1/admin/logs", adminTok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	env := decodeAdminLogsResp(t, rec.Body.String())
	if env.Data.HasMore {
		t.Fatalf("expected has_more=false")
	}
	if env.Data.Records == nil || len(env.Data.Records) != 0 {
		t.Fatalf("expected empty non-nil records, got %+v", env.Data.Records)
	}
	if env.Data.Facets.Users == nil || len(env.Data.Facets.Users) != 0 {
		t.Fatalf("expected empty non-nil users, got %+v", env.Data.Facets.Users)
	}
	if len(env.Data.Facets.Modules) != len(logger.KnownModules) {
		t.Fatalf("len(modules) = %d, want %d", len(env.Data.Facets.Modules), len(logger.KnownModules))
	}
}

func TestAdminReadLog_LegacyDateCrossDayFilteringAndPagination(t *testing.T) {
	router, adminTok, logsDir := setupAdminLogsTestServer(t, true)

	writeTestDayLog(t, logsDir, "2026-12-10", "server", strings.Join([]string{
		`time=2026-12-10T08:00:00Z level=INFO msg="系统启动" module="系统服务"`,
		`time=2026-12-10T09:00:00Z level=INFO msg="用户登录" module="账号鉴权" user="alice"`,
		`time=2026-12-10T10:00:00Z level=WARN msg="搜片超时" module="搜片验活" user="alice"`,
	}, "\n")+"\n")

	writeTestDayLog(t, logsDir, "2026-12-11", "server", strings.Join([]string{
		`time=2026-12-11T11:00:00Z level=ERROR msg="登录密码错误" module="账号鉴权" user="bob"`,
		`time=2026-12-11T12:00:00Z level=INFO msg="自动清理" module="日志运维"`,
	}, "\n")+"\n")

	// 1. Legacy ?date=2026-12-10
	recLegacy := doJSONReq(router, http.MethodGet, "/api/v1/admin/logs?date=2026-12-10", adminTok, "")
	if recLegacy.Code != http.StatusOK {
		t.Fatalf("legacy date status=%d body=%s", recLegacy.Code, recLegacy.Body.String())
	}
	envLegacy := decodeAdminLogsResp(t, recLegacy.Body.String())
	if envLegacy.Data.Date != "2026-12-10" || envLegacy.Data.StartDate != "2026-12-10" || envLegacy.Data.EndDate != "2026-12-10" {
		t.Fatalf("legacy date mismatch: date=%q start=%q end=%q", envLegacy.Data.Date, envLegacy.Data.StartDate, envLegacy.Data.EndDate)
	}
	if envLegacy.Data.MatchedDays != 1 || envLegacy.Data.Total != 3 {
		t.Fatalf("legacy matched=%d total=%d, want 1 and 3", envLegacy.Data.MatchedDays, envLegacy.Data.Total)
	}

	// 2. Cross-day range + module + user=__real__
	q := url.Values{}
	q.Set("start_date", "2026-12-10")
	q.Set("end_date", "2026-12-11")
	q.Set("module", "账号鉴权")
	q.Set("user", "__real__")
	recCross := doJSONReq(router, http.MethodGet, "/api/v1/admin/logs?"+q.Encode(), adminTok, "")
	if recCross.Code != http.StatusOK {
		t.Fatalf("cross-day status=%d body=%s", recCross.Code, recCross.Body.String())
	}
	envCross := decodeAdminLogsResp(t, recCross.Body.String())
	if envCross.Data.Date != "2026-12-11" || envCross.Data.MatchedDays != 2 {
		t.Fatalf("cross-day meta mismatch: date=%q matched_days=%d", envCross.Data.Date, envCross.Data.MatchedDays)
	}
	if envCross.Data.Total != 2 || len(envCross.Data.Records) != 2 {
		t.Fatalf("cross-day filtered total=%d len=%d, want 2", envCross.Data.Total, len(envCross.Data.Records))
	}
	if envCross.Data.Records[0].User != "bob" || envCross.Data.Records[1].User != "alice" {
		t.Fatalf("unexpected record order: %+v", envCross.Data.Records)
	}

	// 3. Pagination across all records (5 total across 2 days)
	recPage := doJSONReq(router, http.MethodGet, "/api/v1/admin/logs?start_date=2026-12-10&end_date=2026-12-11&offset=2&limit=2", adminTok, "")
	if recPage.Code != http.StatusOK {
		t.Fatalf("pagination status=%d body=%s", recPage.Code, recPage.Body.String())
	}
	envPage := decodeAdminLogsResp(t, recPage.Body.String())
	if envPage.Data.Total != 5 || envPage.Data.Offset != 2 || envPage.Data.Limit != 2 || !envPage.Data.HasMore || len(envPage.Data.Records) != 2 {
		t.Fatalf("pagination mismatch: total=%d offset=%d limit=%d has_more=%v len=%d",
			envPage.Data.Total, envPage.Data.Offset, envPage.Data.Limit, envPage.Data.HasMore, len(envPage.Data.Records))
	}

	// 4. Invalid date and reversed date range return 400
	for _, bad := range []string{
		"/api/v1/admin/logs?date=../etc",
		"/api/v1/admin/logs?start_date=2026-12-11&end_date=2026-12-10",
	} {
		recBad := doJSONReq(router, http.MethodGet, bad, adminTok, "")
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400 (body=%s)", bad, recBad.Code, recBad.Body.String())
		}
	}
}
