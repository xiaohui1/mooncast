package tracker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"mooncast/internal/database"
	"mooncast/internal/pansou"
	"mooncast/internal/quark"
	"mooncast/internal/scraper/rules"
)

// SourceSearcher 是追更自动找源依赖的搜索能力（由 PanSou Facade 实现）。
type SourceSearcher interface {
	SearchQuark(ctx context.Context, keyword string, forceRefresh bool, verifyLinks bool) (*pansou.SearchOutput, error)
}

type autoFindMode int

const (
	autoFindModeDead autoFindMode = iota
	autoFindModeProactive
)

const (
	autoFindMaxInspect        = 6
	autoFindMaxAccepted       = 3
	autoFindProactiveCoolDown = 30 * time.Minute
)

type episodeState struct {
	keys        map[string]struct{}
	names       map[string]struct{}
	maxBySeason map[int]int
	maxAny      int
	videos      int
}

func newEpisodeState() episodeState {
	return episodeState{
		keys:        make(map[string]struct{}),
		names:       make(map[string]struct{}),
		maxBySeason: make(map[int]int),
	}
}

func (st *episodeState) addEpisode(season, ep int) {
	if ep <= 0 {
		return
	}
	if season <= 0 {
		season = 1
	}
	key := fmt.Sprintf("S%02dE%02d", season, ep)
	if _, ok := st.keys[key]; ok {
		return
	}
	st.keys[key] = struct{}{}
	if ep > st.maxBySeason[season] {
		st.maxBySeason[season] = ep
	}
	if ep > st.maxAny {
		st.maxAny = ep
	}
}

func (st episodeState) parsedCount() int {
	return len(st.keys)
}

func (st episodeState) missingCount(existing episodeState) int {
	missing := 0
	for key := range st.keys {
		if _, ok := existing.keys[key]; !ok {
			missing++
		}
	}
	return missing
}

type replacementCandidate struct {
	URL         string
	Pwd         string
	SubPath     string
	Title       string
	ShareTitle  string
	NewEpisodes int
}

var (
	reAutoFindBrackets     = regexp.MustCompile(`[\(（\[【][^\)）\]】]*[\)）\]】]`)
	reAutoFindSeasonSuffix = regexp.MustCompile(`(?i)[\s._\-]*(?:第\s*[0-9一二三四五六七八九十两]{1,3}\s*季|season\s*\d{1,2}|s\d{1,2})\s*$`)
	reAutoFindQualityTail  = regexp.MustCompile(`(?i)[\s._\-]*(?:4k|2160p?|1080p?|720p?|uhd|hdr(?:10)?|dv|dovi|高码率?|原盘|蓝光|remux|60fps|60帧|国语|粤语|中字|双语|全集|完结|更新至\s*\d+\s*集|更至\s*\d+\s*集)\s*$`)
	reAutoFindTrailingYear = regexp.MustCompile(`(?i)[\s._\-]+(?:19|20)\d{2}\s*$`)
	reAutoFindPunctTrim    = regexp.MustCompile(`^[\s._\-|:：,，、·]+|[\s._\-|:：,，、·]+$`)
)

func cleanSearchQuery(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	orig := s
	for i := 0; i < 3; i++ {
		ns := strings.TrimSpace(reAutoFindBrackets.ReplaceAllString(s, " "))
		if ns == s {
			break
		}
		s = ns
	}
	for i := 0; i < 6; i++ {
		prev := s
		s = strings.TrimSpace(reAutoFindSeasonSuffix.ReplaceAllString(s, ""))
		s = strings.TrimSpace(reAutoFindQualityTail.ReplaceAllString(s, ""))
		s = strings.TrimSpace(reAutoFindTrailingYear.ReplaceAllString(s, ""))
		s = strings.TrimSpace(reAutoFindPunctTrim.ReplaceAllString(s, ""))
		s = strings.Join(strings.Fields(s), " ")
		if s == prev {
			break
		}
	}
	if s == "" {
		return strings.TrimSpace(orig)
	}
	return s
}

func stripSeasonSuffixName(s string) string {
	cur := strings.TrimSpace(s)
	for i := 0; i < 3; i++ {
		ns := strings.TrimSpace(reAutoFindSeasonSuffix.ReplaceAllString(cur, ""))
		ns = strings.TrimSpace(reAutoFindPunctTrim.ReplaceAllString(ns, ""))
		if ns == "" || ns == cur {
			return cur
		}
		cur = ns
	}
	return cur
}

func normTitleKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func expectedNameKeys(names ...string) []string {
	seen := make(map[string]struct{})
	var keys []string
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		cleaned := cleanSearchQuery(raw)
		for _, v := range []string{raw, cleaned, stripSeasonSuffixName(cleaned)} {
			k := normTitleKey(v)
			if len([]rune(k)) < 2 {
				continue
			}
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	for _, raw := range names {
		add(raw)
	}
	return keys
}

func isHanOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
	}
	return true
}

func titleMatchesAny(text string, keys []string) bool {
	nt := normTitleKey(text)
	if nt == "" {
		return false
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		if strings.Contains(nt, key) {
			return true
		}
		if isHanOnly(key) {
			kRunes := []rune(key)
			if len(kRunes) < 3 {
				continue
			}
			titleSet := make(map[rune]struct{}, len([]rune(nt)))
			for _, r := range nt {
				titleSet[r] = struct{}{}
			}
			hits := 0
			for _, r := range kRunes {
				if _, ok := titleSet[r]; ok {
					hits++
				}
			}
			if hits >= 2 && hits*4 >= len(kRunes)*3 {
				return true
			}
		}
	}
	return false
}

func (s *Scheduler) autoFindEnabled(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	v, err := s.db.GetSetting(ctx, "track_auto_find_enabled")
	if err != nil {
		return false
	}
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "1" || v == "true"
}

func (s *Scheduler) autoFindRawNames(ctx context.Context, sub *database.TVSubscription) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		k := strings.ToLower(v)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, v)
	}
	if sub != nil && sub.MediaItemID > 0 {
		if item, err := s.db.GetMediaItem(ctx, sub.MediaItemID); err == nil && item != nil {
			add(item.Title)
			add(item.OriginalTitle)
		}
	}
	if sub != nil {
		add(sub.TaskName)
	}
	return out
}

func (s *Scheduler) autoFindQueries(ctx context.Context, sub *database.TVSubscription) []string {
	rawNames := s.autoFindRawNames(ctx, sub)
	seen := make(map[string]struct{})
	var queries []string
	for _, raw := range rawNames {
		q := cleanSearchQuery(raw)
		k := strings.ToLower(q)
		if q == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		queries = append(queries, q)
		if len(queries) >= 2 {
			break
		}
	}
	return queries
}

func (s *Scheduler) loadExistingEpisodeState(ctx context.Context, sub *database.TVSubscription) episodeState {
	st := newEpisodeState()
	if sub == nil {
		return st
	}
	if sub.MediaItemID > 0 {
		if eps, err := s.db.ListMediaEpisodes(ctx, sub.MediaItemID); err == nil {
			for _, ep := range eps {
				if ep.FileName != "" {
					st.names[ep.FileName] = struct{}{}
				}
				if ep.EpisodeNum > 0 {
					st.addEpisode(ep.SeasonNum, ep.EpisodeNum)
				}
			}
		}
	}
	dirFID := strings.TrimSpace(sub.TargetDirFID)
	if dirFID == "" && sub.MediaItemID > 0 {
		if item, err := s.db.GetMediaItem(ctx, sub.MediaItemID); err == nil && item != nil {
			dirFID = strings.TrimSpace(item.QuarkDirFID)
		}
	}
	if dirFID != "" && s.quark != nil {
		if items, _, err := s.listDirTreeRecursive(ctx, dirFID, "", 0); err == nil {
			for _, it := range items {
				if it.IsDir || it.Name == "" {
					continue
				}
				st.names[it.Name] = struct{}{}
				if quark.IsVideoFilename(it.Name) {
					se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.Name)
					if !isSpecial && ep > 0 {
						st.addEpisode(se, ep)
					}
				}
			}
		}
	}
	return st
}

