package quark

import (
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mooncast/internal/domain"
)

const (
	pathShareToken     = "/share/sharepage/token"
	pathShareDetail    = "/share/sharepage/detail"
	pathShareSave      = "/share/sharepage/save"
	saveShareBatchSize = 50
)

var (
	reQuarkPwdID   = regexp.MustCompile(`/s/([A-Za-z0-9]+)`)
	reQuarkPwdCode = regexp.MustCompile(`[?&]pwd=([A-Za-z0-9]+)`)
	reQuarkPathFid = regexp.MustCompile(`/([A-Za-z0-9]{32})(?:-([^/]+))?`)
)

var videoExtSet = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".ts": true, ".mov": true,
	".wmv": true, ".flv": true, ".webm": true, ".m2ts": true, ".rmvb": true,
	".mpg": true, ".mpeg": true, ".m4v": true,
}

var subtitleExtSet = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".vtt": true,
}

func IsVideoFilename(name string) bool {
	return videoExtSet[strings.ToLower(filepath.Ext(strings.TrimSpace(name)))]
}

func IsSubtitleFilename(name string) bool {
	return subtitleExtSet[strings.ToLower(filepath.Ext(strings.TrimSpace(name)))]
}

func ParseShareURL(rawURL string) (pwdID, passcode, pdirFID string, err error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return "", "", "0", domain.Errorf(domain.CodeValidation, "分享链接不能为空")
	}
	m := reQuarkPwdID.FindStringSubmatch(u)
	if len(m) < 2 {
		return "", "", "0", domain.Errorf(domain.CodeValidation, "无法从链接中识别夸克分享 ID")
	}
	pwdID = m[1]
	if pm := reQuarkPwdCode.FindStringSubmatch(u); len(pm) >= 2 {
		passcode = pm[1]
	}
	pdirFID = "0"
	if matches := reQuarkPathFid.FindAllStringSubmatch(u, -1); len(matches) > 0 {
		pdirFID = matches[len(matches)-1][1]
	}
	return pwdID, passcode, pdirFID, nil
}

type ShareTokenInfo struct {
	Stoken string `json:"stoken"`
	Title  string `json:"title"`
}

func (c *Client) GetShareToken(ctx context.Context, pwdID, passcode string) (*ShareTokenInfo, error) {
	body := map[string]any{
		"pwd_id":   pwdID,
		"passcode": strings.TrimSpace(passcode),
	}
	var out struct {
		Stoken string `json:"stoken"`
		Title  string `json:"title"`
	}
	if _, err := c.apiRequest(ctx, http.MethodPost, pathShareToken, nil, body, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.Stoken) == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "获取夸克分享 stoken 失败")
	}
	return &ShareTokenInfo{Stoken: out.Stoken, Title: out.Title}, nil
}

type ShareFileItem struct {
	FID           string `json:"fid"`
	FileName      string `json:"file_name"`
	Size          int64  `json:"size"`
	IsDir         bool   `json:"is_dir"`
	ShareFidToken string `json:"share_fid_token"`
	RelPath       string `json:"rel_path"`
	IsVideo       bool   `json:"is_video"`
	IsSubtitle    bool   `json:"is_subtitle"`
}

func (c *Client) listShareDir(ctx context.Context, pwdID, stoken, pdirFID string) ([]ShareFileItem, error) {
	if strings.TrimSpace(pdirFID) == "" {
		pdirFID = "0"
	}
	var all []ShareFileItem
	for page := 1; ; page++ {
		q := url.Values{
			"pwd_id":                {pwdID},
			"stoken":                {stoken},
			"pdir_fid":              {pdirFID},
			"force":                 {"0"},
			"_page":                 {strconv.Itoa(page)},
			"_size":                 {"50"},
			"_fetch_banner":         {"0"},
			"_fetch_share":          {"0"},
			"_fetch_total":          {"1"},
			"_sort":                 {"file_type:asc,file_name:asc"},
			"ver":                   {"2"},
			"fetch_share_full_path": {"0"},
		}
		var data struct {
			List []struct {
				FID           string `json:"fid"`
				FileName      string `json:"file_name"`
				Size          int64  `json:"size"`
				Dir           bool   `json:"dir"`
				FileType      int    `json:"file_type"`
				ShareFidToken string `json:"share_fid_token"`
			} `json:"list"`
		}
		env, err := c.apiRequest(ctx, http.MethodGet, pathShareDetail, q, nil, &data)
		if err != nil {
			return nil, err
		}
		if len(data.List) == 0 {
			break
		}
		for _, it := range data.List {
			isDir := it.Dir || it.FileType == 0
			all = append(all, ShareFileItem{
				FID:           it.FID,
				FileName:      it.FileName,
				Size:          it.Size,
				IsDir:         isDir,
				ShareFidToken: it.ShareFidToken,
				RelPath:       it.FileName,
				IsVideo:       !isDir && IsVideoFilename(it.FileName),
				IsSubtitle:    !isDir && IsSubtitleFilename(it.FileName),
			})
		}
		var meta struct {
			Total int `json:"_total"`
		}
		if env != nil && len(env.Metadata) > 0 {
			_ = json.Unmarshal(env.Metadata, &meta)
		}
		if meta.Total > 0 && len(all) >= meta.Total {
			break
		}
		if len(data.List) < 50 {
			break
		}
	}
	return all, nil
}

