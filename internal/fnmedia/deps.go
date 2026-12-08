package fnmedia

import (
	"context"
	"log/slog"
	"net/http"
)

// SearchCandidate represents a single Quark share item returned by MoonCast's search engine.
type SearchCandidate struct {
	URL          string
	Password     string
	Title        string
	Source       string
	Datetime     string
	Tags         []string
	Score        int
	EpisodeCount int
	Verified     bool
}

// ShareFile represents a video file inside a Quark share link.
type ShareFile struct {
	FID      string
	FileName string
	RelPath  string
	Size     int64
	IsVideo  bool
}

// SearchProvider queries MoonCast's PanSou search engine.
type SearchProvider interface {
	SearchQuarkForFnMedia(ctx context.Context, keyword string, limit int) ([]SearchCandidate, error)
}

// ShareInspector lists files inside a Quark share link (used for multi-episode TV series).
type ShareInspector interface {
	InspectShareForFnMedia(ctx context.Context, shareURL, passcode string) (title string, files []ShareFile, err error)
}

// Stream4KResolver transfers a share file into MoonCast's temporary preview pool and returns
// the highest available Quark TV transcoded stream (default 4K -> 2K -> super -> high, never original).
type Stream4KResolver interface {
	Resolve4K302ForFnMedia(ctx context.Context, shareURL, passcode, fileID, titleHint, mediaType string) (QualityStream, error)
}

// SettingsStore persists opt-in toggle state in MoonCast's SQLite settings table.
type SettingsStore interface {
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
}

// ChartProvider supplies hot poster wall items and proxied poster images from MoonCast's Douban service.
type ChartProvider interface {
	ListHotItemsForFnMedia(ctx context.Context) ([]HotMediaItem, error)
	ListTabItemsForFnMedia(ctx context.Context, tabID string) ([]HotMediaItem, error)
	ServePosterForFnMedia(w http.ResponseWriter, r *http.Request, rawURL string)
}

// Deps bundles all narrow interfaces required by the isolated fnmedia package.
type Deps struct {
	DataDir   string
	Settings  SettingsStore
	Search    SearchProvider
	Inspector ShareInspector
	Resolver  Stream4KResolver
	Chart     ChartProvider
	Logger    *slog.Logger
	EnvOpts   EnvOptions
}
