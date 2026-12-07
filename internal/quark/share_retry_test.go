package quark

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAPIRequestRetriesOnTransientResetForShareToken(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n < 3 {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":200,"code":0,"data":{"stoken":"ok-stoken","title":"测试片名"}}`))
	}))
	defer srv.Close()

	c := &Client{
		http:   srv.Client(),
		cookie: "test=1",
	}
	var out struct {
		Stoken string `json:"stoken"`
		Title  string `json:"title"`
	}
	_, err := c.apiRequestTo(context.Background(), srv.URL, http.MethodPost, pathShareToken, nil, map[string]any{"pwd_id": "abc"}, &out)
	if err != nil {
		t.Fatalf("expected retry to succeed, got error: %v", err)
	}
	if out.Stoken != "ok-stoken" {
		t.Fatalf("unexpected stoken: %q", out.Stoken)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("expected 3 attempts, got %d", got)
	}
}

func TestAPIRequestDoesNotRetryNonIdempotentSave(t *testing.T) {
	var attempts atomic.Int32
	c := &Client{
		http: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return nil, errors.Join(io.EOF, errors.New("read: connection reset by peer"))
			}),
		},
		cookie: "test=1",
	}
	_, err := c.apiRequestTo(context.Background(), "https://example.invalid", http.MethodPost, pathShareSave, nil, map[string]any{}, nil)
	if err == nil {
		t.Fatalf("expected error for non-idempotent pathShareSave")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected 1 attempt for pathShareSave, got %d", got)
	}
}
