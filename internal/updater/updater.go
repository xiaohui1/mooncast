package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	Version = "1.3.0"
	Commit  = "local"
)

const (
	RepoOwner      = "xiaohui1"
	RepoName       = "mooncast"
	ReleasePageURL = "https://github.com/xiaohui1/mooncast/releases"
)

type NodeInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	RawPrefix string `json:"-"`
	WebPrefix string `json:"-"`
	LatencyMs int64  `json:"latency_ms"`
	OK        bool   `json:"ok"`
}

var defaultNodes = []NodeInfo{
	{ID: "gitee", Name: "Gitee 国内高速源（推荐）", RawPrefix: "https://gitee.com/yueguang145/mooncast-endpoints/raw/master", WebPrefix: "https://gitee.com/yueguang145/mooncast-endpoints"},
	{ID: "direct", Name: "GitHub 官方直连", RawPrefix: "https://raw.githubusercontent.com", WebPrefix: "https://github.com"},
	{ID: "ghfast", Name: "加速节点 1 (ghfast.top)", RawPrefix: "https://ghfast.top/https://raw.githubusercontent.com", WebPrefix: "https://ghfast.top/https://github.com"},
	{ID: "ghproxy", Name: "加速节点 2 (gh-proxy.com)", RawPrefix: "https://gh-proxy.com/https://raw.githubusercontent.com", WebPrefix: "https://gh-proxy.com/https://github.com"},
}

type PackageIndex struct {
	LatestVersion string `json:"latest_version"`
	PublishedAt   string `json:"published_at"`
	Notes         string `json:"notes"`
	ReleaseURL    string `json:"release_url"`
	Assets        map[string]struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	} `json:"assets"`
}

