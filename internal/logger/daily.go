package logger

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	reDateDir          = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	defaultRetention   = 14
	maxLegacyLogBytes  = int64(50 << 20)
	keepLegacyTailByte = int64(1 << 20)

	KnownModules = []string{
		"播放记录", "安全防护", "账号鉴权", "预览会话", "影库收藏", "共享房间",
		"播放诊断", "播放服务", "搜片验活", "剧集追更",
		"缓存管理", "夸克凭证", "豆瓣发现", "元数据刮削", "日志运维", "系统服务",
	}
)

type requestActorCtxKey struct{}

type RequestActor struct {
	User string
	IP   string
}

func WithRequestActor(ctx context.Context, user, ip string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	prev, _ := ctx.Value(requestActorCtxKey{}).(RequestActor)
	u := strings.TrimSpace(user)
	if u == "" {
		u = prev.User
	}
	addr := strings.TrimSpace(ip)
	if addr == "" {
		addr = prev.IP
	}
	return context.WithValue(ctx, requestActorCtxKey{}, RequestActor{User: u, IP: addr})
}

func RequestActorFromContext(ctx context.Context) (user, ip string) {
	if ctx == nil {
		return "", ""
	}
	a, _ := ctx.Value(requestActorCtxKey{}).(RequestActor)
	return a.User, a.IP
}

