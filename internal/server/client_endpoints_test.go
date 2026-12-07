package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"mooncast/internal/database"
)

func setupClientTestServer(t *testing.T) (*database.DB, *Auth, *Handler, http.Handler) {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		t.Fatalf("EnsureSecuritySecrets: %v", err)
	}

	auth := NewAuth(db)
	h := &Handler{
		db:   db,
		auth: auth,
		tvQR: newTVQRStore(),
	}
	return db, auth, h, NewRouter(h)
}

func TestTVQRPairing_FullLifecycleAndAntiReplay(t *testing.T) {
	ctx := context.Background()
	_, auth, h, router := setupClientTestServer(t)

	u, err := auth.RegisterUser(ctx, "tvuser", "TV User", "pass1234")
	if err != nil {
		t.Fatalf("RegisterUser: %v", err)
	}
	userTok, err := auth.IssueToken(ctx, u)
	if err != nil {
		t.Fatalf("IssueToken: %v", err)
	}

	// 1. start
	reqStart := httptest.NewRequest(http.MethodPost, "/api/v1/auth/tv-qr/start", nil)
	recStart := httptest.NewRecorder()
	router.ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("tv-qr start failed: %d %s", recStart.Code, recStart.Body.String())
	}
	var startResp struct {
		Code int `json:"code"`
		Data struct {
			Code      string `json:"code"`
			ExpiresIn int    `json:"expires_in"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recStart.Body.Bytes(), &startResp); err != nil {
		t.Fatalf("decode startResp: %v", err)
	}
	code := startResp.Data.Code
	if len(code) != 32 || startResp.Data.ExpiresIn != 300 {
		t.Fatalf("unexpected tv-qr start data: %+v", startResp.Data)
	}

	// 2. poll waiting
	reqPoll1 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/tv-qr/poll?code="+code, nil)
	recPoll1 := httptest.NewRecorder()
	router.ServeHTTP(recPoll1, reqPoll1)
	if recPoll1.Code != http.StatusOK {
		t.Fatalf("poll waiting status=%d", recPoll1.Code)
	}
	var poll1 struct {
		Data tvQRPollResult `json:"data"`
	}
	_ = json.Unmarshal(recPoll1.Body.Bytes(), &poll1)
	if poll1.Data.Status != "waiting" || poll1.Data.Token != "" {
		t.Fatalf("expected waiting without token, got %+v", poll1.Data)
	}

	// 3. unauthenticated confirm rejected
	reqConfirmNoAuth := httptest.NewRequest(http.MethodPost, "/api/v1/auth/tv-qr/confirm", strings.NewReader(`{"code":"`+code+`"}`))
	reqConfirmNoAuth.Header.Set("Content-Type", "application/json")
	recConfirmNoAuth := httptest.NewRecorder()
	router.ServeHTTP(recConfirmNoAuth, reqConfirmNoAuth)
	if recConfirmNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated tv-qr confirm, got %d", recConfirmNoAuth.Code)
	}

	// 4. authenticated confirm
	reqConfirm := httptest.NewRequest(http.MethodPost, "/api/v1/auth/tv-qr/confirm", strings.NewReader(`{"code":"`+code+`"}`))
	reqConfirm.Header.Set("Content-Type", "application/json")
	reqConfirm.Header.Set("Authorization", "Bearer "+userTok)
	recConfirm := httptest.NewRecorder()
	router.ServeHTTP(recConfirm, reqConfirm)
	if recConfirm.Code != http.StatusOK {
		t.Fatalf("tv-qr confirm failed: %d %s", recConfirm.Code, recConfirm.Body.String())
	}

	// 5. poll confirmed -> receives 30-day JWT & user
	reqPoll2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/tv-qr/poll?code="+code, nil)
	recPoll2 := httptest.NewRecorder()
	router.ServeHTTP(recPoll2, reqPoll2)
	if recPoll2.Code != http.StatusOK {
		t.Fatalf("poll confirmed status=%d", recPoll2.Code)
	}
	var poll2 struct {
		Data tvQRPollResult `json:"data"`
	}
	_ = json.Unmarshal(recPoll2.Body.Bytes(), &poll2)
	if poll2.Data.Status != "confirmed" || poll2.Data.Token == "" || poll2.Data.User == nil || poll2.Data.User.Username != "tvuser" {
		t.Fatalf("expected confirmed with token & user, got %+v", poll2.Data)
	}

	claims, ok := auth.VerifyToken(ctx, poll2.Data.Token)
	if !ok || claims.UserID != u.ID {
		t.Fatalf("expected issued TV JWT to verify for user %d", u.ID)
	}
	parsedTok, _, err := jwt.NewParser().ParseUnverified(poll2.Data.Token, jwt.MapClaims{})
	if err != nil {
		t.Fatalf("ParseUnverified: %v", err)
	}
	mapClaims := parsedTok.Claims.(jwt.MapClaims)
	iat := int64(mapClaims["iat"].(float64))
	exp := int64(mapClaims["exp"].(float64))
	ttl := time.Duration(exp-iat) * time.Second
	if ttl < 29*24*time.Hour || ttl > 31*24*time.Hour {
		t.Fatalf("expected ~30d TTL for TV token, got %v", ttl)
	}

	// 6. replay poll must be expired / invalidated
	reqPoll3 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/tv-qr/poll?code="+code, nil)
	recPoll3 := httptest.NewRecorder()
	router.ServeHTTP(recPoll3, reqPoll3)
	var poll3 struct {
		Data tvQRPollResult `json:"data"`
	}
	_ = json.Unmarshal(recPoll3.Body.Bytes(), &poll3)
	if poll3.Data.Status != "expired" || poll3.Data.Token != "" {
		t.Fatalf("expected consumed code to return expired without token, got %+v", poll3.Data)
	}

	// 7. time expiry test
	now := time.Now()
	h.tvQR.nowFn = func() time.Time { return now }
	code2, _, err := h.tvQR.start()
	if err != nil {
		t.Fatalf("start code2: %v", err)
	}
	now = now.Add(tvQRTTL + time.Second)
	if res := h.tvQR.poll(code2); res.Status != "expired" {
		t.Fatalf("expected expired after TTL, got %+v", res)
	}
}

