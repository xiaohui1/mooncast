package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
	"mooncast/internal/logger"
)

const (
	authCookieName    = "mooncast_token"
	visitorCookieName = "mooncast_vid"
)

var reValidUsername = regexp.MustCompile(`^[a-zA-Z0-9_\-\x{4e00}-\x{9fa5}]{2,24}$`)

type UserClaims struct {
	UserID      int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

type Auth struct {
	db              *database.DB
	onSecurityBlock func(ip, user, reason, path, detail string)
}

func NewAuth(db *database.DB) *Auth {
	return &Auth{db: db}
}

func (a *Auth) SetSecurityBlockHook(fn func(ip, user, reason, path, detail string)) {
	if a == nil {
		return
	}
	a.onSecurityBlock = fn
}

func (a *Auth) jwtSecret(ctx context.Context) []byte {
	s, _ := a.db.GetSetting(ctx, "jwt_secret")
	if s == "" {
		s = "mooncast-jwt-fallback-secret"
	}
	return []byte(s)
}

func (a *Auth) VerifyCredentials(ctx context.Context, username, password string) (*database.User, error) {
	uname := strings.TrimSpace(username)
	if uname == "" {
		return nil, nil
	}
	u, err := a.db.GetUserByUsername(ctx, uname)
	if err != nil || u == nil || u.Disabled {
		return nil, err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return nil, nil
	}
	return u, nil
}

func (a *Auth) RegisterUser(ctx context.Context, username, displayName, password string) (*database.User, error) {
	uname := strings.TrimSpace(username)
	if !reValidUsername.MatchString(uname) {
		return nil, errInvalidUsername
	}
	if len(strings.TrimSpace(password)) < 4 {
		return nil, errWeakPassword
	}
	existing, err := a.db.GetUserByUsername(ctx, uname)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, errUsernameExists
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	dn := strings.TrimSpace(displayName)
	if dn == "" {
		dn = uname
	}
	u := &database.User{
		Username:     uname,
		DisplayName:  dn,
		PasswordHash: string(hash),
		Role:         "user",
	}
	if _, err := a.db.CreateUser(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (a *Auth) UpdatePassword(ctx context.Context, userID int64, currentPwd, newPwd string) error {
	u, err := a.db.GetUserByID(ctx, userID)
	if err != nil || u == nil {
		return errInvalidPassword
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(currentPwd)); err != nil {
		return errInvalidPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPwd), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	u.PasswordHash = string(hash)
	return a.db.UpdateUser(ctx, u)
}

func (a *Auth) IssueTokenWithTTL(ctx context.Context, u *database.User, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	now := time.Now()
	claims := jwt.MapClaims{
		"sub":  u.Username,
		"uid":  u.ID,
		"role": u.Role,
		"name": u.DisplayName,
		"iat":  now.Unix(),
		"exp":  now.Add(ttl).Unix(),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString(a.jwtSecret(ctx))
}

func (a *Auth) IssueToken(ctx context.Context, u *database.User) (string, error) {
	return a.IssueTokenWithTTL(ctx, u, 7*24*time.Hour)
}

func (a *Auth) VerifyToken(ctx context.Context, tokenStr string) (*UserClaims, bool) {
	if strings.TrimSpace(tokenStr) == "" {
		return nil, false
	}
	parsed, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return a.jwtSecret(ctx), nil
	})
	if err != nil || !parsed.Valid {
		return nil, false
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return nil, false
	}
	uidFloat, _ := claims["uid"].(float64)
	uid := int64(uidFloat)
	if uid <= 0 {
		return nil, false
	}
	u, err := a.db.GetUserByID(ctx, uid)
	if err != nil || u == nil || u.Disabled {
		return nil, false
	}
	return &UserClaims{
		UserID:      u.ID,
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Role:        u.Role,
	}, true
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (a *Auth) SetAuthCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   7 * 24 * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}

func (a *Auth) ClearAuthCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
}

type ctxKey string

const (
	ctxClaimsKey       ctxKey = "mooncast_claims"
	ctxVisitorKey      ctxKey = "mooncast_visitor"
	ctxInvalidTokenKey ctxKey = "mooncast_invalid_token"
)

func GetClaims(ctx context.Context) *UserClaims {
	c, _ := ctx.Value(ctxClaimsKey).(*UserClaims)
	return c
}

func GetVisitorID(ctx context.Context) string {
	v, _ := ctx.Value(ctxVisitorKey).(string)
	return v
}

func HadInvalidToken(ctx context.Context) bool {
	v, _ := ctx.Value(ctxInvalidTokenKey).(bool)
	return v
}

func (a *Auth) RotateJWTSecret(ctx context.Context) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	return a.db.SetSetting(ctx, "jwt_secret", hex.EncodeToString(b))
}

