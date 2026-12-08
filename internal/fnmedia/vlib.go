package fnmedia

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

const (
	VLibMoonCastGUID  = "mc-vlib-quark-4k-000000000000001"
	VLibMoonCastTitle = "🌙 月映夸克 4K"
	vlibDirPrefix     = "mc-dir-"
)

func makeDirGUID(chartGUID string) string {
	return vlibDirPrefix + chartGUID
}

func parseDirGUID(guid string) (string, bool) {
	if !strings.HasPrefix(guid, vlibDirPrefix) {
		return "", false
	}
	chartGUID := strings.TrimPrefix(guid, vlibDirPrefix)
	if chartGUID == "" {
		return "", false
	}
	return chartGUID, true
}

func isVLibCategory(category string) bool {
	c := strings.TrimSpace(category)
	return strings.EqualFold(c, "Mix") || c == VLibMoonCastGUID
}

func buildVLibDirItem(vt *VirtualTitle) map[string]any {
	if vt == nil {
		return map[string]any{}
	}
	poster := strings.TrimSpace(vt.PosterPath)
	release := normalizeDate(vt.Year)
	return map[string]any{
		"guid":                     makeDirGUID(vt.GUID),
		"video_guid":               vt.VideoGUID,
		"lan_name":                 vt.Title,
		"title":                    vt.Title,
		"original_title":           vt.Title,
		"type":                     "Directory",
		"posters":                  poster,
		"poster":                   poster,
		"path":                     "",
		"runtime":                  0,
		"overview":                 vt.Overview,
		"vote_average":             formatRating(vt.Rating),
		"release_date":             release,
		"air_date":                 release,
		"ancestor_guid":            VLibMoonCastGUID,
		"ancestor_name":            VLibMoonCastTitle,
		"ancestor_category":        "Mix",
		"parent_guid":              VLibMoonCastGUID,
		"parent_title":             VLibMoonCastTitle,
		"can_play":                 0,
		"play_item_guid":           "",
		"play_error":               "",
		"number_of_episodes":       0,
		"number_of_seasons":        0,
		"local_number_of_episodes": 0,
		"local_number_of_seasons":  0,
		"season_number":            0,
		"episode_number":           0,
		"status":                   "1",
		"media_stream":             map[string]any{"resolutions": nil, "audio_type": nil, "color_range_type": nil},
	}
}

func posterTokenPath(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if u == "" || !strings.HasPrefix(u, "http") {
		return ""
	}
	tok := base64.RawURLEncoding.EncodeToString([]byte(u))
	return "/mc-poster/" + tok + ".jpg"
}

func decodePosterToken(token string) string {
	t := strings.TrimSpace(token)
	if idx := strings.LastIndexByte(t, '.'); idx > 0 {
		t = t[:idx]
	}
	raw, err := base64.RawURLEncoding.DecodeString(t)
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return ""
	}
	return u
}

func injectDoubanLibsIntoMediaDBList(payload map[string]any, defs []DoubanChartDef, postersByID map[string][]string) map[string]any {
	if payload == nil {
		payload = map[string]any{"code": 0, "msg": "", "data": []any{}}
	}
	var existing []map[string]any
	if rawList, ok := payload["data"].([]any); ok {
		for _, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			g, _ := m["guid"].(string)
			if strings.HasPrefix(g, VLibPrefix) {
				continue
			}
			existing = append(existing, m)
		}
	}

	sort.SliceStable(existing, func(i, j int) bool {
		return toFloat64(existing[i]["sort_num"]) > toFloat64(existing[j]["sort_num"])
	})

	merged := make([]any, 0, len(defs)+len(existing))
	for _, def := range defs {
		posters := postersByID[def.ID]
		mainPoster := ""
		if len(posters) > 0 {
			mainPoster = posters[0]
		}
		merged = append(merged, map[string]any{
			"guid":             def.GUID,
			"title":            def.Title,
			"poster":           mainPoster,
			"posters":          posters,
			"category":         def.Category,
			"view_type":        0,
			"poster_type":      0,
			"refresh_disabled": true,
		})
	}
	for _, m := range existing {
		merged = append(merged, m)
	}

	total := len(merged)
	for i, item := range merged {
		if m, ok := item.(map[string]any); ok {
			m["sort_num"] = (total - i) * 1000
		}
	}
	payload["data"] = merged
	return payload
}

func injectDoubanLibsSum(payload map[string]any, countsByGUID map[string]int) map[string]any {
	if payload == nil {
		payload = map[string]any{"code": 0, "msg": "", "data": map[string]any{}}
	}
	dataMap, ok := payload["data"].(map[string]any)
	if !ok || dataMap == nil {
		dataMap = map[string]any{}
		payload["data"] = dataMap
	}
	payload["code"] = 0
	payload["msg"] = ""

	added := 0
	for guid, count := range countsByGUID {
		if guid == "" || count <= 0 {
			continue
		}
		dataMap[guid] = count
		added += count
	}
	if added > 0 {
		prevTotal := int(toFloat64(dataMap["total"]))
		dataMap["total"] = prevTotal + added
	}
	return payload
}

