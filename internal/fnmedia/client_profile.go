package fnmedia

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const (
	ClientHarmony = "harmony"
	ClientTV      = "tv"
	ClientIOS     = "ios"
	ClientAndroid = "android"
	ClientWeb     = "web"
	ClientUnknown = "unknown"
)

type ClientProfile struct {
	Kind       string
	UA         string
	IsTV       bool
	IsMobile   bool
	IsWeb      bool
	IsIOS      bool
	IsHarmony  bool
	StrictCard bool
}

var oharWordRe = regexp.MustCompile(`(?i)\bohar\b`)

func containsCI(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func hasPrefixCI(s, prefix string) bool {
	return strings.HasPrefix(strings.ToLower(s), strings.ToLower(prefix))
}

func parseClientProfile(ua string) ClientProfile {
	p := ClientProfile{
		Kind: ClientUnknown,
		UA:   ua,
	}

	if containsCI(ua, "com.trim.media.ohar") ||
		containsCI(ua, "openharmony") ||
		containsCI(ua, "harmonyos") ||
		oharWordRe.MatchString(ua) {
		p.Kind = ClientHarmony
		p.IsMobile = true
		p.IsHarmony = true
		return p
	}

	if containsCI(ua, "com.trim.tv") ||
		containsCI(ua, "trim.tv") ||
		containsCI(ua, "com.fn.tv") ||
		containsCI(ua, "tvos") ||
		hasPrefixCI(ua, "fntv/") {
		p.Kind = ClientTV
		p.IsTV = true
		p.StrictCard = true
		return p
	}

	if containsCI(ua, "com.trim.media.ios") ||
		containsCI(ua, "iphone") ||
		containsCI(ua, "ipad") ||
		containsCI(ua, "alamofire") ||
		containsCI(ua, "avfoundation") ||
		containsCI(ua, "cfnetwork") {
		p.Kind = ClientIOS
		p.IsMobile = true
		p.IsIOS = true
		return p
	}

	if containsCI(ua, "trimemedia-web") {
		p.Kind = ClientWeb
		p.IsWeb = true
		return p
	}

	if containsCI(ua, "dalvik") ||
		containsCI(ua, "android") ||
		hasPrefixCI(ua, "okhttp") {
		p.Kind = ClientAndroid
		p.IsMobile = true
		return p
	}

	if containsCI(ua, "dart/") ||
		containsCI(ua, "flutter/") {
		p.Kind = ClientAndroid
		p.IsMobile = true
		return p
	}

	if containsCI(ua, "mozilla") {
		p.Kind = ClientWeb
		p.IsWeb = true
		return p
	}

	return p
}

func formatPlayLinkForClient(r *http.Request, relPath string) string {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return ""
	}
	if r == nil || !strings.HasPrefix(relPath, "/") {
		return relPath
	}

	if !parseClientProfile(r.UserAgent()).IsHarmony {
		return relPath
	}

	scheme := r.Header.Get("X-Forwarded-Proto")
	if scheme == "" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}

	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	if host == "" {
		return relPath
	}

	return scheme + "://" + host + relPath
}

func normalizeDetailForClient(obj any, ua string) any {
	if !parseClientProfile(ua).StrictCard {
		return obj
	}
	return normalizeDetailValue(obj)
}

func normalizeDetailValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			switch k {
			case "release_date", "air_date":
				out[k] = normalizeDate(anyToString(val))
			case "status":
				out[k] = "1"
			default:
				out[k] = normalizeDetailValue(val)
			}
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i, item := range x {
			normalized := normalizeDetailValue(item)
			if m, ok := normalized.(map[string]any); ok {
				out[i] = m
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeDetailValue(item)
		}
		return out
	default:
		return v
	}
}

func anyToString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
