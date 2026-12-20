package updater

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"
)

func client(limit time.Duration) *http.Client {
	return &http.Client{Timeout: limit, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 6 || r.URL.Scheme != "https" || r.URL.User != nil {
			return fmt.Errorf("重定向无效")
		}
		host := r.URL.Host
		if via[0].URL.Host == "gitee.com" {
			if host == "raw.giteeusercontent.com" && r.URL.Path == "/yueguang145/mooncast-endpoints/raw/master/server_packages.json" && via[0].URL.Path == r.URL.Path {
				return nil
			}
			if host == "gitee.com" || host == "foruda.gitee.com" {
				return nil
			}
		} else {
			switch host {
			case "github.com", "api.github.com", "raw.githubusercontent.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "ghfast.top", "gh-proxy.com":
				return nil
			}
		}
		return fmt.Errorf("不受信的重定向")
	}}
}
func get(ctx context.Context, u string, max int64) ([]byte, error) {
	r, e := http.NewRequestWithContext(ctx, "GET", u, nil)
	if e != nil {
		return nil, e
	}
	resp, e := client(9 * time.Second).Do(r)
	if e != nil {
		return nil, fmt.Errorf("发布源连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("附件不可用 HTTP %d", resp.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if e != nil || int64(len(b)) > max {
		return nil, fmt.Errorf("响应异常")
	}
	return b, nil
}
func releaseRoot(n NodeInfo) string {
	if n.ID == "gitee" {
		return n.WebPrefix + "/releases"
	}
	return n.WebPrefix + "/xiaohui1/mooncast/releases"
}
func discover(ctx context.Context, n NodeInfo) (PackageIndex, error) {
	var p PackageIndex
	path := "/xiaohui1/mooncast/updates/packages.json"
	if n.ID == "gitee" {
		path = "/server_packages.json"
	}
	b, e := get(ctx, fmt.Sprintf("%s%s?t=%d", n.RawPrefix, path, time.Now().Unix()), 2<<20)
	if e == nil && json.Unmarshal(b, &p) == nil && validVersion.MatchString(p.LatestVersion) {
		return p, nil
	}
	if n.ID == "gitee" {
		return PackageIndex{}, fmt.Errorf("Gitee 索引不可用，请重试或切换线路")
	}
	b, e = get(ctx, "https://api.github.com/repos/xiaohui1/mooncast/releases/latest", 2<<20)
	var rel struct {
		Tag       string `json:"tag_name"`
		Body      string
		Published string `json:"published_at"`
		Assets    []struct {
			Name string
			Size int64
			URL  string `json:"browser_download_url"`
		}
	}
	if e != nil || json.Unmarshal(b, &rel) != nil {
		return PackageIndex{}, fmt.Errorf("GitHub 发布信息不可用")
	}
	v := strings.TrimPrefix(rel.Tag, "v")
	if !validVersion.MatchString(v) {
		return PackageIndex{}, fmt.Errorf("发布版本无效")
	}
	p = PackageIndex{LatestVersion: v, PublishedAt: rel.Published, Notes: rel.Body}
	p.Assets = map[string]struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}{}
	sums := map[string]string{}
	for _, a := range rel.Assets {
		if a.Name == "SHA256SUMS" && a.URL != "" {
			if raw, err := get(ctx, rewriteReleaseURL(a.URL, n), 64<<10); err == nil {
				for _, line := range strings.Split(string(raw), "\n") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && validSHA.MatchString(strings.ToLower(fields[0])) {
						sums[fields[len(fields)-1]] = strings.ToLower(fields[0])
					}
				}
			}
		}
	}
	for _, a := range rel.Assets {
		for _, k := range []string{"linux-amd64", "linux-arm64"} {
			if a.Name == "mooncast-v"+v+"-"+k+".tar.gz" {
				f := p.Assets[k]
				f.Name = a.Name
				f.Size = a.Size
				f.URL = a.URL
				f.SHA256 = sums[a.Name]
				p.Assets[k] = f
			}
		}
	}
	return p, nil
}
func checkNode(ctx context.Context, n NodeInfo) (*CheckResult, error) {
	p, e := discover(ctx, n)
	if e != nil {
		return nil, e
	}
	v, k := p.LatestVersion, archAssetKey()
	a := p.Assets[k]
	sha := strings.ToLower(strings.TrimSpace(a.SHA256))
	mode := "binary"
	if isDocker() {
		mode = "docker"
	}
	c := &CheckResult{
		CurrentVersion: Version,
		Commit:         Commit,
		LatestVersion:  v,
		HasUpdate:      compareSemver(Version, v) < 0,
		PublishedAt:    p.PublishedAt,
		Notes:          p.Notes,
		ReleaseURL:     ReleasePageURL + "/tag/v" + v,
		AssetName:      a.Name,
		AssetSize:      a.Size,
		DownloadURL:    rewriteReleaseURL(a.URL, n),
		ExpectedSHA256: sha,
		DeployMode:     mode,
		SelectedNode:   n.Name,
	}
	if b, e := base64.StdEncoding.DecodeString(BuildNotes); e == nil {
		c.CurrentNotes = string(b)
	}
	switch {
	case !validSHA.MatchString(sha):
		c.Status = "missing_sha256"
		c.Reason = "missing_sha256"
	case a.Name == "" || a.Size <= 0:
		c.Status = "invalid"
		c.Reason = "invalid_asset"
	default:
		if _, err := url.ParseRequestURI(c.DownloadURL); err != nil {
			c.Status = "invalid"
			c.Reason = "invalid_url"
		} else {
			c.Status = "verified"
			c.CanApply = c.HasUpdate && mode == "binary" && runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
		}
	}
	return c, nil
}
func CheckUpdate(ctx context.Context, preferred string) (*CheckResult, error) {
	if preferred == "" || preferred == "auto" {
		c, e := checkNode(ctx, defaultNodes[0])
		if e == nil {
			return c, nil
		}
		return checkNode(ctx, pickFallbackGitHubNode(ctx, preferred))
	}
	for _, n := range defaultNodes {
		if n.ID == preferred {
			return checkNode(ctx, n)
		}
	}
	return nil, fmt.Errorf("未知更新线路")
}
