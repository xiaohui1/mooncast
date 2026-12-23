package quark

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"mooncast/internal/database"
	"mooncast/internal/domain"
)

type TVStatus struct {
	Bound               bool   `json:"bound"`
	DeviceID            string `json:"device_id"`
	TVUID               string `json:"tv_uid"`
	TVNickname          string `json:"tv_nickname"`
	PreferredResolution string `json:"preferred_resolution"`
	AllowDolby          bool   `json:"allow_dolby"`
	OriginalStreamMode  string `json:"original_stream_mode"`
	TokenExpiresAt      int64  `json:"token_expires_at"`
}

type qrBindSession struct {
	client    *TVClient
	createdAt time.Time
}

type TVService struct {
	db       *database.DB
	log      *slog.Logger
	cb       *CircuitBreaker
	mu       sync.Mutex
	client   *TVClient
	sessions map[string]*qrBindSession
}

func (s *TVService) SetCircuitBreaker(cb *CircuitBreaker) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cb = cb
	if s.client != nil {
		s.client.SetCircuitBreaker(cb)
	}
	s.mu.Unlock()
}

func NewTVService(db *database.DB, log *slog.Logger) *TVService {
	return &TVService{
		db:       db,
		log:      log,
		sessions: make(map[string]*qrBindSession),
	}
}

func (s *TVService) loadConfig(ctx context.Context) (deviceID, refreshTok, accessTok string, expiresAt time.Time, pref StreamingPreference, uid, nick string, err error) {
	settings, err := s.db.GetAllSettings(ctx)
	if err != nil {
		return
	}
	deviceID = strings.TrimSpace(settings["quarktv_device_id"])
	refreshTok = strings.TrimSpace(settings["quarktv_refresh_token"])
	accessTok = strings.TrimSpace(settings["quarktv_access_token"])
	if exp, perr := strconv.ParseInt(strings.TrimSpace(settings["quarktv_token_expires_at"]), 10, 64); perr == nil && exp > 0 {
		expiresAt = time.Unix(exp, 0)
	}
	res := domain.NormalizeQuarkTVResolution(settings["quarktv_preferred_resolution"])
	dolby := settings["quarktv_allow_dolby"] == "1" || strings.EqualFold(settings["quarktv_allow_dolby"], "true")
	pref = StreamingPreference{PreferredResolution: res, AllowDolby: dolby}
	uid = settings["quarktv_uid"]
	nick = settings["quarktv_nickname"]
	return
}

func (s *TVService) GetStatus(ctx context.Context) (*TVStatus, error) {
	devID, ref, _, exp, pref, uid, nick, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	origMode, _ := s.db.GetSetting(ctx, "original_stream_mode")
	return &TVStatus{
		Bound:               ref != "",
		DeviceID:            devID,
		TVUID:               uid,
		TVNickname:          nick,
		PreferredResolution: pref.PreferredResolution,
		AllowDolby:          pref.AllowDolby,
		OriginalStreamMode:  NormalizeOriginalStreamMode(origMode),
		TokenExpiresAt:      exp.Unix(),
	}, nil
}

func (s *TVService) UpdatePreferences(ctx context.Context, resolution string, allowDolby bool) error {
	norm := domain.NormalizeQuarkTVResolution(resolution)
	dolby := "0"
	if allowDolby {
		dolby = "1"
	}
	return s.db.SetSettingsBatch(ctx, map[string]string{
		"quarktv_preferred_resolution": norm,
		"quarktv_allow_dolby":          dolby,
	})
}

func (s *TVService) ClearCredentials(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.client != nil {
		s.client.Close()
		s.client = nil
	}
	for k, sess := range s.sessions {
		if sess != nil && sess.client != nil {
			sess.client.Close()
		}
		delete(s.sessions, k)
	}
	s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	return s.db.SetSettingsBatch(ctx, map[string]string{
		"quarktv_refresh_token":    "",
		"quarktv_access_token":     "",
		"quarktv_token_expires_at": "0",
		"quarktv_uid":              "",
		"quarktv_nickname":         "",
	})
}

func (s *TVService) ensureClient(ctx context.Context) (c *TVClient, devID, ref, acc string, pref StreamingPreference, err error) {
	var exp time.Time
	devID, ref, acc, exp, pref, _, _, err = s.loadConfig(ctx)
	if err != nil {
		return nil, "", "", "", StreamingPreference{}, err
	}
	if ref == "" && acc == "" {
		return nil, "", "", "", StreamingPreference{}, domain.Errorf(domain.CodeValidation, "未绑定夸克 TV 4K 凭证")
	}

	s.mu.Lock()
	if s.client == nil {
		s.client = NewTVClient(devID, ref, acc, exp)
		s.client.SetLogger(s.log)
		s.client.SetCircuitBreaker(s.cb)
	}
	c = s.client
	s.mu.Unlock()
	return c, devID, ref, acc, pref, nil
}

func (s *TVService) persistClientSnapshot(ctx context.Context, c *TVClient, oldDev, oldRef, oldAcc string) {
	if c == nil {
		return
	}
	newDev, newRef, newAcc, newExp := c.Snapshot()
	if newDev != oldDev || newRef != oldRef || newAcc != oldAcc {
		_ = s.db.SetSettingsBatch(ctx, map[string]string{
			"quarktv_device_id":        newDev,
			"quarktv_refresh_token":    newRef,
			"quarktv_access_token":     newAcc,
			"quarktv_token_expires_at": strconv.FormatInt(newExp.Unix(), 10),
		})
	}
}

