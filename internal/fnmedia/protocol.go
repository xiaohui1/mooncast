package fnmedia

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const onlineTag = "【在线】"

var TVCardKeepKeys = []string{
	"guid", "video_guid", "lan", "imdb_id", "trim_id", "tv_title", "parent_guid", "parent_title",
	"title", "type", "poster", "posters", "backdrops", "is_favorite", "watched", "watched_ts",
	"vote_average", "media_stream", "release_date", "season_number", "episode_number", "air_date",
	"number_of_seasons", "number_of_episodes", "local_number_of_seasons", "local_number_of_episodes",
	"status", "overview", "ancestor_guid", "ancestor_name", "ancestor_category", "ts", "duration",
	"single_child_guid", "file_name", "path", "runtime", "media_guid", "audio_guid", "subtitle_guid",
	"is_watched", "logos", "can_play", "play_item_guid", "play_error",
}

type VirtualEpisode struct {
	GUID      string
	MediaGUID string
	VideoGUID string
	Index     int
	Title     string
	FileID    string
	FileName  string
}

type VirtualTitle struct {
	GUID            string
	MediaGUID       string
	VideoGUID       string
	SeasonGUID      string
	Title           string
	Source          string
	ShareURL        string
	SharePwd        string
	FallbackURLs    []SearchCandidate
	Year            string
	PosterPath      string
	Overview        string
	FromChart       bool
	Rating          float64
	IsTV            bool
	EpisodeCount    int
	Inspected       bool
	Episodes        []VirtualEpisode
	Sources         []*VirtualTitle
	SourcesLoaded   bool
	SourceLabel     string
	ParentChartGUID string
}

type mediaRef struct {
	TitleGUID string
	EpIndex   int
	FileID    string
}

type virtualStore struct {
	mu            sync.RWMutex
	order         []string
	titles        map[string]*VirtualTitle
	seasonToTV    map[string]string
	episodeToRef  map[string]mediaRef
	mediaToRef    map[string]mediaRef
	posterByTitle map[string]string
	maxItems      int
	onMutate      func([]*VirtualTitle)
}

func (s *virtualStore) SetOnMutate(fn func([]*VirtualTitle)) {
	s.mu.Lock()
	s.onMutate = fn
	s.mu.Unlock()
}

func (s *virtualStore) notifyMutate() {
	s.mu.RLock()
	fn := s.onMutate
	if fn == nil {
		s.mu.RUnlock()
		return
	}
	snap := s.exportSnapshotLocked()
	s.mu.RUnlock()
	fn(snap)
}

func (s *virtualStore) exportSnapshotLocked() []*VirtualTitle {
	out := make([]*VirtualTitle, 0, len(s.order))
	for _, g := range s.order {
		if vt, ok := s.titles[g]; ok && vt != nil {
			cp := *vt
			// Avoid deep cyclic slice serialization of Sources inside snapshot; children are stored flat in titles map.
			cp.Sources = nil
			cp.SourcesLoaded = false
			if len(vt.Episodes) > 0 {
				cp.Episodes = append([]VirtualEpisode(nil), vt.Episodes...)
			}
			out = append(out, &cp)
		}
	}
	return out
}

func (s *virtualStore) ExportSnapshot() []*VirtualTitle {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.exportSnapshotLocked()
}

func (s *virtualStore) ImportSnapshot(list []*VirtualTitle) {
	if len(list) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, vt := range list {
		if vt == nil || strings.TrimSpace(vt.GUID) == "" {
			continue
		}
		if vt.MediaGUID == "" {
			vt.MediaGUID = makeMediaGUID(vt.GUID)
		}
		if vt.VideoGUID == "" {
			vt.VideoGUID = makeVideoGUID(vt.GUID)
		}
		if vt.SeasonGUID == "" {
			vt.SeasonGUID = makeSeasonGUID(vt.GUID)
		}
		s.putLocked(vt)
		if vt.PosterPath != "" {
			if key := normalizeTitleKey(vt.Title); key != "" {
				s.posterByTitle[key] = vt.PosterPath
			}
		}
		for i, ep := range vt.Episodes {
			ref := mediaRef{TitleGUID: vt.GUID, EpIndex: i, FileID: ep.FileID}
			if ep.GUID != "" {
				s.episodeToRef[ep.GUID] = ref
			}
			if ep.MediaGUID != "" {
				s.mediaToRef[ep.MediaGUID] = ref
			}
		}
	}
}

func newVirtualStore(maxItems int) *virtualStore {
	if maxItems <= 0 {
		maxItems = 500
	}
	return &virtualStore{
		titles:        make(map[string]*VirtualTitle),
		seasonToTV:    make(map[string]string),
		episodeToRef:  make(map[string]mediaRef),
		mediaToRef:    make(map[string]mediaRef),
		posterByTitle: make(map[string]string),
		maxItems:      maxItems,
	}
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func makeTitleGUID(shareURL, title string) string {
	return "mc-" + md5Hex("title:"+shareURL+"|"+title)[:29]
}

func makeMediaGUID(guid string) string  { return md5Hex("media:" + guid) }
func makeVideoGUID(guid string) string  { return md5Hex("video:" + guid) }
func makeSeasonGUID(guid string) string { return md5Hex("season1:" + guid) }
func makeEpGUID(guid string, idx int) string {
	return md5Hex(fmt.Sprintf("ep:%s:%d", guid, idx))
}

var yearPattern = regexp.MustCompile(`\b(19\d{2}|20\d{2})\b`)

var tvTitlePatterns = []*regexp.Regexp{
	regexp.MustCompile(`更\d+集`),
	regexp.MustCompile(`更至\d+`),
	regexp.MustCompile(`全\d+集`),
	regexp.MustCompile(`\d+集`),
	regexp.MustCompile(`\d+话`),
	regexp.MustCompile(`(?i)S\d{2}`),
	regexp.MustCompile(`第\d+季`),
}

var dateFullRe = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})`)
var dateYearMonthRe = regexp.MustCompile(`^(\d{4})-(\d{1,2})$`)
var dateYearRe = regexp.MustCompile(`^(\d{4})$`)

var sourceQualityDVRe = regexp.MustCompile(`(?i)4\s*k\s*d\s*v|4kdv`)
var sourceQualityHDRRe = regexp.MustCompile(`(?i)4\s*k\s*h\s*d\s*r|4khdr`)
var sourceQuality4KRe = regexp.MustCompile(`(?i)4\s*k|4k`)
var sourceQuality2KRe = regexp.MustCompile(`(?i)2\s*k|2k`)
var sourceQuality1080Re = regexp.MustCompile(`(?i)1080\s*p|1080p`)
var sourceEpUpdateRe = regexp.MustCompile(`更\d+集`)
var sourceEpFullNumRe = regexp.MustCompile(`全\d+集`)
var sourceEpFullRe = regexp.MustCompile(`全集`)
var sourceSizeRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?[GM]B(?:/集)?)`)

