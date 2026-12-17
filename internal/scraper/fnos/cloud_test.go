package fnos

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGatewayContract(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected credentials")
		}
		if r.URL.Path == "/health" {
			return
		}
		if r.URL.Path == "/v/api/v1/sys/img/cover.webp" {
			fmt.Fprint(w, "<html>invalid image</html>")
			return
		}
		var body map[string]string
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("expected JSON POST")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/v/api/v1/scrap/search":
			values := map[string]string{"title": "洛基", "imdb_id": "tt00123", "tmdb_id": "123"}
			if body["lan"] != "zh-CN" || values[body["source"]] != body["source_keyword"] {
				t.Errorf("bad search payload: %v", body)
			}
			fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tt84958","title":"洛基","type":"TV","first_air_date":"2021-06-09","number_of_seasons":2}]}`)
		case "/detail/movie", "/detail/tv":
			if body["source"] != "trim_id" || body["language"] != "zh-CN" {
				t.Errorf("bad detail payload: %v", body)
			}
			switch body["sourceId"] {
			case "tm1305781":
				fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"镖人：风起大漠","overview":"电影简介","release_date":"2026-02-17","genres":[{"name":"动作"}]}}}`)
			case "tt84958":
				fmt.Fprint(w, `{"code":0,"data":{"tv":{"name":"洛基","overview":"剧集简介","number_of_seasons":2}}}`)
			case "timeout":
				<-r.Context().Done()
			default:
				fmt.Fprint(w, `{"code":1,"data":{"movie":{"title":"错误结果"}}}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("MOONCAST_FNOS_GATEWAY", server.URL)
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")
	c := New()
	if status := c.Probe(ctx); !status.Available {
		t.Fatalf("gateway unavailable: %+v", status)
	}
	for kind, q := range map[string]string{"title": " 洛基 ", "imdb_id": "tt00123", "tmdb_id": "123"} {
		hits, err := c.Search(ctx, kind, q)
		if err != nil || len(hits) != 1 || hits[0].MediaType != "tv" || hits[0].ID != "tt84958" || hits[0].Year != "2021" {
			t.Fatalf("search %s: %+v, %v", kind, hits, err)
		}
	}
	movie, err := c.Detail(ctx, "movie", "tm1305781")
	if err != nil || movie.Title != "镖人：风起大漠" || movie.Genres != "动作" || movie.Overview == "" {
		t.Fatalf("movie: %+v, %v", movie, err)
	}
	tv, err := c.Detail(ctx, "tv", "tt84958")
	if err != nil || tv.Title != "洛基" || tv.SeasonCount != 2 || tv.Overview == "" {
		t.Fatalf("tv: %+v, %v", tv, err)
	}
	for _, id := range []string{"tt84958", "error"} {
		if _, err := c.Detail(ctx, "movie", id); err == nil {
			t.Errorf("accepted wrong type or failed response: %s", id)
		}
	}
	for _, link := range []string{"../x", "//host/file", "/cover.webp", "/a%2fb", "a?b"} {
		if _, err := c.FetchImage(ctx, link); err == nil {
			t.Errorf("accepted invalid image %s", link)
		}
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := c.Detail(short, "movie", "timeout"); err == nil {
		t.Error("expected timeout")
	}
}

func TestUnconfiguredHost(t *testing.T) {
	t.Setenv("TRIM_PKGVAR", t.TempDir())
	t.Setenv("TRIM_APPDEST", t.TempDir())
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	detailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":0,"data":{"movie":{"title":"流浪地球","overview":"ok"}}}`)
	}))
	defer detailSrv.Close()
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", detailSrv.URL)
	s := New().Probe(context.Background())
	if !s.Available || s.HostKind != "fpk" || s.LocalStatus != "unconfigured" || s.DetailStatus != "ready" {
		t.Fatalf("expected cloud no-cookie available fallback, got: %+v", s)
	}

	detailSrv.Close()
	sOffline := New().Probe(context.Background())
	if sOffline.Available || sOffline.DetailStatus != "unavailable" {
		t.Fatalf("expected unavailable when both local cookie and cloud missing, got: %+v", sOffline)
	}
}

func TestOAuthURLAndCookieValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/api/v1/sys/config":
			fmt.Fprint(w, `{"code":0,"data":{"nas_oauth":{"app_id":"APP123","url":"http://192.168.3.188:5666"}}}`)
		case "/v/api/v1/scrap/search":
			if r.Header.Get("Cookie") != "Trim-MC-token=good-tok-888" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")
	c := New()
	c.Configure(Config{LocalURL: srv.URL})
	info := c.OAuthURL(context.Background(), "http", "192.168.3.188:5221")
	if info.ClientID != "APP123" || !info.SameHostHint || !strings.HasPrefix(info.AuthorizeURL, "http://192.168.3.188:5666/signin?") || !strings.Contains(info.RedirectURI, ":5666/v/oauth/result") {
		t.Fatalf("unexpected oauth info: %+v", info)
	}
	if tok, err := c.ValidateCookie(context.Background(), "Trim-MC-token=good-tok-888"); err != nil || tok != "good-tok-888" {
		t.Fatalf("expected valid token, got tok=%q err=%v", tok, err)
	}
	if _, err := c.ValidateCookie(context.Background(), "bad-tok"); err == nil {
		t.Fatal("expected expired error for bad token")
	}
}

