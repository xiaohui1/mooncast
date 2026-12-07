package migrate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
)

type SeedConfig struct {
	LitePan struct {
		QuarkCookie    string `json:"quark_cookie"`
		TMDBAPIKey     string `json:"mo_tmdb_api_key"`
		TMDBAPIHost    string `json:"mo_tmdb_api_host"`
		TMDBImageHost  string `json:"mo_tmdb_image_host"`
		TMDBLanguage   string `json:"mo_tmdb_language"`
		ProxyURL       string `json:"mo_proxy_url"`
		ProxyEnabled   string `json:"mo_proxy_enabled"`
		AdminUsername  string `json:"admin_username"`
	} `json:"litepan"`
	QuarkTV struct {
		DeviceID            string `json:"device_id"`
		RefreshToken        string `json:"refresh_token"`
		AccessToken         string `json:"access_token"`
		TokenExpiresAt      int64  `json:"token_expires_at"`
		TVUID               string `json:"tv_uid"`
		TVNickname          string `json:"tv_nickname"`
		PreferredResolution string `json:"preferred_resolution"`
		AllowDolby          bool   `json:"allow_dolby"`
	} `json:"quarktv"`
	PanSou struct {
		UserPlugins    []string `json:"user_plugins"`
		EnabledPlugins []string `json:"enabled_plugins"`
		Channels       []string `json:"channels"`
		Proxy          string   `json:"proxy"`
		MaxConcurrency int      `json:"max_concurrency"`
		MaxPages       int      `json:"max_pages"`
		CacheTTL       int      `json:"cache_ttl"`
	} `json:"pansou"`
	QASTasks []struct {
		TaskName string `json:"taskname"`
		ShareURL string `json:"shareurl"`
		SavePath string `json:"savepath"`
		Pattern  string `json:"pattern"`
		Replace  string `json:"replace"`
		EndDate  string `json:"enddate"`
		RunWeek  []int  `json:"runweek"`
	} `json:"qas_tasks"`
}

