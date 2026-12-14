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

// dedupeTrackCandidates 按 S%02dE%02d 与文件名去重，优先保留高画质大体积的排序靠前候选。
func dedupeTrackCandidates(candidates []quark.ShareFileItem, existingNames, existingEpKeys map[string]struct{}) []quark.ShareFileItem {
	if existingNames == nil {
		existingNames = make(map[string]struct{}, len(candidates))
	}
	if existingEpKeys == nil {
		existingEpKeys = make(map[string]struct{}, len(candidates))
	}
	var toSave []quark.ShareFileItem
	for _, it := range candidates {
		if _, ok := existingNames[it.FileName]; ok {
			continue
		}
		se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.FileName)
		if !isSpecial && ep > 0 {
			key := fmt.Sprintf("S%02dE%02d", se, ep)
			if _, ok := existingEpKeys[key]; ok {
				continue
			}
			existingEpKeys[key] = struct{}{}
		}
		existingNames[it.FileName] = struct{}{}
		toSave = append(toSave, it)
	}
	return toSave
}

type Scheduler struct {
	db      *database.DB
	quark   *quark.Client
	scraper *scraper.Service
	log     *slog.Logger
}

func NewScheduler(db *database.DB, q *quark.Client, sc *scraper.Service, log *slog.Logger) *Scheduler {
	return &Scheduler{db: db, quark: q, scraper: sc, log: log}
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
					s.RunAllEnabled(ctx)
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
		if res, rerr := s.RunOne(ctx, sub.ID); rerr == nil && res != nil {
			totalAdded += res.AddedCount
		}
	}
	return checked, totalAdded
}

func (s *Scheduler) RunAllEnabled(ctx context.Context) {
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
		_, _ = s.RunOne(ctx, sub.ID)
	}
}

type RunResult struct {
	Subscription *database.TVSubscription `json:"subscription"`
	AddedCount   int                      `json:"added_count"`
	AddedFiles   []string                 `json:"added_files"`
}

