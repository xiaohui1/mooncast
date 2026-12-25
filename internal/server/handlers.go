package server

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/douban"
	"mooncast/internal/httpx"
	"mooncast/internal/lifecycle"
	"mooncast/internal/netutil"
	"mooncast/internal/logger"
	"mooncast/internal/pansou"
	"mooncast/internal/quark"
	"mooncast/internal/room"
	"mooncast/internal/scraper"
	"mooncast/internal/scraper/fnos"
	"mooncast/internal/subtitle"
	"mooncast/internal/tracker"
	"mooncast/internal/updater"
)

var (
	errInvalidPassword = errors.New("当前密码不正确")
	errInvalidUsername = errors.New("用户名需为 2~24 位字母、数字、中文或下划线")
	errWeakPassword    = errors.New("密码至少需要 4 位")
	errUsernameExists  = errors.New("用户名已存在")
)

type Handler struct {
	db        *database.DB
	dataDir   string
	auth      *Auth
	quark     *quark.Client
	tv        *quark.TVService
	play      *quark.PlayService
	pansou    *pansou.Facade
	douban    *douban.Service
	scraper   *scraper.Service
	lifecycle *lifecycle.Service
	tracker   *tracker.Scheduler
	subtitle  *subtitle.Service
	roomHub      *room.Hub
	logMgr       *logger.Manager
	log          *slog.Logger
	loginLimiter           *loginRateLimiter
	ipLimiter              *ipRateLimiter
	captchas               *captchaStore
	tvQR                   *tvQRStore
	giteeAPIBase           string
	giteeHTTPClient        *http.Client
	posterBackfillInflight sync.Map
	overviewBackfillInflight sync.Map
	overviewBackfillLast     sync.Map
	playAuditOnce            sync.Once
	playAudit                *playAuditTracker
}

func NewHandler(
	db *database.DB,
	dataDir string,
	auth *Auth,
	q *quark.Client,
	tv *quark.TVService,
	play *quark.PlayService,
	ps *pansou.Facade,
	dbSvc *douban.Service,
	sc *scraper.Service,
	lc *lifecycle.Service,
	tr *tracker.Scheduler,
	sub *subtitle.Service,
	roomHub *room.Hub,
	logMgr *logger.Manager,
	log *slog.Logger,
) *Handler {
	handlerErrLog = log
	ipLim := newIPRateLimiter(log)
	ipLim.SetLogManager(logMgr)
	if auth != nil {
		auth.SetSecurityBlockHook(func(ip, user, reason, path, detail string) {
			ipLim.LogSecurityEvent(ip, user, reason, path, "强制登录模式拦截未登录访问", detail, false)
		})
	}
	return &Handler{
		db:        db,
		dataDir:   dataDir,
		auth:      auth,
		quark:     q,
		tv:        tv,
		play:      play,
		pansou:    ps,
		douban:    dbSvc,
		scraper:   sc,
		lifecycle: lc,
		tracker:   tr,
		subtitle:  sub,
		roomHub:      roomHub,
		logMgr:       logMgr,
		log:          log,
		loginLimiter: newLoginRateLimiter(),
		ipLimiter:    ipLim,
		captchas:     newCaptchaStore(),
		tvQR:         newTVQRStore(),
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": 0,
		"data": data,
	})
}

var handlerErrLog *slog.Logger

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	if status >= http.StatusInternalServerError && !strings.Contains(strings.ToLower(msg), "context canceled") {
		l := handlerErrLog
		if l == nil {
			l = slog.Default()
		}
		method, reqPath, reqIP := extractRequestMeta(w)
		if method != "" || reqPath != "" || reqIP != "" {
			l.Error("服务端接口异常", "method", method, "path", reqPath, "ip", reqIP, "status", status, "err_code", code, "message", msg)
		} else {
			l.Error("服务端接口异常", "status", status, "err_code", code, "message", msg)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    status,
		"errCode": code,
		"message": msg,
	})
}

func extractRequestMeta(w http.ResponseWriter) (string, string, string) {
	type metaProvider interface {
		RequestMeta() (string, string)
	}
	type ipProvider interface {
		RequestIP() string
	}
	type unwrapper interface {
		Unwrap() http.ResponseWriter
	}
	var method, reqPath, reqIP string
	for cur := w; cur != nil; {
		if mp, ok := cur.(metaProvider); ok && method == "" && reqPath == "" {
			method, reqPath = mp.RequestMeta()
		}
		if ipP, ok := cur.(ipProvider); ok && reqIP == "" {
			reqIP = ipP.RequestIP()
		}
		if (method != "" || reqPath != "") && reqIP != "" {
			break
		}
		u, ok := cur.(unwrapper)
		if !ok {
			break
		}
		cur = u.Unwrap()
	}
	return method, reqPath, reqIP
}

func actorOf(r *http.Request) string {
	if claims := GetClaims(r.Context()); claims != nil && claims.Username != "" {
		return claims.Username
	}
	return "guest"
}

func (h *Handler) logSecurityBlock(r *http.Request, reason, title, detail string) {
	ip := clientIPOf(r)
	user := actorOf(r)
	fullDetail := detail
	if h.ipLimiter != nil {
		h.ipLimiter.LogSecurityEvent(ip, user, reason, r.URL.Path, title, fullDetail, false)
		return
	}
	if h.logMgr != nil {
		var parts []string
		if reason != "" {
			parts = append(parts, "reason="+reason)
		}
		parts = append(parts, "path="+r.URL.Path)
		if strings.TrimSpace(fullDetail) != "" {
			parts = append(parts, strings.TrimSpace(fullDetail))
		}
		h.logMgr.LogWarnAction("安全防护", user, ip, title, strings.Join(parts, " "))
	}
}

func writeAppErr(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if ae, ok := domain.AsAppError(err); ok {
		status := http.StatusBadRequest
		switch ae.Code {
		case domain.CodeNotFound:
			status = http.StatusNotFound
		case domain.CodeAuthExpired:
			status = http.StatusUnauthorized
		case domain.CodePermissionDenied:
			status = http.StatusForbidden
		case domain.CodeInternal:
			status = http.StatusInternalServerError
		case domain.CodeDriverError:
			status = http.StatusBadGateway
		}
		writeJSONError(w, status, string(ae.Code), ae.Message)
		return
	}
	writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"app":     "MoonCast",
		"version": updater.Version,
		"commit":  updater.Commit,
	})
}

func (h *Handler) isRequireLogin(ctx context.Context) bool {
	return h.auth.IsRequireLogin(ctx)
}

func (h *Handler) isGuestSearchEnabled(ctx context.Context) bool {
	v, _ := h.db.GetSetting(ctx, "guest_search_enabled")
	s := strings.TrimSpace(v)
	return s != "0" && !strings.EqualFold(s, "false")
}

func (h *Handler) publicStats(w http.ResponseWriter, r *http.Request) {
	st := h.pansou.Stats()
	allowReg, _ := h.db.GetSetting(r.Context(), "allow_register")
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin_count":         st.PluginCount,
		"channel_count":        st.ChannelCount,
		"tg_reachable":         st.TGReachable,
		"allow_register":       allowReg != "0",
		"require_login":        h.isRequireLogin(r.Context()),
		"guest_search_enabled": h.isGuestSearchEnabled(r.Context()),
	})
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIPOf(r)
	if h.loginLimiter != nil {
		if locked, _ := h.loginLimiter.IsLocked(ip, time.Now()); locked {
			h.logSecurityBlock(r, "login_locked", "登录失败次数过多已临时锁定 IP", "")
			writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "登录尝试过于频繁，请 3 分钟后再试")
			return
		}
	}
	var body struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		ClientType string `json:"client_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	u, err := h.auth.VerifyCredentials(r.Context(), body.Username, body.Password)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if u == nil {
		if h.loginLimiter != nil {
			h.loginLimiter.RecordFailure(ip, time.Now())
		}
		h.logSecurityBlock(r, "login_failed", "用户登录失败（凭证错误或账号已停用）", "username="+strings.TrimSpace(body.Username))
		writeJSONError(w, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误，或账号已停用")
		return
	}
	if h.loginLimiter != nil {
		h.loginLimiter.RecordSuccess(ip)
	}
	tokenTTL := 7 * 24 * time.Hour
	switch strings.ToLower(strings.TrimSpace(body.ClientType)) {
	case "apk", "android", "tv", "desktop":
		tokenTTL = 30 * 24 * time.Hour
	}
	tok, err := h.auth.IssueTokenWithTTL(r.Context(), u, tokenTTL)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	h.auth.SetAuthCookie(w, r, tok)
	if h.logMgr != nil {
		h.logMgr.LogAction("账号鉴权", u.Username, "用户登录成功", "role="+u.Role+" ip="+r.RemoteAddr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           u.ID,
		"username":     u.Username,
		"display_name": u.DisplayName,
		"role":         u.Role,
		"token":        tok,
	})
}

func (h *Handler) getAuthCaptcha(w http.ResponseWriter, r *http.Request) {
	id, img, _ := h.captchas.Generate()
	writeJSON(w, http.StatusOK, map[string]any{
		"captcha_id": id,
		"image_data": img,
	})
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	allowReg, _ := h.db.GetSetting(r.Context(), "allow_register")
	if allowReg == "0" {
		writeJSONError(w, http.StatusForbidden, "register_disabled", "管理员已关闭自助注册，请联系管理员开通账号")
		return
	}
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		CaptchaID   string `json:"captcha_id"`
		CaptchaCode string `json:"captcha_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if !h.captchas.Verify(body.CaptchaID, body.CaptchaCode) {
		writeJSONError(w, http.StatusBadRequest, "invalid_captcha", "图形验证码错误或已过期，请刷新重试")
		return
	}
	u, err := h.auth.RegisterUser(r.Context(), body.Username, body.DisplayName, body.Password)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	tok, err := h.auth.IssueToken(r.Context(), u)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	h.auth.SetAuthCookie(w, r, tok)
	if h.logMgr != nil {
		h.logMgr.LogAction("账号鉴权", u.Username, "新用户自助注册成功", "ip="+r.RemoteAddr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           u.ID,
		"username":     u.Username,
		"display_name": u.DisplayName,
		"role":         u.Role,
		"token":        tok,
	})
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	h.auth.ClearAuthCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}


func writeRawJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func clientIPOf(r *http.Request) string {
	return resolvedClientIP(r)
}

func (h *Handler) guestMaxRes(ctx context.Context) string {
	v, _ := h.db.GetSetting(ctx, "guest_max_resolution")
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" {
		return "4k"
	}
	return v
}

func (h *Handler) settingInt(ctx context.Context, key string, def int) int {
	v, _ := h.db.GetSetting(ctx, key)
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return def
	}
	return n
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	allowReg, _ := h.db.GetSetting(r.Context(), "allow_register")
	requireLogin := h.isRequireLogin(r.Context())
	guestSearchEnabled := h.isGuestSearchEnabled(r.Context())
	claims := GetClaims(r.Context())
	if claims == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated":        false,
			"role":                 "guest",
			"allow_register":       allowReg != "0",
			"require_login":        requireLogin,
			"guest_search_enabled": guestSearchEnabled,
			"session_expired":      HadInvalidToken(r.Context()),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":        true,
		"id":                   claims.UserID,
		"username":             claims.Username,
		"display_name":         claims.DisplayName,
		"role":                 claims.Role,
		"allow_register":       allowReg != "0",
		"require_login":        requireLogin,
		"guest_search_enabled": guestSearchEnabled,
	})
}