func probeWorkingProxy(candidates ...string) string {
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			continue
		}
		c := &http.Client{
			Timeout:   3 * time.Second,
			Transport: &http.Transport{Proxy: http.ProxyURL(u)},
		}
		req, _ := http.NewRequest(http.MethodHead, "https://api.themoviedb.org/3/configuration", nil)
		resp, err := c.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode > 0 {
				return raw
			}
		}
	}
	return ""
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomPassword() string {
	const chars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

func EnsureInitialized(ctx context.Context, db *database.DB, dataDir string, log *slog.Logger) error {
	imported, err := db.GetSetting(ctx, "seed_imported")
	if err != nil {
		return err
	}
	if imported != "1" {
		seedPath := filepath.Join(dataDir, "seed_config.json")
		if raw, err := os.ReadFile(seedPath); err == nil {
			var seed SeedConfig
			if jerr := json.Unmarshal(raw, &seed); jerr != nil {
				return fmt.Errorf("parse seed_config.json: %w", jerr)
			}
			workingProxy := probeWorkingProxy(
				seed.LitePan.ProxyURL,
				"http://127.0.0.1:7892",
				seed.PanSou.Proxy,
				"http://127.0.0.1:7890",
			)
			if workingProxy == "" {
				workingProxy = "http://127.0.0.1:7892"
			}
			pansouProxy := probeWorkingProxy(seed.PanSou.Proxy, "http://127.0.0.1:7892")
			if pansouProxy == "" {
				pansouProxy = workingProxy
			}

			username := strings.TrimSpace(seed.LitePan.AdminUsername)
			if username == "" {
				username = "admin"
			}
			lang := strings.TrimSpace(seed.LitePan.TMDBLanguage)
			if lang == "" {
				lang = "zh-CN"
			}
			apiHost := strings.TrimSpace(seed.LitePan.TMDBAPIHost)
			if apiHost == "" {
				apiHost = "https://api.themoviedb.org"
			}
			imgHost := strings.TrimSpace(seed.LitePan.TMDBImageHost)
			if imgHost == "" {
				imgHost = "https://image.tmdb.org"
			}
			res := strings.TrimSpace(seed.QuarkTV.PreferredResolution)
			if res == "" {
				res = "4k"
			}
			allowDolby := "0"
			if seed.QuarkTV.AllowDolby {
				allowDolby = "1"
			}
			pluginsJSON, _ := json.Marshal(seed.PanSou.EnabledPlugins)
			channelsJSON, _ := json.Marshal(seed.PanSou.Channels)
			maxConc := seed.PanSou.MaxConcurrency
			if maxConc <= 0 {
				maxConc = 200
			}
			maxPages := seed.PanSou.MaxPages
			if maxPages <= 0 {
				maxPages = 30
			}
			cacheTTL := seed.PanSou.CacheTTL
			if cacheTTL <= 0 {
				cacheTTL = 60
			}

			kv := map[string]string{
				"quark_cookie":                seed.LitePan.QuarkCookie,
				"quarktv_device_id":           seed.QuarkTV.DeviceID,
				"quarktv_refresh_token":       seed.QuarkTV.RefreshToken,
				"quarktv_access_token":        seed.QuarkTV.AccessToken,
				"quarktv_token_expires_at":    strconv.FormatInt(seed.QuarkTV.TokenExpiresAt, 10),
				"quarktv_uid":                 seed.QuarkTV.TVUID,
				"quarktv_nickname":            seed.QuarkTV.TVNickname,
				"quarktv_preferred_resolution": res,
				"quarktv_allow_dolby":         allowDolby,
				"tmdb_api_key":                seed.LitePan.TMDBAPIKey,
				"tmdb_api_host":               apiHost,
				"tmdb_image_host":             imgHost,
				"tmdb_language":               lang,
				"tmdb_proxy_url":              workingProxy,
				"pansou_plugins":              string(pluginsJSON),
				"pansou_channels":             string(channelsJSON),
				"pansou_proxy":                pansouProxy,
				"pansou_max_concurrency":      strconv.Itoa(maxConc),
				"pansou_max_pages":            strconv.Itoa(maxPages),
				"pansou_cache_ttl":            strconv.Itoa(cacheTTL),
				"admin_username":              username,
				"preview_ttl_minutes":         "30",
				"auth_enabled":                "1",
				"seed_imported":               "1",
			}
			if err := db.SetSettingsBatch(ctx, kv); err != nil {
				return err
			}

			for _, t := range seed.QASTasks {
				if strings.TrimSpace(t.ShareURL) == "" {
					continue
				}
				rw, _ := json.Marshal(t.RunWeek)
				_, _ = db.UpsertSubscription(ctx, &database.TVSubscription{
					TaskName:       t.TaskName,
					ShareURL:       t.ShareURL,
					TargetPath:     t.SavePath,
					IncludeRegex:   t.Pattern,
					ReplacePattern: t.Replace,
					RunWeeks:       string(rw),
					EndDate:        t.EndDate,
					LastStatus:     "已从原 Quark-auto-save 配置只读导入（默认暂停，避免与原服务冲突）",
					Enabled:        false,
				})
			}
			if log != nil {
				log.Info("已无损导入飞牛现有三项目配置",
					"plugins", len(seed.PanSou.EnabledPlugins),
					"channels", len(seed.PanSou.Channels),
					"qas_tasks", len(seed.QASTasks),
					"proxy", workingProxy,
				)
			}
		} else {
			_ = db.SetSettingsBatch(ctx, map[string]string{
				"admin_username":      "admin",
				"preview_ttl_minutes": "30",
				"auth_enabled":        "1",
				"tmdb_language":       "zh-CN",
				"tmdb_api_host":       "https://api.themoviedb.org",
				"tmdb_image_host":     "https://image.tmdb.org",
				"seed_imported":       "1",
			})
		}
	}

	// Ensure secrets & initial admin password exist
	if v, _ := db.GetSetting(ctx, "jwt_secret"); v == "" {
		_ = db.SetSetting(ctx, "jwt_secret", randomHex(32))
	}
	if v, _ := db.GetSetting(ctx, "stream_hmac_secret"); v == "" {
		_ = db.SetSetting(ctx, "stream_hmac_secret", randomHex(32))
	}
	if v, _ := db.GetSetting(ctx, "admin_password_hash"); v == "" {
		pwd := randomPassword()
		hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		if err := db.SetSetting(ctx, "admin_password_hash", string(hash)); err != nil {
			return err
		}
		user, _ := db.GetSetting(ctx, "admin_username")
		if user == "" {
			user = "admin"
			_ = db.SetSetting(ctx, "admin_username", user)
		}
		credPath := filepath.Join(dataDir, "init_credentials.txt")
		content := fmt.Sprintf("月映 · MoonCast 初始登录凭据\n用户名: %s\n初始密码: %s\n(可在设置页修改密码后删除此文件)\n", user, pwd)
		_ = os.WriteFile(credPath, []byte(content), 0o600)
		if log != nil {
			log.Info("已生成初始登录凭据", "username", user, "file", credPath)
		}
	}
		if v, _ := db.GetSetting(ctx, "allow_register"); v == "" {
		_ = db.SetSetting(ctx, "allow_register", "1")
	}
	if cnt, err := db.CountUsers(ctx); err == nil && cnt == 0 {
		user, _ := db.GetSetting(ctx, "admin_username")
		if user == "" {
			user = "admin"
		}
		hash, _ := db.GetSetting(ctx, "admin_password_hash")
		if hash != "" {
			_, _ = db.CreateUser(ctx, &database.User{
				Username:     user,
				DisplayName:  "管理员",
				PasswordHash: hash,
				Role:         "admin",
			})
			if log != nil {
				log.Info("已初始化管理员账户到多用户表", "username", user)
			}
		}
	}
	return nil
}
