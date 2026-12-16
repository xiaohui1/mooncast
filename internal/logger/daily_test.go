package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDayLogFile(t *testing.T, logsDir, date, category, content string) {
	t.Helper()
	dir := filepath.Join(logsDir, date)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	fp := filepath.Join(dir, category+".log")
	if err := os.WriteFile(fp, []byte(content), 0o640); err != nil {
		t.Fatalf("write %s: %v", fp, err)
	}
}

func TestReadStructuredRange_CrossDayMergeAndPlainFallback(t *testing.T) {
	logsDir := t.TempDir()
	mgr, _, err := NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	// Day 1: older day with structured and plain-text lines
	writeDayLogFile(t, logsDir, "2026-12-10", "server", strings.Join([]string{
		`time=2026-12-10T10:00:00Z level=INFO msg="登录成功" module="账号鉴权" user="alice"`,
		`unstructured server fallback line`,
		`time=2026-12-10T12:00:00Z level=WARN msg="播放器诊断日志" module="播放诊断" user="alice"`,
	}, "\n")+"\n")
	writeDayLogFile(t, logsDir, "2026-12-10", "player", strings.Join([]string{
		`{"ts":"2026-12-10 11:00:00","level":"ERROR","stage":"play","user":"alice","error_message":"decode failed"}`,
		`plain player error line`,
	}, "\n")+"\n")

	// Day 2: newer day with plain-text line and structured line
	writeDayLogFile(t, logsDir, "2026-12-11", "server", strings.Join([]string{
		`plain day2 line`,
		`time=2026-12-11T09:00:00Z level=ERROR msg="搜片失败" module="搜片验活" user="bob"`,
	}, "\n")+"\n")

	res, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-10",
		EndDate:   "2026-12-11",
	})
	if err != nil {
		t.Fatalf("ReadStructuredRange: %v", err)
	}
	if res.MatchedDays != 2 {
		t.Fatalf("MatchedDays = %d, want 2", res.MatchedDays)
	}
	// server.log "播放器诊断日志" is skipped in "all" mode -> 6 records total.
	if res.Total != 6 {
		t.Fatalf("Total = %d, want 6", res.Total)
	}

	wantOrder := []struct {
		ts    string
		title string
	}{
		{"2026-12-11 09:00:00", "搜片失败"},
		{"2026-12-11 00:00:00", "plain day2 line"},
		{"2026-12-10 11:00:00", "decode failed"},
		{"2026-12-10 10:00:00", "登录成功"},
		{"2026-12-10 00:00:00", "plain player error line"},
		{"2026-12-10 00:00:00", "unstructured server fallback line"},
	}
	if len(res.Records) != len(wantOrder) {
		t.Fatalf("len(Records) = %d, want %d", len(res.Records), len(wantOrder))
	}
	for i, w := range wantOrder {
		if res.Records[i].Timestamp != w.ts || res.Records[i].Title != w.title {
			t.Fatalf("Records[%d] = (%q, %q), want (%q, %q)", i, res.Records[i].Timestamp, res.Records[i].Title, w.ts, w.title)
		}
	}
}