func (h *Handler) updateProfile(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body struct {
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	u, err := h.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil || u == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "用户不存在")
		return
	}
	if dn := strings.TrimSpace(body.DisplayName); dn != "" {
		u.DisplayName = dn
	}
	if err := h.db.UpdateUser(r.Context(), u); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if len(strings.TrimSpace(body.NewPassword)) < 4 {
		writeJSONError(w, http.StatusBadRequest, "validation", "新密码至少需要 4 位")
		return
	}
	if err := h.auth.UpdatePassword(r.Context(), claims.UserID, body.CurrentPassword, body.NewPassword); err != nil {
		if errors.Is(err, errInvalidPassword) {
			writeJSONError(w, http.StatusBadRequest, "invalid_password", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- Admin User Management ----

func (h *Handler) adminListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.db.ListUsers(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (h *Handler) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		Role        string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	u, err := h.auth.RegisterUser(r.Context(), body.Username, body.DisplayName, body.Password)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	if body.Role == "admin" {
		u.Role = "admin"
		_ = h.db.UpdateUser(r.Context(), u)
	}
	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) adminPatchUser(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效用户 ID")
		return
	}
	u, err := h.db.GetUserByID(r.Context(), id)
	if err != nil || u == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "用户不存在")
		return
	}
	var body struct {
		Username    *string `json:"username"`
		DisplayName *string `json:"display_name"`
		Role        *string `json:"role"`
		Disabled    *bool   `json:"disabled"`
		NewPassword *string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if u.ID == claims.UserID {
		if body.Disabled != nil && *body.Disabled {
			writeJSONError(w, http.StatusBadRequest, "validation", "不能禁用当前正在使用的管理员账号")
			return
		}
		if body.Role != nil && *body.Role != "admin" {
			cnt, _ := h.db.CountActiveAdmins(r.Context())
			if cnt <= 1 {
				writeJSONError(w, http.StatusBadRequest, "validation", "系统至少需保留一名管理员")
				return
			}
		}
	}
	if body.Username != nil {
		newUsername := strings.TrimSpace(*body.Username)
		if newUsername == "" {
			writeJSONError(w, http.StatusBadRequest, "validation", "用户名不能为空")
			return
		}
		if newUsername != u.Username {
			existing, gerr := h.db.GetUserByUsername(r.Context(), newUsername)
			if gerr != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", gerr.Error())
				return
			}
			if existing != nil && existing.ID != u.ID {
				writeJSONError(w, http.StatusBadRequest, "validation", "该用户名已被占用")
				return
			}
			u.Username = newUsername
		}
	}
	if body.DisplayName != nil {
		if dn := strings.TrimSpace(*body.DisplayName); dn != "" {
			u.DisplayName = dn
		}
	}
	if body.Role != nil && (*body.Role == "admin" || *body.Role == "user") {
		u.Role = *body.Role
	}
	if body.Disabled != nil {
		u.Disabled = *body.Disabled
	}
	if body.NewPassword != nil && strings.TrimSpace(*body.NewPassword) != "" {
		if len(strings.TrimSpace(*body.NewPassword)) < 4 {
			writeJSONError(w, http.StatusBadRequest, "validation", "新密码至少 4 位")
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*body.NewPassword), bcrypt.DefaultCost)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		u.PasswordHash = string(hash)
	}
	if err := h.db.UpdateUser(r.Context(), u); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效用户 ID")
		return
	}
	if id == claims.UserID {
		writeJSONError(w, http.StatusBadRequest, "validation", "不能删除当前登录的管理员账号")
		return
	}
	if err := h.db.DeleteUser(r.Context(), id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// ---- Search & Preview (Guest + User + Admin) ----

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	if GetClaims(r.Context()) == nil && !h.isGuestSearchEnabled(r.Context()) {
		h.logSecurityBlock(r, "guest_search_disabled", "拦截游客搜片请求", "kw="+strings.TrimSpace(r.URL.Query().Get("kw")))
		writeJSONError(w, http.StatusForbidden, "guest_search_disabled", "管理员已关闭游客搜片功能，请登录后使用")
		return
	}
	kw := strings.TrimSpace(r.URL.Query().Get("kw"))
	if kw == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "请输入搜索关键词")
		return
	}
	// 未登录游客禁止强制跳过缓存（防脚本带 refresh=1 硬刷盘搜与夸克验活）
	refresh := false
	if GetClaims(r.Context()) != nil {
		refresh = r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
	}
	verify := r.URL.Query().Get("verify") != "0"
	cursor := 0
	if rawCursor := strings.TrimSpace(r.URL.Query().Get("cursor")); rawCursor != "" {
		if v, err := strconv.Atoi(rawCursor); err == nil && v >= 0 {
			cursor = v
		}
	}
	limit := 20
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		if v, err := strconv.Atoi(rawLimit); err == nil {
			if v < 1 {
				v = 1
			} else if v > 60 {
				v = 60
			}
			limit = v
		}
	}

	// 单 IP 同时在途阻塞搜片上限 = 2
	if h.ipLimiter != nil {
		release, ok := h.ipLimiter.AcquireSearchSlot(resolvedClientIP(r))
		if !ok {
			h.logSecurityBlock(r, "search_rate_limited", "搜片并发过载触发限流", "kw="+kw)
			w.Header().Set("Retry-After", "2")
			writeJSONError(w, http.StatusTooManyRequests, "rate_limited", "当前有搜索正在进行中，请稍候")
			return
		}
		defer release()
	}

	out, err := h.pansou.SearchQuarkPaged(r.Context(), kw, refresh, verify, cursor, limit)
	if err != nil {
		if errors.Is(err, pansou.ErrSearchBusy) {
			h.logSecurityBlock(r, "search_rate_limited", "全站搜片并发过载触发限流", "kw="+kw)
			w.Header().Set("Retry-After", "3")
			writeJSONError(w, http.StatusTooManyRequests, "search_busy", err.Error())
			return
		}
		writeAppErr(w, err)
		return
	}
	if h.logMgr != nil && (!verify || (len(out.Items) == 0 && cursor == 0)) {
		h.logMgr.LogAction("搜片验活", actorOf(r), "执行搜片请求: "+kw, fmt.Sprintf("ip=%s verify=%v total=%d", clientIPOf(r), verify, len(out.Items)))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) inspectShare(w http.ResponseWriter, r *http.Request) {
	if GetClaims(r.Context()) == nil && !h.isGuestSearchEnabled(r.Context()) {
		h.logSecurityBlock(r, "guest_inspect_disabled", "拦截游客分享解析请求", "")
		writeJSONError(w, http.StatusForbidden, "guest_search_disabled", "管理员已关闭游客搜片与解析功能，请登录后使用")
		return
	}
	var body struct {
		ShareURL string `json:"share_url"`
		SharePwd string `json:"share_pwd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	res, err := h.lifecycle.InspectShare(r.Context(), body.ShareURL, body.SharePwd)
	if err != nil {
		if isDeadQuarkShareError(err) {
			h.pansou.MarkLinkInvalid(body.ShareURL, body.SharePwd, err.Error())
			writeJSONError(w, http.StatusGone, "share_invalid", "该夸克分享链接已失效或被取消，已自动标记过滤")
			return
		}
		writeAppErr(w, err)
		return
	}
	hasVideo := false
	for _, f := range res.Files {
		if f.IsVideo {
			hasVideo = true
			break
		}
	}
	if !hasVideo {
		h.pansou.MarkLinkInvalid(body.ShareURL, body.SharePwd, "未检测到视频文件")
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("搜片验活", actorOf(r), "解析夸克分享目录", "ip="+clientIPOf(r)+" share="+formatShareShort(body.ShareURL, "")+" files="+strconv.Itoa(len(res.Files)))
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) preparePreview(w http.ResponseWriter, r *http.Request) {
	var req lifecycle.PrepareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	req.UserAgent = r.UserAgent()
	if req.ClientType == "" {
		req.ClientType = "web"
	}
	claims := GetClaims(r.Context())
	if claims != nil {
		req.UserID = claims.UserID
	}
	req.VisitorID = GetVisitorID(r.Context())
	ip := clientIPOf(r)

	if claims == nil {
		hourlyMax := h.settingInt(r.Context(), "guest_hourly_limit", 3)
		dailyMax := h.settingInt(r.Context(), "guest_daily_limit", 8)
		if hourlyMax == 0 || dailyMax == 0 {
			h.logSecurityBlock(r, "guest_preview_disabled", "游客预览已禁用拦截", "share="+formatShareShort(req.ShareURL, ""))
			writeRawJSON(w, http.StatusForbidden, map[string]any{
				"code":      403,
				"error":     "guest_limit_reached",
				"message":   "管理员已关闭游客在线预览，请登录后观看或复制夸克链接",
				"share_url": req.ShareURL,
				"share_pwd": req.SharePwd,
			})
			return
		}
		now := time.Now().Unix()
		hCnt, _ := h.db.CountGuestPreviewsSince(r.Context(), ip, req.VisitorID, now-3600)
		dCnt, _ := h.db.CountGuestPreviewsSince(r.Context(), ip, req.VisitorID, now-86400)
		if hCnt >= hourlyMax || dCnt >= dailyMax {
			h.logSecurityBlock(r, "guest_preview_limit", "游客预览触发额度限制", "share="+formatShareShort(req.ShareURL, ""))
			writeRawJSON(w, http.StatusTooManyRequests, map[string]any{
				"code":      429,
				"error":     "guest_limit_reached",
				"message":   fmt.Sprintf("游客试看次数已达上限（每小时 %d 次 / 每天 %d 次），请登录解锁无限 4K 预览，或复制原夸克链接观看", hourlyMax, dailyMax),
				"share_url": req.ShareURL,
				"share_pwd": req.SharePwd,
			})
			return
		}
	}

	res, err := h.lifecycle.PreparePreview(r.Context(), req)
	if err != nil {
		if isDeadQuarkShareError(err) {
			h.pansou.MarkLinkInvalid(req.ShareURL, req.SharePwd, err.Error())
			writeJSONError(w, http.StatusGone, "share_invalid", "该夸克分享链接已失效或被取消，已自动标记过滤")
			return
		}
		writeAppErr(w, err)
		return
	}
	if claims == nil {
		_ = h.db.RecordGuestPreview(r.Context(), ip, req.VisitorID, res.Session.SharePwdID)
		h.db.DemoteGuestActivePreviews(r.Context(), req.VisitorID, res.Session.ID)
		quark.CapPlayForMaxRes(res.Play, h.guestMaxRes(r.Context()))
	}
	uName := "guest"
	if claims != nil {
		uName = claims.Username
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("预览会话", uName, "发起临时转存预览: "+res.Session.FileName, "ip="+ip+" session="+res.Session.ID+" fid="+res.Session.PrimaryFID)
	}
	if res != nil && res.Play != nil {
		h.rememberPlayMeta(res.Play.FileID, playAuditMeta{
			Title:      res.Session.FileName,
			FileName:   res.Play.FileName,
			ShareURL:   req.ShareURL,
			SharePwdID: res.Session.SharePwdID,
			SourceType: "搜片预览",
			Username:   uName,
			ClientType: req.ClientType,
		})
		if isNativePlaybackClient(req.ClientType) && hasNativeDirectOriginal(res.Play) {
			h.recordPlaybackLog(r, res.Play.FileID, uName, req.ClientType, buildNativeStreamRoute(res.Play))
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) heartbeatPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess, err := h.db.GetPreviewSession(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if sess == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "预览会话不存在")
		return
	}
	vid := GetVisitorID(r.Context())
	claims := GetClaims(r.Context())
	allowed := false
	if claims != nil {
		allowed = claims.Role == "admin" ||
			sess.UserID == claims.UserID ||
			(sess.UserID == 0 && sess.VisitorID != "" && sess.VisitorID == vid)
	} else {
		allowed = sess.UserID == 0 && sess.VisitorID != "" && sess.VisitorID == vid
	}
	if !allowed {
		h.logSecurityBlock(r, "preview_idor", "拦截越权续期预览会话", "session="+id)
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权操作他人预览会话")
		return
	}
	if err := h.db.TouchPreviewHeartbeat(r.Context(), id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) destroyPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var uid int64
	isAdmin := false
	if claims := GetClaims(r.Context()); claims != nil {
		uid = claims.UserID
		isAdmin = claims.Role == "admin"
	}
	force := isAdmin && r.URL.Query().Get("force") == "1"
	vid := GetVisitorID(r.Context())
	if err := h.lifecycle.ClosePreviewAsync(r.Context(), id, uid, vid, isAdmin, force); err != nil {
		writeAppErr(w, err)
		return
	}
	if h.logMgr != nil {
		uName := "guest"
		if claims := GetClaims(r.Context()); claims != nil {
			uName = claims.Username
		}
		h.logMgr.LogAction("预览会话", uName, "关闭并清理临时预览会话", "ip="+clientIPOf(r)+" session="+id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"destroyed": true})
}

func (h *Handler) collectPreview(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id := chi.URLParam(r, "id")
	var req lifecycle.CollectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	res, err := h.lifecycle.CollectPreview(r.Context(), id, claims.UserID, GetVisitorID(r.Context()), req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("影库收藏", claims.Username, "收藏入库并刮削: "+res.MediaItem.Title, "ip="+clientIPOf(r)+" type="+res.MediaItem.MediaType)
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) resolvePlay(w http.ResponseWriter, r *http.Request) {
	fid := chi.URLParam(r, "fid")
	claims := GetClaims(r.Context())
	if claims == nil || claims.Role != "admin" {
		var uid int64
		if claims != nil {
			uid = claims.UserID
		}
		ok, err := h.db.HasFIDAccess(r.Context(), fid, uid, GetVisitorID(r.Context()))
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if !ok {
			writeJSONError(w, http.StatusForbidden, "forbidden", "无权访问该播放资源")
			return
		}
	}
	clientType := r.URL.Query().Get("client")
	if clientType == "" {
		clientType = "web"
	}
	nativeClient := clientType == "apk" || clientType == "android" || clientType == "tv" || clientType == "desktop"
	trustedDirect := GetClaims(r.Context()) != nil && nativeClient
	var res *quark.PlayResponse
	var err error
	if trustedDirect {
		res, err = h.play.ResolvePlayForNative(r.Context(), fid, clientType, r.UserAgent(), true)
	} else {
		res, err = h.play.ResolvePlay(r.Context(), fid, clientType, r.UserAgent())
	}
	if err != nil {
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "ERROR",
				Stage:        "server_play",
				IP:           r.RemoteAddr,
				FileID:       fid,
				ErrorMessage: err.Error(),
				UserAgent:    r.UserAgent(),
			})
		}
		writeAppErr(w, err)
		return
	}
	if GetClaims(r.Context()) == nil {
		quark.CapPlayForMaxRes(res, h.guestMaxRes(r.Context()))
	}
	uName := "guest"
	if claims := GetClaims(r.Context()); claims != nil {
		uName = claims.Username
	}
	h.rememberPlayMeta(fid, playAuditMeta{
		FileName:   res.FileName,
		Username:   uName,
		ClientType: clientType,
	})
	if nativeClient && hasNativeDirectOriginal(res) {
		h.recordPlaybackLog(r, fid, uName, clientType, buildNativeStreamRoute(res))
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) stream302(w http.ResponseWriter, r *http.Request) {
	fid := chi.URLParam(r, "fid")
	token := r.URL.Query().Get("token")
	if !h.play.VerifyToken(r.Context(), fid, token) {
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "WARN",
				Stage:        "server_302",
				IP:           r.RemoteAddr,
				FileID:       fid,
				ErrorMessage: "播放凭证无效或已过期",
				UserAgent:    r.UserAgent(),
			})
		}
		writeJSONError(w, http.StatusUnauthorized, "invalid_stream_token", "播放凭证无效或已过期")
		return
	}
	res := r.URL.Query().Get("res")
	mode := r.URL.Query().Get("mode")
	route, err := h.play.Serve302WithRoute(w, r, fid, res, mode)
	if err != nil {
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "ERROR",
				Stage:        "server_302",
				IP:           r.RemoteAddr,
				FileID:       fid,
				Resolution:   res,
				Format:       mode,
				ErrorMessage: err.Error(),
				UserAgent:    r.UserAgent(),
			})
		}
		writeAppErr(w, err)
		return
	}
	h.recordPlaybackLog(r, fid, "", "", route)
}

func (h *Handler) streamOriginal(w http.ResponseWriter, r *http.Request) {
	fid := chi.URLParam(r, "fid")
	token := r.URL.Query().Get("token")
	if !h.play.VerifyToken(r.Context(), fid, token) {
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "WARN",
				Stage:        "server_original",
				IP:           r.RemoteAddr,
				FileID:       fid,
				ErrorMessage: "播放凭证无效或已过期",
				UserAgent:    r.UserAgent(),
			})
		}
		writeJSONError(w, http.StatusUnauthorized, "invalid_stream_token", "播放凭证无效或已过期")
		return
	}
	route, err := h.play.ServeOriginalProxyWithRoute(w, r, fid)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "ERROR",
				Stage:        "server_original",
				IP:           r.RemoteAddr,
				FileID:       fid,
				Format:       "original",
				ErrorMessage: err.Error(),
				UserAgent:    r.UserAgent(),
			})
		}
		writeAppErr(w, err)
		return
	}
	h.recordPlaybackLog(r, fid, "", "", route)
}

func (h *Handler) streamM3U8(w http.ResponseWriter, r *http.Request) {
	fid := chi.URLParam(r, "fid")
	token := r.URL.Query().Get("token")
	if !h.play.VerifyToken(r.Context(), fid, token) {
		writeJSONError(w, http.StatusUnauthorized, "invalid_stream_token", "播放凭证无效或已过期")
		return
	}
	res := r.URL.Query().Get("res")
	route, err := h.play.ServeM3U8ManifestWithRoute(w, r, fid, res)
	if err != nil {
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "ERROR",
				Stage:        "server_m3u8",
				IP:           r.RemoteAddr,
				FileID:       fid,
				Resolution:   res,
				Format:       "m3u8",
				ErrorMessage: err.Error(),
				UserAgent:    r.UserAgent(),
			})
		}
		writeAppErr(w, err)
		return
	}
	h.recordPlaybackLog(r, fid, "", "", route)
}

func (h *Handler) streamTS(w http.ResponseWriter, r *http.Request) {
	if err := h.play.ServeTSSegment(w, r); err != nil {
		if r.Context().Err() != nil {
			return
		}
		if h.logMgr != nil {
			h.logMgr.LogPlayerEvent(logger.PlayerLogEntry{
				Level:        "ERROR",
				Stage:        "server_ts",
				IP:           r.RemoteAddr,
				Format:       "ts",
				ErrorMessage: err.Error(),
				UserAgent:    r.UserAgent(),
			})
		}
		writeAppErr(w, err)
	}
}

func (h *Handler) streamSubtitle(w http.ResponseWriter, r *http.Request) {
	fid := chi.URLParam(r, "fid")
	token := r.URL.Query().Get("token")
	if !h.play.VerifyToken(r.Context(), fid, token) {
		writeJSONError(w, http.StatusUnauthorized, "invalid_stream_token", "字幕凭证无效或已过期")
		return
	}
	if err := h.play.ServeSubtitleFile(w, r, fid); err != nil {
		writeAppErr(w, err)
	}
}

func (h *Handler) switchShareFile(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req lifecycle.SwitchShareFileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	req.UserAgent = r.UserAgent()
	if req.ClientType == "" {
		req.ClientType = "web"
	}
	var uid int64
	if claims := GetClaims(r.Context()); claims != nil {
		uid = claims.UserID
	}
	res, err := h.lifecycle.SwitchShareFile(r.Context(), id, uid, GetVisitorID(r.Context()), req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if GetClaims(r.Context()) == nil {
		quark.CapPlayForMaxRes(res.Play, h.guestMaxRes(r.Context()))
	}
	if h.logMgr != nil {
		uName := "guest"
		if claims := GetClaims(r.Context()); claims != nil {
			uName = claims.Username
		}
		h.logMgr.LogAction("预览会话", uName, "按需切换剧集: "+req.FileName, "ip="+clientIPOf(r)+" session="+id+" fid="+res.Play.FileID)
	}
	if res != nil && res.Play != nil {
		uName := "guest"
		if claims := GetClaims(r.Context()); claims != nil {
			uName = claims.Username
		}
		h.rememberPlayMeta(res.Play.FileID, playAuditMeta{
			Title:      res.Session.FileName,
			FileName:   firstNonEmptyString(res.Play.FileName, req.FileName),
			ShareURL:   res.Session.ShareURL,
			SharePwdID: res.Session.SharePwdID,
			SourceType: "搜片预览",
			Username:   uName,
			ClientType: req.ClientType,
		})
		if isNativePlaybackClient(req.ClientType) && hasNativeDirectOriginal(res.Play) {
			h.recordPlaybackLog(r, res.Play.FileID, uName, req.ClientType, buildNativeStreamRoute(res.Play))
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) fetchShareSubtitle(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var body struct {
		ShareFID string `json:"share_fid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.ShareFID) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "字幕文件 ID 不能为空")
		return
	}
	var uid int64
	if claims := GetClaims(r.Context()); claims != nil {
		uid = claims.UserID
	}
	sub, err := h.lifecycle.FetchShareSubtitle(r.Context(), id, uid, GetVisitorID(r.Context()), body.ShareFID)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *Handler) collectShareDirect(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var req lifecycle.CollectShareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	res, err := h.lifecycle.CollectShareFiles(r.Context(), claims.UserID, req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("影库收藏", claims.Username, "子文件夹直存收藏: "+res.MediaItem.Title, "ip="+clientIPOf(r)+" episodes="+strconv.Itoa(res.MediaItem.EpisodeCount))
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) getLibrarySubtitles(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权查看他人影库条目")
		return
	}
	subs := h.lifecycle.ListDirSubtitles(r.Context(), item.QuarkDirFID)
	if subs == nil {
		subs = []lifecycle.CloudSubtitle{}
	}
	writeJSON(w, http.StatusOK, subs)
}

