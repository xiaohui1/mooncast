package updater

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
)

func TestCompareSemver(t *testing.T) {
	tests := []struct {
		name string
		a    string
		b    string
		want int
	}{
		{"prerelease newer than previous patch", "1.6.3-beta", "1.6.2", 1},
		{"prerelease older than stable", "1.6.3-beta", "1.6.3", -1},
		{"stable newer than prerelease", "1.6.3", "1.6.3-beta", 1},
		{"prerelease lexical order", "1.6.3-beta.1", "1.6.3-beta.2", -1},
		{"equal stable", "1.6.3", "1.6.3", 0},
		{"older patch", "1.6.2", "1.6.3", -1},
		{"prefixes and build metadata ignored", " v1.6.3+build.42 ", "V1.6.3+meta", 0},
		{"prerelease with build metadata older than stable", "v1.6.3-beta+meta", "1.6.3", -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := compareSemver(tt.a, tt.b); got != tt.want {
				t.Fatalf("compareSemver(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestIsMoonCastBinaryEntry(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"bare mooncast", "mooncast", true},
		{"relative path", "./mooncast", true},
		{"nested path", "out/amd64/mooncast", true},
		{"linux amd64 tarball member", "mooncast-linux-amd64", true},
		{"linux arm64 tarball member", "mooncast-linux-arm64", true},
		{"readme", "README.md", false},
		{"fpk package", "mooncast.fpk", false},
		{"empty", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isMoonCastBinaryEntry(tt.in); got != tt.want {
				t.Fatalf("isMoonCastBinaryEntry(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestRewriteReleaseURL(t *testing.T) {
	giteeURL := "https://gitee.com/yueguang145/mooncast-endpoints/releases/download/v1.3.0/mooncast-linux-amd64.tar.gz"
	githubURL := "https://github.com/xiaohui1/mooncast/releases/download/v1.3.0/mooncast-linux-amd64.tar.gz"

	direct := defaultNodes[1]  // direct
	gitee := defaultNodes[0]   // gitee
	ghfast := defaultNodes[2]  // ghfast
	ghproxy := defaultNodes[3] // ghproxy

	t.Run("gitee URL never rewritten", func(t *testing.T) {
		for _, node := range []NodeInfo{gitee, direct, ghfast, ghproxy} {
			if got := rewriteReleaseURL(giteeURL, node); got != giteeURL {
				t.Fatalf("node %q rewrote gitee URL: got %q want %q", node.ID, got, giteeURL)
			}
		}
	})

	t.Run("github URL untouched for direct and gitee", func(t *testing.T) {
		for _, node := range []NodeInfo{direct, gitee} {
			if got := rewriteReleaseURL(githubURL, node); got != githubURL {
				t.Fatalf("node %q rewrote github URL: got %q want %q", node.ID, got, githubURL)
			}
		}
	})

	t.Run("github URL rewritten for ghfast", func(t *testing.T) {
		want := ghfast.WebPrefix + strings.TrimPrefix(githubURL, "https://github.com")
		if got := rewriteReleaseURL(githubURL, ghfast); got != want {
			t.Fatalf("ghfast: got %q want %q", got, want)
		}
	})

	t.Run("github URL rewritten for ghproxy", func(t *testing.T) {
		want := ghproxy.WebPrefix + strings.TrimPrefix(githubURL, "https://github.com")
		if got := rewriteReleaseURL(githubURL, ghproxy); got != want {
			t.Fatalf("ghproxy: got %q want %q", got, want)
		}
	})

	t.Run("empty URL unchanged", func(t *testing.T) {
		if got := rewriteReleaseURL("", ghfast); got != "" {
			t.Fatalf("empty URL rewritten to %q", got)
		}
	})
}

// giteePackagesTransport redirects gitee package-index requests to a local httptest.Server
// and short-circuits other updater probe hosts so tests stay offline.
type giteePackagesTransport struct {
	testServerURL string
	base          http.RoundTripper
}

func (tr *giteePackagesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Host, "gitee.com") && strings.Contains(req.URL.Path, "server_packages.json") {
		u, err := url.Parse(tr.testServerURL)
		if err != nil {
			return nil, err
		}
		req = req.Clone(req.Context())
		req.URL.Scheme = u.Scheme
		req.URL.Host = u.Host
		req.URL.Path = "/server_packages.json"
		req.URL.RawQuery = ""
		req.Host = u.Host
	}
	if strings.Contains(req.URL.Host, "github.com") ||
		strings.Contains(req.URL.Host, "ghfast.top") ||
		strings.Contains(req.URL.Host, "gh-proxy.com") ||
		strings.Contains(req.URL.Host, "api.github.com") {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Body:       http.NoBody,
			Header:     make(http.Header),
			Request:    req,
		}, nil
	}
	base := tr.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

func checkResultFromGiteePackage(pkg PackageIndex, node NodeInfo) *CheckResult {
	key := archAssetKey()
	asset := pkg.Assets[key]
	relURL := pkg.ReleaseURL
	if relURL == "" {
		relURL = ReleasePageURL
	}
	mode := "binary"
	if isDocker() {
		mode = "docker"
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
	}
}

func TestCheckUpdateFromGiteeServerPackages(t *testing.T) {
	key := archAssetKey()
	wantSHA := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	assetName := "mooncast-linux-amd64.tar.gz"
	if key == "linux-arm64" {
		assetName = "mooncast-linux-arm64.tar.gz"
	}
	giteeAssetURL := "https://gitee.com/yueguang145/mooncast-endpoints/releases/download/v1.4.0/" + assetName

	pkgIndex := PackageIndex{
		LatestVersion: "1.4.0",
		PublishedAt:   "2026-12-13T00:00:00Z",
		Notes:         "test release",
		ReleaseURL:    "https://gitee.com/yueguang145/mooncast-endpoints/releases/tag/v1.4.0",
		Assets: map[string]struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		}{
			key: {
				Name:   assetName,
				Size:   12345678,
				URL:    giteeAssetURL,
				SHA256: wantSHA,
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/server_packages.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(pkgIndex); err != nil {
			t.Errorf("encode package index: %v", err)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	t.Run("decode server_packages.json via http.Get", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/server_packages.json")
		if err != nil {
			t.Fatalf("http.Get: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		var got PackageIndex
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decode PackageIndex: %v", err)
		}
		if got.LatestVersion != "1.4.0" {
			t.Fatalf("LatestVersion = %q, want %q", got.LatestVersion, "1.4.0")
		}
		asset := got.Assets[key]
		if asset.Name != assetName {
			t.Fatalf("asset.Name = %q, want %q", asset.Name, assetName)
		}
		if asset.SHA256 != wantSHA {
			t.Fatalf("asset.SHA256 = %q, want %q", asset.SHA256, wantSHA)
		}
		if asset.URL != giteeAssetURL {
			t.Fatalf("asset.URL = %q, want %q", asset.URL, giteeAssetURL)
		}
	})

	t.Run("helper maps PackageIndex to CheckResult", func(t *testing.T) {
		oldVersion := Version
		Version = "1.3.0"
		t.Cleanup(func() { Version = oldVersion })

		node := defaultNodes[0]
		chk := checkResultFromGiteePackage(pkgIndex, node)

		if chk.LatestVersion != "1.4.0" {
			t.Fatalf("LatestVersion = %q, want %q", chk.LatestVersion, "1.4.0")
		}
		if !chk.HasUpdate {
			t.Fatalf("HasUpdate = false, want true (current %s < latest %s)", Version, chk.LatestVersion)
		}
		if chk.AssetName != assetName {
			t.Fatalf("AssetName = %q, want %q", chk.AssetName, assetName)
		}
		if chk.DownloadURL != giteeAssetURL {
			t.Fatalf("DownloadURL = %q, want %q (gitee URL must not be rewritten)", chk.DownloadURL, giteeAssetURL)
		}
		if chk.ExpectedSHA256 != wantSHA {
			t.Fatalf("ExpectedSHA256 = %q, want %q", chk.ExpectedSHA256, wantSHA)
		}
	})

	t.Run("CheckUpdate via gitee server_packages.json", func(t *testing.T) {
		oldVersion := Version
		Version = "1.3.0"
		t.Cleanup(func() { Version = oldVersion })

		oldTransport := http.DefaultTransport
		http.DefaultTransport = &giteePackagesTransport{testServerURL: srv.URL, base: oldTransport}
		t.Cleanup(func() { http.DefaultTransport = oldTransport })

		ctx := context.Background()
		chk, err := CheckUpdate(ctx, "gitee")
		if err != nil {
			t.Fatalf("CheckUpdate: %v", err)
		}

		if chk.LatestVersion != "1.4.0" {
			t.Fatalf("LatestVersion = %q, want %q", chk.LatestVersion, "1.4.0")
		}
		if !chk.HasUpdate {
			t.Fatalf("HasUpdate = false, want true")
		}
		if chk.AssetName != assetName {
			t.Fatalf("AssetName = %q, want %q", chk.AssetName, assetName)
		}
		if chk.DownloadURL != giteeAssetURL {
			t.Fatalf("DownloadURL = %q, want %q", chk.DownloadURL, giteeAssetURL)
		}
		if chk.ExpectedSHA256 != wantSHA {
			t.Fatalf("ExpectedSHA256 = %q, want %q", chk.ExpectedSHA256, wantSHA)
		}
		if chk.SelectedNode != defaultNodes[0].Name {
			t.Fatalf("SelectedNode = %q, want %q", chk.SelectedNode, defaultNodes[0].Name)
		}
		if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
			t.Logf("GOARCH=%s: archAssetKey()=%s", runtime.GOARCH, key)
		}
	})
}