func TestReadStructuredRange_DateValidationAndEmpty(t *testing.T) {
	logsDir := t.TempDir()
	mgr, _, err := NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	// Empty logsDir returns empty records, KnownModules with 0 count, and non-nil Users.
	emptyRes, err := mgr.ReadStructuredRange(LogQueryOptions{})
	if err != nil {
		t.Fatalf("empty ReadStructuredRange: %v", err)
	}
	if emptyRes.Records == nil || len(emptyRes.Records) != 0 {
		t.Fatalf("expected non-nil empty Records, got %+v", emptyRes.Records)
	}
	if emptyRes.Facets.Users == nil || len(emptyRes.Facets.Users) != 0 {
		t.Fatalf("expected non-nil empty Users, got %+v", emptyRes.Facets.Users)
	}
	if len(emptyRes.Facets.Modules) != len(KnownModules) {
		t.Fatalf("len(Modules) = %d, want %d", len(emptyRes.Facets.Modules), len(KnownModules))
	}
	for _, m := range emptyRes.Facets.Modules {
		if m.Count != 0 {
			t.Fatalf("module %q count = %d, want 0", m.Name, m.Count)
		}
	}

	// Path traversal / invalid dates rejected.
	invalidCases := []LogQueryOptions{
		{StartDate: "../2026-12-10", EndDate: "2026-12-10"},
		{StartDate: "2026-12-10", EndDate: "2026/12/10"},
		{StartDate: "not-a-date"},
	}
	for _, tc := range invalidCases {
		if _, err := mgr.ReadStructuredRange(tc); err == nil || !strings.Contains(err.Error(), "无效日期格式") {
			t.Fatalf("opts %+v expected '无效日期格式' error, got %v", tc, err)
		}
	}

	// StartDate > EndDate rejected.
	if _, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		EndDate:   "2026-12-10",
	}); err == nil || !strings.Contains(err.Error(), "开始日期不能晚于结束日期") {
		t.Fatalf("expected '开始日期不能晚于结束日期' error, got %v", err)
	}
}

func TestReadStructuredRange_SystemUserAndRealUserFilter(t *testing.T) {
	logsDir := t.TempDir()
	mgr, _, err := NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	writeDayLogFile(t, logsDir, "2026-12-12", "server", strings.Join([]string{
		`time=2026-12-12T10:00:00Z level=INFO msg="系统启动完成" module="系统服务"`,
		`time=2026-12-12T10:01:00Z level=INFO msg="登录成功" module="账号鉴权" user="alice"`,
		`time=2026-12-12T10:02:00Z level=INFO msg="定时清理完成" module="日志运维" user=""`,
	}, "\n")+"\n")
	writeDayLogFile(t, logsDir, "2026-12-12", "player", `{"ts":"2026-12-12 10:03:00","level":"ERROR","stage":"play","error_message":"no user"}`+"\n")

	allRes, err := mgr.ReadStructuredRange(LogQueryOptions{StartDate: "2026-12-12"})
	if err != nil {
		t.Fatalf("ReadStructuredRange: %v", err)
	}
	if allRes.Total != 4 {
		t.Fatalf("Total = %d, want 4", allRes.Total)
	}
	for _, rec := range allRes.Records {
		if rec.User == "" {
			t.Fatalf("record %q has blank User, want normalized 'system'", rec.Title)
		}
	}

	// User facets: real users first, "system" last with IsSystem: true.
	users := allRes.Facets.Users
	if len(users) != 2 {
		t.Fatalf("len(Users) = %d, want 2: %+v", len(users), users)
	}
	if users[0].Name != "alice" || users[0].Count != 1 || users[0].IsSystem {
		t.Fatalf("Users[0] = %+v, want alice count 1 non-system", users[0])
	}
	if users[1].Name != "system" || users[1].Count != 3 || !users[1].IsSystem {
		t.Fatalf("Users[1] = %+v, want system count 3 IsSystem=true", users[1])
	}

	// Filter User: "__real__" excludes system logs.
	realRes, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		User:      "__real__",
	})
	if err != nil {
		t.Fatalf("ReadStructuredRange __real__: %v", err)
	}
	if realRes.Total != 1 || len(realRes.Records) != 1 || realRes.Records[0].User != "alice" {
		t.Fatalf("__real__ result = %+v, want 1 record for alice", realRes)
	}
}

