package logger

import (
	"bufio"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

func isDigitByte(b byte) bool {
	return b >= '0' && b <= '9'
}

func isStdDatePrefix(s string, sep byte) bool {
	return len(s) >= 19 &&
		isDigitByte(s[0]) && isDigitByte(s[1]) && isDigitByte(s[2]) && isDigitByte(s[3]) &&
		s[4] == sep &&
		isDigitByte(s[5]) && isDigitByte(s[6]) &&
		s[7] == sep &&
		isDigitByte(s[8]) && isDigitByte(s[9]) &&
		s[10] == ' ' &&
		isDigitByte(s[11]) && isDigitByte(s[12]) && s[13] == ':' &&
		isDigitByte(s[14]) && isDigitByte(s[15]) && s[16] == ':' &&
		isDigitByte(s[17]) && isDigitByte(s[18])
}

// formatSlogConsoleLine 将 slog TextHandler 输出的 `time=... level=... msg=... attrs`
// 转为以 `YYYY-MM-DD HH:MM:SS [LEVEL] msg | attrs` 开头的易读格式。
func formatSlogConsoleLine(line string, now time.Time) (string, bool) {
	if !strings.HasPrefix(line, "time=") {
		return "", false
	}
	sp1 := strings.IndexByte(line, ' ')
	if sp1 < 0 {
		return "", false
	}
	rawTime := line[5:sp1]
	rest := strings.TrimSpace(line[sp1+1:])
	if !strings.HasPrefix(rest, "level=") {
		return "", false
	}

	ts := now.Format("2006-01-02 15:04:05")
	if parsed, err := time.Parse(time.RFC3339Nano, rawTime); err == nil {
		ts = parsed.In(now.Location()).Format("2006-01-02 15:04:05")
	} else if len(rawTime) >= 19 && rawTime[10] == 'T' {
		ts = rawTime[:10] + " " + rawTime[11:19]
	}

	sp2 := strings.IndexByte(rest, ' ')
	if sp2 < 0 {
		return ts + " [" + rest[6:] + "]", true
	}
	level := rest[6:sp2]
	afterLevel := strings.TrimSpace(rest[sp2+1:])
	if !strings.HasPrefix(afterLevel, "msg=") {
		return ts + " [" + level + "] " + afterLevel, true
	}

	afterMsgKey := afterLevel[4:]
	msg, attrs := splitSlogValueAndRest(afterMsgKey)
	out := ts + " [" + level + "] " + msg
	if attrs != "" {
		out += " | " + attrs
	}
	return out, true
}

func splitSlogValueAndRest(s string) (val string, rest string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	if s[0] == '"' {
		escaped := false
		for i := 1; i < len(s); i++ {
			if escaped {
				escaped = false
				continue
			}
			if s[i] == '\\' {
				escaped = true
				continue
			}
			if s[i] == '"' {
				rawQuoted := s[:i+1]
				if unq, err := strconv.Unquote(rawQuoted); err == nil {
					return unq, strings.TrimSpace(s[i+1:])
				}
				return rawQuoted, strings.TrimSpace(s[i+1:])
			}
		}
		return s, ""
	}
	if sp := strings.IndexByte(s, ' '); sp >= 0 {
		return s[:sp], strings.TrimSpace(s[sp+1:])
	}
	return s, ""
}

// FormatConsoleLine 统一把单行控制台输出整理成以 `YYYY-MM-DD HH:MM:SS ` 开头的清晰格式。
func FormatConsoleLine(line string, now time.Time) string {
	trimmedRight := strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(trimmedRight) == "" {
		return trimmedRight
	}
	if formatted, ok := formatSlogConsoleLine(trimmedRight, now); ok {
		return formatted
	}
	if isStdDatePrefix(trimmedRight, '-') {
		return trimmedRight
	}
	if isStdDatePrefix(trimmedRight, '/') {
		b := []byte(trimmedRight)
		b[4] = '-'
		b[7] = '-'
		return string(b)
	}
	return now.Format("2006-01-02 15:04:05") + " " + trimmedRight
}

// InstallConsoleTimestampRedirector 接管进程 stdout/stderr 与标准库 log，
// 确保所有控制台输出行首统一为 `YYYY-MM-DD HH:MM:SS ...`。
func InstallConsoleTimestampRedirector() (flush func()) {
	origOut := os.Stdout
	origErr := os.Stderr

	rOut, wOut, err1 := os.Pipe()
	rErr, wErr, err2 := os.Pipe()
	if err1 != nil || err2 != nil {
		if rOut != nil {
			_ = rOut.Close()
		}
		if wOut != nil {
			_ = wOut.Close()
		}
		if rErr != nil {
			_ = rErr.Close()
		}
		if wErr != nil {
			_ = wErr.Close()
		}
		return func() {}
	}

	os.Stdout = wOut
	os.Stderr = wErr
	log.SetFlags(log.LstdFlags)
	log.SetOutput(wErr)

	var writeMu sync.Mutex
	var wg sync.WaitGroup
	pump := func(r *os.File, dst *os.File) {
		defer wg.Done()
		reader := bufio.NewReaderSize(r, 16*1024)
		for {
			raw, err := reader.ReadBytes('\n')
			if len(raw) > 0 {
				formatted := FormatConsoleLine(string(raw), time.Now()) + "\n"
				writeMu.Lock()
				_, _ = io.WriteString(dst, formatted)
				writeMu.Unlock()
			}
			if err != nil {
				break
			}
		}
	}

	wg.Add(2)
	go pump(rOut, origOut)
	go pump(rErr, origErr)

	var once sync.Once
	return func() {
		once.Do(func() {
			os.Stdout = origOut
			os.Stderr = origErr
			_ = wOut.Close()
			_ = wErr.Close()
			done := make(chan struct{})
			go func() {
				wg.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(1 * time.Second):
			}
			_ = rOut.Close()
			_ = rErr.Close()
		})
	}
}