// ---- User-Isolated Library ----

func (h *Handler) listLibrary(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	mt := r.URL.Query().Get("type")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	items, err := h.db.ListMediaItems(r.Context(), claims.UserID, mt, q)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []database.MediaItem{}
	}
	h.scheduleLibraryPosterRepair(claims.UserID, items)
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) getLibraryItem(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权查看他人影库条目")
		return
	}
	h.scheduleLibraryPosterRepair(claims.UserID, []database.MediaItem{*item})
	if strings.TrimSpace(item.Overview) == "" {
		h.scheduleLibraryOverviewBackfill(*item)
	}
	writeJSON(w, http.StatusOK, item)
}


func (h *Handler) ensureLibrarySub(ctx context.Context, userID int64, item *database.MediaItem, enabled bool) (*database.TVSubscription, error) {
	sub, err := h.db.GetSubscriptionByMediaItem(ctx, userID, item.ID)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		sub = &database.TVSubscription{
			UserID:       userID,
			MediaItemID:  item.ID,
			TaskName:     item.Title,
			ShareURL:     item.ShareURL,
			SharePwd:     item.SharePwd,
			ShareSubPath: item.ShareSubPath,
			TargetDirFID: item.QuarkDirFID,
			Enabled:      enabled,
			LastStatus:   "已开启文件夹追更",
		}
	} else {
		sub.Enabled = enabled
		if sub.ShareURL == "" {
			sub.ShareURL = item.ShareURL
		}
		if sub.ShareSubPath == "" {
			sub.ShareSubPath = item.ShareSubPath
		}
	}
	if _, err := h.db.UpsertSubscription(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

func (h *Handler) toggleLibraryTrack(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权操作他人影库")
		return
	}
	if strings.TrimSpace(item.ShareURL) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "该条目缺少原分享链接，无法追更")
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sub, err := h.ensureLibrarySub(r.Context(), claims.UserID, item, body.Enabled)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracking_enabled": sub.Enabled, "subscription": sub})
}

func (h *Handler) checkLibraryUpdate(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权操作他人影库")
		return
	}
	if strings.TrimSpace(item.ShareURL) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "该条目缺少原分享链接，无法检查更新")
		return
	}
	sub, err := h.db.GetSubscriptionByMediaItem(r.Context(), claims.UserID, item.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if sub == nil {
		sub, err = h.ensureLibrarySub(r.Context(), claims.UserID, item, false)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	res, err := h.tracker.RunOne(r.Context(), sub.ID)
	if err != nil {
		h.handleTrackerRunError(w, sub, err)
		return
	}
	updatedItem, _ := h.db.GetMediaItem(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{
		"added_count": res.AddedCount,
		"added_files": res.AddedFiles,
		"item":        updatedItem,
	})
}

func (h *Handler) runAllSubscriptions(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	checked, added := h.tracker.RunAllEnabledForUser(r.Context(), claims.UserID)
	writeJSON(w, http.StatusOK, map[string]any{"checked": checked, "added_count": added})
}

func isTrackScheduleEnabledVal(v string) bool {
	s := strings.TrimSpace(v)
	return s != "0" && !strings.EqualFold(s, "false")
}

func isTrackAutoFindEnabledVal(v string) bool {
	s := strings.TrimSpace(v)
	return s != "0" && !strings.EqualFold(s, "false")
}

func (h *Handler) getTrackSchedule(w http.ResponseWriter, r *http.Request) {
	enRaw, _ := h.db.GetSetting(r.Context(), "track_schedule_enabled")
	autoRaw, _ := h.db.GetSetting(r.Context(), "track_auto_find_enabled")
	raw, _ := h.db.GetSetting(r.Context(), "track_schedules_json")
	var schedules []tracker.TrackSchedule
	_ = json.Unmarshal([]byte(raw), &schedules)
	if len(schedules) == 0 {
		schedules = []tracker.TrackSchedule{{Mode: "daily", Time: "03:00"}}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   isTrackScheduleEnabledVal(enRaw),
		"auto_find": isTrackAutoFindEnabledVal(autoRaw),
		"schedules": schedules,
	})
}

