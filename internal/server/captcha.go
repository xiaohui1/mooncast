package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

const (
	captchaTTL        = 5 * time.Minute
	captchaMaxEntries = 5000
	captchaCharset    = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

type captchaEntry struct {
	code      string
	expiresAt time.Time
}

type captchaStore struct {
	mu      sync.Mutex
	entries map[string]captchaEntry
}

func newCaptchaStore() *captchaStore {
	return &captchaStore{
		entries: make(map[string]captchaEntry),
	}
}

func randInt(max int) int {
	if max <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

func (s *captchaStore) Generate() (id string, imageDataURL string, code string) {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	id = "cap_" + hex.EncodeToString(buf)

	var sb strings.Builder
	for i := 0; i < 4; i++ {
		sb.WriteByte(captchaCharset[randInt(len(captchaCharset))])
	}
	code = sb.String()

	s.mu.Lock()
	now := time.Now()
	if len(s.entries) >= captchaMaxEntries {
		for k, v := range s.entries {
			if now.After(v.expiresAt) {
				delete(s.entries, k)
			}
		}
	}
	s.entries[id] = captchaEntry{
		code:      code,
		expiresAt: now.Add(captchaTTL),
	}
	s.mu.Unlock()

	svg := renderCaptchaSVG(code)
	imageDataURL = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
	return id, imageDataURL, code
}

// Verify 校验图形验证码（不区分大小写，一次校验后立即销毁防止重放）。
func (s *captchaStore) Verify(id, input string) bool {
	id = strings.TrimSpace(id)
	input = strings.ToUpper(strings.TrimSpace(input))
	if id == "" || input == "" {
		return false
	}
	s.mu.Lock()
	entry, ok := s.entries[id]
	delete(s.entries, id)
	s.mu.Unlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return false
	}
	return entry.code == input
}

func renderCaptchaSVG(code string) string {
	palette := []string{"#1D4ED8", "#2563EB", "#0F766E", "#7C3AED", "#BE123C", "#B45309"}
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="128" height="42" viewBox="0 0 128 42">`)
	b.WriteString(`<rect width="128" height="42" rx="10" fill="#F1F5F9"/>`)
	for i := 0; i < 4; i++ {
		x1 := randInt(25)
		y1 := randInt(42)
		x2 := 100 + randInt(28)
		y2 := randInt(42)
		col := palette[randInt(len(palette))]
		fmt.Fprintf(&b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="%s" stroke-opacity="0.28" stroke-width="1.5"/>`, x1, y1, x2, y2, col)
	}
	for i := 0; i < 18; i++ {
		cx := randInt(128)
		cy := randInt(42)
		col := palette[randInt(len(palette))]
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="1.2" fill="%s" fill-opacity="0.35"/>`, cx, cy, col)
	}
	for i, ch := range code {
		x := 18 + i*26 + randInt(5)
		y := 28 + randInt(6) - 3
		rot := randInt(31) - 15
		col := palette[randInt(len(palette))]
		fmt.Fprintf(&b, `<text x="%d" y="%d" fill="%s" font-family="ui-monospace,Menlo,Consolas,monospace" font-size="22" font-weight="700" transform="rotate(%d %d %d)">%c</text>`, x, y, col, rot, x, y, ch)
	}
	b.WriteString(`</svg>`)
	return b.String()
}
