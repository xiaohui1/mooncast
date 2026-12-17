package scraper

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"mooncast/internal/httpx"
	"mooncast/internal/scraper/fnos"
)

type selectionKey struct {
	User                   int64
	Source, ID, Type, Lang string
}
type cachedCandidate struct {
	hit          Candidate
	expires      time.Time
	detail       *ScrapedMetadata
	thumbnail    string
	thumbPath    string
	thumbChecked bool
}
type candidateCache struct {
	mu      sync.Mutex
	entries map[selectionKey]*cachedCandidate
	images  singleflight.Group
}

func (c *candidateCache) remember(user int64, lang string, hits []Candidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[selectionKey]*cachedCandidate)
	}
	now := time.Now()
	for key, entry := range c.entries {
		if now.After(entry.expires) {
			delete(c.entries, key)
		}
	}
	for i := range hits {
		hit := &hits[i]
		key := selectionKey{user, hit.Source, hit.SourceID, hit.MediaType, lang}
		if len(c.entries) >= 2048 {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
		entry := &cachedCandidate{hit: *hit, expires: now.Add(10 * time.Minute)}
		if hit.image != "" {
			entry.thumbnail = rand.Text()
			hit.PosterPath = "/api/v1/scraper/thumb/" + entry.thumbnail
			hit.PosterURL = hit.PosterPath
		}
		c.entries[key] = entry
	}
}

func (s *Service) Thumbnail(ctx context.Context, token string) string {
	var hit Candidate
	var cachedThumb string
	var thumbChecked bool
	var cachedDetail *ScrapedMetadata
	s.candidates.mu.Lock()
	for _, entry := range s.candidates.entries {
		if token != "" && entry.thumbnail == token && time.Now().Before(entry.expires) {
			hit = entry.hit
			cachedThumb = entry.thumbPath
			thumbChecked = entry.thumbChecked
			cachedDetail = entry.detail
			break
		}
	}
	s.candidates.mu.Unlock()
	if cachedDetail != nil && cachedDetail.PosterPath != "" && s.IsPosterFilePresent(cachedDetail.PosterPath) {
		return cachedDetail.PosterPath
	}
	if cachedThumb != "" && s.IsPosterFilePresent(cachedThumb) {
		return cachedThumb
	}
	if thumbChecked && cachedThumb == "" {
		return ""
	}
	var resolved string
	if hit.image != "" {
		resolved = s.localImage(ctx, hit, "w342", hit.image)
	}
	if resolved == "" && hit.Source == "fnos" && strings.TrimSpace(hit.Title) != "" {
		resolved = s.fallbackThumbByOrder(ctx, hit)
	}
	if resolved != "" || ctx.Err() == nil {
		s.candidates.mu.Lock()
		for _, entry := range s.candidates.entries {
			if entry.thumbnail == token {
				entry.thumbChecked = true
				entry.thumbPath = resolved
				break
			}
		}
		s.candidates.mu.Unlock()
	}
	return resolved
}

func (s *Service) ResolveSelection(ctx context.Context, user int64, source, id, mt string) (*ScrapedMetadata, error) {
	settings, lang, _ := s.scraperSettings(ctx)
	if !slices.Contains(SourceOrder(settings["scraper_source_order"]), source) {
		return nil, ErrUnavailable
	}
	key := selectionKey{user, source, id, mt, lang}
	c := &s.candidates
	c.mu.Lock()
	entry := c.entries[key]
	if entry == nil || time.Now().After(entry.expires) {
		c.mu.Unlock()
		return nil, ErrExpired
	}
	cached := entry.detail
	c.mu.Unlock()
	if cached != nil && (cached.PosterPath == "" || s.IsPosterFilePresent(cached.PosterPath)) && (cached.BackdropPath == "" || s.IsPosterFilePresent(cached.BackdropPath)) {
		if cached.PosterPath != "" {
			copy := *cached
			return &copy, nil
		}
	}
	meta, err := s.resolve(ctx, entry.hit)
	if err != nil {
		return nil, err
	}
	copy := *meta
	c.mu.Lock()
	entry.detail = &copy
	c.mu.Unlock()
	return meta, nil
}

func imageKey(source, mt, id, size, link string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + link))
	return fmt.Sprintf("%s_%s_%s_%x", source, mt, size, sum[:16])
}

