package quark

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"mooncast/internal/domain"
)

type fileEntry struct {
	FID       string      `json:"fid"`
	FileName  string      `json:"file_name"`
	Size      int64       `json:"size"`
	Dir       bool        `json:"dir"`
	File      bool        `json:"file"`
	FileType  int         `json:"file_type"`
	Status    int         `json:"status"`
	PdirFID   string      `json:"pdir_fid"`
	RecordID  string      `json:"record_id"`
	CreatedAt json.Number `json:"created_at"`
	UpdatedAt json.Number `json:"updated_at"`
}

func (e fileEntry) isDir() bool { return e.Dir || e.FileType == 0 }

func (e fileEntry) toFileItem() domain.FileItem {
	return domain.FileItem{
		ID:       e.FID,
		ParentID: e.PdirFID,
		Name:     e.FileName,
		Size:     e.Size,
		IsDir:    e.isDir(),
		ModTime:  parseEpochMillis(e.UpdatedAt),
		IDKind:   domain.IDStable,
	}
}

func parseEpochMillis(n json.Number) time.Time {
	v, err := n.Int64()
	if err != nil || v <= 0 {
		return time.Time{}
	}
	if v > 1e12 {
		return time.UnixMilli(v)
	}
	return time.Unix(v, 0)
}

type listData struct {
	List []fileEntry `json:"list"`
}

type downloadEntry struct {
	FID         string `json:"fid"`
	FileName    string `json:"file_name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"download_url"`
}

func (c *Client) ListFiles(ctx context.Context, parentID string) ([]domain.FileItem, error) {
	parent := strings.TrimSpace(parentID)
	if parent == "" || parent == "/" || parent == "root" {
		parent = "0"
	}
	var items []domain.FileItem
	seen := make(map[string]struct{})
	for page := 1; ; page++ {
		params := url.Values{
			"pdir_fid":             {parent},
			"_page":                {strconv.Itoa(page)},
			"_size":                {strconv.Itoa(listPageSize)},
			"_fetch_total":         {"1"},
			"fetch_all_file":       {"1"},
			"fetch_risk_file_name": {"1"},
		}
		var data listData
		env, err := c.apiRequest(ctx, http.MethodGet, pathList, params, nil, &data)
		if err != nil {
			return nil, err
		}
		if len(data.List) == 0 {
			break
		}
		added := 0
		for _, e := range data.List {
			if e.FID != "" {
				if _, ok := seen[e.FID]; ok {
					continue
				}
				seen[e.FID] = struct{}{}
			}
			items = append(items, e.toFileItem())
			added++
		}
		var meta struct {
			Total int `json:"_total"`
		}
		if env != nil && len(env.Metadata) > 0 {
			_ = json.Unmarshal(env.Metadata, &meta)
		}
		if len(data.List) == 0 || added == 0 || (meta.Total > 0 && len(items) >= meta.Total) || (meta.Total == 0 && len(data.List) < listPageSize) {
			break
		}
	}
	return items, nil
}

func (c *Client) GetFileInfo(ctx context.Context, fileID string) (*domain.FileItem, error) {
	id := strings.TrimSpace(fileID)
	if id == "" || id == "0" || id == "/" || id == "root" {
		return &domain.FileItem{ID: "0", Name: "根目录", IsDir: true, IDKind: domain.IDStable}, nil
	}
	params := url.Values{"fid": {id}}
	var entry fileEntry
	if _, err := c.apiRequest(ctx, http.MethodGet, pathInfo, params, nil, &entry); err != nil {
		return nil, err
	}
	if strings.TrimSpace(entry.FID) == "" {
		return nil, domain.Errorf(domain.CodeNotFound, "夸克文件不存在")
	}
	item := entry.toFileItem()
	return &item, nil
}