func extractYear(title string) string {
	m := yearPattern.FindStringSubmatch(title)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

func cleanDisplayTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "未知片源"
	}
	return s
}

var noiseKeywords = []string{
	"壁纸", "美图", "图集", "写真", "电子书", "小说", "漫画", "有声书",
	"原声带", "ost", "课程", "教程", "ppt", "pdf", "字体", "素材", "软件", "安装包",
}

func isNoiseTitle(title string) bool {
	return isNoiseTitleWithCustom(title, nil)
}

func isNoiseTitleWithCustom(title string, extra []string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	for _, kw := range noiseKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	for _, kw := range extra {
		k := strings.ToLower(strings.TrimSpace(kw))
		if k != "" && strings.Contains(low, k) {
			return true
		}
	}
	return false
}

var normBracketRe = regexp.MustCompile(`[\[\(（【].*?[\]\)）】]`)

func normalizeTitleKey(raw string) string {
	s := normBracketRe.ReplaceAllString(raw, " ")
	s = strings.ToLower(strings.TrimSpace(s))
	for _, sep := range []string{" ", "·", "-", "_", ":", "：", "　", "4k", "2k", "1080p", "hdr", "sdr"} {
		s = strings.ReplaceAll(s, sep, "")
	}
	return s
}

func isTVTitle(title string, epCount int) bool {
	if epCount > 1 {
		return true
	}
	if strings.Contains(title, "全集") || strings.Contains(title, "更新") || strings.Contains(title, "季") {
		return true
	}
	for _, re := range tvTitlePatterns {
		if re.MatchString(title) {
			return true
		}
	}
	return false
}

func normalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if low == "0" || low == "null" || low == "none" || low == "-" {
		return ""
	}
	if idx := strings.IndexAny(s, "tT "); idx > 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if m := dateFullRe.FindStringSubmatch(s); len(m) > 3 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if y >= 1900 && y <= 2100 && mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		}
	}
	if m := dateYearMonthRe.FindStringSubmatch(s); len(m) > 2 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if y >= 1900 && y <= 2100 && mo >= 1 && mo <= 12 {
			return fmt.Sprintf("%04d-%02d-01", y, mo)
		}
	}
	if m := dateYearRe.FindStringSubmatch(s); len(m) > 1 {
		y, _ := strconv.Atoi(m[1])
		if y >= 1900 && y <= 2100 {
			return fmt.Sprintf("%04d-01-01", y)
		}
	}
	return ""
}