// InspectShareFiles 递归展开最多 2 层目录，便于前端展示清晰的视频选集树。
func (c *Client) InspectShareFiles(ctx context.Context, shareURL, passcode string) (title string, pwdID string, stoken string, items []ShareFileItem, err error) {
	pwdID, urlPwd, pdirFID, err := ParseShareURL(shareURL)
	if err != nil {
		return "", "", "", nil, err
	}
	if strings.TrimSpace(passcode) == "" {
		passcode = urlPwd
	}

	cKey := pwdID + "|" + strings.TrimSpace(passcode) + "|" + pdirFID
	c.shareCacheMu.RLock()
	ent, ok := c.shareCache[cKey]
	hit := ok && time.Now().Before(ent.expiresAt)
	_, hasPwdDirs := c.shareDirsByPwd[pwdID]
	c.shareCacheMu.RUnlock()
	if hit {
		if !hasPwdDirs && len(ent.dirs) > 0 {
			c.shareCacheMu.Lock()
			if c.shareDirsByPwd == nil {
				c.shareDirsByPwd = make(map[string]map[string]ShareFileItem)
			}
			if c.shareDirsByPwd[pwdID] == nil {
				cpDirs := make(map[string]ShareFileItem, len(ent.dirs))
				for k, v := range ent.dirs {
					cpDirs[k] = v
				}
				c.shareDirsByPwd[pwdID] = cpDirs
			}
			c.shareCacheMu.Unlock()
		}
		cp := make([]ShareFileItem, len(ent.items))
		copy(cp, ent.items)
		return ent.title, ent.pwdID, ent.stoken, cp, nil
	}

	tok, err := c.GetShareToken(ctx, pwdID, passcode)
	if err != nil {
		return "", "", "", nil, err
	}
	top, err := c.listShareDir(ctx, pwdID, tok.Stoken, pdirFID)
	if err != nil {
		return "", "", "", nil, err
	}

	dirIndex := make(map[string]ShareFileItem)
	var result []ShareFileItem
	var walk func(list []ShareFileItem, prefix string, depth int) error
	walk = func(list []ShareFileItem, prefix string, depth int) error {
		for _, it := range list {
			rel := it.FileName
			if prefix != "" {
				rel = prefix + "/" + it.FileName
			}
			it.RelPath = rel
			if !it.IsDir {
				result = append(result, it)
				continue
			}
			dirIndex[rel] = it
			if depth >= 2 {
				result = append(result, it)
				continue
			}
			sub, serr := c.listShareDir(ctx, pwdID, tok.Stoken, it.FID)
			if serr != nil || len(sub) == 0 {
				result = append(result, it)
				continue
			}
			if err := walk(sub, rel, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(top, "", 0); err != nil {
		return "", "", "", nil, err
	}

	c.shareCacheMu.Lock()
	if c.shareCache == nil {
		c.shareCache = make(map[string]cachedShareInspect)
	}
	if c.shareDirsByPwd == nil {
		c.shareDirsByPwd = make(map[string]map[string]ShareFileItem)
	}
	if len(c.shareCache) > 200 {
		now := time.Now()
		for k, v := range c.shareCache {
			if now.After(v.expiresAt) {
				delete(c.shareCache, k)
			}
		}
	}
	cpStore := make([]ShareFileItem, len(result))
	copy(cpStore, result)
	cpDirsCache := make(map[string]ShareFileItem, len(dirIndex))
	cpDirsPwd := make(map[string]ShareFileItem, len(dirIndex))
	for k, v := range dirIndex {
		cpDirsCache[k] = v
		cpDirsPwd[k] = v
	}
	c.shareCache[cKey] = cachedShareInspect{
		title:     tok.Title,
		pwdID:     pwdID,
		stoken:    tok.Stoken,
		items:     cpStore,
		dirs:      cpDirsCache,
		expiresAt: time.Now().Add(5 * time.Minute),
	}
	c.shareDirsByPwd[pwdID] = cpDirsPwd
	c.shareCacheMu.Unlock()

	return tok.Title, pwdID, tok.Stoken, result, nil
}

func (c *Client) lookupShareDir(pwdID, fullRel string) (ShareFileItem, bool) {
	cleanRel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(fullRel), "\\", "/"), "/")
	if pwdID == "" || cleanRel == "" {
		return ShareFileItem{}, false
	}
	c.shareCacheMu.RLock()
	defer c.shareCacheMu.RUnlock()
	if c.shareDirsByPwd == nil {
		return ShareFileItem{}, false
	}
	dirs := c.shareDirsByPwd[pwdID]
	if dirs == nil {
		return ShareFileItem{}, false
	}
	it, ok := dirs[cleanRel]
	return it, ok
}

// DirOfRelPath 返回相对路径的干净父目录路径；根目录文件或无有效目录时返回 ""。
func DirOfRelPath(relPath string) string {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if clean == "" || !strings.Contains(clean, "/") {
		return ""
	}
	dir := path.Dir(clean)
	if dir == "" || dir == "." || dir == "/" {
		return ""
	}
	parts := strings.Split(dir, "/")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, "/")
}

