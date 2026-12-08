package fnmedia

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

type bridgeRouter struct {
	upstream     http.Handler
	store        *virtualStore
	orchestrator *PlayOrchestrator
	hlsBridge    *HLSBridge
	eventLog     *EventLog
	state        *StateStore
	charts       *ChartsCache
	suggester    *DoubanSuggester
	getConfig    func() FnMediaConfig
	deps         Deps

	srcFlightMu sync.Mutex
	srcFlights  map[string]chan struct{}
}

func newBridgeRouter(
	upstream http.Handler,
	store *virtualStore,
	orch *PlayOrchestrator,
	hls *HLSBridge,
	evLog *EventLog,
	state *StateStore,
	charts *ChartsCache,
	getConfig func() FnMediaConfig,
	deps Deps,
) *bridgeRouter {
	if getConfig == nil {
		getConfig = func() FnMediaConfig { return DefaultConfig() }
	}
	var sug *DoubanSuggester
	if deps.Chart != nil {
		sug = newDoubanSuggester()
	}
	return &bridgeRouter{
		upstream:     upstream,
		store:        store,
		orchestrator: orch,
		hlsBridge:    hls,
		eventLog:     evLog,
		state:        state,
		charts:       charts,
		suggester:    sug,
		getConfig:    getConfig,
		deps:         deps,
		srcFlights:   make(map[string]chan struct{}),
	}
}

func (b *bridgeRouter) cfg() FnMediaConfig {
	if b.getConfig != nil {
		return NormalizeConfig(b.getConfig())
	}
	return DefaultConfig()
}

func (b *bridgeRouter) logf(level, stage string, r *http.Request, status int, elapsedMs int64, msg string) {
	if b.eventLog == nil {
		return
	}
	client := "Unknown"
	method := ""
	reqPath := ""
	if r != nil {
		client = DetectClient(r.UserAgent())
		method = r.Method
		reqPath = r.URL.Path
	}
	b.eventLog.Add(LogEntry{
		Level:     level,
		Stage:     stage,
		Client:    client,
		Method:    method,
		Path:      reqPath,
		Status:    status,
		ElapsedMs: elapsedMs,
		Message:   msg,
	})
}

func needsUpstreamDiag(p string) bool {
	if strings.Contains(p, "/media/range") || strings.Contains(p, "/sys/img") || strings.Contains(p, "/subtitle/") {
		return false
	}
	if !strings.HasPrefix(p, "/v/api/v1/") {
		return false
	}
	rest := strings.TrimPrefix(p, "/v/api/v1/")
	prefixes := []string{"play/", "stream", "item/", "mdb/", "user/", "mediadb/", "person/", "favorite/"}
	for _, pref := range prefixes {
		if strings.HasPrefix(rest, pref) {
			return true
		}
	}
	return false
}

func (b *bridgeRouter) maybeLogNonOK(r *http.Request, statusCode int, started time.Time, body []byte) {
	logIt := statusCode >= 400
	var codeVal, msgVal any
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err == nil {
		codeVal = payload["code"]
		msgVal = payload["msg"]
		if !logIt && toFloat64(codeVal) != 0 {
			logIt = true
		}
	}
	if logIt {
		b.logf("warn", "nonok", r, statusCode, time.Since(started).Milliseconds(),
			fmt.Sprintf("api nonok code=%v msg=%q", codeVal, msgVal))
	}
}

func (b *bridgeRouter) forwardUpstreamWithDiag(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec := httptest.NewRecorder()
	b.upstream.ServeHTTP(rec, r)
	res := rec.Result()
	defer res.Body.Close()
	origBody, _ := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))
	b.maybeLogNonOK(r, res.StatusCode, started, origBody)
	copyHeaders(w.Header(), res.Header)
	w.WriteHeader(res.StatusCode)
	_, _ = w.Write(origBody)
}

