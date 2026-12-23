package main

import (
	"context"
	"flag"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mooncast/internal/database"
	"mooncast/internal/douban"
	"mooncast/internal/lifecycle"
	"mooncast/internal/logger"
	"mooncast/internal/migrate"
	"mooncast/internal/pansou"
	"mooncast/internal/quark"
	"mooncast/internal/room"
	"mooncast/internal/scraper"
	"mooncast/internal/server"
	"mooncast/internal/subtitle"
	"mooncast/internal/tracker"
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	resetAdminPwdFlag := flag.String("reset-admin-password", "", "重置默认管理员密码（至少 4 位）后退出")
	flag.Parse()

	if strings.TrimSpace(*resetAdminPwdFlag) == "" {
		flushConsole := logger.InstallConsoleTimestampRedirector()
		defer flushConsole()
	}

	dataDir := envOr("MOONCAST_DATA", "./data")
	logsDir := envOr("MOONCAST_LOGS", filepath.Join(dataDir, "logs"))
	logMgr, logOut, err := logger.NewManager(logsDir)
	if err != nil {
		panic(err)
	}
	logMgr.AddConsoleLogPath(filepath.Join(filepath.Dir(dataDir), "logs", "mooncast.log"))
	defer logMgr.Close()
	listenAddr := envOr("MOONCAST_LISTEN", ":5220")

	dbPath := filepath.Join(dataDir, "mooncast.db")
	db, err := database.Open(dbPath)
	if err != nil {
		logOut.Error("打开数据库失败", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if pwd := strings.TrimSpace(*resetAdminPwdFlag); pwd != "" {
		if err := migrate.EnsureInitialized(ctx, db, dataDir, logOut); err != nil {
			logOut.Error("初始化配置迁移失败", "err", err)
			os.Exit(1)
		}
		username, err := migrate.ApplyAdminPasswordReset(ctx, db, pwd, logOut)
		if err != nil {
			logOut.Error("重置管理员密码失败", "err", err)
			os.Exit(1)
		}
		logOut.Info("管理员密码离线重置完成", "username", username)
		return
	}

	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		logOut.Error("初始化安全签名密钥失败", "err", err)
		os.Exit(1)
	}

	logMgr.StartRetentionSweeper(ctx, func(c context.Context) int {
		v, _ := db.GetSetting(c, "log_retention_days")
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
		return 14
	})

	if err := migrate.EnsureInitialized(ctx, db, dataDir, logOut); err != nil {
		logOut.Error("初始化配置迁移失败", "err", err)
		os.Exit(1)
	}

	if envResetPwd := strings.TrimSpace(os.Getenv("MOONCAST_RESET_ADMIN_PASSWORD")); envResetPwd != "" {
		if _, err := migrate.ApplyAdminPasswordReset(ctx, db, envResetPwd, logOut); err != nil {
			logOut.Error("环境变量重置管理员密码失败", "err", err)
			os.Exit(1)
		}
	}

	qClient, err := quark.NewClient(db, logOut)
	if err != nil {
		logOut.Error("初始化夸克客户端失败", "err", err)
		os.Exit(1)
	}
	tvSvc := quark.NewTVService(db, logOut)
	tvSvc.SetCircuitBreaker(qClient.CircuitBreaker())
	playSvc := quark.NewPlayService(qClient, tvSvc)

	psFacade := pansou.NewFacade(db, dataDir, logOut)
	if err := psFacade.Init(ctx); err != nil {
		logOut.Warn("PanSou 初始化警告", "err", err)
	}

	doubanSvc := douban.NewService(dataDir, logOut)
	scraperSvc := scraper.NewService(db, dataDir, logOut)
	go func() {
		list := scraperSvc.Sources(ctx)
		for _, src := range list.Sources {
			logOut.Info("刮削源启动检测", "host", list.HostKind, "source", src.ID, "available", src.Available, "reason", src.Reason)
		}
	}()
	lcSvc := lifecycle.NewService(db, qClient, playSvc, scraperSvc, logOut)
	qClient.StartCookieKeepalive(ctx)
	scraperSvc.StartFnosCookieKeepalive(ctx)
	lcSvc.StartSweeper(ctx)

	trSvc := tracker.NewScheduler(db, qClient, scraperSvc, logOut)
	trSvc.SetSourceSearcher(psFacade)
	trSvc.Start(ctx)

	auth := server.NewAuth(db)
	roomHub := room.NewHub(logOut)
	subSvc := subtitle.NewService(db, dataDir, logOut)
	handler := server.NewHandler(db, dataDir, auth, qClient, tvSvc, playSvc, psFacade, doubanSvc, scraperSvc, lcSvc, trSvc, subSvc, roomHub, logMgr, logOut)
	router := server.NewRouter(handler)

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           router,
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		logOut.Info("月光映 (MoonCast) 服务已启动", "listen", listenAddr, "data_dir", dataDir, "logs_dir", logsDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logOut.Error("HTTP 服务异常退出", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logOut.Info("正在优雅关闭月光映服务...")
	roomHub.CloseAll()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	_ = srv.Shutdown(shutCtx)
}