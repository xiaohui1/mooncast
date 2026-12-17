package fnos

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

type Status struct {
	HostKind     string `json:"host_kind"`
	LocalStatus  string `json:"local_status"`
	DetailStatus string `json:"detail_status"`
	Available    bool   `json:"available"`
	Reason       string `json:"reason"`
	DetailErr    string `json:"-"`
	LocalErr     string `json:"-"`
}

func DetectHost() string {
	if os.Getenv("TRIM_PKGVAR") != "" && os.Getenv("TRIM_APPDEST") != "" {
		return "fpk"
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return "container"
		}
	}
	info, _ := os.ReadFile("/etc/os-release")
	for _, line := range strings.Split(string(info), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok && (key == "ID" || key == "NAME") && strings.EqualFold(strings.Trim(value, "\"'"), "fnos") {
			return "fnos"
		}
	}
	if _, err := os.Stat("/etc/fnos-release"); err == nil {
		return "fnos"
	}
	// Native fnOS also ships with Debian's os-release.
	config, e1 := os.Stat("/etc/trim")
	tools, e2 := os.Stat("/usr/trim/bin")
	if e1 == nil && e2 == nil && config.IsDir() && tools.IsDir() {
		return "fnos"
	}
	return "unknown"
}

func (g gateway) healthEnv(ctx context.Context) string {
	if g.root == "" {
		return "unconfigured"
	}
	if _, _, err := g.request(ctx, "/health", nil, nil, 16<<10); err != nil {
		return "unavailable"
	}
	return "ready"
}

func probeLocal(ctx context.Context, local gateway) (string, string) {
	switch {
	case local.root == "", local.cookie == "":
		return "unconfigured", ""
	default:
		probeCtx, cancel := context.WithTimeout(ctx, 5000*time.Millisecond)
		defer cancel()
		// 优先用纯本机接口校验 authx + Trim-MC-token，避免受外部 TMDB 冷响应拖慢；若旧网关/单测未实现 404 则回退搜片探测。
		err := local.post(probeCtx, "/v/api/v1/item/list", map[string]any{
			"page": 1, "page_size": 1,
		}, nil)
		if err != nil && !errors.Is(err, ErrCookieExpired) && strings.Contains(err.Error(), "404") {
			var probeRows []map[string]any
			err = local.post(probeCtx, "/v/api/v1/scrap/search", map[string]any{
				"source": "tmdb_id", "source_keyword": "535167", "lan": "zh-CN",
			}, &probeRows)
		}
		if errors.Is(err, ErrCookieExpired) {
			return "expired", err.Error()
		}
		if err != nil {
			return "unavailable", err.Error()
		}
		return "ready", ""
	}
}

// KeepaliveLocal pings the local fnOS trim.media service to refresh the 30-day sliding token expiration.
func (c *Client) KeepaliveLocal(ctx context.Context) (bool, error) {
	local, _, _ := c.endpoints()
	if local.root == "" || local.cookie == "" {
		return false, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5000*time.Millisecond)
	defer cancel()
	err := local.post(probeCtx, "/v/api/v1/item/list", map[string]any{
		"page": 1, "page_size": 1,
	}, nil)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (c *Client) HostKind() string { return c.host }

func (c *Client) Probe(ctx context.Context) Status {
	return c.Check(ctx, false)
}

func (c *Client) Check(ctx context.Context, refresh bool) Status {
	c.mu.Lock()
	if !refresh && time.Now().Before(c.expires) {
		cached := c.status
		c.mu.Unlock()
		return cached
	}
	local := c.local
	detail := c.detail
	envMode := c.envMode
	host := c.host
	c.mu.Unlock()

	status := Status{HostKind: host}

	if envMode {
		check, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
		defer cancel()
		status.LocalStatus = local.healthEnv(check)
		status.DetailStatus = status.LocalStatus
		if local.root != detail.root {
			status.DetailStatus = detail.healthEnv(check)
		}
	} else {
		var (
			wg           sync.WaitGroup
			detailStatus string
			detailErr    string
			localStatus  string
			localErr     string
		)
		// 1 & 2 并发探测云端详情与本机影视，避免单路慢请求耗尽共享超时预算。
		wg.Add(2)
		go func() {
			defer wg.Done()
			if detail.root == "" {
				detailStatus = "unconfigured"
				return
			}
			probeCtx, cancel := context.WithTimeout(ctx, 5000*time.Millisecond)
			defer cancel()
			if _, err := c.Detail(probeCtx, "movie", "tm535167"); err != nil {
				detailStatus = "unavailable"
				detailErr = err.Error()
			} else {
				detailStatus = "ready"
			}
		}()
		go func() {
			defer wg.Done()
			localStatus, localErr = probeLocal(ctx, local)
		}()
		wg.Wait()
		status.DetailStatus, status.DetailErr = detailStatus, detailErr
		status.LocalStatus, status.LocalErr = localStatus, localErr
	}

	switch {
	case envMode && status.LocalStatus != "ready":
		if status.LocalStatus == "unconfigured" {
			status.Reason = "未配置有效的飞牛授权网关"
		} else {
			status.Reason = "飞牛搜索服务不可用"
		}
	case envMode && status.DetailStatus != "ready":
		status.Reason = "飞牛详情服务不可用"
	case envMode:
		status.Available = true
	case status.DetailStatus == "ready" && status.LocalStatus == "ready":
		status.Available = true
	case status.DetailStatus == "ready":
		status.Available = true
		switch status.LocalStatus {
		case "expired":
			status.Reason = "已启用云端免密模式（飞牛 Cookie 已过期，海报走跨源兜底）"
		case "unconfigured":
			if local.root == "" {
				status.Reason = "已启用云端免密模式（未配置本机影视地址，海报走跨源兜底）"
			} else {
				status.Reason = "已启用云端免密模式（未配置 Cookie，海报走跨源兜底）"
			}
		default:
			status.Reason = "已启用云端免密模式（本机影视暂不可达，海报走跨源兜底）"
		}
	case status.LocalStatus == "expired":
		status.Reason = "飞牛 Cookie 已过期，请重新授权或填写 Trim-MC-token"
	case status.LocalStatus == "unconfigured":
		if local.root == "" {
			status.Reason = "未识别到飞牛宿主，且未配置飞牛影视地址"
		} else {
			status.Reason = "未配置飞牛 Cookie（Trim-MC-token）"
		}
	case status.LocalStatus != "ready":
		status.Reason = "飞牛影视本机服务连接失败"
	case status.DetailStatus == "unconfigured":
		status.Reason = "飞牛详情服务地址未配置"
	default:
		status.Reason = "飞牛云端详情服务不可用"
	}

	if ctx.Err() == nil {
		c.mu.Lock()
		c.status = status
		c.expires = time.Now().Add(30 * time.Second)
		c.mu.Unlock()
	}
	return status
}