// RelativeSubDir 剥离 basePrefix 前缀后返回相对子目录路径，用于在目标仓内保持目录结构落盘。
func RelativeSubDir(relPath, basePrefix string) string {
	rel := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if rel == "" {
		return ""
	}
	base := strings.Trim(strings.ReplaceAll(strings.TrimSpace(basePrefix), "\\", "/"), "/")
	if base != "" && base != "." {
		if rel == base {
			return ""
		}
		if strings.HasPrefix(rel, base+"/") {
			rel = strings.TrimLeft(strings.TrimPrefix(rel, base), "/")
		}
	}
	return DirOfRelPath(rel)
}

// SaveShareFiles 转存指定分享文件/目录到目标目录（超过 50 项自动分批），并轮询 task 获取新生成的网盘 fid 列表。
func (c *Client) SaveShareFiles(ctx context.Context, pwdID, stoken, toPdirFID string, items []ShareFileItem) ([]string, error) {
	if len(items) == 0 {
		return nil, domain.Errorf(domain.CodeValidation, "请选择至少一个要转存的文件")
	}
	if len(items) <= saveShareBatchSize {
		return c.saveShareFilesBatch(ctx, pwdID, stoken, toPdirFID, items)
	}
	allTopFIDs := make([]string, 0, len(items))
	for start := 0; start < len(items); start += saveShareBatchSize {
		end := start + saveShareBatchSize
		if end > len(items) {
			end = len(items)
		}
		batchFIDs, err := c.saveShareFilesBatch(ctx, pwdID, stoken, toPdirFID, items[start:end])
		if err != nil {
			return nil, err
		}
		allTopFIDs = append(allTopFIDs, batchFIDs...)
	}
	return allTopFIDs, nil
}

