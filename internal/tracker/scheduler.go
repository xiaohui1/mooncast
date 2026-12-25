package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/domain"
	"mooncast/internal/lifecycle"
	"mooncast/internal/quark"
	"mooncast/internal/scraper"
	"mooncast/internal/scraper/rules"
)

var ErrShareInvalid = errors.New("原夸克分享链接已失效，请点击换源续追")

var (
	reDolbyAudio  = regexp.MustCompile(`(?i)(?:杜比全景声|杜比音效|杜比数字|杜比声|杜比环绕|杜比视听|dolby[\s._-]*(?:atmos|digital|audio|truehd|surround))`)
	reDolbyVision = regexp.MustCompile(`(?i)(杜比视界|杜比世界|杜比|dolby[\s._-]*vision|(?:^|[^a-z0-9])(?:dv|dovi)(?:[^a-z0-9]|$))`)
)

// IsDeadShareError 判断夸克分享接口错误是否属于链接永久失效/已取消。
func IsDeadShareError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrShareInvalid) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, pat := range []string{
		"41012",
		"好友已取消了分享",
		"分享链接已失效",
		"分享已取消",
		"不存在或已失效",
		"http 404",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}

// IsDolbyVision 判断文件名或路径是否包含杜比视界标识，排除 DDP/DD+ 与杜比全景声等音轨误判。
func IsDolbyVision(s string) bool {
	cleaned := reDolbyAudio.ReplaceAllString(s, " ")
	return reDolbyVision.MatchString(cleaned)
}

// QualityPriority 按画质优先级评分：非杜比 4K 60Hz 高码 > 4K 60Hz > 4K 高码 > 4K HDR > 4K > 1080P > 其它 > 杜比视界。
func QualityPriority(s string) int {
	if IsDolbyVision(s) {
		return 10
	}
	low := strings.ToLower(s)
	is4K := strings.Contains(low, "4k") || strings.Contains(low, "2160") || strings.Contains(low, "uhd")
	is60Hz := strings.Contains(low, "60帧") || strings.Contains(low, "60fps") || strings.Contains(low, "60hz")
	isHighBitrate := strings.Contains(low, "高码") || strings.Contains(low, "原盘") || strings.Contains(low, "remux") || strings.Contains(low, "蓝光") || strings.Contains(low, "hq")
	isHDR := strings.Contains(low, "hdr")
	is1080P := strings.Contains(low, "1080")

	switch {
	case is4K && is60Hz && isHighBitrate:
		return 400
	case is4K && is60Hz:
		return 300
	case is4K && isHighBitrate:
		return 250
	case is4K && isHDR:
		return 230
	case is4K:
		return 220
	case is1080P:
		return 200
	default:
		return 150
	}
}

func selectTrackCandidates(shareItems []quark.ShareFileItem, subPrefix string, incRe *regexp.Regexp) []quark.ShareFileItem {
	var candidates []quark.ShareFileItem
	for _, it := range shareItems {
		if !it.IsVideo {
			continue
		}
		if subPrefix != "" && subPrefix != "." {
			rel := strings.Trim(strings.TrimSpace(it.RelPath), "/")
			if rel != subPrefix && !strings.HasPrefix(rel, subPrefix+"/") {
				continue
			}
		}
		if incRe != nil && !incRe.MatchString(it.FileName) {
			continue
		}
		candidates = append(candidates, it)
	}
	if len(candidates) == 0 {
		return nil
	}

	if subPrefix == "" || subPrefix == "." {
		nonDolby := make([]quark.ShareFileItem, 0, len(candidates))
		for _, it := range candidates {
			if !IsDolbyVision(it.RelPath + "/" + it.FileName) {
				nonDolby = append(nonDolby, it)
			}
		}
		// 仅当存在非杜比片源时过滤杜比；纯杜比分享保留兜底避免 0 集入库
		if len(nonDolby) > 0 {
			candidates = nonDolby
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		pi := QualityPriority(candidates[i].RelPath + " " + candidates[i].FileName)
		pj := QualityPriority(candidates[j].RelPath + " " + candidates[j].FileName)
		if pi != pj {
			return pi > pj
		}
		return candidates[i].Size > candidates[j].Size
	})
	return candidates
}

func seasonFromRelPath(relPath string) int {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if clean == "" {
		return 0
	}
	dir := path.Dir(clean)
	if dir == "" || dir == "." {
		return 0
	}
	segs := strings.Split(dir, "/")
	for i := len(segs) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(segs[i])
		if seg == "" || seg == "." {
			continue
		}
		if sn := rules.ParseSeasonDirNumber(seg); sn != nil && *sn > 0 {
			return *sn
		}
	}
	return 0
}

