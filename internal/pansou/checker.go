package pansou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"mooncast/internal/httpx"
)

type CheckState string

const (
	checkStateOK        CheckState = "ok"
	checkStateBad       CheckState = "bad"
	checkStateLocked    CheckState = "locked"
	checkStateUncertain CheckState = "uncertain"

	checkOKTTL     = 15 * time.Minute
	checkBadTTL    = 60 * time.Minute
	checkLockedTTL = 30 * time.Minute
	checkMaxCache  = 5000

	quarkCheckUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36"
)

type cachedCheckResult struct {
	state     CheckState
	reason    string
	shareSize int64
	itemCap   int
	expiresAt time.Time
}

// QuarkLinkChecker 并发检测夸克分享链接有效性并带内存 TTL 缓存（直连无代理）。
type QuarkLinkChecker struct {
	http *http.Client
	log  *slog.Logger

	mu             sync.RWMutex
	cache          map[string]cachedCheckResult
	rateLimitUntil time.Time
	rateLimitHits  int
}

func NewQuarkLinkChecker(log *slog.Logger) *QuarkLinkChecker {
	return &QuarkLinkChecker{
		http:  httpx.NewClient(httpx.ClientOptions{Timeout: 4 * time.Second}),
		log:   log,
		cache: make(map[string]cachedCheckResult, 512),
	}
}

func cacheKey(pwdID, password string) string {
	return strings.TrimSpace(pwdID) + "|" + strings.TrimSpace(password)
}

func (c *QuarkLinkChecker) isRateLimited(now time.Time) bool {
	c.mu.RLock()
	until := c.rateLimitUntil
	c.mu.RUnlock()
	return now.Before(until)
}

func (c *QuarkLinkChecker) recordRateLimitHit(d time.Duration) {
	c.mu.Lock()
	c.rateLimitHits++
	if c.rateLimitHits >= 2 {
		until := time.Now().Add(d)
		if until.After(c.rateLimitUntil) {
			c.rateLimitUntil = until
		}
		c.rateLimitHits = 0
	}
	c.mu.Unlock()
}

func (c *QuarkLinkChecker) resetRateLimitHits() {
	c.mu.Lock()
	c.rateLimitHits = 0
	c.mu.Unlock()
}

func isRateLimitResponse(statusCode int, msg string) bool {
	if statusCode == http.StatusTooManyRequests {
		return true
	}
	return containsAnyFold(msg, "频繁", "too many requests", "限流", "rate limit")
}

func (c *QuarkLinkChecker) getCached(pwdID, password string) (CheckState, string, int64, int, bool) {
	now := time.Now()
	c.mu.RLock()
	entry, ok := c.cache[cacheKey(pwdID, password)]
	c.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		return "", "", 0, 0, false
	}
	return entry.state, entry.reason, entry.shareSize, entry.itemCap, true
}

func (c *QuarkLinkChecker) setCached(pwdID, password string, state CheckState, reason string) {
	c.setCachedWithMeta(pwdID, password, state, reason, 0, 0)
}

func (c *QuarkLinkChecker) setCachedWithSize(pwdID, password string, state CheckState, reason string, shareSize int64) {
	c.setCachedWithMeta(pwdID, password, state, reason, shareSize, 0)
}

func (c *QuarkLinkChecker) setCachedWithMeta(pwdID, password string, state CheckState, reason string, shareSize int64, itemCap int) {
	var ttl time.Duration
	switch state {
	case checkStateOK:
		ttl = checkOKTTL
	case checkStateBad:
		ttl = checkBadTTL
	case checkStateLocked:
		ttl = checkLockedTTL
	default:
		return
	}
	now := time.Now()
	c.mu.Lock()
	if len(c.cache) >= checkMaxCache {
		for k, v := range c.cache {
			if now.After(v.expiresAt) {
				delete(c.cache, k)
			}
		}
		if len(c.cache) >= checkMaxCache {
			c.cache = make(map[string]cachedCheckResult, 512)
		}
	}
	c.cache[cacheKey(pwdID, password)] = cachedCheckResult{
		state:     state,
		reason:    reason,
		shareSize: shareSize,
		itemCap:   itemCap,
		expiresAt: now.Add(ttl),
	}
	c.mu.Unlock()
}