func buildDoubanLibDetail(def DoubanChartDef, posters []string) map[string]any {
	mainPoster := ""
	if len(posters) > 0 {
		mainPoster = posters[0]
	}
	return map[string]any{
		"guid":                 def.GUID,
		"name":                 def.Title,
		"category":             def.Category,
		"dir_list":             []string{},
		"lan":                  "zh-CN",
		"auto_scrap_subtitle":  0,
		"include_adult":        false,
		"subtitle_lan":         "zh-CN",
		"poster":               mainPoster,
		"poster_type":          0,
		"posters":              posters,
		"view_type":            0,
		"last_update_time":     0,
		"sort_num":             0,
		"auto_progress_thumb":  0,
		"skip_filesize":        0,
		"prefer_local_nfo":     0,
		"refresh_disabled":     true,
	}
}

func buildDoubanLibRootItem(def DoubanChartDef, count int) map[string]any {
	return map[string]any{
		"guid":                     def.GUID,
		"type":                     "MediaDB",
		"title":                    def.Title,
		"can_play":                 1,
		"number_of_episodes":       count,
		"local_number_of_episodes": count,
		"ancestor_guid":            "",
		"ancestor_name":            "",
		"ancestor_category":        "",
		"poster":                   "",
		"logic_type":               0,
		"play_item_guid":           "",
		"play_error":               "",
		"status":                   "1",
	}
}

func buildDoubanLibItemListResponse(def DoubanChartDef, titles []*VirtualTitle, page, pageSize int, ua string, sourceMode string) map[string]any {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 24
	}
	total := len(titles)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	folderMode := strings.EqualFold(strings.TrimSpace(sourceMode), "folder")

	rows := make([]any, 0, end-start)
	for _, vt := range titles[start:end] {
		card := buildListCard(vt, ua)
		poster := strings.TrimSpace(vt.PosterPath)

		card["ancestor_guid"] = def.GUID
		card["ancestor_name"] = def.Title
		card["ancestor_category"] = def.Category
		card["parent_guid"] = def.GUID
		card["poster"] = poster
		card["posters"] = poster

		if folderMode {
			card["guid"] = makeDirGUID(vt.GUID)
			card["type"] = "Directory"
			card["title"] = vt.Title
			card["lan_name"] = vt.Title
			card["original_title"] = vt.Title
			card["can_play"] = 0
			card["play_item_guid"] = ""
			card["play_error"] = ""
			card["number_of_seasons"] = 0
			card["local_number_of_seasons"] = 0
			card["number_of_episodes"] = 0
			card["local_number_of_episodes"] = 0
		} else {
			card["guid"] = vt.GUID
			card["can_play"] = 1
			card["play_item_guid"] = vt.GUID
			card["play_error"] = ""
			epCount := maxInt(1, vt.EpisodeCount)
			if def.Category == "Movie" && !vt.IsTV {
				card["type"] = "Movie"
				card["number_of_seasons"] = 0
				card["local_number_of_seasons"] = 0
				card["number_of_episodes"] = 0
				card["local_number_of_episodes"] = 0
			} else {
				card["type"] = "TV"
				card["number_of_seasons"] = 1
				card["local_number_of_seasons"] = 1
				card["number_of_episodes"] = epCount
				card["local_number_of_episodes"] = epCount
			}
		}

		card = normalizeCardForClient(card, ua)
		rows = append(rows, card)
	}

	return fnOK(map[string]any{
		"mdb_name":     def.Title,
		"mdb_category": def.Category,
		"top_dir":      "",
		"dir":          def.Title,
		"total":        total,
		"list":         rows,
		"jump_list":    nil,
	})
}

func buildTagGenresResponse(genres []string, years []string) map[string]any {
	genreObjs := make([]map[string]any, 0, len(genres))
	for _, g := range genres {
		genreObjs = append(genreObjs, map[string]any{"id": g, "name": g})
	}
	return fnOK(map[string]any{
		"genres": genres,
		"years":  years,
		"list":   genreObjs,
	})
}