func normalizeDateForTV(raw string) string {
	return normalizeDate(raw)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func normalizeCardForClient(card map[string]any, ua string) map[string]any {
	if !isTVClientUA(ua) {
		return card
	}
	keep := make(map[string]struct{}, len(TVCardKeepKeys))
	for _, k := range TVCardKeepKeys {
		keep[k] = struct{}{}
	}
	out := make(map[string]any, len(TVCardKeepKeys))
	for k, v := range card {
		if _, ok := keep[k]; ok {
			out[k] = v
		}
	}
	out["status"] = "1"
	out["path"] = ""
	out["runtime"] = 0
	out["play_error"] = ""
	if v, ok := out["release_date"]; ok {
		out["release_date"] = normalizeDate(fmt.Sprint(v))
	} else {
		out["release_date"] = ""
	}
	if v, ok := out["air_date"]; ok {
		out["air_date"] = normalizeDate(fmt.Sprint(v))
	} else {
		out["air_date"] = ""
	}
	return out
}

func formatSourceDropdownLabel(index int, parentTitle, rawTitle, source string) string {
	title := strings.TrimSpace(rawTitle)
	title = strings.ReplaceAll(title, onlineTag, "")
	if parentTitle != "" {
		title = strings.ReplaceAll(title, parentTitle, "")
	}
	title = yearPattern.ReplaceAllString(title, "")
	title = normBracketRe.ReplaceAllString(title, " ")
	title = strings.TrimSpace(title)

	parts := []string{fmt.Sprintf("源%d", index+1)}

	upper := strings.ToUpper(title)
	switch {
	case sourceQualityDVRe.MatchString(upper):
		parts = append(parts, "4K DV")
	case sourceQualityHDRRe.MatchString(upper):
		parts = append(parts, "4K HDR")
	case sourceQuality4KRe.MatchString(upper):
		parts = append(parts, "4K")
	case sourceQuality2KRe.MatchString(upper):
		parts = append(parts, "2K")
	case sourceQuality1080Re.MatchString(upper):
		parts = append(parts, "1080P")
	}

	switch {
	case sourceEpUpdateRe.MatchString(title):
		parts = append(parts, sourceEpUpdateRe.FindString(title))
	case sourceEpFullNumRe.MatchString(title):
		parts = append(parts, sourceEpFullNumRe.FindString(title))
	case sourceEpFullRe.MatchString(title):
		parts = append(parts, "全集")
	}

	if m := sourceSizeRe.FindString(title); m != "" {
		parts = append(parts, m)
	}

	src := strings.TrimSpace(source)
	if src != "" {
		parts = append(parts, src)
	}

	if len(parts) == 1 {
		cleaned := title
		for _, sep := range []string{"·", "・", "-", "_", "|", ":", "："} {
			cleaned = strings.ReplaceAll(cleaned, sep, " ")
		}
		cleaned = strings.Join(strings.Fields(cleaned), " ")
		if cleaned != "" {
			runes := []rune(cleaned)
			if len(runes) > 40 {
				cleaned = string(runes[:40])
			}
			parts = append(parts, cleaned)
		}
	}
	return strings.Join(parts, " · ")
}

func (s *virtualStore) lookupPosterLocked(title string) string {
	key := normalizeTitleKey(title)
	if key == "" {
		return ""
	}
	if p, ok := s.posterByTitle[key]; ok {
		return p
	}
	for k, p := range s.posterByTitle {
		if len(k) >= 2 && (strings.Contains(key, k) || strings.Contains(k, key)) {
			return p
		}
	}
	return ""
}

func (s *virtualStore) RememberHotItems(items []HotMediaItem) []*VirtualTitle {
	defer s.notifyMutate()
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]*VirtualTitle, 0, len(items))
	for _, it := range items {
		title := cleanDisplayTitle(it.Title)
		pPath := posterTokenPath(it.PosterURL)
		if pPath != "" {
			if key := normalizeTitleKey(title); key != "" {
				s.posterByTitle[key] = pPath
			}
		}
		guid := "mc-chart-" + md5Hex("chart:"+it.ID+":"+title)[:23]
		if existing, ok := s.titles[guid]; ok {
			if existing.PosterPath == "" && pPath != "" {
				existing.PosterPath = pPath
			}
			out = append(out, existing)
			continue
		}
		isTV := strings.EqualFold(it.MediaType, "tv") || strings.Contains(it.Remarks, "集") || isTVTitle(title, 0)
		epCount := 1
		if isTV {
			epCount = 24
		}
		overview := strings.TrimSpace(it.Subtitle)
		if it.Remarks != "" {
			if overview != "" {
				overview += " · " + it.Remarks
			} else {
				overview = it.Remarks
			}
		}
		if overview == "" {
			overview = "月映热播推荐 · 点击自动匹配夸克 4K 直连"
		}
		vt := &VirtualTitle{
			GUID:         guid,
			MediaGUID:    makeMediaGUID(guid),
			VideoGUID:    makeVideoGUID(guid),
			SeasonGUID:   makeSeasonGUID(guid),
			Title:        title,
			Source:       "豆瓣热榜",
			FromChart:    true,
			Year:         strings.TrimSpace(it.Year),
			PosterPath:   pPath,
			Rating:       it.Rating,
			Overview:     overview,
			IsTV:         isTV,
			EpisodeCount: epCount,
		}
		s.putLocked(vt)
		out = append(out, vt)
	}
	return out
}

func (s *virtualStore) RememberSearchResults(items []SearchCandidate) []*VirtualTitle {
	defer s.notifyMutate()
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]*VirtualTitle, 0, len(items))
	for i, it := range items {
		url := strings.TrimSpace(it.URL)
		if url == "" || isNoiseTitle(it.Title) {
			continue
		}
		guid := makeTitleGUID(url, it.Title)
		if existing, ok := s.titles[guid]; ok {
			if existing.PosterPath == "" {
				existing.PosterPath = s.lookupPosterLocked(existing.Title)
			}
			out = append(out, existing)
			continue
		}
		isTV := isTVTitle(it.Title, it.EpisodeCount)
		epCount := it.EpisodeCount
		if isTV && epCount < 1 {
			epCount = 1
		}
		var fallbacks []SearchCandidate
		for j := i + 1; j < len(items) && len(fallbacks) < 2; j++ {
			if strings.TrimSpace(items[j].URL) != "" && items[j].URL != url && !isNoiseTitle(items[j].Title) {
				fallbacks = append(fallbacks, items[j])
			}
		}

		vt := &VirtualTitle{
			GUID:         guid,
			MediaGUID:    makeMediaGUID(guid),
			VideoGUID:    makeVideoGUID(guid),
			SeasonGUID:   makeSeasonGUID(guid),
			Title:        cleanDisplayTitle(it.Title),
			Source:       strings.TrimSpace(it.Source),
			ShareURL:     url,
			SharePwd:     strings.TrimSpace(it.Password),
			FallbackURLs: fallbacks,
			Year:         extractYear(it.Title),
			PosterPath:   s.lookupPosterLocked(it.Title),
			Overview:     fmt.Sprintf("来源：%s · 月映夸克 4K 302 直连", strings.TrimSpace(it.Source)),
			IsTV:         isTV,
			EpisodeCount: epCount,
		}
		s.putLocked(vt)
		out = append(out, vt)
	}
	return out
}

func (s *virtualStore) putLocked(vt *VirtualTitle) {
	if _, exists := s.titles[vt.GUID]; !exists {
		s.order = append(s.order, vt.GUID)
	}
	s.titles[vt.GUID] = vt
	s.seasonToTV[vt.SeasonGUID] = vt.GUID
	s.mediaToRef[vt.MediaGUID] = mediaRef{TitleGUID: vt.GUID, EpIndex: 0}

	for len(s.order) > s.maxItems {
		oldest := s.order[0]
		s.order = s.order[1:]
		if old, ok := s.titles[oldest]; ok {
			delete(s.seasonToTV, old.SeasonGUID)
			delete(s.mediaToRef, old.MediaGUID)
			for _, ep := range old.Episodes {
				delete(s.episodeToRef, ep.GUID)
				delete(s.mediaToRef, ep.MediaGUID)
			}
			delete(s.titles, oldest)
		}
	}
}