func (s *TVService) ResolveQualities(ctx context.Context, fid string) ([]StreamingQuality, *streamingResult, error) {
	c, devID, ref, acc, pref, err := s.ensureClient(ctx)
	if err != nil {
		return nil, nil, err
	}

	qualities, best, err := c.ListStreamingQualities(ctx, fid, pref)
	s.persistClientSnapshot(ctx, c, devID, ref, acc)
	if err != nil {
		return nil, nil, err
	}
	return qualities, best, nil
}

func (s *TVService) ResolveOriginalDownload(ctx context.Context, fid string) (*domain.DownloadInfo, error) {
	c, devID, ref, acc, _, err := s.ensureClient(ctx)
	if err != nil {
		return nil, err
	}

	info, err := c.ResolveOriginalDownload(ctx, fid)
	s.persistClientSnapshot(ctx, c, devID, ref, acc)
	if err != nil {
		return nil, err
	}
	return info, nil
}

type QRStartResult struct {
	Token   string `json:"token"`
	QRImage string `json:"qr_image"`
}

func normalizeQuarkTVQRImage(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", domain.Errorf(domain.CodeDriverError, "夸克 TV 未返回二维码")
	}
	if strings.HasPrefix(trimmed, "data:image/") {
		return trimmed, nil
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		pngBytes, err := qrcode.Encode(trimmed, qrcode.Medium, 256)
		if err != nil {
			return "", err
		}
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes), nil
	}

	cleanB64 := strings.NewReplacer("\r", "", "\n", "", " ", "").Replace(trimmed)
	if decoded, err := base64.StdEncoding.DecodeString(cleanB64); err == nil && len(decoded) > 8 {
		if bytes.HasPrefix(decoded, []byte{0x89, 'P', 'N', 'G'}) {
			return "data:image/png;base64," + cleanB64, nil
		}
		if bytes.HasPrefix(decoded, []byte{0xff, 0xd8}) {
			return "data:image/jpeg;base64," + cleanB64, nil
		}
	}

	pngBytes, err := qrcode.Encode(trimmed, qrcode.Medium, 256)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes), nil
}

func (s *TVService) StartQRBind(ctx context.Context) (*QRStartResult, error) {
	existingDevID, _, _, _, _, _, _, _ := s.loadConfig(ctx)
	c := NewTVClient(existingDevID, "", "", time.Time{})
	c.SetLogger(s.log)
	if existingDevID == "" {
		did, _, _, _ := c.Snapshot()
		if did != "" {
			_ = s.db.SetSetting(ctx, "quarktv_device_id", did)
		}
	}

	qrData, err := c.startQR(ctx)
	if err != nil {
		c.Close()
		return nil, err
	}
	qrImg, err := normalizeQuarkTVQRImage(qrData)
	if err != nil {
		c.Close()
		return nil, err
	}

	b := make([]byte, 16)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)

	s.mu.Lock()
	for k, v := range s.sessions {
		if time.Since(v.createdAt) > 6*time.Minute {
			v.client.Close()
			delete(s.sessions, k)
		}
	}
	s.sessions[tok] = &qrBindSession{client: c, createdAt: time.Now()}
	s.mu.Unlock()

	return &QRStartResult{
		Token:   tok,
		QRImage: qrImg,
	}, nil
}

type QRPollResult struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

func (s *TVService) PollQRBind(ctx context.Context, tok string) (*QRPollResult, error) {
	s.mu.Lock()
	sess := s.sessions[tok]
	s.mu.Unlock()
	if sess == nil || time.Since(sess.createdAt) > 5*time.Minute {
		return &QRPollResult{Status: "expired", Message: "二维码已过期，请重新获取"}, nil
	}
	code, err := sess.client.pollCode(ctx)
	if err != nil {
		return &QRPollResult{Status: "failed", Message: err.Error()}, nil
	}
	if code == "" {
		return &QRPollResult{Status: "waiting"}, nil
	}
	if err := sess.client.bind(ctx, code); err != nil {
		return &QRPollResult{Status: "failed", Message: err.Error()}, nil
	}
	uid, nick, _, _ := sess.client.userInfo(ctx)
	devID, ref, acc, exp := sess.client.Snapshot()
	_ = s.db.SetSettingsBatch(ctx, map[string]string{
		"quarktv_device_id":        devID,
		"quarktv_refresh_token":    ref,
		"quarktv_access_token":     acc,
		"quarktv_token_expires_at": strconv.FormatInt(exp.Unix(), 10),
		"quarktv_uid":              uid,
		"quarktv_nickname":         nick,
	})
	s.mu.Lock()
	if s.client != nil {
		s.client.Close()
	}
	sess.client.SetCircuitBreaker(s.cb)
	s.client = sess.client
	cb := s.cb
	delete(s.sessions, tok)
	s.mu.Unlock()
	if cb != nil {
		cb.Reset("tv_rebound")
	}
	return &QRPollResult{Status: "confirmed", Message: "夸克 TV 绑定成功"}, nil
}