func injectVLibIntoMediaDBList(payload map[string]any, posters []string) map[string]any {
	if payload == nil {
		payload = map[string]any{"code": 0, "msg": "", "data": []any{}}
	}
	var existing []map[string]any
	if rawList, ok := payload["data"].([]any); ok {
		for _, item := range rawList {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if g, _ := m["guid"].(string); g == VLibMoonCastGUID {
				continue
			}
			existing = append(existing, m)
		}
	}

	sort.SliceStable(existing, func(i, j int) bool {
		return toFloat64(existing[i]["sort_num"]) > toFloat64(existing[j]["sort_num"])
	})

	var mainPoster string
	if len(posters) > 0 {
		mainPoster = posters[0]
	}
	vlibCard := map[string]any{
		"guid":             VLibMoonCastGUID,
		"title":            VLibMoonCastTitle,
		"poster":           mainPoster,
		"posters":          posters,
		"category":         "Mix",
		"view_type":        0,
		"poster_type":      0,
		"refresh_disabled": true,
	}

	merged := make([]any, 0, len(existing)+1)
	merged = append(merged, vlibCard)
	for _, m := range existing {
		merged = append(merged, m)
	}

	total := len(merged)
	for i, item := range merged {
		if m, ok := item.(map[string]any); ok {
			m["sort_num"] = (total - i) * 1000
		}
	}
	payload["data"] = merged
	return payload
}

func injectVirtualLibrary(payload map[string]any, posters []string) map[string]any {
	return injectVLibIntoMediaDBList(payload, posters)
}

func toFloat64(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	default:
		return 0
	}
}

func buildVLibItemListResponse(titles []*VirtualTitle, page, pageSize int, ua string) map[string]any {
	return buildDoubanLibItemListResponse(DoubanChartDef{
		GUID:     VLibMoonCastGUID,
		Title:    VLibMoonCastTitle,
		Category: "Mix",
	}, titles, page, pageSize, ua, "folder")
}

func buildLinkChoicesListResponse(parent *VirtualTitle, choices []*VirtualTitle, page, pageSize int, ua string) map[string]any {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 24
	}
	total := len(choices)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	parentTitle := VLibMoonCastTitle
	parentGUID := VLibMoonCastGUID
	if parent != nil {
		parentTitle = parent.Title
		parentGUID = makeDirGUID(parent.GUID)
	}

	rows := make([]any, 0, end-start)
	for idx, vt := range choices[start:end] {
		card := buildListCard(vt, ua)
		if vt.SourceLabel != "" {
			card["title"] = vt.SourceLabel
		} else {
			card["title"] = formatSourceDropdownLabel(start+idx, parentTitle, vt.Title, vt.Source)
		}
		card["ancestor_guid"] = VLibMoonCastGUID
		card["ancestor_name"] = VLibMoonCastTitle
		card["ancestor_category"] = "Mix"
		card["parent_guid"] = parentGUID
		card["parent_title"] = parentTitle
		card = normalizeCardForClient(card, ua)
		rows = append(rows, card)
	}

	return fnOK(map[string]any{
		"mdb_name":     VLibMoonCastTitle,
		"mdb_category": "Mix",
		"top_dir":      VLibMoonCastTitle,
		"dir":          parentTitle,
		"total":        total,
		"list":         rows,
		"jump_list":    nil,
	})
}

func parsePageArgs(body map[string]any, r *http.Request) (int, int) {
	page := int(toFloat64(body["page"]))
	if page <= 0 {
		page = int(toFloat64(body["page_index"]))
	}
	if page <= 0 {
		if v := r.URL.Query().Get("page"); v != "" {
			page, _ = strconv.Atoi(v)
		}
	}
	if page <= 0 {
		page = 1
	}

	pageSize := int(toFloat64(body["page_size"]))
	if pageSize <= 0 {
		if v := r.URL.Query().Get("page_size"); v != "" {
			pageSize, _ = strconv.Atoi(v)
		}
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 24
	}

	if off, ok := body["offset"]; ok && off != nil {
		offset := int(toFloat64(off))
		if offset >= 0 && pageSize > 0 {
			page = offset/pageSize + 1
		}
	}
	return page, pageSize
}

func formatRating(r float64) string {
	if r <= 0 {
		return "0"
	}
	return fmt.Sprintf("%.1f", r)
}

func buildVLibDetail(posters []string) map[string]any {
	return buildDoubanLibDetail(DoubanChartDef{
		GUID:     VLibMoonCastGUID,
		Title:    VLibMoonCastTitle,
		Category: "Mix",
	}, posters)
}

func injectVirtualLibrarySum(payload map[string]any, count int) map[string]any {
	if count <= 0 {
		counts := map[string]int{}
		return injectDoubanLibsSum(payload, counts)
	}
	return injectDoubanLibsSum(payload, map[string]int{VLibMoonCastGUID: count})
}

func buildVLibRootItem(count int) map[string]any {
	return buildDoubanLibRootItem(DoubanChartDef{
		GUID:     VLibMoonCastGUID,
		Title:    VLibMoonCastTitle,
		Category: "Mix",
	}, count)
}
