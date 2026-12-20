package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func (j *job) download(parent context.Context, c *CheckResult, path string) error {
	wantSHA := strings.ToLower(strings.TrimSpace(c.ExpectedSHA256))
	if !validSHA.MatchString(wantSHA) || c.AssetSize <= 0 {
		return fmt.Errorf("缺少安装包 SHA-256 校验值或文件大小无效，拒绝跳过校验")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	j.begin(c)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if j.snapshot().Idle >= 30 {
					cancel()
					return
				}
			}
		}
	}()
	req, e := http.NewRequestWithContext(ctx, "GET", c.DownloadURL, nil)
	if e != nil {
		return fmt.Errorf("下载地址无效")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, e := client(0).Do(req)
	if e != nil {
		return fmt.Errorf("无法连接更新节点")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength >= 0 && resp.ContentLength != c.AssetSize {
		return fmt.Errorf("下载响应状态或文件长度异常")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h, j), io.LimitReader(resp.Body, c.AssetSize+1))
	closeErr := f.Close()
	if e != nil || closeErr != nil || n != c.AssetSize {
		return fmt.Errorf("下载中断或大小不符")
	}
	j.stage("verifying", "下载结束，正在校验 SHA-256", "")
	if fmt.Sprintf("%x", h.Sum(nil)) != wantSHA {
		return fmt.Errorf("安装包 SHA-256 不符")
	}
	return nil
}
func extract(path, dest string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	gz, e := gzip.NewReader(f)
	if e != nil {
		return e
	}
	defer gz.Close()
	lim := &io.LimitedReader{R: gz, N: 512 << 20}
	tr := tar.NewReader(lim)
	hdr, e := tr.Next()
	if e != nil || hdr.Typeflag != tar.TypeReg || hdr.Name != "mooncast" && hdr.Name != "mooncast-linux-"+runtime.GOARCH || hdr.Size <= 0 || hdr.Size > 500<<20 {
		return fmt.Errorf("安装包入口异常")
	}
	out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if e != nil {
		return e
	}
	n, e := io.Copy(out, tr)
	if e == nil {
		e = out.Sync()
	}
	ce := out.Close()
	if e != nil || ce != nil || n != hdr.Size {
		return fmt.Errorf("解压写入失败")
	}
	if _, e = tr.Next(); e != io.EOF {
		return fmt.Errorf("安装包包含额外文件")
	}
	if _, e = io.Copy(io.Discard, lim); e != nil || lim.N == 0 {
		return fmt.Errorf("压缩流损坏或超限")
	}
	return nil
}
func (j *job) run(ctx context.Context) error {
	r := j.req
	c, e := CheckUpdate(ctx, r.Node)
	if e != nil {
		return e
	}
	matches := func(c *CheckResult) bool {
		return c.CanApply && c.LatestVersion == r.Target && strings.EqualFold(c.ExpectedSHA256, r.ExpectedSHA256)
	}
	if !matches(c) {
		j.stage("checking", "拒绝安装 "+c.Reason, "")
		return fmt.Errorf("SHA-256 校验信息无效或目标版本已变化，请重新检查")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	exe, e = filepath.EvalSymlinks(exe)
	if e != nil {
		return e
	}
	tmp, e := os.MkdirTemp(filepath.Dir(exe), ".mooncast-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, "package")
	next := filepath.Join(tmp, "mooncast")
	e = j.download(ctx, c, archive)
	if e != nil && (r.Node == "auto" || r.Node == "") {
		for _, n := range defaultNodes {
			if n.Name == c.SelectedNode || ctx.Err() != nil {
				continue
			}
			alt, err := checkNode(ctx, n)
			if err != nil || !matches(alt) {
				continue
			}
			j.stage("connecting", "切换至同版已验证节点", "")
			if e = j.download(ctx, alt, archive); e == nil {
				break
			}
		}
	}
	if e != nil {
		return e
	}
	j.stage("installing", "安装包大小和 SHA-256 校验通过，正在解压", "")
	if e = extract(archive, next); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = j.record(); e != nil {
		return e
	}
	// Link first so the running path is never missing during the swap.
	old := filepath.Join(tmp, "previous")
	if e = os.Link(exe, old); e != nil {
		return e
	}
	if e = os.Rename(old, exe+".bak"); e != nil {
		return e
	}
	if e = os.Rename(next, exe); e != nil {
		return e
	}
	j.stage("restarting", "替换完成，等待服务重启", "")
	go func() {
		time.Sleep(time.Second)
		if e := syscall.Exec(exe, os.Args, os.Environ()); e != nil {
			msg := "重启失败，已恢复原文件"
			if os.Rename(exe+".bak", exe) != nil {
				msg = "重启失败，请从 .bak 恢复"
			}
			j.stage("failed", msg, "restart_failed")
			_ = j.record()
		}
	}()
	return nil
}