func extractSeasonAndEpisode(relPath, fileName string) (season int, epNum int, isSpecial bool) {
	if rules.IsVarietyOrSpecial(fileName) {
		se := seasonFromRelPath(relPath)
		if se <= 0 {
			se, _ = scraper.ParseEpisodeNumbers(fileName)
		}
		if se <= 0 {
			se = 1
		}
		return se, 0, true
	}
	se, ep := scraper.ParseEpisodeNumbers(fileName)
	if !rules.HasExplicitSeasonToken(fileName) {
		if dirSe := seasonFromRelPath(relPath); dirSe > 0 {
			se = dirSe
		}
	}
	if se <= 0 {
		se = 1
	}
	return se, ep, false
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func compareNatural(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		if isASCIIDigit(a[ia]) && isASCIIDigit(b[ib]) {
			startA, startB := ia, ib
			for ia < len(a) && isASCIIDigit(a[ia]) {
				ia++
			}
			for ib < len(b) && isASCIIDigit(b[ib]) {
				ib++
			}
			rawA, rawB := a[startA:ia], b[startB:ib]
			trimA, trimB := strings.TrimLeft(rawA, "0"), strings.TrimLeft(rawB, "0")
			if len(trimA) != len(trimB) {
				if len(trimA) < len(trimB) {
					return -1
				}
				return 1
			}
			if trimA != trimB {
				if trimA < trimB {
					return -1
				}
				return 1
			}
			if len(rawA) != len(rawB) {
				if len(rawA) < len(rawB) {
					return -1
				}
				return 1
			}
			continue
		}
		ca, cb := a[ia], b[ib]
		la, lb := ca, cb
		if la >= 'A' && la <= 'Z' {
			la += 'a' - 'A'
		}
		if lb >= 'A' && lb <= 'Z' {
			lb += 'a' - 'A'
		}
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if len(a)-ia != len(b)-ib {
		if len(a)-ia < len(b)-ib {
			return -1
		}
		return 1
	}
	return 0
}

func sortShareItemsNatural(items []quark.ShareFileItem, subPrefix string) {
	if len(items) <= 1 {
		return
	}
	type sortKey struct {
		subDir string
		season int
		epNum  int
	}
	keys := make(map[string]sortKey, len(items))
	for _, it := range items {
		k := it.RelPath + "\x00" + it.FileName
		if _, ok := keys[k]; ok {
			continue
		}
		se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.FileName)
		if isSpecial {
			ep = 0
		}
		keys[k] = sortKey{
			subDir: quark.RelativeSubDir(it.RelPath, subPrefix),
			season: se,
			epNum:  ep,
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		ki := keys[items[i].RelPath+"\x00"+items[i].FileName]
		kj := keys[items[j].RelPath+"\x00"+items[j].FileName]
		if ki.subDir != kj.subDir {
			return compareNatural(ki.subDir, kj.subDir) < 0
		}
		if ki.season != kj.season {
			return ki.season < kj.season
		}
		if ki.epNum != kj.epNum {
			return ki.epNum < kj.epNum
		}
		return compareNatural(items[i].FileName, items[j].FileName) < 0
	})
}

func fileSizeKey(name string, size int64) string {
	return fmt.Sprintf("%s|%d", name, size)
}

// dedupeTrackCandidates 按相对路径、S%02dE%02d 与根目录文件名去重，优先保留高画质大体积的排序靠前候选。
func dedupeTrackCandidates(candidates []quark.ShareFileItem, subPrefix string, existingRelKeys, existingEpKeys, existingRootNames map[string]struct{}) []quark.ShareFileItem {
	if existingRelKeys == nil {
		existingRelKeys = make(map[string]struct{}, len(candidates))
	}
	if existingEpKeys == nil {
		existingEpKeys = make(map[string]struct{}, len(candidates))
	}
	if existingRootNames == nil {
		existingRootNames = make(map[string]struct{}, len(candidates))
	}
	var toSave []quark.ShareFileItem
	for _, it := range candidates {
		subDir := quark.RelativeSubDir(it.RelPath, subPrefix)
		relKey := it.FileName
		if subDir != "" {
			relKey = subDir + "/" + it.FileName
		}
		if _, ok := existingRelKeys[relKey]; ok {
			continue
		}
		if subDir == "" {
			if _, ok := existingRootNames[it.FileName]; ok {
				continue
			}
		}
		se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.FileName)
		if !isSpecial && ep > 0 {
			key := fmt.Sprintf("S%02dE%02d", se, ep)
			if _, ok := existingEpKeys[key]; ok {
				continue
			}
			existingEpKeys[key] = struct{}{}
		} else if isSpecial && (subDir == "" || se == 1) {
			if _, ok := existingRootNames[it.FileName]; ok {
				continue
			}
		}
		existingRelKeys[relKey] = struct{}{}
		toSave = append(toSave, it)
	}
	return toSave
}