func (s *Service) localImage(ctx context.Context, h Candidate, size, link string) string {
	if link == "" {
		return ""
	}
	name := imageKey(h.Source, h.MediaType, h.SourceID, size, link)
	if h.Source == "douban" {
		rawU := rawDoubanPosterURL(link)
		if rawU == "" {
			return ""
		}
		file, err := s.downloadURLPoster(ctx, s.doubanHTTPClient(), rawU, name)
		if err != nil || file == "" {
			if err != nil {
				s.logScraperError("image", h.Source, h.SourceID, err)
			}
			return ""
		}
		return "/api/v1/posters/" + file
	}
	result, err, _ := s.candidates.images.Do(name, func() (any, error) {
		file := name + ".jpg"
		path := filepath.Join(s.dataDir, "posters", file)
		if httpx.IsValidImageFile(path) {
			return file, nil
		}
		var data []byte
		var err error
		if h.Source == "fnos" {
			data, err = s.fn.FetchImage(ctx, link)
		} else {
			client, _ := s.newClient(ctx)
			data, err = client.DownloadImage(ctx, link, size)
		}
		if err != nil {
			if h.Source != "fnos" || !errors.Is(err, fnos.ErrImageNotFound) {
				s.logScraperError("image", h.Source, h.SourceID, err)
			}
			return "", ErrUnavailable
		}
		if len(data) > 12<<20 || !httpx.IsValidImageBytes(data) {
			s.logScraperError("image", h.Source, h.SourceID, fmt.Errorf("invalid image payload (%d bytes)", len(data)))
			return "", ErrUnavailable
		}
		return file, httpx.WriteFileAtomic(path, data, 0600)
	})
	if err != nil {
		return ""
	}
	return "/api/v1/posters/" + result.(string)
}