func TestReadStructuredRange_CrossFacetIndependence(t *testing.T) {
	logsDir := t.TempDir()
	mgr, _, err := NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	writeDayLogFile(t, logsDir, "2026-12-12", "server", strings.Join([]string{
		`time=2026-12-12T10:00:00Z level=INFO msg="登录1" module="账号鉴权" user="alice"`,
		`time=2026-12-12T10:01:00Z level=WARN msg="登录2" module="账号鉴权" user="bob"`,
		`time=2026-12-12T10:02:00Z level=ERROR msg="搜片失败" module="搜片验活" user="alice"`,
		`time=2026-12-12T10:03:00Z level=INFO msg="追更" module="剧集追更" user="bob"`,
	}, "\n")+"\n")

	// Select Module="账号鉴权":
	// - Records and Users facet reflect only "账号鉴权" (alice:1, bob:1).
	// - Modules facet still preserves counts for ALL modules ("账号鉴权":2, "搜片验活":1, "剧集追更":1).
	resMod, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		Module:    "账号鉴权",
	})
	if err != nil {
		t.Fatalf("ReadStructuredRange module filter: %v", err)
	}
	if resMod.Total != 2 {
		t.Fatalf("Total = %d, want 2", resMod.Total)
	}
	modMap := make(map[string]int, len(resMod.Facets.Modules))
	for _, f := range resMod.Facets.Modules {
		modMap[f.Name] = f.Count
	}
	if modMap["账号鉴权"] != 2 || modMap["搜片验活"] != 1 || modMap["剧集追更"] != 1 {
		t.Fatalf("Modules facet not independent of module filter: %+v", resMod.Facets.Modules)
	}
	// KnownModules with Count > 0 must precede Count == 0, and Count == 0 must preserve KnownModules order.
	seenZero := false
	zeroIdx := 0
	for _, f := range resMod.Facets.Modules {
		if f.Count == 0 {
			seenZero = true
			for zeroIdx < len(KnownModules) && KnownModules[zeroIdx] != f.Name {
				zeroIdx++
			}
			if zeroIdx >= len(KnownModules) {
				t.Fatalf("zero-count module %q out of KnownModules order", f.Name)
			}
		} else if seenZero {
			t.Fatalf("non-zero module %+v appeared after zero-count module", f)
		}
	}

	// Select User="alice":
	// - Users facet still preserves bob (bob:2, alice:2).
	// - Modules facet only counts alice's logs ("账号鉴权":1, "搜片验活":1).
	resUser, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		User:      "alice",
	})
	if err != nil {
		t.Fatalf("ReadStructuredRange user filter: %v", err)
	}
	if resUser.Total != 2 {
		t.Fatalf("Total = %d, want 2", resUser.Total)
	}
	userMap := make(map[string]int, len(resUser.Facets.Users))
	for _, u := range resUser.Facets.Users {
		userMap[u.Name] = u.Count
	}
	if userMap["alice"] != 2 || userMap["bob"] != 2 {
		t.Fatalf("Users facet not independent of user filter: %+v", resUser.Facets.Users)
	}
	modUserMap := make(map[string]int, len(resUser.Facets.Modules))
	for _, m := range resUser.Facets.Modules {
		modUserMap[m.Name] = m.Count
	}
	if modUserMap["账号鉴权"] != 1 || modUserMap["搜片验活"] != 1 || modUserMap["剧集追更"] != 0 {
		t.Fatalf("Modules facet under user=alice = %+v", resUser.Facets.Modules)
	}
}

