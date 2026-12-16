package logger

import (
	"testing"
	"time"
)

func TestFormatConsoleLine(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 16, 19, 30, 5, 0, loc)

	t.Run("slog text line reformatted to leading datetime", func(t *testing.T) {
		in := `time=2026-12-16T19:28:39.111+08:00 level=INFO msg="月光映 (MoonCast) 服务已启动" listen=:5221 data_dir=/vol1/1000/yueguangyin/data`
		got := FormatConsoleLine(in, now)
		want := `2026-12-16 19:28:39 [INFO] 月光映 (MoonCast) 服务已启动 | listen=:5221 data_dir=/vol1/1000/yueguangyin/data`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("bare fmt.Printf line prefixed with now datetime", func(t *testing.T) {
		in := `[muou:沙丘] 更新缓存 | 原有: 5 + 新增: 35 = 合并后: 40 | TTL: 60分钟`
		got := FormatConsoleLine(in, now)
		want := `2026-12-16 19:30:05 [muou:沙丘] 更新缓存 | 原有: 5 + 新增: 35 = 合并后: 40 | TTL: 60分钟`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("stdlib log slash date normalized to hyphen", func(t *testing.T) {
		in := `2026/12/16 19:29:01 [TG可达性] 首次探测：可达`
		got := FormatConsoleLine(in, now)
		want := `2026-12-16 19:29:01 [TG可达性] 首次探测：可达`
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("already formatted line stays idempotent", func(t *testing.T) {
		in := `2026-12-16 19:29:01 [INFO] already clean`
		got := FormatConsoleLine(in, now)
		if got != in {
			t.Fatalf("got %q, want %q", got, in)
		}
	})
}