func pickCandidateSubPath(items []quark.ShareFileItem, oldPath string, incRe *regexp.Regexp, keys []string) string {
	old := strings.Trim(strings.ReplaceAll(strings.TrimSpace(oldPath), "\\", "/"), "/")
	if old != "" && old != "." {
		for _, it := range items {
			if !it.IsVideo {
				continue
			}
			rel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.RelPath), "\\", "/"), "/")
			if rel == old || strings.HasPrefix(rel, old+"/") {
				return old
			}
		}
	}

	topDirs := make(map[string]int)
	var topOrder []string
	totalVideos := 0
	for _, it := range items {
		if !it.IsVideo {
			continue
		}
		if incRe != nil && !incRe.MatchString(it.FileName) {
			continue
		}
		totalVideos++
		rel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(it.RelPath), "\\", "/"), "/")
		if rel == "" {
			continue
		}
		parts := strings.Split(rel, "/")
		if len(parts) <= 1 {
			if _, ok := topDirs[""]; !ok {
				topOrder = append(topOrder, "")
			}
			topDirs[""]++
			continue
		}
		top := parts[0]
		if _, ok := topDirs[top]; !ok {
			topOrder = append(topOrder, top)
		}
		topDirs[top]++
	}
	if totalVideos == 0 || len(topOrder) == 0 {
		return ""
	}
	for _, top := range topOrder {
		if top != "" && topDirs[top] > 0 && titleMatchesAny(top, keys) {
			return top
		}
	}
	if len(topOrder) == 1 {
		if topOrder[0] == "" {
			return ""
		}
		return topOrder[0]
	}
	if topDirs[""] == 0 {
		var nonSeason []string
		for _, top := range topOrder {
			if top != "" && rules.ParseSeasonDirNumber(top) == nil {
				nonSeason = append(nonSeason, top)
			}
		}
		if len(nonSeason) == 1 {
			return nonSeason[0]
		}
	}
	return ""
}

func candidateAcceptable(mode autoFindMode, cand, existing episodeState, missing int) bool {
	if cand.videos == 0 {
		return false
	}
	// 已有剧集和候选都解析出季号时，要求至少有一个季重合，避免把第 2 季误绑到第 1 季的追更任务上。
	if existing.parsedCount() > 0 && cand.parsedCount() > 0 {
		overlap := false
		for se := range cand.maxBySeason {
			if _, ok := existing.maxBySeason[se]; ok {
				overlap = true
				break
			}
		}
		if !overlap {
			return false
		}
	}
	if mode == autoFindModeProactive {
		return missing > 0 && cand.parsedCount() > 0
	}
	if cand.parsedCount() == 0 {
		return existing.parsedCount() == 0
	}
	if missing > 0 {
		return true
	}
	if existing.parsedCount() == 0 {
		return true
	}
	for se, mx := range existing.maxBySeason {
		if cand.maxBySeason[se] < mx {
			return false
		}
	}
	return cand.parsedCount() >= existing.parsedCount()
}

func (s *Scheduler) findReplacementCandidates(ctx context.Context, sub *database.TVSubscription, mode autoFindMode, existing episodeState) ([]replacementCandidate, error) {
	if s == nil || s.searcher == nil || s.quark == nil || sub == nil {
		return nil, nil
	}
	queries := s.autoFindQueries(ctx, sub)
	if len(queries) == 0 {
		return nil, nil
	}
	rawNames := s.autoFindRawNames(ctx, sub)
	keys := expectedNameKeys(rawNames...)
	var incRe *regexp.Regexp
	if strings.TrimSpace(sub.IncludeRegex) != "" {
		incRe, _ = regexp.Compile(sub.IncludeRegex)
	}

	seen := make(map[string]struct{})
	if currentPwdID, _, _, perr := quark.ParseShareURL(sub.ShareURL); perr == nil && currentPwdID != "" {
		seen[currentPwdID] = struct{}{}
	}

	var out []replacementCandidate
	inspected := 0
	var lastErr error
	for qi, q := range queries {
		if qi > 0 && len(out) > 0 {
			break
		}
		if inspected >= autoFindMaxInspect || len(out) >= autoFindMaxAccepted {
			break
		}
		res, err := s.searcher.SearchQuark(ctx, q, false, false)
		if err != nil {
			lastErr = err
			if s.log != nil {
				s.log.Warn("追更自动找源搜索失败", "sub_id", sub.ID, "task", sub.TaskName, "query", q, "err", err)
			}
			continue
		}
		if res == nil {
			continue
		}
		for _, item := range res.Items {
			if inspected >= autoFindMaxInspect || len(out) >= autoFindMaxAccepted {
				break
			}
			rawURL := strings.TrimSpace(item.URL)
			if rawURL == "" || !strings.Contains(rawURL, "pan.quark.cn") {
				continue
			}
			pwdID, _, _, perr := quark.ParseShareURL(rawURL)
			if perr != nil || pwdID == "" {
				continue
			}
			if _, dup := seen[pwdID]; dup {
				continue
			}
			seen[pwdID] = struct{}{}
			if !titleMatchesAny(item.Title, keys) {
				continue
			}
			inspected++
			inspectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			shareTitle, _, _, items, ierr := s.quark.InspectShareFiles(inspectCtx, rawURL, strings.TrimSpace(item.Password))
			cancel()
			if ierr != nil {
				if quark.IsRateLimitOrBanError(ierr) {
					lastErr = ierr
					if s.log != nil {
						s.log.Warn("追更自动找源触发夸克限流，提前终止本轮候选探测", "sub_id", sub.ID, "url", rawURL, "err", ierr)
					}
					break
				}
				if IsDeadShareError(ierr) {
					if marker, ok := s.searcher.(interface {
						MarkLinkInvalid(rawURL, password, reason string)
					}); ok {
						marker.MarkLinkInvalid(rawURL, strings.TrimSpace(item.Password), ierr.Error())
					}
				}
				if s.log != nil {
					s.log.Info("追更自动找源候选读取失败", "sub_id", sub.ID, "url", rawURL, "err", ierr)
				}
				continue
			}
			prefix := pickCandidateSubPath(items, sub.ShareSubPath, incRe, keys)
			selected := selectTrackCandidates(items, prefix, incRe)
			if len(selected) == 0 && prefix != "" {
				prefix = ""
				selected = selectTrackCandidates(items, prefix, incRe)
			}
			if len(selected) == 0 {
				continue
			}
			candState := newEpisodeState()
			for _, it := range selected {
				candState.videos++
				if it.FileName != "" {
					candState.names[it.FileName] = struct{}{}
				}
				se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.FileName)
				if !isSpecial && ep > 0 {
					candState.addEpisode(se, ep)
				}
			}
			missing := candState.missingCount(existing)
			if !candidateAcceptable(mode, candState, existing, missing) {
				continue
			}
			out = append(out, replacementCandidate{
				URL:         rawURL,
				Pwd:         strings.TrimSpace(item.Password),
				SubPath:     prefix,
				Title:       item.Title,
				ShareTitle:  shareTitle,
				NewEpisodes: missing,
			})
			if s.log != nil {
				s.log.Info("追更自动找源命中候选", "sub_id", sub.ID, "task", sub.TaskName, "url", rawURL, "title", item.Title, "new_episodes", missing, "videos", candState.videos)
			}
		}
		if quark.IsRateLimitOrBanError(lastErr) {
			break
		}
	}
	return out, lastErr
}