func TestSecretCipherAuthXAndCookieLifecycle(t *testing.T) {
	cloudPair := effectiveSigner(true)
	localPair := effectiveSigner(false)
	if len(cloudPair.salt) != 30 || len(cloudPair.key) != 36 || len(localPair.salt) != 30 || len(localPair.key) != 36 {
		t.Fatalf("unexpected decrypted signer lengths: cloud=(%d,%d) local=(%d,%d)",
			len(cloudPair.salt), len(cloudPair.key), len(localPair.salt), len(localPair.key))
	}

	if got := NormalizeCookieToken("Cookie: foo=1; Trim-MC-token=abc1234567890def; bar=2"); got != "abc1234567890def" {
		t.Fatalf("NormalizeCookieToken header failed: %q", got)
	}
	if got := NormalizeCookieToken("invalid token with space"); got != "" {
		t.Fatalf("expected invalid token rejected, got %q", got)
	}

	var gotSearchAuthX, gotSearchCookie, gotImgAuthX string
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/api/v1/scrap/search":
			gotSearchAuthX = r.Header.Get("authx")
			gotSearchCookie = r.Header.Get("Cookie")
			if gotSearchCookie == "Trim-MC-token=expired-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":[{"source_id":"tm1305781","title":"镖人","type":"Movie","first_air_date":"2026-02-17","poster_link":"/p.webp"}]}`)
		case "/v/api/v1/sys/img/p.webp":
			gotImgAuthX = r.Header.Get("authx")
			if r.URL.RawQuery != "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer localSrv.Close()

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Errorf("cloud request must never leak user cookie: %q", r.Header.Get("Cookie"))
		}
		if r.Header.Get("authx") == "" {
			t.Error("expected cloud authx header")
		}
		switch r.URL.Path {
		case "/detail/movie":
			fmt.Fprint(w, `{"code":0,"data":{"cleanData":{"tmdbId":1305781,"doubanId":36095838},"movie":{"title":"镖人：风起大漠","overview":"护送任务","release_date":"2026-02-17","credits":{"cast":[{"name":"吴京"},{"name":"谢霆锋"}],"crew":[{"name":"袁和平","job":"Director"}]}}}}`)
		case "/search/multi":
			fmt.Fprint(w, `{"code":0,"data":{"list":[{"sourceId":"tm1305781","type":"movie","name":"镖人：风起大漠","releaseDate":"2026-02-17","posterPath":"/p.webp"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer cloudSrv.Close()

	t.Setenv("MOONCAST_FNOS_GATEWAY", "")
	t.Setenv("MOONCAST_FNOS_DETAIL_GATEWAY", "")
	c := New()
	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "Trim-MC-token=expired-tok", CloudURL: cloudSrv.URL})

	stExpired := c.Check(context.Background(), true)
	if !stExpired.Available || stExpired.LocalStatus != "expired" || stExpired.DetailStatus != "ready" {
		t.Fatalf("expected cloud fallback available when local expired + cloud ready, got %+v", stExpired)
	}

	c.Configure(Config{LocalURL: localSrv.URL, Cookie: "Cookie: Trim-MC-token=fresh-token-123456; x=1", CloudURL: cloudSrv.URL})
	stReady := c.Check(context.Background(), true)
	if !stReady.Available || stReady.LocalStatus != "ready" || stReady.DetailStatus != "ready" {
		t.Fatalf("expected ready, got %+v", stReady)
	}
	if !strings.Contains(gotSearchAuthX, "sign=") || gotSearchCookie != "Trim-MC-token=fresh-token-123456" {
		t.Fatalf("unexpected local headers authx=%q cookie=%q", gotSearchAuthX, gotSearchCookie)
	}

	img, err := c.FetchImage(context.Background(), "/p.webp")
	if err != nil || len(img) == 0 || !strings.Contains(gotImgAuthX, "sign=") {
		t.Fatalf("FetchImage fallback failed: err=%v authx=%q", err, gotImgAuthX)
	}

	meta, err := c.Detail(context.Background(), "movie", "tm1305781", "zh-CN")
	if err != nil || meta.Director != "袁和平" || meta.Cast != "吴京 / 谢霆锋" || meta.TMDBID != 1305781 || meta.DoubanID != 36095838 {
		t.Fatalf("unexpected cloud detail metadata: %+v err=%v", meta, err)
	}
}