// CacheCount 返回当前未过期的验活缓存条目数。
func (c *QuarkLinkChecker) CacheCount() int {
	if c == nil {
		return 0
	}
	now := time.Now()
	c.mu.RLock()
	defer c.mu.RUnlock()
	count := 0
	for _, v := range c.cache {
		if !now.After(v.expiresAt) {
			count++
		}
	}
	return count
}

// ClearCache 清空验活结果缓存并重置限流冷却状态，返回清除条目数。
func (c *QuarkLinkChecker) ClearCache() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cleared := len(c.cache)
	c.cache = make(map[string]cachedCheckResult, 512)
	c.rateLimitHits = 0
	c.rateLimitUntil = time.Time{}
	return cleared
}

// MarkInvalid 立即将已证实失效的分享链接记入 bad 缓存，后续搜索自动过滤。
func (c *QuarkLinkChecker) MarkInvalid(rawURL, password, reason string) {
	if c == nil {
		return
	}
	pwdID := canonicalQuarkKey(rawURL)
	if pwdID == "" || pwdID == rawURL {
		return
	}
	if reason == "" {
		reason = "分享链接已失效"
	}
	c.setCached(pwdID, password, checkStateBad, reason)
	if strings.TrimSpace(password) != "" {
		c.setCached(pwdID, "", checkStateBad, reason)
	}
}

func isBadQuarkCode(code, status int) bool {
	if status == http.StatusNotFound {
		return true
	}
	switch code {
	case 41004, 41010, 41011, 41012:
		return true
	default:
		return false
	}
}

func containsAnyFold(text string, subs ...string) bool {
	low := strings.ToLower(text)
	for _, s := range subs {
		if strings.Contains(low, strings.ToLower(s)) {
			return true
		}
	}
	return false
}

// CheckOne 检测单条夸克分享链接状态：token 校验 + detail 文件列表复核。
func (c *QuarkLinkChecker) CheckOne(ctx context.Context, rawURL, password string) (CheckState, string) {
	st, reason, _, _ := c.CheckOneWithMeta(ctx, rawURL, password)
	return st, reason
}