type PlayerLogEntry struct {
	Timestamp    string `json:"ts"`
	Level        string `json:"level"`
	Stage        string `json:"stage"`
	User         string `json:"user,omitempty"`
	IP           string `json:"ip,omitempty"`
	FileID       string `json:"file_id,omitempty"`
	FileName     string `json:"file_name,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
	Format       string `json:"format,omitempty"`
	StreamURL    string `json:"stream_url,omitempty"`
	ErrorCode    int    `json:"error_code,omitempty"`
	ErrorName    string `json:"error_name,omitempty"`
	ErrorMessage string `json:"error_message"`
	NetworkState int    `json:"network_state,omitempty"`
	ReadyState   int    `json:"ready_state,omitempty"`
	PageOrigin   string `json:"page_origin,omitempty"`
	UserAgent    string `json:"ua,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

type LogDaySummary struct {
	Date        string `json:"date"`
	ServerBytes int64  `json:"server_bytes"`
	PlayerBytes int64  `json:"player_bytes"`
	TotalBytes  int64  `json:"total_bytes"`
}

type LogRecord struct {
	Timestamp string `json:"ts"`
	Level     string `json:"level"`     // "action" | "warn" | "error"
	RawLevel  string `json:"raw_level"` // "INFO" | "WARN" | "ERROR"
	Category  string `json:"category"`  // "player" | "server"
	Module    string `json:"module"`
	User      string `json:"user,omitempty"`
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
}

type LogLevelCounts struct {
	All    int `json:"all"`
	Action int `json:"action"`
	Warn   int `json:"warn"`
	Error  int `json:"error"`
}

type LogQueryOptions struct {
	StartDate string
	EndDate   string
	Category  string
	Level     string
	Module    string
	User      string
	Keyword   string
	Offset    int
	Limit     int
}

type LogFacetItem struct {
	Name     string `json:"name"`
	Count    int    `json:"count"`
	IsSystem bool   `json:"is_system,omitempty"`
}

type LogFacets struct {
	Modules []LogFacetItem `json:"modules"`
	Users   []LogFacetItem `json:"users"`
}

type LogQueryResult struct {
	StartDate   string         `json:"start_date"`
	EndDate     string         `json:"end_date"`
	MatchedDays int            `json:"matched_days"`
	Total       int            `json:"total"`
	Offset      int            `json:"offset"`
	Limit       int            `json:"limit"`
	HasMore     bool           `json:"has_more"`
	Truncated   bool           `json:"truncated"`
	Counts      LogLevelCounts `json:"counts"`
	Facets      LogFacets      `json:"facets"`
	Records     []LogRecord    `json:"records"`
}

type dailyFileWriter struct {
	mgr      *Manager
	category string
}

func (w *dailyFileWriter) Write(p []byte) (int, error) {
	if err := w.mgr.writeCategoryLine(w.category, p); err != nil {
		return len(p), nil
	}
	return len(p), nil
}

type Manager struct {
	logsDir string

	mu               sync.Mutex
	cur              map[string]string
	files            map[string]*os.File
	extraConsoleLogs []string
	slog             *slog.Logger
}

// AddConsoleLogPath 注册额外需要按保留天数清理的控制台重定向日志路径（如 ../logs/mooncast.log）。
func (m *Manager) AddConsoleLogPath(path string) {
	if m == nil {
		return
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.extraConsoleLogs {
		if existing == clean {
			return
		}
	}
	m.extraConsoleLogs = append(m.extraConsoleLogs, clean)
}

func NewManager(logsDir string) (*Manager, *slog.Logger, error) {
	if err := os.MkdirAll(logsDir, 0o750); err != nil {
		return nil, nil, err
	}
	m := &Manager{
		logsDir: logsDir,
		cur:     make(map[string]string),
		files:   make(map[string]*os.File),
	}
	srvWriter := &dailyFileWriter{mgr: m, category: "server"}
	mw := io.MultiWriter(os.Stdout, srvWriter)
	sl := slog.New(slog.NewTextHandler(mw, &slog.HandlerOptions{Level: slog.LevelInfo}))
	m.slog = sl
	return m, sl, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, f := range m.files {
		_ = f.Close()
		delete(m.files, k)
	}
}

func (m *Manager) writeCategoryLine(category string, p []byte) error {
	today := time.Now().Format("2006-01-02")
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.cur[category] != today || m.files[category] == nil {
		if old := m.files[category]; old != nil {
			_ = old.Close()
			delete(m.files, category)
		}
		dayDir := filepath.Join(m.logsDir, today)
		if err := os.MkdirAll(dayDir, 0o750); err != nil {
			return err
		}
		fp := filepath.Join(dayDir, category+".log")
		f, err := os.OpenFile(fp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
		if err != nil {
			return err
		}
		m.cur[category] = today
		m.files[category] = f
	}
	_, err := m.files[category].Write(p)
	return err
}

func (m *Manager) LogAction(module, user, title, detail string) {
	if m == nil || m.slog == nil {
		return
	}
	args := []any{"module", module}
	if strings.TrimSpace(user) != "" {
		args = append(args, "user", strings.TrimSpace(user))
	}
	if strings.TrimSpace(detail) != "" {
		args = append(args, "detail", strings.TrimSpace(detail))
	}
	m.slog.Info(title, args...)
}

func (m *Manager) LogWarnAction(module, user, ip, title, detail string) {
	if m == nil || m.slog == nil {
		return
	}
	u := strings.TrimSpace(user)
	if u == "" {
		u = "guest"
	}
	args := []any{"module", module, "user", u}
	if addr := strings.TrimSpace(ip); addr != "" {
		args = append(args, "ip", addr)
	}
	if d := strings.TrimSpace(detail); d != "" {
		args = append(args, "detail", d)
	}
	m.slog.Warn(title, args...)
}

func (m *Manager) LogPlayerEvent(entry PlayerLogEntry) {
	if m == nil {
		return
	}
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().Format("2006-01-02 15:04:05")
	}
	if entry.Level == "" {
		entry.Level = "ERROR"
	}
	if entry.Stage == "" {
		entry.Stage = "player"
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	_ = m.writeCategoryLine("player", append(b, '\n'))
	if m.slog != nil {
		m.slog.Warn("播放器诊断日志",
			"module", "播放诊断",
			"user", entry.User,
			"ip", entry.IP,
			"stage", entry.Stage,
			"fid", entry.FileID,
			"file", entry.FileName,
			"res", entry.Resolution,
			"code", entry.ErrorCode,
			"err", entry.ErrorMessage,
		)
	}
}

func (m *Manager) StartRetentionSweeper(ctx context.Context, getRetentionDays func(context.Context) int) {
	runOnce := func() {
		days := defaultRetention
		if getRetentionDays != nil {
			if v := getRetentionDays(ctx); v > 0 {
				days = v
			}
		}
		removed, err := m.CleanupExpired(days)
		if err != nil && m.slog != nil {
			m.slog.Warn("定时清理过期日志失败", "err", err)
		} else if removed > 0 && m.slog != nil {
			m.slog.Info("已定时清理过期按天日志目录", "module", "日志运维", "removed_dirs", removed, "retention_days", days)
		}
	}

	runOnce()
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()
}

func (m *Manager) CleanupExpired(retentionDays int) (int, error) {
	if retentionDays < 1 {
		retentionDays = defaultRetention
	}
	if retentionDays > 365 {
		retentionDays = 365
	}
	// Inclusive of today: keeping N days means keeping [today-(N-1), today].
	cutoff := time.Now().AddDate(0, 0, -(retentionDays - 1)).Format("2006-01-02")

	entries, err := os.ReadDir(m.logsDir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !reDateDir.MatchString(name) {
			continue
		}
		if name < cutoff {
			if err := os.RemoveAll(filepath.Join(m.logsDir, name)); err == nil {
				removed++
			}
		}
	}
	m.trimConsoleLogsByCutoff(cutoff)
	return removed, nil
}

func extractConsoleLineDate(line string) string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "time=") && len(s) >= 15 {
		cand := s[5:15]
		if reDateDir.MatchString(cand) {
			return cand
		}
	}
	if len(s) >= 10 {
		if s[4] == '/' && s[7] == '/' {
			cand := strings.ReplaceAll(s[:10], "/", "-")
			if reDateDir.MatchString(cand) {
				return cand
			}
		} else if s[4] == '-' && s[7] == '-' {
			cand := s[:10]
			if reDateDir.MatchString(cand) {
				return cand
			}
		}
	}
	return ""
}

func (m *Manager) trimConsoleLogsByCutoff(cutoff string) {
	seen := map[string]struct{}{}
	var targets []string
	addTarget := func(p string) {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" || clean == "." {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		targets = append(targets, clean)
	}
	addTarget(filepath.Join(m.logsDir, "mooncast.log"))
	m.mu.Lock()
	extras := append([]string(nil), m.extraConsoleLogs...)
	m.mu.Unlock()
	for _, p := range extras {
		addTarget(p)
	}
	for _, p := range targets {
		trimConsoleLogFile(p, cutoff)
	}
}

func trimConsoleLogFile(path, cutoff string) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() == 0 {
		return
	}
	if st.Size() > maxLegacyLogBytes {
		trimConsoleLogTail(path, st.Size())
		st, err = os.Stat(path)
		if err != nil || st.Size() == 0 {
			return
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return
	}

	keepOffset := -1
	sawDate := false
	pos := 0
	for pos < len(data) {
		nl := strings.IndexByte(string(data[pos:]), '\n')
		var lineEnd int
		if nl < 0 {
			lineEnd = len(data)
		} else {
			lineEnd = pos + nl + 1
		}
		if d := extractConsoleLineDate(string(data[pos:lineEnd])); d != "" {
			sawDate = true
			if d >= cutoff {
				keepOffset = pos
				break
			}
		}
		pos = lineEnd
	}

	if !sawDate || keepOffset == 0 {
		return
	}

	var kept []byte
	if keepOffset > 0 {
		kept = data[keepOffset:]
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o640)
	if err != nil {
		return
	}
	defer f.Close()
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	if len(kept) > 0 {
		_, _ = f.Write(kept)
	}
}

func trimConsoleLogTail(path string, size int64) {
	f, err := os.OpenFile(path, os.O_RDWR, 0o640)
	if err != nil {
		return
	}
	defer f.Close()
	offset := size - keepLegacyTailByte
	if offset < 0 {
		offset = 0
	}
	buf := make([]byte, size-offset)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return
	}
	if idx := strings.IndexByte(string(buf), '\n'); idx >= 0 && idx+1 < len(buf) {
		buf = buf[idx+1:]
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = f.Write(buf)
}

func (m *Manager) ListDays() ([]LogDaySummary, error) {
	entries, err := os.ReadDir(m.logsDir)
	if err != nil {
		return nil, err
	}
	var out []LogDaySummary
	for _, ent := range entries {
		if !ent.IsDir() || !reDateDir.MatchString(ent.Name()) {
			continue
		}
		date := ent.Name()
		var sb, pb int64
		if st, err := os.Stat(filepath.Join(m.logsDir, date, "server.log")); err == nil {
			sb = st.Size()
		}
		if st, err := os.Stat(filepath.Join(m.logsDir, date, "player.log")); err == nil {
			pb = st.Size()
		}
		out = append(out, LogDaySummary{
			Date:        date,
			ServerBytes: sb,
			PlayerBytes: pb,
			TotalBytes:  sb + pb,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Date > out[j].Date
	})
	return out, nil
}

func (m *Manager) ReadTail(date, category string, maxLines int) ([]string, error) {
	if !reDateDir.MatchString(strings.TrimSpace(date)) {
		return nil, fmt.Errorf("无效日期格式")
	}
	cat := strings.TrimSpace(category)
	if cat != "server" && cat != "player" {
		return nil, fmt.Errorf("无效日志分类")
	}
	if maxLines <= 0 {
		maxLines = 200
	}
	if maxLines > 1000 {
		maxLines = 1000
	}
	fp := filepath.Join(m.logsDir, date, cat+".log")
	f, err := os.Open(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	defer f.Close()

	ring := make([]string, 0, maxLines)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if len(ring) == maxLines {
			copy(ring, ring[1:])
			ring[maxLines-1] = line
		} else {
			ring = append(ring, line)
		}
	}
	return ring, nil
}

func EmptyLogFacets() LogFacets {
	mods := make([]LogFacetItem, len(KnownModules))
	for i, name := range KnownModules {
		mods[i] = LogFacetItem{Name: name, Count: 0}
	}
	return LogFacets{
		Modules: mods,
		Users:   []LogFacetItem{},
	}
}

func (m *Manager) readTailCapped(date, category string, maxLines int, maxBytes int64) ([]string, bool, error) {
	d := strings.TrimSpace(date)
	if !reDateDir.MatchString(d) {
		return nil, false, fmt.Errorf("无效日期格式")
	}
	cat := strings.TrimSpace(category)
	if cat != "server" && cat != "player" {
		return nil, false, fmt.Errorf("无效日志分类")
	}
	if maxLines <= 0 {
		maxLines = 5000
	}
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}

	fp := filepath.Join(m.logsDir, d, cat+".log")
	f, err := os.Open(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, false, nil
		}
		return nil, false, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}

	truncated := false
	if st.Size() > maxBytes {
		truncated = true
		if _, err := f.Seek(st.Size()-maxBytes, io.SeekStart); err != nil {
			return nil, false, err
		}
	}

	maxTok := int(maxBytes) + 64*1024
	if maxTok < 4*1024*1024 {
		maxTok = 4 * 1024 * 1024
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), maxTok)

	if truncated {
		// Discard partial first line after seeking to byte offset.
		_ = sc.Scan()
		if err := sc.Err(); err != nil {
			return nil, truncated, err
		}
	}

	var ring []string
	head := 0
	full := false
	for sc.Scan() {
		line := sc.Text()
		if !full {
			ring = append(ring, line)
			if len(ring) == maxLines {
				full = true
			}
		} else {
			truncated = true
			ring[head] = line
			head = (head + 1) % maxLines
		}
	}
	if err := sc.Err(); err != nil {
		return nil, truncated, err
	}
	if !full || head == 0 {
		if ring == nil {
			ring = []string{}
		}
		return ring, truncated, nil
	}
	out := make([]string, len(ring))
	n := copy(out, ring[head:])
	copy(out[n:], ring[:head])
	return out, truncated, nil
}

