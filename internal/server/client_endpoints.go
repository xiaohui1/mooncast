package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	tvQRTTL          = 5 * time.Minute
	tvClientTokenTTL = 30 * 24 * time.Hour
)

// ---- TV 扫码登录配对（内存态，5 分钟有效期，confirmed 后一次性防重放） ----

type tvQRUser struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

type tvQRSession struct {
	code      string
	status    string // "waiting" | "confirmed"
	token     string
	user      *tvQRUser
	expiresAt time.Time
}

type tvQRStore struct {
	mu       sync.Mutex
	sessions map[string]*tvQRSession
	nowFn    func() time.Time
}

func newTVQRStore() *tvQRStore {
	return &tvQRStore{
		sessions: make(map[string]*tvQRSession),
		nowFn:    time.Now,
	}
}

func (h *Handler) getTVQRStore() *tvQRStore {
	if h.tvQR == nil {
		h.tvQR = newTVQRStore()
	}
	return h.tvQR
}

func (s *tvQRStore) now() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *tvQRStore) pruneLocked(now time.Time) {
	for k, sess := range s.sessions {
		if sess == nil || !now.Before(sess.expiresAt) {
			delete(s.sessions, k)
		}
	}
}

func (s *tvQRStore) start() (string, int, error) {
	buf := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", 0, err
	}
	code := hex.EncodeToString(buf)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[string]*tvQRSession)
	}
	s.pruneLocked(now)
	s.sessions[code] = &tvQRSession{
		code:      code,
		status:    "waiting",
		expiresAt: now.Add(tvQRTTL),
	}
	return code, int(tvQRTTL.Seconds()), nil
}

type tvQRPollResult struct {
	Status string    `json:"status"`
	Token  string    `json:"token,omitempty"`
	User   *tvQRUser `json:"user,omitempty"`
}

func (s *tvQRStore) poll(code string) tvQRPollResult {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		return tvQRPollResult{Status: "expired"}
	}
	s.pruneLocked(now)

	sess, ok := s.sessions[code]
	if !ok || sess == nil || !now.Before(sess.expiresAt) {
		delete(s.sessions, code)
		return tvQRPollResult{Status: "expired"}
	}
	if sess.status == "confirmed" {
		tok := sess.token
		var usr *tvQRUser
		if sess.user != nil {
			uCopy := *sess.user
			usr = &uCopy
		}
		delete(s.sessions, code)
		return tvQRPollResult{
			Status: "confirmed",
			Token:  tok,
			User:   usr,
		}
	}
	return tvQRPollResult{Status: "waiting"}
}

type tvQRConfirmState int

const (
	tvQRConfirmOK tvQRConfirmState = iota
	tvQRConfirmExpired
	tvQRConfirmAlreadyUsed
)

func (s *tvQRStore) checkWaiting(code string) tvQRConfirmState {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		return tvQRConfirmExpired
	}
	s.pruneLocked(now)
	sess, ok := s.sessions[code]
	if !ok || sess == nil || !now.Before(sess.expiresAt) {
		delete(s.sessions, code)
		return tvQRConfirmExpired
	}
	if sess.status != "waiting" {
		return tvQRConfirmAlreadyUsed
	}
	return tvQRConfirmOK
}

func (s *tvQRStore) confirm(code, token string, user *tvQRUser) tvQRConfirmState {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		return tvQRConfirmExpired
	}
	s.pruneLocked(now)
	sess, ok := s.sessions[code]
	if !ok || sess == nil || !now.Before(sess.expiresAt) {
		delete(s.sessions, code)
		return tvQRConfirmExpired
	}
	if sess.status != "waiting" {
		return tvQRConfirmAlreadyUsed
	}
	sess.status = "confirmed"
	sess.token = token
	if user != nil {
		uCopy := *user
		sess.user = &uCopy
	}
	return tvQRConfirmOK
}

func (h *Handler) startTVQR(w http.ResponseWriter, r *http.Request) {
	code, expiresIn, err := h.getTVQRStore().start()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "生成 TV 配对码失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":       code,
		"expires_in": expiresIn,
	})
}

func (h *Handler) pollTVQR(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "code 不能为空")
		return
	}
	res := h.getTVQRStore().poll(code)
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) confirmTVQR(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	code := strings.TrimSpace(body.Code)
	if code == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "code 不能为空")
		return
	}

	store := h.getTVQRStore()
	switch store.checkWaiting(code) {
	case tvQRConfirmExpired:
		writeJSONError(w, http.StatusGone, "tv_qr_expired", "配对码无效或已过期")
		return
	case tvQRConfirmAlreadyUsed:
		writeJSONError(w, http.StatusConflict, "tv_qr_used", "该配对码已被确认")
		return
	}

	u, err := h.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if u == nil || u.Disabled {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "账号不存在或已停用")
		return
	}

	tok, err := h.auth.IssueTokenWithTTL(r.Context(), u, tvClientTokenTTL)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}

	state := store.confirm(code, tok, &tvQRUser{
		ID:          u.ID,
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Role:        u.Role,
	})
	switch state {
	case tvQRConfirmExpired:
		writeJSONError(w, http.StatusGone, "tv_qr_expired", "配对码无效或已过期")
		return
	case tvQRConfirmAlreadyUsed:
		writeJSONError(w, http.StatusConflict, "tv_qr_used", "该配对码已被确认")
		return
	}

	if h.logMgr != nil {
		h.logMgr.LogAction("账号鉴权", u.Username, "确认 TV 扫码登录授权", "ip="+r.RemoteAddr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"confirmed": true,
	})
}