// CheckOneWithMeta 检测单条夸克分享链接状态并返回总分享体积（字节）与真实文件数上限。
func (c *QuarkLinkChecker) CheckOneWithMeta(ctx context.Context, rawURL, password string) (state CheckState, reason string, shareSize int64, itemCap int) {
	pwdID := canonicalQuarkKey(rawURL)
	if pwdID == "" || pwdID == rawURL {
		return checkStateBad, "无效夸克分享链接", 0, 0
	}
	if state, reason, shareSize, itemCap, hit := c.getCached(pwdID, password); hit {
		return state, reason, shareSize, itemCap
	}
	if c.isRateLimited(time.Now()) {
		return checkStateUncertain, "触发限流冷却，暂缓验活", 0, 0
	}

	reqBody, _ := json.Marshal(map[string]any{
		"pwd_id":                            pwdID,
		"passcode":                          strings.TrimSpace(password),
		"support_visit_limit_private_share": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://drive-h.quark.cn/1/clouddrive/share/sharepage/token", bytes.NewReader(reqBody))
	if err != nil {
		return checkStateUncertain, "构造请求失败", 0, 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Origin", "https://pan.quark.cn")
	req.Header.Set("Referer", "https://pan.quark.cn/")
	req.Header.Set("User-Agent", quarkCheckUA)

	resp, err := c.http.Do(req)
	if err != nil {
		return checkStateUncertain, "请求超时或网络波动", 0, 0
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()

	var tokenResp struct {
		Status  int    `json:"status"`
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Stoken string `json:"stoken"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &tokenResp)

	if isBadQuarkCode(tokenResp.Code, resp.StatusCode) || isBadQuarkCode(tokenResp.Code, tokenResp.Status) {
		c.resetRateLimitHits()
		reason := strings.TrimSpace(tokenResp.Message)
		if reason == "" {
			reason = "链接已失效或被取消"
		}
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}

	if isRateLimitResponse(resp.StatusCode, tokenResp.Message) || (tokenResp.Message == "" && isRateLimitResponse(resp.StatusCode, string(body))) {
		c.recordRateLimitHit(15 * time.Second)
		return checkStateUncertain, "触发限流冷却，暂缓验活", 0, 0
	}
	c.resetRateLimitHits()

	if resp.StatusCode == http.StatusForbidden {
		reason := strings.TrimSpace(tokenResp.Message)
		if reason == "" {
			reason = "分享链接违规或无权访问"
		}
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}

	switch tokenResp.Code {
	case 0:
	case 41008:
		c.setCached(pwdID, password, checkStateLocked, "需要提取码")
		return checkStateLocked, "需要提取码", 0, 0
	default:
		if containsAnyFold(tokenResp.Message, "不存在", "失效", "违规", "过期", "取消") {
			c.setCached(pwdID, password, checkStateBad, tokenResp.Message)
			return checkStateBad, tokenResp.Message, 0, 0
		}
		if containsAnyFold(tokenResp.Message, "提取码", "密码") {
			c.setCached(pwdID, password, checkStateLocked, tokenResp.Message)
			return checkStateLocked, tokenResp.Message, 0, 0
		}
		return checkStateUncertain, tokenResp.Message, 0, 0
	}

	if tokenResp.Status != 0 && tokenResp.Status != http.StatusOK {
		reason := strings.TrimSpace(tokenResp.Message)
		if reason == "" {
			reason = "分享链接失效或不存在"
		}
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}
	if strings.TrimSpace(tokenResp.Data.Stoken) == "" {
		return checkStateUncertain, "访问令牌缺失", 0, 0
	}

	detailURL := fmt.Sprintf(
		"https://drive-pc.quark.cn/1/clouddrive/share/sharepage/detail?pwd_id=%s&stoken=%s&ver=2&pr=ucpro&_page=1&_size=10&_fetch_share=1",
		url.QueryEscape(pwdID),
		url.QueryEscape(tokenResp.Data.Stoken),
	)
	dReq, err := http.NewRequestWithContext(ctx, http.MethodGet, detailURL, nil)
	if err != nil {
		return checkStateUncertain, "详情请求构造失败", 0, 0
	}
	dReq.Header.Set("Accept", "application/json, text/plain, */*")
	dReq.Header.Set("Origin", "https://pan.quark.cn")
	dReq.Header.Set("Referer", "https://pan.quark.cn/")
	dReq.Header.Set("Cache-Control", "no-cache")
	dReq.Header.Set("User-Agent", quarkCheckUA)

	dResp, err := c.http.Do(dReq)
	if err != nil {
		return checkStateUncertain, "详情请求超时", 0, 0
	}
	dBody, _ := io.ReadAll(io.LimitReader(dResp.Body, 2<<20))
	_ = dResp.Body.Close()

	var detailResp struct {
		Status  int    `json:"status"`
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			List []struct {
				FileName     string `json:"file_name"`
				Dir          bool   `json:"dir"`
				FileType     int    `json:"file_type"`
				Category     int    `json:"category"`
				Size         int64  `json:"size"`
				IncludeItems int    `json:"include_items"`
			} `json:"list"`
			Share struct {
				Status           int   `json:"status"`
				PartialViolation bool  `json:"partial_violation"`
				Size             int64 `json:"size"`
				FileNum          int   `json:"file_num"`
				FileOnlyNum      int   `json:"file_only_num"`
				AllFileNum       int   `json:"all_file_num"`
			} `json:"share"`
			IsExpire bool `json:"is_expire"`
		} `json:"data"`
	}
	unmarshalErr := json.Unmarshal(dBody, &detailResp)
	if isBadQuarkCode(detailResp.Code, dResp.StatusCode) || isBadQuarkCode(detailResp.Code, detailResp.Status) {
		c.resetRateLimitHits()
		reason := strings.TrimSpace(detailResp.Message)
		if reason == "" {
			reason = "链接已失效"
		}
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}
	if isRateLimitResponse(dResp.StatusCode, detailResp.Message) || (detailResp.Message == "" && isRateLimitResponse(dResp.StatusCode, string(dBody))) {
		c.recordRateLimitHit(15 * time.Second)
		return checkStateUncertain, "触发限流冷却，暂缓验活", 0, 0
	}
	c.resetRateLimitHits()
	if dResp.StatusCode == http.StatusForbidden {
		reason := strings.TrimSpace(detailResp.Message)
		if reason == "" {
			reason = "分享链接违规或无权访问"
		}
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}
	if unmarshalErr != nil {
		return checkStateUncertain, "详情响应解析失败", 0, 0
	}

	if detailResp.Code != 0 {
		msg := strings.TrimSpace(detailResp.Message)
		if msg == "" {
			msg = "无法确认链接状态"
		}
		if containsAnyFold(msg, "提取码", "密码", "passcode") {
			c.setCached(pwdID, password, checkStateLocked, msg)
			return checkStateLocked, msg, 0, 0
		}
		if containsAnyFold(msg, "不存在", "失效", "违规", "过期", "取消") {
			c.setCached(pwdID, password, checkStateBad, msg)
			return checkStateBad, msg, 0, 0
		}
		return checkStateUncertain, msg, 0, 0
	}

	share := detailResp.Data.Share
	if len(detailResp.Data.List) == 0 || detailResp.Data.IsExpire || (share.Status == 3 && share.PartialViolation) || (share.Status > 1 && share.Status != 3) {
		reason := "分享链接已失效或文件列表为空"
		if detailResp.Data.IsExpire {
			reason = "分享链接已过期"
		} else if share.PartialViolation {
			reason = "分享链接因违规已失效"
		}
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}

	hasDir := false
	hasVideo := false
	var listFileSizeSum int64
	for _, it := range detailResp.Data.List {
		isDir := it.Dir || it.FileType == 0
		if isDir {
			hasDir = true
		} else {
			if it.Size > 0 {
				listFileSizeSum += it.Size
			}
			if isCheckerVideoName(it.FileName) || it.Category == 1 {
				hasVideo = true
			}
		}
	}
	effectiveSize := share.Size
	if effectiveSize <= 0 && listFileSizeSum > 0 {
		effectiveSize = listFileSizeSum
	}
	// 1. 顶层全是普通非视频文件（无子目录、无视频）→ 明确不含视频，直接剔除
	// 2. 整份分享总大小 < 30MB 且顶层无视频文件（电子书合集/广告二维码/空文件夹等）→ 直接剔除
	const minVideoShareBytes = 30 * 1024 * 1024
	if (!hasDir && !hasVideo) || (!hasVideo && effectiveSize > 0 && effectiveSize < minVideoShareBytes) {
		reason := "分享内不含可播放视频文件"
		c.setCached(pwdID, password, checkStateBad, reason)
		return checkStateBad, reason, 0, 0
	}

	capItems := 0
	if !hasDir {
		capItems = share.FileNum
		if capItems <= 0 {
			capItems = len(detailResp.Data.List)
		}
	} else if len(detailResp.Data.List) == 1 {
		first := detailResp.Data.List[0]
		if share.AllFileNum > 0 && share.FileOnlyNum >= 0 {
			dirCount := share.AllFileNum - share.FileOnlyNum
			if dirCount <= 1 {
				// 整份分享仅含 1 个顶层目录、无子文件夹：IncludeItems 即为真实存活文件数（精准识破和谐后仅剩 1~5 集的虚标链）
				if first.IncludeItems > 0 {
					capItems = first.IncludeItems
				} else if share.FileOnlyNum > 0 {
					capItems = share.FileOnlyNum
				}
			} else if share.FileOnlyNum > 0 {
				// 含多个画质/季子目录（dirCount > 1）：绝不拿顶层子目录数误压集数，仅以整份分享纯文件总数 FileOnlyNum 作绝对上限
				capItems = share.FileOnlyNum
			}
		} else {
			// 兼容精简 mock JSON（未返回 all_file_num）
			if share.FileOnlyNum > 0 && first.IncludeItems == 0 {
				capItems = share.FileOnlyNum
			} else if first.IncludeItems >= 5 {
				capItems = first.IncludeItems
			}
		}
	}

	c.setCachedWithMeta(pwdID, password, checkStateOK, "链接有效", effectiveSize, capItems)
	return checkStateOK, "链接有效", effectiveSize, capItems
}

func isCheckerVideoName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, ext := range []string{
		".mp4", ".mkv", ".avi", ".ts", ".mov", ".wmv", ".flv",
		".webm", ".m2ts", ".rmvb", ".mpg", ".mpeg", ".m4v",
	} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

func checkerStatusRank(s string) int {
	switch s {
	case string(checkStateOK):
		return 2
	case string(checkStateLocked):
		return 1
	default:
		return 0
	}
}

func sortVerifiedSearchItems(items []SearchItem) {
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := checkerStatusRank(items[i].CheckStatus), checkerStatusRank(items[j].CheckStatus)
		if ri != rj {
			return ri > rj
		}
		return compareSearchItems(items[i], items[j])
	})
}

// VerifyBatch 从 startCursor 起分小窗口温和并发验活 pool，凑够 targetCount 条保留结果或超时/限流即停。
func (c *QuarkLinkChecker) VerifyBatch(ctx context.Context, pool []SearchItem, startCursor, targetCount, workers int, budget time.Duration) (batch []SearchItem, nextCursor int, verifiedCount int, invalidCount int) {
	if startCursor < 0 {
		startCursor = 0
	}
	if startCursor >= len(pool) {
		return []SearchItem{}, len(pool), 0, 0
	}
	if targetCount <= 0 {
		targetCount = 20
	}
	if workers <= 0 {
		workers = 8
	}
	if workers > 8 {
		workers = 8
	}
	if budget <= 0 {
		budget = 5 * time.Second
	}
	if c == nil {
		end := startCursor + targetCount
		if end > len(pool) {
			end = len(pool)
		}
		batch = make([]SearchItem, end-startCursor)
		copy(batch, pool[startCursor:end])
		return batch, end, 0, 0
	}

	batch = make([]SearchItem, 0, targetCount)
	cursor := startCursor
	checkCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	for cursor < len(pool) && len(batch) < targetCount {
		if checkCtx.Err() != nil {
			break
		}

		remaining := len(pool) - cursor
		winSize := targetCount + 6
		if winSize < 16 {
			winSize = 16
		}
		if winSize > remaining {
			winSize = remaining
		}

		states := make([]CheckState, winSize)
		sizes := make([]int64, winSize)
		itemCaps := make([]int, winSize)
		ran := make([]bool, winSize)
		pending := make([]int, 0, winSize)

		for i := 0; i < winSize; i++ {
			it := pool[cursor+i]
			pwdID := canonicalQuarkKey(it.URL)
			if st, _, _, _, hit := c.getCached(pwdID, it.Password); hit && st == checkStateBad {
				states[i] = checkStateBad
				ran[i] = true
				continue
			}
			states[i] = checkStateUncertain
			pending = append(pending, i)
		}

		if len(pending) > 0 {
			jobs := make(chan int, len(pending))
			for _, idx := range pending {
				jobs <- idx
			}
			close(jobs)

			workerNum := workers
			if workerNum > len(pending) {
				workerNum = len(pending)
			}
			var wg sync.WaitGroup
			wg.Add(workerNum)
			for w := 0; w < workerNum; w++ {
				go func() {
					defer wg.Done()
					for idx := range jobs {
						if checkCtx.Err() != nil {
							return
						}
						it := pool[cursor+idx]
						st, _, sz, capItems := c.CheckOneWithMeta(checkCtx, it.URL, it.Password)
						states[idx] = st
						sizes[idx] = sz
						itemCaps[idx] = capItems
						ran[idx] = true
					}
				}()
			}
			wg.Wait()
		}

		timedOutMidWindow := false
		for i := 0; i < winSize; i++ {
			if !ran[i] {
				timedOutMidWindow = true
				break
			}
			it := pool[cursor]
			cursor++

			switch states[i] {
			case checkStateBad:
				invalidCount++
				continue
			case checkStateOK:
				it.Verified = true
				it.CheckStatus = string(checkStateOK)
				verifiedCount++
			case checkStateLocked:
				it.Verified = false
				it.CheckStatus = string(checkStateLocked)
			default:
				it.Verified = false
				it.CheckStatus = string(checkStateUncertain)
			}
			if sizes[i] > 0 {
				it.ShareSize = sizes[i]
			}
			if itemCaps[i] > 0 {
				reconcileEpisodeCap(&it, itemCaps[i])
			}
			if it.ShareSize > 0 {
				applyShareSizeBoost(&it)
			}
			batch = append(batch, it)
			if len(batch) >= targetCount {
				break
			}
		}

		if timedOutMidWindow || checkCtx.Err() != nil || c.isRateLimited(time.Now()) {
			break
		}
	}

	sortVerifiedSearchItems(batch)
	batch = demoteCloneDuplicates(batch)
	return batch, cursor, verifiedCount, invalidCount
}

// FilterAndVerify 先排除已知 bad 缓存，再对最多 maxCheck 条候选结果并发验活并排序。
func (c *QuarkLinkChecker) FilterAndVerify(ctx context.Context, items []SearchItem, maxCheck, workers int, budget time.Duration) (filtered []SearchItem, verifiedCount, invalidCount int) {
	if c == nil || len(items) == 0 {
		return items, 0, 0
	}
	if maxCheck <= 0 {
		maxCheck = 120
	}
	if workers <= 0 {
		workers = 28
	}
	if budget <= 0 {
		budget = 7 * time.Second
	}

	// Pass 1: 过滤全量列表中命中 bad 缓存的结果
	candidates := make([]SearchItem, 0, len(items))
	for _, it := range items {
		pwdID := canonicalQuarkKey(it.URL)
		if st, _, _, _, hit := c.getCached(pwdID, it.Password); hit && st == checkStateBad {
			invalidCount++
			continue
		}
		candidates = append(candidates, it)
	}
	if len(candidates) == 0 {
		return candidates, 0, invalidCount
	}

	// Pass 2: 对前 maxCheck 条使用并发 worker pool 进行实时验活
	checkN := len(candidates)
	if checkN > maxCheck {
		checkN = maxCheck
	}

	states := make([]CheckState, checkN)
	sizes := make([]int64, checkN)
	itemCaps := make([]int, checkN)
	for i := 0; i < checkN; i++ {
		states[i] = checkStateUncertain
	}

	checkCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	jobs := make(chan int, checkN)
	for i := 0; i < checkN; i++ {
		jobs <- i
	}
	close(jobs)

	workerNum := workers
	if workerNum > checkN {
		workerNum = checkN
	}
	var wg sync.WaitGroup
	wg.Add(workerNum)
	for w := 0; w < workerNum; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if checkCtx.Err() != nil {
					return
				}
				it := candidates[idx]
				st, _, sz, capItems := c.CheckOneWithMeta(checkCtx, it.URL, it.Password)
				states[idx] = st
				sizes[idx] = sz
				itemCaps[idx] = capItems
			}
		}()
	}
	wg.Wait()

	kept := make([]SearchItem, 0, len(candidates))
	for i, it := range candidates {
		if i < checkN {
			switch states[i] {
			case checkStateBad:
				invalidCount++
				continue
			case checkStateOK:
				it.Verified = true
				it.CheckStatus = string(checkStateOK)
				verifiedCount++
			case checkStateLocked:
				it.Verified = false
				it.CheckStatus = string(checkStateLocked)
			default:
				it.Verified = false
				it.CheckStatus = string(checkStateUncertain)
			}
			if sizes[i] > 0 {
				it.ShareSize = sizes[i]
			}
			if itemCaps[i] > 0 {
				reconcileEpisodeCap(&it, itemCaps[i])
			}
			if it.ShareSize > 0 {
				applyShareSizeBoost(&it)
			}
		} else {
			it.Verified = false
			it.CheckStatus = "unchecked"
		}
		kept = append(kept, it)
	}

	sortVerifiedSearchItems(kept)
	kept = demoteCloneDuplicates(kept)

	return kept, verifiedCount, invalidCount
}