func appendParsedRecords(dst []LogRecord, date, queryCat, sourceCat string, lines []string) []LogRecord {
	for i := len(lines) - 1; i >= 0; i-- {
		var rec LogRecord
		var ok bool
		if sourceCat == "player" {
			rec, ok = parsePlayerLogLine(lines[i])
		} else {
			rec, ok = parseServerLogLine(lines[i])
			if ok && queryCat == "all" && rec.Title == "播放器诊断日志" {
				continue
			}
		}
		if !ok {
			continue
		}
		if strings.TrimSpace(rec.Timestamp) == "" {
			rec.Timestamp = date + " 00:00:00"
		}
		if strings.TrimSpace(rec.User) == "" {
			rec.User = "system"
		}
		dst = append(dst, rec)
	}
	return dst
}

func matchUser(recUser, filterUser string) bool {
	if filterUser == "" {
		return true
	}
	u := strings.TrimSpace(recUser)
	if u == "" {
		u = "system"
	}
	if filterUser == "__real__" {
		return !strings.EqualFold(u, "system")
	}
	return strings.EqualFold(u, filterUser)
}

func matchModule(recMod, filterMod string) bool {
	if filterMod == "" {
		return true
	}
	return recMod == filterMod
}

func matchLevel(recLevel, filterLevel string) bool {
	if filterLevel == "" || filterLevel == "all" {
		return true
	}
	return recLevel == filterLevel
}

