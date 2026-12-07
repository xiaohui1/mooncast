package netutil

import (
	"net"
	"net/url"
	"os"
	"strings"
)

// ResolveDockerProxyURL 在 Docker 容器内且可解析 host.docker.internal 时，
// 自动将 127.0.0.1 / localhost 代理地址映射为宿主机网关，兼顾 bridge 端口映射与宿主机代理。
func ResolveDockerProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	h := strings.ToLower(u.Hostname())
	if h != "127.0.0.1" && h != "localhost" {
		return trimmed
	}
	addrs, err := net.LookupHost("host.docker.internal")
	if err != nil || len(addrs) == 0 {
		return trimmed
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort("host.docker.internal", port)
	} else {
		u.Host = "host.docker.internal"
	}
	return u.String()
}
