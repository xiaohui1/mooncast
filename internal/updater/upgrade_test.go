package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type localMirror func(*http.Request) (*http.Response, error)

func (m localMirror) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func sha256Hex(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func TestSHA256RequiredBoundaries(t *testing.T) {
	// 1. Empty or invalid SHA-256 must never skip verification.
	if _, _, err := Start(Request{Node: "gitee", Target: "1.6.6", ExpectedSHA256: ""}); err == nil {
		t.Fatal("Start accepted empty sha256")
	}
	if _, _, err := Start(Request{Node: "gitee", Target: "1.6.6", ExpectedSHA256: "not-a-sha256"}); err == nil {
		t.Fatal("Start accepted invalid sha256")
	}

	j := &job{}
	if err := j.download(context.Background(), &CheckResult{AssetSize: 10, ExpectedSHA256: ""}, filepath.Join(t.TempDir(), "pkg")); err == nil {
		t.Fatal("download skipped empty sha256")
	}

	// 2. CheckUpdate with missing sha256 in index must disallow CanApply.
	oldTransport := http.DefaultTransport
	http.DefaultTransport = localMirror(func(r *http.Request) (*http.Response, error) {
		idx, _ := json.Marshal(map[string]any{
			"latest_version": "9.9.9",
			"notes":          "## v9.9.9\n\n- test",
			"assets": map[string]any{
				archAssetKey(): map[string]any{
					"name":   "mooncast-v9.9.9-" + archAssetKey() + ".tar.gz",
					"size":   1234,
					"url":    "https://gitee.com/yueguang145/mooncast-endpoints/releases/download/v9.9.9/pkg.tar.gz",
					"sha256": "",
				},
			},
		})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(idx)), Header: http.Header{}}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	chk, err := CheckUpdate(context.Background(), "gitee")
	if err != nil {
		t.Fatalf("CheckUpdate failed: %v", err)
	}
	if chk.CanApply || chk.Status != "missing_sha256" {
		t.Fatalf("expected CanApply=false & Status=missing_sha256, got CanApply=%v Status=%s", chk.CanApply, chk.Status)
	}
}

func TestGiteeUpgradeLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" || isDocker() {
		t.Skip("requires native Linux")
	}
	if os.Getenv("MC_ISOLATED_UPGRADE") != "yes" {
		dir := t.TempDir()
		p := filepath.Join(dir, "trial")
		exe, _ := os.Executable()
		b, e := os.ReadFile(exe)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(p, b, 0700); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, p, "-test.run=^TestGiteeUpgradeLifecycle$", "-test.v")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "MC_ISOLATED_UPGRADE=yes", "MOONCAST_DATA="+dir)
		out, e := cmd.CombinedOutput()
		if e != nil || !bytes.Contains(out, []byte("restart verified")) {
			t.Fatalf("%v %s", e, out)
		}
		t.Log(string(out))
		return
	}
	exe, _ := os.Executable()
	if filepath.Base(exe) != "trial" || filepath.Dir(exe) != os.Getenv("MOONCAST_DATA") {
		t.Fatal("isolation")
	}
	if _, e := os.Stat(exe + ".bak"); e == nil {
		Version = "1.6.6-beta"
		if Current().Stage != "success" {
			t.Fatal("restart state")
		}
		t.Log("restart verified")
		return
	}
	bin, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if e = tw.WriteHeader(&tar.Header{Name: "mooncast", Mode: 0755, Size: int64(len(bin))}); e != nil {
		t.Fatal(e)
	}
	_, _ = tw.Write(bin)
	_ = tw.Close()
	_ = gz.Close()

	Version = "1.6.5-beta"
	targetVer := "1.6.6-beta"
	pkgSHA := sha256Hex(buf.Bytes())
	assets := map[string]any{}
	for _, k := range []string{"linux-amd64", "linux-arm64"} {
		name := "mooncast-v" + targetVer + "-" + k + ".tar.gz"
		assets[k] = map[string]any{
			"name":   name,
			"size":   buf.Len(),
			"sha256": pkgSHA,
			"url":    releaseRoot(defaultNodes[0]) + "/download/v" + targetVer + "/" + name,
		}
	}
	index, _ := json.Marshal(map[string]any{"latest_version": targetVer, "notes": "## v1.6.6-beta\n\n- test", "assets": assets})
	http.DefaultTransport = localMirror(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "gitee.com" {
			return nil, fmt.Errorf("unexpected outbound host")
		}
		data := index
		if strings.HasSuffix(r.URL.Path, ".tar.gz") {
			data = buf.Bytes()
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: -1, Header: http.Header{}}, nil
	})
	c, e := CheckUpdate(context.Background(), "gitee")
	if e != nil || !c.CanApply || c.ExpectedSHA256 != pkgSHA {
		t.Fatalf("%+v %v", c, e)
	}
	req := Request{Node: "gitee", Target: targetVer, ExpectedSHA256: c.ExpectedSHA256}
	s, done, e := Start(req)
	if e != nil {
		t.Fatal(e)
	}
	if again, _, e := Start(req); e != nil || again.ID != s.ID {
		t.Fatal("duplicate job")
	}
	req.ExpectedSHA256 = sha256Hex(nil)
	if _, _, e = Start(req); e == nil {
		t.Fatal("conflicting job")
	}
	<-done
	s = Current()
	t.Log(s.Stage, s.Bytes, s.Total, s.Logs)
	if s.Stage != "restarting" || s.Bytes != int64(buf.Len()) {
		t.Fatal(s)
	}
	time.Sleep(4 * time.Second)
	t.Fatal("no restart")
}