func (s *Scheduler) RunOne(ctx context.Context, subID int64) (*RunResult, error) {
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

	existingItems, err := s.listDirFilesRecursive(ctx, targetDirFID, "", 0)
	if err != nil {
		return nil, err
	}
	existingNames := make(map[string]struct{}, len(existingItems))
	existingEpKeys := make(map[string]struct{}, len(existingItems))
	existingIDs := make(map[string]struct{}, len(existingItems))
	for _, it := range existingItems {
		if it.IsDir {
			continue
		}
		existingNames[it.Name] = struct{}{}
		existingIDs[it.ID] = struct{}{}
		se, ep, isSpecial := extractSeasonAndEpisode(it.RelPath, it.Name)
		if !isSpecial && ep > 0 {
			existingEpKeys[fmt.Sprintf("S%02dE%02d", se, ep)] = struct{}{}
		}
	}

	var incRe *regexp.Regexp
	if strings.TrimSpace(sub.IncludeRegex) != "" {
		incRe, _ = regexp.Compile(sub.IncludeRegex)
	}

	subPrefix := strings.Trim(strings.TrimSpace(sub.ShareSubPath), "/")
	candidates := selectTrackCandidates(shareItems, subPrefix, incRe)
	toSave := dedupeTrackCandidates(candidates, existingNames, existingEpKeys)

	var addedFiles []string
	if len(toSave) > 0 {
		relPathByName := make(map[string]string, len(toSave))
		for _, ts := range toSave {
			if _, ok := relPathByName[ts.FileName]; !ok {
				relPathByName[ts.FileName] = ts.RelPath
			}
		}
		savedTopFIDs, err := s.quark.SaveShareFiles(ctx, pwdID, stoken, targetDirFID, toSave)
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
		afterItems, _ := s.listDirFilesRecursive(ctx, targetDirFID, "", 0)
		for _, it := range afterItems {
			if it.IsDir || !quark.IsVideoFilename(it.Name) {
				continue
			}
			_, isSavedDirect := savedSet[it.ID]
			_, isSavedParent := savedSet[it.ParentDirFID]
			_, wasExisting := existingIDs[it.ID]
			if !isSavedDirect && !isSavedParent && (it.ParentDirFID == targetDirFID || wasExisting) {
				continue
			}
			rel := it.RelPath
			if d := path.Dir(strings.Trim(rel, "/")); d == "" || d == "." {
				if shareRel := relPathByName[it.Name]; shareRel != "" {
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
				_, _ = s.db.InsertMediaEpisode(ctx, &database.MediaEpisode{
					MediaItemID:  sub.MediaItemID,
					SeasonNum:    se,
					EpisodeNum:   epNum,
					Title:        epTitle,
					QuarkFID:     it.ID,
					ParentDirFID: targetDirFID,
					FileName:     finalName,
					FileSize:     it.Size,
				})
			}
		}
		if sub.MediaItemID > 0 && len(addedFiles) > 0 {
			_ = s.db.NormalizeTVEpisodeTitles(ctx, sub.MediaItemID)
		}
	}

	sub.LastCheckAt = time.Now().Unix()
	sub.LastEpisodeCount += len(addedFiles)
	if len(addedFiles) > 0 {
		sub.LastStatus = fmt.Sprintf("本次更新 %d 集（%s）", len(addedFiles), time.Now().Format("01-02 15:04"))
	} else {
		sub.LastStatus = fmt.Sprintf("已是最新（%s）", time.Now().Format("01-02 15:04"))
	}
	_, _ = s.db.UpsertSubscription(ctx, sub)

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

	subPrefix := strings.Trim(newSubPath, "/")
	candidates := selectTrackCandidates(shareItems, subPrefix, incRe)
	toSave := dedupeTrackCandidates(candidates, nil, nil)
	if len(toSave) == 0 {
		return nil, fmt.Errorf("新分享源所选目录下未找到可转存的视频文件，旧收藏已保留")
	}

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
		if subCount >= 50 {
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

	savedTopFIDs, err := s.quark.SaveShareFiles(ctx, pwdID, stoken, newDirFID, saveBatch)
	if err != nil {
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

	savedSet := make(map[string]struct{}, len(savedTopFIDs))
	for _, id := range savedTopFIDs {
		savedSet[id] = struct{}{}
	}
	listNewVideos := func() []trackedFileItem {
		afterItems, _ := s.listDirFilesRecursive(ctx, newDirFID, "", 0)
		var matched, all []trackedFileItem
		for _, it := range afterItems {
			if it.IsDir || !quark.IsVideoFilename(it.Name) {
				continue
			}
			all = append(all, it)
			_, isDirect := savedSet[it.ID]
			_, isParent := savedSet[it.ParentDirFID]
			if isDirect || isParent {
				matched = append(matched, it)
			}
		}
		if len(matched) > 0 {
			return matched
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
	if sub.MediaItemID > 0 {
		if err := s.db.DeleteMediaEpisodesByItem(ctx, sub.MediaItemID); err != nil {
			return nil, err
		}
		_ = s.db.DeleteSubtitleBindingsByMediaKey(ctx, sub.UserID, fmt.Sprintf("lib:%d", sub.MediaItemID))
		_ = s.db.DeleteSubtitleBindingsByMediaKey(ctx, sub.UserID, fmt.Sprintf("library:%d", sub.MediaItemID))
	}
	relPathByName := make(map[string]string, len(toSave))
	for _, ts := range toSave {
		if _, ok := relPathByName[ts.FileName]; !ok {
			relPathByName[ts.FileName] = ts.RelPath
		}
	}
	for _, it := range matchedVideos {
		rel := it.RelPath
		if d := path.Dir(strings.Trim(rel, "/")); d == "" || d == "." {
			if shareRel := relPathByName[it.Name]; shareRel != "" {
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
			_, _ = s.db.InsertMediaEpisode(ctx, &database.MediaEpisode{
				MediaItemID:  sub.MediaItemID,
				SeasonNum:    se,
				EpisodeNum:   epNum,
				Title:        epTitle,
				QuarkFID:     it.ID,
				ParentDirFID: newDirFID,
				FileName:     finalName,
				FileSize:     it.Size,
			})
		}
	}
	if sub.MediaItemID > 0 {
		_ = s.db.NormalizeTVEpisodeTitles(ctx, sub.MediaItemID)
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

func (s *Scheduler) listDirFilesRecursive(ctx context.Context, dirFID, prefix string, depth int) ([]trackedFileItem, error) {
	items, err := s.quark.ListFiles(ctx, dirFID)
	if err != nil {
		return nil, err
	}
	var out []trackedFileItem
	for _, it := range items {
		relPath := path.Join(prefix, it.Name)
		if !it.IsDir {
			out = append(out, trackedFileItem{
				FileItem:     it,
				RelPath:      relPath,
				ParentDirFID: dirFID,
			})
		} else if depth < 4 {
			sub, err := s.listDirFilesRecursive(ctx, it.ID, relPath, depth+1)
			if err == nil {
				out = append(out, sub...)
			}
		}
	}
	return out, nil
}