type Scheduler struct {
	db      *database.DB
	quark   *quark.Client
	scraper *scraper.Service
	log     *slog.Logger

	searcher       SourceSearcher
	autoFindMu     sync.Mutex
	autoFindRecent map[int64]time.Time
}

func NewScheduler(db *database.DB, q *quark.Client, sc *scraper.Service, log *slog.Logger) *Scheduler {
	return &Scheduler{db: db, quark: q, scraper: sc, log: log}
}

// SetSourceSearcher 注入外部资源搜索器（PanSou），用于追更源失效或落后时自动找新源。
func (s *Scheduler) SetSourceSearcher(searcher SourceSearcher) {
	if s == nil {
		return
	}
	s.searcher = searcher
}

type TrackSchedule struct {
	Mode string `json:"mode"` // "daily" | "weekly"
	Days []int  `json:"days"` // 1=Mon .. 7=Sun (for weekly)
	Time string `json:"time"` // "HH:MM"
}

func (s *Scheduler) Start(ctx context.Context) {
	go func() {
		lastSlot := ""
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				slot := now.Format("2006-01-02 15:04")
				if slot == lastSlot {
					continue
				}
				if s.shouldRunNow(ctx, now) {
					lastSlot = slot
					s.runAllEnabled(ctx, true)
				}
			}
		}
	}()
}

