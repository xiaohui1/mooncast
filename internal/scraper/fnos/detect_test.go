package fnos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCheckConcurrentProbesAndErrors(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")

	// 1. Slow cloud + fast local must succeed concurrently without starving local probe.
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"流星","overview":"ok"}}}`)
	}))
	defer cloudSrv.Close()

	var localFail bool
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if localFail {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"code":500,"msg":"internal error"}`)
			return
		}
		fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tm535167","type":"Movie","title":"流星","first_air_date":"2020-01-01","poster_link":"/a.png"}]}`)
	}))
	defer localSrv.Close()

	c := New()
	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "Trim-MC-token=tok-123456", CloudURL: cloudSrv.URL})

	st := c.Check(context.Background(), true)
	if !st.Available || st.DetailStatus != "ready" || st.LocalStatus != "ready" || st.Reason != "" || st.LocalErr != "" || st.DetailErr != "" {
		t.Fatalf("expected both detail and local ready, got: %+v", st)
	}

	// 2. Local failure still falls back to cloud baseline while recording LocalErr.
	localFail = true
	st2 := c.Check(context.Background(), true)
	if !st2.Available || st2.DetailStatus != "ready" || st2.LocalStatus != "unavailable" || st2.LocalErr == "" {
		t.Fatalf("expected cloud fallback with LocalErr captured, got: %+v", st2)
	}
}

func TestFnosKeywordSearchModes(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")

	var localMode string // "", "null", "500", "401"
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch localMode {
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"code":500,"msg":"err"}`)
			return
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
			return
		case "null":
			fmt.Fprint(w, `{"code":0,"msg":"","data":null}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Source        string `json:"source"`
			SourceKeyword string `json:"source_keyword"`
			Lan           string `json:"lan"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("decode local body: %v", err)
		}
		if req.Lan != "zh-CN" || r.Header.Get("authx") == "" {
			t.Fatalf("missing authx/lan: %+v", req)
		}
		// Reject escaped unicode in title to ensure compact UTF-8 matches signature contract.
		if req.Source == "title" && strings.Contains(string(raw), `\u51e1`) {
			t.Fatalf("expected unescaped UTF-8 JSON body, got %s", string(raw))
		}
		fmt.Fprintf(w, `{"code":0,"data":[{"source_id":"tt106449","title":"凡人修仙传","type":"TV","first_air_date":"2020-07-25","number_of_seasons":4,"poster_link":"/fn.webp"}]}`)
	}))
	defer localSrv.Close()

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Errorf("cloud request must not send user cookie: %q", r.Header.Get("Cookie"))
		}
		if r.URL.Path == "/detail/movie" {
			fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"ok"}}}`)
			return
		}
		if r.URL.Path != "/search/multi" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Keyword     string `json:"keyword"`
			KeywordType string `json:"keywordType"`
			Language    string `json:"language"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode cloud body: %v", err)
		}
		if req.Language != "zh-CN" || req.Keyword == "" || req.KeywordType == "" {
			t.Fatalf("bad cloud search request: %+v", req)
		}
		fmt.Fprint(w, `{"code":0,"data":{"list":[{"sourceId":"tt106449","type":"tv","name":"凡人修仙传","releaseDate":"2020-07-25","numberOfSeasons":4,"posterPath":"/cloud.webp"}]}}`)
	}))
	defer cloudSrv.Close()

	// 1. Local cookie mode across all 3 keyword types + null slice handling
	c := New()
	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "Trim-MC-token=tok-kw-123", CloudURL: cloudSrv.URL})
	for kind, kw := range map[string]string{"title": "凡人修仙传", "imdb_id": "tt106449", "tmdb_id": "106449"} {
		hits, err := c.Search(context.Background(), kind, kw)
		if err != nil || len(hits) != 1 || hits[0].ID != "tt106449" || hits[0].Title != "凡人修仙传" {
			t.Fatalf("local search(%s,%s) failed: hits=%+v err=%v", kind, kw, hits, err)
		}
	}
	localMode = "null"
	if hits, err := c.Search(context.Background(), "title", "不存在"); err != nil || len(hits) != 0 {
		t.Fatalf("expected empty slice on null data, got hits=%+v err=%v", hits, err)
	}

	// 2. Local 500 -> automatically falls back to cloud /search/multi
	localMode = "500"
	hitsFB, err := c.Search(context.Background(), "title", "凡人修仙传")
	if err != nil || len(hitsFB) != 1 || hitsFB[0].Poster != "/cloud.webp" {
		t.Fatalf("expected cloud fallback on local 500, got hits=%+v err=%v", hitsFB, err)
	}

	// 3. Expired cookie still surfaces ErrCookieExpired
	localMode = "401"
	if _, err := c.Search(context.Background(), "title", "凡人修仙传"); !errors.Is(err, ErrCookieExpired) {
		t.Fatalf("expected ErrCookieExpired on 401, got %v", err)
	}

	// 4. No cookie -> cloud /search/multi directly across keyword types
	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "", CloudURL: cloudSrv.URL})
	for kind, kw := range map[string]string{"title": "凡人修仙传", "imdb_id": "tt106449", "tmdb_id": "106449"} {
		hits, err := c.Search(context.Background(), kind, kw)
		if err != nil || len(hits) != 1 || hits[0].ID != "tt106449" {
			t.Fatalf("cloud no-cookie search(%s,%s) failed: hits=%+v err=%v", kind, kw, hits, err)
		}
	}
}

func TestDirectTransportIgnoresDefaultProxy(t *testing.T) {
	c := New()
	tr, ok := c.sharedHTTP.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", c.sharedHTTP.Transport)
	}
	if tr == http.DefaultTransport {
		t.Fatal("fnos HTTP transport must be isolated from http.DefaultTransport")
	}
	if tr.Proxy != nil {
		t.Fatal("fnos HTTP transport Proxy must be nil to enforce direct connection")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	c.Configure(Config{LocalURL: srv.URL, Cookie: "Trim-MC-token=tok-404"})
	if _, err := c.FetchImage(context.Background(), "/missing.webp"); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("expected ErrImageNotFound on 404, got %v", err)
	}
}

func TestFnosKeepaliveLocal(t *testing.T) {
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")

	var localCalls int
	var cloudCalls int
	expired := false

	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localCalls++
		if r.URL.Path != "/v/api/v1/item/list" {
			http.NotFound(w, r)
			return
		}
		if expired {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"msg":"Expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"list":[]}}`))
	}))
	defer localSrv.Close()

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudCalls++
		w.WriteHeader(http.StatusOK)
	}))
	defer cloudSrv.Close()

	c := New()
	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "", CloudURL: cloudSrv.URL})
	ok, err := c.KeepaliveLocal(context.Background())
	if ok || err != nil || localCalls != 0 || cloudCalls != 0 {
		t.Fatalf("keepalive without cookie should skip requests: ok=%v err=%v local=%d cloud=%d", ok, err, localCalls, cloudCalls)
	}

	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "Trim-MC-token=keepalive-tok", CloudURL: cloudSrv.URL})
	ok, err = c.KeepaliveLocal(context.Background())
	if !ok || err != nil || localCalls != 1 || cloudCalls != 0 {
		t.Fatalf("expected local-only keepalive success: ok=%v err=%v local=%d cloud=%d", ok, err, localCalls, cloudCalls)
	}

	expired = true
	ok, err = c.KeepaliveLocal(context.Background())
	if ok || !errors.Is(err, ErrCookieExpired) {
		t.Fatalf("expected ErrCookieExpired, got ok=%v err=%v", ok, err)
	}
}
