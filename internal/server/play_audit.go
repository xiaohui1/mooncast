package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mooncast/internal/quark"
)

const (
	playAuditMetaTTL   = 8 * time.Hour
	playAuditDedupTTL  = 60 * time.Second
	playAuditCacheCap  = 2048
)

type playAuditMeta struct {
	Title      string
	FileName   string
	ShareURL   string
	SharePwdID string
	SourceType string
	Username   string
	ClientType string
	UpdatedAt  time.Time
}

type playAuditTracker struct {
	mu    sync.Mutex
	metas map[string]playAuditMeta
	dedup map[string]time.Time
}

func (h *Handler) auditTracker() *playAuditTracker {
	h.playAuditOnce.Do(func() {
		h.playAudit = &playAuditTracker{
			metas: make(map[string]playAuditMeta),
			dedup: make(map[string]time.Time),
		}
	})
	return h.playAudit
}

func isNativePlaybackClient(clientType string) bool {
	switch strings.ToLower(strings.TrimSpace(clientType)) {
	case "apk", "android", "tv", "desktop":
		return true
	default:
		return false
	}
}

func (h *Handler) rememberPlayMeta(fid string, patch playAuditMeta) {
	fid = strings.TrimSpace(fid)
	if fid == "" {
		return
	}
	t := h.auditTracker()
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.metas) >= playAuditCacheCap {
		for k, v := range t.metas {
			if now.Sub(v.UpdatedAt) > playAuditMetaTTL {
				delete(t.metas, k)
			}
		}
	}
	cur := t.metas[fid]
	if s := strings.TrimSpace(patch.Title); s != "" {
		cur.Title = s
	}
	if s := strings.TrimSpace(patch.FileName); s != "" {
		cur.FileName = s
	}
	if s := strings.TrimSpace(patch.ShareURL); s != "" {
		cur.ShareURL = s
	}
	if s := strings.TrimSpace(patch.SharePwdID); s != "" {
		cur.SharePwdID = s
	}
	if s := strings.TrimSpace(patch.SourceType); s != "" {
		cur.SourceType = s
	}
	if s := strings.TrimSpace(patch.Username); s != "" && (cur.Username == "" || s != "guest") {
		cur.Username = s
	}
	if s := strings.TrimSpace(patch.ClientType); s != "" {
		cur.ClientType = s
	}
	cur.UpdatedAt = now
	t.metas[fid] = cur
}

func (h *Handler) resolvePlayAuditMeta(ctx context.Context, fid string) playAuditMeta {
	fid = strings.TrimSpace(fid)
	if fid == "" {
		return playAuditMeta{}
	}
	t := h.auditTracker()
	t.mu.Lock()
	meta, ok := t.metas[fid]
	t.mu.Unlock()
	if ok && time.Since(meta.UpdatedAt) > playAuditMetaTTL {
		meta = playAuditMeta{}
		ok = false
	}

	if (!ok || (meta.Title == "" && meta.FileName == "")) && h.db != nil {
		title, fileName, shareURL, srcType := h.db.LookupPlaySourceByFID(ctx, fid)
		if title != "" || fileName != "" || shareURL != "" || srcType != "" {
			h.rememberPlayMeta(fid, playAuditMeta{
				Title:      title,
				FileName:   fileName,
				ShareURL:   shareURL,
				SourceType: srcType,
			})
			t.mu.Lock()
			meta = t.metas[fid]
			t.mu.Unlock()
		}
	}
	return meta
}

func (t *playAuditTracker) allowLog(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if prev, ok := t.dedup[key]; ok && now.Sub(prev) < playAuditDedupTTL {
		return false
	}
	if len(t.dedup) >= playAuditCacheCap {
		for k, ts := range t.dedup {
			if now.Sub(ts) >= playAuditDedupTTL {
				delete(t.dedup, k)
			}
		}
	}
	t.dedup[key] = now
	return true
}

func (h *Handler) optionalRequestUsername(r *http.Request) string {
	if r == nil {
		return ""
	}
	if claims := GetClaims(r.Context()); claims != nil && strings.TrimSpace(claims.Username) != "" {
		return strings.TrimSpace(claims.Username)
	}
	if h.auth != nil {
		if raw := h.auth.extractToken(r); raw != "" {
			if claims, ok := h.auth.VerifyToken(r.Context(), raw); ok && claims != nil {
				return strings.TrimSpace(claims.Username)
			}
		}
	}
	return ""
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func formatShareShort(shareURL, pwdID string) string {
	raw := strings.TrimSpace(shareURL)
	if raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Host != "" {
			p := strings.Trim(u.Path, "/")
			if parts := strings.Split(p, "/"); len(parts) >= 2 && parts[0] == "s" {
				return u.Host + "/s/" + parts[1]
			}
			if p != "" {
				return u.Host + "/" + p
			}
			return u.Host
		}
	}
	if id := strings.TrimSpace(pwdID); id != "" {
		return "pan.quark.cn/s/" + id
	}
	return ""
}