func (h *Handler) updateTrackSchedule(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if claims == nil || claims.Role != "admin" {
		h.logSecurityBlock(r, "schedule_forbidden", "拦截非管理员修改追更计划", "")
		writeJSONError(w, http.StatusForbidden, "forbidden", "仅管理员可修改全站定时追更计划")
		return
	}
	var body struct {
		Enabled   *bool                   `json:"enabled"`
		AutoFind  *bool                   `json:"auto_find"`
		Schedules []tracker.TrackSchedule `json:"schedules"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if body.Enabled != nil {
		val := "1"
		if !*body.Enabled {
			val = "0"
		}
		if err := h.db.SetSetting(r.Context(), "track_schedule_enabled", val); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if body.AutoFind != nil {
		val := "1"
		if !*body.AutoFind {
			val = "0"
		}
		if err := h.db.SetSetting(r.Context(), "track_auto_find_enabled", val); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	var clean []tracker.TrackSchedule
	if len(body.Schedules) > 0 || (body.Enabled == nil && body.AutoFind == nil) {
		for _, sc := range body.Schedules {
			t := strings.TrimSpace(sc.Time)
			if len(t) != 5 || t[2] != ':' {
				continue
			}
			mode := "daily"
			if sc.Mode == "weekly" {
				mode = "weekly"
			}
			clean = append(clean, tracker.TrackSchedule{Mode: mode, Days: sc.Days, Time: t})
		}
		if len(clean) == 0 {
			clean = []tracker.TrackSchedule{{Mode: "daily", Time: "03:00"}}
		}
		raw, _ := json.Marshal(clean)
		if err := h.db.SetSetting(r.Context(), "track_schedules_json", string(raw)); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	} else {
		raw, _ := h.db.GetSetting(r.Context(), "track_schedules_json")
		_ = json.Unmarshal([]byte(raw), &clean)
		if len(clean) == 0 {
			clean = []tracker.TrackSchedule{{Mode: "daily", Time: "03:00"}}
		}
	}
	enRaw, _ := h.db.GetSetting(r.Context(), "track_schedule_enabled")
	autoRaw, _ := h.db.GetSetting(r.Context(), "track_auto_find_enabled")
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   isTrackScheduleEnabledVal(enRaw),
		"auto_find": isTrackAutoFindEnabledVal(autoRaw),
		"schedules": clean,
	})
}

func (h *Handler) rescrapeLibraryItem(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权修改他人影库条目")
		return
	}
	var body struct {
		Source    string `json:"source"`
		SourceID  string `json:"source_id"`
		Title     string `json:"title"`
		TMDBID    int    `json:"tmdb_id"`
		DoubanID  string `json:"douban_id"`
		PosterURL string `json:"poster_url"`
		Year      string `json:"year"`
		MediaType string `json:"media_type"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeJSONError(w, 400, "validation", "请求格式无效")
		return
	}
	mt := body.MediaType
	if mt != "movie" && mt != "tv" {
		mt = item.MediaType
	}
	hint := strings.TrimSpace(body.Title)
	if hint == "" {
		hint = item.Title
	}
	defer h.scraper.HoldPosters()()
	var meta *scraper.ScrapedMetadata
	if body.Source != "" || body.SourceID != "" {
		if body.TMDBID != 0 || body.DoubanID != "" {
			writeJSONError(w, 400, "validation", "请只指定一个刮削来源")
			return
		}
		meta, err = h.scraper.ResolveSelection(r.Context(), claims.UserID, body.Source, body.SourceID, mt)
		if err != nil {
			writeScraperError(w, err)
			return
		}
	} else if strings.TrimSpace(body.DoubanID) != "" {
		meta = h.scraper.ScrapeByDoubanID(r.Context(), strings.TrimSpace(body.DoubanID), mt, hint, body.Year, body.PosterURL)
	} else {
		meta, err = h.scraper.Scrape(r.Context(), hint, nil, mt, body.TMDBID)
		if err != nil {
			writeAppErr(w, err)
			return
		}
	}
	if meta.SourceID == "" {
		writeScraperError(w, scraper.ErrUnavailable)
		return
	}
	meta.Apply(item)
	updated, err := h.db.UpdateMediaMetadata(r.Context(), item)
	if err != nil {
		writeJSONError(w, 500, "internal", "元数据保存失败")
		return
	}
	if !updated {
		writeJSONError(w, 409, "conflict", "条目已更新，请刷新后重试")
		return
	}
	_ = h.db.SyncMediaPosterAndTitleToHistory(r.Context(), claims.UserID, item.ID, item.Title, item.PosterPath, true)
	if item.MediaType == "tv" {
		if target, merr := h.db.FindMetadataMergeTargetTV(r.Context(), item); merr == nil && target != nil {
			mergedItem, merr2 := h.db.MergeMetadataTV(r.Context(), item, target)
			if merr2 == database.ErrMetadataConflict {
				writeJSONError(w, 409, "conflict", merr2.Error())
				return
			}
			if merr2 != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", merr2.Error())
				return
			}
			_ = h.db.SyncMediaPosterAndTitleToHistory(r.Context(), claims.UserID, mergedItem.ID, mergedItem.Title, mergedItem.PosterPath, true)
			writeJSON(w, http.StatusOK, struct {
				*database.MediaItem
				Merged bool `json:"merged"`
			}{
				MediaItem: mergedItem,
				Merged:    true,
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) splitLibrarySeason(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权操作他人影库条目")
		return
	}
	var body struct {
		SeasonNum int    `json:"season_num"`
		Title     string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SeasonNum <= 0 {
		writeJSONError(w, http.StatusBadRequest, "validation", "请提供有效的季号 (season_num)")
		return
	}
	newItem, err := h.db.SplitSeasonToNewMediaItem(r.Context(), item.ID, body.SeasonNum, body.Title)
	if err != nil {
		if errors.Is(err, database.ErrSplitValidation) {
			writeJSONError(w, http.StatusBadRequest, "validation", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if newItem == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	scrapeTitle := strings.TrimSpace(body.Title)
	if scrapeTitle == "" {
		scrapeTitle = newItem.Title
	}
	if h.scraper != nil && scrapeTitle != "" {
		defer h.scraper.HoldPosters()()
		if meta, serr := h.scraper.Scrape(r.Context(), scrapeTitle, nil, "tv", 0); serr == nil && meta != nil && meta.SourceID != "" {
			meta.Apply(newItem)
			_ = h.db.UpdateMediaItem(r.Context(), newItem)
		}
	}
	if fresh, ferr := h.db.GetMediaItem(r.Context(), newItem.ID); ferr == nil && fresh != nil {
		newItem = fresh
	}
	writeJSON(w, http.StatusOK, newItem)
}

func (h *Handler) deleteLibraryItem(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权删除他人影库条目")
		return
	}
	_ = h.db.DeleteSubscriptionByMediaItem(r.Context(), claims.UserID, id)
	deleteQuark := r.URL.Query().Get("delete_cloud") != "0"
	if deleteQuark {
		seen := make(map[string]struct{})
		var candidates []string
		addFID := func(fid string) {
			fid = strings.TrimSpace(fid)
			if fid == "" || fid == "0" {
				return
			}
			if _, ok := seen[fid]; ok {
				return
			}
			seen[fid] = struct{}{}
			candidates = append(candidates, fid)
		}
		for _, ep := range item.Episodes {
			addFID(ep.ParentDirFID)
		}
		addFID(item.QuarkDirFID)

		var toDelete []string
		for _, fid := range candidates {
			stillUsed, refErr := h.db.HasOtherMediaItemByQuarkDir(r.Context(), fid, id)
			if refErr == nil && !stillUsed {
				toDelete = append(toDelete, fid)
			}
		}
		if len(toDelete) > 0 && h.quark != nil {
			go func(fids []string) {
				bg, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				for _, fid := range fids {
					_ = h.quark.PermanentDelete(bg, []string{fid})
				}
			}(toDelete)
		}
	}
	if err := h.db.DeleteMediaItem(r.Context(), id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) servePoster(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(chi.URLParam(r, "filename"))
	if name == "" || name == "." || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(h.dataDir, "posters", name)
	if !httpx.IsValidImageFile(p) {
		if _, err := os.Stat(p); err == nil {
			_ = os.Remove(p)
		}
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=604800")
	if f, err := os.Open(p); err == nil {
		var buf [512]byte
		n, _ := f.Read(buf[:])
		f.Close()
		if mime := httpx.DetectImageContentType(buf[:n]); mime != "" {
			w.Header().Set("Content-Type", mime)
		}
	}
	http.ServeFile(w, r, p)
}

func (h *Handler) searchTMDB(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	mt := strings.TrimSpace(r.URL.Query().Get("type"))
	if q == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "请输入搜索关键词")
		return
	}
	hits, err := h.scraper.SearchTMDB(r.Context(), q, mt)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "tmdb_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, hits)
}

// ---- User-Isolated Subscriptions ----

func (h *Handler) listSubscriptions(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	subs, err := h.db.ListSubscriptionsByUser(r.Context(), claims.UserID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if subs == nil {
		subs = []database.TVSubscription{}
	}
	writeJSON(w, http.StatusOK, subs)
}

func (h *Handler) upsertSubscription(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var sub database.TVSubscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if strings.TrimSpace(sub.TaskName) == "" || strings.TrimSpace(sub.ShareURL) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "剧名与分享链接不能为空")
		return
	}
	sub.UserID = claims.UserID
	if sub.TargetPath == "" {
		sub.TargetPath = "/MoonCast_Library/u_" + strconv.FormatInt(claims.UserID, 10) + "/TV/" + strings.TrimSpace(sub.TaskName)
	}
	if _, err := h.db.UpsertSubscription(r.Context(), &sub); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *Handler) patchSubscription(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	sub, err := h.db.GetSubscription(r.Context(), id)
	if err != nil || sub == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "追更任务不存在")
		return
	}
	if sub.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权修改他人追更任务")
		return
	}
	var patch struct {
		Enabled      *bool   `json:"enabled"`
		TaskName     *string `json:"task_name"`
		ShareURL     *string `json:"share_url"`
		SharePwd     *string `json:"share_pwd"`
		ShareSubPath *string `json:"share_sub_path"`
		TargetPath   *string `json:"target_path"`
		IncludeRegex *string `json:"include_regex"`
		EndDate      *string `json:"end_date"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	shareURLChanged := false
	if patch.Enabled != nil {
		sub.Enabled = *patch.Enabled
	}
	if patch.TaskName != nil {
		sub.TaskName = *patch.TaskName
	}
	if patch.ShareURL != nil {
		trimmed := strings.TrimSpace(*patch.ShareURL)
		if trimmed != sub.ShareURL {
			shareURLChanged = true
		}
		sub.ShareURL = trimmed
	}
	if patch.SharePwd != nil {
		sub.SharePwd = strings.TrimSpace(*patch.SharePwd)
	}
	if patch.ShareSubPath != nil {
		sub.ShareSubPath = strings.TrimSpace(*patch.ShareSubPath)
	}
	if patch.TargetPath != nil {
		sub.TargetPath = *patch.TargetPath
	}
	if patch.IncludeRegex != nil {
		sub.IncludeRegex = *patch.IncludeRegex
	}
	if patch.EndDate != nil {
		sub.EndDate = *patch.EndDate
	}
	if _, err := h.db.UpsertSubscription(r.Context(), sub); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if shareURLChanged && sub.MediaItemID > 0 {
		_ = h.db.UpdateMediaItemShare(r.Context(), sub.MediaItemID, sub.ShareURL, sub.SharePwd)
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *Handler) deleteSubscription(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	sub, err := h.db.GetSubscription(r.Context(), id)
	if err != nil || sub == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "追更任务不存在")
		return
	}
	if sub.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权删除他人追更任务")
		return
	}
	if err := h.db.DeleteSubscription(r.Context(), id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) runSubscription(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	sub, err := h.db.GetSubscription(r.Context(), id)
	if err != nil || sub == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "追更任务不存在")
		return
	}
	if sub.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权执行他人追更任务")
		return
	}
	res, err := h.tracker.RunOne(r.Context(), id)
	if err != nil {
		h.handleTrackerRunError(w, sub, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type replaceSourceReq struct {
	ShareURL       string `json:"share_url"`
	SharePwd       string `json:"share_pwd"`
	ShareSubPath   string `json:"share_sub_path"`
	EnableTracking *bool  `json:"enable_tracking"`
	RunNow         *bool  `json:"run_now"`
}

func (h *Handler) handleTrackerRunError(w http.ResponseWriter, sub *database.TVSubscription, err error) {
	if tracker.IsDeadShareError(err) {
		if h.pansou != nil && sub != nil {
			h.pansou.MarkLinkInvalid(sub.ShareURL, sub.SharePwd, err.Error())
		}
		writeJSONError(w, http.StatusGone, "share_invalid", "原夸克分享链接已失效，请点击「换源续追」绑定新源")
		return
	}
	writeAppErr(w, err)
}

func parseReplaceSourceRequest(w http.ResponseWriter, r *http.Request) (int64, replaceSourceReq, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return 0, replaceSourceReq{}, false
	}
	var body replaceSourceReq
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return 0, replaceSourceReq{}, false
	}
	if strings.TrimSpace(body.ShareURL) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "新分享链接不能为空")
		return 0, replaceSourceReq{}, false
	}
	return id, body, true
}

func (h *Handler) replaceSubscriptionSource(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, body, ok := parseReplaceSourceRequest(w, r)
	if !ok {
		return
	}
	sub, err := h.db.GetSubscription(r.Context(), id)
	if err != nil || sub == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "追更任务不存在")
		return
	}
	if sub.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权修改他人追更任务")
		return
	}
	h.applyReplaceSource(w, r, sub, body)
}

func (h *Handler) replaceLibrarySource(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, body, ok := parseReplaceSourceRequest(w, r)
	if !ok {
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), id)
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "影视条目不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "无权操作他人影库")
		return
	}
	enableTracking := true
	if body.EnableTracking != nil {
		enableTracking = *body.EnableTracking
	}
	sub, err := h.db.GetSubscriptionByMediaItem(r.Context(), claims.UserID, item.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if sub == nil {
		sub, err = h.ensureLibrarySub(r.Context(), claims.UserID, item, enableTracking)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	h.applyReplaceSource(w, r, sub, body)
}

func (h *Handler) applyReplaceSource(w http.ResponseWriter, r *http.Request, sub *database.TVSubscription, body replaceSourceReq) {
	enableTracking := true
	if body.EnableTracking != nil {
		enableTracking = *body.EnableTracking
	}
	runNow := true
	if body.RunNow != nil {
		runNow = *body.RunNow
	}

	newURL := strings.TrimSpace(body.ShareURL)
	newPwd := strings.TrimSpace(body.SharePwd)
	newSubPath := strings.TrimSpace(body.ShareSubPath)

	updatedSub := sub
	addedCount := 0
	addedFiles := []string{}
	if runNow {
		res, runErr := h.tracker.ReplaceSourceFull(r.Context(), sub, newURL, newPwd, newSubPath, enableTracking)
		if runErr != nil {
			h.handleTrackerRunError(w, sub, runErr)
			return
		}
		if res != nil {
			if res.Subscription != nil {
				updatedSub = res.Subscription
			}
			addedCount = res.AddedCount
			if res.AddedFiles != nil {
				addedFiles = res.AddedFiles
			}
		}
	} else {
		sub.ShareURL = newURL
		sub.SharePwd = newPwd
		sub.ShareSubPath = newSubPath
		sub.Enabled = enableTracking
		sub.LastStatus = "已更换新源，等待巡检"
		if _, err := h.db.UpsertSubscription(r.Context(), sub); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if sub.MediaItemID > 0 {
			if err := h.db.UpdateMediaItemShare(r.Context(), sub.MediaItemID, sub.ShareURL, sub.SharePwd); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		}
	}

	var updatedItem *database.MediaItem
	if updatedSub != nil && updatedSub.MediaItemID > 0 {
		updatedItem, _ = h.db.GetMediaItem(r.Context(), updatedSub.MediaItemID)
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("影库收藏", actorOf(r), "换源转存: "+sub.TaskName, "ip="+clientIPOf(r)+" share="+formatShareShort(newURL, ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"subscription": updatedSub,
		"added_count":  addedCount,
		"added_files":  addedFiles,
		"item":         updatedItem,
		"full_replace": runNow,
	})
}

// ---- Watch History & Skip Marks (User-Isolated) ----

func (h *Handler) listHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	if mk := strings.TrimSpace(r.URL.Query().Get("media_key")); mk != "" {
		item, err := h.db.GetWatchHistory(r.Context(), claims.UserID, mk)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if item != nil {
			h.scheduleHistoryPosterRepair(claims.UserID, []database.WatchHistoryItem{*item})
		}
		writeJSON(w, http.StatusOK, item)
		return
	}
	items, err := h.db.ListWatchHistory(r.Context(), claims.UserID, 50)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []database.WatchHistoryItem{}
	}
	h.scheduleHistoryPosterRepair(claims.UserID, items)
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) upsertHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body database.WatchHistoryItem
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if strings.TrimSpace(body.MediaKey) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "media_key 不能为空")
		return
	}
	body.UserID = claims.UserID
	if strings.TrimSpace(body.ShareURL) == "" {
		if inferred := extractShareURLFromMediaKey(body.MediaKey); inferred != "" {
			body.ShareURL = inferred
		}
	}
	if strings.TrimSpace(body.ShareURL) != "" && (strings.TrimSpace(body.SharePwd) == "" || strings.TrimSpace(body.ShareFID) == "") {
		if prev, perr := h.db.FindLatestPreviewByShareURL(r.Context(), claims.UserID, body.ShareURL); perr == nil && prev != nil {
			if strings.TrimSpace(body.SharePwd) == "" && strings.TrimSpace(prev.SharePwd) != "" {
				body.SharePwd = prev.SharePwd
			}
			if strings.TrimSpace(body.ShareFID) == "" && strings.TrimSpace(body.QuarkFID) != "" {
				for sfid, saved := range prev.ShareFIDMap {
					if saved.FID == body.QuarkFID && strings.TrimSpace(sfid) != "" {
						body.ShareFID = sfid
						break
					}
				}
			}
		}
	}
	if err := h.db.UpsertWatchHistory(r.Context(), &body); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if h.isLocalPosterMissing(body.PosterPath) && strings.TrimSpace(body.Title) != "" && h.scraper != nil {
		mediaKey := strings.TrimSpace(body.MediaKey)
		title := strings.TrimSpace(body.Title)
		oldPoster := strings.TrimSpace(body.PosterPath)
		uid := claims.UserID
		dedupKey := fmt.Sprintf("hist:%d:%s", uid, mediaKey)
		if _, loaded := h.posterBackfillInflight.LoadOrStore(dedupKey, struct{}{}); !loaded {
			go func() {
				defer h.posterBackfillInflight.Delete(dedupKey)
				bgCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				if poster := h.scraper.QuickPosterByKeyword(bgCtx, uid, title); poster != "" {
					_ = h.db.RepairWatchHistoryPoster(bgCtx, uid, mediaKey, oldPoster, poster)
				}
			}()
		}
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Handler) backfillHistoryPosters(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	items, err := h.db.ListWatchHistory(r.Context(), claims.UserID, 50)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	updated := 0
	if h.scraper != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		processed := 0
		for _, item := range items {
			if ctx.Err() != nil || processed >= 15 {
				break
			}
			if !h.isLocalPosterMissing(item.PosterPath) || strings.TrimSpace(item.Title) == "" {
				continue
			}
			processed++
			if poster := h.scraper.QuickPosterByKeyword(ctx, claims.UserID, item.Title); poster != "" {
				if uerr := h.db.UpdateWatchHistoryPosterByID(ctx, claims.UserID, item.ID, poster); uerr == nil {
					updated++
				}
			}
		}
	}
	refreshed, err := h.db.ListWatchHistory(r.Context(), claims.UserID, 50)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if refreshed == nil {
		refreshed = []database.WatchHistoryItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": updated,
		"items":   refreshed,
	})
}


func extractEpisodeNum(name string) int {
	if _, ep := scraper.ParseEpisodeNumbers(name); ep > 0 {
		return ep
	}
	return extractEpisodeNumber(name)
}

func (h *Handler) resumeHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body struct {
		HistoryID  int64  `json:"history_id"`
		MediaKey   string `json:"media_key"`
		ClientType string `json:"client_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	clientType := strings.TrimSpace(body.ClientType)
	if clientType == "" {
		clientType = "web"
	}
	var item *database.WatchHistoryItem
	var err error
	if body.HistoryID > 0 {
		item, err = h.db.GetWatchHistoryByID(r.Context(), claims.UserID, body.HistoryID)
	} else if strings.TrimSpace(body.MediaKey) != "" {
		item, err = h.db.GetWatchHistory(r.Context(), claims.UserID, strings.TrimSpace(body.MediaKey))
	}
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "未找到观影历史记录")
		return
	}

	// 1. 优先尝试直接用记录里的 quark_fid 播放（影库文件或未过期临时缓存）
	if item.QuarkFID != "" {
		if playResp, perr := h.play.ResolvePlay(r.Context(), item.QuarkFID, clientType, r.UserAgent()); perr == nil {
			var subs []lifecycle.CloudSubtitle
			var matchedSession *database.PreviewSession
			var libID int64
			if strings.HasPrefix(item.MediaKey, "lib:") {
				libID, _ = strconv.ParseInt(strings.TrimPrefix(item.MediaKey, "lib:"), 10, 64)
			} else if strings.HasPrefix(item.MediaKey, "library:") {
				libID, _ = strconv.ParseInt(strings.TrimPrefix(item.MediaKey, "library:"), 10, 64)
			}
			if libID > 0 {
				if mi, merr := h.db.GetMediaItem(r.Context(), libID); merr == nil && mi != nil && mi.UserID == claims.UserID {
					subs = h.lifecycle.ListDirSubtitles(r.Context(), mi.QuarkDirFID)
				}
			} else if previews, perr2 := h.db.ListCachedOrActivePreviews(r.Context()); perr2 == nil {
				for _, sess := range previews {
					if sess.UserID > 0 && sess.UserID != claims.UserID {
						continue
					}
					matched := sess.PrimaryFID == item.QuarkFID
					if !matched {
						for _, f := range sess.Files {
							if f.FID == item.QuarkFID {
								matched = true
								break
							}
						}
					}
					if matched {
						sessCopy := sess
						matchedSession = &sessCopy
						if sess.QuarkTmpDirFID != "" {
							subs = h.lifecycle.ListDirSubtitles(r.Context(), sess.QuarkTmpDirFID)
						}
						if len(subs) == 0 && len(sess.Files) > 0 {
							subs = h.lifecycle.BuildCloudSubtitles(r.Context(), sess.Files)
						}
						break
					}
				}
			}
			if subs == nil {
				subs = []lifecycle.CloudSubtitle{}
			}
			resp := map[string]any{
				"mode":      "direct",
				"history":   item,
				"play":      playResp,
				"subtitles": subs,
			}
			if matchedSession != nil {
				_ = h.db.ReactivatePreviewSession(r.Context(), matchedSession.ID)
				matchedSession.Status = "active"
				matchedSession.LastHeartbeat = time.Now().Unix()
				resp["session"] = matchedSession
			}
			if libID > 0 {
				resp["library_item_id"] = libID
			}
			h.rememberPlayMeta(item.QuarkFID, playAuditMeta{
				Title:      item.Title,
				FileName:   firstNonEmptyString(playResp.FileName, item.EpisodeName),
				ShareURL:   item.ShareURL,
				SourceType: "继续观看",
				Username:   claims.Username,
				ClientType: clientType,
			})
			if isNativePlaybackClient(clientType) && hasNativeDirectOriginal(playResp) {
				h.recordPlaybackLog(r, item.QuarkFID, claims.Username, clientType, buildNativeStreamRoute(playResp))
			}
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}

	// 2. 缓存已被清理：自动补全原分享映射（支持从 media_key=share:... 及历史 preview_sessions 回溯）并无感重新转存
	shareURL := strings.TrimSpace(item.ShareURL)
	sharePwd := strings.TrimSpace(item.SharePwd)
	shareFID := strings.TrimSpace(item.ShareFID)
	if shareURL == "" {
		shareURL = extractShareURLFromMediaKey(item.MediaKey)
	}
	if shareURL != "" && (sharePwd == "" || shareFID == "") {
		if prev, perr2 := h.db.FindLatestPreviewByShareURL(r.Context(), claims.UserID, shareURL); perr2 == nil && prev != nil {
			if sharePwd == "" && strings.TrimSpace(prev.SharePwd) != "" {
				sharePwd = strings.TrimSpace(prev.SharePwd)
			}
			if shareFID == "" && strings.TrimSpace(item.QuarkFID) != "" {
				for sfid, saved := range prev.ShareFIDMap {
					if saved.FID == item.QuarkFID && strings.TrimSpace(sfid) != "" {
						shareFID = strings.TrimSpace(sfid)
						break
					}
				}
			}
		}
	}
	if shareURL != "" {
		if shareFID == "" && strings.TrimSpace(item.EpisodeName) != "" {
			if insp, ierr := h.lifecycle.InspectShare(r.Context(), shareURL, sharePwd); ierr == nil && insp != nil {
				if matchedFID := matchShareFileByEpisodeName(insp.Files, item.EpisodeName); matchedFID != "" {
					shareFID = matchedFID
				}
			} else if ierr != nil && isDeadQuarkShareError(ierr) {
				h.pansou.MarkLinkInvalid(shareURL, sharePwd, ierr.Error())
				writeRawJSON(w, http.StatusGone, map[string]any{
					"code":    410,
					"error":   "share_invalid_need_switch",
					"message": "原资源缓存已清理且分享链接已失效，已为您准备智能换源推荐",
					"history": item,
				})
				return
			}
		}
		var fileIDs []string
		if shareFID != "" {
			fileIDs = []string{shareFID}
		}
		prep, perr := h.lifecycle.PreparePreview(r.Context(), lifecycle.PrepareRequest{
			ShareURL:   shareURL,
			SharePwd:   sharePwd,
			FileIDs:    fileIDs,
			TitleHint:  item.Title,
			ClientType: clientType,
			UserAgent:  r.UserAgent(),
			UserID:     claims.UserID,
			VisitorID:  GetVisitorID(r.Context()),
		})
		if perr == nil {
			item.QuarkFID = prep.Play.FileID
			item.ShareURL = shareURL
			if sharePwd != "" {
				item.SharePwd = sharePwd
			}
			if shareFID != "" {
				item.ShareFID = shareFID
			}
			_ = h.db.UpsertWatchHistory(r.Context(), item)
			writeJSON(w, http.StatusOK, map[string]any{
				"mode":      "rebuilt",
				"history":   item,
				"session":   prep.Session,
				"play":      prep.Play,
				"subtitles": prep.Subtitles,
			})
			return
		}
		if isDeadQuarkShareError(perr) {
			h.pansou.MarkLinkInvalid(shareURL, sharePwd, perr.Error())
		} else {
			writeJSONError(w, http.StatusBadGateway, "upstream_transient", fmt.Sprintf("原分享重建临时失败，请稍后重试：%v", perr))
			return
		}
	}

	// 3. 原文件及原分享均失效 → 返回 share_invalid_need_switch 触发前端智能换源推荐
	writeRawJSON(w, http.StatusGone, map[string]any{
		"code":    410,
		"error":   "share_invalid_need_switch",
		"message": "原资源缓存已清理且分享链接已失效，已为您准备智能换源推荐",
		"history": item,
	})
}

func (h *Handler) recommendSources(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title       string `json:"title"`
		EpisodeName string `json:"episode_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Title) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "片名不能为空")
		return
	}
	// Clean year/brackets for broader recall
	queryTitle := strings.TrimSpace(body.Title)
	if idx := strings.Index(queryTitle, " ("); idx > 0 {
		queryTitle = strings.TrimSpace(queryTitle[:idx])
	}
	res, err := h.pansou.SearchQuark(r.Context(), queryTitle, false, true)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	targetEp := extractEpisodeNum(body.EpisodeName)
	maxItems := 8
	if len(res.Items) < maxItems {
		maxItems = len(res.Items)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"query":          queryTitle,
		"target_episode": targetEp,
		"items":          res.Items[:maxItems],
	})
}

func (h *Handler) switchSourceAndPlay(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body struct {
		ShareURL    string  `json:"share_url"`
		SharePwd    string  `json:"share_pwd"`
		Title       string  `json:"title"`
		EpisodeName string  `json:"episode_name"`
		PositionSec float64 `json:"position_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.ShareURL) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "分享链接不能为空")
		return
	}
	insp, err := h.lifecycle.InspectShare(r.Context(), body.ShareURL, body.SharePwd)
	if err != nil {
		if isDeadQuarkShareError(err) {
			h.pansou.MarkLinkInvalid(body.ShareURL, body.SharePwd, err.Error())
			writeJSONError(w, http.StatusGone, "share_invalid", "该候选分享链接也已失效，请换一条尝试")
			return
		}
		writeAppErr(w, err)
		return
	}
	targetEp := extractEpisodeNum(body.EpisodeName)
	var chosenFID, chosenName string
	for _, f := range insp.Files {
		if !f.IsVideo {
			continue
		}
		if chosenFID == "" {
			chosenFID = f.FID
			chosenName = f.FileName
		}
		if targetEp > 0 && extractEpisodeNum(f.FileName) == targetEp {
			chosenFID = f.FID
			chosenName = f.FileName
			break
		}
	}
	if chosenFID == "" {
		writeJSONError(w, http.StatusNotFound, "not_found", "该分享链接中未找到可播放视频")
		return
	}
	prep, err := h.lifecycle.PreparePreview(r.Context(), lifecycle.PrepareRequest{
		ShareURL:   body.ShareURL,
		SharePwd:   body.SharePwd,
		FileIDs:    []string{chosenFID},
		TitleHint:  body.Title,
		ClientType: "web",
		UserAgent:  r.UserAgent(),
		UserID:     claims.UserID,
		VisitorID:  GetVisitorID(r.Context()),
	})
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("预览会话", claims.Username, "智能换源转存续播: "+body.Title, "ip="+clientIPOf(r)+" share="+formatShareShort(body.ShareURL, ""))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session":          prep.Session,
		"play":             prep.Play,
		"subtitles":        prep.Subtitles,
		"matched_fid":      chosenFID,
		"matched_name":     chosenName,
		"matched_episode":  targetEp,
		"resume_sec":       body.PositionSec,
		"share_files":      insp.Files,
	})
}

