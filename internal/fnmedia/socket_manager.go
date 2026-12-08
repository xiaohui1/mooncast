package fnmedia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const healthPath = "/_mooncast/healthz"

type SocketManager struct {
	MainSockPath     string
	UpstreamSockPath string
	StagingSockPath  string
	envOpts          EnvOptions

	mu           sync.Mutex
	active       bool
	listener     net.Listener
	server       *http.Server
	handler      http.Handler
	stagingInode uint64
	swapped      bool
	enabledAt    time.Time
}

func NewSocketManager(mainSock, upstreamSock string, envOpts EnvOptions, handler http.Handler) *SocketManager {
	if mainSock == "" {
		mainSock = DefaultMainSock
	}
	if upstreamSock == "" {
		upstreamSock = DefaultUpstreamSock
	}
	if envOpts.MainSockPath == "" {
		envOpts.MainSockPath = mainSock
	}
	if envOpts.UpstreamSockPath == "" {
		envOpts.UpstreamSockPath = upstreamSock
	}
	staging := filepath.Join(filepath.Dir(mainSock), ".mc_tm.sock")
	if handler == nil {
		handler = http.NotFoundHandler()
	}
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == healthPath {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":    true,
				"owner": "mooncast",
			})
			return
		}
		handler.ServeHTTP(w, r)
	})
	return &SocketManager{
		MainSockPath:     mainSock,
		UpstreamSockPath: upstreamSock,
		StagingSockPath:  staging,
		envOpts:          envOpts,
		handler:          wrapped,
	}
}

func dialUnix(sockPath string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sockPath)
	}
}

// NewUpstreamProxy creates a zero-buffering streaming reverse proxy to the official trim_media upstream socket.
func NewUpstreamProxy(upstreamSock string) http.Handler {
	return &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "localhost"
		},
		Transport: &http.Transport{
			DialContext:           dialUnix(upstreamSock),
			ForceAttemptHTTP2:     false,
			DisableCompression:    true,
			ResponseHeaderTimeout: 0,
			MaxIdleConns:          64,
			IdleConnTimeout:       60 * time.Second,
		},
		FlushInterval: -1,
	}
}

func (m *SocketManager) Enable(ctx context.Context) error {
	report := DetectEnv(ctx, m.envOpts)
	if !report.CanEnable {
		return fmt.Errorf("%s", report.Reason)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.active {
		return nil
	}

	// Recover leftover upstream socket if mainSock is missing or stale.
	if isUnixSocket(m.UpstreamSockPath) {
		if !isUnixSocket(m.MainSockPath) || !socketAlive(ctx, m.MainSockPath) {
			_ = os.Remove(m.MainSockPath)
			_ = os.Rename(m.UpstreamSockPath, m.MainSockPath)
		} else if report.Owner == "official" {
			_ = os.Remove(m.UpstreamSockPath)
		}
	}

	_ = os.Remove(m.StagingSockPath)

	listener, err := net.Listen("unix", m.StagingSockPath)
	if err != nil {
		return fmt.Errorf("监听临时接管 socket 失败: %w", err)
	}
	if ul, ok := listener.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}

	if err := os.Chmod(m.StagingSockPath, 0o666); err != nil {
		_ = listener.Close()
		_ = os.Remove(m.StagingSockPath)
		return fmt.Errorf("设置临时 socket 权限失败: %w", err)
	}

	ino, err := socketInode(m.StagingSockPath)
	if err != nil {
		_ = listener.Close()
		_ = os.Remove(m.StagingSockPath)
		return fmt.Errorf("读取临时 socket inode 失败: %w", err)
	}

	srv := &http.Server{
		Handler:           m.handler,
		ReadHeaderTimeout: 15 * time.Second,
	}
	m.listener = listener
	m.server = srv

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(listener)
	}()

	if err := waitHealth(ctx, m.StagingSockPath, 3*time.Second); err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
		<-serveDone
		_ = os.Remove(m.StagingSockPath)
		m.listener = nil
		m.server = nil
		return fmt.Errorf("临时接管 socket 健康检查失败: %w", err)
	}

	if err := os.Rename(m.MainSockPath, m.UpstreamSockPath); err != nil {
		m.stopLocked(ctx)
		_ = os.Remove(m.StagingSockPath)
		return fmt.Errorf("暂存官方 socket 失败: %w", err)
	}

	if err := os.Rename(m.StagingSockPath, m.MainSockPath); err != nil {
		_ = os.Rename(m.UpstreamSockPath, m.MainSockPath)
		m.stopLocked(ctx)
		_ = os.Remove(m.StagingSockPath)
		return fmt.Errorf("原子切换接管 socket 失败: %w", err)
	}

	m.stagingInode = ino
	m.active = true
	m.swapped = true
	m.enabledAt = time.Now()
	return nil
}

func (m *SocketManager) Disable(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.disableLocked(ctx)
}

func (m *SocketManager) disableLocked(ctx context.Context) error {
	if m.swapped {
		if ino, err := socketInode(m.MainSockPath); err == nil && ino == m.stagingInode {
			if _, upErr := os.Stat(m.UpstreamSockPath); upErr == nil {
				// Atomic POSIX rename replaces mainSock with upstreamSock with zero downtime gap.
				if err := os.Rename(m.UpstreamSockPath, m.MainSockPath); err != nil {
					_ = os.Remove(m.MainSockPath)
					_ = os.Rename(m.UpstreamSockPath, m.MainSockPath)
				}
			} else {
				_ = os.Remove(m.MainSockPath)
			}
		} else if _, upErr := os.Stat(m.UpstreamSockPath); upErr == nil {
			if _, mainErr := os.Stat(m.MainSockPath); os.IsNotExist(mainErr) {
				_ = os.Rename(m.UpstreamSockPath, m.MainSockPath)
			}
		}
	}

	m.stopLocked(ctx)
	_ = os.Remove(m.StagingSockPath)

	m.active = false
	m.swapped = false
	m.stagingInode = 0
	m.enabledAt = time.Time{}
	return nil
}

func (m *SocketManager) stopLocked(ctx context.Context) {
	if m.server != nil {
		shutdownCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = m.server.Shutdown(shutdownCtx)
		cancel()
		m.server = nil
	}
	if m.listener != nil {
		_ = m.listener.Close()
		m.listener = nil
	}
}

func (m *SocketManager) IsActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

func (m *SocketManager) EnabledAt() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabledAt
}

func socketInode(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return st.Ino, nil
}

func waitHealth(ctx context.Context, sockPath string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("timeout")
		}
		if err := probeHealth(sockPath); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func probeHealth(sockPath string) error {
	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n", healthPath); err != nil {
		return err
	}

	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	data, err := io.ReadAll(io.LimitReader(conn, 4096))
	if err != nil {
		return err
	}
	body := string(data)
	if strings.Contains(body, "200") && strings.Contains(body, `"ok"`) {
		return nil
	}
	return errors.New("unexpected health response")
}
