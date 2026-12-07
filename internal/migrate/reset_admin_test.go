package migrate

import (
	"context"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
)

func TestApplyAdminPasswordReset_EmptySkipped(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	const oldPassword = "keep-me-ok"
	hash, err := bcrypt.GenerateFromPassword([]byte(oldPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	if _, err := db.CreateUser(ctx, &database.User{
		Username:     "admin",
		DisplayName:  "管理员",
		PasswordHash: string(hash),
		Role:         "admin",
	}); err != nil {
		t.Fatalf("create admin: %v", err)
	}

	for _, pwd := range []string{"", "   ", "\t\n"} {
		got, err := ApplyAdminPasswordReset(ctx, db, pwd, nil)
		if err != nil {
			t.Fatalf("ApplyAdminPasswordReset(%q): %v", pwd, err)
		}
		if got != "" {
			t.Fatalf("ApplyAdminPasswordReset(%q) = %q, want empty", pwd, got)
		}
	}

	user, err := db.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if user == nil {
		t.Fatal("admin user not found")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(oldPassword)); err != nil {
		t.Fatalf("admin password changed unexpectedly: %v", err)
	}
}

func TestApplyAdminPasswordReset_TooShort(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	const oldPassword = "valid-old-pass"
	hash, err := bcrypt.GenerateFromPassword([]byte(oldPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	if _, err := db.CreateUser(ctx, &database.User{
		Username:     "admin",
		DisplayName:  "管理员",
		PasswordHash: string(hash),
		Role:         "admin",
	}); err != nil {
		t.Fatalf("create admin: %v", err)
	}

	got, err := ApplyAdminPasswordReset(ctx, db, "123", nil)
	if err == nil {
		t.Fatal("ApplyAdminPasswordReset: expected error for short password, got nil")
	}
	if got != "" {
		t.Fatalf("ApplyAdminPasswordReset = %q, want empty on error", got)
	}

	user, err := db.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if user == nil {
		t.Fatal("admin user not found")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(oldPassword)); err != nil {
		t.Fatalf("admin password changed after rejected reset: %v", err)
	}
}

func TestApplyAdminPasswordReset_SuccessAndVerifyBcrypt(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := EnsureInitialized(ctx, db, dataDir, nil); err != nil {
		t.Fatalf("EnsureInitialized: %v", err)
	}

	const newPassword = "newpass123"
	got, err := ApplyAdminPasswordReset(ctx, db, newPassword, nil)
	if err != nil {
		t.Fatalf("ApplyAdminPasswordReset: %v", err)
	}
	if got != "admin" {
		t.Fatalf("ApplyAdminPasswordReset username = %q, want admin", got)
	}

	user, err := db.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if user == nil {
		t.Fatal("admin user not found")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(newPassword)); err != nil {
		t.Fatalf("password hash does not match new password: %v", err)
	}
}

func TestApplyAdminPasswordReset_ReenablesDisabledAdmin(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	const oldPassword = "old-disabled-pass"
	hash, err := bcrypt.GenerateFromPassword([]byte(oldPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	if _, err := db.CreateUser(ctx, &database.User{
		Username:     "solo_admin",
		DisplayName:  "禁用管理员",
		PasswordHash: string(hash),
		Role:         "admin",
	}); err != nil {
		t.Fatalf("create admin: %v", err)
	}

	admin, err := db.GetUserByUsername(ctx, "solo_admin")
	if err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if admin == nil {
		t.Fatal("solo_admin not found")
	}
	admin.Disabled = true
	if err := db.UpdateUser(ctx, admin); err != nil {
		t.Fatalf("disable admin: %v", err)
	}

	const newPassword = "reenabled-pass"
	got, err := ApplyAdminPasswordReset(ctx, db, newPassword, nil)
	if err != nil {
		t.Fatalf("ApplyAdminPasswordReset: %v", err)
	}
	if got != "solo_admin" {
		t.Fatalf("ApplyAdminPasswordReset username = %q, want solo_admin", got)
	}

	admin, err = db.GetUserByUsername(ctx, "solo_admin")
	if err != nil {
		t.Fatalf("get admin after reset: %v", err)
	}
	if admin == nil {
		t.Fatal("solo_admin not found after reset")
	}
	if admin.Disabled {
		t.Fatal("admin still disabled after password reset")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(newPassword)); err != nil {
		t.Fatalf("password hash does not match new password: %v", err)
	}
}