package fnmedia

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chartsCacheTTL        = 2 * time.Hour
	chartsWarmTimeout     = 5 * time.Second
	chartsRefreshParallel = 3
)

var (
	yearTokenRE = regexp.MustCompile(`^\d{4}$`)
	regionWords = map[string]struct{}{
		"中国大陆": {},
		"中国香港": {},
		"中国台湾": {},
		"中国":   {},
		"美国":   {},
		"日本":   {},
		"韩国":   {},
		"英国":   {},
		"香港":   {},
		"台湾":   {},
		"法国":   {},
		"德国":   {},
		"印度":   {},
		"泰国":   {},
		"西班牙":  {},
		"意大利":  {},
		"加拿大":  {},
		"澳大利亚": {},
	}
)

type ChartsCache struct {
	mu         sync.RWMutex
	dataDir    string
	provider   ChartProvider
	tabs       map[string][]HotMediaItem
	updatedAt  map[string]int64
	refreshing bool
}

func newChartsCache(dataDir string, provider ChartProvider) *ChartsCache {
	c := &ChartsCache{
		dataDir:   strings.TrimSpace(dataDir),
		provider:  provider,
		tabs:      make(map[string][]HotMediaItem),
		updatedAt: make(map[string]int64),
	}
	// Clean up any legacy duplicate charts.json — Douban charts share MoonCast's unified douban.Service disk cache.
	if c.dataDir != "" {
		_ = os.Remove(c.chartsPath())
	}
	return c
}

func (c *ChartsCache) chartsPath() string {
	return filepath.Join(c.dataDir, "fnmedia", "charts.json")
}

func (c *ChartsCache) saveToDisk() {
	// Intentionally no-op: Douban chart persistence is unified in MoonCast's douban.Service cache.
}

func (c *ChartsCache) GetItems(tabID string) []HotMediaItem {
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.tabs[tabID]
	if len(src) == 0 {
		return nil
	}
	out := make([]HotMediaItem, len(src))
	copy(out, src)
	return out
}

func (c *ChartsCache) GetOrWarm(ctx context.Context, tabID string) []HotMediaItem {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return nil
	}

	c.mu.RLock()
	items := c.tabs[tabID]
	updated := c.updatedAt[tabID]
	c.mu.RUnlock()

	if len(items) > 0 {
		if time.Now().Unix()-updated > int64(chartsCacheTTL.Seconds()) {
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				c.RefreshTabs(bg, []string{tabID})
			}()
		}
		out := make([]HotMediaItem, len(items))
		copy(out, items)
		return out
	}

	if c.provider == nil {
		return nil
	}

	warmCtx, cancel := context.WithTimeout(ctx, chartsWarmTimeout)
	defer cancel()
	c.fetchAndStoreTab(warmCtx, tabID)

	return c.GetItems(tabID)
}

func (c *ChartsCache) fetchAndStoreTab(ctx context.Context, tabID string) int {
	if c.provider == nil {
		return 0
	}
	items, err := c.provider.ListTabItemsForFnMedia(ctx, tabID)
	if err != nil || len(items) == 0 {
		return 0
	}
	cp := make([]HotMediaItem, len(items))
	copy(cp, items)

	c.mu.Lock()
	c.tabs[tabID] = cp
	c.updatedAt[tabID] = time.Now().Unix()
	c.mu.Unlock()

	c.saveToDisk()
	return len(cp)
}

func (c *ChartsCache) RefreshTabs(ctx context.Context, tabIDs []string) int {
	if c.provider == nil || len(tabIDs) == 0 {
		return 0
	}

	c.mu.Lock()
	if c.refreshing {
		c.mu.Unlock()
		return 0
	}
	c.refreshing = true
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.refreshing = false
		c.mu.Unlock()
	}()

	seen := make(map[string]struct{}, len(tabIDs))
	unique := make([]string, 0, len(tabIDs))
	for _, tid := range tabIDs {
		tid = strings.TrimSpace(tid)
		if tid == "" {
			continue
		}
		if _, ok := seen[tid]; ok {
			continue
		}
		seen[tid] = struct{}{}
		unique = append(unique, tid)
	}
	if len(unique) == 0 {
		return 0
	}

	type result struct {
		tabID string
		items []HotMediaItem
	}
	results := make(chan result, len(unique))
	sem := make(chan struct{}, chartsRefreshParallel)
	var wg sync.WaitGroup

	for _, tid := range unique {
		wg.Add(1)
		go func(tabID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			items, err := c.provider.ListTabItemsForFnMedia(ctx, tabID)
			if err != nil || len(items) == 0 {
				return
			}
			cp := make([]HotMediaItem, len(items))
			copy(cp, items)
			results <- result{tabID: tabID, items: cp}
		}(tid)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	total := 0
	updates := make(map[string][]HotMediaItem)
	updatedAt := make(map[string]int64)
	now := time.Now().Unix()

	for res := range results {
		updates[res.tabID] = res.items
		updatedAt[res.tabID] = now
		total += len(res.items)
	}

	if len(updates) == 0 {
		return 0
	}

	c.mu.Lock()
	for tabID, items := range updates {
		c.tabs[tabID] = items
		c.updatedAt[tabID] = updatedAt[tabID]
	}
	c.mu.Unlock()

	c.saveToDisk()
	return total
}