func (s *virtualStore) SetChartSources(chartGUID string, sources []*VirtualTitle) {
	defer s.notifyMutate()
	s.mu.Lock()
	defer s.mu.Unlock()
	chart, ok := s.titles[chartGUID]
	if !ok {
		return
	}
	chart.Sources = sources
	chart.SourcesLoaded = true
	chart.IsTV = true
	for _, src := range sources {
		if src == nil {
			continue
		}
		src.ParentChartGUID = chartGUID
		src.IsTV = true
		if _, exists := s.titles[src.GUID]; !exists {
			s.order = append(s.order, src.GUID)
		}
		s.titles[src.GUID] = src
		s.seasonToTV[src.SeasonGUID] = src.GUID
		s.mediaToRef[src.MediaGUID] = mediaRef{TitleGUID: src.GUID, EpIndex: 0}
	}
}

func (s *virtualStore) SetEpisodes(titleGUID string, files []ShareFile) *VirtualTitle {
	s.mu.Lock()
	vt, ok := s.titles[titleGUID]
	if !ok {
		s.mu.Unlock()
		return nil
	}
	var vids []ShareFile
	for _, f := range files {
		if f.IsVideo {
			vids = append(vids, f)
		}
	}
	eps := make([]VirtualEpisode, 0, len(vids))
	if len(vids) == 0 {
		eg := makeEpGUID(vt.GUID, 0)
		ep := VirtualEpisode{
			GUID:      eg,
			MediaGUID: vt.MediaGUID,
			VideoGUID: vt.VideoGUID,
			Index:     0,
			Title:     "第 1 集 · 自动匹配",
			FileID:    "",
			FileName:  vt.Title,
		}
		eps = append(eps, ep)
		ref := mediaRef{TitleGUID: vt.GUID, EpIndex: 0, FileID: ""}
		s.episodeToRef[eg] = ref
		s.mediaToRef[vt.MediaGUID] = ref
	} else {
		for i, vf := range vids {
			eg := makeEpGUID(vt.GUID, i)
			mg := makeMediaGUID(eg)
			vg := makeVideoGUID(eg)
			name := strings.TrimSpace(vf.FileName)
			if name == "" {
				name = path.Base(vf.RelPath)
			}
			if name == "" || name == "." {
				name = fmt.Sprintf("第 %d 集", i+1)
			}
			ep := VirtualEpisode{
				GUID:      eg,
				MediaGUID: mg,
				VideoGUID: vg,
				Index:     i,
				Title:     name,
				FileID:    vf.FID,
				FileName:  name,
			}
			eps = append(eps, ep)
			ref := mediaRef{TitleGUID: vt.GUID, EpIndex: i, FileID: vf.FID}
			s.episodeToRef[eg] = ref
			s.mediaToRef[mg] = ref
		}
	}
	vt.Episodes = eps
	vt.Inspected = true
	vt.EpisodeCount = len(eps)
	if len(eps) > 1 {
		vt.IsTV = true
	} else if len(eps) == 1 {
		s.mediaToRef[vt.MediaGUID] = mediaRef{TitleGUID: vt.GUID, EpIndex: 0, FileID: eps[0].FileID}
	}
	fn := s.onMutate
	var snap []*VirtualTitle
	if fn != nil {
		snap = s.exportSnapshotLocked()
	}
	s.mu.Unlock()
	if fn != nil {
		fn(snap)
	}
	return vt
}

func (s *virtualStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.titles)
}

func (s *virtualStore) HasPosters() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.posterByTitle) > 0
}

func (s *virtualStore) GetTitle(guid string) *VirtualTitle {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.titles[guid]
}

func (s *virtualStore) ResolveSeason(seasonGUID string) *VirtualTitle {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if tvGUID, ok := s.seasonToTV[seasonGUID]; ok {
		return s.titles[tvGUID]
	}
	return nil
}

func (s *virtualStore) ResolveEpisode(epGUID string) (*VirtualTitle, *VirtualEpisode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ref, ok := s.episodeToRef[epGUID]
	if !ok {
		return nil, nil, false
	}
	vt := s.titles[ref.TitleGUID]
	if vt == nil || ref.EpIndex < 0 || ref.EpIndex >= len(vt.Episodes) {
		return nil, nil, false
	}
	ep := vt.Episodes[ref.EpIndex]
	return vt, &ep, true
}

func (s *virtualStore) ResolveMedia(mg string) (*VirtualTitle, mediaRef, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if ref, ok := s.mediaToRef[mg]; ok {
		if vt := s.titles[ref.TitleGUID]; vt != nil {
			return vt, ref, true
		}
	}
	if ref, ok := s.episodeToRef[mg]; ok {
		if vt := s.titles[ref.TitleGUID]; vt != nil {
			return vt, ref, true
		}
	}
	return nil, mediaRef{}, false
}

func isTVClientUA(ua string) bool {
	return parseClientProfile(ua).StrictCard
}

func fnOK(data any) map[string]any {
	return map[string]any{"code": 0, "msg": "", "data": data}
}

