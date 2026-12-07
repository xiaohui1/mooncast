package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

func secureRandomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// EnsureSecuritySecrets 确保 jwt_secret 与 stream_hmac_secret 在全新部署时自动生成 64 位随机密钥，
// 若数据库已有值则绝不覆盖。
func (d *DB) EnsureSecuritySecrets(ctx context.Context) error {
	for _, key := range []string{"jwt_secret", "stream_hmac_secret"} {
		v, err := d.GetSetting(ctx, key)
		if err != nil {
			return err
		}
		if strings.TrimSpace(v) != "" {
			continue
		}
		secret, err := secureRandomHex(32)
		if err != nil {
			return err
		}
		if err := d.SetSetting(ctx, key, secret); err != nil {
			return err
		}
	}
	return nil
}

// HasFIDAccess 校验指定用户或游客是否有权播放目标 quark_fid（本人影库剧集或有效临时预览会话）。
func (d *DB) HasFIDAccess(ctx context.Context, fid string, userID int64, visitorID string) (bool, error) {
	fid = strings.TrimSpace(fid)
	if fid == "" {
		return false, nil
	}
	if userID > 0 {
		var one int
		err := d.sql.QueryRowContext(ctx,
			`SELECT 1 FROM media_episodes e
			 JOIN media_items m ON m.id = e.media_item_id
			 WHERE m.user_id = ? AND e.quark_fid = ? LIMIT 1`,
			userID, fid,
		).Scan(&one)
		if err == nil {
			return true, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}

	visitorID = strings.TrimSpace(visitorID)
	if userID <= 0 && visitorID == "" {
		return false, nil
	}

	rows, err := d.sql.QueryContext(ctx,
		`SELECT primary_fid, files_json, share_fid_map
		 FROM preview_sessions
		 WHERE status = 'active'
		   AND ((? > 0 AND user_id = ?) OR (? != '' AND visitor_id = ?))`,
		userID, userID, visitorID, visitorID,
	)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var primaryFID, filesRaw, mapRaw string
		if err := rows.Scan(&primaryFID, &filesRaw, &mapRaw); err != nil {
			return false, err
		}
		if primaryFID == fid {
			return true, nil
		}
		var files []struct{ FID string `json:"fid"` }
		if json.Unmarshal([]byte(filesRaw), &files) == nil {
			for _, pf := range files {
				if pf.FID == fid {
					return true, nil
				}
			}
		}
		var fidMap map[string]SavedPreviewFile
		if json.Unmarshal([]byte(mapRaw), &fidMap) == nil {
			for _, sf := range fidMap {
				if sf.FID == fid {
					return true, nil
				}
			}
		}
	}
	return false, rows.Err()
}