func (s *Scheduler) shouldRunNow(ctx context.Context, now time.Time) bool {
	if en, _ := s.db.GetSetting(ctx, "track_schedule_enabled"); strings.TrimSpace(en) == "0" || strings.EqualFold(strings.TrimSpace(en), "false") {
		return false
	}
	raw, _ := s.db.GetSetting(ctx, "track_schedules_json")
	var schedules []TrackSchedule
	_ = json.Unmarshal([]byte(raw), &schedules)
	if len(schedules) == 0 {
		schedules = []TrackSchedule{{Mode: "daily", Time: "03:00"}}
	}
	hhmm := now.Format("15:04")
	wd := int(now.Weekday())
	if wd == 0 {
		wd = 7
	}
	for _, sc := range schedules {
		if strings.TrimSpace(sc.Time) != hhmm {
			continue
		}
		if sc.Mode == "weekly" && len(sc.Days) > 0 {
			hit := false
			for _, d := range sc.Days {
				if d == wd {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		return true
	}
	return false
}

func (s *Scheduler) RunAllEnabledForUser(ctx context.Context, userID int64) (int, int) {
	if s.quark != nil {
		if cb := s.quark.CircuitBreaker(); cb != nil && cb.IsOpen() {
			return 0, 0
		}
	}
	subs, err := s.db.ListSubscriptionsByUser(ctx, userID)
	if err != nil {
		return 0, 0
	}
	checked, totalAdded := 0, 0
	for _, sub := range subs {
		if !sub.Enabled {
			continue
		}
		checked++
		if res, rerr := s.runOne(ctx, sub.ID, true, true); rerr == nil && res != nil {
			totalAdded += res.AddedCount
		} else if quark.IsRateLimitOrBanError(rerr) {
			break
		}
	}
	return checked, totalAdded
}

func (s *Scheduler) RunAllEnabled(ctx context.Context) {
	s.runAllEnabled(ctx, true)
}

func (s *Scheduler) runAllEnabled(ctx context.Context, allowProactiveAutoFind bool) {
	if s != nil && s.quark != nil {
		if cb := s.quark.CircuitBreaker(); cb != nil && cb.IsOpen() {
			return
		}
	}
	subs, err := s.db.ListSubscriptions(ctx)
	if err != nil {
		return
	}
	for _, sub := range subs {
		if !sub.Enabled {
			continue
		}
		if sub.EndDate != "" {
			if dt, err := time.Parse("2006-01-02", sub.EndDate); err == nil {
				if time.Now().After(dt.Add(24 * time.Hour)) {
					sub.Enabled = false
					sub.LastStatus = "已过完结日期，自动停止追更"
					_, _ = s.db.UpsertSubscription(ctx, &sub)
					continue
				}
			}
		}
		if _, rerr := s.runOne(ctx, sub.ID, true, allowProactiveAutoFind); rerr != nil && quark.IsRateLimitOrBanError(rerr) {
			break
		}
	}
}

type RunResult struct {
	Subscription *database.TVSubscription `json:"subscription"`
	AddedCount   int                      `json:"added_count"`
	AddedFiles   []string                 `json:"added_files"`
}

func (s *Scheduler) RunOne(ctx context.Context, subID int64) (*RunResult, error) {
	return s.runOne(ctx, subID, true, true)
}

func (s *Scheduler) runOne(ctx context.Context, subID int64, allowAutoFind, allowProactiveAutoFind bool) (*RunResult, error) {
	sub, err := s.db.GetSubscription(ctx, subID)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return nil, fmt.Errorf("追更任务不存在")
	}

	targetPath := strings.TrimSpace(sub.TargetPath)
	if targetPath == "" {
		libRoot, _ := s.db.GetSetting(ctx, "library_quark_path")
		if strings.TrimSpace(libRoot) == "" {
			libRoot = lifecycle.DefaultLibraryRootPath
		}
		if !strings.HasPrefix(libRoot, "/") {
			libRoot = "/" + libRoot
		}
		safeName := lifecycle.SafeQuarkFolderName(sub.ShareSubPath, sub.ShareURL, sub.TaskName)
		targetPath = strings.TrimRight(libRoot, "/") + "/TV/" + safeName
	}
	targetDirFID := strings.TrimSpace(sub.TargetDirFID)
	if targetDirFID == "" {
		targetDirFID, err = s.quark.EnsureDirPath(ctx, targetPath)
		if err != nil {
			sub.LastCheckAt = time.Now().Unix()
			sub.LastStatus = "目录初始化失败: " + err.Error()
			_, _ = s.db.UpsertSubscription(ctx, sub)
			return nil, err
		}
		sub.TargetDirFID = targetDirFID
		sub.TargetPath = targetPath
	}

	_, pwdID, stoken, shareItems, err := s.quark.InspectShareFiles(ctx, sub.ShareURL, sub.SharePwd)
	if err != nil {
		sub.LastCheckAt = time.Now().Unix()
		if IsDeadShareError(err) {
			if allowAutoFind && s.searcher != nil && s.autoFindEnabled(ctx) {
				if res, handled := s.autoHealDeadSource(ctx, sub, err); handled {
					if res != nil {
						return res, nil
					}
					return nil, fmt.Errorf("%w: %v", ErrShareInvalid, err)
				}
			}
			sub.Enabled = false
			sub.LastStatus = "源链接已失效，请换源续追"
			_, _ = s.db.UpsertSubscription(ctx, sub)
			if s.log != nil {
				s.log.Warn("追更分享链接已失效，已自动暂停并等待换源", "sub_id", sub.ID, "task", sub.TaskName, "err", err.Error())
			}
			return nil, fmt.Errorf("%w: %v", ErrShareInvalid, err)
		}
		sub.LastStatus = "分享检查失败: " + err.Error()
		_, _ = s.db.UpsertSubscription(ctx, sub)
		return nil, err
	}

	existingItems, existingDirMap, err := s.listDirTreeRecursive(ctx, targetDirFID, "", 0)
	if err != nil {
		return nil, err
	}
	existingRelKeys := make(map[string]struct{}, len(existingItems))
	existingRootNames := make(map[string]struct{}, len(existingItems))
	existingEpKeys := make(map[string]struct{}, len(existingItems))
	existingIDs := make(map[string]struct{}, len(existingItems))
	for _, it := range existingItems {
		if it.IsDir {
			continue
		}
		rel := strings.Trim(strings.ReplaceAll(it.RelPath, "\\", "/"), "/")
		if rel != "" {
			existingRelKeys[rel] = struct{}{}
		}
		if quark.DirOfRelPath(rel) == "" {
			existingRootNames[it.Name] = struct{}{}
		}
		existingIDs[it.ID] = struct{}{}
		if quark.IsVideoFilename(it.Name) {
			se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.Name)
			if !isSpecial && ep > 0 {
				existingEpKeys[fmt.Sprintf("S%02dE%02d", se, ep)] = struct{}{}
			}
		}
	}

	dbFIDs := make(map[string]struct{})
	dbBaseCount := 0
	reconciledCount := 0
	if sub.MediaItemID > 0 {
		dbEps, _ := s.db.ListMediaEpisodes(ctx, sub.MediaItemID)
		dbBaseCount = len(dbEps)
		dbFIDs = make(map[string]struct{}, len(dbEps)+len(existingItems))
		for _, ep := range dbEps {
			if ep.QuarkFID != "" {
				dbFIDs[ep.QuarkFID] = struct{}{}
			}
			if ep.EpisodeNum > 0 && ep.SeasonNum > 0 {
				existingEpKeys[fmt.Sprintf("S%02dE%02d", ep.SeasonNum, ep.EpisodeNum)] = struct{}{}
			}
			if ep.FileName != "" {
				folder := strings.Trim(strings.ReplaceAll(ep.FolderName, "\\", "/"), "/")
				if folder != "" {
					existingRelKeys[folder+"/"+ep.FileName] = struct{}{}
				} else {
					existingRelKeys[ep.FileName] = struct{}{}
					existingRootNames[ep.FileName] = struct{}{}
				}
			}
		}
		// DB 缺集自愈对账：网盘已有视频但 DB 缺失时立即补录
		for _, it := range existingItems {
			if it.IsDir || !quark.IsVideoFilename(it.Name) {
				continue
			}
			if _, ok := dbFIDs[it.ID]; ok {
				continue
			}
			se, epNum, isSpecial := extractSeasonAndEpisode(it.RelPath, it.Name)
			if isSpecial {
				epNum = 0
			}
			epTitle := strings.TrimSpace(strings.TrimSuffix(it.Name, filepath.Ext(it.Name)))
			if epNum > 0 {
				epTitle = fmt.Sprintf("第%d集", epNum)
			}
			if _, ierr := s.db.InsertMediaEpisode(ctx, &database.MediaEpisode{
				MediaItemID:  sub.MediaItemID,
				SeasonNum:    se,
				EpisodeNum:   epNum,
				Title:        epTitle,
				QuarkFID:     it.ID,
				ParentDirFID: targetDirFID,
				FolderName:   quark.DirOfRelPath(it.RelPath),
				FileName:     it.Name,
				FileSize:     it.Size,
			}); ierr == nil {
				dbFIDs[it.ID] = struct{}{}
				reconciledCount++
			}
		}
	}

	var incRe *regexp.Regexp
	if strings.TrimSpace(sub.IncludeRegex) != "" {
		incRe, _ = regexp.Compile(sub.IncludeRegex)
	}

	subPrefix := strings.Trim(strings.ReplaceAll(strings.TrimSpace(sub.ShareSubPath), "\\", "/"), "/")
	candidates := selectTrackCandidates(shareItems, subPrefix, incRe)
	toSave := dedupeTrackCandidates(candidates, subPrefix, existingRelKeys, existingEpKeys, existingRootNames)

	var addedFiles []string
	newlyInsertedCount := 0
	if len(toSave) > 0 {
		sortShareItemsNatural(toSave, subPrefix)
		relPathBySizeKey := make(map[string]string, len(toSave))
		relPathByName := make(map[string]string, len(toSave))
		for _, ts := range toSave {
			sk := fileSizeKey(ts.FileName, ts.Size)
			if _, ok := relPathBySizeKey[sk]; !ok {
				relPathBySizeKey[sk] = ts.RelPath
			}
			if _, ok := relPathByName[ts.FileName]; !ok {
				relPathByName[ts.FileName] = ts.RelPath
			}
		}
		savedTopFIDs, err := s.quark.SaveShareFilesBySubDir(ctx, pwdID, stoken, targetDirFID, subPrefix, toSave, existingDirMap, shareItems)
		if err != nil {
			sub.LastCheckAt = time.Now().Unix()
			sub.LastStatus = "转存失败: " + err.Error()
			_, _ = s.db.UpsertSubscription(ctx, sub)
			return nil, err
		}
		savedSet := make(map[string]struct{}, len(savedTopFIDs))
		for _, id := range savedTopFIDs {
			savedSet[id] = struct{}{}
		}
		afterItems, _, _ := s.listDirTreeRecursive(ctx, targetDirFID, "", 0)
		for _, it := range afterItems {
			if it.IsDir || !quark.IsVideoFilename(it.Name) {
				continue
			}
			if _, inDB := dbFIDs[it.ID]; inDB {
				continue
			}
			_, isSavedDirect := savedSet[it.ID]
			_, isSavedParent := savedSet[it.ParentDirFID]
			_, wasExisting := existingIDs[it.ID]
			if !isSavedDirect && !isSavedParent && wasExisting {
				continue
			}
			rel := it.RelPath
			if quark.DirOfRelPath(rel) == "" {
				if shareRel := relPathBySizeKey[fileSizeKey(it.Name, it.Size)]; shareRel != "" {
					rel = shareRel
				} else if shareRel := relPathByName[it.Name]; shareRel != "" {
					rel = shareRel
				}
			}
			se, epNum, isSpecial := extractSeasonAndEpisode(rel, it.Name)
			if isSpecial {
				epNum = 0
			}
			// 保留夸克网盘原文件名，严禁改名触发版权和谐；标准集数标题仅存入数据库展示
			finalName := it.Name
			addedFiles = append(addedFiles, finalName)
			if sub.MediaItemID > 0 {
				epTitle := strings.TrimSpace(strings.TrimSuffix(finalName, filepath.Ext(finalName)))
				if epNum > 0 {
					epTitle = fmt.Sprintf("第%d集", epNum)
				}
				if _, ierr := s.db.InsertMediaEpisode(ctx, &database.MediaEpisode{
					MediaItemID:  sub.MediaItemID,
					SeasonNum:    se,
					EpisodeNum:   epNum,
					Title:        epTitle,
					QuarkFID:     it.ID,
					ParentDirFID: targetDirFID,
					FolderName:   quark.DirOfRelPath(it.RelPath),
					FileName:     finalName,
					FileSize:     it.Size,
				}); ierr == nil {
					dbFIDs[it.ID] = struct{}{}
					newlyInsertedCount++
				}
			}
		}
	}

	if sub.MediaItemID > 0 && (len(addedFiles) > 0 || reconciledCount > 0) {
		_ = s.db.NormalizeTVEpisodeTitles(ctx, sub.MediaItemID)
	}

	sub.LastCheckAt = time.Now().Unix()
	if sub.MediaItemID > 0 {
		sub.LastEpisodeCount = dbBaseCount + reconciledCount + newlyInsertedCount
	} else {
		sub.LastEpisodeCount += len(addedFiles)
	}
	switch {
	case len(addedFiles) > 0 && reconciledCount > 0:
		sub.LastStatus = fmt.Sprintf("本次更新 %d 集，补录 %d 集（%s）", len(addedFiles), reconciledCount, time.Now().Format("01-02 15:04"))
	case len(addedFiles) > 0:
		sub.LastStatus = fmt.Sprintf("本次更新 %d 集（%s）", len(addedFiles), time.Now().Format("01-02 15:04"))
	case reconciledCount > 0:
		sub.LastStatus = fmt.Sprintf("自愈补录 %d 集（%s）", reconciledCount, time.Now().Format("01-02 15:04"))
	default:
		sub.LastStatus = fmt.Sprintf("已是最新（%s）", time.Now().Format("01-02 15:04"))
	}
	_, _ = s.db.UpsertSubscription(ctx, sub)

	if allowAutoFind && allowProactiveAutoFind && len(addedFiles) == 0 {
		if res := s.tryProactiveAutoFind(ctx, sub); res != nil {
			return res, nil
		}
	}

	return &RunResult{
		Subscription: sub,
		AddedCount:   len(addedFiles),
		AddedFiles:   addedFiles,
	}, nil
}

// ReplaceSourceFull 整体换源：原子新建空仓转存新源全部集数及字幕，切换数据库后再异步永久删除旧网盘目录。
func (s *Scheduler) ReplaceSourceFull(ctx context.Context, sub *database.TVSubscription, newURL, newPwd, newSubPath string, enableTracking bool) (*RunResult, error) {
	if sub == nil {
		return nil, fmt.Errorf("追更任务不存在")
	}
	newURL = strings.TrimSpace(newURL)
	newPwd = strings.TrimSpace(newPwd)
	newSubPath = strings.TrimSpace(newSubPath)
	if newURL == "" {
		return nil, fmt.Errorf("新分享链接不能为空")
	}

	var incRe *regexp.Regexp
	if strings.TrimSpace(sub.IncludeRegex) != "" {
		incRe, _ = regexp.Compile(sub.IncludeRegex)
	}

	_, pwdID, stoken, shareItems, err := s.quark.InspectShareFiles(ctx, newURL, newPwd)
	if err != nil {
		if IsDeadShareError(err) {
			return nil, fmt.Errorf("%w: %v", ErrShareInvalid, err)
		}
		return nil, err
	}

	subPrefix := strings.Trim(strings.ReplaceAll(newSubPath, "\\", "/"), "/")
	candidates := selectTrackCandidates(shareItems, subPrefix, incRe)
	toSave := dedupeTrackCandidates(candidates, subPrefix, nil, nil, nil)
	if len(toSave) == 0 {
		return nil, fmt.Errorf("新分享源所选目录下未找到可转存的视频文件，旧收藏已保留")
	}
	sortShareItemsNatural(toSave, subPrefix)

	saveBatch := make([]quark.ShareFileItem, 0, len(toSave)+16)
	saveBatch = append(saveBatch, toSave...)
	subCount := 0
	seenSub := make(map[string]struct{}, 16)
	for _, it := range shareItems {
		if !it.IsSubtitle {
			continue
		}
		if subPrefix != "" && subPrefix != "." {
			rel := strings.Trim(strings.TrimSpace(it.RelPath), "/")
			if rel != subPrefix && !strings.HasPrefix(rel, subPrefix+"/") {
				continue
			}
		}
		if _, ok := seenSub[it.FID]; ok {
			continue
		}
		seenSub[it.FID] = struct{}{}
		saveBatch = append(saveBatch, it)
		subCount++
		if subCount >= 200 {
			break
		}
	}

	oldDirFID := strings.TrimSpace(sub.TargetDirFID)
	if oldDirFID == "" && sub.MediaItemID > 0 {
		if item, gerr := s.db.GetMediaItem(ctx, sub.MediaItemID); gerr == nil && item != nil {
			oldDirFID = strings.TrimSpace(item.QuarkDirFID)
		}
	}

	targetPath := strings.TrimSpace(sub.TargetPath)
	if targetPath == "" {
		libRoot, _ := s.db.GetSetting(ctx, "library_quark_path")
		if strings.TrimSpace(libRoot) == "" {
			libRoot = lifecycle.DefaultLibraryRootPath
		}
		if !strings.HasPrefix(libRoot, "/") {
			libRoot = "/" + libRoot
		}
		safeName := lifecycle.SafeQuarkFolderName(newSubPath, newURL, sub.TaskName)
		targetPath = strings.TrimRight(libRoot, "/") + "/TV/" + safeName
	}
	cleanPath := "/" + strings.Trim(targetPath, "/")
	parentPath := path.Dir(cleanPath)
	baseName := lifecycle.SafeQuarkFolderName(newSubPath, newURL, sub.TaskName)

	parentID, err := s.quark.EnsureDirPath(ctx, parentPath)
	if err != nil {
		return nil, err
	}

	newFolder, err := s.quark.CreateFolder(ctx, parentID, baseName)
	if err != nil {
		newFolder, err = s.quark.CreateFolder(ctx, parentID, fmt.Sprintf("%s_%s", baseName, time.Now().Format("0102_150405")))
		if err != nil {
			return nil, fmt.Errorf("创建新仓目录失败: %w", err)
		}
	}
	newDirFID := newFolder.ID

	if _, err = s.quark.SaveShareFilesBySubDir(ctx, pwdID, stoken, newDirFID, subPrefix, saveBatch, nil, shareItems); err != nil {
		if newDirFID != "" {
			fid := newDirFID
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				defer cancel()
				if derr := s.quark.PermanentDelete(bg, []string{fid}); derr != nil && s.log != nil {
					s.log.Warn("换源转存失败回滚清理半成品目录失败", "dir_fid", fid, "err", derr)
				}
			}()
		}
		return nil, err
	}

	listNewVideos := func() []trackedFileItem {
		afterItems, _, _ := s.listDirTreeRecursive(ctx, newDirFID, "", 0)
		var all []trackedFileItem
		for _, it := range afterItems {
			if it.IsDir || !quark.IsVideoFilename(it.Name) {
				continue
			}
			all = append(all, it)
		}
		return all
	}
	matchedVideos := listNewVideos()
	if len(matchedVideos) == 0 {
		select {
		case <-ctx.Done():
		case <-time.After(350 * time.Millisecond):
		}
		matchedVideos = listNewVideos()
	}
	if len(matchedVideos) == 0 {
		if newDirFID != "" {
			fid := newDirFID
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				defer cancel()
				_ = s.quark.PermanentDelete(bg, []string{fid})
			}()
		}
		return nil, fmt.Errorf("新源转存后未检索到视频文件，已保留旧收藏")
	}

	addedFiles := make([]string, 0, len(matchedVideos))
	relPathBySizeKey := make(map[string]string, len(toSave))
	relPathByName := make(map[string]string, len(toSave))
	for _, ts := range toSave {
		sk := fileSizeKey(ts.FileName, ts.Size)
		if _, ok := relPathBySizeKey[sk]; !ok {
			relPathBySizeKey[sk] = ts.RelPath
		}
		if _, ok := relPathByName[ts.FileName]; !ok {
			relPathByName[ts.FileName] = ts.RelPath
		}
	}
	var epsToSave []database.MediaEpisode
	for _, it := range matchedVideos {
		rel := it.RelPath
		if quark.DirOfRelPath(rel) == "" {
			if shareRel := relPathBySizeKey[fileSizeKey(it.Name, it.Size)]; shareRel != "" {
				rel = shareRel
			} else if shareRel := relPathByName[it.Name]; shareRel != "" {
				rel = shareRel
			}
		}
		se, epNum, isSpecial := extractSeasonAndEpisode(rel, it.Name)
		if isSpecial {
			epNum = 0
		}
		finalName := it.Name
		addedFiles = append(addedFiles, finalName)
		if sub.MediaItemID > 0 {
			epTitle := strings.TrimSpace(strings.TrimSuffix(finalName, filepath.Ext(finalName)))
			if epNum > 0 {
				epTitle = fmt.Sprintf("第%d集", epNum)
			}
			epsToSave = append(epsToSave, database.MediaEpisode{
				MediaItemID:  sub.MediaItemID,
				SeasonNum:    se,
				EpisodeNum:   epNum,
				Title:        epTitle,
				QuarkFID:     it.ID,
				ParentDirFID: newDirFID,
				FolderName:   quark.DirOfRelPath(it.RelPath),
				FileName:     finalName,
				FileSize:     it.Size,
			})
		}
	}
	if sub.MediaItemID > 0 {
		_ = s.db.DeleteSubtitleBindingsByMediaKey(ctx, sub.UserID, fmt.Sprintf("lib:%d", sub.MediaItemID))
		_ = s.db.DeleteSubtitleBindingsByMediaKey(ctx, sub.UserID, fmt.Sprintf("library:%d", sub.MediaItemID))
		if _, err := s.db.SaveMediaEpisodesBatch(ctx, sub.MediaItemID, epsToSave, true, true); err != nil {
			return nil, err
		}
		if err := s.db.UpdateMediaItemSourceAndDir(ctx, sub.MediaItemID, newURL, newPwd, newSubPath, newDirFID); err != nil {
			return nil, err
		}
	}

	sub.ShareURL = newURL
	sub.SharePwd = newPwd
	sub.ShareSubPath = newSubPath
	sub.TargetDirFID = newDirFID
	sub.TargetPath = cleanPath
	sub.Enabled = enableTracking
	sub.LastCheckAt = time.Now().Unix()
	sub.LastEpisodeCount = len(addedFiles)
	sub.LastStatus = fmt.Sprintf("已整体换源，入库 %d 集（%s）", len(addedFiles), time.Now().Format("01-02 15:04"))
	if _, err := s.db.UpsertSubscription(ctx, sub); err != nil {
		return nil, err
	}
	s.quark.InvalidateDirCache(cleanPath)

	if oldDirFID != "" && oldDirFID != newDirFID && oldDirFID != "0" && oldDirFID != parentID {
		fid := oldDirFID
		subID := sub.ID
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if derr := s.quark.PermanentDelete(bg, []string{fid}); derr != nil {
				if s.log != nil {
					s.log.Warn("整体换源异步删除旧夸克目录失败", "sub_id", subID, "old_dir_fid", fid, "err", derr)
				}
			} else if s.log != nil {
				s.log.Info("整体换源异步删除旧夸克目录成功", "sub_id", subID, "old_dir_fid", fid)
			}
		}()
	}

	return &RunResult{
		Subscription: sub,
		AddedCount:   len(addedFiles),
		AddedFiles:   addedFiles,
	}, nil
}