func buildListCard(vt *VirtualTitle, ua string) map[string]any {
	itemType := "Movie"
	seasons := 0
	localSeasons := 0
	localEps := 0
	if vt.IsTV {
		itemType = "TV"
		seasons = 1
		localSeasons = 1
		localEps = maxInt(1, vt.EpisodeCount)
		if len(vt.Episodes) > 0 {
			localEps = len(vt.Episodes)
		}
		if vt.FromChart && len(vt.Sources) > 0 {
			seasons = len(vt.Sources)
			localSeasons = len(vt.Sources)
		}
	}
	release := normalizeDate(vt.Year)
	status := "在线"
	if isTVClientUA(ua) {
		status = "1"
	}
	playItemGUID := vt.GUID
	if len(vt.Episodes) > 0 {
		playItemGUID = vt.Episodes[0].GUID
	}

	return map[string]any{
		"guid":                     vt.GUID,
		"video_guid":               vt.VideoGUID,
		"path":                     "",
		"runtime":                  0,
		"lan":                      "zh-CN",
		"imdb_id":                  "",
		"trim_id":                  "",
		"tv_title":                 "",
		"parent_guid":              "",
		"parent_title":             "",
		"title":                    vt.Title,
		"type":                     itemType,
		"genres":                   []string{},
		"poster":                   vt.PosterPath,
		"posters":                  vt.PosterPath,
		"poster_width":             0,
		"poster_height":            0,
		"is_favorite":              0,
		"watched":                  0,
		"watched_ts":               0,
		"vote_average":             formatRating(vt.Rating),
		"media_stream":             map[string]any{"resolutions": nil, "audio_type": nil, "color_range_type": nil},
		"release_date":             release,
		"season_number":            0,
		"episode_number":           0,
		"air_date":                 release,
		"number_of_seasons":        seasons,
		"number_of_episodes":       vt.EpisodeCount,
		"local_number_of_seasons":  localSeasons,
		"local_number_of_episodes": localEps,
		"status":                   status,
		"overview":                 vt.Overview,
		"ancestor_guid":            "",
		"ancestor_name":            vt.Title,
		"ancestor_category":        itemType,
		"ts":                       0,
		"duration":                 0,
		"single_child_guid":        "",
		"file_name":                "",
		"can_play":                 1,
		"play_item_guid":           playItemGUID,
		"play_error":               "",
	}
}

func buildSearchCard(vt *VirtualTitle, ua string) map[string]any {
	card := buildListCard(vt, ua)
	title := onlineTag + vt.Title
	if vt.Source != "" {
		title += " · " + vt.Source
	}
	card["title"] = title
	return card
}

func buildDetailItem(vt *VirtualTitle, ua string) map[string]any {
	isTV := vt.IsTV || vt.FromChart
	itemType := "Movie"
	seasons := 0
	localSeasons := 0
	epCount := vt.EpisodeCount
	if isTV {
		itemType = "TV"
		seasons = 1
		localSeasons = 1
		if len(vt.Episodes) > 0 {
			epCount = len(vt.Episodes)
		} else if vt.FromChart && len(vt.Sources) > 0 && len(vt.Sources[0].Episodes) > 0 {
			epCount = len(vt.Sources[0].Episodes)
		}
		if epCount < 1 {
			epCount = 1
		}
	}
	release := normalizeDate(vt.Year)
	status := "在线"
	if isTVClientUA(ua) {
		status = "1"
	}
	playItemGUID := vt.GUID
	if len(vt.Episodes) > 0 {
		playItemGUID = vt.Episodes[0].GUID
	} else if vt.FromChart && len(vt.Sources) > 0 && len(vt.Sources[0].Episodes) > 0 {
		playItemGUID = vt.Sources[0].Episodes[0].GUID
	}

	return map[string]any{
		"guid":                     vt.GUID,
		"imdb_id":                  "",
		"trim_id":                  "",
		"tv_title":                 "",
		"parent_title":             "",
		"title":                    vt.Title,
		"logos":                    "",
		"original_title":           "",
		"backdrops":                vt.PosterPath,
		"posters":                  vt.PosterPath,
		"poster_width":             0,
		"poster_height":            0,
		"vote_average":             formatRating(vt.Rating),
		"genres":                   []string{},
		"content_ratings":          "",
		"release_date":             release,
		"runtime":                  0,
		"production_countries":     []string{},
		"overview":                 vt.Overview,
		"is_favorite":              0,
		"is_watched":               0,
		"watched_ts":               0,
		"air_date":                 release,
		"season_number":            0,
		"number_of_seasons":        seasons,
		"number_of_episodes":       epCount,
		"local_number_of_episodes": epCount,
		"local_number_of_seasons":  localSeasons,
		"can_play":                 1,
		"type":                     itemType,
		"play_error":               "",
		"parent_guid":              "",
		"ancestor_guid":            "",
		"ancestor_name":            vt.Title,
		"ancestor_category":        itemType,
		"play_item_guid":           playItemGUID,
		"duration":                 0,
		"logic_type":               0,
		"status":                   status,
		"media_stream":             map[string]any{"resolutions": nil, "audio_type": nil, "color_range_type": nil},
	}
}

