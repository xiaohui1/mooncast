package fnmedia

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	doubanSuggestTTL       = 5 * time.Minute
	doubanSuggestMaxCache  = 256
	doubanSuggestTimeout   = 2500 * time.Millisecond
	doubanSuggestEndpoint  = "https://movie.douban.com/j/subject_suggest"
	doubanSuggestUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
)

type doubanSuggestItem struct {
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	SubTitle string          `json:"sub_title"`
	Img      string          `json:"img"`
	Year     string          `json:"year"`
	Episode  json.RawMessage `json:"episode"`
	Type     string          `json:"type"`
}

type suggestCacheEntry struct {
	items      []HotMediaItem
	expiresAt  time.Time
	accessedAt time.Time
}

type inflightRequest struct {
	done  chan struct{}
	items []HotMediaItem
	err   error
}

type DoubanSuggester struct {
	endpoint string
	client   *http.Client

	mu    sync.Mutex
	cache map[string]*suggestCacheEntry
	order []string

	sfMu     sync.Mutex
	inflight map[string]*inflightRequest
}

func newDoubanSuggester() *DoubanSuggester {
	return &DoubanSuggester{
		endpoint: doubanSuggestEndpoint,
		client: &http.Client{
			Timeout: doubanSuggestTimeout,
		},
		cache:    make(map[string]*suggestCacheEntry),
		order:    make([]string, 0, doubanSuggestMaxCache),
		inflight: make(map[string]*inflightRequest),
	}
}

func (d *DoubanSuggester) Clear() {
	d.mu.Lock()
	d.cache = make(map[string]*suggestCacheEntry)
	d.order = d.order[:0]
	d.mu.Unlock()

	d.sfMu.Lock()
	d.inflight = make(map[string]*inflightRequest)
	d.sfMu.Unlock()
}

func (d *DoubanSuggester) Search(ctx context.Context, keyword string, limit int) ([]HotMediaItem, error) {
	if isIncompleteIMEQuery(keyword) {
		return nil, nil
	}
	if limit <= 0 {
		return nil, nil
	}

	key := normalizeSuggestKeyword(keyword)
	if key == "" {
		return nil, nil
	}

	if items, ok := d.getCached(key); ok {
		return limitHotMediaItems(items, limit), nil
	}

	return d.searchDeduped(ctx, key, strings.TrimSpace(keyword), limit)
}

func (d *DoubanSuggester) searchDeduped(ctx context.Context, key, keyword string, limit int) ([]HotMediaItem, error) {
	d.sfMu.Lock()
	if f, ok := d.inflight[key]; ok {
		done := f.done
		d.sfMu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
		if f.err != nil {
			return nil, f.err
		}
		return limitHotMediaItems(f.items, limit), nil
	}

	f := &inflightRequest{done: make(chan struct{})}
	d.inflight[key] = f
	d.sfMu.Unlock()

	items, err := d.fetchSuggest(ctx, keyword)
	f.items = items
	f.err = err

	d.sfMu.Lock()
	close(f.done)
	delete(d.inflight, key)
	d.sfMu.Unlock()

	if err != nil {
		return nil, err
	}

	d.putCache(key, items)
	return limitHotMediaItems(items, limit), nil
}