func (h *Handler) deleteHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效 ID")
		return
	}
	if err := h.db.DeleteWatchHistory(r.Context(), claims.UserID, id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) listSearchHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	items, err := h.db.ListSearchHistory(r.Context(), claims.UserID, 20)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) upsertSearchHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body struct {
		Keyword string `json:"keyword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	kw := strings.TrimSpace(body.Keyword)
	if kw == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "keyword 不能为空")
		return
	}
	if err := h.db.UpsertSearchHistory(r.Context(), claims.UserID, kw); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items, err := h.db.ListSearchHistory(r.Context(), claims.UserID, 20)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) deleteSearchHistory(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	kw := strings.TrimSpace(r.URL.Query().Get("keyword"))
	if err := h.db.DeleteSearchHistory(r.Context(), claims.UserID, kw); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	items, err := h.db.ListSearchHistory(r.Context(), claims.UserID, 20)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) getSkipMarks(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	mk := strings.TrimSpace(r.URL.Query().Get("media_key"))
	if mk == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "media_key 不能为空")
		return
	}
	m, err := h.db.GetSkipMarks(r.Context(), claims.UserID, mk)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) upsertSkipMarks(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body database.SkipMark
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if strings.TrimSpace(body.MediaKey) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "media_key 不能为空")
		return
	}
	body.UserID = claims.UserID
	if err := h.db.UpsertSkipMarks(r.Context(), &body); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Handler) getSubtitleBinding(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	mk := strings.TrimSpace(r.URL.Query().Get("media_key"))
	if mk == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "media_key 不能为空")
		return
	}
	vfid := strings.TrimSpace(r.URL.Query().Get("video_fid"))
	b, err := h.db.GetSubtitleBinding(r.Context(), claims.UserID, mk, vfid)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if b == nil {
		b = &database.SubtitleBinding{
			UserID:   claims.UserID,
			MediaKey: mk,
			VideoFID: vfid,
			Source:   "quark",
		}
	}
	writeJSON(w, http.StatusOK, b)
}

func (h *Handler) upsertSubtitleBinding(w http.ResponseWriter, r *http.Request) {
	claims := GetClaims(r.Context())
	var body database.SubtitleBinding
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if strings.TrimSpace(body.MediaKey) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "media_key 不能为空")
		return
	}
	body.UserID = claims.UserID
	if err := h.db.UpsertSubtitleBinding(r.Context(), &body); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, body)
}

// ---- Online Subtitles & Cache Recommendations ----

func (h *Handler) searchOnlineSubtitles(w http.ResponseWriter, r *http.Request) {
	if GetClaims(r.Context()) == nil && !h.isGuestSearchEnabled(r.Context()) {
		writeJSONError(w, http.StatusForbidden, "guest_search_disabled", "管理员已关闭游客搜索功能，请登录后使用")
		return
	}
	if h.subtitle == nil {
		writeJSON(w, http.StatusOK, map[string]any{"query": "", "items": []subtitle.Candidate{}})
		return
	}
	q := r.URL.Query()
	query, items, err := h.subtitle.Search(r.Context(), subtitle.SearchRequest{
		KW:       q.Get("kw"),
		Filename: q.Get("filename"),
		Title:    q.Get("title"),
		Year:     q.Get("year"),
		SeasonEp: q.Get("season_ep"),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "subtitle_search_failed", "搜索在线字幕失败: "+err.Error())
		return
	}
	if items == nil {
		items = []subtitle.Candidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"query": query,
		"items": items,
	})
}

func (h *Handler) adoptOnlineSubtitle(w http.ResponseWriter, r *http.Request) {
	if GetClaims(r.Context()) == nil && !h.isGuestSearchEnabled(r.Context()) {
		writeJSONError(w, http.StatusForbidden, "guest_search_disabled", "管理员已关闭游客搜索功能，请登录后使用")
		return
	}
	if h.subtitle == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "在线字幕服务未初始化")
		return
	}
	var req subtitle.AdoptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.URL) == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "字幕地址不能为空")
		return
	}
	res, err := h.subtitle.AdoptOnlineSubtitle(r.Context(), req)
	if err != nil {
		if errors.Is(err, subtitle.ErrInvalidSubtitleURL) {
			writeJSONError(w, http.StatusBadRequest, "invalid_url", err.Error())
			return
		}
		if errors.Is(err, subtitle.ErrSubtitleFetch) {
			writeJSONError(w, http.StatusBadGateway, "fetch_failed", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) listCachedSubtitles(w http.ResponseWriter, r *http.Request) {
	if h.subtitle == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []subtitle.CachedRecommendation{}})
		return
	}
	q := r.URL.Query()
	items, err := h.subtitle.FindCachedRecommendations(r.Context(), q.Get("title"), q.Get("filename"))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []subtitle.CachedRecommendation{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
	})
}

func (h *Handler) getCachedSubtitleContent(w http.ResponseWriter, r *http.Request) {
	if h.subtitle == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "在线字幕缓存不存在")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(chi.URLParam(r, "id")), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效的字幕缓存 ID")
		return
	}
	res, err := h.subtitle.ReadCachedContent(r.Context(), id)
	if err != nil {
		if errors.Is(err, subtitle.ErrSubtitleNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) updateCachedSubtitleOffset(w http.ResponseWriter, r *http.Request) {
	if h.subtitle == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "在线字幕缓存不存在")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(chi.URLParam(r, "id")), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "validation", "无效的字幕缓存 ID")
		return
	}
	var body struct {
		OffsetSec float64 `json:"offset_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	clamped := subtitle.ClampOffset(body.OffsetSec)
	if err := h.subtitle.UpdateOffset(r.Context(), id, clamped); err != nil {
		if errors.Is(err, subtitle.ErrSubtitleNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"offset_sec": clamped,
	})
}

// ---- Admin Settings ----



func (h *Handler) probeUpdateNodes(w http.ResponseWriter, r *http.Request) {
	nodes := updater.ProbeNodes(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (h *Handler) checkSystemUpdate(w http.ResponseWriter, r *http.Request) {
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	res, err := updater.CheckUpdate(r.Context(), node)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "update_check_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) currentSystemUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, updater.Current())
}
func (h *Handler) applySystemUpdate(w http.ResponseWriter, r *http.Request) {
	var body updater.Request
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		writeJSONError(w, 400, "invalid_request", "请刷新页面重新检查")
		return
	}
	job, done, err := updater.Start(body)
	legacy := strings.HasSuffix(r.URL.Path, "/apply")
	if err != nil {
		if legacy {
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error(), "logs": []string{}, "target_version": body.Target})
			return
		}
		writeJSONError(w, 409, "update_conflict", err.Error())
		return
	}
	if !legacy {
		writeJSON(w, 202, job)
		return
	}
	select {
	case <-r.Context().Done():
		return
	case <-done:
	}
	result := updater.Current()
	writeJSON(w, 200, map[string]any{"ok": result.ID == job.ID && result.Stage == "restarting", "logs": result.Logs, "target_version": job.Target, "error": result.Reason})
}