func parseFnosTMDBID(sourceID string) int {
	trimmed := strings.TrimSpace(sourceID)
	if !strings.HasPrefix(trimmed, "tm") {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimPrefix(trimmed, "tm"))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func (s *Service) fillPosterFromTMDB(ctx context.Context, mt, title, origTitle, year string, tid int, size string, needBackdrop bool) (posterPath, backdropPath string, matchedID int) {
	client, key := s.newClient(ctx)
	if key == "" {
		return "", "", 0
	}
	if mt != "tv" {
		mt = "movie"
	}
	// 1. 优先按明确 TMDB ID 查详情；无 ID 时按片名+年份精准检索
	if tid > 0 {
		if raw, err := client.Lookup(ctx, strconv.Itoa(tid), mt); err == nil {
			tmdbMeta := decodeDetail(raw, mt)
			if tmdbMeta != nil && tmdbMeta.TMDBID == tid &&
				(title == "" || strings.EqualFold(tmdbMeta.Title, title) ||
					(origTitle != "" && strings.EqualFold(tmdbMeta.OriginalTitle, origTitle)) ||
					(year != "" && tmdbMeta.Year == year)) {
				cand := Candidate{SourceID: strconv.Itoa(tid), TMDBSearchHit: TMDBSearchHit{Source: "tmdb", MediaType: mt}}
				if tmdbMeta.PosterPath != "" {
					posterPath = s.localImage(ctx, cand, size, tmdbMeta.PosterPath)
				}
				if needBackdrop && tmdbMeta.BackdropPath != "" {
					backdropPath = s.localImage(ctx, cand, "w1280", tmdbMeta.BackdropPath)
				}
				if posterPath != "" || backdropPath != "" {
					return posterPath, backdropPath, tid
				}
			}
		}
	}
	if strings.TrimSpace(title) == "" {
		return "", "", 0
	}
	var yearPtr *int
	if y, err := strconv.Atoi(strings.TrimSpace(year)); err == nil && y > 0 {
		yearPtr = &y
	}
	raws, err := client.Search(ctx, title, yearPtr, mt)
	if (err != nil || len(raws) == 0) && yearPtr != nil {
		raws, err = client.Search(ctx, title, nil, mt)
	}
	if err != nil || len(raws) == 0 {
		return "", "", 0
	}
	// 严格校验片名与年份完全匹配，宁可保持空图也不将不相干作品的海报张冠李戴。
	for _, raw := range raws {
		var fields map[string]any
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		hit := decodeHit(fields, mt)
		if hit.TMDBID <= 0 || strField(fields, "poster_path") == "" {
			continue
		}
		hit.PosterURL = strField(fields, "poster_path")
		if strings.EqualFold(strings.TrimSpace(hit.Title), strings.TrimSpace(title)) ||
			(origTitle != "" && strings.EqualFold(strings.TrimSpace(hit.OriginalTitle), strings.TrimSpace(origTitle))) {
			if year == "" || hit.Year == "" || hit.Year == year {
				cand := Candidate{SourceID: strconv.Itoa(hit.TMDBID), TMDBSearchHit: TMDBSearchHit{Source: "tmdb", MediaType: mt}}
				if p := s.localImage(ctx, cand, size, hit.PosterURL); p != "" {
					return p, "", hit.TMDBID
				}
			}
		}
	}
	return "", "", 0
}

func (s *Service) fillPosterFromDouban(ctx context.Context, sourceKey, mt, title, year string, doubanID int, size string) string {
	if doubanID > 0 {
		if dm := s.doubanDetail(ctx, strconv.Itoa(doubanID), mt, title, year, "", false); dm != nil && dm.PosterPath != "" {
			return dm.PosterPath
		}
	}
	if strings.TrimSpace(title) == "" {
		return ""
	}
	hits, err := s.doubanHits(ctx, title, mt)
	if err != nil || len(hits) == 0 {
		return ""
	}
	for _, dh := range hits {
		rawU := rawDoubanPosterURL(dh.PosterURL)
		if rawU == "" {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(dh.Title), strings.TrimSpace(title)) {
			continue
		}
		if year != "" && dh.Year != "" && year != dh.Year {
			continue
		}
		if fn, derr := s.downloadURLPoster(ctx, s.doubanHTTPClient(), rawU, imageKey("fnos", mt, sourceKey, size+"_douban", rawU)); derr == nil && fn != "" {
			return "/api/v1/posters/" + fn
		}
	}
	return ""
}

func (s *Service) fallbackThumbByOrder(ctx context.Context, h Candidate) string {
	sfKey := fmt.Sprintf("thumb_fb:%s:%s:%s", h.Source, h.MediaType, h.SourceID)
	res, err, _ := s.candidates.images.Do(sfKey, func() (any, error) {
		sub, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		list := s.Sources(sub)
		for _, id := range list.Order {
			if id == "fnos" || !list.enabled(id, "title") || sub.Err() != nil {
				continue
			}
			switch id {
			case "tmdb":
				tid := parseFnosTMDBID(h.SourceID)
				if p, _, _ := s.fillPosterFromTMDB(sub, h.MediaType, h.Title, h.OriginalTitle, h.Year, tid, "w342", false); p != "" {
					return p, nil
				}
			case "douban":
				if p := s.fillPosterFromDouban(sub, h.SourceID, h.MediaType, h.Title, h.Year, 0, "w342"); p != "" {
					return p, nil
				}
			}
		}
		return "", nil
	})
	if err != nil {
		return ""
	}
	p, _ := res.(string)
	return p
}

func (s *Service) fallbackPosterForFnos(ctx context.Context, h Candidate, m *ScrapedMetadata, doubanID int) {
	if m == nil {
		return
	}
	tid := m.TMDBID
	if tid == 0 {
		tid = parseFnosTMDBID(h.SourceID)
	}
	list := s.Sources(ctx)
	for _, id := range list.Order {
		if id == "fnos" || !list.enabled(id, "title") {
			continue
		}
		switch id {
		case "tmdb":
			p, b, matchedID := s.fillPosterFromTMDB(ctx, h.MediaType, m.Title, m.OriginalTitle, m.Year, tid, "w500", m.BackdropPath == "")
			if matchedID > 0 && m.TMDBID == 0 {
				m.TMDBID = matchedID
			}
			if m.PosterPath == "" && p != "" {
				m.PosterPath = p
			}
			if m.BackdropPath == "" && b != "" {
				m.BackdropPath = b
			}
			if m.PosterPath != "" {
				return
			}
		case "douban":
			if p := s.fillPosterFromDouban(ctx, h.SourceID, h.MediaType, m.Title, m.Year, doubanID, "w500"); p != "" {
				m.PosterPath = p
				return
			}
		}
	}
}

func (s *Service) resolve(ctx context.Context, h Candidate) (*ScrapedMetadata, error) {
	_, lang, _ := s.scraperSettings(ctx)
	var m *ScrapedMetadata
	var fnosDoubanID int
	switch h.Source {
	case "fnos":
		d, err := s.fn.Detail(ctx, h.MediaType, h.SourceID, lang)
		if err != nil {
			s.logScraperError("detail", "fnos", h.SourceID, err)
			return nil, fmt.Errorf("%w（飞牛详情：%v）", ErrUnavailable, err)
		}
		tmdbID := d.TMDBID
		if tmdbID == 0 {
			tmdbID = parseFnosTMDBID(h.SourceID)
		}
		fnosDoubanID = d.DoubanID
		m = &ScrapedMetadata{
			Title:         d.Title,
			OriginalTitle: d.OriginalTitle,
			Year:          d.Year,
			Overview:      d.Overview,
			Rating:        d.Rating,
			Genres:        d.Genres,
			SeasonCount:   d.SeasonCount,
			PosterPath:    d.Poster,
			BackdropPath:  d.Backdrop,
			Cast:          d.Cast,
			Director:      d.Director,
			TMDBID:        tmdbID,
		}
		if m.PosterPath == "" {
			m.PosterPath = h.image
		}
	case "tmdb":
		client, key := s.newClient(ctx)
		if key == "" || !numericID.MatchString(h.SourceID) {
			return nil, ErrUnavailable
		}
		raw, err := client.LookupWithAppend(ctx, h.SourceID, h.MediaType, "credits")
		if err != nil {
			s.logScraperError("detail", "tmdb", h.SourceID, err)
			return nil, fmt.Errorf("%w（TMDB 详情：%v）", ErrUnavailable, err)
		}
		m = decodeDetail(raw, h.MediaType)
		if strconv.Itoa(m.TMDBID) != h.SourceID {
			errMismatch := fmt.Errorf("tmdb id mismatch got=%d want=%s", m.TMDBID, h.SourceID)
			s.logScraperError("detail", "tmdb", h.SourceID, errMismatch)
			return nil, fmt.Errorf("%w（TMDB 返回条目标识不匹配）", ErrUnavailable)
		}
	case "douban":
		if !numericID.MatchString(h.SourceID) {
			return nil, ErrInput
		}
		fallbackURL := h.image
		if fallbackURL == "" {
			fallbackURL = h.PosterURL
		}
		m = s.doubanDetail(ctx, h.SourceID, h.MediaType, h.Title, h.Year, fallbackURL, false)
		if m.Title == "" {
			s.logScraperError("detail", "douban", h.SourceID, fmt.Errorf("empty title from rexxar"))
			return nil, fmt.Errorf("%w（豆瓣详情为空，建议切换其他源）", ErrUnavailable)
		}
		m.Source, m.SourceID, m.MediaType = "douban", h.SourceID, h.MediaType
		if m.Year == "" {
			m.Year = h.Year
		}
		return m, nil
	default:
		return nil, ErrInput
	}
	if m.Title == "" {
		s.logScraperError("detail", h.Source, h.SourceID, fmt.Errorf("empty title"))
		return nil, ErrUnavailable
	}
	m.Source, m.SourceID, m.MediaType = h.Source, h.SourceID, h.MediaType
	if m.Year == "" {
		m.Year = h.Year
	}
	m.PosterPath = s.localImage(ctx, h, "w500", m.PosterPath)
	m.BackdropPath = s.localImage(ctx, h, "w1280", m.BackdropPath)
	if h.Source == "fnos" && m.PosterPath == "" {
		s.fallbackPosterForFnos(ctx, h, m, fnosDoubanID)
	}
	return m, nil
}

// HoldPosters keeps the cleanup snapshot consistent until metadata is persisted.
func (s *Service) HoldPosters() func() {
	s.posterUse.RLock()
	return s.posterUse.RUnlock
}

func (s *Service) LockPosterCleanup() func() {
	s.posterUse.Lock()
	return s.posterUse.Unlock
}
