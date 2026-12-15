package httpx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImageValidationAndPurge(t *testing.T) {
	validJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0x01, 0x00}
	validPNG := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}
	validWEBP := []byte{'R', 'I', 'F', 'F', 0x20, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	botHTML := []byte(`<script>function a(){document.cookie="EO_Bot_Ssid=123";}</script>`)

	if !IsValidImageBytes(validJPEG) {
		t.Fatalf("expected valid JPEG accepted")
	}
	if !IsValidImageBytes(validPNG) {
		t.Fatalf("expected valid PNG accepted")
	}
	if !IsValidImageBytes(validWEBP) {
		t.Fatalf("expected valid WEBP accepted")
	}
	if IsValidImageBytes(botHTML) {
		t.Fatalf("expected EdgeOne script HTML rejected")
	}
	if IsValidImageBytes([]byte("   <html>nope</html>")) {
		t.Fatalf("expected HTML rejected")
	}
	if IsValidImageBytes([]byte(`{"error":"blocked"}`)) {
		t.Fatalf("expected JSON rejected")
	}
	if IsValidImageBytes([]byte("short")) {
		t.Fatalf("expected short slice rejected")
	}

	dir := t.TempDir()
	goodPath := filepath.Join(dir, "good.jpg")
	badHTMLPath := filepath.Join(dir, "sub", "bad_eo.jpg")
	emptyPath := filepath.Join(dir, "empty.jpg")

	if err := WriteFileAtomic(goodPath, validJPEG, 0o600); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}
	if err := WriteFileAtomic(badHTMLPath, botHTML, 0o600); err != nil {
		t.Fatalf("WriteFileAtomic bad failed: %v", err)
	}
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatalf("write empty failed: %v", err)
	}

	if !IsValidImageFile(goodPath) || IsPoisonedWebFile(goodPath) {
		t.Fatalf("expected goodPath to be valid non-poisoned image")
	}
	if IsValidImageFile(badHTMLPath) || !IsPoisonedWebFile(badHTMLPath) {
		t.Fatalf("expected badHTMLPath to be invalid poisoned file")
	}
	if IsValidImageFile(emptyPath) || !IsPoisonedWebFile(emptyPath) {
		t.Fatalf("expected emptyPath to be invalid poisoned file")
	}

	removed := PurgeInvalidPosterFiles(dir)
	if removed != 2 {
		t.Fatalf("expected 2 invalid files purged, got %d", removed)
	}
	if _, err := os.Stat(goodPath); err != nil {
		t.Fatalf("expected goodPath preserved, err=%v", err)
	}
	if _, err := os.Stat(badHTMLPath); !os.IsNotExist(err) {
		t.Fatalf("expected badHTMLPath removed, err=%v", err)
	}
}

func TestDoubanPosterCandidates(t *testing.T) {
	got := DoubanPosterCandidates("https://img9.doubanio.com/view/photo/s_ratio_poster/public/p2937733355.jpg?foo=1")
	want := []string{
		"https://img9.doubanio.com/view/photo/s_ratio_poster/public/p2937733355.jpg?foo=1",
		"https://img1.doubanio.com/view/photo/s_ratio_poster/public/p2937733355.jpg?foo=1",
		"https://img2.doubanio.com/view/photo/s_ratio_poster/public/p2937733355.jpg?foo=1",
		"https://img3.doubanio.com/view/photo/s_ratio_poster/public/p2937733355.jpg?foo=1",
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected candidates len: got=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidate[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	nonImg := DoubanPosterCandidates("https://assets.doubanio.com/a.jpg")
	if len(nonImg) != 1 || nonImg[0] != "https://assets.doubanio.com/a.jpg" {
		t.Fatalf("expected non-imgN host untouched, got %v", nonImg)
	}
}