func (h *Handler) testTMDB(w http.ResponseWriter, r *http.Request) {
	ms, msg, err := h.scraper.TestTMDB(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "tmdb_unreachable", "刮削源连通失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "elapsed_ms": ms, "message": msg})
}

func (h *Handler) getFnosOAuthURL(w http.ResponseWriter, r *http.Request) {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	info := h.scraper.FnosOAuthURL(r.Context(), scheme, r.Host)
	writeJSON(w, http.StatusOK, info)
}

func (h *Handler) syncFnosCookie(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cookie string `json:"cookie"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	rawCookie := strings.TrimSpace(body.Cookie)
	if rawCookie == "" {
		if ck, err := r.Cookie("Trim-MC-token"); err == nil {
			rawCookie = strings.TrimSpace(ck.Value)
		}
	}
	if rawCookie == "" {
		writeJSONError(w, http.StatusBadRequest, "cookie_missing", "未检测到浏览器中的 Trim-MC-token，请确认已完成飞牛授权且与月映同 IP/域名访问，或手动粘贴 Cookie")
		return
	}
	tok, err := h.scraper.ValidateFnosCookie(r.Context(), rawCookie)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "cookie_invalid", "飞牛 Cookie 验证失败: "+err.Error())
		return
	}
	if err := h.db.SetSetting(r.Context(), "fnos_cookie", tok); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	h.scraper.InvalidateCaches()
	sources := h.scraper.CheckSources(r.Context(), true)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"fnos_cookie_preview": fnos.MaskCookie(tok),
		"sources":             sources,
	})
}

func (h *Handler) testProxy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProxyURL string `json:"proxy_url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	proxyRaw := strings.TrimSpace(body.ProxyURL)
	if proxyRaw == "" {
		all, _ := h.db.GetAllSettings(r.Context())
		proxyRaw = strings.TrimSpace(all["pansou_proxy"])
	}
	if proxyRaw == "" {
		writeJSONError(w, http.StatusBadRequest, "proxy_empty", "请先填写代理地址")
		return
	}
	resolvedProxy := netutil.ResolveDockerProxyURL(proxyRaw)
	u, err := url.Parse(resolvedProxy)
	if err != nil || u.Scheme == "" || u.Host == "" {
		writeJSONError(w, http.StatusBadRequest, "proxy_invalid", "代理地址格式无效，示例: http://host.docker.internal:7890")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	tr := &http.Transport{Proxy: http.ProxyURL(u)}
	defer tr.CloseIdleConnections()
	cli := &http.Client{Transport: tr, Timeout: 8 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://t.me/s/tgsearchers7", nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "proxy_test_error", err.Error())
		return
	}
	t0 := time.Now()
	resp, err := cli.Do(req)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		msg := "代理连通失败: " + err.Error()
		if (strings.Contains(proxyRaw, "127.0.0.1") || strings.Contains(proxyRaw, "localhost")) && strings.Contains(err.Error(), "connection refused") {
			msg += "（若运行在 Docker 容器中，请改用 http://host.docker.internal:7890 或宿主机局域网 IP）"
		}
		writeJSONError(w, http.StatusBadGateway, "proxy_unreachable", msg)
		return
	}
	_ = resp.Body.Close()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"elapsed_ms": ms,
		"message":    fmt.Sprintf("代理连通正常（HTTP %d）", resp.StatusCode),
	})
}

func (h *Handler) getSettings(w http.ResponseWriter, r *http.Request) {
	all, err := h.db.GetAllSettings(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	var enabledPlugins, channels []string
	_ = json.Unmarshal([]byte(all["pansou_plugins"]), &enabledPlugins)
	_ = json.Unmarshal([]byte(all["pansou_channels"]), &channels)
	tvStatus, _ := h.tv.GetStatus(r.Context())
	psStats := h.pansou.Stats()

	ck := all["quark_cookie"]
	ckPreview := ""
	if len(ck) > 24 {
		ckPreview = ck[:12] + "......" + ck[len(ck)-10:]
	} else if len(ck) > 0 {
		ckPreview = "已配置"
	}
	tmdbKey := all["tmdb_api_key"]
	tmdbPreview := ""
	if len(tmdbKey) > 8 {
		tmdbPreview = tmdbKey[:4] + "****" + tmdbKey[len(tmdbKey)-4:]
	}
	fnosTok := fnos.NormalizeCookieToken(all["fnos_cookie"])

	ckStatus, ckReason := h.quark.CookieHealth()

	writeJSON(w, http.StatusOK, map[string]any{
		"admin_username":       all["admin_username"],
		"allow_register":       all["allow_register"] != "0",
		"require_login":        all["require_login"] == "1" || strings.EqualFold(strings.TrimSpace(all["require_login"]), "true"),
		"guest_search_enabled": strings.TrimSpace(all["guest_search_enabled"]) != "0" && !strings.EqualFold(strings.TrimSpace(all["guest_search_enabled"]), "false"),
		"tmp_quark_path":       all["tmp_quark_path"],
		"library_quark_path":   all["library_quark_path"],
		"guest_hourly_limit":   all["guest_hourly_limit"],
		"guest_daily_limit":    all["guest_daily_limit"],
		"guest_max_concurrent": all["guest_max_concurrent"],
		"guest_max_resolution": all["guest_max_resolution"],
		"preview_cache_hours":  all["preview_cache_hours"],
		"preview_cache_max_gb": all["preview_cache_max_gb"],
		"has_quark_cookie":     ck != "",
		"quark_cookie_preview": ckPreview,
		"quark_cookie_status":  ckStatus,
		"quark_cookie_reason":  ckReason,
		"quark_circuit":        h.quarkCircuitStatus(),
		"original_stream_mode": quark.NormalizeOriginalStreamMode(all["original_stream_mode"]),
		"quarktv":              tvStatus,
		"fnos_media_url":       all["fnos_media_url"],
		"has_fnos_cookie":      fnosTok != "",
		"fnos_cookie_preview":  fnos.MaskCookie(fnosTok),
		"tmdb_api_key_preview": tmdbPreview,
		"scraper_source_order": scraper.SourceOrder(all["scraper_source_order"]),
		"has_tmdb_key":         tmdbKey != "",
		"tmdb_api_host":        all["tmdb_api_host"],
		"tmdb_image_host":      all["tmdb_image_host"],
		"tmdb_language":        all["tmdb_language"],
		"tmdb_proxy_url":       all["tmdb_proxy_url"],
		"log_retention_days": func() string {
			if v := strings.TrimSpace(all["log_retention_days"]); v != "" {
				return v
			}
			return "14"
		}(),
		"pansou_proxy":           all["pansou_proxy"],
		"pansou_stats":           psStats,
		"pansou_enabled_plugins": enabledPlugins,
		"pansou_all_plugins":     h.pansou.ListAllRegisteredPluginNames(),
		"pansou_channels_count":  len(channels),
	})
}

func (h *Handler) updateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ScraperSourceOrder   *[]string `json:"scraper_source_order"`
		FnosMediaURL         *string   `json:"fnos_media_url"`
		FnosCookie           *string   `json:"fnos_cookie"`
		ClearFnosCookie      *bool     `json:"clear_fnos_cookie"`
		TMDBAPIKey           *string   `json:"tmdb_api_key"`
		TMDBAPIHost          *string   `json:"tmdb_api_host"`
		TMDBImageHost        *string   `json:"tmdb_image_host"`
		TMDBLanguage         *string   `json:"tmdb_language"`
		TMDBProxyURL         *string   `json:"tmdb_proxy_url"`
		LogRetentionDays     *string   `json:"log_retention_days"`
		PanSouProxy          *string   `json:"pansou_proxy"`
		PanSouEnabledPlugins []string  `json:"pansou_enabled_plugins"`
		AllowRegister        *bool     `json:"allow_register"`
		RequireLogin         *bool     `json:"require_login"`
		GuestSearchEnabled   *bool     `json:"guest_search_enabled"`
		OriginalStreamMode   *string   `json:"original_stream_mode"`
		TmpQuarkPath         *string   `json:"tmp_quark_path"`
		LibraryQuarkPath     *string   `json:"library_quark_path"`
		GuestHourlyLimit     *string   `json:"guest_hourly_limit"`
		GuestDailyLimit      *string   `json:"guest_daily_limit"`
		GuestMaxConcurrent   *string   `json:"guest_max_concurrent"`
		GuestMaxResolution   *string   `json:"guest_max_resolution"`
		PreviewCacheHours    *string   `json:"preview_cache_hours"`
		PreviewCacheMaxGB    *string   `json:"preview_cache_max_gb"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	kv := map[string]string{}
	needScraperReload := false
	if body.ScraperSourceOrder != nil {
		if !scraper.ValidOrder(*body.ScraperSourceOrder) {
			writeJSONError(w, 400, "validation", "请至少保留一个有效来源，且不能重复")
			return
		}
		raw, _ := json.Marshal(*body.ScraperSourceOrder)
		kv["scraper_source_order"] = string(raw)
		needScraperReload = true
	}
	if body.FnosMediaURL != nil {
		kv["fnos_media_url"] = strings.TrimRight(strings.TrimSpace(*body.FnosMediaURL), "/")
		needScraperReload = true
	}
	if body.ClearFnosCookie != nil && *body.ClearFnosCookie {
		kv["fnos_cookie"] = ""
		needScraperReload = true
	} else if body.FnosCookie != nil && strings.TrimSpace(*body.FnosCookie) != "" {
		tok := fnos.NormalizeCookieToken(*body.FnosCookie)
		if tok == "" {
			writeJSONError(w, http.StatusBadRequest, "validation", "飞牛 Cookie 格式无效，请粘贴 Trim-MC-token 或完整 Cookie")
			return
		}
		kv["fnos_cookie"] = tok
		needScraperReload = true
	}
	if body.TMDBAPIKey != nil && strings.TrimSpace(*body.TMDBAPIKey) != "" {
		kv["tmdb_api_key"] = strings.TrimSpace(*body.TMDBAPIKey)
		needScraperReload = true
	}
	if body.TMDBAPIHost != nil {
		kv["tmdb_api_host"] = strings.TrimSpace(*body.TMDBAPIHost)
		needScraperReload = true
	}
	if body.TMDBImageHost != nil {
		kv["tmdb_image_host"] = strings.TrimSpace(*body.TMDBImageHost)
		needScraperReload = true
	}
	if body.TMDBLanguage != nil {
		kv["tmdb_language"] = strings.TrimSpace(*body.TMDBLanguage)
		needScraperReload = true
	}
	if body.TMDBProxyURL != nil {
		kv["tmdb_proxy_url"] = strings.TrimSpace(*body.TMDBProxyURL)
		needScraperReload = true
	}
	if body.LogRetentionDays != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(*body.LogRetentionDays)); err == nil {
			if n < 1 {
				n = 1
			} else if n > 365 {
				n = 365
			}
			kv["log_retention_days"] = strconv.Itoa(n)
		}
	}
	if body.TmpQuarkPath != nil {
		kv["tmp_quark_path"] = strings.TrimSpace(*body.TmpQuarkPath)
	}
	if body.LibraryQuarkPath != nil {
		kv["library_quark_path"] = strings.TrimSpace(*body.LibraryQuarkPath)
	}
	if body.GuestMaxResolution != nil {
		r := strings.ToLower(strings.TrimSpace(*body.GuestMaxResolution))
		if r == "4k" || r == "super" || r == "high" || r == "low" {
			kv["guest_max_resolution"] = r
		}
	}
	if body.PreviewCacheHours != nil {
		n, err := strconv.Atoi(strings.TrimSpace(*body.PreviewCacheHours))
		if err != nil || n < 0 || n > 720 {
			writeJSONError(w, http.StatusBadRequest, "validation", "预览缓存时长必须为 0~720 之间的整数（小时）")
			return
		}
		kv["preview_cache_hours"] = strconv.Itoa(n)
	}
	for _, pair := range []struct {
		key string
		val *string
	}{
		{"guest_hourly_limit", body.GuestHourlyLimit},
		{"guest_daily_limit", body.GuestDailyLimit},
		{"guest_max_concurrent", body.GuestMaxConcurrent},
		{"preview_cache_max_gb", body.PreviewCacheMaxGB},
	} {
		if pair.val != nil {
			if n, err := strconv.Atoi(strings.TrimSpace(*pair.val)); err == nil && n >= 0 {
				kv[pair.key] = strconv.Itoa(n)
			}
		}
	}
	if body.AllowRegister != nil {
		if *body.AllowRegister {
			kv["allow_register"] = "1"
		} else {
			kv["allow_register"] = "0"
		}
	}
	var securityChanges []string
	if body.RequireLogin != nil {
		if *body.RequireLogin {
			kv["require_login"] = "1"
			securityChanges = append(securityChanges, "require_login=on")
		} else {
			kv["require_login"] = "0"
			securityChanges = append(securityChanges, "require_login=off")
		}
	}
	if body.GuestSearchEnabled != nil {
		if *body.GuestSearchEnabled {
			kv["guest_search_enabled"] = "1"
			securityChanges = append(securityChanges, "guest_search_enabled=on")
		} else {
			kv["guest_search_enabled"] = "0"
			securityChanges = append(securityChanges, "guest_search_enabled=off")
		}
	}
	if body.OriginalStreamMode != nil {
		mode := quark.NormalizeOriginalStreamMode(*body.OriginalStreamMode)
		kv["original_stream_mode"] = mode
		securityChanges = append(securityChanges, "original_stream_mode="+mode)
	}
	needPanSouReload := false
	if body.PanSouProxy != nil {
		kv["pansou_proxy"] = strings.TrimSpace(*body.PanSouProxy)
		needPanSouReload = true
	}
	if body.PanSouEnabledPlugins != nil {
		raw, _ := json.Marshal(body.PanSouEnabledPlugins)
		kv["pansou_plugins"] = string(raw)
		needPanSouReload = true
	}
	wasRequireLogin := h.isRequireLogin(r.Context())
	if len(kv) > 0 {
		if err := h.db.SetSettingsBatch(r.Context(), kv); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	actor := "admin"
	if claims := GetClaims(r.Context()); claims != nil && claims.Username != "" {
		actor = claims.Username
	}
	reloginRequired := !wasRequireLogin && body.RequireLogin != nil && *body.RequireLogin
	if reloginRequired {
		if err := h.auth.RotateJWTSecret(r.Context()); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", "重置登录密钥失败: "+err.Error())
			return
		}
		h.auth.ClearAuthCookie(w, r)
		securityChanges = append(securityChanges, "sessions_invalidated=all")
		if h.logMgr != nil {
			h.logMgr.LogWarnAction("安全防护", actor, clientIPOf(r), "开启强制登录并重置全员凭证", "require_login=on sessions_invalidated=all")
		}
	}
	if needPanSouReload {
		_ = h.pansou.ReloadConfig(r.Context())
	}
	if needScraperReload && h.scraper != nil {
		h.scraper.InvalidateCaches()
	}
	if len(securityChanges) > 0 && h.logMgr != nil {
		h.logMgr.LogAction("系统配置", actor, "更新访问控制开关", "ip="+clientIPOf(r)+" "+strings.Join(securityChanges, " "))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relogin_required": reloginRequired})
}

func (h *Handler) updateCookie(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cookie string `json:"cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	ck := strings.TrimSpace(body.Cookie)
	if ck == "" {
		writeJSONError(w, http.StatusBadRequest, "validation", "Cookie 不能为空")
		return
	}
	old := h.quark.CurrentCookie()
	if err := h.quark.SetCookie(r.Context(), ck); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	prof, err := h.quark.GetAccountProfile(r.Context())
	if err != nil {
		_ = h.quark.SetCookie(r.Context(), old)
		writeAppErr(w, err)
		return
	}
	if cb := h.quark.CircuitBreaker(); cb != nil {
		cb.Reset("cookie_updated")
	}
	writeJSON(w, http.StatusOK, prof)
}