func TestReadStructuredRange_PaginationAndTruncation(t *testing.T) {
	logsDir := t.TempDir()
	mgr, _, err := NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()

	var sb strings.Builder
	for i := 0; i < 7; i++ {
		sb.WriteString(fmt.Sprintf(`time=2026-12-12T10:00:%02dZ level=INFO msg="item-%d" module="系统服务" user="alice"`, i, i))
		sb.WriteByte('\n')
	}
	writeDayLogFile(t, logsDir, "2026-12-12", "server", sb.String())

	p1, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		Offset:    0,
		Limit:     3,
	})
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if p1.Total != 7 || len(p1.Records) != 3 || !p1.HasMore {
		t.Fatalf("page 1 mismatch: total=%d len=%d hasMore=%v", p1.Total, len(p1.Records), p1.HasMore)
	}
	if p1.Records[0].Title != "item-6" {
		t.Fatalf("page 1 first title = %q, want item-6", p1.Records[0].Title)
	}

	p3, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		Offset:    6,
		Limit:     3,
	})
	if err != nil {
		t.Fatalf("page 3: %v", err)
	}
	if p3.Total != 7 || len(p3.Records) != 1 || p3.HasMore {
		t.Fatalf("page 3 mismatch: total=%d len=%d hasMore=%v", p3.Total, len(p3.Records), p3.HasMore)
	}
	if p3.Records[0].Title != "item-0" {
		t.Fatalf("page 3 title = %q, want item-0", p3.Records[0].Title)
	}

	// Out-of-range offset returns empty non-nil slice and HasMore=false.
	pOver, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-12",
		Offset:    20,
		Limit:     3,
	})
	if err != nil {
		t.Fatalf("page over: %v", err)
	}
	if pOver.Records == nil || len(pOver.Records) != 0 || pOver.HasMore {
		t.Fatalf("page over mismatch: %+v", pOver)
	}

	// Oversized file (>2MB) triggers Truncated: true in readTailCapped and ReadStructuredRange.
	bigLine := fmt.Sprintf(`time=2026-12-13T10:00:00Z level=INFO msg="big-entry" module="系统服务" detail="%s"`, strings.Repeat("x", 1024))
	var bigBuf strings.Builder
	for i := 0; i < 2200; i++ {
		bigBuf.WriteString(bigLine)
		bigBuf.WriteByte('\n')
	}
	writeDayLogFile(t, logsDir, "2026-12-13", "server", bigBuf.String())

	lines, trunc, err := mgr.readTailCapped("2026-12-13", "server", 5000, 2<<20)
	if err != nil {
		t.Fatalf("readTailCapped: %v", err)
	}
	if !trunc || len(lines) == 0 {
		t.Fatalf("expected truncated=true and non-empty lines, got trunc=%v len=%d", trunc, len(lines))
	}

	bigRes, err := mgr.ReadStructuredRange(LogQueryOptions{
		StartDate: "2026-12-13",
		Limit:     5,
	})
	if err != nil {
		t.Fatalf("ReadStructuredRange big: %v", err)
	}
	if !bigRes.Truncated {
		t.Fatalf("expected bigRes.Truncated = true")
	}
}

func TestCleanupExpired_InclusiveTodayAndBounds(t *testing.T) {
	now := time.Now()
	dayOffset := func(delta int) string {
		return now.AddDate(0, 0, delta).Format("2006-01-02")
	}

	t.Run("14 days keeps today plus 13 prior days", func(t *testing.T) {
		logsDir := t.TempDir()
		mgr, _, err := NewManager(logsDir)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.Close()

		for delta := -15; delta <= 0; delta++ {
			writeDayLogFile(t, logsDir, dayOffset(delta), "server", "line\n")
		}
		removed, err := mgr.CleanupExpired(14)
		if err != nil {
			t.Fatalf("CleanupExpired(14): %v", err)
		}
		if removed != 2 {
			t.Fatalf("removed = %d, want 2 (-15 and -14 days)", removed)
		}
		days, err := mgr.ListDays()
		if err != nil {
			t.Fatalf("ListDays: %v", err)
		}
		if len(days) != 14 {
			t.Fatalf("remaining days = %d, want 14", len(days))
		}
	})

	t.Run("1 day keeps only today", func(t *testing.T) {
		logsDir := t.TempDir()
		mgr, _, err := NewManager(logsDir)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.Close()

		writeDayLogFile(t, logsDir, dayOffset(-1), "server", "old\n")
		writeDayLogFile(t, logsDir, dayOffset(0), "server", "today\n")
		removed, err := mgr.CleanupExpired(1)
		if err != nil {
			t.Fatalf("CleanupExpired(1): %v", err)
		}
		if removed != 1 {
			t.Fatalf("removed = %d, want 1", removed)
		}
		days, _ := mgr.ListDays()
		if len(days) != 1 || days[0].Date != dayOffset(0) {
			t.Fatalf("remaining days = %+v, want only today", days)
		}
	})

	t.Run("zero or negative defaults to 14 and never deletes today", func(t *testing.T) {
		logsDir := t.TempDir()
		mgr, _, err := NewManager(logsDir)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		defer mgr.Close()

		writeDayLogFile(t, logsDir, dayOffset(-14), "server", "expired\n")
		writeDayLogFile(t, logsDir, dayOffset(0), "server", "today\n")
		removed, err := mgr.CleanupExpired(0)
		if err != nil {
			t.Fatalf("CleanupExpired(0): %v", err)
		}
		if removed != 1 {
			t.Fatalf("removed = %d, want 1", removed)
		}
		days, _ := mgr.ListDays()
		if len(days) != 1 || days[0].Date != dayOffset(0) {
			t.Fatalf("remaining days = %+v, want only today", days)
		}
	})
}