func (s *Scheduler) syncMediaItemShareSource(ctx context.Context, sub *database.TVSubscription, shareURL, sharePwd, shareSubPath string) {
	if s == nil || s.db == nil || sub == nil || sub.MediaItemID <= 0 {
		return
	}
	dirFID := strings.TrimSpace(sub.TargetDirFID)
	if dirFID == "" {
		if item, err := s.db.GetMediaItem(ctx, sub.MediaItemID); err == nil && item != nil {
			dirFID = strings.TrimSpace(item.QuarkDirFID)
		}
	}
	if err := s.db.UpdateMediaItemSourceAndDir(ctx, sub.MediaItemID, shareURL, sharePwd, shareSubPath, dirFID); err != nil && s.log != nil {
		s.log.Warn("同步影库换源信息失败", "sub_id", sub.ID, "media_item_id", sub.MediaItemID, "err", err)
	}
}

func (s *Scheduler) tryApplyAutoSource(ctx context.Context, sub *database.TVSubscription, cand replacementCandidate, proactive bool) (*RunResult, error) {
	old := *sub
	sub.ShareURL = cand.URL
	sub.SharePwd = cand.Pwd
	sub.ShareSubPath = cand.SubPath
	sub.Enabled = true
	sub.LastStatus = fmt.Sprintf("已自动找到新源，正在检查更新（%s）", time.Now().Format("01-02 15:04"))
	if _, err := s.db.UpsertSubscription(ctx, sub); err != nil {
		*sub = old
		return nil, err
	}
	s.syncMediaItemShareSource(ctx, sub, cand.URL, cand.Pwd, cand.SubPath)

	res, err := s.runOne(ctx, sub.ID, false, false)
	if err != nil {
		*sub = old
		_, _ = s.db.UpsertSubscription(ctx, &old)
		s.syncMediaItemShareSource(ctx, &old, old.ShareURL, old.SharePwd, old.ShareSubPath)
		return nil, err
	}
	if proactive && (res == nil || res.AddedCount == 0) {
		*sub = old
		_, _ = s.db.UpsertSubscription(ctx, &old)
		s.syncMediaItemShareSource(ctx, &old, old.ShareURL, old.SharePwd, old.ShareSubPath)
		return nil, nil
	}
	if updated, gerr := s.db.GetSubscription(ctx, sub.ID); gerr == nil && updated != nil {
		sub = updated
	}
	if res != nil {
		if res.AddedCount > 0 {
			sub.LastStatus = fmt.Sprintf("已自动换源并更新 %d 集（%s）", res.AddedCount, time.Now().Format("01-02 15:04"))
		} else {
			sub.LastStatus = fmt.Sprintf("已自动换源，暂无新增集数（%s）", time.Now().Format("01-02 15:04"))
		}
		_, _ = s.db.UpsertSubscription(ctx, sub)
		res.Subscription = sub
	}
	return res, nil
}