type CheckResult struct {
	CurrentVersion string `json:"current_version"`
	Commit         string `json:"commit"`
	LatestVersion  string `json:"latest_version"`
	HasUpdate      bool   `json:"has_update"`
	PublishedAt    string `json:"published_at"`
	Notes          string `json:"notes"`
	ReleaseURL     string `json:"release_url"`
	AssetName      string `json:"asset_name"`
	AssetSize      int64  `json:"asset_size"`
	DownloadURL    string `json:"download_url"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	DeployMode     string `json:"deploy_mode"`
	SelectedNode   string `json:"selected_node"`
}

func isDocker() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

func archAssetKey() string {
	if runtime.GOARCH == "arm64" {
		return "linux-arm64"
	}
	return "linux-amd64"
}

func isMoonCastBinaryEntry(name string) bool {
	base := filepath.Base(name)
	return base == "mooncast" || strings.HasPrefix(base, "mooncast-linux-")
}

func parseSemver(raw string) ([3]int, string) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	s = strings.SplitN(s, "+", 2)[0]
	var pre string
	if parts := strings.SplitN(s, "-", 2); len(parts) == 2 {
		s = parts[0]
		pre = parts[1]
	}
	var core [3]int
	segs := strings.Split(s, ".")
	for i := 0; i < 3 && i < len(segs); i++ {
		core[i], _ = strconv.Atoi(segs[i])
	}
	return core, pre
}

func compareSemver(a, b string) int {
	coreA, preA := parseSemver(a)
	coreB, preB := parseSemver(b)
	for i := 0; i < 3; i++ {
		if coreA[i] < coreB[i] {
			return -1
		}
		if coreA[i] > coreB[i] {
			return 1
		}
	}
	if preA == preB {
		return 0
	}
	if preA == "" {
		return 1
	}
	if preB == "" {
		return -1
	}
	if c := strings.Compare(preA, preB); c < 0 {
		return -1
	} else if c > 0 {
		return 1
	}
	return 0
}

func ProbeNodes(ctx context.Context) []NodeInfo {
	out := make([]NodeInfo, len(defaultNodes))
	var wg sync.WaitGroup
	hc := &http.Client{Timeout: 4 * time.Second}
	for i, n := range defaultNodes {
		wg.Add(1)
		go func(idx int, node NodeInfo) {
			defer wg.Done()
			var u string
			if node.ID == "gitee" {
				u = node.RawPrefix + "/server_packages.json"
			} else {
				u = fmt.Sprintf("%s/%s/%s/updates/packages.json", node.RawPrefix, RepoOwner, RepoName)
			}
			t0 := time.Now()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			req.Header.Set("User-Agent", "MoonCast-Updater/1.0")
			resp, err := hc.Do(req)
			if err != nil {
				node.LatencyMs = -1
				node.OK = false
				out[idx] = node
				return
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
				node.LatencyMs = time.Since(t0).Milliseconds()
				node.OK = true
			} else {
				node.LatencyMs = -1
				node.OK = false
			}
			out[idx] = node
		}(i, n)
	}
	wg.Wait()
	return out
}

func pickNode(ctx context.Context, preferred string) NodeInfo {
	if preferred != "" && preferred != "auto" {
		for _, n := range defaultNodes {
			if n.ID == preferred {
				return n
			}
		}
	}
	probed := ProbeNodes(ctx)
	for i := range probed {
		if probed[i].ID == "gitee" && probed[i].OK {
			return probed[i]
		}
	}
	var best *NodeInfo
	for i := range probed {
		if probed[i].OK && (best == nil || probed[i].LatencyMs < best.LatencyMs) {
			best = &probed[i]
		}
	}
	if best != nil {
		return *best
	}
	return defaultNodes[0]
}

func pickFallbackGitHubNode(ctx context.Context, preferred string) NodeInfo {
	if preferred != "" && preferred != "auto" && preferred != "gitee" {
		for _, n := range defaultNodes {
			if n.ID == preferred {
				return n
			}
		}
	}
	probed := ProbeNodes(ctx)
	var best *NodeInfo
	for i := range probed {
		if probed[i].ID == "gitee" {
			continue
		}
		if probed[i].OK && (best == nil || probed[i].LatencyMs < best.LatencyMs) {
			best = &probed[i]
		}
	}
	if best != nil {
		return *best
	}
	for _, n := range defaultNodes {
		if n.ID != "gitee" {
			return n
		}
	}
	return defaultNodes[0]
}

func rewriteReleaseURL(rawURL string, node NodeInfo) string {
	if node.ID == "direct" || node.ID == "gitee" || rawURL == "" {
		return rawURL
	}
	if strings.HasPrefix(rawURL, "https://github.com/") {
		return node.WebPrefix + strings.TrimPrefix(rawURL, "https://github.com")
	}
	return rawURL
}

func CheckUpdate(ctx context.Context, preferredNode string) (*CheckResult, error) {
	node := pickNode(ctx, preferredNode)
	hc := &http.Client{Timeout: 8 * time.Second}
	mode := "binary"
	if isDocker() {
		mode = "docker"
	}

	if node.ID == "gitee" {
		idxURL := fmt.Sprintf("%s/server_packages.json?t=%d", node.RawPrefix, time.Now().Unix())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, idxURL, nil)
		req.Header.Set("User-Agent", "MoonCast-Updater/1.0")
		resp, err := hc.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			var pkg PackageIndex
			if derr := json.NewDecoder(resp.Body).Decode(&pkg); derr == nil && pkg.LatestVersion != "" {
				key := archAssetKey()
				asset := pkg.Assets[key]
				relURL := pkg.ReleaseURL
				if relURL == "" {
					relURL = ReleasePageURL
				}
				return &CheckResult{
					CurrentVersion: Version,
					Commit:         Commit,
					LatestVersion:  pkg.LatestVersion,
					HasUpdate:      compareSemver(Version, pkg.LatestVersion) < 0,
					PublishedAt:    pkg.PublishedAt,
					Notes:          pkg.Notes,
					ReleaseURL:     relURL,
					AssetName:      asset.Name,
					AssetSize:      asset.Size,
					DownloadURL:    rewriteReleaseURL(asset.URL, node),
					ExpectedSHA256: asset.SHA256,
					DeployMode:     mode,
					SelectedNode:   node.Name,
				}, nil
			}
		} else if resp != nil {
			resp.Body.Close()
		}
		node = pickFallbackGitHubNode(ctx, preferredNode)
	}

	idxURL := fmt.Sprintf("%s/%s/%s/updates/packages.json?t=%d", node.RawPrefix, RepoOwner, RepoName, time.Now().Unix())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, idxURL, nil)
	req.Header.Set("User-Agent", "MoonCast-Updater/1.0")
	resp, err := hc.Do(req)
	if err == nil && resp.StatusCode == http.StatusOK {
		defer resp.Body.Close()
		var pkg PackageIndex
		if derr := json.NewDecoder(resp.Body).Decode(&pkg); derr == nil && pkg.LatestVersion != "" {
			key := archAssetKey()
			asset := pkg.Assets[key]
			relURL := pkg.ReleaseURL
			if relURL == "" {
				relURL = ReleasePageURL
			}
			return &CheckResult{
				CurrentVersion: Version,
				Commit:         Commit,
				LatestVersion:  pkg.LatestVersion,
				HasUpdate:      compareSemver(Version, pkg.LatestVersion) < 0,
				PublishedAt:    pkg.PublishedAt,
				Notes:          pkg.Notes,
				ReleaseURL:     relURL,
				AssetName:      asset.Name,
				AssetSize:      asset.Size,
				DownloadURL:    rewriteReleaseURL(asset.URL, node),
				ExpectedSHA256: asset.SHA256,
				DeployMode:     mode,
				SelectedNode:   node.Name,
			}, nil
		}
	} else if resp != nil {
		resp.Body.Close()
	}

	// Fallback to GitHub Releases API
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", RepoOwner, RepoName)
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	req2.Header.Set("User-Agent", "MoonCast-Updater/1.0")
	resp2, err2 := hc.Do(req2)
	if err2 == nil && resp2.StatusCode == http.StatusOK {
		defer resp2.Body.Close()
		var rel struct {
			TagName     string `json:"tag_name"`
			PublishedAt string `json:"published_at"`
			Body        string `json:"body"`
			HTMLURL     string `json:"html_url"`
			Assets      []struct {
				Name               string `json:"name"`
				Size               int64  `json:"size"`
				BrowserDownloadURL string `json:"browser_download_url"`
			} `json:"assets"`
		}
		if json.NewDecoder(resp2.Body).Decode(&rel) == nil && rel.TagName != "" {
			ver := strings.TrimPrefix(strings.TrimPrefix(rel.TagName, "release-"), "v")
			key := archAssetKey()
			var aName, aURL string
			var aSize int64
			for _, a := range rel.Assets {
				if strings.Contains(a.Name, key) && strings.HasSuffix(a.Name, ".tar.gz") {
					aName = a.Name
					aURL = rewriteReleaseURL(a.BrowserDownloadURL, node)
					aSize = a.Size
					break
				}
			}
			return &CheckResult{
				CurrentVersion: Version,
				Commit:         Commit,
				LatestVersion:  ver,
				HasUpdate:      compareSemver(Version, ver) < 0,
				PublishedAt:    rel.PublishedAt,
				Notes:          rel.Body,
				ReleaseURL:     rel.HTMLURL,
				AssetName:      aName,
				AssetSize:      aSize,
				DownloadURL:    aURL,
				DeployMode:     mode,
				SelectedNode:   node.Name,
			}, nil
		}
	} else if resp2 != nil {
		resp2.Body.Close()
	}

	return &CheckResult{
		CurrentVersion: Version,
		Commit:         Commit,
		LatestVersion:  Version,
		HasUpdate:      false,
		Notes:          fmt.Sprintf("## 月映 · MoonCast v%s\n\n- 当前已是本地最新构建版本\n- 公开仓库发布页：%s", Version, ReleasePageURL),
		ReleaseURL:     ReleasePageURL,
		DeployMode:     mode,
		SelectedNode:   node.Name,
	}, nil
}

func ApplyBinaryUpdate(ctx context.Context, preferredNode string) ([]string, string, error) {
	logs := []string{}
	chk, err := CheckUpdate(ctx, preferredNode)
	if err != nil {
		return logs, "", err
	}
	logs = append(logs, fmt.Sprintf("[update] 当前版本 v%s · 目标版本 v%s · 线路=%s", chk.CurrentVersion, chk.LatestVersion, chk.SelectedNode))
	if chk.DeployMode == "docker" {
		logs = append(logs, "[docker] 当前运行在 Docker 容器中，请在宿主机执行: ./scripts/auto-update.sh")
		return logs, chk.LatestVersion, fmt.Errorf("Docker 容器模式请使用宿主机 auto-update.sh 或 docker compose pull 更新")
	}
	if chk.DownloadURL == "" {
		return logs, chk.LatestVersion, fmt.Errorf("未找到适配 %s 架构的更新包", archAssetKey())
	}

	exePath, err := os.Executable()
	if err != nil {
		return logs, chk.LatestVersion, err
	}
	exePath, _ = filepath.EvalSymlinks(exePath)

	logs = append(logs, fmt.Sprintf("[download] 正在下载 %s ...", chk.AssetName))
	hc := &http.Client{Timeout: 120 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, chk.DownloadURL, nil)
	req.Header.Set("User-Agent", "MoonCast-Updater/1.0")
	resp, err := hc.Do(req)
	if err != nil {
		return logs, chk.LatestVersion, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return logs, chk.LatestVersion, fmt.Errorf("下载更新包失败: HTTP %d", resp.StatusCode)
	}

	tmpTar := exePath + ".tar.gz.tmp"
	fOut, err := os.OpenFile(tmpTar, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return logs, chk.LatestVersion, err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(fOut, h), resp.Body); err != nil {
		fOut.Close()
		os.Remove(tmpTar)
		return logs, chk.LatestVersion, err
	}
	fOut.Close()
	defer os.Remove(tmpTar)

	gotSHA := hex.EncodeToString(h.Sum(nil))
	if chk.ExpectedSHA256 != "" && !strings.EqualFold(gotSHA, chk.ExpectedSHA256) {
		return logs, chk.LatestVersion, fmt.Errorf("SHA256 校验失败: got=%s want=%s", gotSHA, chk.ExpectedSHA256)
	}
	logs = append(logs, fmt.Sprintf("[verify] SHA256 校验通过 (%s...)", gotSHA[:12]))

	fIn, err := os.Open(tmpTar)
	if err != nil {
		return logs, chk.LatestVersion, err
	}
	defer fIn.Close()
	gzr, err := gzip.NewReader(fIn)
	if err != nil {
		return logs, chk.LatestVersion, err
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	newBin := exePath + ".new"
	extracted := false
	for {
		hdr, terr := tr.Next()
		if terr == io.EOF {
			break
		}
		if terr != nil {
			return logs, chk.LatestVersion, terr
		}
		if hdr.Typeflag == tar.TypeReg && isMoonCastBinaryEntry(hdr.Name) {
			bf, berr := os.OpenFile(newBin, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if berr != nil {
				return logs, chk.LatestVersion, berr
			}
			if _, cerr := io.Copy(bf, tr); cerr != nil {
				bf.Close()
				os.Remove(newBin)
				return logs, chk.LatestVersion, cerr
			}
			bf.Close()
			extracted = true
			break
		}
	}
	if !extracted {
		return logs, chk.LatestVersion, fmt.Errorf("压缩包内未找到 mooncast 可执行文件")
	}

	bakBin := exePath + ".bak"
	_ = os.Remove(bakBin)
	if err := os.Rename(exePath, bakBin); err != nil {
		os.Remove(newBin)
		return logs, chk.LatestVersion, err
	}
	if err := os.Rename(newBin, exePath); err != nil {
		_ = os.Rename(bakBin, exePath)
		return logs, chk.LatestVersion, err
	}
	logs = append(logs, "[install] 二进制已原子替换，正在热重启服务...")

	go func() {
		time.Sleep(600 * time.Millisecond)
		_ = syscall.Exec(exePath, os.Args, os.Environ())
	}()

	return logs, chk.LatestVersion, nil
}