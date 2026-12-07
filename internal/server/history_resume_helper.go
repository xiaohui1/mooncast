package server

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"mooncast/internal/quark"
)

var (
	reSEpisode       = regexp.MustCompile(`(?i)S\d*E(\d+)`)
	reEEpisode       = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])E(?:P)?(\d+)(?:[^0-9]|$)`)
	reChineseEpisode = regexp.MustCompile(`第\s*(\d+)\s*[集话]`)
	reResolutionP    = regexp.MustCompile(`(?i)\d{3,4}p\b`)
	re4KToken        = regexp.MustCompile(`(?i)\b4k\b`)
	reDigits         = regexp.MustCompile(`\d+`)
)

var excludedEpisodeNumbers = map[int]struct{}{
	2160: {}, 1080: {}, 720: {}, 480: {}, 3840: {},
}

func extractShareURLFromMediaKey(mediaKey string) string {
	s := strings.TrimSpace(mediaKey)
	if len(s) <= len("share:") {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(s), "share:") {
		return ""
	}
	urlPart := strings.TrimSpace(s[len("share:"):])
	lower := strings.ToLower(urlPart)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return urlPart
	}
	return ""
}

func matchShareFileByEpisodeName(files []quark.ShareFileItem, episodeName string) string {
	episodeName = strings.TrimSpace(episodeName)
	if episodeName == "" || len(files) == 0 {
		return ""
	}
	candidates := shareFileCandidates(files)

	for _, f := range candidates {
		for _, name := range shareFileNames(f) {
			if strings.EqualFold(strings.TrimSpace(name), episodeName) {
				return f.FID
			}
		}
	}

	epStem := strings.ToLower(stripFilenameExt(episodeName))
	if epStem != "" {
		for _, f := range candidates {
			for _, name := range shareFileNames(f) {
				if strings.ToLower(stripFilenameExt(strings.TrimSpace(name))) == epStem {
					return f.FID
				}
			}
		}
	}

	epNum := extractEpisodeNumber(episodeName)
	if epNum <= 0 {
		return ""
	}
	for _, f := range candidates {
		for _, name := range shareFileNames(f) {
			if extractEpisodeNumber(name) == epNum {
				return f.FID
			}
		}
	}
	return ""
}

func shareFileCandidates(files []quark.ShareFileItem) []quark.ShareFileItem {
	hasVideo := false
	for _, f := range files {
		if f.IsVideo {
			hasVideo = true
			break
		}
	}
	if !hasVideo {
		return files
	}
	out := make([]quark.ShareFileItem, 0, len(files))
	for _, f := range files {
		if f.IsVideo {
			out = append(out, f)
		}
	}
	return out
}

func shareFileNames(f quark.ShareFileItem) []string {
	names := make([]string, 0, 2)
	if name := strings.TrimSpace(f.FileName); name != "" {
		names = append(names, name)
	}
	if rel := strings.TrimSpace(f.RelPath); rel != "" {
		if base := shareBasename(rel); base != "" && (len(names) == 0 || !strings.EqualFold(base, names[0])) {
			names = append(names, base)
		}
	}
	return names
}

func shareBasename(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	path = strings.ReplaceAll(path, `\`, `/`)
	return filepath.Base(path)
}

func stripFilenameExt(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	ext := filepath.Ext(name)
	if ext == "" {
		return name
	}
	return strings.TrimSpace(name[:len(name)-len(ext)])
}

func extractEpisodeNumber(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	text = shareBasename(text)

	if m := reSEpisode.FindStringSubmatch(text); len(m) > 1 {
		return parsePositiveEpisodeInt(m[1])
	}
	if m := reEEpisode.FindStringSubmatch(text); len(m) > 1 {
		return parsePositiveEpisodeInt(m[1])
	}
	if m := reChineseEpisode.FindStringSubmatch(text); len(m) > 1 {
		return parsePositiveEpisodeInt(m[1])
	}

	cleaned := reResolutionP.ReplaceAllString(text, " ")
	cleaned = re4KToken.ReplaceAllString(cleaned, " ")
	for _, m := range reDigits.FindAllString(cleaned, -1) {
		n := parsePositiveEpisodeInt(m)
		if n > 0 && !isExcludedEpisodeNumber(n) {
			return n
		}
	}
	return 0
}

func parsePositiveEpisodeInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func isExcludedEpisodeNumber(n int) bool {
	if _, ok := excludedEpisodeNumbers[n]; ok {
		return true
	}
	if n >= 1990 && n <= 2099 {
		return true
	}
	return false
}
