package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
)

var quarkPwdIDRe = regexp.MustCompile(`(?i)/s/([a-z0-9]+)`)

// SafeQuarkFolderName 为夸克入库/追更/换源生成安全目录名，避免明文中文剧名暴露在网盘路径中。
func SafeQuarkFolderName(shareSubPath, shareURL, rawShareTitle string) string {
	sub := strings.Trim(strings.TrimSpace(shareSubPath), "/")

	// 优先级 1：保留原分享子目录中的防和谐混淆名（不含连续两个及以上汉字）
	if sub != "" && sub != "." {
		segments := strings.Split(sub, "/")
		var cleaned []string
		for _, seg := range segments {
			seg = strings.TrimSpace(seg)
			if seg == "" || seg == "." {
				continue
			}
			if name := sanitizeFolderName(seg); name != "" {
				cleaned = append(cleaned, name)
			}
		}
		if joined := strings.Join(cleaned, " - "); joined != "" && !hasConsecutiveChinese(joined) {
			return joined
		}
	}

	// 优先级 2：从分享链接提取 pwd_id 生成无语义目录名
	if m := quarkPwdIDRe.FindStringSubmatch(strings.TrimSpace(shareURL)); len(m) >= 2 {
		name := "mc_" + strings.ToLower(m[1])
		if sub != "" && sub != "." {
			name += "_" + shortHash(sub)
		}
		return name
	}

	// 优先级 3：无 shareURL 时哈希兜底
	title := strings.TrimSpace(rawShareTitle)
	if title == "" && (sub == "" || sub == ".") {
		return "mc_media"
	}
	return "mc_" + hash10(title, sub)
}

func sanitizeFolderName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			continue
		case '\t', '\n', '\r':
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	s := collapseSpaces(b.String())
	runes := []rune(s)
	if len(runes) > 80 {
		s = string(runes[:80])
	}
	return s
}

func collapseSpaces(s string) string {
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if r == ' ' {
			if !prevSpace {
				b.WriteRune(' ')
				prevSpace = true
			}
		} else {
			b.WriteRune(r)
			prevSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func hasConsecutiveChinese(s string) bool {
	n := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			n++
			if n >= 2 {
				return true
			}
		} else {
			n = 0
		}
	}
	return false
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:6]
}

func hash10(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:10]
}
