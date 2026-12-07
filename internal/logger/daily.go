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
)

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

	mu    sync.Mutex
	cur   map[string]string
	files map[string]*os.File
	slog  *slog.Logger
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
	cutoff := time.Now().AddDate(0, 0, -retentionDays).Format("2006-01-02")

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
	m.trimLegacyStdoutLog()
	return removed, nil
}

func (m *Manager) trimLegacyStdoutLog() {
	legacy := filepath.Join(m.logsDir, "mooncast.log")
	st, err := os.Stat(legacy)
	if err != nil || st.Size() <= maxLegacyLogBytes {
		return
	}
	f, err := os.OpenFile(legacy, os.O_RDWR, 0o640)
	if err != nil {
		return
	}
	defer f.Close()
	offset := st.Size() - keepLegacyTailByte
	if offset < 0 {
		offset = 0
	}
	buf := make([]byte, st.Size()-offset)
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
		for _, ln := range lines {
			rec, ok := parsePlayerLogLine(ln)
			if ok {
				all = append(all, rec)
			}
		}
	}
	if cat == "all" || cat == "server" {
		lines, err := m.ReadTail(date, "server", 800)
		if err != nil {
			return nil, LogLevelCounts{}, err
		}
		for _, ln := range lines {
			rec, ok := parseServerLogLine(ln)
			if !ok {
				continue
			}
			if cat == "all" && rec.Title == "播放器诊断日志" {
				continue
			}
			all = append(all, rec)
		}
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
			Timestamp: time.Now().Format("2006-01-02 15:04:05"),
			Level:     "error",
			RawLevel:  "ERROR",
			Category:  "player",
			Module:    "播放诊断",
			Title:     ln,
		}, true
	}
	rawLvl := strings.ToUpper(strings.TrimSpace(e.Level))
	if rawLvl == "" {
		rawLvl = "ERROR"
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
		User:      e.User,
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
			Title:     ln,
		}, true
	}

	attrs := make(map[string]string, len(kvs))
	var extras []string
	for _, kv := range kvs {
		attrs[kv[0]] = kv[1]
		switch kv[0] {
		case "time", "level", "msg", "module", "user":
		default:
			extras = append(extras, kv[0]+"="+kv[1])
		}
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

	return LogRecord{
		Timestamp: ts,
		Level:     normalizeLogLevel(rawLvl),
		RawLevel:  rawLvl,
		Category:  "server",
		Module:    mod,
		User:      attrs["user"],
		Title:     msg,
		Detail:    strings.Join(extras, " | "),
	}, true
}

func inferModuleFromMsg(msg string) string {
	switch {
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