func (d *DoubanSuggester) fetchSuggest(ctx context.Context, keyword string) ([]HotMediaItem, error) {
	u, err := url.Parse(d.endpoint)
	if err != nil {
		return nil, fmt.Errorf("fnmedia: parse douban endpoint: %w", err)
	}
	q := u.Query()
	q.Set("q", keyword)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("fnmedia: build douban request: %w", err)
	}
	req.Header.Set("User-Agent", doubanSuggestUserAgent)
	req.Header.Set("Referer", "https://movie.douban.com/")
	req.Header.Set("Accept", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fnmedia: douban suggest request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("fnmedia: douban suggest status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("fnmedia: read douban response: %w", err)
	}

	var raw []doubanSuggestItem
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("fnmedia: decode douban response: %w", err)
	}

	items := make([]HotMediaItem, 0, len(raw))
	for _, r := range raw {
		item, keep := convertDoubanSuggestItem(r)
		if !keep {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

func convertDoubanSuggestItem(raw doubanSuggestItem) (HotMediaItem, bool) {
	t := strings.TrimSpace(raw.Type)
	if t != "" && !strings.EqualFold(t, "movie") && !strings.EqualFold(t, "tv") {
		return HotMediaItem{}, false
	}

	title := strings.TrimSpace(raw.Title)
	if title == "" {
		return HotMediaItem{}, false
	}

	epNum := parseDoubanEpisode(raw.Episode)
	year := strings.TrimSpace(raw.Year)
	subTitle := strings.TrimSpace(raw.SubTitle)

	id := strings.TrimSpace(raw.ID)
	if id == "" {
		id = title
	}

	mediaType := "movie"
	if epNum > 1 || strings.EqualFold(t, "tv") || isTVTitle(title, epNum) {
		mediaType = "tv"
	}

	item := HotMediaItem{
		ID:        "db-" + id,
		Title:     title,
		PosterURL: strings.TrimSpace(raw.Img),
		Year:      year,
		Subtitle:  buildDoubanSubtitle(year, title, subTitle),
		MediaType: mediaType,
	}
	if epNum > 1 {
		item.Remarks = fmt.Sprintf("共%d集", epNum)
	}
	return item, true
}

func buildDoubanSubtitle(year, title, subTitle string) string {
	parts := make([]string, 0, 2)
	if year != "" {
		parts = append(parts, year)
	}
	if subTitle != "" && subTitle != title {
		parts = append(parts, subTitle)
	}
	return strings.Join(parts, " · ")
}

func parseDoubanEpisode(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	s := strings.TrimSpace(string(raw))
	if s == `""` || s == "" {
		return 0
	}

	var strVal string
	if err := json.Unmarshal(raw, &strVal); err == nil {
		strVal = strings.TrimSpace(strVal)
		if strVal == "" {
			return 0
		}
		n, err := strconv.Atoi(strVal)
		if err != nil {
			return 0
		}
		return n
	}

	var intVal int
	if err := json.Unmarshal(raw, &intVal); err == nil {
		return intVal
	}

	var floatVal float64
	if err := json.Unmarshal(raw, &floatVal); err == nil {
		return int(floatVal)
	}
	return 0
}

func isIncompleteIMEQuery(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" {
		return true
	}
	if (strings.Contains(q, "'") || strings.Contains(q, "’")) && !containsHan(q) {
		return true
	}
	if len(q) == 1 && isASCIILetter(rune(q[0])) {
		return true
	}
	return false
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func normalizeSuggestKeyword(q string) string {
	return strings.ToLower(strings.TrimSpace(q))
}

func (d *DoubanSuggester) getCached(key string) ([]HotMediaItem, bool) {
	now := time.Now()

	d.mu.Lock()
	defer d.mu.Unlock()

	entry, ok := d.cache[key]
	if !ok {
		return nil, false
	}
	if now.After(entry.expiresAt) {
		delete(d.cache, key)
		d.removeOrderLocked(key)
		return nil, false
	}
	entry.accessedAt = now
	d.touchOrderLocked(key)
	return cloneHotMediaItems(entry.items), true
}

func (d *DoubanSuggester) putCache(key string, items []HotMediaItem) {
	now := time.Now()
	stored := cloneHotMediaItems(items)

	d.mu.Lock()
	defer d.mu.Unlock()

	d.purgeExpiredLocked(now)

	if _, ok := d.cache[key]; !ok {
		d.order = append(d.order, key)
	}
	d.cache[key] = &suggestCacheEntry{
		items:      stored,
		expiresAt:  now.Add(doubanSuggestTTL),
		accessedAt: now,
	}
	d.touchOrderLocked(key)

	for len(d.cache) > doubanSuggestMaxCache {
		if len(d.order) == 0 {
			break
		}
		oldest := d.order[0]
		d.order = d.order[1:]
		if _, ok := d.cache[oldest]; ok {
			delete(d.cache, oldest)
		}
	}
}

func (d *DoubanSuggester) purgeExpiredLocked(now time.Time) {
	if len(d.cache) == 0 {
		return
	}
	kept := d.order[:0]
	for _, key := range d.order {
		entry, ok := d.cache[key]
		if !ok {
			continue
		}
		if now.After(entry.expiresAt) {
			delete(d.cache, key)
			continue
		}
		kept = append(kept, key)
	}
	d.order = kept
}

func (d *DoubanSuggester) touchOrderLocked(key string) {
	for i, k := range d.order {
		if k == key {
			copy(d.order[i:], d.order[i+1:])
			d.order[len(d.order)-1] = key
			return
		}
	}
}

func (d *DoubanSuggester) removeOrderLocked(key string) {
	for i, k := range d.order {
		if k == key {
			d.order = append(d.order[:i], d.order[i+1:]...)
			return
		}
	}
}

func cloneHotMediaItems(items []HotMediaItem) []HotMediaItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]HotMediaItem, len(items))
	copy(out, items)
	return out
}

func limitHotMediaItems(items []HotMediaItem, limit int) []HotMediaItem {
	if limit <= 0 || len(items) == 0 {
		return nil
	}
	if len(items) <= limit {
		return cloneHotMediaItems(items)
	}
	out := make([]HotMediaItem, limit)
	copy(out, items[:limit])
	return out
}
