package database

import (
	"context"
	"strings"
	"time"
)

const searchHistoryLimit = 20

func (d *DB) ListSearchHistory(ctx context.Context, userID int64, limit int) ([]string, error) {
	if limit <= 0 || limit > searchHistoryLimit {
		limit = searchHistoryLimit
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT keyword FROM user_search_history WHERE user_id = ? ORDER BY updated_at DESC LIMIT ?`,
		userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, limit)
	for rows.Next() {
		var kw string
		if err := rows.Scan(&kw); err != nil {
			return nil, err
		}
		if s := strings.TrimSpace(kw); s != "" {
			out = append(out, s)
		}
	}
	return out, rows.Err()
}

func (d *DB) UpsertSearchHistory(ctx context.Context, userID int64, keyword string) error {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO user_search_history(user_id, keyword, updated_at) VALUES(?,?,?)
		 ON CONFLICT(user_id, keyword) DO UPDATE SET updated_at = excluded.updated_at`,
		userID, kw, now); err != nil {
		return err
	}
	var count int
	if err := d.sql.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_search_history WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return err
	}
	if count > searchHistoryLimit {
		_, err := d.sql.ExecContext(ctx,
			`DELETE FROM user_search_history WHERE user_id = ? AND id NOT IN (
				SELECT id FROM user_search_history WHERE user_id = ? ORDER BY updated_at DESC LIMIT ?
			)`, userID, userID, searchHistoryLimit)
		return err
	}
	return nil
}

func (d *DB) DeleteSearchHistory(ctx context.Context, userID int64, keyword string) error {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		_, err := d.sql.ExecContext(ctx, `DELETE FROM user_search_history WHERE user_id = ?`, userID)
		return err
	}
	_, err := d.sql.ExecContext(ctx,
		`DELETE FROM user_search_history WHERE user_id = ? AND keyword = ?`, userID, kw)
	return err
}