package scraper

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mooncast/internal/database"
)

type SourceInfo struct {
	ID           string   `json:"id"`
	Available    bool     `json:"available"`
	Reason       string   `json:"reason"`
	KeywordTypes []string `json:"keyword_types"`
}
type SourceList struct {
	Sources      []SourceInfo `json:"sources"`
	Order        []string     `json:"order"`
	HostKind     string       `json:"host_kind"`
	LocalStatus  string       `json:"local_status"`
	DetailStatus string       `json:"detail_status"`
}

func ValidOrder(order []string) bool {
	seen := map[string]bool{}
	for _, id := range order {
		if seen[id] || (id != "fnos" && id != "tmdb" && id != "douban") {
			return false
		}
		seen[id] = true
	}
	return len(order) > 0
}

func SourceOrder(raw string) []string {
	var order []string
	if json.Unmarshal([]byte(raw), &order) == nil && ValidOrder(order) {
		return order
	}
	return []string{"douban", "fnos", "tmdb"}
}

type Candidate struct {
	TMDBSearchHit
	SourceID    string `json:"source_id"`
	SeasonCount int    `json:"season_count,omitempty"`
	PosterPath  string `json:"poster_path,omitempty"`
	image       string
}

var (
	imdbID         = regexp.MustCompile(`^tt[0-9]{1,16}$`)
	numericID      = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	yearPattern    = regexp.MustCompile(`^[0-9]{4}$`)
	ErrInput       = errors.New("检索条件或来源无效")
	ErrUnavailable = errors.New("刮削源不可用，请检查配置或切换来源")
	ErrExpired     = errors.New("候选已过期，请重新搜索")
)

type Query struct{ Source, KeywordType, Text, Type, Year string }

func (q Query) Valid() bool {
	if q.Text == "" || len(q.Text) > 512 || (q.Type != "auto" && q.Type != "movie" && q.Type != "tv") || (q.Year != "" && !yearPattern.MatchString(q.Year)) {
		return false
	}
	switch q.KeywordType {
	case "title":
		return true
	case "imdb_id":
		return imdbID.MatchString(q.Text)
	case "tmdb_id":
		return numericID.MatchString(q.Text)
	}
	return false
}

func (s *Service) searchOne(ctx context.Context, id string, q Query) ([]Candidate, error) {
	_, _, _ = s.scraperSettings(ctx)
	var out []Candidate
	switch id {
	case "fnos":
		hits, err := s.fn.Search(ctx, q.KeywordType, q.Text)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			out = append(out, Candidate{SourceID: h.ID, SeasonCount: h.SeasonCount, image: h.Poster, TMDBSearchHit: TMDBSearchHit{Source: id, Title: h.Title, Year: h.Year, MediaType: h.MediaType}})
		}
	case "douban":
		hits, err := s.doubanHits(ctx, q.Text, q.Type)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if numericID.MatchString(h.DoubanID) {
				out = append(out, Candidate{TMDBSearchHit: h, SourceID: h.DoubanID, image: rawDoubanPosterURL(h.PosterURL)})
			}
		}
	case "tmdb":
		client, key := s.newClient(ctx)
		if key == "" {
			return nil, ErrUnavailable
		}
		kinds := []string{q.Type}
		if q.Type == "auto" {
			kinds = []string{"movie", "tv"}
		}
		var found map[string][]json.RawMessage
		var err error
		if q.KeywordType == "imdb_id" {
			found, err = client.FindIMDb(ctx, q.Text)
			if err != nil {
				return nil, err
			}
		}
		var failed int
		for _, kind := range kinds {
			var rows []json.RawMessage
			switch q.KeywordType {
			case "imdb_id":
				rows = found[kind+"_results"]
			case "tmdb_id":
				var raw json.RawMessage
				raw, err = client.Lookup(ctx, q.Text, kind)
				if err == nil {
					rows = []json.RawMessage{raw}
				}
			default:
				var year *int
				if n, e := strconv.Atoi(q.Year); e == nil {
					year = &n
				}
				rows, err = client.Search(ctx, q.Text, year, kind)
			}
			if err != nil {
				failed++
				continue
			}
			for _, raw := range rows {
				var fields map[string]any
				if json.Unmarshal(raw, &fields) != nil {
					continue
				}
				hit := decodeHit(fields, kind)
				hit.Source = id
				if hit.TMDBID > 0 {
					out = append(out, Candidate{TMDBSearchHit: hit, SourceID: strconv.Itoa(hit.TMDBID), image: strField(fields, "poster_path")})
				}
			}
		}
		if failed == len(kinds) {
			return nil, ErrUnavailable
		}
	}
	filtered := make([]Candidate, 0, len(out))
	for _, h := range out {
		if h.Title == "" || h.SourceID == "" || (q.Type != "auto" && q.Type != h.MediaType) || (q.Year != "" && h.Year != q.Year) {
			continue
		}
		filtered = append(filtered, h)
		if len(filtered) == 40 {
			break
		}
	}
	return filtered, nil
}

func (list SourceList) supports(id, keyword string) bool {
	for _, src := range list.Sources {
		if src.ID == id {
			return slices.Contains(list.Order, id) && slices.Contains(src.KeywordTypes, keyword)
		}
	}
	return false
}

func (list SourceList) enabled(id, keyword string) bool {
	for _, src := range list.Sources {
		if src.ID == id {
			return src.Available && slices.Contains(list.Order, id) && slices.Contains(src.KeywordTypes, keyword)
		}
	}
	return false
}