func (c *Client) ResolveDownload(ctx context.Context, fileID string, ua string) (*domain.DownloadInfo, error) {
	id := strings.TrimSpace(fileID)
	if id == "" {
		return nil, domain.Errorf(domain.CodeValidation, "file_id 不能为空")
	}
	entry, err := c.requestDownloadOnce(ctx, id)
	if err != nil && c.consumeCookieChanged() {
		entry, err = c.requestDownloadOnce(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	headers := http.Header{}
	headers.Set("Cookie", c.CurrentCookie())
	headers.Set("Referer", referer+"/")
	headers.Set("User-Agent", resolveDownloadUA(ua))
	return &domain.DownloadInfo{
		URL:        entry.DownloadURL,
		Headers:    headers,
		Mode:       domain.DownloadProxy,
		Expiration: downloadURLTTLSeconds * time.Second,
		Size:       entry.Size,
		FileName:   entry.FileName,
	}, nil
}

func (c *Client) requestDownloadOnce(ctx context.Context, fileID string) (*downloadEntry, error) {
	return c.requestDownloadOnceTo(ctx, baseURL, fileID)
}

func (c *Client) requestDownloadOnceTo(ctx context.Context, apiBase, fileID string) (*downloadEntry, error) {
	body := map[string]any{"fids": []string{fileID}}
	var entries []downloadEntry
	if _, err := c.apiRequestTo(ctx, apiBase, http.MethodPost, pathDownload, nil, body, &entries); err != nil {
		return nil, err
	}
	if len(entries) == 0 || strings.TrimSpace(entries[0].DownloadURL) == "" {
		return nil, domain.Errorf(domain.CodeDriverError, "夸克未返回下载链接")
	}
	return &entries[0], nil
}

// ResolvePCDownload 走 drive-pc.quark.cn 签发 dl-pc-zb 高速直链（仅返回 URL+头，不转发字节）。
func (c *Client) ResolvePCDownload(ctx context.Context, fileID string) (*domain.DownloadInfo, error) {
	id := strings.TrimSpace(fileID)
	if id == "" {
		return nil, domain.Errorf(domain.CodeValidation, "file_id 不能为空")
	}
	entry, err := c.requestDownloadOnceTo(ctx, profileMemberURL, id)
	if err != nil && c.consumeCookieChanged() {
		entry, err = c.requestDownloadOnceTo(ctx, profileMemberURL, id)
	}
	if err != nil {
		return nil, err
	}
	headers := http.Header{}
	headers.Set("Cookie", c.CurrentCookie())
	headers.Set("Referer", referer+"/")
	headers.Set("User-Agent", clientUA)
	return &domain.DownloadInfo{
		URL:        entry.DownloadURL,
		Headers:    headers,
		Mode:       domain.DownloadProxy,
		Expiration: downloadURLTTLSeconds * time.Second,
		Size:       entry.Size,
		FileName:   entry.FileName,
	}, nil
}

func resolveDownloadUA(ua string) string {
	lower := strings.ToLower(strings.TrimSpace(ua))
	if strings.Contains(lower, "quark-cloud-drive") || strings.Contains(lower, "uc-cloud-drive") {
		return ua
	}
	return clientUA
}

func normalizeIDs(fileIDs []string) []string {
	out := make([]string, 0, len(fileIDs))
	for _, id := range fileIDs {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func (c *Client) trashFiles(ctx context.Context, ids []string) error {
	body := map[string]any{"filelist": ids, "action_type": 1}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := c.apiRequest(ctx, http.MethodPost, pathTrash, nil, body, nil); err == nil {
			c.converge(ctx)
			return nil
		} else {
			lastErr = err
			if IsRateLimitOrBanError(err) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(500+attempt*500) * time.Millisecond):
		}
	}
	return lastErr
}

// PermanentDelete 移入回收站并彻底清理回收站对应记录（照搬 LitePan permanentDelete）。
func (c *Client) PermanentDelete(ctx context.Context, fileIDs []string) error {
	ids := normalizeIDs(fileIDs)
	if len(ids) == 0 {
		return nil
	}
	if len(ids) > 1 {
		for _, id := range ids {
			if err := c.PermanentDelete(ctx, []string{id}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := c.trashFiles(ctx, ids); err != nil {
		return err
	}
	recordIDs, err := c.collectRecycleRecordIDs(ctx, ids)
	if err != nil {
		return err
	}
	if len(recordIDs) == 0 {
		return nil
	}
	body := map[string]any{"record_list": recordIDs, "select_mode": 2}
	var delErr error
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := c.apiRequest(ctx, http.MethodPost, pathRecycleDel, nil, body, nil); err == nil {
			delErr = nil
			break
		} else {
			delErr = err
			if IsRateLimitOrBanError(err) {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(500+attempt*500) * time.Millisecond):
		}
	}
	if delErr != nil {
		return delErr
	}
	c.converge(ctx)
	return nil
}

func (c *Client) collectRecycleRecordIDs(ctx context.Context, fileIDs []string) ([]string, error) {
	targets := map[string]struct{}{}
	for _, id := range fileIDs {
		targets[id] = struct{}{}
	}
	for attempt := 0; attempt < 3; attempt++ {
		matched := map[string]string{}
		fetched := 0
		for page := 1; ; page++ {
			params := url.Values{
				"_page":        {strconv.Itoa(page)},
				"_size":        {strconv.Itoa(listPageSize)},
				"_fetch_total": {"1"},
			}
			var data listData
			env, err := c.apiRequest(ctx, http.MethodGet, pathRecycleList, params, nil, &data)
			if err != nil {
				return nil, err
			}
			if len(data.List) == 0 {
				break
			}
			fetched += len(data.List)
			for _, e := range data.List {
				if _, ok := targets[e.FID]; ok && e.RecordID != "" {
					matched[e.FID] = e.RecordID
				}
			}
			var meta struct {
				Total int `json:"_total"`
			}
			if env != nil && len(env.Metadata) > 0 {
				_ = json.Unmarshal(env.Metadata, &meta)
			}
			if len(matched) >= len(targets) || (meta.Total > 0 && fetched >= meta.Total) || (meta.Total == 0 && len(data.List) < listPageSize) {
				break
			}
		}
		if len(matched) >= len(targets) || (len(matched) > 0 && attempt == 2) {
			out := make([]string, 0, len(matched))
			for _, v := range matched {
				out = append(out, v)
			}
			return out, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(600+attempt*400) * time.Millisecond):
		}
	}
	return nil, nil
}

func (c *Client) MoveFiles(ctx context.Context, fileIDs []string, targetParentID, sourceParentID string) error {
	ids := normalizeIDs(fileIDs)
	if len(ids) == 0 {
		return nil
	}
	body := map[string]any{
		"action_type":  1,
		"exclude_fids": []string{},
		"filelist":     ids,
		"to_pdir_fid":  targetParentID,
	}
	if _, err := c.apiRequest(ctx, http.MethodPost, pathMove, nil, body, nil); err != nil {
		return err
	}
	c.converge(ctx)
	return c.awaitMoveConsistency(ctx, ids, sourceParentID, targetParentID)
}

func (c *Client) awaitMoveConsistency(ctx context.Context, fileIDs []string, sourceParentID, targetParentID string) error {
	if sourceParentID == "" {
		return nil
	}
	want := make(map[string]struct{}, len(fileIDs))
	for _, id := range fileIDs {
		want[id] = struct{}{}
	}
	for attempt := 0; attempt < 12; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		left, err := c.countFilesInParent(ctx, sourceParentID, want)
		if err != nil {
			return err
		}
		if left == 0 {
			if inTarget, err := c.countFilesInParent(ctx, targetParentID, want); err == nil && inTarget > 0 {
				return nil
			}
			if attempt >= 4 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}

func (c *Client) countFilesInParent(ctx context.Context, parentID string, want map[string]struct{}) (int, error) {
	items, err := c.ListFiles(ctx, parentID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, it := range items {
		if _, ok := want[it.ID]; ok {
			n++
		}
	}
	return n, nil
}

func (c *Client) RenameFile(ctx context.Context, fileID, newName string) error {
	id := strings.TrimSpace(fileID)
	name := strings.TrimSpace(newName)
	if id == "" || name == "" {
		return domain.Errorf(domain.CodeValidation, "file_id 或新名称不能为空")
	}
	q := url.Values{"uc_param_str": {""}}
	body := map[string]any{"fid": id, "file_name": name}
	if _, err := c.apiRequest(ctx, http.MethodPost, pathRename, q, body, nil); err != nil {
		return err
	}
	c.converge(ctx)
	return nil
}

func (c *Client) CreateFolder(ctx context.Context, parentID, name string) (*domain.FileItem, error) {
	folderName := strings.TrimSpace(name)
	if folderName == "" {
		return nil, domain.Errorf(domain.CodeValidation, "文件夹名称不能为空")
	}
	if parentID == "" {
		parentID = "0"
	}
	body := map[string]any{
		"pdir_fid":      parentID,
		"file_name":     folderName,
		"dir_init_lock": false,
		"dir_path":      "",
	}
	var data struct {
		FID string `json:"fid"`
	}
	if _, err := c.apiRequest(ctx, http.MethodPost, pathCreate, nil, body, &data); err != nil {
		return nil, err
	}
	return &domain.FileItem{
		ID:       strings.TrimSpace(data.FID),
		ParentID: parentID,
		Name:     folderName,
		IsDir:    true,
		IDKind:   domain.IDStable,
	}, nil
}

// InvalidateDirCache 清理指定网盘路径的目录缓存。
func (c *Client) InvalidateDirCache(dirPath string) {
	clean := "/" + strings.Trim(strings.TrimSpace(dirPath), "/")
	c.mu.Lock()
	delete(c.dirCache, clean)
	c.mu.Unlock()
}

// EnsureDirPath 确保指定网盘路径存在并返回最终文件夹 fid。
func (c *Client) EnsureDirPath(ctx context.Context, dirPath string) (string, error) {
	clean := "/" + strings.Trim(strings.TrimSpace(dirPath), "/")
	if clean == "/" {
		return "0", nil
	}
	c.mu.RLock()
	if cached, ok := c.dirCache[clean]; ok && cached != "" {
		c.mu.RUnlock()
		return cached, nil
	}
	c.mu.RUnlock()

	segs := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	curID := "0"
	builtPath := ""
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		builtPath += "/" + seg
		c.mu.RLock()
		cached := c.dirCache[builtPath]
		c.mu.RUnlock()
		if cached != "" {
			curID = cached
			continue
		}
		items, err := c.ListFiles(ctx, curID)
		if err != nil {
			return "", err
		}
		foundID := ""
		for _, it := range items {
			if it.IsDir && it.Name == seg {
				foundID = it.ID
				break
			}
		}
		if foundID == "" {
			created, err := c.CreateFolder(ctx, curID, seg)
			if err != nil {
				return "", err
			}
			foundID = created.ID
		}
		c.mu.Lock()
		c.dirCache[builtPath] = foundID
		c.mu.Unlock()
		curID = foundID
	}
	return curID, nil
}

// EnsureSubDirPath 在指定根目录 FID 下逐级查找或创建相对子目录，返回最终子目录 FID。
func (c *Client) EnsureSubDirPath(ctx context.Context, rootDirFID, relDir string, cache map[string]string) (string, error) {
	curID := strings.TrimSpace(rootDirFID)
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(relDir), "\\", "/"), "/")
	if clean == "" || curID == "" {
		return curID, nil
	}
	rawSegs := strings.Split(clean, "/")
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		s = strings.TrimSpace(s)
		if s == "" || s == "." || s == ".." {
			continue
		}
		segs = append(segs, s)
	}
	if len(segs) == 0 {
		return curID, nil
	}
	builtRel := ""
	for _, seg := range segs {
		parentRel := builtRel
		builtRel = path.Join(parentRel, seg)
		if cache != nil {
			if cachedID := strings.TrimSpace(cache[builtRel]); cachedID != "" {
				curID = cachedID
				continue
			}
			if cache["__listed__:"+curID] == "1" {
				created, err := c.CreateFolder(ctx, curID, seg)
				if err != nil {
					return "", err
				}
				foundID := created.ID
				if foundID != "" {
					cache[builtRel] = foundID
					cache["__listed__:"+foundID] = "1"
				}
				curID = foundID
				continue
			}
		}
		items, err := c.ListFiles(ctx, curID)
		if err != nil {
			return "", err
		}
		if cache != nil {
			cache["__listed__:"+curID] = "1"
		}
		foundID := ""
		for _, it := range items {
			if !it.IsDir {
				continue
			}
			if cache != nil {
				cache[path.Join(parentRel, it.Name)] = it.ID
			}
			if it.Name == seg && foundID == "" {
				foundID = it.ID
			}
		}
		if foundID == "" {
			created, err := c.CreateFolder(ctx, curID, seg)
			if err != nil {
				return "", err
			}
			foundID = created.ID
			if cache != nil && foundID != "" {
				cache[builtRel] = foundID
				cache["__listed__:"+foundID] = "1"
			}
		}
		curID = foundID
	}
	return curID, nil
}
