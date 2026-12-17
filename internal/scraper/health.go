package scraper

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

type sourceHealth struct {
	mu      sync.Mutex
	config  [32]byte
	expires time.Time
	list    SourceList
}

func checkTMDB(ctx context.Context, settings map[string]string) string {
	if strings.TrimSpace(settings["tmdb_api_key"]) == "" {
		return "未配置 TMDB API Key"
	}
	client, _ := tmdbClient(settings)
	hits, err := client.Search(ctx, "Avatar", nil, "movie")
	if err != nil || len(hits) == 0 {
		return "TMDB 搜索失败，请检查密钥、地址或网络"
	}
	return ""
}

func (s *Service) Sources(ctx context.Context) SourceList {
	return s.CheckSources(ctx, false)
}

// CheckSources probes independently so an unrelated healthy service cannot mask a failed source.
func (s *Service) CheckSources(ctx context.Context, refresh bool) SourceList {
	settings, lang, _ := s.scraperSettings(ctx)
	cache := &s.health
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if s.db == nil {
		return SourceList{Order: []string{}, Sources: []SourceInfo{}}
	}
	config := sha256.Sum256([]byte(strings.Join([]string{
		settings["scraper_source_order"],
		settings["fnos_media_url"],
		settings["fnos_cookie"],
		settings["fnos_cloud_url"],
		settings["tmdb_api_key"],
		settings["tmdb_api_host"],
		settings["tmdb_image_host"],
		lang,
		settings["tmdb_proxy_url"],
	}, "\x00")))
	if !refresh && config == cache.config && time.Now().Before(cache.expires) {
		return cache.list
	}

	order := SourceOrder(settings["scraper_source_order"])
	list := SourceList{Order: order, HostKind: s.fn.HostKind(), LocalStatus: "disabled", DetailStatus: "disabled"}
	types := []string{"title", "imdb_id", "tmdb_id"}
	list.Sources = []SourceInfo{
		{ID: "fnos", KeywordTypes: types},
		{ID: "douban", KeywordTypes: []string{"title"}},
		{ID: "tmdb", KeywordTypes: types},
	}
	probe, cancel := context.WithTimeout(ctx, 6000*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for i := range list.Sources {
		src := &list.Sources[i]
		if !slices.Contains(order, src.ID) {
			src.Reason = "未启用"
			continue
		}
		wg.Go(func() {
			avail := false
			switch src.ID {
			case "fnos":
				status := s.fn.Check(probe, refresh)
				list.LocalStatus, list.DetailStatus = status.LocalStatus, status.DetailStatus
				src.Reason = status.Reason
				avail = status.Available
				if status.DetailErr != "" {
					s.logScraperError("probe", "fnos", "detail", errors.New(status.DetailErr))
				}
				if status.LocalErr != "" {
					s.logScraperError("probe", "fnos", "local", errors.New(status.LocalErr))
				}
			case "douban":
				hits, err := s.doubanHits(probe, "流浪地球", "movie")
				if err != nil {
					s.logScraperError("probe", "douban", "subject_suggest", err)
					src.Reason = "豆瓣搜索暂不可用"
				} else if len(hits) == 0 {
					s.logScraperError("probe", "douban", "subject_suggest", errors.New("empty suggest hits"))
					src.Reason = "豆瓣搜索暂不可用"
				} else {
					avail = true
				}
			case "tmdb":
				src.Reason = checkTMDB(probe, settings)
				avail = src.Reason == ""
			}
			src.Available = avail
		})
	}
	wg.Wait()
	if ctx.Err() == nil {
		cache.config = config
		cache.list = list
		cache.expires = time.Now().Add(30 * time.Second)
	}
	return list
}