func (s *Service) SearchCandidates(ctx context.Context, user int64, q Query) ([]Candidate, error) {
	if !q.Valid() || (q.Source != "auto" && !ValidOrder([]string{q.Source})) {
		return nil, ErrInput
	}
	_, lang, _ := s.scraperSettings(ctx)
	list := s.Sources(ctx)

	var targets []string
	for _, id := range list.Order {
		if q.Source == "auto" {
			if !list.enabled(id, q.KeywordType) {
				continue
			}
		} else if q.Source != id || !list.supports(id, q.KeywordType) {
			continue
		}
		targets = append(targets, id)
	}
	if len(targets) == 0 {
		s.logScraperError("search", q.Source, q.Text, errors.New("当前无可用刮削源"))
		return nil, ErrUnavailable
	}

	type searchOutcome struct {
		hits []Candidate
		err  error
	}
	outcomes := make([]searchOutcome, len(targets))
	var wg sync.WaitGroup
	for i, id := range targets {
		wg.Add(1)
		go func(idx int, srcID string) {
			defer wg.Done()
			sub, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			hits, err := s.searchOne(sub, srcID, q)
			if err != nil {
				s.logScraperError("search", srcID, q.Text, err)
			}
			outcomes[idx] = searchOutcome{hits: hits, err: err}
		}(i, id)
	}
	wg.Wait()

	success := false
	var merged []Candidate
	for _, out := range outcomes {
		if out.err != nil {
			continue
		}
		success = true
		merged = append(merged, out.hits...)
	}
	if !success {
		return nil, ErrUnavailable
	}
	if q.Source != "auto" && !list.enabled(q.Source, q.KeywordType) {
		s.health.mu.Lock()
		s.health.expires = time.Time{}
		s.health.mu.Unlock()
	}
	if len(merged) > 0 {
		s.candidates.remember(user, lang, merged)
		return merged, nil
	}
	return []Candidate{}, nil
}

func uniqueMatch(hits []Candidate, title string) *Candidate {
	var match *Candidate
	for i := range hits {
		if !strings.EqualFold(strings.TrimSpace(hits[i].Title), title) && !strings.EqualFold(strings.TrimSpace(hits[i].OriginalTitle), title) {
			continue
		}
		if match != nil {
			return nil
		}
		match = &hits[i]
	}
	return match
}

func (s *Service) Scrape(ctx context.Context, titleHint string, files []string, mt string, manualID int) (*ScrapedMetadata, error) {
	if mt != "tv" {
		mt = "movie"
	}
	if manualID > 0 {
		return s.resolve(ctx, Candidate{SourceID: strconv.Itoa(manualID), TMDBSearchHit: TMDBSearchHit{Source: "tmdb", MediaType: mt}})
	}
	title, year := ExtractTitleAndYear(titleHint, files)
	if title == "" {
		title = strings.TrimSpace(titleHint)
	}
	q := Query{Text: title, Type: mt, KeywordType: "title"}
	if year != nil {
		q.Year = strconv.Itoa(*year)
	}
	list := s.Sources(ctx)
	var fallbackMeta *ScrapedMetadata
	for _, id := range list.Order {
		if !list.enabled(id, "title") || ctx.Err() != nil {
			continue
		}
		sub, cancel := context.WithTimeout(ctx, 8*time.Second)
		hits, err := s.searchOne(sub, id, q)
		if err == nil {
			if match := uniqueMatch(hits, title); match != nil {
				meta, e := s.resolve(sub, *match)
				if e == nil && (q.Year == "" || meta.Year == q.Year) && (strings.EqualFold(meta.Title, title) || strings.EqualFold(meta.OriginalTitle, title)) {
					if s.IsPosterFilePresent(meta.PosterPath) {
						cancel()
						return meta, nil
					}
					if fallbackMeta == nil {
						fallbackMeta = meta
					}
				}
			}
		}
		cancel()
	}
	if fallbackMeta != nil {
		return fallbackMeta, nil
	}
	return &ScrapedMetadata{Title: title, Year: q.Year, MediaType: mt}, nil
}

func isSameWorkForPoster(item *database.MediaItem, m *ScrapedMetadata) bool {
	if item.MetadataSource == m.Source && item.MetadataSourceID == m.SourceID && item.MediaType == m.MediaType {
		return true
	}
	if item.MetadataSource == "" && m.TMDBID > 0 && item.TMDBID == m.TMDBID && item.MediaType == m.MediaType {
		return true
	}
	if item.TMDBID > 0 && m.TMDBID > 0 && item.TMDBID == m.TMDBID && item.MediaType == m.MediaType {
		return true
	}
	tItem := strings.TrimSpace(item.Title)
	tMeta := strings.TrimSpace(m.Title)
	otMeta := strings.TrimSpace(m.OriginalTitle)
	if tItem != "" && item.MediaType == m.MediaType && (strings.EqualFold(tItem, tMeta) || (otMeta != "" && strings.EqualFold(tItem, otMeta))) {
		if item.Year == "" || m.Year == "" || item.Year == m.Year {
			return true
		}
	}
	return false
}

func (m *ScrapedMetadata) Apply(item *database.MediaItem) {
	sameWork := isSameWorkForPoster(item, m)
	item.MetadataSource, item.MetadataSourceID = m.Source, m.SourceID
	item.TMDBID, item.MediaType = m.TMDBID, m.MediaType
	item.Title, item.OriginalTitle, item.Year = m.Title, m.OriginalTitle, m.Year
	item.Overview, item.Rating, item.Genres = m.Overview, m.Rating, m.Genres
	if !sameWork || m.PosterPath != "" {
		item.PosterPath = m.PosterPath
	}
	if !sameWork || m.BackdropPath != "" {
		item.BackdropPath = m.BackdropPath
	}
}
