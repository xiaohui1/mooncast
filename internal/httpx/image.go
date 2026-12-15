package httpx

import (
	"bytes"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var reDoubanImgHost = regexp.MustCompile(`(?i)^img\d+\.doubanio\.com$`)

var doubanMirrorHosts = []string{
	"img1.doubanio.com",
	"img2.doubanio.com",
	"img3.doubanio.com",
	"img9.doubanio.com",
}

// DetectImageContentType 识别常见图片二进制格式并返回标准 MIME 类型。
func DetectImageContentType(data []byte) string {
	if len(data) < 12 {
		return ""
	}
	trimmed := bytes.TrimSpace(data[:min(len(data), 64)])
	if len(trimmed) == 0 || trimmed[0] == '<' || trimmed[0] == '{' {
		return ""
	}
	switch {
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "image/png"
	case len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	case len(data) >= 2 && data[0] == 'B' && data[1] == 'M':
		return "image/bmp"
	case len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) &&
		(bytes.Equal(data[8:12], []byte("avif")) || bytes.Equal(data[8:12], []byte("avis")) ||
			bytes.Equal(data[8:12], []byte("heic")) || bytes.Equal(data[8:12], []byte("mif1"))):
		return "image/avif"
	}
	ct := http.DetectContentType(data)
	switch ct {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp", "image/x-icon":
		return ct
	default:
		return ""
	}
}

// IsValidImageBytes 判断字节切片是否为真实有效图片，绝不放行 HTML/JS 防爬页或空响应。
func IsValidImageBytes(data []byte) bool {
	return DetectImageContentType(data) != ""
}

// IsValidImageFile 判断本地文件是否为真实有效图片文件。
func IsValidImageFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() < 12 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var buf [512]byte
	n, err := f.Read(buf[:])
	if err != nil || n < 12 {
		return false
	}
	return IsValidImageBytes(buf[:n])
}

// IsPoisonedWebFile 判断本地文件是否为空文件或被防爬 HTML/JS/JSON 污染的脏文件。
func IsPoisonedWebFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()

	var buf [512]byte
	n, err := f.Read(buf[:])
	if err != nil || n <= 0 {
		return true
	}
	head := buf[:n]
	trimmed := bytes.TrimSpace(head)
	if len(trimmed) == 0 || trimmed[0] == '<' || trimmed[0] == '{' {
		return true
	}
	return bytes.Contains(head, []byte("EO_Bot_Ssid"))
}

// PurgeInvalidPosterFiles 扫描目录并清除所有非有效图片的脏缓存文件。
func PurgeInvalidPosterFiles(dir string) int {
	if strings.TrimSpace(dir) == "" {
		return 0
	}
	removed := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d == nil || d.IsDir() {
			return nil
		}
		if !IsValidImageFile(path) {
			if err := os.Remove(path); err == nil {
				removed++
			}
		}
		return nil
	})
	return removed
}

// WriteFileAtomic 通过同目录临时文件原子写入落盘，避免并发读取看到半截文件。
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// IsDoubanPosterHost 判断主机名是否属于豆瓣海报域名（doubanio.com）。
func IsDoubanPosterHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "doubanio.com" || strings.HasSuffix(h, ".doubanio.com")
}

// DoubanPosterCandidates 生成豆瓣海报抓图候选地址列表：原始域名优先，随后轮询镜像节点避开单节点拦截。
func DoubanPosterCandidates(rawURL string) []string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return []string{trimmed}
	}
	candidates := []string{u.String()}
	origHost := strings.ToLower(u.Hostname())
	if !reDoubanImgHost.MatchString(origHost) {
		return candidates
	}
	port := u.Port()
	for _, mirror := range doubanMirrorHosts {
		if mirror == origHost {
			continue
		}
		cloned := *u
		if port != "" {
			cloned.Host = mirror + ":" + port
		} else {
			cloned.Host = mirror
		}
		candidates = append(candidates, cloned.String())
	}
	return candidates
}

// ApplyDoubanPosterHeaders 为豆瓣图片请求注入浏览器级请求头，降低边缘 WAF 拦截率。
func ApplyDoubanPosterHeaders(req *http.Request, ua, referer string) {
	if req == nil {
		return
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Sec-Fetch-Dest", "image")
	req.Header.Set("Sec-Fetch-Mode", "no-cors")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
}
