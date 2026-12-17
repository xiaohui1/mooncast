package database

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestMetadataUpgradeAndConditionalWrite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	item := MediaItem{UserID: 7, Title: "旧片名", MediaType: "movie", QuarkDirFID: "original"}
	if _, err := db.InsertMediaItem(ctx, &item); err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"metadata_source", "metadata_source_id", "metadata_revision"} {
		if _, err := db.sql.Exec("ALTER TABLE media_items DROP COLUMN " + col); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer db.Close()

	m, err := db.GetMediaItem(ctx, item.ID)
	if err != nil || m == nil || m.MetadataSource != "" || m.MetadataSourceID != "" || m.MetadataRevision != 0 {
		t.Fatalf("migration: %+v %v", m, err)
	}
	other := *m
	other.UserID++
	if ok, err := db.UpdateMediaMetadata(ctx, &other); ok || err != nil {
		t.Fatalf("wrong owner: %v %v", ok, err)
	}
	m.Title, m.MetadataSource, m.MetadataSourceID = "手动选择", "fnos", "tm123"
	m.QuarkDirFID = "ignored"
	if ok, err := db.UpdateMediaMetadata(ctx, m); !ok || err != nil || m.MetadataRevision != 1 {
		t.Fatalf("selection: %v %v %+v", ok, err, m)
	}
	if ok, err := db.UpdateMediaMetadata(ctx, &item); ok || err != nil {
		t.Fatalf("stale write: %v %v", ok, err)
	}
	rows, err := db.ListMediaItems(ctx, item.UserID, "", "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("list: %+v %v", rows, err)
	}
	got := rows[0]
	if got.Title != m.Title || got.MetadataSource != "fnos" || got.MetadataSourceID != "tm123" || got.MetadataRevision != 1 || got.QuarkDirFID != "original" {
		t.Fatalf("unexpected data: %+v", got)
	}
}

func TestMetadataTVIdentityAndConflict(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	insert := func(item MediaItem) *MediaItem {
		t.Helper()
		if _, err := db.InsertMediaItem(ctx, &item); err != nil {
			t.Fatal(err)
		}
		return &item
	}
	src := insert(MediaItem{UserID: 2, MediaType: "tv", Title: "同名", Year: "2020", MetadataSource: "fnos", MetadataSourceID: "tt99"})
	insert(MediaItem{UserID: 2, MediaType: "tv", Title: src.Title, Year: "2018", MetadataSource: "fnos", MetadataSourceID: "tt99"})
	insert(MediaItem{UserID: 2, MediaType: "tv", Title: src.Title, MetadataSource: "douban", MetadataSourceID: "tt99"})
	insert(MediaItem{UserID: 3, MediaType: "tv", Title: src.Title, MetadataSource: "fnos", MetadataSourceID: "tt99"})
	if target, err := db.FindMetadataMergeTargetTV(ctx, src); target != nil || err != nil {
		t.Fatalf("ambiguous: %+v %v", target, err)
	}
	candidate := insert(*src)
	target, err := db.FindMetadataMergeTargetTV(ctx, src)
	if err != nil || target == nil || target.ID != candidate.ID {
		t.Fatalf("same identity: %+v %v", target, err)
	}
	candidate.MetadataSourceID = "tt100"
	if err := db.UpdateMediaItem(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	if _, err := db.MergeMetadataTV(ctx, src, target); !errors.Is(err, ErrMetadataConflict) {
		t.Fatalf("changed target: %v", err)
	}
	if match, err := db.FindMetadataMergeTargetTV(ctx, src); err != nil || match != nil {
		t.Fatalf("unexpected match: %+v %v", match, err)
	}
	src.TMDBID = 99
	if err := db.UpdateMediaItem(ctx, src); err != nil {
		t.Fatal(err)
	}
	legacy := insert(MediaItem{UserID: src.UserID, MediaType: "tv", TMDBID: 99, Title: src.Title})
	merged, err := db.MergeMetadataTV(ctx, src, legacy)
	if err != nil || merged == nil || merged.ID != legacy.ID {
		t.Fatalf("legacy target: %+v %v", merged, err)
	}
}
