package fnmedia

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type EnvOptions struct {
	GOOS             string
	EUID             func() int
	IsContainer      func() bool
	IsFnOSHost       func() bool
	MainSockPath     string
	UpstreamSockPath string
	ProbeTimeout     time.Duration
	AllowCoexist     bool
}

func defaultEnvOptions(opts EnvOptions) EnvOptions {
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.EUID == nil {
		opts.EUID = os.Geteuid
	}
	if opts.IsContainer == nil {
		opts.IsContainer = defaultIsContainer
	}
	if opts.IsFnOSHost == nil {
		opts.IsFnOSHost = defaultIsFnOSHost
	}
	if opts.MainSockPath == "" {
		opts.MainSockPath = DefaultMainSock
	}
	if opts.UpstreamSockPath == "" {
		opts.UpstreamSockPath = DefaultUpstreamSock
	}
	if opts.ProbeTimeout == 0 {
		opts.ProbeTimeout = 800 * time.Millisecond
	}
	return opts
}

func defaultIsContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	data, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(data))
	for _, marker := range []string{"docker", "containerd", "kubepods", "podman"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func defaultIsFnOSHost() bool {
	if _, err := os.Stat("/etc/trim_release"); err == nil {
		return true
	}
	if _, err := os.Stat("/usr/trim"); err == nil {
		return true
	}
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(data))
	return strings.Contains(lower, "trim") || strings.Contains(lower, "fnos")
}

func isUnixSocket(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSocket != 0
}

func probeDirWritable(dir string) (bool, string) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false, fmt.Sprintf("Socket 目录 %s 不存在或不可访问", dir)
	}
	f, err := os.CreateTemp(dir, ".mooncast-fnmedia-write-*")
	if err != nil {
		return false, fmt.Sprintf("无权向 Socket 目录 %s 写入：%v", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true, ""
}

func dialTimeout(ctx context.Context) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 {
			return d
		}
		return time.Millisecond
	}
	return 800 * time.Millisecond
}

func probeUnixHTTP(ctx context.Context, sockPath, method, path string) (int, string, error) {
	dialer := net.Dialer{Timeout: dialTimeout(ctx)}
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return 0, "", err
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.0\r\nHost: localhost\r\nConnection: close\r\n\r\n", method, path); err != nil {
		return 0, "", err
	}

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	if err != nil {
		return 0, "", err
	}
	parts := strings.Fields(strings.TrimSpace(statusLine))
	if len(parts) < 2 {
		return 0, "", fmt.Errorf("无效 HTTP 状态行: %q", statusLine)
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, "", fmt.Errorf("无法解析 HTTP 状态码: %q", parts[1])
	}

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return code, "", err
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}

	body, err := io.ReadAll(io.LimitReader(reader, 4096))
	if err != nil {
		return code, "", err
	}
	return code, string(body), nil
}

func socketAlive(ctx context.Context, sockPath string) bool {
	_, _, err := probeUnixHTTP(ctx, sockPath, "GET", "/")
	return err == nil
}

func isThirdPartySocket(ctx context.Context, sockPath string) bool {
	code, body, err := probeUnixHTTP(ctx, sockPath, "GET", "/_ext/healthz")
	if err == nil && code == 200 && strings.Contains(strings.ToLower(body), `"ok"`) {
		return true
	}
	code, body, err = probeUnixHTTP(ctx, sockPath, "GET", "/v/__mitm__/health")
	if err == nil && code == 200 && strings.Contains(strings.ToLower(body), "mitm") {
		return true
	}
	code, body, err = probeUnixHTTP(ctx, sockPath, "GET", "/v/api/ext/whoami")
	low := strings.ToLower(body)
	return err == nil && code == 200 && (strings.Contains(low, "ext") || strings.Contains(low, "hongguo") || strings.Contains(low, `"app"`))
}