func buildSeasonDetailItem(parent *VirtualTitle, src *VirtualTitle, seasonNum int) map[string]any {
	release := normalizeDate(parent.Year)
	if release == "" {
		release = normalizeDate(src.Year)
	}
	epCount := src.EpisodeCount
	if len(src.Episodes) > 0 {
		epCount = len(src.Episodes)
	}
	if epCount < 1 {
		epCount = 1
	}
	title := src.SourceLabel
	if title == "" {
		title = fmt.Sprintf("源 %d", seasonNum)
	}
	playItemGUID := src.GUID
	if len(src.Episodes) > 0 {
		playItemGUID = src.Episodes[0].GUID
	}
	return map[string]any{
		"guid":                     src.SeasonGUID,
		"imdb_id":                  "",
		"trim_id":                  "",
		"tv_title":                 parent.Title,
		"parent_title":             parent.Title,
		"title":                    title,
		"logos":                    "",
		"original_title":           "",
		"backdrops":                parent.PosterPath,
		"posters":                  parent.PosterPath,
		"poster_width":             0,
		"poster_height":            0,
		"vote_average":             formatRating(parent.Rating),
		"genres":                   []string{},
		"content_ratings":          "",
		"release_date":             release,
		"runtime":                  0,
		"production_countries":     []string{},
		"overview":                 src.Overview,
		"is_favorite":              0,
		"is_watched":               0,
		"watched_ts":               0,
		"air_date":                 release,
		"season_number":            seasonNum,
		"number_of_seasons":        len(parent.Sources),
		"number_of_episodes":       epCount,
		"local_number_of_episodes": epCount,
		"local_number_of_seasons":  maxInt(1, len(parent.Sources)),
		"can_play":                 1,
		"type":                     "Season",
		"play_error":               "",
		"parent_guid":              parent.GUID,
		"ancestor_guid":            "",
		"ancestor_name":            parent.Title,
		"ancestor_category":        "TV",
		"play_item_guid":           playItemGUID,
		"duration":                 0,
		"logic_type":               0,
		"status":                   "1",
		"media_stream":             map[string]any{"resolutions": nil, "audio_type": nil, "color_range_type": nil},
	}
}

func buildEpisodeDetailItem(vt *VirtualTitle, ep *VirtualEpisode) map[string]any {
	release := normalizeDate(vt.Year)
	return map[string]any{
		"guid":                     ep.GUID,
		"imdb_id":                  "",
		"trim_id":                  "",
		"tv_title":                 vt.Title,
		"parent_title":             "第 1 季",
		"title":                    ep.Title,
		"logos":                    "",
		"original_title":           "",
		"backdrops":                vt.PosterPath,
		"posters":                  vt.PosterPath,
		"poster_width":             0,
		"poster_height":            0,
		"vote_average":             formatRating(vt.Rating),
		"genres":                   []string{},
		"content_ratings":          "",
		"release_date":             release,
		"runtime":                  0,
		"production_countries":     []string{},
		"overview":                 vt.Overview,
		"is_favorite":              0,
		"is_watched":               0,
		"watched_ts":               0,
		"air_date":                 release,
		"season_number":            1,
		"episode_number":           ep.Index + 1,
		"number_of_seasons":        1,
		"number_of_episodes":       maxInt(1, vt.EpisodeCount),
		"local_number_of_episodes": maxInt(1, len(vt.Episodes)),
		"local_number_of_seasons":  1,
		"can_play":                 1,
		"type":                     "Episode",
		"play_error":               "",
		"parent_guid":              vt.SeasonGUID,
		"ancestor_guid":            "",
		"ancestor_name":            vt.Title,
		"ancestor_category":        "TV",
		"play_item_guid":           ep.GUID,
		"duration":                 0,
		"logic_type":               0,
		"status":                   "1",
		"media_stream":             map[string]any{"resolutions": nil, "audio_type": nil, "color_range_type": nil},
	}
}

func buildInlineSeasonList(vt *VirtualTitle) []map[string]any {
	if vt == nil {
		return []map[string]any{}
	}
	seasonGUID := vt.SeasonGUID
	epCount := maxInt(1, vt.EpisodeCount)
	localEps := maxInt(1, len(vt.Episodes))
	if len(vt.Sources) > 0 && vt.Sources[0] != nil {
		src := vt.Sources[0]
		seasonGUID = src.SeasonGUID
		epCount = maxInt(1, src.EpisodeCount)
		if len(src.Episodes) > 0 {
			localEps = len(src.Episodes)
			epCount = len(src.Episodes)
		}
	}
	return []map[string]any{{
		"guid":                     seasonGUID,
		"lan":                      "zh-CN",
		"type":                     "Season",
		"title":                    "第 1 季",
		"poster":                   vt.PosterPath,
		"posters":                  vt.PosterPath,
		"parent_guid":              vt.GUID,
		"parent_title":             vt.Title,
		"tv_title":                 vt.Title,
		"season_number":            1,
		"number_of_seasons":        1,
		"number_of_episodes":       epCount,
		"local_number_of_episodes": localEps,
		"can_play":                 nil,
		"status":                   "1",
		"ancestor_name":            vt.Title,
		"ancestor_category":        "TV",
	}}
}

func buildSeasonList(vt *VirtualTitle) []map[string]any {
	if vt.FromChart && len(vt.Sources) > 0 {
		out := make([]map[string]any, 0, len(vt.Sources))
		total := len(vt.Sources)
		for i, src := range vt.Sources {
			if src == nil {
				continue
			}
			label := src.SourceLabel
			if label == "" {
				label = fmt.Sprintf("源 %d", i+1)
			}
			epCount := maxInt(1, src.EpisodeCount)
			localEps := maxInt(1, len(src.Episodes))
			out = append(out, map[string]any{
				"guid":                     src.SeasonGUID,
				"lan":                      "zh-CN",
				"type":                     "Season",
				"title":                    label,
				"poster":                   vt.PosterPath,
				"posters":                  vt.PosterPath,
				"parent_guid":              vt.GUID,
				"parent_title":             vt.Title,
				"tv_title":                 vt.Title,
				"season_number":            i + 1,
				"number_of_seasons":        total,
				"number_of_episodes":       epCount,
				"local_number_of_episodes": localEps,
				"can_play":                 nil,
				"status":                   "1",
				"ancestor_name":            vt.Title,
				"ancestor_category":        "TV",
			})
		}
		return out
	}
	if !vt.IsTV {
		return []map[string]any{}
	}
	epCount := maxInt(1, vt.EpisodeCount)
	localEps := maxInt(1, len(vt.Episodes))
	return []map[string]any{{
		"guid":                     vt.SeasonGUID,
		"lan":                      "zh-CN",
		"type":                     "Season",
		"title":                    "第 1 季",
		"poster":                   vt.PosterPath,
		"posters":                  vt.PosterPath,
		"parent_guid":              vt.GUID,
		"parent_title":             vt.Title,
		"tv_title":                 vt.Title,
		"season_number":            1,
		"number_of_seasons":        1,
		"number_of_episodes":       epCount,
		"local_number_of_episodes": localEps,
		"can_play":                 nil,
		"status":                   "1",
		"ancestor_name":            vt.Title,
		"ancestor_category":        "TV",
	}}
}

