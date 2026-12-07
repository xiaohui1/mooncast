package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestSafeQuarkFolderName_PreserveObfuscatedSubPath(t *testing.T) {
	got := SafeQuarkFolderName("F.R.X.X.Z/4K", "https://pan.quark.cn/s/deadbeef1234", "某剧名")
	want := "F.R.X.X.Z - 4K"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSafeQuarkFolderName_ChineseSubPathUsesPwdIDHash(t *testing.T) {
	shareSubPath := "凡人修仙传"
	shareURL := "https://pan.quark.cn/s/8c955fc50e49"
	got := SafeQuarkFolderName(shareSubPath, shareURL, "凡人修仙传")

	sub := strings.Trim(strings.TrimSpace(shareSubPath), "/")
	want := "mc_8c955fc50e49_" + shortHash(sub)
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if hasChinese(got) {
		t.Fatalf("result must not contain Chinese: %q", got)
	}
}

func TestSafeQuarkFolderName_RootShareNoSubPath(t *testing.T) {
	got := SafeQuarkFolderName("", "https://pan.quark.cn/s/546673fd6dcc", "复仇者联盟")
	want := "mc_546673fd6dcc"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSafeQuarkFolderName_NoShareURLFallbackHash(t *testing.T) {
	tests := []struct {
		subPath  string
		rawTitle string
	}{
		{subPath: "", rawTitle: "流浪地球2"},
		{subPath: "凡人修仙传", rawTitle: "凡人修仙传"},
	}
	for _, tc := range tests {
		got := SafeQuarkFolderName(tc.subPath, "", tc.rawTitle)
		if !regexp.MustCompile(`^mc_[0-9a-f]{10}$`).MatchString(got) {
			t.Fatalf("title=%q sub=%q: got %q, want mc_<10 hex>", tc.rawTitle, tc.subPath, got)
		}
		if hasChinese(got) {
			t.Fatalf("title=%q sub=%q: result must not contain Chinese: %q", tc.rawTitle, tc.subPath, got)
		}

		sub := strings.Trim(strings.TrimSpace(tc.subPath), "/")
		title := strings.TrimSpace(tc.rawTitle)
		sum := sha256.Sum256([]byte(strings.Join([]string{title, sub}, "\x00")))
		want := "mc_" + hex.EncodeToString(sum[:])[:10]
		if got != want {
			t.Fatalf("title=%q sub=%q: got %q, want %q", tc.rawTitle, tc.subPath, got, want)
		}
	}

	if got := SafeQuarkFolderName("", "", ""); got != "mc_media" {
		t.Fatalf("empty inputs: got %q, want mc_media", got)
	}
}

func hasChinese(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