type trackedFileItem struct {
	domain.FileItem
	RelPath      string
	ParentDirFID string
}

func (s *Scheduler) listDirTreeRecursive(ctx context.Context, dirFID, prefix string, depth int) ([]trackedFileItem, map[string]string, error) {
	items, err := s.quark.ListFiles(ctx, dirFID)
	if err != nil {
		return nil, nil, err
	}
	dirMap := map[string]string{prefix: dirFID}

	type subJob struct {
		idx     int
		dirID   string
		relPath string
	}
	var subJobs []subJob
	slotJobIdx := make([]int, len(items))
	for i := range slotJobIdx {
		slotJobIdx[i] = -1
	}
	for i, it := range items {
		if it.IsDir {
			relPath := path.Join(prefix, it.Name)
			dirMap[relPath] = it.ID
			if depth < 4 {
				slotJobIdx[i] = len(subJobs)
				subJobs = append(subJobs, subJob{idx: len(subJobs), dirID: it.ID, relPath: relPath})
			}
		}
	}

	subResults := make([][]trackedFileItem, len(subJobs))
	subDirMaps := make([]map[string]string, len(subJobs))
	if len(subJobs) == 1 {
		sub, subDirs, serr := s.listDirTreeRecursive(ctx, subJobs[0].dirID, subJobs[0].relPath, depth+1)
		if serr == nil {
			subResults[0] = sub
			subDirMaps[0] = subDirs
		}
	} else if len(subJobs) > 1 {
		jobs := make(chan subJob, len(subJobs))
		for _, job := range subJobs {
			jobs <- job
		}
		close(jobs)

		workers := 4
		if len(subJobs) < workers {
			workers = len(subJobs)
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for job := range jobs {
					if ctx.Err() != nil {
						return
					}
					sub, subDirs, serr := s.listDirTreeRecursive(ctx, job.dirID, job.relPath, depth+1)
					if serr == nil {
						subResults[job.idx] = sub
						subDirMaps[job.idx] = subDirs
					}
				}
			}()
		}
		wg.Wait()
	}

	var out []trackedFileItem
	for i, it := range items {
		relPath := path.Join(prefix, it.Name)
		if !it.IsDir {
			out = append(out, trackedFileItem{
				FileItem:     it,
				RelPath:      relPath,
				ParentDirFID: dirFID,
			})
		} else if j := slotJobIdx[i]; j >= 0 {
			out = append(out, subResults[j]...)
			for k, v := range subDirMaps[j] {
				dirMap[k] = v
			}
		}
	}
	return out, dirMap, nil
}

func (s *Scheduler) listDirFilesRecursive(ctx context.Context, dirFID, prefix string, depth int) ([]trackedFileItem, error) {
	items, _, err := s.listDirTreeRecursive(ctx, dirFID, prefix, depth)
	return items, err
}