func buildEpisodeList(vt *VirtualTitle) []map[string]any {
	if !vt.IsTV || len(vt.Episodes) == 0 {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(vt.Episodes))
	for _, ep := range vt.Episodes {
		out = append(out, map[string]any{
			"guid":              ep.GUID,
			"lan":               "zh-CN",
			"type":              "Episode",
			"title":             ep.Title,
			"parent_guid":       vt.SeasonGUID,
			"parent_title":      "第 1 季",
			"tv_title":          vt.Title,
			"season_number":     1,
			"episode_number":    ep.Index + 1,
			"can_play":          1,
			"play_item_guid":    ep.GUID,
			"poster":            vt.PosterPath,
			"media_guid":        ep.MediaGUID,
			"video_guid":        ep.VideoGUID,
			"audio_guid":        "",
			"subtitle_guid":     "",
			"status":            "1",
			"ancestor_name":     "🌙月映夸克4K",
			"ancestor_category": "TV",
		})
	}
	return out
}

const (
	sourceBitrateBase = 90000000
	sourceBitrateStep = 1000000
)

func sourceBitrate(idx int) int {
	b := sourceBitrateBase - idx*sourceBitrateStep
	if b < sourceBitrateStep {
		b = sourceBitrateStep
	}
	return b
}

func sourceIndexFromBitrate(bitrate int) (int, bool) {
	if bitrate <= 0 || bitrate > sourceBitrateBase {
		return 0, false
	}
	diff := sourceBitrateBase - bitrate
	if diff%sourceBitrateStep != 0 {
		return 0, false
	}
	idx := diff / sourceBitrateStep
	if idx < 0 || idx >= 32 {
		return 0, false
	}
	return idx, true
}

func buildQualityOptions(sources []*VirtualTitle, maxSources int) []map[string]any {
	if maxSources <= 0 {
		maxSources = 6
	}
	if len(sources) == 0 {
		return []map[string]any{{"resolution": "4k", "name": "夸克 4K", "bitrate": sourceBitrate(0), "progressive": true, "is_m3u8": true, "index": 0}}
	}
	limit := len(sources)
	if limit > maxSources {
		limit = maxSources
	}
	out := make([]map[string]any, 0, limit)
	for i := 0; i < limit; i++ {
		src := sources[i]
		if src == nil {
			continue
		}
		label := strings.TrimSpace(src.SourceLabel)
		if label == "" {
			label = fmt.Sprintf("源%d · 夸克4K", i+1)
		}
		out = append(out, map[string]any{
			"resolution":  label,
			"name":        label,
			"bitrate":     sourceBitrate(i),
			"progressive": true,
			"is_m3u8":     true,
			"index":       i,
		})
	}
	if len(out) == 0 {
		return []map[string]any{{"resolution": "4k", "name": "夸克 4K", "bitrate": sourceBitrate(0), "progressive": true, "is_m3u8": true, "index": 0}}
	}
	return out
}

func buildStreamList(vt *VirtualTitle, mg, vg string) map[string]any {
	return buildStreamListWithQualities(vt, mg, vg, nil)
}

func buildStreamListWithQualities(vt *VirtualTitle, mg, vg string, qualities []map[string]any) map[string]any {
	if len(qualities) == 0 {
		qualities = []map[string]any{{"resolution": "4k", "name": "夸克 4K", "bitrate": sourceBitrate(0), "progressive": true, "is_m3u8": true, "index": 0}}
	}
	title := "4K"
	if vt != nil && vt.Title != "" {
		title = vt.Title
	}
	return map[string]any{
		"files": []map[string]any{{
			"guid":                    mg,
			"path":                    "在线/" + title + ".m3u8",
			"file_name":               title + ".m3u8",
			"size":                    0,
			"timestamp":               0,
			"type":                    1,
			"sort_num":                0,
			"can_play":                1,
			"play_error":              "",
			"create_time":             0,
			"update_time":             0,
			"parent_fv_guid":          "",
			"file_birth_time":         0,
			"progress_thumb_hash_dir": "",
		}},
		"video_streams": []map[string]any{{
			"media_guid":           mg,
			"title":                "夸克 4K",
			"guid":                 vg,
			"resolution_type":      "4k",
			"color_range_type":     "SDR",
			"codec_name":           "h264",
			"codec_type":           "video",
			"color_range":          "tv",
			"profile":              "High",
			"index":                0,
			"width":                3840,
			"height":               2160,
			"coded_width":          0,
			"coded_height":         0,
			"display_aspect_ratio": "16:9",
			"pix_fmt":              "yuv420p",
			"level":                "51",
			"duration":             0,
			"dv_profile":           0,
			"refs":                 1,
			"r_frame_rate":         "25 fps",
			"avg_frame_rate":       "25 fps",
			"bits_per_raw_sample":  "8",
			"bps":                  sourceBitrate(0),
			"progressive":          1,
			"bit_depth":            8,
			"wrapper":              "HLS",
			"is_bluray":            false,
		}},
		"audio_streams":      []any{},
		"subtitle_streams":   []any{},
		"qualities":          qualities,
		"cloud_storage_info": nil,
	}
}

