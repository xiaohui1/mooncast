package database

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSearchHistoryUpsertListDelete(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	uid := int64(42)
	for i := 1; i <= 25; i++ {
		if err := db.UpsertSearchHistory(ctx, uid, "关键词"+string(rune('A'+i%26))); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertSearchHistory(ctx, uid, "两京十五日"); err != nil {
		t.Fatal(err)
	}
	items, err := db.ListSearchHistory(ctx, uid, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) > 20 {
		t.Fatalf("expected max 20, got %d", len(items))
	}
	if items[0] != "两京十五日" {
		t.Fatalf("latest should be 两京十五日, got %q", items[0])
	}
	if err := db.DeleteSearchHistory(ctx, uid, "两京十五日"); err != nil {
		t.Fatal(err)
	}
	items, err = db.ListSearchHistory(ctx, uid, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, kw := range items {
		if kw == "两京十五日" {
			t.Fatal("should be deleted")
		}
	}
	if err := db.DeleteSearchHistory(ctx, uid, ""); err != nil {
		t.Fatal(err)
	}
	items, err = db.ListSearchHistory(ctx, uid, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("expected empty after clear, got %v", items)
	}
}