func formatPlaySubject(title, fileName, fid string) string {
	title = strings.TrimSpace(title)
	fileName = strings.TrimSpace(fileName)
	switch {
	case title != "" && fileName != "" && !strings.Contains(title, fileName):
		return fmt.Sprintf("《%s》 %s", title, fileName)
	case title != "":
		return fmt.Sprintf("《%s》", title)
	case fileName != "":
		return fileName
	case len(fid) > 8:
		return fid[:8]
	default:
		return fid
	}
}

func formatPlayClientLabel(client string) string {
	switch strings.ToLower(strings.TrimSpace(client)) {
	case "apk", "android":
		return "安卓端"
	case "tv":
		return "TV端"
	case "desktop":
		return "桌面端"
	case "web", "":
		return "网页端"
	default:
		return strings.TrimSpace(client)
	}
}

func hasNativeDirectOriginal(res *quark.PlayResponse) bool {
	return res != nil && res.Original != nil && strings.TrimSpace(res.Original.DirectURL) != ""
}

func buildNativeStreamRoute(res *quark.PlayResponse) quark.StreamRouteInfo {
	if res == nil {
		return quark.StreamRouteInfo{LinkKind: "直连", DetailKind: "客户端直连"}
	}
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(res.Container)), ".")
	if ext == "" && res.FileName != "" {
		ext = strings.TrimPrefix(strings.ToLower(filepath.Ext(res.FileName)), ".")
	}
	if res.Original != nil && (strings.EqualFold(res.RecommendedMode, "original") || len(res.Transcodes) == 0) {
		detail := "免Cookie 302原画"
		host := ""
		if strings.TrimSpace(res.Original.DirectURL) != "" {
			detail = "PC带Cookie原画"
			if u, err := url.Parse(strings.TrimSpace(res.Original.DirectURL)); err == nil {
				host = u.Hostname()
			}
		}
		return quark.StreamRouteInfo{
			LinkKind:   "直连",
			DetailKind: detail,
			Resolution: "original",
			Format:     ext,
			TargetHost: host,
		}
	}
	if len(res.Transcodes) > 0 {
		chosen := res.Transcodes[0]
		for _, tr := range res.Transcodes {
			if tr.Resolution == res.RecommendedRes {
				chosen = tr
				break
			}
		}
		fmtTag := strings.ToLower(strings.TrimSpace(chosen.Format))
		if strings.Contains(fmtTag, "mp4") {
			fmtTag = "mp4"
		}
		host := ""
		if u, err := url.Parse(strings.TrimSpace(chosen.URL)); err == nil {
			host = u.Hostname()
		}
		return quark.StreamRouteInfo{
			LinkKind:   "直连",
			DetailKind: "302 转码",
			Resolution: chosen.Resolution,
			Format:     fmtTag,
			TargetHost: host,
		}
	}
	return quark.StreamRouteInfo{
		LinkKind:   "直连",
		DetailKind: "客户端直连",
		Resolution: res.RecommendedRes,
		Format:     ext,
	}
}

func (h *Handler) recordPlaybackLog(r *http.Request, fid, explicitUser, explicitClient string, route quark.StreamRouteInfo) {
	if h == nil || h.logMgr == nil || fid == "" {
		return
	}
	if r != nil && r.Method == http.MethodHead {
		return
	}
	ctx := context.Background()
	ip := ""
	if r != nil {
		ctx = r.Context()
		ip = clientIPOf(r)
	}

	meta := h.resolvePlayAuditMeta(ctx, fid)
	user := strings.TrimSpace(explicitUser)
	if user == "" {
		user = h.optionalRequestUsername(r)
	}
	if user == "" {
		user = strings.TrimSpace(meta.Username)
	}
	if user == "" {
		user = "guest"
	}

	client := strings.TrimSpace(explicitClient)
	if client == "" {
		client = strings.TrimSpace(meta.ClientType)
	}
	if client == "" {
		client = "web"
	}

	dedupKey := strings.Join([]string{user, ip, fid, route.Resolution, route.LinkKind, route.DetailKind}, "|")
	if !h.auditTracker().allowLog(dedupKey, time.Now()) {
		return
	}

	subject := formatPlaySubject(meta.Title, meta.FileName, fid)
	titleLine := fmt.Sprintf("[%s · %s · %s] %s", formatPlayClientLabel(client), route.LinkKind, route.DetailKind, subject)

	parts := []string{"链路=" + route.LinkKind}
	if route.Resolution != "" {
		parts = append(parts, "清晰度="+route.Resolution)
	}
	if route.Format != "" {
		parts = append(parts, "格式="+route.Format)
	}
	parts = append(parts, "端="+client)
	if meta.SourceType != "" {
		parts = append(parts, "来源="+meta.SourceType)
	}
	if shareShort := formatShareShort(meta.ShareURL, meta.SharePwdID); shareShort != "" {
		parts = append(parts, "分享="+shareShort)
	}
	if route.TargetHost != "" {
		parts = append(parts, "节点="+route.TargetHost)
	}
	parts = append(parts, "fid="+fid)
	if ip != "" {
		parts = append(parts, "ip="+ip)
	}
	h.logMgr.LogAction("播放记录", user, titleLine, strings.Join(parts, " "))
}