func truncateForStatus(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if maxRunes <= 0 {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func (s *Scheduler) autoHealDeadSource(ctx context.Context, sub *database.TVSubscription, cause error) (*RunResult, bool) {
	existing := s.loadExistingEpisodeState(ctx, sub)
	cands, searchErr := s.findReplacementCandidates(ctx, sub, autoFindModeDead, existing)
	if len(cands) == 0 {
		msg := "源链接已失效，自动找源未找到可用新源，请稍后重试或手动换源续追"
		if searchErr != nil && !errors.Is(searchErr, context.Canceled) && !errors.Is(searchErr, context.DeadlineExceeded) {
			msg = fmt.Sprintf("源链接已失效，自动找源失败：%s，请稍后重试或手动换源续追", truncateForStatus(searchErr.Error(), 80))
		}
		sub.LastCheckAt = time.Now().Unix()
		sub.LastStatus = msg
		_, _ = s.db.UpsertSubscription(ctx, sub)
		if s.log != nil {
			s.log.Warn("追更源失效且自动找源未找到可用新源", "sub_id", sub.ID, "task", sub.TaskName, "cause", cause, "search_err", searchErr)
		}
		return nil, true
	}

	var lastErr error
	for _, cand := range cands {
		res, applyErr := s.tryApplyAutoSource(ctx, sub, cand, false)
		if applyErr == nil && res != nil {
			if s.log != nil {
				s.log.Info("追更源失效，已自动换源并续追", "sub_id", sub.ID, "task", sub.TaskName, "new_url", cand.URL, "added", res.AddedCount, "old_err", cause)
			}
			return res, true
		}
		lastErr = applyErr
		if applyErr != nil && !IsDeadShareError(applyErr) {
			break
		}
	}

	msg := "源链接已失效，自动换源未成功，请稍后重试或手动换源续追"
	if lastErr != nil {
		msg = fmt.Sprintf("源链接已失效，自动换源失败：%s，请稍后重试或手动换源续追", truncateForStatus(lastErr.Error(), 80))
	}
	sub.LastCheckAt = time.Now().Unix()
	sub.LastStatus = msg
	_, _ = s.db.UpsertSubscription(ctx, sub)
	if s.log != nil {
		s.log.Warn("追更自动换源失败", "sub_id", sub.ID, "task", sub.TaskName, "err", lastErr, "cause", cause)
	}
	return nil, true
}

func (s *Scheduler) allowProactiveAutoFind(subID int64) bool {
	s.autoFindMu.Lock()
	defer s.autoFindMu.Unlock()
	if s.autoFindRecent == nil {
		s.autoFindRecent = make(map[int64]time.Time)
	}
	now := time.Now()
	if last, ok := s.autoFindRecent[subID]; ok && now.Sub(last) < autoFindProactiveCoolDown {
		return false
	}
	s.autoFindRecent[subID] = now
	return true
}

func (s *Scheduler) tryProactiveAutoFind(ctx context.Context, sub *database.TVSubscription) *RunResult {
	if sub == nil || !s.autoFindEnabled(ctx) || s.searcher == nil {
		return nil
	}
	if sub.MediaItemID > 0 {
		if item, err := s.db.GetMediaItem(ctx, sub.MediaItemID); err == nil && item != nil && strings.EqualFold(strings.TrimSpace(item.MediaType), "movie") {
			return nil
		}
	}
	if !s.allowProactiveAutoFind(sub.ID) {
		return nil
	}
	existing := s.loadExistingEpisodeState(ctx, sub)
	if existing.parsedCount() == 0 {
		return nil
	}
	cands, findErr := s.findReplacementCandidates(ctx, sub, autoFindModeProactive, existing)
	if quark.IsRateLimitOrBanError(findErr) {
		return nil
	}
	for _, cand := range cands {
		res, err := s.tryApplyAutoSource(ctx, sub, cand, true)
		if err == nil && res != nil && res.AddedCount > 0 {
			if s.log != nil {
				s.log.Info("追更无新增，已自动找到更新更全的新源并补更", "sub_id", sub.ID, "task", sub.TaskName, "url", cand.URL, "added", res.AddedCount)
			}
			return res
		}
		if quark.IsRateLimitOrBanError(err) {
			break
		}
	}
	return nil
}