func buildEpisodePlayInfo(vt *VirtualTitle, ep *VirtualEpisode, ua string) map[string]any {
	prof := parseClientProfile(ua)
	mg := ep.MediaGUID
	playLink := ""
	if strings.TrimSpace(mg) != "" {
		if prof.IsMobile || prof.IsTV {
			playLink = "/v/media/mc/" + mg + "/direct"
		} else {
			playLink = "/v/media/mc/" + mg + "/main.m3u8?q=4k&mode=hls"
		}
	}
	grandGUID := vt.ParentChartGUID
	if grandGUID == "" {
		grandGUID = vt.GUID
	}
	return map[string]any{
		"grand_guid":              grandGUID,
		"guid":                    ep.GUID,
		"parent_guid":             vt.SeasonGUID,
		"play_config":             nil,
		"ts":                      0,
		"type":                    "Episode",
		"video_guid":              ep.VideoGUID,
		"audio_guid":              "",
		"subtitle_guid":           "",
		"media_guid":              mg,
		"play_link":               playLink,
		"item":                    normalizeDetailForClient(buildEpisodeDetailItem(vt, ep), ua),
		"direct_link_audio_index": -1,
	}
}

func buildPlayInfo(vt *VirtualTitle, mg, vg, itemGUID, ua string) map[string]any {
	itemType := "Movie"
	if vt.IsTV {
		itemType = "TV"
	}
	prof := parseClientProfile(ua)
	playLink := ""
	if strings.TrimSpace(mg) != "" {
		if prof.IsMobile || prof.IsTV {
			playLink = "/v/media/mc/" + mg + "/direct"
		} else {
			playLink = "/v/media/mc/" + mg + "/main.m3u8?q=4k&mode=hls"
		}
	}
	return map[string]any{
		"grand_guid":              "",
		"guid":                    itemGUID,
		"parent_guid":             "",
		"play_config":             nil,
		"ts":                      0,
		"type":                    itemType,
		"video_guid":              vg,
		"audio_guid":              "",
		"subtitle_guid":           "",
		"media_guid":              mg,
		"play_link":               playLink,
		"item":                    normalizeDetailForClient(buildDetailItem(vt, ua), ua),
		"direct_link_audio_index": -1,
	}
}

func buildPlayResponse(mg, vg, link, wrapper string) map[string]any {
	if wrapper == "" {
		wrapper = "HLS"
	}
	return map[string]any{
		"code": 0,
		"msg":  "",
		"data": map[string]any{
			"audio_guid":                   "",
			"audio_index":                  -1,
			"hls_time":                     6,
			"is_subtitle_external":         0,
			"media_guid":                   mg,
			"play_link":                    link,
			"subtitle_guid":                "",
			"subtitle_index":               -1,
			"subtitle_link":                "",
			"video_guid":                   vg,
			"video_index":                  0,
			"wrapper":                      wrapper,
			"non_fatal_errno":              nil,
			"video_encoder":                "",
			"not_supported_resolution":     "",
			"supported_highest_resolution": "",
		},
	}
}

func buildPersonList(vt *VirtualTitle) map[string]any {
	list := make([]map[string]any, 0)
	if vt != nil && vt.Overview != "" {
		parts := strings.Split(vt.Overview, "/")
		if len(parts) >= 4 {
			names := strings.Fields(parts[len(parts)-1])
			for i, name := range names {
				n := strings.TrimSpace(strings.Trim(name, "·,，"))
				if n == "" || strings.Contains(n, "集") || i >= 8 {
					continue
				}
				list = append(list, map[string]any{
					"guid":   md5Hex("person:" + n),
					"name":   n,
					"role":   "演职员",
					"avatar": "",
				})
			}
		}
	}
	return map[string]any{"list": list}
}

func buildHistoryItem(vt *VirtualTitle, ep *VirtualEpisode, rec PlayProgressRecord) map[string]any {
	if vt == nil {
		return map[string]any{}
	}
	itemGUID := vt.GUID
	typ := "Movie"
	tvTitle := ""
	parentGUID := ""
	parentTitle := ""
	seasonNum := 0
	epNum := 0
	display := vt.Title
	if ep != nil {
		itemGUID = ep.GUID
		typ = "Episode"
		tvTitle = vt.Title
		parentGUID = vt.SeasonGUID
		parentTitle = "第 1 季"
		seasonNum = 1
		epNum = ep.Index + 1
		display = ep.Title
	}
	release := normalizeDate(vt.Year)
	return map[string]any{
		"guid":                     itemGUID,
		"lan":                      "zh-CN",
		"imdb_id":                  "",
		"tv_title":                 tvTitle,
		"parent_guid":              parentGUID,
		"parent_title":             parentTitle,
		"title":                    display,
		"type":                     typ,
		"poster":                   vt.PosterPath,
		"posters":                  vt.PosterPath,
		"backdrops":                vt.PosterPath,
		"vote_average":             formatRating(vt.Rating),
		"release_date":             release,
		"air_date":                 release,
		"season_number":            seasonNum,
		"episode_number":           epNum,
		"ts":                       rec.TS,
		"duration":                 rec.Duration,
		"watched":                  0,
		"is_watched":               0,
		"is_favorite":              0,
		"status":                   "1",
		"can_play":                 1,
		"play_item_guid":           itemGUID,
		"media_guid":               rec.MediaGUID,
		"ancestor_name":            VLibMoonCastTitle,
		"ancestor_category":        typ,
	}
}

func applyStateMarks(card map[string]any, st *StateStore, guid string) {
	if card == nil || st == nil || guid == "" {
		return
	}
	if st.IsFavorite(guid) {
		card["is_favorite"] = 1
	}
	if st.IsWatched(guid) {
		card["is_watched"] = 1
		card["watched"] = 1
	}
	if rec, ok := st.GetPlayRecord(guid); ok {
		card["ts"] = rec.TS
		card["watched_ts"] = rec.TS
		if rec.Duration > 0 {
			card["duration"] = rec.Duration
		}
	}
}