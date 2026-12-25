package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

type DB struct {
	sql *sql.DB
}

func Open(dbPath string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	d := &DB{sql: db}
	if err := d.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

func (d *DB) ensureColumn(table, col, ddl string) error {
	rows, err := d.sql.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == col {
			return nil
		}
	}
	_, err = d.sql.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, ddl))
	return err
}

func (d *DB) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS app_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			display_name TEXT NOT NULL DEFAULT "",
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT "user",
			disabled INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS preview_sessions (
			id TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL DEFAULT 0,
			visitor_id TEXT NOT NULL DEFAULT "",
			share_url TEXT NOT NULL,
			share_pwd TEXT NOT NULL DEFAULT "",
			quark_tmp_dir_fid TEXT NOT NULL DEFAULT "",
			primary_fid TEXT NOT NULL DEFAULT "",
			file_name TEXT NOT NULL DEFAULT "",
			files_json TEXT NOT NULL DEFAULT "[]",
			media_type TEXT NOT NULL DEFAULT "movie",
			status TEXT NOT NULL DEFAULT "active",
			last_heartbeat_at INTEGER NOT NULL,
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_preview_status ON preview_sessions(status, last_heartbeat_at);`,
		`CREATE TABLE IF NOT EXISTS media_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 1,
			tmdb_id INTEGER NOT NULL DEFAULT 0,
			media_type TEXT NOT NULL DEFAULT "movie",
			title TEXT NOT NULL,
			original_title TEXT NOT NULL DEFAULT "",
			year TEXT NOT NULL DEFAULT "",
			overview TEXT NOT NULL DEFAULT "",
			poster_path TEXT NOT NULL DEFAULT "",
			backdrop_path TEXT NOT NULL DEFAULT "",
			rating REAL NOT NULL DEFAULT 0,
			genres TEXT NOT NULL DEFAULT "",
			quark_dir_fid TEXT NOT NULL DEFAULT "",
			share_url TEXT NOT NULL DEFAULT "",
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS media_episodes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			media_item_id INTEGER NOT NULL,
			season_num INTEGER NOT NULL DEFAULT 1,
			episode_num INTEGER NOT NULL DEFAULT 1,
			title TEXT NOT NULL DEFAULT "",
			overview TEXT NOT NULL DEFAULT "",
			still_path TEXT NOT NULL DEFAULT "",
			quark_fid TEXT NOT NULL,
			file_name TEXT NOT NULL DEFAULT "",
			file_size INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			FOREIGN KEY(media_item_id) REFERENCES media_items(id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ep_media ON media_episodes(media_item_id, season_num, episode_num);`,
		`CREATE TABLE IF NOT EXISTS tv_subscriptions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 1,
			media_item_id INTEGER NOT NULL DEFAULT 0,
			task_name TEXT NOT NULL,
			share_url TEXT NOT NULL,
			share_pwd TEXT NOT NULL DEFAULT "",
			target_dir_fid TEXT NOT NULL DEFAULT "",
			target_path TEXT NOT NULL DEFAULT "",
			include_regex TEXT NOT NULL DEFAULT "",
			replace_pattern TEXT NOT NULL DEFAULT "",
			run_weeks TEXT NOT NULL DEFAULT "[1,2,3,4,5,6,7]",
			end_date TEXT NOT NULL DEFAULT "",
			last_check_at INTEGER NOT NULL DEFAULT 0,
			last_episode_count INTEGER NOT NULL DEFAULT 0,
			last_status TEXT NOT NULL DEFAULT "",
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS watch_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			media_key TEXT NOT NULL,
			title TEXT NOT NULL,
			poster_path TEXT NOT NULL DEFAULT "",
			quark_fid TEXT NOT NULL DEFAULT "",
			episode_name TEXT NOT NULL DEFAULT "",
			position_sec REAL NOT NULL DEFAULT 0,
			duration_sec REAL NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			UNIQUE(user_id, media_key)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_watch_history_user ON watch_history(user_id, updated_at DESC);`,
		`CREATE TABLE IF NOT EXISTS user_search_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			keyword TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(user_id, keyword)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_search_history_user ON user_search_history(user_id, updated_at DESC);`,
		`CREATE TABLE IF NOT EXISTS skip_marks (
			user_id INTEGER NOT NULL,
			media_key TEXT NOT NULL,
			intro_sec REAL NOT NULL DEFAULT 0,
			outro_sec REAL NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(user_id, media_key)
		);`,
		`CREATE TABLE IF NOT EXISTS subtitle_bindings (
			user_id INTEGER NOT NULL DEFAULT 0,
			media_key TEXT NOT NULL,
			video_fid TEXT NOT NULL DEFAULT "",
			subtitle_fid TEXT NOT NULL DEFAULT "",
			subtitle_name TEXT NOT NULL DEFAULT "",
			source TEXT NOT NULL DEFAULT "quark",
			updated_at INTEGER NOT NULL,
			PRIMARY KEY(user_id, media_key, video_fid)
		);`,
		`CREATE TABLE IF NOT EXISTS online_subtitle_cache (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			norm_title TEXT NOT NULL,
			year TEXT NOT NULL DEFAULT '',
			season_ep TEXT NOT NULL DEFAULT '',
			release_tag TEXT NOT NULL DEFAULT '',
			subtitle_name TEXT NOT NULL,
			ext TEXT NOT NULL DEFAULT 'srt',
			language TEXT NOT NULL DEFAULT '',
			provider TEXT NOT NULL DEFAULT 'xunlei',
			remote_url TEXT NOT NULL DEFAULT '',
			content_hash TEXT NOT NULL,
			file_path TEXT NOT NULL,
			file_size INTEGER NOT NULL DEFAULT 0,
			offset_sec REAL NOT NULL DEFAULT 0,
			use_count INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(norm_title, season_ep, content_hash)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_online_sub_lookup ON online_subtitle_cache(norm_title, season_ep, updated_at DESC);`,
	}
	for _, s := range stmts {
		if _, err := d.sql.Exec(s); err != nil {
			return err
		}
	}
	// Guest preview rate-limit event log
	_, _ = d.sql.Exec(`CREATE TABLE IF NOT EXISTS guest_preview_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ip TEXT NOT NULL,
		visitor_id TEXT NOT NULL DEFAULT "",
		share_key TEXT NOT NULL DEFAULT "",
		created_at INTEGER NOT NULL
	)`)
	_, _ = d.sql.Exec(`CREATE INDEX IF NOT EXISTS idx_guest_evt_ip ON guest_preview_events(ip, created_at DESC)`)
	_, _ = d.sql.Exec(`CREATE INDEX IF NOT EXISTS idx_guest_evt_vid ON guest_preview_events(visitor_id, created_at DESC)`)

	// Idempotent column upgrades for existing DBs
	if err := d.ensureColumn("preview_sessions", "user_id", `INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := d.ensureColumn("preview_sessions", "visitor_id", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("preview_sessions", "total_bytes", `INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := d.ensureColumn("preview_sessions", "share_pwd_id", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("preview_sessions", "share_fid_map", `TEXT NOT NULL DEFAULT "{}"`); err != nil {
		return err
	}
	if err := d.ensureColumn("watch_history", "share_url", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("watch_history", "share_pwd", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("watch_history", "share_fid", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("watch_history", "tmdb_id", `INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_items", "metadata_source", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_items", "metadata_source_id", `TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_items", "metadata_revision", `INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_items", "user_id", `INTEGER NOT NULL DEFAULT 1`); err != nil {
		return err
	}
	if err := d.ensureColumn("tv_subscriptions", "user_id", `INTEGER NOT NULL DEFAULT 1`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_items", "share_pwd", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_items", "share_sub_path", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("tv_subscriptions", "share_sub_path", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_episodes", "parent_dir_fid", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	if err := d.ensureColumn("media_episodes", "folder_name", `TEXT NOT NULL DEFAULT ""`); err != nil {
		return err
	}
	_, _ = d.sql.Exec(`CREATE INDEX IF NOT EXISTS idx_media_user ON media_items(user_id, updated_at DESC)`)
	_, _ = d.sql.Exec(`CREATE INDEX IF NOT EXISTS idx_sub_user ON tv_subscriptions(user_id, id DESC)`)
	defaults := map[string]string{
		"tmp_quark_path":         "/_MoonCast_Tmp",
		"library_quark_path":     "/MoonCast_Library",
		"guest_hourly_limit":     "3",
		"guest_daily_limit":      "8",
		"guest_max_concurrent":   "1",
		"guest_max_resolution":   "4k",
		"require_login":          "0",
		"guest_search_enabled":   "1",
		"track_schedules_json":    `[{"mode":"daily","days":[],"time":"03:00"}]`,
		"track_schedule_enabled":  "1",
		"track_auto_find_enabled": "0",
		"preview_cache_hours":    "72",
		"preview_cache_max_gb":   "500",
		"original_stream_mode":   "pc_direct",
	}
	now := time.Now().Unix()
	for k, v := range defaults {
		_, _ = d.sql.Exec(`INSERT OR IGNORE INTO app_settings(key, value, updated_at) VALUES(?,?,?)`, k, v, now)
	}
	var v163PreviewMig string
	_ = d.sql.QueryRow(`SELECT value FROM app_settings WHERE key='preview_cache_hours_v163_migrated'`).Scan(&v163PreviewMig)
	if v163PreviewMig != "1" {
		_, _ = d.sql.Exec(`INSERT INTO app_settings(key, value, updated_at) VALUES('preview_cache_hours','72',?) ON CONFLICT(key) DO UPDATE SET value='72', updated_at=excluded.updated_at`, now)
		_, _ = d.sql.Exec(`INSERT INTO app_settings(key, value, updated_at) VALUES('preview_cache_hours_v163_migrated','1',?) ON CONFLICT(key) DO UPDATE SET value='1', updated_at=excluded.updated_at`, now)
	}
	var v1Done string
	_ = d.sql.QueryRow(`SELECT value FROM app_settings WHERE key='v1_reg_closed'`).Scan(&v1Done)
	if v1Done == "" {
		_, _ = d.sql.Exec(`INSERT INTO app_settings(key, value, updated_at) VALUES('allow_register','0',?) ON CONFLICT(key) DO UPDATE SET value='0', updated_at=excluded.updated_at`, now)
		_, _ = d.sql.Exec(`INSERT INTO app_settings(key, value, updated_at) VALUES('v1_reg_closed','1',?) ON CONFLICT(key) DO UPDATE SET value='1', updated_at=excluded.updated_at`, now)
	}
	// Backfill empty share_url on legacy watch_history rows whose media_key already encodes "share:http..."
	_, _ = d.sql.Exec(`UPDATE watch_history SET share_url = substr(media_key, 7) WHERE (share_url IS NULL OR share_url = '') AND (media_key LIKE 'share:https://%' OR media_key LIKE 'share:http://%')`)
	return nil
}

// ---- Settings ----

func (d *DB) GetSetting(ctx context.Context, key string) (string, error) {
	var v string
	err := d.sql.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (d *DB) SetSetting(ctx context.Context, key, value string) error {
	now := time.Now().Unix()
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO app_settings(key, value, updated_at) VALUES(?,?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, value, now)
	return err
}

func (d *DB) SetSettingsBatch(ctx context.Context, kv map[string]string) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO app_settings(key, value, updated_at) VALUES(?,?,?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for k, v := range kv {
		if _, err := stmt.ExecContext(ctx, k, v, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) GetAllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT key, value FROM app_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---- Users ----

type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"` // "admin" | "user"
	Disabled     bool   `json:"disabled"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

func (d *DB) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (d *DB) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role="admin" AND disabled=0`).Scan(&n)
	return n, err
}

func (d *DB) CreateUser(ctx context.Context, u *User) (int64, error) {
	now := time.Now().Unix()
	if u.CreatedAt == 0 {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	if u.DisplayName == "" {
		u.DisplayName = u.Username
	}
	if u.Role != "admin" {
		u.Role = "user"
	}
	dis := 0
	if u.Disabled {
		dis = 1
	}
	res, err := d.sql.ExecContext(ctx,
		`INSERT INTO users(username, display_name, password_hash, role, disabled, created_at, updated_at) VALUES(?,?,?,?,?,?,?)`,
		u.Username, u.DisplayName, u.PasswordHash, u.Role, dis, u.CreatedAt, u.UpdatedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	u.ID = id
	return id, err
}

func (d *DB) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	var u User
	var dis int
	err := d.sql.QueryRowContext(ctx,
		`SELECT id, username, display_name, password_hash, role, disabled, created_at, updated_at FROM users WHERE username=?`, username).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &dis, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.Disabled = dis == 1
	return &u, nil
}

func (d *DB) GetUserByID(ctx context.Context, id int64) (*User, error) {
	var u User
	var dis int
	err := d.sql.QueryRowContext(ctx,
		`SELECT id, username, display_name, password_hash, role, disabled, created_at, updated_at FROM users WHERE id=?`, id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &dis, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.Disabled = dis == 1
	return &u, nil
}

func (d *DB) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, username, display_name, password_hash, role, disabled, created_at, updated_at FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var dis int
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &dis, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		u.Disabled = dis == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

func (d *DB) UpdateUser(ctx context.Context, u *User) error {
	u.UpdatedAt = time.Now().Unix()
	dis := 0
	if u.Disabled {
		dis = 1
	}
	_, err := d.sql.ExecContext(ctx,
		`UPDATE users SET username=?, display_name=?, password_hash=?, role=?, disabled=?, updated_at=? WHERE id=?`,
		u.Username, u.DisplayName, u.PasswordHash, u.Role, dis, u.UpdatedAt, u.ID)
	return err
}

func (d *DB) DeleteUser(ctx context.Context, id int64) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM users WHERE id=?`, id)
	return err
}

// ---- Preview Sessions ----

type SavedPreviewFile struct {
	FID          string `json:"fid"`
	FileName     string `json:"file_name"`
	RelPath      string `json:"rel_path,omitempty"`
	ParentDirFID string `json:"parent_dir_fid,omitempty"`
	Size         int64  `json:"size"`
	IsVideo      bool   `json:"is_video"`
	IsSubtitle   bool   `json:"is_subtitle,omitempty"`
}

type PreviewSession struct {
	ID             string                      `json:"id"`
	UserID         int64                       `json:"user_id"`
	VisitorID      string                      `json:"visitor_id,omitempty"`
	ShareURL       string                      `json:"share_url"`
	SharePwd       string                      `json:"share_pwd"`
	SharePwdID     string                      `json:"share_pwd_id,omitempty"`
	QuarkTmpDirFID string                      `json:"quark_tmp_dir_fid"`
	PrimaryFID     string                      `json:"primary_fid"`
	FileName       string                      `json:"file_name"`
	Files          []SavedPreviewFile          `json:"files"`
	ShareFIDMap    map[string]SavedPreviewFile `json:"share_fid_map,omitempty"`
	TotalBytes     int64                       `json:"total_bytes"`
	MediaType      string                      `json:"media_type"`
	Status         string                      `json:"status"`
	LastHeartbeat  int64                       `json:"last_heartbeat_at"`
	CreatedAt      int64                       `json:"created_at"`
}

func (d *DB) CreatePreviewSession(ctx context.Context, s *PreviewSession) error {
	raw, _ := json.Marshal(s.Files)
	mapRaw, _ := json.Marshal(s.ShareFIDMap)
	if len(mapRaw) == 0 || string(mapRaw) == "null" {
		mapRaw = []byte("{}")
	}
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO preview_sessions(id, user_id, visitor_id, share_url, share_pwd, share_pwd_id, quark_tmp_dir_fid, primary_fid, file_name, files_json, share_fid_map, total_bytes, media_type, status, last_heartbeat_at, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.ID, s.UserID, s.VisitorID, s.ShareURL, s.SharePwd, s.SharePwdID, s.QuarkTmpDirFID, s.PrimaryFID, s.FileName, string(raw), string(mapRaw), s.TotalBytes, s.MediaType, s.Status, s.LastHeartbeat, s.CreatedAt)
	return err
}

func scanPreviewRow(scanner interface{ Scan(...any) error }) (PreviewSession, error) {
	var s PreviewSession
	var filesRaw, mapRaw string
	err := scanner.Scan(&s.ID, &s.UserID, &s.VisitorID, &s.ShareURL, &s.SharePwd, &s.SharePwdID, &s.QuarkTmpDirFID, &s.PrimaryFID, &s.FileName, &filesRaw, &mapRaw, &s.TotalBytes, &s.MediaType, &s.Status, &s.LastHeartbeat, &s.CreatedAt)
	if err != nil {
		return s, err
	}
	_ = json.Unmarshal([]byte(filesRaw), &s.Files)
	_ = json.Unmarshal([]byte(mapRaw), &s.ShareFIDMap)
	if s.ShareFIDMap == nil {
		s.ShareFIDMap = map[string]SavedPreviewFile{}
	}
	return s, nil
}

func (d *DB) GetPreviewSession(ctx context.Context, id string) (*PreviewSession, error) {
	s, err := scanPreviewRow(d.sql.QueryRowContext(ctx,
		`SELECT id, user_id, visitor_id, share_url, share_pwd, share_pwd_id, quark_tmp_dir_fid, primary_fid, file_name, files_json, share_fid_map, total_bytes, media_type, status, last_heartbeat_at, created_at
		 FROM preview_sessions WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (d *DB) TouchPreviewHeartbeat(ctx context.Context, id string) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE preview_sessions SET last_heartbeat_at=? WHERE id=? AND status="active"`, time.Now().Unix(), id)
	return err
}

func (d *DB) UpdatePreviewStatus(ctx context.Context, id, status string) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE preview_sessions SET status=? WHERE id=?`, status, id)
	return err
}

func (d *DB) UpdatePreviewFiles(ctx context.Context, id string, files []SavedPreviewFile, primaryFID string) error {
	raw, _ := json.Marshal(files)
	_, err := d.sql.ExecContext(ctx, `UPDATE preview_sessions SET files_json=?, primary_fid=?, last_heartbeat_at=? WHERE id=?`, string(raw), primaryFID, time.Now().Unix(), id)
	return err
}

func (d *DB) ListExpiredActivePreviews(ctx context.Context, cutoffUnix int64) ([]PreviewSession, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, user_id, visitor_id, share_url, share_pwd, share_pwd_id, quark_tmp_dir_fid, primary_fid, file_name, files_json, share_fid_map, total_bytes, media_type, status, last_heartbeat_at, created_at
		 FROM preview_sessions WHERE status IN ('active','cached') AND last_heartbeat_at < ? ORDER BY last_heartbeat_at ASC`, cutoffUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PreviewSession
	for rows.Next() {
		s, err := scanPreviewRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) ListCachedOrActivePreviews(ctx context.Context) ([]PreviewSession, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, user_id, visitor_id, share_url, share_pwd, share_pwd_id, quark_tmp_dir_fid, primary_fid, file_name, files_json, share_fid_map, total_bytes, media_type, status, last_heartbeat_at, created_at
		 FROM preview_sessions WHERE status IN ('active','cached') ORDER BY last_heartbeat_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PreviewSession
	for rows.Next() {
		s, err := scanPreviewRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) FindLatestPreviewByShareURL(ctx context.Context, userID int64, shareURL string) (*PreviewSession, error) {
	shareURL = strings.TrimSpace(shareURL)
	if shareURL == "" {
		return nil, nil
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, user_id, visitor_id, share_url, share_pwd, share_pwd_id, quark_tmp_dir_fid, primary_fid, file_name, files_json, share_fid_map, total_bytes, media_type, status, last_heartbeat_at, created_at
		 FROM preview_sessions WHERE share_url=? ORDER BY last_heartbeat_at DESC LIMIT 10`, shareURL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fallback *PreviewSession
	for rows.Next() {
		s, err := scanPreviewRow(rows)
		if err != nil {
			continue
		}
		if s.UserID == userID {
			return &s, nil
		}
		if fallback == nil && s.UserID == 0 {
			cp := s
			fallback = &cp
		}
	}
	return fallback, rows.Err()
}

func (d *DB) UpdatePreviewCacheMeta(ctx context.Context, id string, totalBytes int64, shareFIDMap map[string]SavedPreviewFile, tmpDirFID string) error {
	mapRaw, _ := json.Marshal(shareFIDMap)
	if len(mapRaw) == 0 || string(mapRaw) == "null" {
		mapRaw = []byte("{}")
	}
	_, err := d.sql.ExecContext(ctx,
		`UPDATE preview_sessions SET total_bytes=?, share_fid_map=?, quark_tmp_dir_fid=CASE WHEN ?!='' THEN ? ELSE quark_tmp_dir_fid END, last_heartbeat_at=? WHERE id=?`,
		totalBytes, string(mapRaw), tmpDirFID, tmpDirFID, time.Now().Unix(), id)
	return err
}

func (d *DB) FindReusableCachedPreview(ctx context.Context, sharePwdID, shareFID string, minHeartbeat int64) (*PreviewSession, error) {
	if sharePwdID == "" || shareFID == "" {
		return nil, nil
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, user_id, visitor_id, share_url, share_pwd, share_pwd_id, quark_tmp_dir_fid, primary_fid, file_name, files_json, share_fid_map, total_bytes, media_type, status, last_heartbeat_at, created_at
		 FROM preview_sessions WHERE status IN ('active','cached') AND share_pwd_id=? AND last_heartbeat_at>=? ORDER BY last_heartbeat_at DESC LIMIT 20`,
		sharePwdID, minHeartbeat)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		s, err := scanPreviewRow(rows)
		if err != nil {
			continue
		}
		if _, ok := s.ShareFIDMap[shareFID]; ok {
			return &s, nil
		}
	}
	return nil, rows.Err()
}

func (d *DB) DemoteGuestActivePreviews(ctx context.Context, visitorID string, keepID string) {
	if visitorID == "" {
		return
	}
	_, _ = d.sql.ExecContext(ctx,
		`UPDATE preview_sessions SET status='cached' WHERE user_id=0 AND visitor_id=? AND status='active' AND id!=?`,
		visitorID, keepID)
}

func (d *DB) RecordGuestPreview(ctx context.Context, ip, visitorID, shareKey string) error {
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO guest_preview_events(ip, visitor_id, share_key, created_at) VALUES(?,?,?,?)`,
		ip, visitorID, shareKey, time.Now().Unix())
	return err
}

func (d *DB) CountGuestPreviewsSince(ctx context.Context, ip, visitorID string, sinceUnix int64) (int, error) {
	var cnt int
	var err error
	if visitorID != "" {
		err = d.sql.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM guest_preview_events WHERE created_at >= ? AND (ip = ? OR visitor_id = ?)`,
			sinceUnix, ip, visitorID).Scan(&cnt)
	} else {
		err = d.sql.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM guest_preview_events WHERE created_at >= ? AND ip = ?`,
			sinceUnix, ip).Scan(&cnt)
	}
	return cnt, err
}

func (d *DB) ListActivePreviews(ctx context.Context) ([]PreviewSession, error) {
	return d.ListExpiredActivePreviews(ctx, time.Now().Unix()+86400*365)
}

func (d *DB) HasOtherActiveOrCachedPreviewByDirFID(ctx context.Context, dirFID, excludeSessionID string) (bool, error) {
	dirFID = strings.TrimSpace(dirFID)
	if dirFID == "" {
		return false, nil
	}
	var cnt int
	err := d.sql.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM preview_sessions WHERE quark_tmp_dir_fid=? AND id<>? AND status IN ('active','cached')`,
		dirFID, excludeSessionID,
	).Scan(&cnt)
	if err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func (d *DB) DowngradeStaleActivePreviews(ctx context.Context, staleBeforeUnix int64) (int64, error) {
	res, err := d.sql.ExecContext(ctx,
		`UPDATE preview_sessions SET status='cached' WHERE status='active' AND last_heartbeat_at < ?`,
		staleBeforeUnix,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *DB) ReactivatePreviewSession(ctx context.Context, sessionID string) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE preview_sessions SET status='active', last_heartbeat_at=? WHERE id=?`,
		time.Now().Unix(), sessionID,
	)
	return err
}

// ---- Library & Episodes (User-Isolated) ----

type MediaItem struct {
	MetadataSource   string `json:"metadata_source,omitempty"`
	MetadataSourceID string `json:"metadata_source_id,omitempty"`
	MetadataRevision int64  `json:"metadata_revision"`

	ID              int64          `json:"id"`
	UserID          int64          `json:"user_id"`
	TMDBID          int            `json:"tmdb_id"`
	MediaType       string         `json:"media_type"`
	Title           string         `json:"title"`
	OriginalTitle   string         `json:"original_title"`
	Year            string         `json:"year"`
	Overview        string         `json:"overview"`
	PosterPath      string         `json:"poster_path"`
	BackdropPath    string         `json:"backdrop_path"`
	Rating          float64        `json:"rating"`
	Genres          string         `json:"genres"`
	QuarkDirFID     string         `json:"quark_dir_fid"`
	ShareURL        string         `json:"share_url"`
	SharePwd        string         `json:"share_pwd,omitempty"`
	ShareSubPath    string         `json:"share_sub_path,omitempty"`
	TrackingEnabled bool           `json:"tracking_enabled"`
	CreatedAt       int64          `json:"created_at"`
	UpdatedAt       int64          `json:"updated_at"`
	EpisodeCount    int            `json:"episode_count,omitempty"`
	Episodes        []MediaEpisode `json:"episodes,omitempty"`
}

type MediaEpisode struct {
	ID           int64  `json:"id"`
	MediaItemID  int64  `json:"media_item_id"`
	SeasonNum    int    `json:"season_num"`
	EpisodeNum   int    `json:"episode_num"`
	Title        string `json:"title"`
	Overview     string `json:"overview"`
	StillPath    string `json:"still_path"`
	QuarkFID     string `json:"quark_fid"`
	ParentDirFID string `json:"parent_dir_fid,omitempty"`
	FolderName   string `json:"folder_name,omitempty"`
	FileName     string `json:"file_name"`
	FileSize     int64  `json:"file_size"`
	CreatedAt    int64  `json:"created_at"`
}

func (d *DB) InsertMediaItem(ctx context.Context, m *MediaItem) (int64, error) {
	now := time.Now().Unix()
	if m.CreatedAt == 0 {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	if m.UserID <= 0 {
		m.UserID = 1
	}
	res, err := d.sql.ExecContext(ctx,
		`INSERT INTO media_items(user_id, metadata_source, metadata_source_id, metadata_revision, tmdb_id, media_type, title, original_title, year, overview, poster_path, backdrop_path, rating, genres, quark_dir_fid, share_url, share_pwd, share_sub_path, created_at, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.UserID, m.MetadataSource, m.MetadataSourceID, m.MetadataRevision, m.TMDBID, m.MediaType, m.Title, m.OriginalTitle, m.Year, m.Overview, m.PosterPath, m.BackdropPath, m.Rating, m.Genres, m.QuarkDirFID, m.ShareURL, m.SharePwd, m.ShareSubPath, m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	m.ID = id
	return id, err
}

func (d *DB) UpdateMediaItem(ctx context.Context, m *MediaItem) error {
	ok, err := d.UpdateMediaMetadata(ctx, m)
	if err == nil && !ok {
		return ErrMetadataConflict
	}
	return err
}

var ErrMetadataConflict = errors.New("媒体元数据已变更，请刷新后重试")

// UpdateMediaMetadata only updates the owner's expected revision. A stale
// background scrape must never overwrite a more recent manual selection.
func (d *DB) UpdateMediaMetadata(ctx context.Context, m *MediaItem) (bool, error) {
	now := time.Now().Unix()
	res, err := d.sql.ExecContext(ctx,
		`UPDATE media_items SET metadata_source=?, metadata_source_id=?, metadata_revision=metadata_revision+1,
		 tmdb_id=?, media_type=?, title=?, original_title=?, year=?, overview=?, poster_path=?, backdrop_path=?,
		 rating=?, genres=?, updated_at=? WHERE id=? AND user_id=? AND metadata_revision=?`,
		m.MetadataSource, m.MetadataSourceID, m.TMDBID, m.MediaType, m.Title, m.OriginalTitle, m.Year,
		m.Overview, m.PosterPath, m.BackdropPath, m.Rating, m.Genres, now, m.ID, m.UserID, m.MetadataRevision)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	m.MetadataRevision++
	m.UpdatedAt = now
	return true, nil
}

func (d *DB) UpdateMediaItemPoster(ctx context.Context, id int64, posterPath, backdropPath string) error {
	posterPath = strings.TrimSpace(posterPath)
	backdropPath = strings.TrimSpace(backdropPath)
	if id <= 0 || (posterPath == "" && backdropPath == "") {
		return nil
	}
	var setParts []string
	var args []any
	if posterPath != "" {
		setParts = append(setParts, "poster_path=?")
		args = append(args, posterPath)
	}
	if backdropPath != "" {
		setParts = append(setParts, "backdrop_path=?")
		args = append(args, backdropPath)
	}
	setParts = append(setParts, "updated_at=?")
	args = append(args, time.Now().Unix(), id)
	q := "UPDATE media_items SET " + strings.Join(setParts, ", ") + " WHERE id=?"
	_, err := d.sql.ExecContext(ctx, q, args...)
	return err
}

// RepairMediaImages must not overwrite a newer manual selection or invalidate an in-flight initial scrape.
func (d *DB) RepairMediaImages(ctx context.Context, m *MediaItem, poster, backdrop string) (bool, error) {
	res, err := d.sql.ExecContext(ctx, `UPDATE media_items SET poster_path=COALESCE(NULLIF(?,''),poster_path),
 backdrop_path=COALESCE(NULLIF(?,''),backdrop_path) WHERE id=? AND user_id=? AND metadata_revision=?`,
		poster, backdrop, m.ID, m.UserID, m.MetadataRevision)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (d *DB) ListReferencedPosterPaths(ctx context.Context) ([]string, error) {
	queries := []string{
		`SELECT poster_path FROM media_items WHERE TRIM(COALESCE(poster_path,'')) != ''`,
		`SELECT backdrop_path FROM media_items WHERE TRIM(COALESCE(backdrop_path,'')) != ''`,
		`SELECT still_path FROM media_episodes WHERE TRIM(COALESCE(still_path,'')) != ''`,
		`SELECT poster_path FROM watch_history WHERE TRIM(COALESCE(poster_path,'')) != ''`,
	}
	seen := make(map[string]struct{})
	var out []string
	for _, q := range queries {
		rows, err := d.sql.QueryContext(ctx, q)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				_ = rows.Close()
				return nil, err
			}
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

func (d *DB) UpdateMediaItemShare(ctx context.Context, id int64, shareURL, sharePwd string) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE media_items SET share_url=?, share_pwd=?, updated_at=? WHERE id=?`,
		shareURL, sharePwd, time.Now().Unix(), id)
	return err
}

func (d *DB) UpdateMediaItemSourceAndDir(ctx context.Context, id int64, shareURL, sharePwd, shareSubPath, quarkDirFID string) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE media_items SET share_url=?, share_pwd=?, share_sub_path=?, quark_dir_fid=?, updated_at=? WHERE id=?`,
		shareURL, sharePwd, shareSubPath, quarkDirFID, time.Now().Unix(), id)
	return err
}

func (d *DB) InsertMediaEpisode(ctx context.Context, ep *MediaEpisode) (int64, error) {
	if ep.CreatedAt == 0 {
		ep.CreatedAt = time.Now().Unix()
	}
	res, err := d.sql.ExecContext(ctx,
		`INSERT INTO media_episodes(media_item_id, season_num, episode_num, title, overview, still_path, quark_fid, parent_dir_fid, folder_name, file_name, file_size, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		ep.MediaItemID, ep.SeasonNum, ep.EpisodeNum, ep.Title, ep.Overview, ep.StillPath, ep.QuarkFID, ep.ParentDirFID, ep.FolderName, ep.FileName, ep.FileSize, ep.CreatedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	ep.ID = id
	return id, err
}

// SaveMediaEpisodesBatch 在单个 SQLite 事务内批量写入剧集（可选全量替换与规范化多季标题），返回入库后的完整剧集列表。
func (d *DB) SaveMediaEpisodesBatch(ctx context.Context, mediaItemID int64, eps []MediaEpisode, replaceAll bool, normalizeTV bool) ([]MediaEpisode, error) {
	if mediaItemID <= 0 {
		return nil, nil
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if replaceAll {
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_episodes WHERE media_item_id=?`, mediaItemID); err != nil {
			return nil, err
		}
	}

	if len(eps) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO media_episodes(media_item_id, season_num, episode_num, title, overview, still_path, quark_fid, parent_dir_fid, folder_name, file_name, file_size, created_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return nil, err
		}
		now := time.Now().Unix()
		for i := range eps {
			ep := eps[i]
			if ep.MediaItemID == 0 {
				ep.MediaItemID = mediaItemID
			}
			if ep.CreatedAt == 0 {
				ep.CreatedAt = now
			}
			if _, err := stmt.ExecContext(ctx, ep.MediaItemID, ep.SeasonNum, ep.EpisodeNum, ep.Title, ep.Overview, ep.StillPath, ep.QuarkFID, ep.ParentDirFID, ep.FolderName, ep.FileName, ep.FileSize, ep.CreatedAt); err != nil {
				_ = stmt.Close()
				return nil, err
			}
		}
		if err := stmt.Close(); err != nil {
			return nil, err
		}
	}

	if normalizeTV {
		if err := normalizeTVEpisodeTitlesExec(ctx, tx, mediaItemID); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.ListMediaEpisodes(ctx, mediaItemID)
}

func (d *DB) ListMediaItems(ctx context.Context, userID int64, mediaType, q string) ([]MediaItem, error) {
	query := `SELECT m.id, m.user_id, m.metadata_source, m.metadata_source_id, m.metadata_revision, m.tmdb_id, m.media_type, m.title, m.original_title, m.year, m.overview, m.poster_path, m.backdrop_path, m.rating, m.genres, m.quark_dir_fid, m.share_url, m.share_pwd, m.share_sub_path, m.created_at, m.updated_at,
		(SELECT COUNT(*) FROM media_episodes e WHERE e.media_item_id = m.id) AS ep_cnt,
		(SELECT COALESCE(MAX(enabled),0) FROM tv_subscriptions t WHERE t.media_item_id = m.id) AS tr_en
		FROM media_items m WHERE m.user_id=?`
	args := []any{userID}
	if mediaType != "" && mediaType != "all" {
		query += ` AND m.media_type=?`
		args = append(args, mediaType)
	}
	if q != "" {
		query += ` AND (m.title LIKE ? OR m.original_title LIKE ?)`
		args = append(args, "%"+q+"%", "%"+q+"%")
	}
	query += ` ORDER BY m.updated_at DESC, m.id DESC`
	rows, err := d.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaItem
	for rows.Next() {
		var m MediaItem
		var trEn int
		if err := rows.Scan(&m.ID, &m.UserID, &m.MetadataSource, &m.MetadataSourceID, &m.MetadataRevision, &m.TMDBID, &m.MediaType, &m.Title, &m.OriginalTitle, &m.Year, &m.Overview, &m.PosterPath, &m.BackdropPath, &m.Rating, &m.Genres, &m.QuarkDirFID, &m.ShareURL, &m.SharePwd, &m.ShareSubPath, &m.CreatedAt, &m.UpdatedAt, &m.EpisodeCount, &trEn); err != nil {
			return nil, err
		}
		m.TrackingEnabled = trEn == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *DB) GetMediaItem(ctx context.Context, id int64) (*MediaItem, error) {
	var m MediaItem
	var trEn int
	err := d.sql.QueryRowContext(ctx,
		`SELECT m.id, m.user_id, m.metadata_source, m.metadata_source_id, m.metadata_revision, m.tmdb_id, m.media_type, m.title, m.original_title, m.year, m.overview, m.poster_path, m.backdrop_path, m.rating, m.genres, m.quark_dir_fid, m.share_url, m.share_pwd, m.share_sub_path, m.created_at, m.updated_at,
		 (SELECT COALESCE(MAX(enabled),0) FROM tv_subscriptions t WHERE t.media_item_id = m.id)
		 FROM media_items m WHERE m.id=?`, id).
		Scan(&m.ID, &m.UserID, &m.MetadataSource, &m.MetadataSourceID, &m.MetadataRevision, &m.TMDBID, &m.MediaType, &m.Title, &m.OriginalTitle, &m.Year, &m.Overview, &m.PosterPath, &m.BackdropPath, &m.Rating, &m.Genres, &m.QuarkDirFID, &m.ShareURL, &m.SharePwd, &m.ShareSubPath, &m.CreatedAt, &m.UpdatedAt, &trEn)
	m.TrackingEnabled = trEn == 1
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	eps, err := d.ListMediaEpisodes(ctx, id)
	if err != nil {
		return nil, err
	}
	m.Episodes = eps
	m.EpisodeCount = len(eps)
	return &m, nil
}

func (d *DB) ListMediaEpisodes(ctx context.Context, mediaItemID int64) ([]MediaEpisode, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, media_item_id, season_num, episode_num, title, overview, still_path, quark_fid, parent_dir_fid, folder_name, file_name, file_size, created_at
		 FROM media_episodes WHERE media_item_id=? ORDER BY season_num ASC, episode_num ASC, id ASC`, mediaItemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaEpisode
	for rows.Next() {
		var e MediaEpisode
		if err := rows.Scan(&e.ID, &e.MediaItemID, &e.SeasonNum, &e.EpisodeNum, &e.Title, &e.Overview, &e.StillPath, &e.QuarkFID, &e.ParentDirFID, &e.FolderName, &e.FileName, &e.FileSize, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (d *DB) DeleteMediaEpisodesByItem(ctx context.Context, mediaItemID int64) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM media_episodes WHERE media_item_id=?`, mediaItemID)
	return err
}

func (d *DB) DeleteMediaItem(ctx context.Context, id int64) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM media_items WHERE id=?`, id)
	return err
}

func (d *DB) GetUserMediaItemByQuarkDir(ctx context.Context, userID int64, dirFID string) (*MediaItem, error) {
	if userID <= 0 || strings.TrimSpace(dirFID) == "" {
		return nil, nil
	}
	var id int64
	err := d.sql.QueryRowContext(ctx,
		`SELECT id FROM media_items WHERE user_id=? AND quark_dir_fid=? ORDER BY id DESC LIMIT 1`,
		userID, dirFID,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d.GetMediaItem(ctx, id)
}

func (d *DB) HasOtherMediaItemByQuarkDir(ctx context.Context, dirFID string, excludeID int64) (bool, error) {
	dirFID = strings.TrimSpace(dirFID)
	if dirFID == "" {
		return false, nil
	}
	var exists int
	err := d.sql.QueryRowContext(ctx,
		`SELECT CASE
			WHEN EXISTS(SELECT 1 FROM media_items WHERE quark_dir_fid=? AND id<>?)
			  OR EXISTS(SELECT 1 FROM media_episodes WHERE parent_dir_fid=? AND media_item_id<>?)
			THEN 1 ELSE 0
		END`,
		dirFID, excludeID, dirFID, excludeID,
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists == 1, nil
}

type sqlExecQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func normalizeTVEpisodeTitlesExec(ctx context.Context, eq sqlExecQuerier, mediaItemID int64) error {
	rows, err := eq.QueryContext(ctx,
		`SELECT id, season_num, episode_num FROM media_episodes WHERE media_item_id=? ORDER BY season_num ASC, episode_num ASC, id ASC`,
		mediaItemID,
	)
	if err != nil {
		return err
	}
	type epRow struct {
		id     int64
		season int
		epNum  int
	}
	var eps []epRow
	seasons := make(map[int]struct{})
	maxSeason := 0
	for rows.Next() {
		var r epRow
		if err := rows.Scan(&r.id, &r.season, &r.epNum); err != nil {
			_ = rows.Close()
			return err
		}
		eps = append(eps, r)
		if r.epNum > 0 {
			se := r.season
			if se <= 0 {
				se = 1
			}
			seasons[se] = struct{}{}
			if se > maxSeason {
				maxSeason = se
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	multiSeason := len(seasons) > 1 || maxSeason > 1
	for _, ep := range eps {
		if ep.epNum <= 0 {
			continue
		}
		se := ep.season
		if se <= 0 {
			se = 1
		}
		var title string
		if multiSeason {
			title = fmt.Sprintf("第%d季 第%d集", se, ep.epNum)
		} else {
			title = fmt.Sprintf("第%d集", ep.epNum)
		}
		if _, err := eq.ExecContext(ctx, `UPDATE media_episodes SET title=? WHERE id=?`, title, ep.id); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) NormalizeTVEpisodeTitles(ctx context.Context, mediaItemID int64) error {
	if mediaItemID <= 0 {
		return nil
	}
	return normalizeTVEpisodeTitlesExec(ctx, d.sql, mediaItemID)
}

func (d *DB) FindMergeTargetTV(ctx context.Context, userID int64, tmdbID int, title string, excludeID int64) (*MediaItem, error) {
	if userID <= 0 {
		return nil, nil
	}
	if tmdbID > 0 {
		var id int64
		err := d.sql.QueryRowContext(ctx,
			`SELECT id FROM media_items WHERE user_id=? AND media_type='tv' AND id<>? AND tmdb_id=? ORDER BY updated_at DESC, id DESC LIMIT 1`,
			userID, excludeID, tmdbID,
		).Scan(&id)
		if err == nil && id > 0 {
			return d.GetMediaItem(ctx, id)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	trimmed := strings.TrimSpace(title)
	if trimmed != "" {
		var id int64
		err := d.sql.QueryRowContext(ctx,
			`SELECT id FROM media_items WHERE user_id=? AND media_type='tv' AND id<>? AND LOWER(TRIM(title))=LOWER(?) ORDER BY updated_at DESC, id DESC LIMIT 1`,
			userID, excludeID, trimmed,
		).Scan(&id)
		if err == nil && id > 0 {
			return d.GetMediaItem(ctx, id)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}

// Match persisted rows by stable identifiers only. When both rows have an
// identifier from the same system, contradictory identifiers veto the merge.
const metadataTVMatch = ` FROM media_items src JOIN media_items dst ON src.user_id=dst.user_id
	WHERE src.id=? AND src.user_id=? AND src.metadata_revision=? AND src.id<>dst.id
	AND src.media_type='tv' AND dst.media_type='tv'
	AND (src.year='' OR dst.year='' OR src.year=dst.year)
	AND (src.tmdb_id=0 OR dst.tmdb_id=0 OR src.tmdb_id=dst.tmdb_id)
	AND (src.metadata_source='' OR src.metadata_source<>dst.metadata_source
	     OR src.metadata_source_id='' OR dst.metadata_source_id='' OR src.metadata_source_id=dst.metadata_source_id)
	AND ((src.tmdb_id>0 AND src.tmdb_id=dst.tmdb_id)
	     OR (src.metadata_source<>'' AND src.metadata_source=dst.metadata_source
	         AND src.metadata_source_id<>'' AND src.metadata_source_id=dst.metadata_source_id))`

func (d *DB) FindMetadataMergeTargetTV(ctx context.Context, m *MediaItem) (*MediaItem, error) {
	var id int64
	err := d.sql.QueryRowContext(ctx, `SELECT dst.id`+metadataTVMatch+` ORDER BY dst.updated_at DESC, dst.id DESC LIMIT 1`,
		m.ID, m.UserID, m.MetadataRevision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return d.GetMediaItem(ctx, id)
}

func (d *DB) MergeMetadataTV(ctx context.Context, from, target *MediaItem) (*MediaItem, error) {
	return d.mergeMediaItemInto(ctx, from.ID, target.ID, from, target)
}

func (d *DB) MergeMediaItemInto(ctx context.Context, fromID, targetID int64) (*MediaItem, error) {
	return d.mergeMediaItemInto(ctx, fromID, targetID, nil, nil)
}

func (d *DB) mergeMediaItemInto(ctx context.Context, fromID, targetID int64, from, target *MediaItem) (*MediaItem, error) {
	if fromID <= 0 || targetID <= 0 {
		return nil, errors.New("invalid media item id")
	}
	if fromID == targetID {
		return d.GetMediaItem(ctx, targetID)
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var fromQuarkDirFID string
	if from != nil {
		err = tx.QueryRowContext(ctx, `SELECT src.quark_dir_fid`+metadataTVMatch+` AND dst.id=? AND dst.metadata_revision=?`,
			fromID, from.UserID, from.MetadataRevision, targetID, target.MetadataRevision).Scan(&fromQuarkDirFID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMetadataConflict
		}
	} else {
		err = tx.QueryRowContext(ctx, `SELECT src.quark_dir_fid FROM media_items src JOIN media_items dst
			ON src.user_id=dst.user_id WHERE src.id=? AND dst.id=?`, fromID, targetID).Scan(&fromQuarkDirFID)
	}
	if err != nil {
		return nil, err
	}

	seenFID := make(map[string]bool)
	tRows, err := tx.QueryContext(ctx, `SELECT quark_fid FROM media_episodes WHERE media_item_id=?`, targetID)
	if err != nil {
		return nil, err
	}
	for tRows.Next() {
		var qfid string
		if err := tRows.Scan(&qfid); err != nil {
			_ = tRows.Close()
			return nil, err
		}
		if qfid = strings.TrimSpace(qfid); qfid != "" {
			seenFID[qfid] = true
		}
	}
	if err := tRows.Err(); err != nil {
		_ = tRows.Close()
		return nil, err
	}
	_ = tRows.Close()

	type moveEp struct {
		id           int64
		quarkFID     string
		parentDirFID string
	}
	var fromEps []moveEp
	fRows, err := tx.QueryContext(ctx, `SELECT id, quark_fid, parent_dir_fid FROM media_episodes WHERE media_item_id=? ORDER BY id ASC`, fromID)
	if err != nil {
		return nil, err
	}
	for fRows.Next() {
		var ep moveEp
		if err := fRows.Scan(&ep.id, &ep.quarkFID, &ep.parentDirFID); err != nil {
			_ = fRows.Close()
			return nil, err
		}
		fromEps = append(fromEps, ep)
	}
	if err := fRows.Err(); err != nil {
		_ = fRows.Close()
		return nil, err
	}
	_ = fRows.Close()

	for _, ep := range fromEps {
		qfid := strings.TrimSpace(ep.quarkFID)
		if qfid != "" && seenFID[qfid] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM media_episodes WHERE id=?`, ep.id); err != nil {
				return nil, err
			}
			continue
		}
		if qfid != "" {
			seenFID[qfid] = true
		}
		pdir := strings.TrimSpace(ep.parentDirFID)
		if pdir == "" {
			pdir = strings.TrimSpace(fromQuarkDirFID)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE media_episodes SET media_item_id=?, parent_dir_fid=? WHERE id=?`, targetID, pdir, ep.id); err != nil {
			return nil, err
		}
	}

	var targetSubCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM tv_subscriptions WHERE media_item_id=?`, targetID).Scan(&targetSubCount); err != nil {
		return nil, err
	}
	if targetSubCount > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tv_subscriptions WHERE media_item_id=?`, fromID); err != nil {
			return nil, err
		}
	} else {
		var keepSubID int64
		_ = tx.QueryRowContext(ctx, `SELECT id FROM tv_subscriptions WHERE media_item_id=? ORDER BY id DESC LIMIT 1`, fromID).Scan(&keepSubID)
		if keepSubID > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE tv_subscriptions SET media_item_id=? WHERE id=?`, targetID, keepSubID); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM tv_subscriptions WHERE media_item_id=?`, fromID); err != nil {
				return nil, err
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM media_items WHERE id=?`, fromID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE media_items SET updated_at=? WHERE id=?`, time.Now().Unix(), targetID); err != nil {
		return nil, err
	}
	if err := normalizeTVEpisodeTitlesExec(ctx, tx, targetID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetMediaItem(ctx, targetID)
}

var ErrSplitValidation = errors.New("split validation failed")

func (d *DB) SplitSeasonToNewMediaItem(ctx context.Context, srcItemID int64, seasonNum int, newTitle string) (*MediaItem, error) {
	if srcItemID <= 0 {
		return nil, fmt.Errorf("%w: invalid media item id", ErrSplitValidation)
	}
	targetSeason := seasonNum
	if targetSeason <= 0 {
		targetSeason = 1
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var src MediaItem
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, tmdb_id, media_type, title, original_title, year, overview, poster_path, backdrop_path, rating, genres, quark_dir_fid, share_url, share_pwd, share_sub_path
		 FROM media_items WHERE id=?`, srcItemID,
	).Scan(&src.ID, &src.UserID, &src.TMDBID, &src.MediaType, &src.Title, &src.OriginalTitle, &src.Year, &src.Overview, &src.PosterPath, &src.BackdropPath, &src.Rating, &src.Genres, &src.QuarkDirFID, &src.ShareURL, &src.SharePwd, &src.ShareSubPath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	type srcEp struct {
		id           int64
		seasonNum    int
		parentDirFID string
	}
	var allEps []srcEp
	rows, err := tx.QueryContext(ctx, `SELECT id, season_num, parent_dir_fid FROM media_episodes WHERE media_item_id=? ORDER BY id ASC`, srcItemID)
	if err != nil {
		return nil, err
	}
	seasons := make(map[int]struct{})
	var toMove []srcEp
	for rows.Next() {
		var e srcEp
		if err := rows.Scan(&e.id, &e.seasonNum, &e.parentDirFID); err != nil {
			_ = rows.Close()
			return nil, err
		}
		allEps = append(allEps, e)
		eff := e.seasonNum
		if eff <= 0 {
			eff = 1
		}
		seasons[eff] = struct{}{}
		if eff == targetSeason {
			toMove = append(toMove, e)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	if len(seasons) < 2 {
		return nil, fmt.Errorf("%w: 该作品不足两个季，无法拆季", ErrSplitValidation)
	}
	if len(toMove) == 0 || len(toMove) == len(allEps) {
		return nil, fmt.Errorf("%w: 第 %d 季无可拆分剧集", ErrSplitValidation, targetSeason)
	}

	title := strings.TrimSpace(newTitle)
	if title == "" {
		title = fmt.Sprintf("%s 第%d季", strings.TrimSpace(src.Title), targetSeason)
	}
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO media_items(user_id, tmdb_id, media_type, title, original_title, year, overview, poster_path, backdrop_path, rating, genres, quark_dir_fid, share_url, share_pwd, share_sub_path, created_at, updated_at)
		 VALUES(?,0,'tv',?,'','','','','',0,'',?,'','','',?,?)`,
		src.UserID, title, src.QuarkDirFID, now, now,
	)
	if err != nil {
		return nil, err
	}
	newID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}

	for _, ep := range toMove {
		pdir := strings.TrimSpace(ep.parentDirFID)
		if pdir == "" {
			pdir = strings.TrimSpace(src.QuarkDirFID)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE media_episodes SET media_item_id=?, season_num=1, parent_dir_fid=? WHERE id=?`,
			newID, pdir, ep.id,
		); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE media_items SET updated_at=? WHERE id=?`, now, srcItemID); err != nil {
		return nil, err
	}
	if err := normalizeTVEpisodeTitlesExec(ctx, tx, srcItemID); err != nil {
		return nil, err
	}
	if err := normalizeTVEpisodeTitlesExec(ctx, tx, newID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetMediaItem(ctx, newID)
}

type LibraryPoolStats struct {
	TotalBytes  int64 `json:"total_bytes"`
	ItemCount   int   `json:"item_count"`
	MovieCount  int   `json:"movie_count"`
	TVCount     int   `json:"tv_count"`
	UniqueFiles int   `json:"unique_files"`
}

func (d *DB) GetLibraryPoolStats(ctx context.Context) (LibraryPoolStats, error) {
	var stats LibraryPoolStats
	if err := d.sql.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(file_size), 0), COUNT(*) FROM (
			SELECT quark_fid, MAX(file_size) AS file_size
			FROM media_episodes
			WHERE TRIM(COALESCE(quark_fid, '')) != ''
			GROUP BY quark_fid
		)`,
	).Scan(&stats.TotalBytes, &stats.UniqueFiles); err != nil {
		return stats, err
	}
	if err := d.sql.QueryRowContext(ctx,
		`SELECT COUNT(*),
			COALESCE(SUM(CASE WHEN media_type='movie' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN media_type='tv' THEN 1 ELSE 0 END), 0)
		FROM media_items`,
	).Scan(&stats.ItemCount, &stats.MovieCount, &stats.TVCount); err != nil {
		return stats, err
	}
	return stats, nil
}

type AdminLibraryStorageItem struct {
	ID           int64  `json:"id"`
	UserID       int64  `json:"user_id"`
	Username     string `json:"username"`
	Title        string `json:"title"`
	MediaType    string `json:"media_type"`
	Year         string `json:"year"`
	EpisodeCount int    `json:"episode_count"`
	TotalBytes   int64  `json:"total_bytes"`
	QuarkDirFID  string `json:"quark_dir_fid"`
	UpdatedAt    int64  `json:"updated_at"`
}

func (d *DB) ListAllMediaStorageDetails(ctx context.Context) ([]AdminLibraryStorageItem, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT m.id, m.user_id,
			COALESCE(NULLIF(TRIM(u.display_name), ''), NULLIF(TRIM(u.username), ''), '用户#' || m.user_id) AS uname,
			m.title, m.media_type, m.year,
			COALESCE(ep.ep_cnt, 0) AS ep_cnt,
			COALESCE(ep.total_bytes, 0) AS total_bytes,
			m.quark_dir_fid, m.updated_at
		 FROM media_items m
		 LEFT JOIN users u ON u.id = m.user_id
		 LEFT JOIN (
			SELECT media_item_id, COUNT(*) AS ep_cnt, COALESCE(SUM(file_size), 0) AS total_bytes
			FROM media_episodes
			GROUP BY media_item_id
		 ) ep ON ep.media_item_id = m.id
		 ORDER BY total_bytes DESC, m.updated_at DESC, m.id DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AdminLibraryStorageItem, 0)
	for rows.Next() {
		var it AdminLibraryStorageItem
		if err := rows.Scan(
			&it.ID, &it.UserID, &it.Username, &it.Title, &it.MediaType,
			&it.Year, &it.EpisodeCount, &it.TotalBytes, &it.QuarkDirFID, &it.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ---- TV Subscriptions (User-Isolated) ----

type TVSubscription struct {
	ID               int64  `json:"id"`
	UserID           int64  `json:"user_id"`
	MediaItemID      int64  `json:"media_item_id"`
	TaskName         string `json:"task_name"`
	ShareURL         string `json:"share_url"`
	SharePwd         string `json:"share_pwd"`
	ShareSubPath     string `json:"share_sub_path"`
	TargetDirFID     string `json:"target_dir_fid"`
	TargetPath       string `json:"target_path"`
	IncludeRegex     string `json:"include_regex"`
	ReplacePattern   string `json:"replace_pattern"`
	RunWeeks         string `json:"run_weeks"`
	EndDate          string `json:"end_date"`
	LastCheckAt      int64  `json:"last_check_at"`
	LastEpisodeCount int    `json:"last_episode_count"`
	LastStatus       string `json:"last_status"`
	Enabled          bool   `json:"enabled"`
	CreatedAt        int64  `json:"created_at"`
}

func (d *DB) UpsertSubscription(ctx context.Context, s *TVSubscription) (int64, error) {
	now := time.Now().Unix()
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	if s.UserID <= 0 {
		s.UserID = 1
	}
	if s.RunWeeks == "" {
		s.RunWeeks = "[1,2,3,4,5,6,7]"
	}
	en := 0
	if s.Enabled {
		en = 1
	}
	if s.ID > 0 {
		_, err := d.sql.ExecContext(ctx,
			`UPDATE tv_subscriptions SET user_id=?, media_item_id=?, task_name=?, share_url=?, share_pwd=?, share_sub_path=?, target_dir_fid=?, target_path=?, include_regex=?, replace_pattern=?, run_weeks=?, end_date=?, last_check_at=?, last_episode_count=?, last_status=?, enabled=? WHERE id=?`,
			s.UserID, s.MediaItemID, s.TaskName, s.ShareURL, s.SharePwd, s.ShareSubPath, s.TargetDirFID, s.TargetPath, s.IncludeRegex, s.ReplacePattern, s.RunWeeks, s.EndDate, s.LastCheckAt, s.LastEpisodeCount, s.LastStatus, en, s.ID)
		return s.ID, err
	}
	res, err := d.sql.ExecContext(ctx,
		`INSERT INTO tv_subscriptions(user_id, media_item_id, task_name, share_url, share_pwd, share_sub_path, target_dir_fid, target_path, include_regex, replace_pattern, run_weeks, end_date, last_check_at, last_episode_count, last_status, enabled, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.UserID, s.MediaItemID, s.TaskName, s.ShareURL, s.SharePwd, s.ShareSubPath, s.TargetDirFID, s.TargetPath, s.IncludeRegex, s.ReplacePattern, s.RunWeeks, s.EndDate, s.LastCheckAt, s.LastEpisodeCount, s.LastStatus, en, s.CreatedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	s.ID = id
	return id, err
}

func (d *DB) ListSubscriptions(ctx context.Context) ([]TVSubscription, error) {
	return d.listSubscriptionsQuery(ctx, `SELECT id, user_id, media_item_id, task_name, share_url, share_pwd, share_sub_path, target_dir_fid, target_path, include_regex, replace_pattern, run_weeks, end_date, last_check_at, last_episode_count, last_status, enabled, created_at FROM tv_subscriptions ORDER BY id DESC`)
}

func (d *DB) ListSubscriptionsByUser(ctx context.Context, userID int64) ([]TVSubscription, error) {
	return d.listSubscriptionsQuery(ctx, `SELECT id, user_id, media_item_id, task_name, share_url, share_pwd, share_sub_path, target_dir_fid, target_path, include_regex, replace_pattern, run_weeks, end_date, last_check_at, last_episode_count, last_status, enabled, created_at FROM tv_subscriptions WHERE user_id=? ORDER BY id DESC`, userID)
}

func (d *DB) listSubscriptionsQuery(ctx context.Context, query string, args ...any) ([]TVSubscription, error) {
	rows, err := d.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TVSubscription
	for rows.Next() {
		var s TVSubscription
		var en int
		if err := rows.Scan(&s.ID, &s.UserID, &s.MediaItemID, &s.TaskName, &s.ShareURL, &s.SharePwd, &s.ShareSubPath, &s.TargetDirFID, &s.TargetPath, &s.IncludeRegex, &s.ReplacePattern, &s.RunWeeks, &s.EndDate, &s.LastCheckAt, &s.LastEpisodeCount, &s.LastStatus, &en, &s.CreatedAt); err != nil {
			return nil, err
		}
		s.Enabled = en == 1
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) GetSubscription(ctx context.Context, id int64) (*TVSubscription, error) {
	var s TVSubscription
	var en int
	err := d.sql.QueryRowContext(ctx,
		`SELECT id, user_id, media_item_id, task_name, share_url, share_pwd, share_sub_path, target_dir_fid, target_path, include_regex, replace_pattern, run_weeks, end_date, last_check_at, last_episode_count, last_status, enabled, created_at
		 FROM tv_subscriptions WHERE id=?`, id).
		Scan(&s.ID, &s.UserID, &s.MediaItemID, &s.TaskName, &s.ShareURL, &s.SharePwd, &s.ShareSubPath, &s.TargetDirFID, &s.TargetPath, &s.IncludeRegex, &s.ReplacePattern, &s.RunWeeks, &s.EndDate, &s.LastCheckAt, &s.LastEpisodeCount, &s.LastStatus, &en, &s.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Enabled = en == 1
	return &s, nil
}


func (d *DB) GetSubscriptionByMediaItem(ctx context.Context, userID, mediaItemID int64) (*TVSubscription, error) {
	items, err := d.listSubscriptionsQuery(ctx,
		`SELECT id, user_id, media_item_id, task_name, share_url, share_pwd, share_sub_path, target_dir_fid, target_path, include_regex, replace_pattern, run_weeks, end_date, last_check_at, last_episode_count, last_status, enabled, created_at
		 FROM tv_subscriptions WHERE user_id=? AND media_item_id=? ORDER BY id DESC LIMIT 1`, userID, mediaItemID)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
}

func (d *DB) DeleteSubscriptionByMediaItem(ctx context.Context, userID, mediaItemID int64) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM tv_subscriptions WHERE user_id=? AND media_item_id=?`, userID, mediaItemID)
	return err
}

func (d *DB) DeleteSubscription(ctx context.Context, id int64) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM tv_subscriptions WHERE id=?`, id)
	return err
}

// ---- Watch History & Skip Marks (User-Isolated) ----

type WatchHistoryItem struct {
	ID          int64   `json:"id"`
	UserID      int64   `json:"user_id"`
	MediaKey    string  `json:"media_key"`
	Title       string  `json:"title"`
	PosterPath  string  `json:"poster_path"`
	QuarkFID    string  `json:"quark_fid"`
	ShareURL    string  `json:"share_url"`
	SharePwd    string  `json:"share_pwd"`
	ShareFID    string  `json:"share_fid"`
	TMDBID      int64   `json:"tmdb_id"`
	EpisodeName string  `json:"episode_name"`
	PositionSec float64 `json:"position_sec"`
	DurationSec float64 `json:"duration_sec"`
	UpdatedAt   int64   `json:"updated_at"`
}

func (d *DB) UpsertWatchHistory(ctx context.Context, h *WatchHistoryItem) error {
	h.UpdatedAt = time.Now().Unix()
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO watch_history(user_id, media_key, title, poster_path, quark_fid, share_url, share_pwd, share_fid, tmdb_id, episode_name, position_sec, duration_sec, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(user_id, media_key) DO UPDATE SET
		   title=excluded.title,
		   poster_path=CASE WHEN excluded.poster_path != "" THEN excluded.poster_path ELSE watch_history.poster_path END,
		   quark_fid=excluded.quark_fid,
		   share_url=CASE WHEN excluded.share_url != "" THEN excluded.share_url ELSE watch_history.share_url END,
		   share_pwd=CASE WHEN excluded.share_pwd != "" THEN excluded.share_pwd ELSE watch_history.share_pwd END,
		   share_fid=CASE WHEN excluded.share_fid != "" THEN excluded.share_fid ELSE watch_history.share_fid END,
		   tmdb_id=CASE WHEN excluded.tmdb_id > 0 THEN excluded.tmdb_id ELSE watch_history.tmdb_id END,
		   episode_name=excluded.episode_name,
		   position_sec=excluded.position_sec,
		   duration_sec=excluded.duration_sec,
		   updated_at=excluded.updated_at`,
		h.UserID, h.MediaKey, h.Title, h.PosterPath, h.QuarkFID, h.ShareURL, h.SharePwd, h.ShareFID, h.TMDBID, h.EpisodeName, h.PositionSec, h.DurationSec, h.UpdatedAt)
	return err
}

func (d *DB) ListWatchHistory(ctx context.Context, userID int64, limit int) ([]WatchHistoryItem, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, user_id, media_key, title, poster_path, quark_fid, share_url, share_pwd, share_fid, tmdb_id, episode_name, position_sec, duration_sec, updated_at
		 FROM watch_history WHERE user_id=? ORDER BY updated_at DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WatchHistoryItem
	for rows.Next() {
		var h WatchHistoryItem
		if err := rows.Scan(&h.ID, &h.UserID, &h.MediaKey, &h.Title, &h.PosterPath, &h.QuarkFID, &h.ShareURL, &h.SharePwd, &h.ShareFID, &h.TMDBID, &h.EpisodeName, &h.PositionSec, &h.DurationSec, &h.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (d *DB) GetWatchHistoryByID(ctx context.Context, userID, id int64) (*WatchHistoryItem, error) {
	var h WatchHistoryItem
	err := d.sql.QueryRowContext(ctx,
		`SELECT id, user_id, media_key, title, poster_path, quark_fid, share_url, share_pwd, share_fid, tmdb_id, episode_name, position_sec, duration_sec, updated_at
		 FROM watch_history WHERE user_id=? AND id=?`, userID, id).
		Scan(&h.ID, &h.UserID, &h.MediaKey, &h.Title, &h.PosterPath, &h.QuarkFID, &h.ShareURL, &h.SharePwd, &h.ShareFID, &h.TMDBID, &h.EpisodeName, &h.PositionSec, &h.DurationSec, &h.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func (d *DB) GetWatchHistory(ctx context.Context, userID int64, mediaKey string) (*WatchHistoryItem, error) {
	var h WatchHistoryItem
	err := d.sql.QueryRowContext(ctx,
		`SELECT id, user_id, media_key, title, poster_path, quark_fid, share_url, share_pwd, share_fid, tmdb_id, episode_name, position_sec, duration_sec, updated_at
		 FROM watch_history WHERE user_id=? AND media_key=?`, userID, mediaKey).
		Scan(&h.ID, &h.UserID, &h.MediaKey, &h.Title, &h.PosterPath, &h.QuarkFID, &h.ShareURL, &h.SharePwd, &h.ShareFID, &h.TMDBID, &h.EpisodeName, &h.PositionSec, &h.DurationSec, &h.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}

func (d *DB) DeleteWatchHistory(ctx context.Context, userID, id int64) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM watch_history WHERE id=? AND user_id=?`, id, userID)
	return err
}

// HistoryProtectionSet 记录近期观看历史关联的网盘 FID 与分享链接白名单（key -> 最新观看时间 Unix 秒）。
type HistoryProtectionSet struct {
	QuarkFIDs map[string]int64
	ShareURLs map[string]int64
}

// NormalizeHistoryShareURL 对分享链接做去空白、小写协议域名、去尾斜杠与夸克分享参数归一化处理。
func NormalizeHistoryShareURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	if parsed, err := url.Parse(u); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		scheme := strings.ToLower(parsed.Scheme)
		host := strings.ToLower(parsed.Host)
		path := strings.TrimRight(parsed.Path, "/")
		if strings.Contains(path, "/s/") {
			return scheme + "://" + host + path
		}
		base := scheme + "://" + host + path
		if parsed.RawQuery != "" {
			base += "?" + parsed.RawQuery
		}
		return base
	}
	return strings.TrimRight(u, "/")
}

// ListRecentHistoryProtectedKeys 汇总所有用户在 sinceUnix 之后仍在观看的 quark_fid 与 share_url 集合。
func (d *DB) ListRecentHistoryProtectedKeys(ctx context.Context, sinceUnix int64) (*HistoryProtectionSet, error) {
	out := &HistoryProtectionSet{
		QuarkFIDs: make(map[string]int64),
		ShareURLs: make(map[string]int64),
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT quark_fid, share_url, media_key, updated_at
		 FROM watch_history
		 WHERE updated_at >= ?`,
		sinceUnix,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var quarkFID, shareURL, mediaKey string
		var updatedAt int64
		if err := rows.Scan(&quarkFID, &shareURL, &mediaKey, &updatedAt); err != nil {
			return nil, err
		}
		if fid := strings.TrimSpace(quarkFID); fid != "" {
			if prev, ok := out.QuarkFIDs[fid]; !ok || updatedAt > prev {
				out.QuarkFIDs[fid] = updatedAt
			}
		}
		rawURL := strings.TrimSpace(shareURL)
		if rawURL == "" && strings.HasPrefix(mediaKey, "share:") {
			rawURL = strings.TrimSpace(strings.TrimPrefix(mediaKey, "share:"))
		}
		if norm := NormalizeHistoryShareURL(rawURL); norm != "" {
			if prev, ok := out.ShareURLs[norm]; !ok || updatedAt > prev {
				out.ShareURLs[norm] = updatedAt
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SetWatchHistoryUpdatedAt 更新指定观看记录的 updated_at（Unix 秒），供清理边界测试或手动修正时间戳使用。
func (d *DB) SetWatchHistoryUpdatedAt(ctx context.Context, userID int64, mediaKey string, updatedAt int64) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE watch_history SET updated_at=? WHERE user_id=? AND media_key=?`,
		updatedAt, userID, mediaKey,
	)
	return err
}

func (d *DB) UpdateWatchHistoryPoster(ctx context.Context, userID int64, mediaKey, posterPath string) error {
	mediaKey = strings.TrimSpace(mediaKey)
	posterPath = strings.TrimSpace(posterPath)
	if userID <= 0 || mediaKey == "" || posterPath == "" {
		return nil
	}
	_, err := d.sql.ExecContext(ctx,
		`UPDATE watch_history SET poster_path=? WHERE user_id=? AND media_key=? AND poster_path=''`,
		posterPath, userID, mediaKey)
	return err
}

func (d *DB) RepairWatchHistoryPoster(ctx context.Context, userID int64, mediaKey, expectedOldPoster, posterPath string) error {
	mediaKey = strings.TrimSpace(mediaKey)
	expectedOldPoster = strings.TrimSpace(expectedOldPoster)
	posterPath = strings.TrimSpace(posterPath)
	if userID <= 0 || mediaKey == "" || posterPath == "" {
		return nil
	}
	if expectedOldPoster == "" {
		return d.UpdateWatchHistoryPoster(ctx, userID, mediaKey, posterPath)
	}
	_, err := d.sql.ExecContext(ctx,
		`UPDATE watch_history SET poster_path=? WHERE user_id=? AND media_key=? AND (poster_path='' OR poster_path=?)`,
		posterPath, userID, mediaKey, expectedOldPoster)
	return err
}

func (d *DB) UpdateWatchHistoryPosterByID(ctx context.Context, userID, id int64, posterPath string) error {
	posterPath = strings.TrimSpace(posterPath)
	if userID <= 0 || id <= 0 || posterPath == "" {
		return nil
	}
	_, err := d.sql.ExecContext(ctx,
		`UPDATE watch_history SET poster_path=? WHERE user_id=? AND id=?`,
		posterPath, userID, id)
	return err
}

// SyncMediaPosterAndTitleToHistory keeps watch_history entries for lib:<id>/library:<id>/media:<id>
// in sync when metadata or posters are replaced, unpinning obsolete poster files from protection.
func (d *DB) SyncMediaPosterAndTitleToHistory(ctx context.Context, userID, mediaItemID int64, title, posterPath string, replacePoster bool) error {
	if userID <= 0 || mediaItemID <= 0 {
		return nil
	}
	libKey := fmt.Sprintf("lib:%d", mediaItemID)
	libraryKey := fmt.Sprintf("library:%d", mediaItemID)
	mediaKey := fmt.Sprintf("media:%d", mediaItemID)
	title = strings.TrimSpace(title)
	posterPath = strings.TrimSpace(posterPath)
	var setParts []string
	var args []any
	if title != "" {
		setParts = append(setParts, "title=?")
		args = append(args, title)
	}
	if replacePoster {
		setParts = append(setParts, "poster_path=?")
		args = append(args, posterPath)
	} else if posterPath != "" {
		setParts = append(setParts, "poster_path=CASE WHEN poster_path='' THEN ? ELSE poster_path END")
		args = append(args, posterPath)
	}
	if len(setParts) == 0 {
		return nil
	}
	args = append(args, userID, libKey, libraryKey, mediaKey)
	_, err := d.sql.ExecContext(ctx,
		"UPDATE watch_history SET "+strings.Join(setParts, ", ")+" WHERE user_id=? AND media_key IN (?, ?, ?)",
		args...)
	return err
}

func normalizeTitleForPosterMatch(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// FindReusablePosterByTitle 先在当前用户 media_items（poster_path != ''）中按精确标题或去符号归一化匹配找现成海报，
// 再在 watch_history（poster_path != ''）中找同标题现成海报，命中直接返回（0 外部网络请求）。
func (d *DB) FindReusablePosterByTitle(ctx context.Context, userID int64, cleanTitle string) string {
	cleanTitle = strings.TrimSpace(cleanTitle)
	if userID <= 0 || cleanTitle == "" {
		return ""
	}
	normTarget := normalizeTitleForPosterMatch(cleanTitle)
	lowerTarget := strings.ToLower(cleanTitle)

	// 1. 当前用户 media_items 精确匹配
	var poster string
	err := d.sql.QueryRowContext(ctx,
		`SELECT poster_path FROM media_items
		 WHERE user_id=? AND poster_path != '' AND (LOWER(title)=? OR LOWER(original_title)=?)
		 ORDER BY updated_at DESC, id DESC LIMIT 1`,
		userID, lowerTarget, lowerTarget).Scan(&poster)
	if err == nil && strings.TrimSpace(poster) != "" {
		return strings.TrimSpace(poster)
	}

	// 1b. 当前用户 media_items 去符号归一化匹配
	if normTarget != "" {
		rows, rerr := d.sql.QueryContext(ctx,
			`SELECT title, original_title, poster_path FROM media_items
			 WHERE user_id=? AND poster_path != ''
			 ORDER BY updated_at DESC, id DESC LIMIT 500`, userID)
		if rerr == nil {
			var matched string
			for rows.Next() {
				var t, ot, p string
				if rows.Scan(&t, &ot, &p) == nil && strings.TrimSpace(p) != "" {
					if normalizeTitleForPosterMatch(t) == normTarget || (ot != "" && normalizeTitleForPosterMatch(ot) == normTarget) {
						matched = strings.TrimSpace(p)
						break
					}
				}
			}
			_ = rows.Close()
			if matched != "" {
				return matched
			}
		}
	}

	// 2. 当前用户 watch_history 精确匹配
	poster = ""
	err = d.sql.QueryRowContext(ctx,
		`SELECT poster_path FROM watch_history
		 WHERE user_id=? AND poster_path != '' AND LOWER(title)=?
		 ORDER BY updated_at DESC, id DESC LIMIT 1`,
		userID, lowerTarget).Scan(&poster)
	if err == nil && strings.TrimSpace(poster) != "" {
		return strings.TrimSpace(poster)
	}

	// 2b. 当前用户 watch_history 去符号归一化匹配
	if normTarget != "" {
		rows, rerr := d.sql.QueryContext(ctx,
			`SELECT title, poster_path FROM watch_history
			 WHERE user_id=? AND poster_path != ''
			 ORDER BY updated_at DESC, id DESC LIMIT 500`, userID)
		if rerr == nil {
			var matched string
			for rows.Next() {
				var t, p string
				if rows.Scan(&t, &p) == nil && strings.TrimSpace(p) != "" {
					if normalizeTitleForPosterMatch(t) == normTarget {
						matched = strings.TrimSpace(p)
						break
					}
				}
			}
			_ = rows.Close()
			if matched != "" {
				return matched
			}
		}
	}
	return ""
}

type SkipMark struct {
	UserID    int64   `json:"user_id"`
	MediaKey  string  `json:"media_key"`
	IntroSec  float64 `json:"intro_sec"`
	OutroSec  float64 `json:"outro_sec"`
	UpdatedAt int64   `json:"updated_at"`
}

func (d *DB) GetSkipMarks(ctx context.Context, userID int64, mediaKey string) (*SkipMark, error) {
	var m SkipMark
	err := d.sql.QueryRowContext(ctx,
		`SELECT user_id, media_key, intro_sec, outro_sec, updated_at FROM skip_marks WHERE user_id=? AND media_key=?`,
		userID, mediaKey).Scan(&m.UserID, &m.MediaKey, &m.IntroSec, &m.OutroSec, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return &SkipMark{UserID: userID, MediaKey: mediaKey}, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (d *DB) UpsertSkipMarks(ctx context.Context, m *SkipMark) error {
	m.UpdatedAt = time.Now().Unix()
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO skip_marks(user_id, media_key, intro_sec, outro_sec, updated_at)
		 VALUES(?,?,?,?,?)
		 ON CONFLICT(user_id, media_key) DO UPDATE SET intro_sec=excluded.intro_sec, outro_sec=excluded.outro_sec, updated_at=excluded.updated_at`,
		m.UserID, m.MediaKey, m.IntroSec, m.OutroSec, m.UpdatedAt)
	return err
}

type SubtitleBinding struct {
	UserID       int64  `json:"user_id"`
	MediaKey     string `json:"media_key"`
	VideoFID     string `json:"video_fid"`
	SubtitleFID  string `json:"subtitle_fid"`
	SubtitleName string `json:"subtitle_name"`
	Source       string `json:"source"`
	UpdatedAt    int64  `json:"updated_at"`
}

func (d *DB) GetSubtitleBinding(ctx context.Context, userID int64, mediaKey, videoFID string) (*SubtitleBinding, error) {
	mediaKey = strings.TrimSpace(mediaKey)
	videoFID = strings.TrimSpace(videoFID)
	queryOne := func(vfid string) (*SubtitleBinding, error) {
		var b SubtitleBinding
		err := d.sql.QueryRowContext(ctx,
			`SELECT user_id, media_key, video_fid, subtitle_fid, subtitle_name, source, updated_at
			 FROM subtitle_bindings WHERE user_id=? AND media_key=? AND video_fid=?`,
			userID, mediaKey, vfid).Scan(&b.UserID, &b.MediaKey, &b.VideoFID, &b.SubtitleFID, &b.SubtitleName, &b.Source, &b.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &b, nil
	}
	b, err := queryOne(videoFID)
	if err != nil || b != nil {
		return b, err
	}
	if videoFID != "" {
		return queryOne("")
	}
	return nil, nil
}

func (d *DB) UpsertSubtitleBinding(ctx context.Context, b *SubtitleBinding) error {
	b.MediaKey = strings.TrimSpace(b.MediaKey)
	b.VideoFID = strings.TrimSpace(b.VideoFID)
	b.SubtitleFID = strings.TrimSpace(b.SubtitleFID)
	b.SubtitleName = strings.TrimSpace(b.SubtitleName)
	b.Source = strings.TrimSpace(b.Source)
	if b.Source == "" {
		b.Source = "quark"
	}
	b.UpdatedAt = time.Now().Unix()
	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO subtitle_bindings(user_id, media_key, video_fid, subtitle_fid, subtitle_name, source, updated_at)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(user_id, media_key, video_fid) DO UPDATE SET
		   subtitle_fid=excluded.subtitle_fid,
		   subtitle_name=excluded.subtitle_name,
		   source=excluded.source,
		   updated_at=excluded.updated_at`,
		b.UserID, b.MediaKey, b.VideoFID, b.SubtitleFID, b.SubtitleName, b.Source, b.UpdatedAt)
	return err
}

func (d *DB) DeleteSubtitleBindingsByMediaKey(ctx context.Context, userID int64, mediaKey string) error {
	_, err := d.sql.ExecContext(ctx,
		`DELETE FROM subtitle_bindings WHERE user_id=? AND media_key=?`,
		userID, strings.TrimSpace(mediaKey))
	return err
}

// ---- Online Subtitle Cache ----

type OnlineSubtitleCacheRecord struct {
	ID           int64   `json:"id"`
	NormTitle    string  `json:"norm_title"`
	Year         string  `json:"year"`
	SeasonEp     string  `json:"season_ep"`
	ReleaseTag   string  `json:"release_tag"`
	SubtitleName string  `json:"subtitle_name"`
	Ext          string  `json:"ext"`
	Language     string  `json:"language"`
	Provider     string  `json:"provider"`
	RemoteURL    string  `json:"remote_url"`
	ContentHash  string  `json:"content_hash"`
	FilePath     string  `json:"file_path"`
	FileSize     int64   `json:"file_size"`
	OffsetSec    float64 `json:"offset_sec"`
	UseCount     int     `json:"use_count"`
	CreatedAt    int64   `json:"created_at"`
	UpdatedAt    int64   `json:"updated_at"`
}

func scanOnlineSubtitleCache(scanner interface{ Scan(...any) error }) (*OnlineSubtitleCacheRecord, error) {
	var rec OnlineSubtitleCacheRecord
	err := scanner.Scan(
		&rec.ID, &rec.NormTitle, &rec.Year, &rec.SeasonEp, &rec.ReleaseTag,
		&rec.SubtitleName, &rec.Ext, &rec.Language, &rec.Provider, &rec.RemoteURL,
		&rec.ContentHash, &rec.FilePath, &rec.FileSize, &rec.OffsetSec, &rec.UseCount,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (d *DB) UpsertOnlineSubtitleCache(ctx context.Context, rec *OnlineSubtitleCacheRecord) (*OnlineSubtitleCacheRecord, error) {
	if rec == nil {
		return nil, errors.New("online subtitle cache record is nil")
	}
	normTitle := strings.TrimSpace(rec.NormTitle)
	seasonEp := strings.TrimSpace(rec.SeasonEp)
	contentHash := strings.TrimSpace(rec.ContentHash)
	if normTitle == "" || contentHash == "" {
		return nil, errors.New("norm_title and content_hash are required")
	}
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rec.Ext)), ".")
	if ext == "" {
		ext = "srt"
	}
	provider := strings.TrimSpace(rec.Provider)
	if provider == "" {
		provider = "xunlei"
	}
	useCount := rec.UseCount
	if useCount <= 0 {
		useCount = 1
	}
	now := time.Now().Unix()
	createdAt := rec.CreatedAt
	if createdAt == 0 {
		createdAt = now
	}
	updatedAt := now

	_, err := d.sql.ExecContext(ctx,
		`INSERT INTO online_subtitle_cache(
			norm_title, year, season_ep, release_tag, subtitle_name, ext, language, provider,
			remote_url, content_hash, file_path, file_size, offset_sec, use_count, created_at, updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(norm_title, season_ep, content_hash) DO UPDATE SET
			use_count = online_subtitle_cache.use_count + 1,
			updated_at = excluded.updated_at,
			release_tag = CASE WHEN excluded.release_tag != '' THEN excluded.release_tag ELSE online_subtitle_cache.release_tag END,
			year = CASE WHEN excluded.year != '' THEN excluded.year ELSE online_subtitle_cache.year END,
			subtitle_name = CASE WHEN excluded.subtitle_name != '' THEN excluded.subtitle_name ELSE online_subtitle_cache.subtitle_name END,
			ext = CASE WHEN excluded.ext != '' THEN excluded.ext ELSE online_subtitle_cache.ext END,
			language = CASE WHEN excluded.language != '' THEN excluded.language ELSE online_subtitle_cache.language END,
			provider = CASE WHEN excluded.provider != '' THEN excluded.provider ELSE online_subtitle_cache.provider END,
			remote_url = CASE WHEN excluded.remote_url != '' THEN excluded.remote_url ELSE online_subtitle_cache.remote_url END,
			file_path = CASE WHEN excluded.file_path != '' THEN excluded.file_path ELSE online_subtitle_cache.file_path END,
			file_size = CASE WHEN excluded.file_size > 0 THEN excluded.file_size ELSE online_subtitle_cache.file_size END,
			offset_sec = CASE WHEN excluded.offset_sec != 0 THEN excluded.offset_sec ELSE online_subtitle_cache.offset_sec END`,
		normTitle, strings.TrimSpace(rec.Year), seasonEp, strings.TrimSpace(rec.ReleaseTag),
		strings.TrimSpace(rec.SubtitleName), ext, strings.TrimSpace(rec.Language), provider,
		strings.TrimSpace(rec.RemoteURL), contentHash, strings.TrimSpace(rec.FilePath),
		rec.FileSize, rec.OffsetSec, useCount, createdAt, updatedAt,
	)
	if err != nil {
		return nil, err
	}

	row := d.sql.QueryRowContext(ctx,
		`SELECT id, norm_title, year, season_ep, release_tag, subtitle_name, ext, language, provider,
			remote_url, content_hash, file_path, file_size, offset_sec, use_count, created_at, updated_at
		 FROM online_subtitle_cache WHERE norm_title=? AND season_ep=? AND content_hash=?`,
		normTitle, seasonEp, contentHash)
	out, err := scanOnlineSubtitleCache(row)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) ListOnlineSubtitleCacheByKey(ctx context.Context, normTitle, seasonEp string, limit int) ([]OnlineSubtitleCacheRecord, error) {
	normTitle = strings.TrimSpace(normTitle)
	seasonEp = strings.TrimSpace(seasonEp)
	if normTitle == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, norm_title, year, season_ep, release_tag, subtitle_name, ext, language, provider,
			remote_url, content_hash, file_path, file_size, offset_sec, use_count, created_at, updated_at
		 FROM online_subtitle_cache
		 WHERE norm_title=? AND season_ep=?
		 ORDER BY use_count DESC, updated_at DESC
		 LIMIT ?`,
		normTitle, seasonEp, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OnlineSubtitleCacheRecord
	for rows.Next() {
		item, serr := scanOnlineSubtitleCache(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (d *DB) GetOnlineSubtitleCacheByID(ctx context.Context, id int64) (*OnlineSubtitleCacheRecord, error) {
	row := d.sql.QueryRowContext(ctx,
		`SELECT id, norm_title, year, season_ep, release_tag, subtitle_name, ext, language, provider,
			remote_url, content_hash, file_path, file_size, offset_sec, use_count, created_at, updated_at
		 FROM online_subtitle_cache WHERE id=?`, id)
	out, err := scanOnlineSubtitleCache(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) UpdateOnlineSubtitleCacheOffset(ctx context.Context, id int64, offsetSec float64) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE online_subtitle_cache SET offset_sec=?, updated_at=? WHERE id=?`,
		offsetSec, time.Now().Unix(), id)
	return err
}

func (d *DB) CountOnlineSubtitleCache(ctx context.Context) (int, error) {
	var cnt int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM online_subtitle_cache`).Scan(&cnt)
	return cnt, err
}

func (d *DB) ClearOnlineSubtitleCache(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM online_subtitle_cache`)
	return err
}

// LookupPlaySourceByFID 按 quark_fid 回溯媒体标题、文件名、分享链接与来源分类（影库/继续观看/搜片预览）。
func (d *DB) LookupPlaySourceByFID(ctx context.Context, fid string) (title, fileName, shareURL, sourceType string) {
	fid = strings.TrimSpace(fid)
	if fid == "" || d == nil || d.sql == nil {
		return "", "", "", ""
	}
	err := d.sql.QueryRowContext(ctx,
		`SELECT m.title, e.file_name, COALESCE(m.share_url, '')
		 FROM media_episodes e
		 JOIN media_items m ON m.id = e.media_item_id
		 WHERE e.quark_fid = ?
		 LIMIT 1`,
		fid,
	).Scan(&title, &fileName, &shareURL)
	if err == nil && (strings.TrimSpace(title) != "" || strings.TrimSpace(fileName) != "") {
		return strings.TrimSpace(title), strings.TrimSpace(fileName), strings.TrimSpace(shareURL), "影库"
	}

	title, fileName, shareURL = "", "", ""
	err = d.sql.QueryRowContext(ctx,
		`SELECT COALESCE(title, ''), COALESCE(episode_name, ''), COALESCE(share_url, '')
		 FROM watch_history
		 WHERE quark_fid = ?
		 ORDER BY updated_at DESC
		 LIMIT 1`,
		fid,
	).Scan(&title, &fileName, &shareURL)
	if err == nil && (strings.TrimSpace(title) != "" || strings.TrimSpace(fileName) != "") {
		return strings.TrimSpace(title), strings.TrimSpace(fileName), strings.TrimSpace(shareURL), "继续观看"
	}

	title, fileName, shareURL = "", "", ""
	err = d.sql.QueryRowContext(ctx,
		`SELECT COALESCE(file_name, ''), COALESCE(share_url, '')
		 FROM preview_sessions
		 WHERE primary_fid = ?
		 ORDER BY created_at DESC
		 LIMIT 1`,
		fid,
	).Scan(&title, &shareURL)
	if err == nil && (strings.TrimSpace(title) != "" || strings.TrimSpace(shareURL) != "") {
		return strings.TrimSpace(title), "", strings.TrimSpace(shareURL), "搜片预览"
	}
	return "", "", "", ""
}
