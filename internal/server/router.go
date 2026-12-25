package server

import (
	"bufio"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

//go:embed dist/*
var distFS embed.FS

type metaResponseWriter struct {
	http.ResponseWriter
	method string
	path   string
	ip     string
}

func (w *metaResponseWriter) RequestMeta() (string, string) {
	return w.method, w.path
}

func (w *metaResponseWriter) RequestIP() string {
	return w.ip
}

func (w *metaResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *metaResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *metaResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("hijack not supported")
}

func requestErrorMetaMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&metaResponseWriter{
			ResponseWriter: w,
			method:         r.Method,
			path:           r.URL.Path,
			ip:             resolvedClientIP(r),
		}, r)
	})
}

func NewRouter(h *Handler) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(requestErrorMetaMiddleware)
	r.Use(trustedRealIPMiddleware)
	if h.ipLimiter != nil {
		r.Use(h.ipLimiter.Middleware)
	}

	r.Route("/api/v1", func(api chi.Router) {
		// 公开健康检查与登录注册
		api.Get("/health", h.health)
		api.Post("/auth/login", h.login)
		api.Get("/auth/captcha", h.getAuthCaptcha)
		api.Post("/auth/register", h.register)
		api.Post("/auth/logout", h.logout)
		api.Post("/auth/tv-qr/start", h.startTVQR)
		api.Get("/auth/tv-qr/poll", h.pollTVQR)

		// 302 播放与 M3U8 清单接口由短期 HMAC Token 鉴权
		api.Get("/stream/302/{fid}", h.stream302)
		api.Head("/stream/302/{fid}", h.stream302)
		api.Get("/stream/original/{fid}", h.streamOriginal)
		api.Head("/stream/original/{fid}", h.streamOriginal)
		api.Get("/stream/m3u8/{fid}", h.streamM3U8)
		api.Head("/stream/m3u8/{fid}", h.streamM3U8)
		api.Get("/stream/ts", h.streamTS)
		api.Head("/stream/ts", h.streamTS)
		api.Options("/stream/ts", h.streamTS)
		api.Get("/stream/seg.ts", h.streamTS)
		api.Head("/stream/seg.ts", h.streamTS)
		api.Options("/stream/seg.ts", h.streamTS)
		api.Get("/stream/subtitle/{fid}", h.streamSubtitle)

		// 海报静态资源缓存（浏览器 <img> 标签直接加载）
		api.Get("/scraper/thumb/{token}", h.scraperThumbnail)
		api.Get("/posters/{filename}", h.servePoster)
		api.Get("/douban/poster", h.serveDoubanPoster)

		// 1. 游客可选鉴权路由（/auth/me 始终放行以同步门禁状态；其余业务接口受 require_login 总开关控制）
		api.Group(func(pub chi.Router) {
			pub.Use(h.auth.OptionalAuth)
			pub.Get("/auth/me", h.me)

			pub.Group(func(guest chi.Router) {
				guest.Use(h.auth.RequireLoginIfEnabled)
				guest.Get("/public/stats", h.publicStats)
				guest.Get("/douban/home", h.doubanHome)
				guest.Get("/douban/category", h.doubanCategory)
				guest.Post("/logs/player", h.reportPlayerLog)
				guest.Get("/search", h.search)
				guest.Post("/share/inspect", h.inspectShare)
				guest.Post("/preview/prepare", h.preparePreview)
				guest.Post("/preview/{id}/heartbeat", h.heartbeatPreview)
				guest.Post("/preview/{id}/switch-share-file", h.switchShareFile)
				guest.Post("/preview/{id}/subtitle", h.fetchShareSubtitle)
				guest.Delete("/preview/{id}", h.destroyPreview)
				guest.Get("/play/{fid}", h.resolvePlay)

				// 在线字幕搜索、采纳与缓存推荐
				guest.Get("/subtitles/online/search", h.searchOnlineSubtitles)
				guest.Post("/subtitles/online/adopt", h.adoptOnlineSubtitle)
				guest.Get("/subtitles/cached", h.listCachedSubtitles)
				guest.Get("/subtitles/cached/{id}/content", h.getCachedSubtitleContent)
			})
		})

		// 2. 登录用户路由（RequireUser：普通用户与管理员完全平等享有独立个人影库、追更、历史与跳过标记）
		api.Group(func(usr chi.Router) {
			usr.Use(h.auth.RequireUser)
			usr.Post("/auth/password", h.changePassword)
			usr.Put("/auth/profile", h.updateProfile)
			usr.Post("/auth/tv-qr/confirm", h.confirmTVQR)
			usr.Patch("/subtitles/cached/{id}/offset", h.updateCachedSubtitleOffset)

			usr.Post("/preview/{id}/collect", h.collectPreview)
			usr.Post("/share/collect", h.collectShareDirect)

			usr.Get("/library", h.listLibrary)
			usr.Get("/library/{id}", h.getLibraryItem)
			usr.Get("/library/{id}/subtitles", h.getLibrarySubtitles)
			usr.Post("/library/{id}/scrape", h.rescrapeLibraryItem)
			usr.Post("/library/{id}/split-season", h.splitLibrarySeason)
			usr.Post("/library/{id}/track", h.toggleLibraryTrack)
			usr.Post("/library/{id}/check-update", h.checkLibraryUpdate)
			usr.Post("/library/{id}/replace-source", h.replaceLibrarySource)
			usr.Delete("/library/{id}", h.deleteLibraryItem)
			usr.Get("/tmdb/search", h.searchTMDB)
			usr.Get("/scraper/sources", h.scraperSources)
			usr.Get("/scraper/search", h.scraperSearch)
			usr.Get("/scraper/detail", h.scraperDetail)

			usr.Get("/subscriptions", h.listSubscriptions)
			usr.Post("/subscriptions", h.upsertSubscription)
			usr.Patch("/subscriptions/{id}", h.patchSubscription)
			usr.Delete("/subscriptions/{id}", h.deleteSubscription)
			usr.Post("/subscriptions/{id}/run", h.runSubscription)
			usr.Post("/subscriptions/{id}/replace-source", h.replaceSubscriptionSource)
			usr.Post("/subscriptions/run-all", h.runAllSubscriptions)
			usr.Get("/subscriptions/schedule", h.getTrackSchedule)
			usr.Put("/subscriptions/schedule", h.updateTrackSchedule)

			usr.Get("/history", h.listHistory)
			usr.Put("/history", h.upsertHistory)
			usr.Post("/history/resume", h.resumeHistory)
			usr.Post("/history/backfill-posters", h.backfillHistoryPosters)
			usr.Post("/source/recommend", h.recommendSources)
			usr.Post("/source/switch", h.switchSourceAndPlay)
			usr.Delete("/history/{id}", h.deleteHistory)

			usr.Get("/search/history", h.listSearchHistory)
			usr.Post("/search/history", h.upsertSearchHistory)
			usr.Delete("/search/history", h.deleteSearchHistory)

			usr.Get("/skipmarks", h.getSkipMarks)
			usr.Put("/skipmarks", h.upsertSkipMarks)
			usr.Get("/subtitle-binding", h.getSubtitleBinding)
			usr.Put("/subtitle-binding", h.upsertSubtitleBinding)

			// 共享观影房间（一起看）
			usr.Post("/rooms", h.createRoom)
			usr.Get("/rooms/mine", h.getMyRoom)
			usr.Get("/rooms/{id}", h.getRoom)
			usr.Get("/rooms/{id}/play", h.resolveRoomPlay)
			usr.Get("/rooms/{id}/subtitles", h.getRoomSubtitles)
			usr.Delete("/rooms/{id}", h.dissolveRoom)
			usr.Get("/rooms/{id}/ws", h.roomWS)
		})

		// 3. 管理员专属路由（RequireAdmin：普通用户返回 403，游客返回 401）
		api.Group(func(adm chi.Router) {
			adm.Use(h.auth.RequireAdmin)
			adm.Get("/settings", h.getSettings)
			adm.Put("/settings", h.updateSettings)
			adm.Put("/settings/cookie", h.updateCookie)
			adm.Delete("/settings/cookie", h.clearQuarkCredentials)
			adm.Post("/settings/cookie/qr/start", h.startCookieQR)
			adm.Get("/settings/cookie/qr/poll", h.pollCookieQR)
			adm.Get("/settings/quark/profile", h.getQuarkProfile)
			adm.Post("/settings/quark/circuit/probe", h.probeQuarkCircuit)
			adm.Get("/settings/quarktv", h.getQuarkTV)
			adm.Put("/settings/quarktv", h.updateQuarkTV)
			adm.Post("/settings/quarktv/qr/start", h.startQuarkTVQR)
			adm.Get("/settings/quarktv/qr/poll", h.pollQuarkTVQR)
			adm.Post("/settings/tmp/cleanup", h.cleanupTmp)
			adm.Post("/settings/scraper/test", h.checkScraperSources)
			adm.Get("/settings/fnos/oauth-url", h.getFnosOAuthURL)
			adm.Post("/settings/fnos/sync-cookie", h.syncFnosCookie)
			adm.Post("/settings/tmdb/test", h.testTMDB)
			adm.Post("/settings/proxy/test", h.testProxy)
			adm.Get("/settings/update/check", h.checkSystemUpdate)
			adm.Post("/settings/update/probe", h.probeUpdateNodes)
			adm.Post("/settings/update/apply", h.applySystemUpdate)
			adm.Post("/settings/update/jobs", h.applySystemUpdate)
			adm.Get("/settings/update/jobs/current", h.currentSystemUpdate)

			adm.Get("/admin/users", h.adminListUsers)
			adm.Post("/admin/users", h.adminCreateUser)
			adm.Patch("/admin/users/{id}", h.adminPatchUser)
			adm.Delete("/admin/users/{id}", h.adminDeleteUser)
			adm.Get("/admin/logs/days", h.adminLogDays)
			adm.Get("/admin/logs", h.adminReadLog)
			adm.Post("/admin/logs/cleanup", h.adminCleanupLogs)
			adm.Get("/admin/cache-stats", h.adminCacheStats)
			adm.Get("/admin/storage-details", h.adminStorageDetails)
			adm.Post("/admin/cache-clear", h.adminCacheClear)
		})
	})

	sub, err := fs.Sub(distFS, "dist")
	if err == nil {
		fileServer := http.FileServer(http.FS(sub))
		etags := buildStaticETags(sub)
		staticHandler := func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/api/") {
				http.NotFound(w, req)
				return
			}
			clean := strings.TrimPrefix(path.Clean(req.URL.Path), "/")
			if clean == "" || clean == "." {
				clean = "index.html"
			}
			w.Header().Set("Referrer-Policy", "no-referrer")
			isAsset := strings.HasPrefix(clean, "assets/")
			if f, err := sub.Open(clean); err == nil {
				info, statErr := f.Stat()
				_ = f.Close()
				if statErr == nil && !info.IsDir() {
					switch {
					case clean == "index.html":
						w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
						w.Header().Set("Pragma", "no-cache")
					case isAsset:
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					default:
						w.Header().Set("Cache-Control", "public, max-age=3600")
						if etag, ok := etags[clean]; ok {
							w.Header().Set("ETag", etag)
							if etagMatches(req.Header.Get("If-None-Match"), etag) {
								w.WriteHeader(http.StatusNotModified)
								return
							}
						}
					}
					fileServer.ServeHTTP(w, req)
					return
				}
			}
			// 缺失的哈希静态资源严禁回退返回 index.html，防止旧标签页把 HTML 当 JS 解析报 MIME 错误
			if isAsset {
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, req)
				return
			}
			idx, err := sub.Open("index.html")
			if err != nil {
				http.NotFound(w, req)
				return
			}
			defer idx.Close()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			if req.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			_, _ = io.Copy(w, idx)
		}
		r.Get("/*", staticHandler)
		r.Head("/*", staticHandler)
	}
	return r
}

func buildStaticETags(sub fs.FS) map[string]string {
	etags := make(map[string]string)
	_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if p == "index.html" || strings.HasPrefix(p, "assets/") {
			return nil
		}
		data, rerr := fs.ReadFile(sub, p)
		if rerr != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		etags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	return etags
}

func etagMatches(ifNoneMatch, etag string) bool {
	if strings.TrimSpace(ifNoneMatch) == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" || cand == etag || strings.TrimPrefix(cand, "W/") == etag {
			return true
		}
	}
	return false
}