func (c *ChartsCache) Clear() {
	c.mu.Lock()
	c.tabs = make(map[string][]HotMediaItem)
	c.updatedAt = make(map[string]int64)
	c.mu.Unlock()

	if c.dataDir != "" {
		_ = os.Remove(c.chartsPath())
	}
}

func (c *ChartsCache) TotalCachedCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	total := 0
	for _, items := range c.tabs {
		total += len(items)
	}
	return total
}

func (c *ChartsCache) ExtractGenresAndYears(tabID string) (genres []string, years []string) {
	items := c.GetItems(tabID)
	if len(items) == 0 {
		return nil, nil
	}

	genreSet := make(map[string]struct{})
	yearSet := make(map[string]struct{})

	for _, it := range items {
		if y := strings.TrimSpace(it.Year); y != "" && yearTokenRE.MatchString(y) {
			yearSet[y] = struct{}{}
		}
		collectGenresAndYearsFromSubtitle(it.Subtitle, genreSet, yearSet)
	}

	genres = setKeysSorted(genreSet)
	years = setKeysSorted(yearSet)
	sort.Slice(years, func(i, j int) bool {
		return years[i] > years[j]
	})
	return genres, years
}

func collectGenresAndYearsFromSubtitle(subtitle string, genreSet, yearSet map[string]struct{}) {
	subtitle = strings.TrimSpace(subtitle)
	if subtitle == "" {
		return
	}
	parts := strings.Split(subtitle, "/")
	for i, raw := range parts {
		seg := strings.TrimSpace(raw)
		if seg == "" {
			continue
		}
		if yearTokenRE.MatchString(seg) {
			yearSet[seg] = struct{}{}
			continue
		}
		if i != 2 || isRegionWord(seg) {
			continue
		}
		for _, tok := range strings.Fields(seg) {
			tok = strings.TrimSpace(tok)
			if tok == "" || yearTokenRE.MatchString(tok) || isRegionWord(tok) {
				continue
			}
			genreSet[tok] = struct{}{}
		}
	}
}

func isRegionWord(s string) bool {
	_, ok := regionWords[s]
	return ok
}

func setKeysSorted(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (c *ChartsCache) FilterItems(items []HotMediaItem, genre, year, sortBy string) []HotMediaItem {
	if len(items) == 0 {
		return nil
	}

	genre = strings.TrimSpace(genre)
	year = strings.TrimSpace(year)
	sortBy = strings.TrimSpace(sortBy)

	out := make([]HotMediaItem, 0, len(items))
	for _, it := range items {
		if genre != "" && genre != "全部" {
			if !strings.Contains(it.Subtitle, genre) {
				continue
			}
		}
		if year != "" && year != "全部" {
			if !matchYearFilter(it.Year, year) {
				continue
			}
		}
		out = append(out, it)
	}

	switch strings.ToLower(sortBy) {
	case "rating", "vote_average":
		sort.Slice(out, func(i, j int) bool {
			return out[i].Rating > out[j].Rating
		})
	case "year", "release_date":
		sort.Slice(out, func(i, j int) bool {
			return yearSortKey(out[i].Year) > yearSortKey(out[j].Year)
		})
	}

	return out
}

func matchYearFilter(itemYear, filterYear string) bool {
	itemYear = strings.TrimSpace(itemYear)
	filterYear = strings.TrimSpace(filterYear)
	if itemYear == "" || filterYear == "" {
		return false
	}
	if strings.HasSuffix(filterYear, "年代") {
		decadeBase := strings.TrimSpace(strings.TrimSuffix(filterYear, "年代"))
		if decadeBase == "" {
			return false
		}
		if strings.HasPrefix(itemYear, decadeBase) {
			return true
		}
		start, err := strconv.Atoi(decadeBase)
		if err != nil {
			return strings.HasPrefix(itemYear, decadeBase)
		}
		y, err := strconv.Atoi(itemYear)
		if err != nil {
			return strings.HasPrefix(itemYear, decadeBase)
		}
		return y >= start && y < start+10
	}
	return itemYear == filterYear
}

func yearSortKey(year string) int {
	year = strings.TrimSpace(year)
	if year == "" {
		return 0
	}
	y, err := strconv.Atoi(year)
	if err != nil {
		return 0
	}
	return y
}
