package fnmedia

import (
	"context"
	"encoding/json"
	"strings"
)

const (
	SettingConfigJSON = "fnmedia_config_json"
	VLibPrefix        = "mc-vlib-"
)

type DoubanChartDef struct {
	ID        string `json:"id"`
	GUID      string `json:"guid"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	DefaultOn bool   `json:"default_on"`
}

func AllDoubanChartDefs() []DoubanChartDef {
	return []DoubanChartDef{
		{ID: "tv_hot", GUID: "mc-vlib-tv_hot", Title: "📺 热播剧集", Category: "TV", DefaultOn: true},
		{ID: "movie_hot", GUID: "mc-vlib-movie_hot", Title: "🎬 热播电影", Category: "Movie", DefaultOn: true},
		{ID: "tv_animation", GUID: "mc-vlib-tv_animation", Title: "🌸 热门动漫", Category: "Mix", DefaultOn: true},
		{ID: "show_hot", GUID: "mc-vlib-show_hot", Title: "🎤 热播综艺", Category: "Mix", DefaultOn: true},
		{ID: "tv_chinese_best_weekly", GUID: "mc-vlib-tv_chinese_best_weekly", Title: "🏆 华语口碑剧", Category: "TV", DefaultOn: false},
		{ID: "tv_global_best_weekly", GUID: "mc-vlib-tv_global_best_weekly", Title: "🌍 全球口碑剧", Category: "TV", DefaultOn: false},
		{ID: "movie_weekly_best", GUID: "mc-vlib-movie_weekly_best", Title: "⭐ 一周口碑电影", Category: "Movie", DefaultOn: false},
		{ID: "tv_domestic", GUID: "mc-vlib-tv_domestic", Title: "国产剧", Category: "TV", DefaultOn: false},
		{ID: "tv_american", GUID: "mc-vlib-tv_american", Title: "欧美剧", Category: "TV", DefaultOn: false},
		{ID: "tv_japanese", GUID: "mc-vlib-tv_japanese", Title: "日剧", Category: "TV", DefaultOn: false},
		{ID: "tv_korean", GUID: "mc-vlib-tv_korean", Title: "韩剧", Category: "TV", DefaultOn: false},
		{ID: "tv_documentary", GUID: "mc-vlib-tv_documentary", Title: "🎥 纪录片", Category: "Mix", DefaultOn: false},
	}
}

func FindChartDefByGUID(guid string) (DoubanChartDef, bool) {
	g := strings.TrimSpace(guid)
	if g == VLibMoonCastGUID {
		return FindChartDefByID("tv_hot")
	}
	for _, def := range AllDoubanChartDefs() {
		if def.GUID == g {
			return def, true
		}
	}
	return DoubanChartDef{}, false
}

func FindChartDefByID(id string) (DoubanChartDef, bool) {
	id = strings.TrimSpace(id)
	for _, def := range AllDoubanChartDefs() {
		if def.ID == id {
			return def, true
		}
	}
	return DoubanChartDef{}, false
}

type FnMediaConfig struct {
	CoexistUpstream        bool     `json:"coexist_upstream"`
	EnabledChartLibs       []string `json:"enabled_chart_libs"`
	ChartRefreshHours      int      `json:"chart_refresh_hours"`
	EnableNativeFilter     bool     `json:"enable_native_filter"`
	SourceSelectMode       string   `json:"source_select_mode"`
	PreferDirectOriginal   bool     `json:"prefer_direct_original"`
	EnableHLSPrefetch      bool     `json:"enable_hls_prefetch"`
	AutoFallbackOnError    bool     `json:"auto_fallback_on_error"`
	ShortWaitSec           int      `json:"short_wait_sec"`
	SearchInjectEnabled    bool     `json:"search_inject_enabled"`
	SearchAggregateByMovie bool     `json:"search_aggregate_by_movie"`
	SearchOnlineFirst      bool     `json:"search_online_first"`
	MaxSourcesPerTitle     int      `json:"max_sources_per_title"`
	CustomNoiseKeywords    []string `json:"custom_noise_keywords"`
}

func defaultEnabledChartLibIDs() []string {
	ids := make([]string, 0, len(AllDoubanChartDefs()))
	for _, def := range AllDoubanChartDefs() {
		if def.DefaultOn {
			ids = append(ids, def.ID)
		}
	}
	return ids
}

func validChartLibIDSet() map[string]struct{} {
	set := make(map[string]struct{}, len(AllDoubanChartDefs()))
	for _, def := range AllDoubanChartDefs() {
		set[def.ID] = struct{}{}
	}
	return set
}

func filterValidChartLibIDs(ids []string) []string {
	valid := validChartLibIDSet()
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := valid[id]; !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func DefaultConfig() FnMediaConfig {
	return FnMediaConfig{
		CoexistUpstream:        false,
		EnabledChartLibs:       defaultEnabledChartLibIDs(),
		ChartRefreshHours:      2,
		EnableNativeFilter:     true,
		SourceSelectMode:       "inline",
		PreferDirectOriginal:   true,
		EnableHLSPrefetch:      true,
		AutoFallbackOnError:    true,
		ShortWaitSec:           15,
		SearchInjectEnabled:    true,
		SearchAggregateByMovie: true,
		SearchOnlineFirst:      true,
		MaxSourcesPerTitle:     6,
		CustomNoiseKeywords:    []string{},
	}
}

func NormalizeConfig(cfg FnMediaConfig) FnMediaConfig {
	def := DefaultConfig()

	if cfg.ChartRefreshHours < 1 || cfg.ChartRefreshHours > 24 {
		cfg.ChartRefreshHours = def.ChartRefreshHours
	}
	if cfg.ShortWaitSec < 3 || cfg.ShortWaitSec > 30 {
		cfg.ShortWaitSec = def.ShortWaitSec
	}
	if cfg.MaxSourcesPerTitle < 1 || cfg.MaxSourcesPerTitle > 12 {
		cfg.MaxSourcesPerTitle = def.MaxSourcesPerTitle
	}

	mode := strings.TrimSpace(cfg.SourceSelectMode)
	if mode != "inline" && mode != "folder" {
		cfg.SourceSelectMode = def.SourceSelectMode
	} else {
		cfg.SourceSelectMode = mode
	}

	if cfg.EnabledChartLibs == nil {
		cfg.EnabledChartLibs = append([]string(nil), def.EnabledChartLibs...)
	} else {
		cfg.EnabledChartLibs = filterValidChartLibIDs(cfg.EnabledChartLibs)
	}

	if cfg.CustomNoiseKeywords == nil {
		cfg.CustomNoiseKeywords = []string{}
	} else {
		kw := make([]string, 0, len(cfg.CustomNoiseKeywords))
		for _, raw := range cfg.CustomNoiseKeywords {
			s := strings.TrimSpace(raw)
			if s != "" {
				kw = append(kw, s)
			}
		}
		cfg.CustomNoiseKeywords = kw
	}

	return cfg
}

func LoadConfig(ctx context.Context, store SettingsStore) FnMediaConfig {
	if store == nil {
		return DefaultConfig()
	}
	raw, err := store.GetSetting(ctx, SettingConfigJSON)
	if err != nil || strings.TrimSpace(raw) == "" {
		return DefaultConfig()
	}
	var cfg FnMediaConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultConfig()
	}
	return NormalizeConfig(cfg)
}

func SaveConfig(ctx context.Context, store SettingsStore, cfg FnMediaConfig) (FnMediaConfig, error) {
	cfg = NormalizeConfig(cfg)
	if store == nil {
		return cfg, nil
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := store.SetSetting(ctx, SettingConfigJSON, string(data)); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func EnabledChartDefs(cfg FnMediaConfig) []DoubanChartDef {
	cfg = NormalizeConfig(cfg)
	out := make([]DoubanChartDef, 0, len(cfg.EnabledChartLibs))
	for _, id := range cfg.EnabledChartLibs {
		if def, ok := FindChartDefByID(id); ok {
			out = append(out, def)
		}
	}
	return out
}