func failReason(item CheckItem) string {
	switch item.Key {
	case "platform":
		return "运行环境不符合要求：" + item.Detail
	case "fnos_host":
		return "非飞牛 OS 环境：" + item.Detail
	case "privilege":
		return "运行权限不足：" + item.Detail
	case "socket_owner":
		return item.Detail
	default:
		if item.Detail != "" {
			return item.Detail
		}
		return "飞牛影视环境检测未通过"
	}
}

func finalizeReport(report EnvReport) EnvReport {
	allNonFail := true
	for _, item := range report.Checks {
		if item.Status == StatusFail {
			allNonFail = false
			break
		}
	}

	ownerOK := report.Owner == "official" || report.Owner == "mooncast" || report.Owner == "third_party_coexist"
	report.Supported = allNonFail && ownerOK
	report.CanEnable = report.Supported

	if report.CanEnable {
		report.Reason = ""
		return report
	}

	if report.Reason == "" {
		for _, item := range report.Checks {
			if item.Status == StatusFail {
				report.Reason = failReason(item)
				break
			}
		}
	}
	if report.Reason == "" && !ownerOK {
		report.Reason = "未检测到可接管的飞牛影视官方 Socket"
	}
	return report
}

// DetectEnv performs the 4-stage fnOS eligibility & safety gate check.
func DetectEnv(ctx context.Context, opts EnvOptions) EnvReport {
	opts = defaultEnvOptions(opts)
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.ProbeTimeout*5)
		defer cancel()
	}

	report := EnvReport{Owner: "none"}

	// Check 1: platform & non-container
	platformItem := CheckItem{
		Key:   "platform",
		Label: "环境识别",
	}
	if opts.GOOS != "linux" {
		platformItem.Status = StatusFail
		platformItem.Detail = fmt.Sprintf("当前系统为 %s，仅支持飞牛 fnOS（Linux 宿主机）", opts.GOOS)
	} else if opts.IsContainer() {
		platformItem.Status = StatusFail
		platformItem.Detail = "检测到 Docker/容器隔离环境，无法直接接管宿主机飞牛影视 Socket"
	} else {
		platformItem.Status = StatusOK
		platformItem.Detail = "Linux 宿主机（非容器隔离环境）"
	}
	report.Checks = append(report.Checks, platformItem)

	// Check 2: privilege (root)
	privItem := CheckItem{
		Key:   "privilege",
		Label: "运行身份",
	}
	if platformItem.Status == StatusFail {
		privItem.Status = StatusWarn
		privItem.Detail = "前置平台校验未通过，跳过权限写入探测"
	} else if uid := opts.EUID(); uid != 0 {
		privItem.Status = StatusFail
		privItem.Detail = fmt.Sprintf("当前运行身份非 root（uid=%d），无权接管 %s", uid, opts.MainSockPath)
	} else {
		sockDir := filepath.Dir(opts.MainSockPath)
		ok, detail := probeDirWritable(sockDir)
		if !ok {
			privItem.Status = StatusFail
			privItem.Detail = detail
		} else {
			privItem.Status = StatusOK
			privItem.Detail = "root"
		}
	}
	report.Checks = append(report.Checks, privItem)

	mainIsSock := isUnixSocket(opts.MainSockPath)
	upstreamIsSock := isUnixSocket(opts.UpstreamSockPath)

	// Check 3: fnOS host + official socket location
	hostItem := CheckItem{
		Key:   "fnos_host",
		Label: "定位官方 socket",
	}
	if platformItem.Status == StatusFail {
		hostItem.Status = StatusFail
		hostItem.Detail = "非飞牛 fnOS 环境，禁止开启接管"
	} else if !opts.IsFnOSHost() {
		hostItem.Status = StatusFail
		hostItem.Detail = "未检测到飞牛 fnOS 系统特征（/etc/trim_release、/usr/trim 或 /etc/os-release）"
	} else if !mainIsSock && !upstreamIsSock {
		hostItem.Status = StatusFail
		hostItem.Detail = fmt.Sprintf("未找到飞牛影视官方 socket（%s）", opts.MainSockPath)
	} else {
		hostItem.Status = StatusOK
		hostItem.Detail = fmt.Sprintf("%s（配置路径）", opts.MainSockPath)
	}
	report.Checks = append(report.Checks, hostItem)

	// Stop before probing socket if platform / host / privilege already failed.
	if platformItem.Status == StatusFail || hostItem.Status == StatusFail || privItem.Status == StatusFail {
		return finalizeReport(report)
	}

	// Check 4: socket ownership & third-party conflict probe
	ownerItem := CheckItem{
		Key:   "socket_owner",
		Label: "socket 归属",
	}
	withProbeTimeout := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, opts.ProbeTimeout)
	}

	if mainIsSock {
		pCtx, pCancel := withProbeTimeout()
		code, body, err := probeUnixHTTP(pCtx, opts.MainSockPath, "GET", "/_mooncast/healthz")
		pCancel()
		if err == nil && code == 200 && strings.Contains(strings.ToLower(body), "mooncast") {
			report.Owner = "mooncast"
			ownerItem.Status = StatusOK
			ownerItem.Detail = "MoonCast 自己（接管中）"
		} else {
			tpCtx, tpCancel := withProbeTimeout()
			thirdParty := isThirdPartySocket(tpCtx, opts.MainSockPath)
			tpCancel()
			if thirdParty {
				if opts.AllowCoexist {
					report.Owner = "third_party_coexist"
					ownerItem.Status = StatusWarn
					ownerItem.Detail = "检测到上游扩展（如红果短剧），已开启单链共存串联模式（MoonCast → 上游扩展 → 飞牛官方）"
				} else {
					report.Owner = "third_party"
					ownerItem.Status = StatusFail
					ownerItem.Detail = "已被其他第三方飞牛影视插件占用，请开启「红果单链共存」或停用冲突插件后再开启"
				}
			} else {
				aCtx, aCancel := withProbeTimeout()
				alive := socketAlive(aCtx, opts.MainSockPath)
				aCancel()
				if alive {
					report.Owner = "official"
					ownerItem.Status = StatusOK
					ownerItem.Detail = "飞牛影视官方原版（可安全接管）"
				} else {
					uCtx, uCancel := withProbeTimeout()
					upAlive := upstreamIsSock && socketAlive(uCtx, opts.UpstreamSockPath)
					uCancel()
					if upAlive {
						report.Owner = "official"
						ownerItem.Status = StatusWarn
						ownerItem.Detail = "主 Socket 无响应，但暂存的官方 Socket 存活（可尝试重新接管或还原）"
					} else {
						ownerItem.Status = StatusFail
						ownerItem.Detail = "官方 Socket 无响应，请确认飞牛影视服务已启动"
					}
				}
			}
		}
	} else {
		uCtx, uCancel := withProbeTimeout()
		upAlive := upstreamIsSock && socketAlive(uCtx, opts.UpstreamSockPath)
		uCancel()
		if upAlive {
			report.Owner = "official"
			ownerItem.Status = StatusWarn
			ownerItem.Detail = "主 Socket 缺失但官方暂存 Socket 存活（可恢复）"
		} else {
			ownerItem.Status = StatusFail
			ownerItem.Detail = "主 Socket 不存在且暂存 Socket 无响应"
		}
	}
	report.Checks = append(report.Checks, ownerItem)

	// Informational Check 5: upstream staging socket status
	upItem := CheckItem{
		Key:   "upstream_sock",
		Label: "暂存 socket",
	}
	if upstreamIsSock {
		upItem.Status = StatusOK
		upItem.Detail = fmt.Sprintf("官方 socket 已暂存于 %s，关闭或退出时自动还原", opts.UpstreamSockPath)
	} else {
		upItem.Status = StatusOK
		upItem.Detail = fmt.Sprintf("未接管状态（开启后官方 socket 将安全暂存于 %s）", opts.UpstreamSockPath)
	}
	report.Checks = append(report.Checks, upItem)

	return finalizeReport(report)
}