// SaveShareFilesBySubDir 按分享相对子目录自动在 rootDirFID 下创建子目录并分组转存；
// 当 allShareItems 非空且满足整夹纯净条件时走整夹直存快道，否则并发回退至分组转存。
func (c *Client) SaveShareFilesBySubDir(ctx context.Context, pwdID, stoken, rootDirFID, basePrefix string, items []ShareFileItem, existingDirMap map[string]string, allShareItems []ShareFileItem) ([]string, error) {
	if len(items) == 0 {
		return nil, domain.Errorf(domain.CodeValidation, "请选择至少一个要转存的文件")
	}

	dirCache := make(map[string]string, len(existingDirMap)+8)
	for k, v := range existingDirMap {
		if strings.TrimSpace(v) != "" {
			dirCache[k] = v
		}
	}
	dirCache[""] = rootDirFID

	base := strings.Trim(strings.ReplaceAll(strings.TrimSpace(basePrefix), "\\", "/"), "/")
	if base == "." {
		base = ""
	}

	var wholeSaved map[string]ShareFileItem
	if len(allShareItems) > 0 {
		selectedFIDSet := make(map[string]struct{}, len(items))
		for _, it := range items {
			if it.FID != "" {
				selectedFIDSet[it.FID] = struct{}{}
			}
		}

		dirVideos := make(map[string]map[string]struct{})
		for _, it := range allShareItems {
			if !it.IsVideo || it.FID == "" {
				continue
			}
			d := DirOfRelPath(it.RelPath)
			for d != "" {
				if dirVideos[d] == nil {
					dirVideos[d] = make(map[string]struct{})
				}
				dirVideos[d][it.FID] = struct{}{}
				d = DirOfRelPath(d)
			}
		}

		candSet := make(map[string]struct{})
		for _, it := range items {
			sd := RelativeSubDir(it.RelPath, basePrefix)
			if sd == "" {
				continue
			}
			cur := ""
			for _, seg := range strings.Split(sd, "/") {
				if cur == "" {
					cur = seg
				} else {
					cur += "/" + seg
				}
				candSet[cur] = struct{}{}
			}
		}
		cands := make([]string, 0, len(candSet))
		for sd := range candSet {
			cands = append(cands, sd)
		}
		sort.Slice(cands, func(i, j int) bool {
			di := strings.Count(cands[i], "/")
			dj := strings.Count(cands[j], "/")
			if di != dj {
				return di < dj
			}
			return cands[i] < cands[j]
		})

		wholeSaved = make(map[string]ShareFileItem)
		for _, sd := range cands {
			// 若更浅层祖先目录已确定整夹直存，跳过后代目录
			coveredByAncestor := false
			cur := ""
			for _, seg := range strings.Split(sd, "/") {
				if cur == "" {
					cur = seg
				} else {
					cur += "/" + seg
				}
				if cur == sd {
					break
				}
				if _, ok := wholeSaved[cur]; ok {
					coveredByAncestor = true
					break
				}
			}
			if coveredByAncestor {
				continue
			}
			if strings.TrimSpace(dirCache[sd]) != "" {
				continue
			}
			fullDirRel := sd
			if base != "" {
				fullDirRel = base + "/" + sd
			}
			dirItem, ok := c.lookupShareDir(pwdID, fullDirRel)
			if !ok || dirItem.FID == "" || dirItem.ShareFidToken == "" {
				continue
			}
			vids := dirVideos[fullDirRel]
			if len(vids) == 0 {
				continue
			}
			allSelected := true
			for vfid := range vids {
				if _, ok := selectedFIDSet[vfid]; !ok {
					allSelected = false
					break
				}
			}
			if allSelected {
				wholeSaved[sd] = dirItem
			}
		}
	}

	type subDirGroup struct {
		subDir string
		items  []ShareFileItem
	}
	groupIdx := make(map[string]int, 8)
	var groups []subDirGroup
	addToGroup := func(sd string, it ShareFileItem) {
		idx, ok := groupIdx[sd]
		if !ok {
			idx = len(groups)
			groupIdx[sd] = idx
			groups = append(groups, subDirGroup{subDir: sd})
		}
		groups[idx].items = append(groups[idx].items, it)
	}

	addedDirFID := make(map[string]struct{}, len(wholeSaved))
	for _, it := range items {
		sd := RelativeSubDir(it.RelPath, basePrefix)
		if sd != "" && len(wholeSaved) > 0 {
			matchedAnc := ""
			cur := ""
			for _, seg := range strings.Split(sd, "/") {
				if cur == "" {
					cur = seg
				} else {
					cur += "/" + seg
				}
				if _, ok := wholeSaved[cur]; ok {
					matchedAnc = cur
					break
				}
			}
			if matchedAnc != "" {
				dirItem := wholeSaved[matchedAnc]
				if _, done := addedDirFID[dirItem.FID]; !done {
					addedDirFID[dirItem.FID] = struct{}{}
					addToGroup(DirOfRelPath(matchedAnc), dirItem)
				}
				continue
			}
		}
		addToGroup(sd, it)
	}

	type resolvedGroup struct {
		destFID string
		items   []ShareFileItem
	}
	resolved := make([]resolvedGroup, len(groups))
	for i, g := range groups {
		destFID := rootDirFID
		if g.subDir != "" {
			var err error
			destFID, err = c.EnsureSubDirPath(ctx, rootDirFID, g.subDir, dirCache)
			if err != nil {
				return nil, err
			}
		}
		resolved[i] = resolvedGroup{destFID: destFID, items: g.items}
	}

	if len(resolved) == 1 {
		return c.SaveShareFiles(ctx, pwdID, stoken, resolved[0].destFID, resolved[0].items)
	}

	type groupJob struct {
		idx int
		g   resolvedGroup
	}
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan groupJob, len(resolved))
	for i, rg := range resolved {
		jobs <- groupJob{idx: i, g: rg}
	}
	close(jobs)

	results := make([][]string, len(resolved))
	var errMu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	workers := 3
	if len(resolved) < workers {
		workers = len(resolved)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if workerCtx.Err() != nil {
					return
				}
				fids, err := c.SaveShareFiles(workerCtx, pwdID, stoken, job.g.destFID, job.g.items)
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					errMu.Unlock()
					return
				}
				results[job.idx] = fids
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	allTopFIDs := make([]string, 0, len(items))
	for _, r := range results {
		allTopFIDs = append(allTopFIDs, r...)
	}
	return allTopFIDs, nil
}