func (h *Handler) clearQuarkCredentials(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if h.quark != nil {
		if err := h.quark.SetCookie(ctx, ""); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if h.tv != nil {
		if err := h.tv.ClearCredentials(ctx); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if h.quark != nil {
		if cb := h.quark.CircuitBreaker(); cb != nil {
			cb.Reset("credentials_cleared")
		}
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("夸克凭证", actorOf(r), "清空夸克 PC 与 TV 凭证", "ip="+clientIPOf(r)+" scope=pc+tv")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) quarkCircuitStatus() quark.CircuitStatus {
	if h.quark == nil || h.quark.CircuitBreaker() == nil {
		return quark.CircuitStatus{State: "closed"}
	}
	return h.quark.CircuitBreaker().Status()
}

func (h *Handler) probeQuarkCircuit(w http.ResponseWriter, r *http.Request) {
	if h.quark == nil || !h.quark.HasCookie() {
		writeJSONError(w, http.StatusBadRequest, "validation", "尚未配置夸克 Cookie，请先扫码或粘贴 Cookie")
		return
	}
	cb := h.quark.CircuitBreaker()
	if cb == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "熔断器未启用", "circuit": quark.CircuitStatus{State: "closed"}})
		return
	}
	st, err := cb.ManualProbe(r.Context(), h.quark.LightweightProbe)
	actor := actorOf(r)
	if h.logMgr != nil {
		if err == nil {
			h.logMgr.LogAction("夸克凭证", actor, "手动探活夸克风控状态（正常）", "ip="+clientIPOf(r)+" state="+st.State)
		} else {
			h.logMgr.LogWarnAction("夸克凭证", actor, clientIPOf(r), "手动探活夸克风控状态（仍受限）", "state="+st.State+" err="+err.Error())
		}
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"message": err.Error(),
			"circuit": st,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "夸克通道已恢复正常",
		"circuit": st,
	})
}

func (h *Handler) getQuarkProfile(w http.ResponseWriter, r *http.Request) {
	prof, err := h.quark.GetAccountProfile(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prof)
}

func (h *Handler) getQuarkTV(w http.ResponseWriter, r *http.Request) {
	st, err := h.tv.GetStatus(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) updateQuarkTV(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PreferredResolution string  `json:"preferred_resolution"`
		AllowDolby          bool    `json:"allow_dolby"`
		OriginalStreamMode  *string `json:"original_stream_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求格式无效")
		return
	}
	if err := h.tv.UpdatePreferences(r.Context(), body.PreferredResolution, body.AllowDolby); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if body.OriginalStreamMode != nil {
		prevRaw, _ := h.db.GetSetting(r.Context(), "original_stream_mode")
		prevMode := quark.NormalizeOriginalStreamMode(prevRaw)
		mode := quark.NormalizeOriginalStreamMode(*body.OriginalStreamMode)
		if err := h.db.SetSetting(r.Context(), "original_stream_mode", mode); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if mode != prevMode && h.logMgr != nil {
			h.logMgr.LogAction("系统配置", actorOf(r), "切换原生原画通道模式", "ip="+clientIPOf(r)+" original_stream_mode="+mode)
		}
	}
	st, _ := h.tv.GetStatus(r.Context())
	writeJSON(w, http.StatusOK, st)
}

func isDeadQuarkShareError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, pat := range []string{
		"41004", "41010", "41011", "41012",
		"好友已取消", "分享链接已过期", "分享不存在", "分享链接无效", "违规已失效",
	} {
		if strings.Contains(msg, pat) {
			return true
		}
	}
	if strings.Contains(msg, "share_inspect_failed:") && (strings.Contains(msg, "http 404") || strings.Contains(msg, "已失效") || strings.Contains(msg, "已过期") || strings.Contains(msg, "不存在")) {
		return true
	}
	return false
}

func (h *Handler) startCookieQR(w http.ResponseWriter, r *http.Request) {
	res, err := h.quark.StartCookieQRLogin(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) pollCookieQR(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	res, err := h.quark.PollCookieQRLogin(r.Context(), tok)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) startQuarkTVQR(w http.ResponseWriter, r *http.Request) {
	res, err := h.tv.StartQRBind(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) pollQuarkTVQR(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	res, err := h.tv.PollQRBind(r.Context(), tok)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) cleanupTmp(w http.ResponseWriter, r *http.Request) {
	cleaned, err := h.lifecycle.CleanupAllTmp(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("缓存管理", actorOf(r), "手动清理临时预览目录", "ip="+clientIPOf(r)+" cleaned="+strconv.Itoa(cleaned))
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleaned": cleaned})
}


// ---- Douban Discovery & Poster Proxy ----

func (h *Handler) doubanHome(w http.ResponseWriter, r *http.Request) {
	if h.douban == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "豆瓣发现服务未初始化")
		return
	}
	res, err := h.douban.Home(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) doubanCategory(w http.ResponseWriter, r *http.Request) {
	if h.douban == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "豆瓣发现服务未初始化")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	res, err := h.douban.Category(r.Context(), id, page)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) serveDoubanPoster(w http.ResponseWriter, r *http.Request) {
	if h.douban == nil {
		http.NotFound(w, r)
		return
	}
	rawURL := r.URL.Query().Get("u")
	h.douban.ServePoster(w, r, rawURL)
}

// ---- Player Error Reporting & Daily Log Management ----

func (h *Handler) reportPlayerLog(w http.ResponseWriter, r *http.Request) {
	if h.logMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"logged": false})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8192))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "日志内容无效")
		return
	}
	var entry logger.PlayerLogEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "JSON 格式无效")
		return
	}
	if claims := GetClaims(r.Context()); claims != nil {
		entry.User = claims.Username
	} else {
		entry.User = "guest"
	}
	entry.IP = r.RemoteAddr
	if entry.UserAgent == "" {
		entry.UserAgent = r.UserAgent()
	}
	h.logMgr.LogPlayerEvent(entry)
	writeJSON(w, http.StatusOK, map[string]any{"logged": true})
}

func (h *Handler) adminLogDays(w http.ResponseWriter, r *http.Request) {
	if h.logMgr == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	days, err := h.logMgr.ListDays()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if days == nil {
		days = []logger.LogDaySummary{}
	}
	writeJSON(w, http.StatusOK, days)
}

func (h *Handler) adminReadLog(w http.ResponseWriter, r *http.Request) {
	if h.logMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"date":         "",
			"start_date":   "",
			"end_date":     "",
			"matched_days": 0,
			"category":     "all",
			"level":        "all",
			"total":        0,
			"offset":       0,
			"limit":        100,
			"has_more":     false,
			"truncated":    false,
			"counts":       logger.LogLevelCounts{},
			"facets":       logger.EmptyLogFacets(),
			"records":      []logger.LogRecord{},
		})
		return
	}
	q := r.URL.Query()
	startDate := strings.TrimSpace(q.Get("start_date"))
	endDate := strings.TrimSpace(q.Get("end_date"))
	date := strings.TrimSpace(q.Get("date"))
	if startDate == "" && endDate == "" && date != "" {
		startDate = date
		endDate = date
	}
	cat := strings.ToLower(strings.TrimSpace(q.Get("category")))
	if cat == "" {
		cat = "all"
	}
	lvl := strings.ToLower(strings.TrimSpace(q.Get("level")))
	if lvl == "" {
		lvl = "all"
	}
	mod := strings.TrimSpace(q.Get("module"))
	user := strings.TrimSpace(q.Get("user"))
	kw := strings.TrimSpace(q.Get("q"))
	offset, _ := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))
	if limit <= 0 {
		limit, _ = strconv.Atoi(strings.TrimSpace(q.Get("tail")))
	}
	res, err := h.logMgr.ReadStructuredRange(logger.LogQueryOptions{
		StartDate: startDate,
		EndDate:   endDate,
		Category:  cat,
		Level:     lvl,
		Module:    mod,
		User:      user,
		Keyword:   kw,
		Offset:    offset,
		Limit:     limit,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", err.Error())
		return
	}
	records := res.Records
	if records == nil {
		records = []logger.LogRecord{}
	}
	modules := res.Facets.Modules
	if modules == nil {
		modules = logger.EmptyLogFacets().Modules
	}
	users := res.Facets.Users
	if users == nil {
		users = []logger.LogFacetItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"date":         res.EndDate,
		"start_date":   res.StartDate,
		"end_date":     res.EndDate,
		"matched_days": res.MatchedDays,
		"category":     cat,
		"level":        lvl,
		"total":        res.Total,
		"offset":       res.Offset,
		"limit":        res.Limit,
		"has_more":     res.HasMore,
		"truncated":    res.Truncated,
		"counts":       res.Counts,
		"facets": logger.LogFacets{
			Modules: modules,
			Users:   users,
		},
		"records": records,
	})
}

func (h *Handler) adminCleanupLogs(w http.ResponseWriter, r *http.Request) {
	if h.logMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"removed": 0})
		return
	}
	days := 14
	if raw, _ := h.db.GetSetting(r.Context(), "log_retention_days"); strings.TrimSpace(raw) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			days = n
		}
	}
	removed, err := h.logMgr.CleanupExpired(days)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"removed":        removed,
		"retention_days": days,
	})
}

func dirRegularStats(dir string) (diskBytes int64, diskFiles int) {
	if strings.TrimSpace(dir) == "" {
		return 0, 0
	}
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		diskFiles++
		diskBytes += info.Size()
		return nil
	})
	return diskBytes, diskFiles
}

func (h *Handler) isLocalPosterMissing(posterPath string) bool {
	p := strings.TrimSpace(posterPath)
	if p == "" {
		return true
	}
	if strings.HasPrefix(p, "/api/v1/posters/") {
		if idx := strings.IndexByte(p, '?'); idx >= 0 {
			p = p[:idx]
		}
		name := filepath.Base(p)
		if name == "" || name == "." || name == ".." || strings.Contains(name, "..") {
			return true
		}
		fullPath := filepath.Join(h.dataDir, "posters", name)
		info, err := os.Stat(fullPath)
		return err != nil || info.IsDir() || info.Size() <= 0 || httpx.IsPoisonedWebFile(fullPath)
	}
	return false
}

func (h *Handler) collectProtectedPosters(ctx context.Context) (rootProtected map[string]struct{}, doubanProtected map[string]struct{}) {
	rootProtected = make(map[string]struct{})
	doubanProtected = make(map[string]struct{})
	if h.db == nil {
		return rootProtected, doubanProtected
	}
	paths, err := h.db.ListReferencedPosterPaths(ctx)
	if err != nil {
		return rootProtected, doubanProtected
	}
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "/api/v1/posters/") {
			if idx := strings.IndexByte(p, '?'); idx >= 0 {
				p = p[:idx]
			}
			name := filepath.Base(p)
			if name != "" && name != "." && name != ".." && !strings.Contains(name, "..") {
				rootProtected[name] = struct{}{}
			}
		} else if strings.HasPrefix(p, "/api/v1/douban/poster") {
			if u, uerr := url.Parse(p); uerr == nil {
				rawURL := strings.TrimSpace(u.Query().Get("u"))
				if rawURL == "" {
					rawURL = strings.TrimSpace(u.Query().Get("url"))
				}
				if rawURL != "" {
					if fn := douban.PosterCacheFilename(rawURL); fn != "" {
						doubanProtected[fn] = struct{}{}
					}
				}
			}
		}
	}
	return rootProtected, doubanProtected
}

func (h *Handler) countProtectedPosterFiles(ctx context.Context) int {
	rootProtected, doubanProtected := h.collectProtectedPosters(ctx)
	count := 0
	if len(rootProtected) > 0 {
		if entries, err := os.ReadDir(filepath.Join(h.dataDir, "posters")); err == nil {
			for _, e := range entries {
				if e == nil || e.IsDir() {
					continue
				}
				if _, ok := rootProtected[e.Name()]; ok {
					count++
				}
			}
		}
	}
	if len(doubanProtected) > 0 {
		doubanDir := filepath.Join(h.dataDir, "posters", "douban")
		_ = filepath.WalkDir(doubanDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if _, ok := doubanProtected[d.Name()]; ok {
				count++
			}
			return nil
		})
	}
	return count
}

func clearRootPosterFilesProtected(dir string, protected map[string]struct{}) (deleted int, kept int, err error) {
	if strings.TrimSpace(dir) == "" {
		return 0, 0, nil
	}
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return 0, 0, nil
		}
		return 0, 0, rerr
	}
	var firstErr error
	for _, e := range entries {
		if e == nil || e.IsDir() {
			continue
		}
		fullPath := filepath.Join(dir, e.Name())
		if len(protected) > 0 {
			if _, ok := protected[e.Name()]; ok && !httpx.IsPoisonedWebFile(fullPath) {
				kept++
				continue
			}
		}
		if err := os.Remove(fullPath); err != nil {
			if !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		deleted++
	}
	return deleted, kept, firstErr
}

func (h *Handler) scheduleLibraryOverviewBackfill(item database.MediaItem) {
	if h.scraper == nil || h.db == nil || item.ID <= 0 || item.MetadataSourceID != "" {
		return
	}
	key := fmt.Sprintf("overview:%d", item.ID)
	if last, ok := h.overviewBackfillLast.Load(key); ok {
		if t, ok := last.(time.Time); ok && time.Since(t) < 12*time.Hour {
			return
		}
	}
	if _, loaded := h.overviewBackfillInflight.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	it := item
	go func() {
		defer h.overviewBackfillInflight.Delete(key)
		h.overviewBackfillLast.Store(key, time.Now())
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		overview, genres, rating, backdrop := h.scraper.LookupOverviewFallback(bgCtx, it.Title, it.Year, it.MediaType)
		if strings.TrimSpace(overview) == "" {
			return
		}
		fresh, err := h.db.GetMediaItem(bgCtx, it.ID)
		if err != nil || fresh == nil || fresh.MetadataRevision != it.MetadataRevision || strings.TrimSpace(fresh.Overview) != "" {
			return
		}
		fresh.Overview = overview
		if genres != "" {
			fresh.Genres = genres
		}
		if rating > 0 {
			fresh.Rating = rating
		}
		if strings.TrimSpace(backdrop) != "" && strings.TrimSpace(fresh.BackdropPath) == "" {
			fresh.BackdropPath = backdrop
		}
		_ = h.db.UpdateMediaItem(bgCtx, fresh)
	}()
}

func (h *Handler) scheduleLibraryPosterRepair(userID int64, items []database.MediaItem) {
	if h.scraper == nil || h.db == nil || userID <= 0 || len(items) == 0 {
		return
	}
	dispatched := 0
	for _, item := range items {
		if dispatched >= 8 {
			break
		}
		missingPoster := !h.scraper.IsPosterFilePresent(item.PosterPath)
		missingBackdrop := strings.TrimSpace(item.BackdropPath) != "" && !h.scraper.IsPosterFilePresent(item.BackdropPath)
		if !missingPoster && !missingBackdrop {
			continue
		}
		dedupKey := fmt.Sprintf("media:%d", item.ID)
		if _, loaded := h.posterBackfillInflight.LoadOrStore(dedupKey, struct{}{}); loaded {
			continue
		}
		dispatched++
		it := item
		go func() {
			defer h.posterBackfillInflight.Delete(dedupKey)
			bgCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			defer h.scraper.HoldPosters()()
			posterPath, backdropPath := h.scraper.RepairMediaPoster(bgCtx, userID, &it)
			var updPoster, updBackdrop string
			if missingPoster && posterPath != "" {
				updPoster = posterPath
			}
			if missingBackdrop && backdropPath != "" {
				updBackdrop = backdropPath
			}
			if updPoster != "" || updBackdrop != "" {
				ok, err := h.db.RepairMediaImages(bgCtx, &it, updPoster, updBackdrop)
				if err != nil || !ok {
					return
				}
			}
			if updPoster != "" {
				mediaKey := fmt.Sprintf("lib:%d", it.ID)
				if hist, herr := h.db.GetWatchHistory(bgCtx, userID, mediaKey); herr == nil && hist != nil && h.isLocalPosterMissing(hist.PosterPath) {
					if strings.TrimSpace(hist.PosterPath) == "" {
						_ = h.db.UpdateWatchHistoryPoster(bgCtx, userID, mediaKey, updPoster)
					} else {
						_ = h.db.RepairWatchHistoryPoster(bgCtx, userID, mediaKey, hist.PosterPath, updPoster)
					}
				}
			}
		}()
	}
}

func (h *Handler) scheduleHistoryPosterRepair(userID int64, items []database.WatchHistoryItem) {
	if h.scraper == nil || h.db == nil || userID <= 0 || len(items) == 0 {
		return
	}
	dispatched := 0
	for _, item := range items {
		if dispatched >= 8 {
			break
		}
		if !h.isLocalPosterMissing(item.PosterPath) || strings.TrimSpace(item.Title) == "" {
			continue
		}
		mediaKey := strings.TrimSpace(item.MediaKey)
		dedupKey := fmt.Sprintf("hist:%d:%s", userID, mediaKey)
		if _, loaded := h.posterBackfillInflight.LoadOrStore(dedupKey, struct{}{}); loaded {
			continue
		}
		dispatched++
		it := item
		go func() {
			defer h.posterBackfillInflight.Delete(dedupKey)
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if poster := h.scraper.QuickPosterByKeyword(bgCtx, userID, strings.TrimSpace(it.Title)); poster != "" {
				_ = h.db.UpdateWatchHistoryPosterByID(bgCtx, userID, it.ID, poster)
			}
		}()
	}
}

func (h *Handler) buildCacheStatsPayload() map[string]any {
	var searchStat pansou.SearchCacheStat
	if h.pansou != nil {
		searchStat = h.pansou.SearchCacheStats()
	}
	var dbBytes int64
	var dbFiles, dbMem int
	var dbUpdated int64
	if h.douban != nil {
		dbBytes, dbFiles, dbMem, dbUpdated = h.douban.ListCacheStats()
	}
	// h.scraper 与 h.douban 共用 filepath.Join(h.dataDir, "posters")（豆瓣海报位于 posters/douban 子目录）
	posterBytes, posterFiles := dirRegularStats(filepath.Join(h.dataDir, "posters"))
	protectedPosterFiles := h.countProtectedPosterFiles(context.Background())
	clearablePosterFiles := posterFiles - protectedPosterFiles
	if clearablePosterFiles < 0 {
		clearablePosterFiles = 0
	}
	var subBytes int64
	var subFiles, subRecords int
	if h.subtitle != nil {
		subBytes, subFiles, subRecords = h.subtitle.CacheStats(context.Background())
	}
	var previewPool lifecycle.PreviewCachePoolStats
	if h.lifecycle != nil {
		previewPool = h.lifecycle.GetPreviewCachePoolStats(context.Background())
	}
	var libraryPool database.LibraryPoolStats
	if h.db != nil {
		libraryPool, _ = h.db.GetLibraryPoolStats(context.Background())
	}

	return map[string]any{
		"search":       searchStat,
		"preview_pool": previewPool,
		"library_pool": libraryPool,
		"douban": map[string]any{
			"disk_bytes": dbBytes,
			"disk_files": dbFiles,
			"mem_count":  dbMem,
			"updated_at": dbUpdated,
		},
		"posters": map[string]any{
			"disk_bytes":      posterBytes,
			"disk_files":      posterFiles,
			"protected_files": protectedPosterFiles,
			"clearable_files": clearablePosterFiles,
		},
		"subtitles": map[string]any{
			"disk_bytes":   subBytes,
			"disk_files":   subFiles,
			"record_count": subRecords,
		},
	}
}

func (h *Handler) adminCacheStats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.buildCacheStatsPayload())
}

func (h *Handler) adminStorageDetails(w http.ResponseWriter, r *http.Request) {
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	switch scope {
	case "library":
		items, err := h.db.ListAllMediaStorageDetails(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"scope": "library",
			"items": items,
		})
	case "active", "history_cached", "normal_cached":
		if h.lifecycle == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"scope": scope,
				"items": []lifecycle.PreviewSessionDetail{},
			})
			return
		}
		items, err := h.lifecycle.ListPreviewSessionDetails(r.Context(), scope)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"scope": scope,
			"items": items,
		})
	default:
		writeJSONError(w, http.StatusBadRequest, "validation", "不支持的明细类型 (scope)")
	}
}

func (h *Handler) adminCacheClear(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope string `json:"scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "validation", "请求体 JSON 格式无效")
		return
	}
	scope := strings.TrimSpace(req.Scope)
	operator := "admin"
	if claims := GetClaims(r.Context()); claims != nil && claims.Username != "" {
		operator = claims.Username
	}

	switch scope {
	case "search":
		var before pansou.SearchCacheStat
		if h.pansou != nil {
			before = h.pansou.SearchCacheStats()
			if err := h.pansou.ClearSearchCache(); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", "清空搜片缓存失败: "+err.Error())
				return
			}
		}
		if h.logMgr != nil {
			h.logMgr.LogAction(
				"缓存管理",
				operator,
				"清空搜片缓存",
				fmt.Sprintf("ip=%s disk_files=%d pool=%d checker=%d", clientIPOf(r), before.DiskFiles, before.PoolCount, before.CheckerCount),
			)
		}
	case "douban":
		var dbFiles, dbMem int
		if h.douban != nil {
			_, dbFiles, dbMem, _ = h.douban.ListCacheStats()
			if err := h.douban.ClearListCache(); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", "清空豆瓣榜单缓存失败: "+err.Error())
				return
			}
		}
		if h.logMgr != nil {
			h.logMgr.LogAction(
				"缓存管理",
				operator,
				"清空豆瓣榜单缓存",
				fmt.Sprintf("ip=%s disk_files=%d mem_count=%d", clientIPOf(r), dbFiles, dbMem),
			)
		}
	case "posters":
		if h.scraper != nil {
			defer h.scraper.LockPosterCleanup()()
		}
		rootProtected, doubanProtected := h.collectProtectedPosters(r.Context())
		var deleted, kept int
		if h.douban != nil {
			dDeleted, dKept, err := h.douban.ClearPosterCacheProtected(doubanProtected)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", "清空豆瓣海报缓存失败: "+err.Error())
				return
			}
			deleted += dDeleted
			kept += dKept
		}
		rDeleted, rKept, err := clearRootPosterFilesProtected(filepath.Join(h.dataDir, "posters"), rootProtected)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal", "清空本地海报缓存失败: "+err.Error())
			return
		}
		deleted += rDeleted
		kept += rKept
		if h.logMgr != nil {
			h.logMgr.LogAction(
				"缓存管理",
				operator,
				"清空本地海报缓存",
				fmt.Sprintf("ip=%s deleted=%d kept=%d", clientIPOf(r), deleted, kept),
			)
		}
	case "subtitles":
		var beforeFiles, beforeRecords int
		if h.subtitle != nil {
			_, beforeFiles, beforeRecords = h.subtitle.CacheStats(r.Context())
			if err := h.subtitle.ClearCache(r.Context()); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "internal", "清空在线字幕缓存失败: "+err.Error())
				return
			}
		}
		if h.logMgr != nil {
			h.logMgr.LogAction(
				"缓存管理",
				operator,
				"清空在线字幕缓存",
				fmt.Sprintf("ip=%s disk_files=%d record_count=%d", clientIPOf(r), beforeFiles, beforeRecords),
			)
		}
	default:
		writeJSONError(w, http.StatusBadRequest, "validation", "无效的缓存清理范围，仅支持 search / douban / posters / subtitles")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"cleared": true,
		"scope":   scope,
		"stats":   h.buildCacheStatsPayload(),
	})
}

