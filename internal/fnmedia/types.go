package fnmedia

import "time"

const (
	StatusOK   = "ok"
	StatusWarn = "warn"
	StatusFail = "fail"

	SettingEnabled      = "fnmedia_takeover_enabled"
	SettingMainSock     = "fnmedia_main_sock"
	SettingUpstreamSock = "fnmedia_upstream_sock"

	DefaultMainSock     = "/var/run/trim_media.sock"
	DefaultUpstreamSock = "/var/run/trim_media_mooncast_upstream.sock"
)

type CheckItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"` // "ok" | "warn" | "fail"
	Detail string `json:"detail"`
}

type EnvReport struct {
	Supported bool        `json:"supported"`
	CanEnable bool        `json:"can_enable"`
	Reason    string      `json:"reason,omitempty"`
	Owner     string      `json:"owner"` // "official" | "mooncast" | "third_party" | "none"
	Checks    []CheckItem `json:"checks"`
}

type StatusSnapshot struct {
	Enabled         bool             `json:"enabled"`
	Active          bool             `json:"active"`
	Supported       bool             `json:"supported"`
	CanEnable       bool             `json:"can_enable"`
	StatusText      string           `json:"status_text"`
	Reason          string           `json:"reason,omitempty"`
	Owner           string           `json:"owner"`
	EnabledAt       string           `json:"enabled_at,omitempty"`
	EnabledAtUnix   int64            `json:"enabled_at_unix,omitempty"`
	MainSockPath    string           `json:"main_sock_path"`
	UpstreamSock    string           `json:"upstream_sock_path"`
	InjectedCount   int              `json:"injected_count"`
	QualityStrategy string           `json:"quality_strategy"`
	LastResolveMs   int64            `json:"last_resolve_ms"`
	Checks          []CheckItem      `json:"checks"`
	Stats           map[string]int64 `json:"stats"`
	DiagnosticsText string           `json:"diagnostics_text"`
}

type SelfCheckResult struct {
	OK          bool     `json:"ok"`
	Keyword     string   `json:"keyword"`
	ElapsedMs   int64    `json:"elapsed_ms"`
	TotalCount  int      `json:"total_count"`
	OnlineCount int      `json:"online_count"`
	Samples     []string `json:"samples"`
	Message     string   `json:"message"`
}

type QualityStream struct {
	URL             string
	Resolution      string
	Format          string // "mp4" | "hls"
	ExpiresAt       time.Time
	OriginalURL     string
	OriginalHeaders map[string]string
	WebPlayable     bool
	DirectNoCookie  bool
}

type HotMediaItem struct {
	ID        string
	Title     string
	PosterURL string
	Rating    float64
	Remarks   string
	Year      string
	Subtitle  string
	MediaType string // "tv" | "movie"
}
