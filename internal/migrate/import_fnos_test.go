package migrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"mooncast/internal/database"
)

func TestEnsureInitialized_FreshDBCreatesAdmin(t *testing.T) {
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

	username, err := db.GetSetting(ctx, "admin_username")
	if err != nil {
		t.Fatalf("get admin_username: %v", err)
	}
	if username != "admin" {
		t.Fatalf("admin_username = %q, want admin", username)
	}

	user, err := db.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get admin user: %v", err)
	}
	if user == nil {
		t.Fatal("admin user not found in users table")
	}
	if user.Username != "admin" || user.Role != "admin" {
		t.Fatalf("user = %+v, want Username=admin Role=admin", user)
	}

	credPath := filepath.Join(dataDir, "init_credentials.txt")
	raw, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatalf("read init_credentials.txt: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "月映 · MoonCast") {
		t.Fatalf("credentials file missing brand title: %q", content)
	}
	if !strings.Contains(content, "用户名: admin") {
		t.Fatalf("credentials file missing admin username line: %q", content)
	}
}

func TestEnsureInitialized_DoesNotDuplicateAdminWhenUsersExist(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "test.db")

	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	hash, err := bcrypt.GenerateFromPassword([]byte("legacy-pass"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	if _, err := db.CreateUser(ctx, &database.User{
		Username:     "legacy_user",
		DisplayName:  "旧用户",
		PasswordHash: string(hash),
		Role:         "user",
	}); err != nil {
		t.Fatalf("create legacy user: %v", err)
	}
	if err := db.SetSetting(ctx, "seed_imported", "1"); err != nil {
		t.Fatalf("set seed_imported: %v", err)
	}
	if err := db.SetSetting(ctx, "admin_username", "legacy_user"); err != nil {
		t.Fatalf("set admin_username: %v", err)
	}

	if err := EnsureInitialized(ctx, db, dataDir, nil); err != nil {
		t.Fatalf("EnsureInitialized: %v", err)
	}

	cnt, err := db.CountUsers(ctx)
	if err != nil {
		t.Fatalf("count users: %v", err)
	}
	if cnt != 1 {
		t.Fatalf("user count = %d, want 1", cnt)
	}

	admin, err := db.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatalf("get admin user: %v", err)
	}
	if admin != nil {
		t.Fatalf("unexpected admin user created: %+v", admin)
	}

	username, err := db.GetSetting(ctx, "admin_username")
	if err != nil {
		t.Fatalf("get admin_username: %v", err)
	}
	if username != "legacy_user" {
		t.Fatalf("admin_username overwritten: got %q, want legacy_user", username)
	}
}