// ---- Shared Watch Together Rooms ----

var roomWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return strings.EqualFold(u.Host, r.Host)
	},
}

func (h *Handler) createRoom(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "room_unavailable", "共享房间服务未就绪")
		return
	}
	claims := GetClaims(r.Context())
	var body struct {
		MediaItemID int64 `json:"media_item_id"`
		EpisodeID   int64 `json:"episode_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.MediaItemID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "validation", "请从影库选择有效的收藏作品")
		return
	}
	item, err := h.db.GetMediaItem(r.Context(), body.MediaItemID)
	if err != nil || item == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "收藏作品不存在")
		return
	}
	if item.UserID != claims.UserID {
		writeJSONError(w, http.StatusForbidden, "forbidden", "只能使用自己影库收藏的作品创建房间")
		return
	}
	eps, err := h.db.ListMediaEpisodes(r.Context(), item.ID)
	if err != nil || len(eps) == 0 {
		writeJSONError(w, http.StatusBadRequest, "no_episodes", "该作品暂无可播放剧集")
		return
	}
	initEpID := body.EpisodeID
	var initPos float64
	if hist, herr := h.db.GetWatchHistory(r.Context(), claims.UserID, fmt.Sprintf("lib:%d", item.ID)); herr == nil && hist != nil {
		if initEpID <= 0 {
			for _, ep := range eps {
				if (hist.QuarkFID != "" && ep.QuarkFID == hist.QuarkFID) ||
					(hist.EpisodeName != "" && (ep.FileName == hist.EpisodeName || ep.Title == hist.EpisodeName)) {
					initEpID = ep.ID
					initPos = hist.PositionSec
					break
				}
			}
		} else {
			for _, ep := range eps {
				if ep.ID == initEpID &&
					((hist.QuarkFID != "" && ep.QuarkFID == hist.QuarkFID) ||
						(hist.EpisodeName != "" && (ep.FileName == hist.EpisodeName || ep.Title == hist.EpisodeName))) {
					initPos = hist.PositionSec
					break
				}
			}
		}
	}
	rm, err := h.roomHub.CreateRoom(room.RoomMember{
		UserID:      claims.UserID,
		Username:    claims.Username,
		DisplayName: claims.DisplayName,
		Role:        "host",
	}, *item, eps, initEpID, initPos)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "room_create_failed", err.Error())
		return
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("共享房间", claims.Username, "创建一起看房间", "ip="+clientIPOf(r)+" room="+rm.ID()+" title="+item.Title)
	}
	writeJSON(w, http.StatusOK, rm.Snapshot(claims.UserID))
}

func (h *Handler) getMyRoom(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSON(w, http.StatusOK, map[string]any{"room": nil})
		return
	}
	claims := GetClaims(r.Context())
	rm, ok := h.roomHub.GetUserRoom(claims.UserID)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"room": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"room": rm.Snapshot(claims.UserID)})
}

func (h *Handler) getRoom(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	claims := GetClaims(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	rm, ok := h.roomHub.GetRoom(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	writeJSON(w, http.StatusOK, rm.Snapshot(claims.UserID))
}

func (h *Handler) resolveRoomPlay(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	claims := GetClaims(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	rm, ok := h.roomHub.GetRoom(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	if allowed, err := rm.CanAccess(claims.UserID); !allowed {
		if errors.Is(err, room.ErrRoomFull) {
			writeJSONError(w, http.StatusConflict, "room_full", err.Error())
			return
		}
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	epID, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("episode_id")), 10, 64)
	ep, ok := rm.EpisodeByID(epID)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "episode_not_found", "剧集不存在")
		return
	}
	clientType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("client")))
	switch clientType {
	case "apk", "desktop", "web":
	default:
		clientType = "web"
	}
	res, err := h.play.ResolvePlayWithHint(r.Context(), ep.QuarkFID, clientType, r.UserAgent(), ep.FileName, ep.FileSize)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) getRoomSubtitles(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	claims := GetClaims(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	rm, ok := h.roomHub.GetRoom(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	if allowed, err := rm.CanAccess(claims.UserID); !allowed {
		if errors.Is(err, room.ErrRoomFull) {
			writeJSONError(w, http.StatusConflict, "room_full", err.Error())
			return
		}
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	subs := h.lifecycle.ListDirSubtitles(r.Context(), rm.Media().QuarkDirFID)
	if subs == nil {
		subs = []lifecycle.CloudSubtitle{}
	}
	writeJSON(w, http.StatusOK, subs)
}

func (h *Handler) dissolveRoom(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	claims := GetClaims(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	err := h.roomHub.DissolveRoom(id, claims.UserID)
	if err != nil {
		if errors.Is(err, room.ErrForbidden) {
			writeJSONError(w, http.StatusForbidden, "forbidden", "仅房主可解散房间")
			return
		}
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	if h.logMgr != nil {
		h.logMgr.LogAction("共享房间", claims.Username, "房主解散房间", "ip="+clientIPOf(r)+" room="+id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"dissolved": true})
}

func (h *Handler) roomWS(w http.ResponseWriter, r *http.Request) {
	if h.roomHub == nil {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	claims := GetClaims(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	rm, ok := h.roomHub.GetRoom(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	if allowed, err := rm.CanAccess(claims.UserID); !allowed {
		if errors.Is(err, room.ErrRoomFull) {
			writeJSONError(w, http.StatusConflict, "room_full", err.Error())
			return
		}
		writeJSONError(w, http.StatusNotFound, "room_not_found", "房间不存在或已解散")
		return
	}
	conn, err := roomWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	_ = rm.JoinWS(conn, room.RoomMember{
		UserID:      claims.UserID,
		Username:    claims.Username,
		DisplayName: claims.DisplayName,
	})
}
