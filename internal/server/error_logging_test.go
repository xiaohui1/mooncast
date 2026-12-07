package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

type recordedLog struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

type memSlogHandler struct {
	level  slog.Level
	logs   *[]recordedLog
	attrs  []slog.Attr
	groups []string
}

func (h *memSlogHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *memSlogHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Level < slog.LevelError {
		return nil
	}
	attrs := make(map[string]any, len(h.attrs)+8)
	for _, a := range h.attrs {
		attrs[a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	*h.logs = append(*h.logs, recordedLog{
		Level:   r.Level,
		Message: r.Message,
		Attrs:   attrs,
	})
	return nil
}

func (h *memSlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	nh := *h
	nh.attrs = append(append([]slog.Attr{}, h.attrs...), attrs...)
	return &nh
}

func (h *memSlogHandler) WithGroup(name string) slog.Handler {
	nh := *h
	nh.groups = append(append([]string{}, h.groups...), name)
	return &nh
}

func serverErrLogs(logs []recordedLog) []recordedLog {
	out := make([]recordedLog, 0, len(logs))
	for _, l := range logs {
		if l.Level >= slog.LevelError && l.Message == "服务端接口异常" {
			out = append(out, l)
		}
	}
	return out
}

func attrString(attrs map[string]any, key string) (string, bool) {
	v, ok := attrs[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func attrInt(attrs map[string]any, key string) (int, bool) {
	v, ok := attrs[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}

func TestWriteAppErr_ContextCanceledNotLoggedAsError(t *testing.T) {
	var logs []recordedLog
	defer func(old *slog.Logger) { handlerErrLog = old }(handlerErrLog)
	handlerErrLog = slog.New(&memSlogHandler{level: slog.LevelError, logs: &logs})

	run := func(err error) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
		requestErrorMetaMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeAppErr(w, err)
		})).ServeHTTP(rec, req)
	}

	run(context.Canceled)
	run(fmt.Errorf("wrap: %w", context.Canceled))

	if got := serverErrLogs(logs); len(got) != 0 {
		t.Fatalf("expected no server error logs, got %d: %+v", len(got), got)
	}
}

func TestWriteJSONError_ContextCanceledMessageSkipped(t *testing.T) {
	var logs []recordedLog
	defer func(old *slog.Logger) { handlerErrLog = old }(handlerErrLog)
	handlerErrLog = slog.New(&memSlogHandler{level: slog.LevelError, logs: &logs})

	rec := httptest.NewRecorder()
	writeJSONError(rec, http.StatusInternalServerError, "internal", `Post "https://example.com": context canceled`)

	if got := serverErrLogs(logs); len(got) != 0 {
		t.Fatalf("expected no server error logs, got %d: %+v", len(got), got)
	}
}

func TestWriteJSONError_Real500IncludesMethodAndPath(t *testing.T) {
	var logs []recordedLog
	defer func(old *slog.Logger) { handlerErrLog = old }(handlerErrLog)
	handlerErrLog = slog.New(&memSlogHandler{level: slog.LevelError, logs: &logs})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/quarktv/qr/poll", nil)
	requestErrorMetaMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusInternalServerError, "internal", "boom")
	})).ServeHTTP(rec, req)

	got := serverErrLogs(logs)
	if len(got) != 1 {
		t.Fatalf("expected 1 server error log, got %d: %+v", len(got), got)
	}

	attrs := got[0].Attrs
	status, ok := attrInt(attrs, "status")
	if !ok || status != http.StatusInternalServerError {
		t.Fatalf("status = %v, want %d", attrs["status"], http.StatusInternalServerError)
	}
	method, ok := attrString(attrs, "method")
	if !ok || method != http.MethodGet {
		t.Fatalf("method = %q, want %q", method, http.MethodGet)
	}
	path, ok := attrString(attrs, "path")
	if !ok || path != "/api/v1/settings/quarktv/qr/poll" {
		t.Fatalf("path = %q, want %q", path, "/api/v1/settings/quarktv/qr/poll")
	}
}

func TestMetaResponseWriter_Unwrap(t *testing.T) {
	inner := httptest.NewRecorder()
	w := &metaResponseWriter{
		ResponseWriter: inner,
		method:         http.MethodGet,
		path:           "/api/v1/settings/quarktv/qr/poll",
	}
	if got := w.Unwrap(); got != inner {
		t.Fatalf("Unwrap() = %v, want %v", got, inner)
	}
}