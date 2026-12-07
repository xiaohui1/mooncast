package server

import (
	"testing"

	"mooncast/internal/quark"
)

func TestExtractShareURLFromMediaKey(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "normal https share key",
			in:   "  share:https://pan.quark.cn/s/abcd1234  ",
			want: "https://pan.quark.cn/s/abcd1234",
		},
		{
			name: "case insensitive share prefix and http",
			in:   "SHARE:HTTP://pan.quark.cn/s/xyz",
			want: "HTTP://pan.quark.cn/s/xyz",
		},
		{
			name: "non share media key",
			in:   "lib:8",
			want: "",
		},
		{
			name: "share without url",
			in:   "share:not-a-url",
			want: "",
		},
		{
			name: "empty",
			in:   "",
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractShareURLFromMediaKey(tt.in); got != tt.want {
				t.Fatalf("extractShareURLFromMediaKey(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestMatchShareFileByEpisodeName(t *testing.T) {
	files := []quark.ShareFileItem{
		{FID: "fid-148", FileName: "148.mkv", IsVideo: true},
		{FID: "fid-e05", FileName: "Show.S01E05.2160p.mkv", IsVideo: true},
		{FID: "fid-e12", FileName: "S01E12.2160p.mkv", IsVideo: true},
		{FID: "fid-exact", FileName: "第 12 集.mp4", IsVideo: true},
		{FID: "fid-sub", RelPath: "Season1/E05 Special.mp4", IsVideo: true},
		{FID: "fid-doc", FileName: "readme.txt", IsVideo: false},
	}

	t.Run("exact filename match", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "第 12 集.mp4"); got != "fid-exact" {
			t.Fatalf("got %q, want fid-exact", got)
		}
	})

	t.Run("strip extension exact match", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "第 12 集"); got != "fid-exact" {
			t.Fatalf("got %q, want fid-exact", got)
		}
	})

	t.Run("episode number from 148 4K.mp4 vs 148.mkv", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "148 4K.mp4"); got != "fid-148" {
			t.Fatalf("got %q, want fid-148", got)
		}
	})

	t.Run("episode number from 148 vs 148.mkv", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "148"); got != "fid-148" {
			t.Fatalf("got %q, want fid-148", got)
		}
	})

	t.Run("chinese episode vs s01e12 with 2160p", func(t *testing.T) {
		epFiles := []quark.ShareFileItem{
			{FID: "fid-e11", FileName: "S01E11.2160p.mkv", IsVideo: true},
			{FID: "fid-e12", FileName: "S01E12.2160p.mkv", IsVideo: true},
		}
		if got := matchShareFileByEpisodeName(epFiles, "第 12 集"); got != "fid-e12" {
			t.Fatalf("got %q, want fid-e12", got)
		}
	})

	t.Run("e05 token match", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "E05"); got != "fid-e05" {
			t.Fatalf("got %q, want fid-e05", got)
		}
	})

	t.Run("relpath basename exact match without panic when FileName empty", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "E05 Special.mp4"); got != "fid-sub" {
			t.Fatalf("got %q, want fid-sub", got)
		}
	})

	t.Run("no false match on resolution or year only name", func(t *testing.T) {
		onlyRes := []quark.ShareFileItem{
			{FID: "fid-a", FileName: "Movie.2160p.mkv", IsVideo: true},
			{FID: "fid-b", FileName: "Show.4K.2019.mkv", IsVideo: true},
		}
		if got := matchShareFileByEpisodeName(onlyRes, "2160p"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		if got := matchShareFileByEpisodeName(onlyRes, "4K"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
		if got := matchShareFileByEpisodeName(onlyRes, "2019"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("fallback to all entries when no video flag", func(t *testing.T) {
		mixed := []quark.ShareFileItem{
			{FID: "fid-x", FileName: "E03.mp4", IsVideo: false},
		}
		if got := matchShareFileByEpisodeName(mixed, "E03"); got != "fid-x" {
			t.Fatalf("got %q, want fid-x", got)
		}
	})

	t.Run("prefer video entries when any video exists", func(t *testing.T) {
		mixed := []quark.ShareFileItem{
			{FID: "fid-wrong", FileName: "E07.mp4", IsVideo: false},
			{FID: "fid-right", FileName: "Show.S01E07.mkv", IsVideo: true},
		}
		if got := matchShareFileByEpisodeName(mixed, "E07"); got != "fid-right" {
			t.Fatalf("got %q, want fid-right", got)
		}
	})

	t.Run("not found", func(t *testing.T) {
		if got := matchShareFileByEpisodeName(files, "第 99 集"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}

func TestExtractEpisodeNumber(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"148 4K.mp4", 148},
		{"第 12 集", 12},
		{"第5话", 5},
		{"S01E03.mkv", 3},
		{"EP05", 5},
		{"E05", 5},
		{"S01E12.2160p.mkv", 12},
		{"Movie.2160p.mkv", 0},
		{"Show.4K.2019.mkv", 0},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := extractEpisodeNumber(tt.in); got != tt.want {
				t.Fatalf("extractEpisodeNumber(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}
