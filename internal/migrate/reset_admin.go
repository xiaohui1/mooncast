package migrate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
)

func ApplyAdminPasswordReset(ctx context.Context, db *database.DB, newPassword string, log *slog.Logger) (string, error) {
	pwd := strings.TrimSpace(newPassword)
	if pwd == "" {
		return "", nil
	}
	if len(pwd) < 4 {
		return "", errors.New("管理员新密码长度不能少于 4 位")
	}
	if db == nil {
		return "", errors.New("数据库实例为空")
	}

	users, err := db.ListUsers(ctx)
	if err != nil {
		return "", fmt.Errorf("list users: %w", err)
	}

	var target *database.User
	var firstDisabledAdmin *database.User
	for i := range users {
		if users[i].Role != "admin" {
			continue
		}
		if !users[i].Disabled {
			target = &users[i]
			break
		}
		if firstDisabledAdmin == nil {
			firstDisabledAdmin = &users[i]
		}
	}
	if target == nil {
		if firstDisabledAdmin == nil {
			return "", errors.New("未找到任何管理员账户，无法重置密码")
		}
		firstDisabledAdmin.Disabled = false
		target = firstDisabledAdmin
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("generate password hash: %w", err)
	}

	target.PasswordHash = string(hash)
	if err := db.UpdateUser(ctx, target); err != nil {
		return "", fmt.Errorf("update user: %w", err)
	}

	_ = db.SetSetting(ctx, "admin_password_hash", string(hash))

	if log != nil {
		log.Warn("已通过应急入口重置管理员密码，请立即移除 MOONCAST_RESET_ADMIN_PASSWORD 环境变量", "username", target.Username, "user_id", target.ID)
	}

	return target.Username, nil
}