func (c *Client) saveShareFilesBatch(ctx context.Context, pwdID, stoken, toPdirFID string, items []ShareFileItem) ([]string, error) {
	fidList := make([]string, 0, len(items))
	tokenList := make([]string, 0, len(items))
	for _, it := range items {
		fidList = append(fidList, it.FID)
		tokenList = append(tokenList, it.ShareFidToken)
	}
	q := url.Values{
		"uc_param_str": {""},
		"app":          {"clouddrive"},
		"__dt":         {strconv.Itoa(int((1 + rand.Float64()*4) * 60 * 1000))},
		"__t":          {strconv.FormatInt(time.Now().UnixMilli(), 10)},
	}
	body := map[string]any{
		"fid_list":       fidList,
		"fid_token_list": tokenList,
		"to_pdir_fid":    toPdirFID,
		"pwd_id":         pwdID,
		"stoken":         stoken,
		"pdir_fid":       "0",
		"scene":          "link",
	}
	var saveData struct {
		TaskID string `json:"task_id"`
	}
	if _, err := c.apiRequest(ctx, http.MethodPost, pathShareSave, q, body, &saveData); err != nil {
		return nil, err
	}
	if strings.TrimSpace(saveData.TaskID) == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "夸克转存未返回 task_id")
	}
	return c.waitSaveTask(ctx, saveData.TaskID)
}

func (c *Client) waitSaveTask(ctx context.Context, taskID string) ([]string, error) {
	for attempt := 0; attempt < 40; attempt++ {
		q := url.Values{
			"uc_param_str": {""},
			"task_id":      {taskID},
			"retry_index":  {strconv.Itoa(attempt)},
			"__dt":         {strconv.Itoa(int((1 + rand.Float64()*4) * 60 * 1000))},
			"__t":          {strconv.FormatInt(time.Now().UnixMilli(), 10)},
		}
		var data struct {
			Status int `json:"status"`
			SaveAs struct {
				SaveAsTopFIDs []string `json:"save_as_top_fids"`
			} `json:"save_as"`
		}
		if _, err := c.apiRequest(ctx, http.MethodGet, pathTask, q, nil, &data); err != nil {
			return nil, err
		}
		if data.Status == 2 {
			return data.SaveAs.SaveAsTopFIDs, nil
		}
		if data.Status == 3 {
			return nil, domain.Errorf(domain.CodeDriverError, "夸克转存任务失败")
		}
		delay := 350 * time.Millisecond
		switch attempt {
		case 0:
			delay = 120 * time.Millisecond
		case 1:
			delay = 150 * time.Millisecond
		case 2:
			delay = 200 * time.Millisecond
		case 3:
			delay = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, domain.Errorf(domain.CodeDriverError, "夸克转存任务超时")
}