func (a *Auth) extractToken(r *http.Request) string {
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	if c, err := r.Cookie(authCookieName); err == nil {
		return c.Value
	}
	return ""
}

func (a *Auth) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		vid := ""
		if vc, err := r.Cookie(visitorCookieName); err == nil && strings.TrimSpace(vc.Value) != "" {
			vid = strings.TrimSpace(vc.Value)
		} else {
			vid = uuid.NewString()
			http.SetCookie(w, &http.Cookie{
				Name:     visitorCookieName,
				Value:    vid,
				Path:     "/",
				MaxAge:   30 * 24 * 3600,
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
				Secure:   isHTTPS(r),
			})
		}
		ctx = context.WithValue(ctx, ctxVisitorKey, vid)

		var claims *UserClaims
		if raw := a.extractToken(r); raw != "" {
			if c, ok := a.VerifyToken(ctx, raw); ok {
				claims = c
				ctx = context.WithValue(ctx, ctxClaimsKey, c)
			} else {
				ctx = context.WithValue(ctx, ctxInvalidTokenKey, true)
				if _, err := r.Cookie(authCookieName); err == nil {
					a.ClearAuthCookie(w, r)
				}
			}
		}
		actor := "guest"
		if claims != nil && claims.Username != "" {
			actor = claims.Username
		}
		ctx = logger.WithRequestActor(ctx, actor, resolvedClientIP(r))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *Auth) IsRequireLogin(ctx context.Context) bool {
	v, _ := a.db.GetSetting(ctx, "require_login")
	v = strings.TrimSpace(v)
	return v == "1" || strings.EqualFold(v, "true")
}

func (a *Auth) RequireLoginIfEnabled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetClaims(r.Context()) == nil && a.IsRequireLogin(r.Context()) {
			if HadInvalidToken(r.Context()) {
				if a.onSecurityBlock != nil {
					a.onSecurityBlock(resolvedClientIP(r), "guest", "session_expired", r.URL.Path, "method="+r.Method)
				}
				writeJSONError(w, http.StatusUnauthorized, "login_required", "登录凭证已失效，请重新登录（电视端请前往「设置」退出登录后重新扫码配对）")
				return
			}
			if a.onSecurityBlock != nil {
				a.onSecurityBlock(resolvedClientIP(r), "guest", "login_required", r.URL.Path, "method="+r.Method)
			}
			writeJSONError(w, http.StatusUnauthorized, "login_required", "管理员已开启强制登录访问，请先登录后使用")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Auth) RequireUser(next http.Handler) http.Handler {
	return a.OptionalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetClaims(r.Context()) == nil {
			msg := "请先登录后使用此功能"
			if HadInvalidToken(r.Context()) {
				msg = "登录凭证已失效，请重新登录（电视端请前往「设置」退出登录后重新扫码配对）"
			}
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", msg)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

func (a *Auth) RequireAdmin(next http.Handler) http.Handler {
	return a.OptionalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := GetClaims(r.Context())
		if claims == nil {
			msg := "请先使用管理员账号登录"
			if HadInvalidToken(r.Context()) {
				msg = "登录凭证已失效，请重新登录（电视端请前往「设置」退出登录后重新扫码配对）"
			}
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", msg)
			return
		}
		if claims.Role != "admin" {
			writeJSONError(w, http.StatusForbidden, "forbidden", "仅管理员有权访问系统配置与用户管理")
			return
		}
		next.ServeHTTP(w, r)
	}))
}