func buildModuleFacets(counts map[string]int) []LogFacetItem {
	knownOrder := make(map[string]int, len(KnownModules))
	merged := make(map[string]int, len(KnownModules)+len(counts))
	for i, name := range KnownModules {
		knownOrder[name] = i
		merged[name] = 0
	}
	for name, cnt := range counts {
		if strings.TrimSpace(name) == "" {
			name = "系统服务"
		}
		merged[name] += cnt
	}
	items := make([]LogFacetItem, 0, len(merged))
	for name, cnt := range merged {
		items = append(items, LogFacetItem{Name: name, Count: cnt})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if (a.Count > 0) != (b.Count > 0) {
			return a.Count > 0
		}
		if a.Count > 0 {
			if (a.Name == "播放记录") != (b.Name == "播放记录") {
				return a.Name == "播放记录"
			}
			if a.Count != b.Count {
				return a.Count > b.Count
			}
			return a.Name < b.Name
		}
		oa, okA := knownOrder[a.Name]
		ob, okB := knownOrder[b.Name]
		if okA && okB {
			return oa < ob
		}
		if okA != okB {
			return okA
		}
		return a.Name < b.Name
	})
	return items
}

func buildUserFacets(counts map[string]int) []LogFacetItem {
	items := make([]LogFacetItem, 0, len(counts))
	for name, cnt := range counts {
		isSys := strings.EqualFold(name, "system")
		items = append(items, LogFacetItem{
			Name:     name,
			Count:    cnt,
			IsSystem: isSys,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.IsSystem != b.IsSystem {
			return !a.IsSystem
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Name < b.Name
	})
	return items
}

func (m *Manager) ReadStructuredRange(opts LogQueryOptions) (*LogQueryResult, error) {
	startDate := strings.TrimSpace(opts.StartDate)
	endDate := strings.TrimSpace(opts.EndDate)
	if startDate != "" && !reDateDir.MatchString(startDate) {
		return nil, fmt.Errorf("无效日期格式")
	}
	if endDate != "" && !reDateDir.MatchString(endDate) {
		return nil, fmt.Errorf("无效日期格式")
	}
	if startDate != "" && endDate == "" {
		endDate = startDate
	} else if endDate != "" && startDate == "" {
		startDate = endDate
	}

	cat := strings.ToLower(strings.TrimSpace(opts.Category))
	if cat == "" {
		cat = "all"
	}
	if cat != "all" && cat != "player" && cat != "server" {
		return nil, fmt.Errorf("无效日志分类")
	}
	lvl := strings.ToLower(strings.TrimSpace(opts.Level))
	if lvl == "" {
		lvl = "all"
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	modFilter := strings.TrimSpace(opts.Module)
	userFilter := strings.TrimSpace(opts.User)
	kw := strings.ToLower(strings.TrimSpace(opts.Keyword))

	days, err := m.ListDays()
	if err != nil {
		return nil, err
	}
	if startDate == "" && endDate == "" {
		if len(days) == 0 {
			return &LogQueryResult{
				StartDate:   "",
				EndDate:     "",
				MatchedDays: 0,
				Total:       0,
				Offset:      offset,
				Limit:       limit,
				HasMore:     false,
				Truncated:   false,
				Counts:      LogLevelCounts{},
				Facets:      EmptyLogFacets(),
				Records:     []LogRecord{},
			}, nil
		}
		startDate = days[0].Date
		endDate = days[0].Date
	}
	if startDate > endDate {
		return nil, fmt.Errorf("开始日期不能晚于结束日期")
	}

	var matched []LogDaySummary
	for _, d := range days {
		if d.Date >= startDate && d.Date <= endDate {
			matched = append(matched, d)
		}
	}

	truncated := false
	const maxQueryDays = 60
	if len(matched) > maxQueryDays {
		matched = matched[:maxQueryDays]
		truncated = true
	}

	var all []LogRecord
	for _, d := range matched {
		if cat == "all" || cat == "player" {
			lines, fileTrunc, err := m.readTailCapped(d.Date, "player", 5000, 2<<20)
			if err != nil {
				return nil, err
			}
			if fileTrunc {
				truncated = true
			}
			all = appendParsedRecords(all, d.Date, cat, "player", lines)
		}
		if cat == "all" || cat == "server" {
			lines, fileTrunc, err := m.readTailCapped(d.Date, "server", 5000, 2<<20)
			if err != nil {
				return nil, err
			}
			if fileTrunc {
				truncated = true
			}
			all = appendParsedRecords(all, d.Date, cat, "server", lines)
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		return all[i].Timestamp > all[j].Timestamp
	})

	base := all
	if kw != "" {
		base = make([]LogRecord, 0, len(all))
		for _, r := range all {
			hay := strings.ToLower(r.Title + " " + r.Module + " " + r.User + " " + r.Detail)
			if strings.Contains(hay, kw) {
				base = append(base, r)
			}
		}
	}

	var counts LogLevelCounts
	modCounts := make(map[string]int, len(KnownModules))
	userCounts := make(map[string]int)
	filtered := make([]LogRecord, 0, len(base))

	for _, r := range base {
		mMatch := matchModule(r.Module, modFilter)
		uMatch := matchUser(r.User, userFilter)
		lMatch := matchLevel(r.Level, lvl)

		if mMatch && uMatch {
			counts.All++
			switch r.Level {
			case "action":
				counts.Action++
			case "warn":
				counts.Warn++
			case "error":
				counts.Error++
			}
		}
		if lMatch && uMatch {
			mod := r.Module
			if strings.TrimSpace(mod) == "" {
				mod = "系统服务"
			}
			modCounts[mod]++
		}
		if lMatch && mMatch {
			u := strings.TrimSpace(r.User)
			if u == "" || strings.EqualFold(u, "system") {
				u = "system"
			}
			userCounts[u]++
		}
		if lMatch && mMatch && uMatch {
			filtered = append(filtered, r)
		}
	}

	total := len(filtered)
	var page []LogRecord
	if offset >= total {
		page = []LogRecord{}
	} else {
		end := offset + limit
		if end > total {
			end = total
		}
		page = filtered[offset:end]
	}

	return &LogQueryResult{
		StartDate:   startDate,
		EndDate:     endDate,
		MatchedDays: len(matched),
		Total:       total,
		Offset:      offset,
		Limit:       limit,
		HasMore:     offset+len(page) < total,
		Truncated:   truncated,
		Counts:      counts,
		Facets: LogFacets{
			Modules: buildModuleFacets(modCounts),
			Users:   buildUserFacets(userCounts),
		},
		Records: page,
	}, nil
}

func (m *Manager) ReadStructured(date, category, levelFilter, keyword string, limit int) ([]LogRecord, LogLevelCounts, error) {
	if !reDateDir.MatchString(strings.TrimSpace(date)) {
		return nil, LogLevelCounts{}, fmt.Errorf("无效日期格式")
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" {
		cat = "all"
	}
	if cat != "all" && cat != "player" && cat != "server" {
		return nil, LogLevelCounts{}, fmt.Errorf("无效日志分类")
	}
	lvl := strings.ToLower(strings.TrimSpace(levelFilter))
	if lvl == "" {
		lvl = "all"
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	kw := strings.ToLower(strings.TrimSpace(keyword))

	var all []LogRecord
	if cat == "all" || cat == "player" {
		lines, err := m.ReadTail(date, "player", 600)
		if err != nil {
			return nil, LogLevelCounts{}, err
		}
		all = appendParsedRecords(all, date, cat, "player", lines)
	}
	if cat == "all" || cat == "server" {
		lines, err := m.ReadTail(date, "server", 800)
		if err != nil {
			return nil, LogLevelCounts{}, err
		}
		all = appendParsedRecords(all, date, cat, "server", lines)
	}

	sort.SliceStable(all, func(i, j int) bool {
		return all[i].Timestamp > all[j].Timestamp
	})

	var counts LogLevelCounts
	filtered := make([]LogRecord, 0, len(all))
	for _, r := range all {
		if kw != "" {
			hay := strings.ToLower(r.Title + " " + r.Module + " " + r.User + " " + r.Detail)
			if !strings.Contains(hay, kw) {
				continue
			}
		}
		counts.All++
		switch r.Level {
		case "action":
			counts.Action++
		case "warn":
			counts.Warn++
		case "error":
			counts.Error++
		}
		if lvl == "all" || r.Level == lvl {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered, counts, nil
}

func normalizeLogLevel(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "ERROR", "FATAL", "ERR":
		return "error"
	case "WARN", "WARNING":
		return "warn"
	default:
		return "action"
	}
}

func parsePlayerLogLine(ln string) (LogRecord, bool) {
	ln = strings.TrimSpace(ln)
	if ln == "" {
		return LogRecord{}, false
	}
	var e PlayerLogEntry
	if err := json.Unmarshal([]byte(ln), &e); err != nil {
		return LogRecord{
			Timestamp: "",
			Level:     "error",
			RawLevel:  "ERROR",
			Category:  "player",
			Module:    "播放诊断",
			User:      "system",
			Title:     ln,
		}, true
	}
	rawLvl := strings.ToUpper(strings.TrimSpace(e.Level))
	if rawLvl == "" {
		rawLvl = "ERROR"
	}
	user := strings.TrimSpace(e.User)
	if user == "" {
		user = "system"
	}
	title := e.ErrorMessage
	if e.FileName != "" {
		resLabel := ""
		if e.Resolution != "" {
			resLabel = " [" + strings.ToUpper(e.Resolution) + "]"
		}
		title = fmt.Sprintf("%s%s · %s", e.FileName, resLabel, e.ErrorMessage)
	}
	var parts []string
	if e.Stage != "" {
		parts = append(parts, "stage="+e.Stage)
	}
	if e.FileID != "" {
		parts = append(parts, "fid="+e.FileID)
	}
	if e.ErrorName != "" || e.ErrorCode != 0 {
		parts = append(parts, fmt.Sprintf("code=%s(%d)", e.ErrorName, e.ErrorCode))
	}
	if e.Format != "" {
		parts = append(parts, "format="+e.Format)
	}
	if e.StreamURL != "" {
		parts = append(parts, "url="+e.StreamURL)
	}
	if e.PageOrigin != "" {
		parts = append(parts, "origin="+e.PageOrigin)
	}
	if e.Detail != "" {
		parts = append(parts, "detail="+e.Detail)
	}
	if e.IP != "" {
		parts = append(parts, "ip="+e.IP)
	}
	if e.UserAgent != "" {
		parts = append(parts, "ua="+e.UserAgent)
	}

	return LogRecord{
		Timestamp: e.Timestamp,
		Level:     normalizeLogLevel(rawLvl),
		RawLevel:  rawLvl,
		Category:  "player",
		Module:    "播放诊断",
		User:      user,
		Title:     title,
		Detail:    strings.Join(parts, " | "),
	}, true
}

func parseServerLogLine(ln string) (LogRecord, bool) {
	ln = strings.TrimSpace(ln)
	if ln == "" {
		return LogRecord{}, false
	}
	kvs := parseSlogKeyValues(ln)
	if len(kvs) == 0 {
		return LogRecord{
			Timestamp: "",
			Level:     "action",
			RawLevel:  "INFO",
			Category:  "server",
			Module:    "系统服务",
			User:      "system",
			Title:     ln,
		}, true
	}

	attrs := make(map[string]string, len(kvs))
	var extras []string
	var ipVal string
	for _, kv := range kvs {
		attrs[kv[0]] = kv[1]
		switch kv[0] {
		case "time", "level", "msg", "module", "user":
		case "ip":
			ipVal = strings.TrimSpace(kv[1])
		default:
			extras = append(extras, kv[0]+"="+kv[1])
		}
	}
	if ipVal != "" {
		extras = append([]string{"ip=" + ipVal}, extras...)
	}

	ts := attrs["time"]
	if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		ts = parsed.Format("2006-01-02 15:04:05")
	}
	rawLvl := strings.ToUpper(attrs["level"])
	if rawLvl == "" {
		rawLvl = "INFO"
	}
	msg := attrs["msg"]
	if msg == "" {
		msg = ln
	}
	mod := attrs["module"]
	if mod == "" {
		mod = inferModuleFromMsg(msg)
	}
	user := strings.TrimSpace(attrs["user"])
	if user == "" {
		user = "system"
	}

	return LogRecord{
		Timestamp: ts,
		Level:     normalizeLogLevel(rawLvl),
		RawLevel:  rawLvl,
		Category:  "server",
		Module:    mod,
		User:      user,
		Title:     msg,
		Detail:    strings.Join(extras, " | "),
	}, true
}

func inferModuleFromMsg(msg string) string {
	switch {
	case strings.Contains(msg, "限流") || strings.Contains(msg, "封禁") || strings.Contains(msg, "高频") ||
		strings.Contains(msg, "越权") || strings.Contains(msg, "拦截") || strings.Contains(msg, "强制登录") ||
		strings.Contains(msg, "登录失败") || strings.Contains(msg, "压测"):
		return "安全防护"
	case strings.Contains(msg, "刮削"):
		return "元数据刮削"
	case strings.Contains(msg, "搜") || strings.Contains(msg, "PanSou"):
		return "搜片验活"
	case strings.Contains(msg, "预览"):
		return "预览会话"
	case strings.Contains(msg, "登录") || strings.Contains(msg, "注册") || strings.Contains(msg, "用户") || strings.Contains(msg, "密码"):
		return "账号鉴权"
	case strings.Contains(msg, "Cookie") || strings.Contains(msg, "TV") || strings.Contains(msg, "夸克"):
		return "夸克凭证"
	case strings.Contains(msg, "豆瓣"):
		return "豆瓣发现"
	case strings.Contains(msg, "追更"):
		return "剧集追更"
	case strings.Contains(msg, "日志"):
		return "日志运维"
	case strings.Contains(msg, "播放"):
		return "播放服务"
	default:
		return "系统服务"
	}
}

func parseSlogKeyValues(line string) [][2]string {
	var res [][2]string
	i := 0
	n := len(line)
	for i < n {
		for i < n && line[i] == ' ' {
			i++
		}
		if i >= n {
			break
		}
		eq := strings.IndexByte(line[i:], '=')
		if eq <= 0 {
			break
		}
		key := line[i : i+eq]
		i = i + eq + 1
		if i >= n {
			res = append(res, [2]string{key, ""})
			break
		}
		var val string
		if line[i] == '"' {
			i++
			var sb strings.Builder
			for i < n {
				if line[i] == '\\' && i+1 < n {
					next := line[i+1]
					switch next {
					case '"', '\\':
						sb.WriteByte(next)
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					default:
						sb.WriteByte(next)
					}
					i += 2
					continue
				}
				if line[i] == '"' {
					i++
					break
				}
				sb.WriteByte(line[i])
				i++
			}
			val = sb.String()
		} else {
			sp := strings.IndexByte(line[i:], ' ')
			if sp < 0 {
				val = line[i:]
				i = n
			} else {
				val = line[i : i+sp]
				i += sp + 1
			}
		}
		res = append(res, [2]string{key, val})
	}
	return res
}
