package database

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestMediaEpisodeFolderNameRoundTrip(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// 模拟升级前缺少 folder_name 列的旧表结构
	rawDB, err := sql.Open("sqlite", fmt.Sprintf("file:%s", dbPath))
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	if _, err := rawDB.Exec(`
		CREATE TABLE media_items (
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
		);
		CREATE TABLE media_episodes (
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
		);
	`); err != nil {
		t.Fatalf("create legacy tables failed: %v", err)
	}
	_ = rawDB.Close()

	// 通过 Open 自动迁移补充 folder_name 列
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(upgrade) failed: %v", err)
	}
	defer db.Close()

	itemID, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID:      1,
		MediaType:   "tv",
		Title:       "凡人修仙传",
		QuarkDirFID: "root_dir_fid",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}

	// 故意乱序插入：S02E01 -> S01E02 -> S01E01(后插入同集测试 id 升序) -> S01E01(先插入)
	inputs := []MediaEpisode{
		{
			MediaItemID:  itemID,
			SeasonNum:    2,
			EpisodeNum:   1,
			Title:        "第2季 第1集",
			QuarkFID:     "fid_s2e1",
			ParentDirFID: "root_dir_fid",
			FolderName:   "Season 2",
			FileName:     "01.mkv",
			FileSize:     200,
		},
		{
			MediaItemID:  itemID,
			SeasonNum:    1,
			EpisodeNum:   2,
			Title:        "第1季 第2集",
			QuarkFID:     "fid_s1e2",
			ParentDirFID: "root_dir_fid",
			FolderName:   "[001-017] 风起天南",
			FileName:     "002.mkv",
			FileSize:     150,
		},
		{
			MediaItemID:  itemID,
			SeasonNum:    1,
			EpisodeNum:   1,
			Title:        "第1季 第1集",
			QuarkFID:     "fid_s1e1_a",
			ParentDirFID: "root_dir_fid",
			FolderName:   "[001-017] 风起天南",
			FileName:     "001.mkv",
			FileSize:     100,
		},
		{
			MediaItemID:  itemID,
			SeasonNum:    1,
			EpisodeNum:   1,
			Title:        "第1季 第1集(镜像)",
			QuarkFID:     "fid_s1e1_b",
			ParentDirFID: "root_dir_fid",
			FolderName:   "",
			FileName:     "001_root.mkv",
			FileSize:     90,
		},
	}
	for i := range inputs {
		if _, err := db.InsertMediaEpisode(ctx, &inputs[i]); err != nil {
			t.Fatalf("InsertMediaEpisode[%d] failed: %v", i, err)
		}
	}

	eps, err := db.ListMediaEpisodes(ctx, itemID)
	if err != nil {
		t.Fatalf("ListMediaEpisodes failed: %v", err)
	}
	if len(eps) != 4 {
		t.Fatalf("expected 4 episodes, got %d", len(eps))
	}

	wantOrder := []struct {
		fid        string
		folderName string
		season     int
		ep         int
	}{
		{"fid_s1e1_a", "[001-017] 风起天南", 1, 1},
		{"fid_s1e1_b", "", 1, 1},
		{"fid_s1e2", "[001-017] 风起天南", 1, 2},
		{"fid_s2e1", "Season 2", 2, 1},
	}
	for i, w := range wantOrder {
		got := eps[i]
		if got.QuarkFID != w.fid || got.FolderName != w.folderName || got.SeasonNum != w.season || got.EpisodeNum != w.ep {
			t.Fatalf("episode[%d] mismatch: got=%+v want=%+v", i, got, w)
		}
		if got.ParentDirFID != "root_dir_fid" {
			t.Fatalf("episode[%d] ParentDirFID mismatch: got=%q", i, got.ParentDirFID)
		}
	}

	gotItem, err := db.GetMediaItem(ctx, itemID)
	if err != nil || gotItem == nil || len(gotItem.Episodes) != 4 {
		t.Fatalf("GetMediaItem failed: item=%+v err=%v", gotItem, err)
	}
	if gotItem.Episodes[3].FolderName != "Season 2" {
		t.Fatalf("expected GetMediaItem to carry FolderName, got %q", gotItem.Episodes[3].FolderName)
	}
}

func TestSaveMediaEpisodesBatchTransaction(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer db.Close()

	itemID, err := db.InsertMediaItem(ctx, &MediaItem{
		UserID:      1,
		MediaType:   "tv",
		Title:       "测试批量事务剧",
		QuarkDirFID: "dir_new",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}

	// 先插入两条旧集数
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: itemID, SeasonNum: 1, EpisodeNum: 1, Title: "旧第1集", QuarkFID: "old_1", FileName: "old1.mkv",
	})
	_, _ = db.InsertMediaEpisode(ctx, &MediaEpisode{
		MediaItemID: itemID, SeasonNum: 1, EpisodeNum: 2, Title: "旧第2集", QuarkFID: "old_2", FileName: "old2.mkv",
	})

	// 整批替换并同事务规范化多季标题
	newEps := []MediaEpisode{
		{SeasonNum: 2, EpisodeNum: 1, Title: "第1集", QuarkFID: "new_s2e1", ParentDirFID: "dir_new", FolderName: "Season 2", FileName: "01.mkv", FileSize: 200},
		{SeasonNum: 1, EpisodeNum: 1, Title: "第1集", QuarkFID: "new_s1e1", ParentDirFID: "dir_new", FolderName: "Season 1", FileName: "01.mkv", FileSize: 100},
		{SeasonNum: 1, EpisodeNum: 2, Title: "第2集", QuarkFID: "new_s1e2", ParentDirFID: "dir_new", FolderName: "Season 1", FileName: "02.mkv", FileSize: 110},
	}
	got, err := db.SaveMediaEpisodesBatch(ctx, itemID, newEps, true, true)
	if err != nil {
		t.Fatalf("SaveMediaEpisodesBatch(replaceAll=true) failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 episodes after replaceAll, got %d", len(got))
	}
	if got[0].QuarkFID != "new_s1e1" || got[0].Title != "第1季 第1集" || got[0].FolderName != "Season 1" {
		t.Fatalf("unexpected ep[0]: %+v", got[0])
	}
	if got[1].QuarkFID != "new_s1e2" || got[1].Title != "第1季 第2集" || got[1].FolderName != "Season 1" {
		t.Fatalf("unexpected ep[1]: %+v", got[1])
	}
	if got[2].QuarkFID != "new_s2e1" || got[2].Title != "第2季 第1集" || got[2].FolderName != "Season 2" {
		t.Fatalf("unexpected ep[2]: %+v", got[2])
	}

	// 追加模式（replaceAll=false）不删除旧数据
	appended, err := db.SaveMediaEpisodesBatch(ctx, itemID, []MediaEpisode{
		{SeasonNum: 2, EpisodeNum: 2, Title: "第2集", QuarkFID: "new_s2e2", ParentDirFID: "dir_new", FolderName: "Season 2", FileName: "02.mkv", FileSize: 210},
	}, false, true)
	if err != nil {
		t.Fatalf("SaveMediaEpisodesBatch(replaceAll=false) failed: %v", err)
	}
	if len(appended) != 4 || appended[3].QuarkFID != "new_s2e2" || appended[3].Title != "第2季 第2集" {
		t.Fatalf("unexpected appended episodes: %+v", appended)
	}
}