func TestCleanupExpired_ConsoleLogRetentionByDays(t *testing.T) {
	root := t.TempDir()
	logsDir := filepath.Join(root, "data", "logs")
	extraConsole := filepath.Join(root, "logs", "mooncast.log")
	if err := os.MkdirAll(filepath.Dir(extraConsole), 0o750); err != nil {
		t.Fatalf("mkdir extraConsole: %v", err)
	}

	mgr, _, err := NewManager(logsDir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close()
	mgr.AddConsoleLogPath(extraConsole)

	d20 := time.Now().AddDate(0, 0, -20)
	d14 := time.Now().AddDate(0, 0, -14)
	d13 := time.Now().AddDate(0, 0, -13)
	d0 := time.Now()

	content := strings.Join([]string{
		fmt.Sprintf("time=%sT08:00:00+08:00 level=INFO msg=\"old20\"", d20.Format("2006-01-02")),
		fmt.Sprintf("%s 09:00:00 [OLD14] expired exactly at 14d ago", d14.Format("2006/01/02")),
		"continuation line of expired entry",
		fmt.Sprintf("%s 10:00:00 [KEEP13] inclusive 14th day", d13.Format("2006/01/02")),
		"continuation line of kept entry",
		fmt.Sprintf("time=%sT12:00:00+08:00 level=INFO msg=\"today\"", d0.Format("2006-01-02")),
	}, "\n") + "\n"

	fpkConsole := filepath.Join(logsDir, "mooncast.log")
	if err := os.WriteFile(fpkConsole, []byte(content), 0o640); err != nil {
		t.Fatalf("write fpkConsole: %v", err)
	}
	if err := os.WriteFile(extraConsole, []byte(content), 0o640); err != nil {
		t.Fatalf("write extraConsole: %v", err)
	}

	if _, err := mgr.CleanupExpired(14); err != nil {
		t.Fatalf("CleanupExpired(14): %v", err)
	}

	for _, p := range []string{fpkConsole, extraConsole} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		got := string(b)
		if strings.Contains(got, "old20") || strings.Contains(got, "[OLD14]") || strings.Contains(got, "continuation line of expired entry") {
			t.Fatalf("expected expired lines trimmed from %s, got:\n%s", p, got)
		}
		if !strings.Contains(got, "[KEEP13]") || !strings.Contains(got, "continuation line of kept entry") || !strings.Contains(got, "today") {
			t.Fatalf("expected recent 14 days kept in %s, got:\n%s", p, got)
		}
	}
}

func TestBuildModuleFacets_PlaybackRecordPinnedFirst(t *testing.T) {
	mods := buildModuleFacets(map[string]int{
		"搜片验活": 15,
		"账号鉴权": 4,
		"播放记录": 1,
	})
	if len(mods) == 0 || mods[0].Name != "播放记录" {
		t.Fatalf("expected 播放记录 pinned first among active modules, got %+v", mods)
	}
	if mods[1].Name != "搜片验活" || mods[2].Name != "账号鉴权" {
		t.Fatalf("expected remaining active modules sorted by count desc, got %+v", mods[:3])
	}
}