func (b *bridgeRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == segProxyPath:
		if b.hlsBridge != nil {
			b.hlsBridge.ServeSegment(w, r)
			return
		}

	case p == "/v/media/mc/placeholder.ts" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		b.orchestrator.ServePlaceholderTS(w, r)
		return

	case strings.HasPrefix(p, "/v/media/mc/") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		rest := strings.TrimPrefix(p, "/v/media/mc/")
		switch {
		case strings.HasSuffix(rest, "/direct"):
			mg := strings.TrimSuffix(rest, "/direct")
			b.orchestrator.HandleDirectDeliver(w, r, mg)
			return
		case strings.HasSuffix(rest, "/play") || strings.HasSuffix(rest, "/main.m3u8"):
			mg := strings.TrimSuffix(rest, "/main.m3u8")
			mg = strings.TrimSuffix(mg, "/play")
			b.orchestrator.HandleMediaDeliver(w, r, mg)
			return
		}

	case strings.HasPrefix(p, "/v/api/v1/sys/img/mc-poster/") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		tok := strings.TrimPrefix(p, "/v/api/v1/sys/img/mc-poster/")
		b.servePoster(w, r, tok)
		return

	case strings.HasPrefix(p, "/mc-poster/") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		tok := strings.TrimPrefix(p, "/mc-poster/")
		b.servePoster(w, r, tok)
		return

	case p == "/v/api/v1/mediadb/list" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		b.handleMediaDBList(w, r)
		return

	case p == "/v/api/v1/mediadb/sum" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		b.handleMediaDBSum(w, r)
		return

	case strings.HasPrefix(p, "/v/api/v1/mdb/") && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		guid := strings.TrimPrefix(p, "/v/api/v1/mdb/")
		if def, ok := FindChartDefByGUID(guid); ok {
			b.handleDoubanLibDetail(w, r, def)
			return
		}

	case p == "/v/api/v1/item/list" && (r.Method == http.MethodPost || r.Method == http.MethodGet):
		if b.handleVLibItemList(w, r) {
			return
		}

	case (p == "/v/api/v1/tag/genres" || p == "/v/api/v1/tag/list") && (r.Method == http.MethodGet || r.Method == http.MethodPost):
		b.handleTagGenres(w, r)
		return

	case p == "/v/api/v1/search/list" && r.Method == http.MethodGet:
		b.handleSearchList(w, r)
		return

	case p == "/v/api/v1/favorite/list" && (r.Method == http.MethodPost || r.Method == http.MethodGet):
		b.handleFavoriteList(w, r)
		return

	case p == "/v/api/v1/play/list" && r.Method == http.MethodGet:
		b.handlePlayList(w, r)
		return

	case p == "/v/api/v1/media/p" && r.Method == http.MethodPost:
		b.handleMediaP(w, r)
		return

	case strings.HasPrefix(p, "/v/api/v1/person/list/") && (r.Method == http.MethodPost || r.Method == http.MethodGet):
		guid := strings.TrimPrefix(p, "/v/api/v1/person/list/")
		var vt *VirtualTitle
		if vt2, _, ok := b.store.ResolveEpisode(guid); ok {
			vt = vt2
		} else if src := b.store.ResolveSeason(guid); src != nil {
			vt = src
		} else if vt2 := b.store.GetTitle(guid); vt2 != nil {
			vt = vt2
		}
		if vt != nil {
			writeJSON(w, http.StatusOK, fnOK(buildPersonList(vt)))
			return
		}

	case p == "/v/api/v1/item/favorite" && (r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPost):
		body, raw := readJSONBody(r)
		guid := strField(body, "item_guid", "guid")
		if b.isVirtualRef(guid, "") {
			if b.state != nil {
				if r.Method == http.MethodDelete {
					b.state.SetFavorite(guid, false)
				} else {
					b.state.SetFavorite(guid, true)
				}
			}
			writeJSON(w, http.StatusOK, fnOK(nil))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/item/watched" && (r.Method == http.MethodPost || r.Method == http.MethodDelete):
		body, raw := readJSONBody(r)
		guid := strField(body, "item_guid", "guid")
		if b.isVirtualRef(guid, "") {
			if b.state != nil {
				b.state.SetWatched(guid, r.Method != http.MethodDelete)
			}
			writeJSON(w, http.StatusOK, fnOK(nil))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/play/setConfigByItem" && r.Method == http.MethodPost:
		body, raw := readJSONBody(r)
		guid := strField(body, "item_guid", "guid")
		if b.isVirtualRef(guid, "") {
			writeJSON(w, http.StatusOK, fnOK(nil))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/user/getData" && (r.Method == http.MethodPost || r.Method == http.MethodGet):
		body, raw := readJSONBody(r)
		guid := strField(body, "guid", "key")
		if guid == "" {
			guid = r.URL.Query().Get("guid")
		}
		if guid == "" {
			guid = r.URL.Query().Get("key")
		}
		if _, ok := FindChartDefByGUID(guid); ok || strings.HasPrefix(guid, "mc-") {
			writeJSON(w, http.StatusOK, fnOK(map[string]any{}))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case strings.HasPrefix(p, "/v/api/v1/item/") && r.Method == http.MethodGet:
		guid := strings.TrimPrefix(p, "/v/api/v1/item/")
		if def, ok := FindChartDefByGUID(guid); ok {
			count := 0
			if b.charts != nil {
				count = len(b.charts.GetOrWarm(r.Context(), def.ID))
			}
			writeJSON(w, http.StatusOK, fnOK(buildDoubanLibRootItem(def, count)))
			return
		}
		if chartGUID, ok := parseDirGUID(guid); ok {
			vt := b.store.GetTitle(chartGUID)
			if vt == nil && b.charts == nil {
				_ = b.ensureHotTitles(r.Context())
				vt = b.store.GetTitle(chartGUID)
			}
			if vt != nil {
				writeJSON(w, http.StatusOK, fnOK(buildVLibDirItem(vt)))
				return
			}
		}
		if vt := b.store.GetTitle(guid); vt != nil {
			if vt.FromChart {
				b.ensureChartSourcesLoaded(r.Context(), vt)
			} else {
				b.ensureEpisodesInspected(r.Context(), vt)
			}
			b.prearmFirstEpisode(vt)
			detail := buildDetailItem(vt, r.UserAgent())
			applyStateMarks(detail, b.state, guid)
			writeJSON(w, http.StatusOK, fnOK(normalizeDetailForClient(detail, r.UserAgent())))
			return
		}
		if vt, ep, ok := b.store.ResolveEpisode(guid); ok {
			detail := buildEpisodeDetailItem(vt, ep)
			applyStateMarks(detail, b.state, guid)
			writeJSON(w, http.StatusOK, fnOK(normalizeDetailForClient(detail, r.UserAgent())))
			return
		}
		if src := b.store.ResolveSeason(guid); src != nil {
			b.ensureEpisodesInspected(r.Context(), src)
			parent := b.store.GetTitle(src.ParentChartGUID)
			if parent == nil {
				parent = src
			}
			seasonNum := 1
			for i, s := range parent.Sources {
				if s != nil && s.GUID == src.GUID {
					seasonNum = i + 1
					break
				}
			}
			detail := buildSeasonDetailItem(parent, src, seasonNum)
			applyStateMarks(detail, b.state, guid)
			writeJSON(w, http.StatusOK, fnOK(normalizeDetailForClient(detail, r.UserAgent())))
			return
		}

	case strings.HasPrefix(p, "/v/api/v1/season/list/") && r.Method == http.MethodGet:
		guid := strings.TrimPrefix(p, "/v/api/v1/season/list/")
		if vt := b.store.GetTitle(guid); vt != nil {
			if vt.FromChart {
				b.ensureChartSourcesLoaded(r.Context(), vt)
			} else {
				b.ensureEpisodesInspected(r.Context(), vt)
			}
			cfg := b.cfg()
			if cfg.SourceSelectMode == "inline" && vt.FromChart {
				writeJSON(w, http.StatusOK, fnOK(buildInlineSeasonList(vt)))
				return
			}
			writeJSON(w, http.StatusOK, fnOK(buildSeasonList(vt)))
			return
		}

	case strings.HasPrefix(p, "/v/api/v1/episode/list/") && r.Method == http.MethodGet:
		guid := strings.TrimPrefix(p, "/v/api/v1/episode/list/")
		src := b.store.ResolveSeason(guid)
		if src == nil {
			if vt := b.store.GetTitle(guid); vt != nil {
				if vt.FromChart {
					b.ensureChartSourcesLoaded(r.Context(), vt)
					if len(vt.Sources) > 0 {
						src = vt.Sources[0]
					}
				} else {
					src = vt
				}
			}
		}
		if src != nil {
			b.ensureEpisodesInspected(r.Context(), src)
			b.prearmFirstEpisode(src)
			writeJSON(w, http.StatusOK, fnOK(buildEpisodeList(src)))
			return
		}

	case strings.HasPrefix(p, "/v/api/v1/stream/list/") && r.Method == http.MethodGet:
		guid := strings.TrimPrefix(p, "/v/api/v1/stream/list/")
		if b.handleStreamListByGUID(w, r, guid) {
			return
		}

	case p == "/v/api/v1/stream/list" && r.Method == http.MethodPost:
		body, raw := readJSONBody(r)
		guid := strField(body, "guid", "item_guid")
		if guid != "" && b.handleStreamListByGUID(w, r, guid) {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/stream" && r.Method == http.MethodPost:
		body, raw := readJSONBody(r)
		mg := strField(body, "media_guid")
		if mg != "" {
			if vt, _, ok := b.store.ResolveMedia(mg); ok && vt != nil {
				vg := strField(body, "video_guid")
				if vg == "" {
					vg = vt.VideoGUID
				}
				b.writeStreamListWithQualities(w, r.Context(), vt, mg, vg)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/play/info" && r.Method == http.MethodPost:
		body, raw := readJSONBody(r)
		guid := strField(body, "item_guid", "guid")
		if guid != "" && b.handlePlayInfoByGUID(w, r, guid) {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/play/play" && r.Method == http.MethodPost:
		body, raw := readJSONBody(r)
		mg := strField(body, "media_guid")
		ig := strField(body, "item_guid", "guid")
		vg := strField(body, "video_guid")

		if mg == "" && ig != "" {
			if resolvedMG, resolvedVG, vt, ok := b.resolvePlayMediaFromItemGUID(r.Context(), ig); ok {
				mg = resolvedMG
				if vg == "" {
					vg = resolvedVG
				}
				_ = vt
			}
		}

		if mg != "" {
			vt, _, ok := b.store.ResolveMedia(mg)
			if ok && vt != nil {
				if vg == "" {
					vg = vt.VideoGUID
				}
				b.logf("info", "play", r, http.StatusOK, 0, fmt.Sprintf("起播握手《%s》-> /v/media/mc/%s/play", vt.Title, shortMG(mg)))
				b.orchestrator.HandlePlayHandshake(w, r, mg, vg, "HLS")
				return
			}
		}

		if strings.HasPrefix(mg, "mc-") || strings.HasPrefix(ig, "mc-") {
			b.logf("warn", "unresolved", r, http.StatusOK, 0,
				fmt.Sprintf("play/play 无法解析虚拟条目 item_guid=%q media_guid=%q", ig, mg))
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case p == "/v/api/v1/play/record" && (r.Method == http.MethodPost || r.Method == http.MethodDelete):
		body, raw := readJSONBody(r)
		guid := strField(body, "item_guid", "guid")
		mg := strField(body, "media_guid")
		if b.isVirtualRef(guid, mg) {
			if b.state != nil {
				if r.Method == http.MethodDelete {
					b.state.DeletePlayRecord(guid)
				} else {
					rec := PlayProgressRecord{
						ItemGUID:  guid,
						TS:        int64(toFloat64(body["ts"])),
						Duration:  int64(toFloat64(body["duration"])),
						MediaGUID: mg,
					}
					b.fillPlayRecordMeta(&rec)
					b.state.RecordPlay(rec)
				}
			}
			writeJSON(w, http.StatusOK, fnOK(nil))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))

	case strings.HasPrefix(p, "/v/api/v1/media/range/") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		mg := strings.TrimPrefix(p, "/v/api/v1/media/range/")
		if _, _, ok := b.store.ResolveMedia(mg); ok {
			b.logf("info", "play", r, http.StatusFound, 0, fmt.Sprintf("原生客户端原画直连 /media/range (mg=%s)", shortMG(mg)))
			b.orchestrator.HandleDirectDeliver(w, r, mg)
			return
		}
	}

	if needsUpstreamDiag(p) {
		b.forwardUpstreamWithDiag(w, r)
		return
	}
	b.upstream.ServeHTTP(w, r)
}

func (b *bridgeRouter) handleMediaP(w http.ResponseWriter, r *http.Request) {
	body, raw := readJSONBody(r)
	playLink := strField(body, "playLink", "play_link")
	req := strField(body, "req")

	if playLink != "" && strings.Contains(playLink, "/v/media/mc/") {
		mg := extractMediaGUIDFromPlayLink(playLink)
		if mg != "" {
			switch req {
			case "media.resetQuality":
				bitrate := 0
				if q, ok := body["quality"].(map[string]any); ok {
					bitrate = int(toFloat64(q["bitrate"]))
				}
				switchedIdx := -1
				if b.orchestrator != nil {
					if idx, ok := b.orchestrator.SelectSourceByBitrate(mg, bitrate); ok {
						switchedIdx = idx
					}
				}
				b.logf("info", "play", r, http.StatusOK, 0, fmt.Sprintf("播中切换夸克源 (mg=%s, bitrate=%d, sourceIdx=%d)", shortMG(mg), bitrate, switchedIdx))
			case "media.quit":
				b.logf("info", "play", r, http.StatusOK, 0, "播放会话退出")
			}
			writeJSON(w, http.StatusOK, fnOK(map[string]any{
				"reqid":  strField(body, "reqid"),
				"result": "succ",
			}))
			return
		}
	}

	r.Body = io.NopCloser(bytes.NewReader(raw))
	b.upstream.ServeHTTP(w, r)
}

func (b *bridgeRouter) handleTagGenres(w http.ResponseWriter, r *http.Request) {
	body, raw := readJSONBody(r)
	guid := strField(body, "ancestor_guid", "mdb_guid", "guid")
	if guid == "" {
		guid = r.URL.Query().Get("ancestor_guid")
	}
	if guid == "" {
		guid = r.URL.Query().Get("mdb_guid")
	}
	if guid == "" {
		guid = r.URL.Query().Get("guid")
	}

	if def, ok := FindChartDefByGUID(guid); ok && b.charts != nil {
		genres, years := b.charts.ExtractGenresAndYears(def.ID)
		writeJSON(w, http.StatusOK, buildTagGenresResponse(genres, years))
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	b.upstream.ServeHTTP(w, r)
}

func (b *bridgeRouter) resolvePlayMediaFromItemGUID(ctx context.Context, ig string) (mg, vg string, vt *VirtualTitle, ok bool) {
	if vt, ep, ok := b.store.ResolveEpisode(ig); ok {
		return ep.MediaGUID, ep.VideoGUID, vt, true
	}
	if src := b.store.ResolveSeason(ig); src != nil {
		b.ensureEpisodesInspected(ctx, src)
		if len(src.Episodes) > 0 {
			ep := src.Episodes[0]
			return ep.MediaGUID, ep.VideoGUID, src, true
		}
		return src.MediaGUID, src.VideoGUID, src, true
	}
	if vt := b.store.GetTitle(ig); vt != nil {
		if vt.FromChart {
			b.ensureChartSourcesLoaded(ctx, vt)
			if len(vt.Sources) > 0 {
				src := vt.Sources[0]
				b.ensureEpisodesInspected(ctx, src)
				if len(src.Episodes) > 0 {
					ep := src.Episodes[0]
					return ep.MediaGUID, ep.VideoGUID, src, true
				}
				return src.MediaGUID, src.VideoGUID, src, true
			}
		} else if vt.IsTV {
			b.ensureEpisodesInspected(ctx, vt)
			if len(vt.Episodes) > 0 {
				ep := vt.Episodes[0]
				return ep.MediaGUID, ep.VideoGUID, vt, true
			}
		}
		return vt.MediaGUID, vt.VideoGUID, vt, true
	}
	return "", "", nil, false
}

func (b *bridgeRouter) resolveVirtualTitleForGUID(guid string) *VirtualTitle {
	if vt, _, ok := b.store.ResolveEpisode(guid); ok {
		return vt
	}
	if src := b.store.ResolveSeason(guid); src != nil {
		return src
	}
	return b.store.GetTitle(guid)
}

func (b *bridgeRouter) resolveVirtualTitleAndEpisode(guid string, rec PlayProgressRecord) (*VirtualTitle, *VirtualEpisode) {
	if vt, ep, ok := b.store.ResolveEpisode(guid); ok {
		return vt, ep
	}
	if rec.TitleGUID != "" {
		if vt := b.store.GetTitle(rec.TitleGUID); vt != nil {
			if rec.EpIndex >= 0 && rec.EpIndex < len(vt.Episodes) {
				ep := vt.Episodes[rec.EpIndex]
				return vt, &ep
			}
			return vt, nil
		}
	}
	if src := b.store.ResolveSeason(guid); src != nil {
		return src, nil
	}
	return b.store.GetTitle(guid), nil
}

func (b *bridgeRouter) fillPlayRecordMeta(rec *PlayProgressRecord) {
	if rec == nil || strings.TrimSpace(rec.ItemGUID) == "" {
		return
	}
	guid := rec.ItemGUID
	if vt, ep, ok := b.store.ResolveEpisode(guid); ok {
		rec.TitleGUID = vt.GUID
		rec.EpIndex = ep.Index
		if rec.MediaGUID == "" {
			rec.MediaGUID = ep.MediaGUID
		}
		return
	}
	if src := b.store.ResolveSeason(guid); src != nil {
		rec.TitleGUID = src.GUID
		if rec.MediaGUID == "" {
			rec.MediaGUID = src.MediaGUID
		}
		return
	}
	if vt := b.store.GetTitle(guid); vt != nil {
		rec.TitleGUID = vt.GUID
		if rec.MediaGUID == "" {
			rec.MediaGUID = vt.MediaGUID
		}
	}
}

func (b *bridgeRouter) handleFavoriteList(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec := httptest.NewRecorder()
	b.upstream.ServeHTTP(rec, r)
	res := rec.Result()
	defer res.Body.Close()
	origBody, _ := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))

	var payload map[string]any
	if res.StatusCode != http.StatusOK || json.Unmarshal(origBody, &payload) != nil {
		copyHeaders(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(origBody)
		return
	}
	b.maybeLogNonOK(r, res.StatusCode, started, origBody)

	if b.state != nil {
		ua := r.UserAgent()
		virtualCards := make([]any, 0)
		for _, guid := range b.state.ListFavorites() {
			vt := b.resolveVirtualTitleForGUID(guid)
			if vt == nil {
				continue
			}
			card := buildListCard(vt, ua)
			applyStateMarks(card, b.state, guid)
			virtualCards = append(virtualCards, normalizeCardForClient(card, ua))
		}
		if len(virtualCards) > 0 {
			data, ok := payload["data"].(map[string]any)
			if !ok || data == nil {
				data = map[string]any{}
				payload["data"] = data
			}
			var merged []any
			switch v := data["list"].(type) {
			case []any:
				merged = append(virtualCards, v...)
			default:
				merged = virtualCards
			}
			data["list"] = merged
			data["total"] = int(toFloat64(data["total"])) + len(virtualCards)
		}
	}

	writeJSON(w, http.StatusOK, payload)
}

func (b *bridgeRouter) handlePlayList(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec := httptest.NewRecorder()
	b.upstream.ServeHTTP(rec, r)
	res := rec.Result()
	defer res.Body.Close()
	origBody, _ := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))

	var payload map[string]any
	if res.StatusCode != http.StatusOK || json.Unmarshal(origBody, &payload) != nil {
		copyHeaders(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(origBody)
		return
	}
	b.maybeLogNonOK(r, res.StatusCode, started, origBody)

	if b.state != nil {
		ua := r.UserAgent()
		virtualItems := make([]any, 0)
		for _, rec := range b.state.ListPlayRecords() {
			vt, ep := b.resolveVirtualTitleAndEpisode(rec.ItemGUID, rec)
			if vt == nil {
				continue
			}
			item := buildHistoryItem(vt, ep, rec)
			applyStateMarks(item, b.state, rec.ItemGUID)
			virtualItems = append(virtualItems, normalizeDetailForClient(item, ua))
		}
		if len(virtualItems) > 0 {
			switch v := payload["data"].(type) {
			case []any:
				payload["data"] = append(virtualItems, v...)
			default:
				payload["data"] = virtualItems
			}
		}
	}

	writeJSON(w, http.StatusOK, payload)
}

func (b *bridgeRouter) servePoster(w http.ResponseWriter, r *http.Request, tok string) {
	rawURL := decodePosterToken(tok)
	if rawURL == "" || b.deps.Chart == nil {
		http.NotFound(w, r)
		return
	}
	b.deps.Chart.ServePosterForFnMedia(w, r, rawURL)
}

func (b *bridgeRouter) ensureHotTitles(ctx context.Context) []*VirtualTitle {
	if b.deps.Chart == nil {
		return nil
	}
	cCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	items, err := b.deps.Chart.ListHotItemsForFnMedia(cCtx)
	if err != nil || len(items) == 0 {
		return nil
	}
	return b.store.RememberHotItems(items)
}

func (b *bridgeRouter) prearmFirstEpisode(vt *VirtualTitle) {
	if vt == nil || b.orchestrator == nil {
		return
	}
	target := vt
	if vt.FromChart && len(vt.Sources) > 0 && vt.Sources[0] != nil {
		target = vt.Sources[0]
	}
	if len(target.Episodes) > 0 && target.Episodes[0].MediaGUID != "" {
		b.orchestrator.PreArm(target.Episodes[0].MediaGUID)
		return
	}
	if target.MediaGUID != "" && target.ShareURL != "" {
		b.orchestrator.PreArm(target.MediaGUID)
	}
}

func (b *bridgeRouter) ensureChartSourcesLoaded(ctx context.Context, vt *VirtualTitle) {
	if vt == nil || !vt.FromChart || vt.SourcesLoaded || b.deps.Search == nil {
		return
	}
	// SingleFlight per chart GUID so background pre-warm & live detail click share 1 PanSou search.
	b.srcFlightMu.Lock()
	if ch, running := b.srcFlights[vt.GUID]; running {
		b.srcFlightMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return
	}
	ch := make(chan struct{})
	b.srcFlights[vt.GUID] = ch
	b.srcFlightMu.Unlock()
	defer func() {
		b.srcFlightMu.Lock()
		delete(b.srcFlights, vt.GUID)
		b.srcFlightMu.Unlock()
		close(ch)
	}()

	if vt.SourcesLoaded {
		return
	}
	cfg := b.cfg()
	limit := cfg.MaxSourcesPerTitle
	if limit < 1 {
		limit = 6
	}
	sCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	candidates, err := b.deps.Search.SearchQuarkForFnMedia(sCtx, vt.Title, limit+8)
	if err != nil || len(candidates) == 0 {
		return
	}
	valid := make([]SearchCandidate, 0, limit)
	for _, c := range candidates {
		if strings.TrimSpace(c.URL) == "" || isNoiseTitleWithCustom(c.Title, cfg.CustomNoiseKeywords) {
			continue
		}
		valid = append(valid, c)
		if len(valid) >= limit {
			break
		}
	}
	if len(valid) == 0 {
		return
	}
	choices := b.store.RememberSearchResults(valid)
	for i, chItem := range choices {
		if chItem.PosterPath == "" {
			chItem.PosterPath = vt.PosterPath
		}
		if chItem.Rating == 0 {
			chItem.Rating = vt.Rating
		}
		if chItem.Year == "" {
			chItem.Year = vt.Year
		}
		if chItem.Overview == "" {
			chItem.Overview = vt.Overview
		}
		chItem.IsTV = true
		chItem.SourceLabel = formatSourceDropdownLabel(i, vt.Title, chItem.Title, chItem.Source)
	}
	b.store.SetChartSources(vt.GUID, choices)
	if len(choices) > 0 {
		b.ensureEpisodesInspected(ctx, choices[0])
	}
}

func (b *bridgeRouter) prewarmChartSourcesAsync(titles []*VirtualTitle) {
	if len(titles) == 0 || b.deps.Search == nil {
		return
	}
	maxPrewarm := 2
	if len(titles) < maxPrewarm {
		maxPrewarm = len(titles)
	}
	for i := 0; i < maxPrewarm; i++ {
		vt := titles[i]
		if vt == nil || !vt.FromChart || vt.SourcesLoaded {
			continue
		}
		go func(target *VirtualTitle) {
			pCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			b.ensureChartSourcesLoaded(pCtx, target)
		}(vt)
	}
}

func (b *bridgeRouter) handleMediaDBList(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	rec := httptest.NewRecorder()
	b.upstream.ServeHTTP(rec, r)
	res := rec.Result()
	defer res.Body.Close()
	origBody, _ := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))

	var payload map[string]any
	if res.StatusCode != http.StatusOK || json.Unmarshal(origBody, &payload) != nil {
		copyHeaders(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(origBody)
		return
	}

	cfg := b.cfg()
	if b.charts != nil {
		defs := EnabledChartDefs(cfg)
		postersByGUID := make(map[string][]string, len(defs))
		for _, def := range defs {
			items := b.charts.GetOrWarm(r.Context(), def.ID)
			ps := make([]string, 0, 8)
			for _, it := range items {
				if p := posterTokenPath(it.PosterURL); p != "" {
					ps = append(ps, p)
					if len(ps) >= 8 {
						break
					}
				}
			}
			postersByGUID[def.GUID] = ps
		}
		payload = injectDoubanLibsIntoMediaDBList(payload, defs, postersByGUID)
		b.logf("info", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("注入 %d 个豆瓣推荐库", len(defs)))
	} else {
		hotTitles := b.ensureHotTitles(r.Context())
		posters := make([]string, 0, 8)
		for _, vt := range hotTitles {
			if vt.PosterPath != "" {
				posters = append(posters, vt.PosterPath)
				if len(posters) >= 8 {
					break
				}
			}
		}
		payload = injectVirtualLibrary(payload, posters)
		b.logf("info", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("注入左侧媒体库「%s」（封面 %d 张）", VLibMoonCastTitle, len(posters)))
	}
	writeJSON(w, http.StatusOK, payload)
}

func (b *bridgeRouter) handleMediaDBSum(w http.ResponseWriter, r *http.Request) {
	rec := httptest.NewRecorder()
	b.upstream.ServeHTTP(rec, r)
	res := rec.Result()
	defer res.Body.Close()
	origBody, _ := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))

	var payload map[string]any
	if res.StatusCode != http.StatusOK || json.Unmarshal(origBody, &payload) != nil {
		copyHeaders(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(origBody)
		return
	}

	cfg := b.cfg()
	if b.charts != nil {
		defs := EnabledChartDefs(cfg)
		counts := make(map[string]int, len(defs))
		for _, def := range defs {
			counts[def.GUID] = len(b.charts.GetItems(def.ID))
		}
		payload = injectDoubanLibsSum(payload, counts)
	} else {
		hotTitles := b.ensureHotTitles(r.Context())
		payload = injectVirtualLibrarySum(payload, len(hotTitles))
	}
	writeJSON(w, http.StatusOK, payload)
}

func (b *bridgeRouter) handleDoubanLibDetail(w http.ResponseWriter, r *http.Request, def DoubanChartDef) {
	started := time.Now()
	posters := make([]string, 0, 8)
	count := 0
	if b.charts != nil {
		items := b.charts.GetOrWarm(r.Context(), def.ID)
		count = len(items)
		for _, it := range items {
			if p := posterTokenPath(it.PosterURL); p != "" {
				posters = append(posters, p)
				if len(posters) >= 8 {
					break
				}
			}
		}
	}
	b.logf("info", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("校验豆瓣库「%s」详情（%d 部）", def.Title, count))
	writeJSON(w, http.StatusOK, fnOK(buildDoubanLibDetail(def, posters)))
}

func (b *bridgeRouter) handleVLibItemList(w http.ResponseWriter, r *http.Request) bool {
	body, raw := readJSONBody(r)
	aguid := strField(body, "ancestor_guid", "mdb_guid")
	parent := strField(body, "parent_guid")
	if parent == "" {
		parent = r.URL.Query().Get("parent_guid")
	}
	if aguid == "" {
		aguid = r.URL.Query().Get("ancestor_guid")
	}
	if aguid == "" {
		aguid = r.URL.Query().Get("mdb_guid")
	}

	if chartGUID, ok := parseDirGUID(parent); ok {
		started := time.Now()
		parentTitle := b.store.GetTitle(chartGUID)
		if parentTitle == nil && b.charts == nil {
			_ = b.ensureHotTitles(r.Context())
			parentTitle = b.store.GetTitle(chartGUID)
		}
		page, pageSize := parsePageArgs(body, r)
		var choices []*VirtualTitle
		if parentTitle != nil && b.deps.Search != nil {
			cfg := b.cfg()
			searchCtx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
			candidates, err := b.deps.Search.SearchQuarkForFnMedia(searchCtx, parentTitle.Title, cfg.MaxSourcesPerTitle+8)
			cancel()
			if err != nil {
				b.logf("warn", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("海报墙选源「%s」失败: %v", parentTitle.Title, err))
			} else {
				valid := make([]SearchCandidate, 0, cfg.MaxSourcesPerTitle)
				for _, c := range candidates {
					if strings.TrimSpace(c.URL) == "" || isNoiseTitleWithCustom(c.Title, cfg.CustomNoiseKeywords) {
						continue
					}
					valid = append(valid, c)
					if len(valid) >= cfg.MaxSourcesPerTitle {
						break
					}
				}
				choices = b.store.RememberSearchResults(valid)
				for i, ch := range choices {
					if ch.PosterPath == "" {
						ch.PosterPath = parentTitle.PosterPath
					}
					if ch.Rating == 0 {
						ch.Rating = parentTitle.Rating
					}
					if ch.Year == "" {
						ch.Year = parentTitle.Year
					}
					if ch.Overview == "" {
						ch.Overview = parentTitle.Overview
					}
					if parentTitle.IsTV {
						ch.IsTV = true
					}
					if ch.SourceLabel == "" {
						ch.SourceLabel = formatSourceDropdownLabel(i, parentTitle.Title, ch.Title, ch.Source)
					}
				}
				b.logf("info", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("海报墙选源「%s」命中 %d 条夸克资源", parentTitle.Title, len(choices)))
			}
		}
		resp := buildLinkChoicesListResponse(parentTitle, choices, page, pageSize, r.UserAgent())
		writeJSON(w, http.StatusOK, resp)
		return true
	}

	if def, ok := FindChartDefByGUID(aguid); ok {
		return b.handleDoubanChartItemList(w, r, def, body)
	}
	if def, ok := FindChartDefByGUID(parent); ok {
		return b.handleDoubanChartItemList(w, r, def, body)
	}

	if aguid != VLibMoonCastGUID && parent != VLibMoonCastGUID {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		return false
	}

	started := time.Now()
	titles := b.ensureHotTitles(r.Context())
	page, pageSize := parsePageArgs(body, r)
	resp := buildVLibItemListResponse(titles, page, pageSize, r.UserAgent())
	b.logf("info", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("加载「%s」海报墙（共 %d 部，第 %d 页）", VLibMoonCastTitle, len(titles), page))
	writeJSON(w, http.StatusOK, resp)
	return true
}

func (b *bridgeRouter) handleDoubanChartItemList(w http.ResponseWriter, r *http.Request, def DoubanChartDef, body map[string]any) bool {
	started := time.Now()
	cfg := b.cfg()
	ctx := r.Context()

	var items []HotMediaItem
	if b.charts != nil {
		items = b.charts.GetOrWarm(ctx, def.ID)
		genre, year, sortBy := parseFilterArgs(body, r)
		if cfg.EnableNativeFilter {
			items = b.charts.FilterItems(items, genre, year, sortBy)
		}
	}

	titles := b.store.RememberHotItems(items)
	page, pageSize := parsePageArgs(body, r)
	resp := buildDoubanLibItemListResponse(def, titles, page, pageSize, r.UserAgent(), cfg.SourceSelectMode)
	b.logf("info", "vlib", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("加载「%s」海报墙（%d 部，第 %d 页）", def.Title, len(titles), page))
	writeJSON(w, http.StatusOK, resp)
	return true
}

func (b *bridgeRouter) handleSearchList(w http.ResponseWriter, r *http.Request) {
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	cfg := b.cfg()
	if keyword == "" || b.deps.Search == nil || !cfg.SearchInjectEnabled {
		b.upstream.ServeHTTP(w, r)
		return
	}
	// Drop incomplete IME/pinyin keystrokes (e.g. "f", "f'r") before touching PanSou/Douban.
	if isIncompleteIMEQuery(keyword) {
		b.upstream.ServeHTTP(w, r)
		return
	}
	started := time.Now()
	if !b.store.HasPosters() && (b.charts != nil || b.deps.Chart != nil) {
		_ = b.ensureHotTitles(r.Context())
	}

	rec := httptest.NewRecorder()
	b.upstream.ServeHTTP(rec, r)
	res := rec.Result()
	defer res.Body.Close()
	origBody, _ := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))

	var payload map[string]any
	if res.StatusCode != http.StatusOK || json.Unmarshal(origBody, &payload) != nil {
		copyHeaders(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(origBody)
		return
	}

	var titles []*VirtualTitle

	// Fast path (~250ms): Decouple dropdown cards from PanSou by querying local charts + Douban instant suggest,
	// then asynchronously pre-warming PanSou Quark sources for the top 2 results while the user reads the list.
	if cfg.SearchAggregateByMovie && b.suggester != nil {
		instantItems := b.searchInstantDoubanItems(r.Context(), keyword, cfg, 8)
		if len(instantItems) > 0 {
			titles = b.store.RememberHotItems(instantItems)
			b.prewarmChartSourcesAsync(titles)
		}
	}

	// Fallback to synchronous PanSou search when Douban instant search is disabled or returned 0 hits
	// (e.g. obscure micro-dramas or offline unit tests).
	if len(titles) == 0 {
		searchCtx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		fetchLimit := cfg.MaxSourcesPerTitle * 4
		if fetchLimit < 12 {
			fetchLimit = 12
		}
		candidates, err := b.deps.Search.SearchQuarkForFnMedia(searchCtx, keyword, fetchLimit)
		if err != nil {
			b.logf("warn", "search", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("搜片「%s」失败: %v", keyword, err))
			copyHeaders(w.Header(), res.Header)
			w.WriteHeader(res.StatusCode)
			_, _ = w.Write(origBody)
			return
		}
		valid := make([]SearchCandidate, 0, len(candidates))
		for _, c := range candidates {
			if strings.TrimSpace(c.URL) == "" || isNoiseTitleWithCustom(c.Title, cfg.CustomNoiseKeywords) {
				continue
			}
			valid = append(valid, c)
		}
		if len(valid) == 0 {
			b.logf("info", "search", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("搜片「%s」未命中可用夸克源", keyword))
			copyHeaders(w.Header(), res.Header)
			w.WriteHeader(res.StatusCode)
			_, _ = w.Write(origBody)
			return
		}
		if cfg.SearchAggregateByMovie {
			titles = b.aggregateSearchByMovie(r.Context(), keyword, valid, cfg)
		} else {
			titles = b.store.RememberSearchResults(valid)
		}
	}

	cards := make([]any, 0, len(titles))
	ua := r.UserAgent()
	for _, vt := range titles {
		card := buildSearchCard(vt, ua)
		cards = append(cards, normalizeCardForClient(card, ua))
	}

	if cfg.SearchOnlineFirst {
		if existing, ok := payload["data"].([]any); ok {
			payload["data"] = append(cards, existing...)
		} else {
			payload["data"] = cards
		}
	} else {
		if existing, ok := payload["data"].([]any); ok {
			payload["data"] = append(existing, cards...)
		} else {
			payload["data"] = cards
		}
	}
	b.logf("info", "search", r, http.StatusOK, time.Since(started).Milliseconds(), fmt.Sprintf("搜片「%s」注入 %d 张【在线】卡片", keyword, len(cards)))
	writeJSON(w, http.StatusOK, payload)
}

func (b *bridgeRouter) searchInstantDoubanItems(ctx context.Context, keyword string, cfg FnMediaConfig, limit int) []HotMediaItem {
	if limit <= 0 {
		limit = 8
	}
	kwLower := strings.ToLower(strings.TrimSpace(keyword))
	seen := make(map[string]struct{}, limit)
	out := make([]HotMediaItem, 0, limit)

	// 1. Instant 0ms hits from in-memory Douban charts (keeps exact Douban ratings!).
	if b.charts != nil && kwLower != "" {
		for _, def := range EnabledChartDefs(cfg) {
			for _, it := range b.charts.GetItems(def.ID) {
				if !strings.Contains(strings.ToLower(it.Title), kwLower) {
					continue
				}
				key := normalizeTitleKey(it.Title)
				if key == "" {
					continue
				}
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				out = append(out, it)
				if len(out) >= limit {
					return out
				}
			}
		}
	}

	// 2. ~250ms Douban instant suggest API (5m memory LRU + SingleFlight).
	if b.suggester != nil {
		sCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		hits, err := b.suggester.Search(sCtx, keyword, limit)
		if err == nil {
			for _, it := range hits {
				key := normalizeTitleKey(it.Title)
				if key == "" {
					continue
				}
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				out = append(out, it)
				if len(out) >= limit {
					break
				}
			}
		}
	}
	return out
}

func (b *bridgeRouter) aggregateSearchByMovie(ctx context.Context, keyword string, candidates []SearchCandidate, cfg FnMediaConfig) []*VirtualTitle {
	used := make(map[int]struct{})
	out := make([]*VirtualTitle, 0)
	seenGUID := make(map[string]struct{})

	kwLower := strings.ToLower(strings.TrimSpace(keyword))
	if b.charts != nil && kwLower != "" {
		for _, def := range EnabledChartDefs(cfg) {
			for _, hit := range b.charts.GetItems(def.ID) {
				if !strings.Contains(strings.ToLower(hit.Title), kwLower) {
					continue
				}
				hitKey := normalizeTitleKey(hit.Title)
				grouped := make([]SearchCandidate, 0)
				for i, c := range candidates {
					if _, ok := used[i]; ok {
						continue
					}
					if titleKeysMatch(hitKey, normalizeTitleKey(c.Title)) {
						grouped = append(grouped, c)
						used[i] = struct{}{}
					}
				}
				if len(grouped) == 0 {
					continue
				}
				vt := b.mountAggregatedChartTitle(ctx, hit, grouped, cfg)
				if vt != nil {
					if _, dup := seenGUID[vt.GUID]; !dup {
						seenGUID[vt.GUID] = struct{}{}
						out = append(out, vt)
					}
				}
			}
		}
	}

	groupOrder := make([]string, 0)
	groups := make(map[string][]SearchCandidate)
	for i, c := range candidates {
		if _, ok := used[i]; ok {
			continue
		}
		key := normalizeTitleKey(c.Title)
		if key == "" {
			key = fmt.Sprintf("idx:%d", i)
		}
		if _, exists := groups[key]; !exists {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], c)
	}
	for _, key := range groupOrder {
		g := groups[key]
		if len(g) == 0 {
			continue
		}
		vt := b.mountAggregatedCandidates(ctx, g, cfg)
		if vt != nil {
			if _, dup := seenGUID[vt.GUID]; !dup {
				seenGUID[vt.GUID] = struct{}{}
				out = append(out, vt)
			}
		}
	}
	return out
}

func (b *bridgeRouter) mountAggregatedChartTitle(ctx context.Context, hit HotMediaItem, cands []SearchCandidate, cfg FnMediaConfig) *VirtualTitle {
	titles := b.store.RememberHotItems([]HotMediaItem{hit})
	if len(titles) == 0 {
		return nil
	}
	vt := titles[0]
	max := cfg.MaxSourcesPerTitle
	if max < 1 {
		max = 6
	}
	if len(cands) > max {
		cands = cands[:max]
	}
	sources := b.store.RememberSearchResults(cands)
	for i, ch := range sources {
		ch.ParentChartGUID = vt.GUID
		ch.IsTV = vt.IsTV
		if ch.PosterPath == "" {
			ch.PosterPath = vt.PosterPath
		}
		if ch.Rating == 0 {
			ch.Rating = vt.Rating
		}
		if ch.Year == "" {
			ch.Year = vt.Year
		}
		ch.SourceLabel = formatSourceDropdownLabel(i, vt.Title, ch.Title, ch.Source)
	}
	b.store.SetChartSources(vt.GUID, sources)
	return vt
}

func (b *bridgeRouter) mountAggregatedCandidates(ctx context.Context, cands []SearchCandidate, cfg FnMediaConfig) *VirtualTitle {
	max := cfg.MaxSourcesPerTitle
	if max < 1 {
		max = 6
	}
	if len(cands) > max {
		cands = cands[:max]
	}
	all := b.store.RememberSearchResults(cands)
	if len(all) == 0 {
		return nil
	}
	primary := all[0]
	if len(all) > 1 {
		for i, ch := range all {
			ch.SourceLabel = formatSourceDropdownLabel(i, primary.Title, ch.Title, ch.Source)
			if ch.IsTV || isTVTitle(ch.Title, ch.EpisodeCount) {
				primary.IsTV = true
			}
		}
		b.store.SetChartSources(primary.GUID, all)
	}
	return primary
}

func (b *bridgeRouter) ensureEpisodesInspected(ctx context.Context, vt *VirtualTitle) {
	if vt == nil || vt.Inspected || vt.FromChart {
		return
	}
	if vt.ShareURL != "" && b.deps.Inspector != nil {
		iCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		_, files, err := b.deps.Inspector.InspectShareForFnMedia(iCtx, vt.ShareURL, vt.SharePwd)
		if err == nil && len(files) > 0 {
			b.store.SetEpisodes(vt.GUID, files)
			return
		}
	}
	b.store.SetEpisodes(vt.GUID, nil)
}

func (b *bridgeRouter) resolveQualitySources(vt *VirtualTitle) []*VirtualTitle {
	if vt == nil {
		return nil
	}
	if len(vt.Sources) > 0 {
		return vt.Sources
	}
	if vt.ParentChartGUID != "" {
		if parent := b.store.GetTitle(vt.ParentChartGUID); parent != nil && len(parent.Sources) > 0 {
			return parent.Sources
		}
	}
	return nil
}

func (b *bridgeRouter) writeStreamListWithQualities(w http.ResponseWriter, ctx context.Context, vt *VirtualTitle, mg, vg string) {
	if vt.FromChart {
		b.ensureChartSourcesLoaded(ctx, vt)
	}
	cfg := b.cfg()
	sources := b.resolveQualitySources(vt)
	qualities := buildQualityOptions(sources, cfg.MaxSourcesPerTitle)
	b.orchestrator.PreArm(mg)
	writeJSON(w, http.StatusOK, fnOK(buildStreamListWithQualities(vt, mg, vg, qualities)))
}

func (b *bridgeRouter) handleStreamListByGUID(w http.ResponseWriter, r *http.Request, guid string) bool {
	ctx := r.Context()
	if vt, ep, ok := b.store.ResolveEpisode(guid); ok {
		b.writeStreamListWithQualities(w, ctx, vt, ep.MediaGUID, ep.VideoGUID)
		return true
	}
	if src := b.store.ResolveSeason(guid); src != nil {
		b.ensureEpisodesInspected(ctx, src)
		if len(src.Episodes) > 0 {
			ep := src.Episodes[0]
			b.writeStreamListWithQualities(w, ctx, src, ep.MediaGUID, ep.VideoGUID)
			return true
		}
		b.writeStreamListWithQualities(w, ctx, src, src.MediaGUID, src.VideoGUID)
		return true
	}
	if vt := b.store.GetTitle(guid); vt != nil {
		if vt.FromChart {
			b.ensureChartSourcesLoaded(ctx, vt)
			if len(vt.Sources) > 0 {
				src := vt.Sources[0]
				b.ensureEpisodesInspected(ctx, src)
				if len(src.Episodes) > 0 {
					ep := src.Episodes[0]
					b.writeStreamListWithQualities(w, ctx, src, ep.MediaGUID, ep.VideoGUID)
					return true
				}
				b.writeStreamListWithQualities(w, ctx, src, src.MediaGUID, src.VideoGUID)
				return true
			}
		} else if vt.IsTV {
			b.ensureEpisodesInspected(ctx, vt)
			if len(vt.Episodes) > 0 {
				ep := vt.Episodes[0]
				b.writeStreamListWithQualities(w, ctx, vt, ep.MediaGUID, ep.VideoGUID)
				return true
			}
		}
		b.writeStreamListWithQualities(w, ctx, vt, vt.MediaGUID, vt.VideoGUID)
		return true
	}
	return false
}

func (b *bridgeRouter) writePlayInfoWithClientLink(w http.ResponseWriter, r *http.Request, info map[string]any, itemGUID string) {
	if item, ok := info["item"].(map[string]any); ok {
		applyStateMarks(item, b.state, itemGUID)
	}
	if b.state != nil {
		if rec, ok := b.state.GetPlayRecord(itemGUID); ok && rec.TS > 0 {
			info["ts"] = rec.TS
		}
	}
	if pl, _ := info["play_link"].(string); pl != "" {
		info["play_link"] = formatPlayLinkForClient(r, pl)
	}
	writeJSON(w, http.StatusOK, fnOK(normalizeDetailForClient(info, r.UserAgent())))
}

func (b *bridgeRouter) handlePlayInfoByGUID(w http.ResponseWriter, r *http.Request, guid string) bool {
	if vt, ep, ok := b.store.ResolveEpisode(guid); ok {
		b.orchestrator.PreArm(ep.MediaGUID)
		b.writePlayInfoWithClientLink(w, r, buildEpisodePlayInfo(vt, ep, r.UserAgent()), ep.GUID)
		return true
	}
	if src := b.store.ResolveSeason(guid); src != nil {
		b.ensureEpisodesInspected(r.Context(), src)
		if len(src.Episodes) > 0 {
			ep := src.Episodes[0]
			b.orchestrator.PreArm(ep.MediaGUID)
			b.writePlayInfoWithClientLink(w, r, buildEpisodePlayInfo(src, &ep, r.UserAgent()), ep.GUID)
			return true
		}
		b.orchestrator.PreArm(src.MediaGUID)
		b.writePlayInfoWithClientLink(w, r, buildPlayInfo(src, src.MediaGUID, src.VideoGUID, src.GUID, r.UserAgent()), src.GUID)
		return true
	}
	if vt := b.store.GetTitle(guid); vt != nil {
		if vt.FromChart {
			b.ensureChartSourcesLoaded(r.Context(), vt)
			if len(vt.Sources) > 0 {
				src := vt.Sources[0]
				b.ensureEpisodesInspected(r.Context(), src)
				if len(src.Episodes) > 0 {
					ep := src.Episodes[0]
					b.orchestrator.PreArm(ep.MediaGUID)
					b.writePlayInfoWithClientLink(w, r, buildEpisodePlayInfo(src, &ep, r.UserAgent()), ep.GUID)
					return true
				}
				b.orchestrator.PreArm(src.MediaGUID)
				b.writePlayInfoWithClientLink(w, r, buildPlayInfo(src, src.MediaGUID, src.VideoGUID, src.GUID, r.UserAgent()), src.GUID)
				return true
			}
		} else if vt.IsTV {
			b.ensureEpisodesInspected(r.Context(), vt)
			if len(vt.Episodes) > 0 {
				ep := vt.Episodes[0]
				b.orchestrator.PreArm(ep.MediaGUID)
				b.writePlayInfoWithClientLink(w, r, buildEpisodePlayInfo(vt, &ep, r.UserAgent()), ep.GUID)
				return true
			}
		}
		b.orchestrator.PreArm(vt.MediaGUID)
		b.writePlayInfoWithClientLink(w, r, buildPlayInfo(vt, vt.MediaGUID, vt.VideoGUID, vt.GUID, r.UserAgent()), vt.GUID)
		return true
	}
	return false
}

func (b *bridgeRouter) isVirtualRef(guid, mg string) bool {
	if strings.HasPrefix(guid, "mc-") {
		return true
	}
	if _, ok := FindChartDefByGUID(guid); ok {
		return true
	}
	if guid != "" {
		if b.store.GetTitle(guid) != nil {
			return true
		}
		if _, _, ok := b.store.ResolveEpisode(guid); ok {
			return true
		}
		if b.store.ResolveSeason(guid) != nil {
			return true
		}
	}
	if mg != "" {
		if _, _, ok := b.store.ResolveMedia(mg); ok {
			return true
		}
	}
	return false
}

func extractMediaGUIDFromPlayLink(playLink string) string {
	idx := strings.Index(playLink, "/v/media/mc/")
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(playLink[idx+len("/v/media/mc/"):])
	if rest == "" {
		return ""
	}
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		rest = rest[:q]
	}
	return strings.TrimSpace(rest)
}

func parseFilterArgs(body map[string]any, r *http.Request) (genre, year, sortBy string) {
	genre = strField(body, "genre", "tag")
	if genre == "" {
		genre = r.URL.Query().Get("genre")
	}
	if genre == "" {
		genre = r.URL.Query().Get("tag")
	}
	year = strField(body, "year")
	if year == "" {
		year = r.URL.Query().Get("year")
	}
	sortBy = strField(body, "sort_by", "sort_column")
	if sortBy == "" {
		sortBy = r.URL.Query().Get("sort_by")
	}
	if sortBy == "" {
		sortBy = r.URL.Query().Get("sort_column")
	}
	return genre, year, sortBy
}

func titleKeysMatch(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return strings.Contains(a, b) || strings.Contains(b, a)
}

func readJSONBody(r *http.Request) (map[string]any, []byte) {
	if r.Body == nil {
		return nil, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m, raw
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		if strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}
