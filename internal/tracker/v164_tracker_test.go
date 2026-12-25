package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mooncast/internal/database"
	"mooncast/internal/quark"
)

type mockRoundTripFunc func(*http.Request) (*http.Response, error)

func (f mockRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func mockJSONResp(payload any) *http.Response {
	b, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

type mockCloudNode struct {
	FID      string `json:"fid"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
	Dir      bool   `json:"dir"`
	FileType int    `json:"file_type"`
	PdirFID  string `json:"pdir_fid"`
}

type mockShareEntry struct {
	FID      string `json:"fid"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
	Dir      bool   `json:"dir"`
	FileType int    `json:"file_type"`
	Token    string `json:"share_fid_token"`
}

type mockQuarkServer struct {
	mu          sync.Mutex
	shareDirs   map[string][]mockShareEntry
	shareItems  map[string]mockShareEntry
	deadShares  map[string]string
	shareTitles map[string]string
	cloudDirs   map[string][]mockCloudNode
	taskResults map[string][]string
	saveCalls   int
	createdSeq  int
	savedSeq    int
	taskSeq     int
}

func newMockQuarkServer() *mockQuarkServer {
	return &mockQuarkServer{
		shareDirs:   make(map[string][]mockShareEntry),
		shareItems:  make(map[string]mockShareEntry),
		deadShares:  make(map[string]string),
		shareTitles: make(map[string]string),
		cloudDirs:   map[string][]mockCloudNode{"0": {}},
		taskResults: make(map[string][]string),
	}
}

func (m *mockQuarkServer) addShareDir(pdirFID string, ent mockShareEntry) {
	m.shareDirs[pdirFID] = append(m.shareDirs[pdirFID], ent)
	m.shareItems[ent.FID] = ent
}

func (m *mockQuarkServer) addCloudDir(pdirFID, fid, name string) {
	m.cloudDirs[pdirFID] = append(m.cloudDirs[pdirFID], mockCloudNode{
		FID:      fid,
		FileName: name,
		Dir:      true,
		FileType: 0,
		PdirFID:  pdirFID,
	})
	if _, ok := m.cloudDirs[fid]; !ok {
		m.cloudDirs[fid] = nil
	}
}

func (m *mockQuarkServer) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case "/1/clouddrive/share/sharepage/token":
		var body struct {
			PwdID string `json:"pwd_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		deadMsg, dead := m.deadShares[body.PwdID]
		title := m.shareTitles[body.PwdID]
		m.mu.Unlock()
		if dead {
			return mockJSONResp(map[string]any{
				"status":  400,
				"code":    41012,
				"message": deadMsg,
			}), nil
		}
		if title == "" {
			title = "MockShow"
		}
		return mockJSONResp(map[string]any{
			"status": 200,
			"code":   0,
			"data":   map[string]any{"stoken": "mock_stoken", "title": title},
		}), nil

	case "/1/clouddrive/share/sharepage/detail":
		pdir := r.URL.Query().Get("pdir_fid")
		page, _ := strconv.Atoi(r.URL.Query().Get("_page"))
		if page <= 0 {
			page = 1
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("_size"))
		if size <= 0 {
			size = 50
		}
		m.mu.Lock()
		all := m.shareDirs[pdir]
		total := len(all)
		start := (page - 1) * size
		end := start + size
		if end > total {
			end = total
		}
		var slice []mockShareEntry
		if start < total {
			slice = append([]mockShareEntry(nil), all[start:end]...)
		}
		m.mu.Unlock()
		return mockJSONResp(map[string]any{
			"status":   200,
			"code":     0,
			"data":     map[string]any{"list": slice},
			"metadata": map[string]any{"_total": total},
		}), nil

	case "/1/clouddrive/file/sort":
		pdir := r.URL.Query().Get("pdir_fid")
		page, _ := strconv.Atoi(r.URL.Query().Get("_page"))
		if page <= 0 {
			page = 1
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("_size"))
		if size <= 0 || size > 100 {
			size = 100
		}
		m.mu.Lock()
		all := m.cloudDirs[pdir]
		total := len(all)
		start := (page - 1) * size
		end := start + size
		if end > total {
			end = total
		}
		var slice []mockCloudNode
		if start < total {
			slice = append([]mockCloudNode(nil), all[start:end]...)
		}
		m.mu.Unlock()
		return mockJSONResp(map[string]any{
			"status":   200,
			"code":     0,
			"data":     map[string]any{"list": slice},
			"metadata": map[string]any{"_total": total},
		}), nil

	case "/1/clouddrive/file":
		var body struct {
			PdirFID  string `json:"pdir_fid"`
			FileName string `json:"file_name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.createdSeq++
		newFID := fmt.Sprintf("cloud_dir_%d", m.createdSeq)
		m.cloudDirs[body.PdirFID] = append(m.cloudDirs[body.PdirFID], mockCloudNode{
			FID:      newFID,
			FileName: body.FileName,
			Dir:      true,
			FileType: 0,
			PdirFID:  body.PdirFID,
		})
		m.cloudDirs[newFID] = nil
		m.mu.Unlock()
		return mockJSONResp(map[string]any{
			"status": 200,
			"code":   0,
			"data":   map[string]any{"fid": newFID},
		}), nil

	case "/1/clouddrive/share/sharepage/save":
		var body struct {
			FIDList   []string `json:"fid_list"`
			ToPdirFID string   `json:"to_pdir_fid"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.saveCalls++
		m.taskSeq++
		taskID := fmt.Sprintf("task_%d", m.taskSeq)
		topFIDs := make([]string, 0, len(body.FIDList))
		var copyShareDir func(srcDirFID, dstDirFID string)
		copyShareDir = func(srcDirFID, dstDirFID string) {
			for _, child := range m.shareDirs[srcDirFID] {
				m.savedSeq++
				childDstFID := fmt.Sprintf("dst_fid_%03d", m.savedSeq)
				m.cloudDirs[dstDirFID] = append(m.cloudDirs[dstDirFID], mockCloudNode{
					FID:      childDstFID,
					FileName: child.FileName,
					Size:     child.Size,
					Dir:      child.Dir,
					FileType: child.FileType,
					PdirFID:  dstDirFID,
				})
				if child.Dir {
					copyShareDir(child.FID, childDstFID)
				}
			}
		}
		for _, sfid := range body.FIDList {
			ent := m.shareItems[sfid]
			m.savedSeq++
			dstFID := fmt.Sprintf("dst_fid_%03d", m.savedSeq)
			m.cloudDirs[body.ToPdirFID] = append(m.cloudDirs[body.ToPdirFID], mockCloudNode{
				FID:      dstFID,
				FileName: ent.FileName,
				Size:     ent.Size,
				Dir:      ent.Dir,
				FileType: ent.FileType,
				PdirFID:  body.ToPdirFID,
			})
			if ent.Dir {
				copyShareDir(ent.FID, dstFID)
			}
			topFIDs = append(topFIDs, dstFID)
		}
		m.taskResults[taskID] = topFIDs
		m.mu.Unlock()
		return mockJSONResp(map[string]any{
			"status": 200,
			"code":   0,
			"data":   map[string]any{"task_id": taskID},
		}), nil

	case "/1/clouddrive/task":
		taskID := r.URL.Query().Get("task_id")
		m.mu.Lock()
		topFIDs := m.taskResults[taskID]
		m.mu.Unlock()
		return mockJSONResp(map[string]any{
			"status": 200,
			"code":   0,
			"data": map[string]any{
				"status": 2,
				"save_as": map[string]any{
					"save_as_top_fids": topFIDs,
				},
			},
		}), nil

	case "/1/clouddrive/file/delete", "/1/clouddrive/file/recycle/remove":
		return mockJSONResp(map[string]any{"status": 200, "code": 0, "data": map[string]any{}}), nil

	case "/1/clouddrive/file/recycle/list":
		return mockJSONResp(map[string]any{
			"status":   200,
			"code":     0,
			"data":     map[string]any{"list": []any{}},
			"metadata": map[string]any{"_total": 0},
		}), nil

	default:
		return mockJSONResp(map[string]any{"status": 404, "code": 404, "message": "unexpected path: " + r.URL.Path}), nil
	}
}

func TestDedupeTrackCandidatesMultiSeasonSameFilename(t *testing.T) {
	raw := []quark.ShareFileItem{
		{FID: "s1_4k", RelPath: "Season 1/4K/01.mkv", FileName: "01.mkv", IsVideo: true, Size: 4 << 30},
		{FID: "s1_1080", RelPath: "Season 1/1080P/01.mkv", FileName: "01.mkv", IsVideo: true, Size: 1 << 30},
		{FID: "s2_4k", RelPath: "Season 2/4K/01.mkv", FileName: "01.mkv", IsVideo: true, Size: 4 << 30},
	}
	candidates := selectTrackCandidates(raw, "", nil)
	got := dedupeTrackCandidates(candidates, "", nil, nil, nil)
	if len(got) != 2 {
		t.Fatalf("expected 2 kept episodes (Season 1 4K + Season 2 4K), got %d (%+v)", len(got), got)
	}
	seen := map[string]bool{}
	for _, it := range got {
		seen[it.FID] = true
	}
	if !seen["s1_4k"] || !seen["s2_4k"] || seen["s1_1080"] {
		t.Fatalf("expected s1_4k and s2_4k kept and s1_1080 dropped, got %+v", got)
	}
}

func TestReplaceSourceFullOver100AndSubDirs(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open failed: %v", err)
	}
	defer db.Close()

	srv := newMockQuarkServer()
	srv.addShareDir("0", mockShareEntry{FID: "sh_arc1", FileName: "[001-040] 风起天南", Dir: true, FileType: 0, Token: "tk_arc1"})
	srv.addShareDir("0", mockShareEntry{FID: "sh_arc2", FileName: "[041-080] 初入星海", Dir: true, FileType: 0, Token: "tk_arc2"})
	srv.addShareDir("0", mockShareEntry{FID: "sh_arc3", FileName: "[081-110] 魔道入侵", Dir: true, FileType: 0, Token: "tk_arc3"})

	for i := 1; i <= 40; i++ {
		srv.addShareDir("sh_arc1", mockShareEntry{
			FID: fmt.Sprintf("sh_ep_%03d", i), FileName: fmt.Sprintf("%03d.mkv", i),
			Size: int64(1000 + i), FileType: 1, Token: fmt.Sprintf("tk_%03d", i),
		})
	}
	for i := 41; i <= 80; i++ {
		srv.addShareDir("sh_arc2", mockShareEntry{
			FID: fmt.Sprintf("sh_ep_%03d", i), FileName: fmt.Sprintf("%03d.mkv", i),
			Size: int64(1000 + i), FileType: 1, Token: fmt.Sprintf("tk_%03d", i),
		})
	}
	for i := 81; i <= 110; i++ {
		srv.addShareDir("sh_arc3", mockShareEntry{
			FID: fmt.Sprintf("sh_ep_%03d", i), FileName: fmt.Sprintf("%03d.mkv", i),
			Size: int64(1000 + i), FileType: 1, Token: fmt.Sprintf("tk_%03d", i),
		})
	}
	for i := 111; i <= 125; i++ {
		srv.addShareDir("0", mockShareEntry{
			FID: fmt.Sprintf("sh_ep_%03d", i), FileName: fmt.Sprintf("%03d.mkv", i),
			Size: int64(1000 + i), FileType: 1, Token: fmt.Sprintf("tk_%03d", i),
		})
	}

	qClient, err := quark.NewClient(db, nil)
	if err != nil {
		t.Fatalf("quark.NewClient failed: %v", err)
	}
	_ = qClient.SetCookie(ctx, "test=1")
	qClient.SetHTTPClient(&http.Client{Transport: srv})

	itemID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 1, MediaType: "tv", Title: "凡人修仙传", QuarkDirFID: "old_dir_fid",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}
	sub := &database.TVSubscription{
		UserID:       1,
		MediaItemID:  itemID,
		TaskName:     "凡人修仙传",
		ShareURL:     "https://pan.quark.cn/s/oldsrc",
		TargetDirFID: "old_dir_fid",
		TargetPath:   "/MoonCast_Library/TV/FanRen",
		Enabled:      true,
	}
	if _, err := db.UpsertSubscription(ctx, sub); err != nil {
		t.Fatalf("UpsertSubscription failed: %v", err)
	}

	sched := NewScheduler(db, qClient, nil, nil)
	res, err := sched.ReplaceSourceFull(ctx, sub, "https://pan.quark.cn/s/newsrc125", "", "", true)
	if err != nil {
		t.Fatalf("ReplaceSourceFull failed: %v", err)
	}
	if res.AddedCount != 125 {
		t.Fatalf("expected AddedCount=125, got %d", res.AddedCount)
	}

	eps, err := db.ListMediaEpisodes(ctx, itemID)
	if err != nil {
		t.Fatalf("ListMediaEpisodes failed: %v", err)
	}
	if len(eps) != 125 {
		t.Fatalf("expected all 125 episodes persisted without truncation, got %d", len(eps))
	}

	newDirFID := res.Subscription.TargetDirFID
	if newDirFID == "" || newDirFID == "old_dir_fid" {
		t.Fatalf("expected brand-new TargetDirFID, got %q", newDirFID)
	}

	folderCounts := make(map[string]int)
	for _, ep := range eps {
		if ep.ParentDirFID != newDirFID {
			t.Fatalf("expected ParentDirFID to stay outer repo FID %q, got %q (ep=%s)", newDirFID, ep.ParentDirFID, ep.FileName)
		}
		folderCounts[ep.FolderName]++
	}
	if folderCounts["[001-040] 风起天南"] != 40 ||
		folderCounts["[041-080] 初入星海"] != 40 ||
		folderCounts["[081-110] 魔道入侵"] != 30 ||
		folderCounts[""] != 15 {
		t.Fatalf("unexpected folder distribution: %+v", folderCounts)
	}

	// 验证网盘新仓下确实创建了 3 个篇章子目录，且走整夹快道未额外发起子目录 CreateFolder 与多次 save
	srv.mu.Lock()
	rootNodes := srv.cloudDirs[newDirFID]
	saveCalls := srv.saveCalls
	createdDirs := srv.createdSeq
	srv.mu.Unlock()
	if saveCalls != 1 {
		t.Fatalf("expected 1 consolidated save call via whole-folder fast path, got %d", saveCalls)
	}
	if createdDirs != 3 {
		t.Fatalf("expected only 3 CreateFolder calls (MoonCast_Library, TV, newDirFID), got %d", createdDirs)
	}
	subDirNames := make(map[string]int)
	rootVideoCount := 0
	for _, n := range rootNodes {
		if n.Dir {
			subDirNames[n.FileName] = len(srv.cloudDirs[n.FID])
		} else {
			rootVideoCount++
		}
	}
	if len(subDirNames) != 3 || rootVideoCount != 15 {
		t.Fatalf("unexpected cloud directory layout: subDirs=%+v rootVideos=%d", subDirNames, rootVideoCount)
	}
}

func TestRunOneMultiSeasonNoLoopAndReconcile(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open failed: %v", err)
	}
	defer db.Close()

	srv := newMockQuarkServer()
	srv.addCloudDir("0", "lib_root", "MoonCast_Library")
	srv.addCloudDir("lib_root", "tv_root", "TV")
	srv.addCloudDir("tv_root", "target_root_fid", "MultiSeasonShow")

	srv.addShareDir("0", mockShareEntry{FID: "sh_s1", FileName: "Season 1", Dir: true, FileType: 0, Token: "tk_s1"})
	srv.addShareDir("0", mockShareEntry{FID: "sh_s2", FileName: "Season 2", Dir: true, FileType: 0, Token: "tk_s2"})
	srv.addShareDir("sh_s1", mockShareEntry{FID: "sh_s1_e1", FileName: "01.mkv", Size: 2048, FileType: 1, Token: "tk_s1_e1"})
	srv.addShareDir("sh_s2", mockShareEntry{FID: "sh_s2_e1", FileName: "01.mkv", Size: 4096, FileType: 1, Token: "tk_s2_e1"})

	qClient, err := quark.NewClient(db, nil)
	if err != nil {
		t.Fatalf("quark.NewClient failed: %v", err)
	}
	_ = qClient.SetCookie(ctx, "test=1")
	qClient.SetHTTPClient(&http.Client{Transport: srv})

	itemID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 1, MediaType: "tv", Title: "多季同名剧", QuarkDirFID: "target_root_fid",
	})
	if err != nil {
		t.Fatalf("InsertMediaItem failed: %v", err)
	}
	sub := &database.TVSubscription{
		UserID:       1,
		MediaItemID:  itemID,
		TaskName:     "多季同名剧",
		ShareURL:     "https://pan.quark.cn/s/multiseason",
		TargetDirFID: "target_root_fid",
		TargetPath:   "/MoonCast_Library/TV/MultiSeasonShow",
		Enabled:      true,
	}
	subID, err := db.UpsertSubscription(ctx, sub)
	if err != nil {
		t.Fatalf("UpsertSubscription failed: %v", err)
	}

	sched := NewScheduler(db, qClient, nil, nil)

	// 1. 首次 RunOne：两季 01.mkv 均应转存并入库
	res1, err := sched.RunOne(ctx, subID)
	if err != nil {
		t.Fatalf("first RunOne failed: %v", err)
	}
	if res1.AddedCount != 2 {
		t.Fatalf("expected AddedCount=2 on first RunOne, got %d", res1.AddedCount)
	}
	eps1, err := db.ListMediaEpisodes(ctx, itemID)
	if err != nil || len(eps1) != 2 {
		t.Fatalf("expected 2 DB episodes after first RunOne, got %d (err=%v)", len(eps1), err)
	}
	if eps1[0].SeasonNum != 1 || eps1[0].FolderName != "Season 1" || eps1[0].ParentDirFID != "target_root_fid" {
		t.Fatalf("unexpected season 1 episode: %+v", eps1[0])
	}
	if eps1[1].SeasonNum != 2 || eps1[1].FolderName != "Season 2" || eps1[1].ParentDirFID != "target_root_fid" {
		t.Fatalf("unexpected season 2 episode: %+v", eps1[1])
	}

	// 2. 二次 RunOne：零重复转存
	srv.mu.Lock()
	srv.saveCalls = 0
	srv.mu.Unlock()
	res2, err := sched.RunOne(ctx, subID)
	if err != nil {
		t.Fatalf("second RunOne failed: %v", err)
	}
	if res2.AddedCount != 0 {
		t.Fatalf("expected AddedCount=0 on second RunOne, got %d", res2.AddedCount)
	}
	srv.mu.Lock()
	saves2 := srv.saveCalls
	srv.mu.Unlock()
	if saves2 != 0 {
		t.Fatalf("expected 0 save HTTP calls on second RunOne, got %d", saves2)
	}

	// 3. 删除 DB 中 Season 2 的集记录后再次 RunOne：自愈补录且不重复转存
	if err := db.DeleteMediaEpisodesByItem(ctx, itemID); err != nil {
		t.Fatalf("DeleteMediaEpisodesByItem failed: %v", err)
	}
	if _, err := db.InsertMediaEpisode(ctx, &database.MediaEpisode{
		MediaItemID:  eps1[0].MediaItemID,
		SeasonNum:    eps1[0].SeasonNum,
		EpisodeNum:   eps1[0].EpisodeNum,
		Title:        eps1[0].Title,
		QuarkFID:     eps1[0].QuarkFID,
		ParentDirFID: eps1[0].ParentDirFID,
		FolderName:   eps1[0].FolderName,
		FileName:     eps1[0].FileName,
		FileSize:     eps1[0].FileSize,
	}); err != nil {
		t.Fatalf("re-insert eps1[0] failed: %v", err)
	}

	res3, err := sched.RunOne(ctx, subID)
	if err != nil {
		t.Fatalf("third RunOne (reconcile) failed: %v", err)
	}
	if res3.AddedCount != 0 {
		t.Fatalf("expected AddedCount=0 during DB reconcile, got %d", res3.AddedCount)
	}
	srv.mu.Lock()
	saves3 := srv.saveCalls
	srv.mu.Unlock()
	if saves3 != 0 {
		t.Fatalf("expected 0 save HTTP calls during DB reconcile, got %d", saves3)
	}
	eps3, err := db.ListMediaEpisodes(ctx, itemID)
	if err != nil || len(eps3) != 2 {
		t.Fatalf("expected DB reconciled back to 2 episodes, got %d (err=%v)", len(eps3), err)
	}
	if eps3[1].SeasonNum != 2 || eps3[1].EpisodeNum != 1 || eps3[1].FolderName != "Season 2" || eps3[1].ParentDirFID != "target_root_fid" {
		t.Fatalf("unexpected reconciled season 2 episode: %+v", eps3[1])
	}
	if res3.Subscription.LastEpisodeCount != 2 || !strings.Contains(res3.Subscription.LastStatus, "自愈补录 1 集") {
		t.Fatalf("unexpected subscription status after reconcile: count=%d status=%q", res3.Subscription.LastEpisodeCount, res3.Subscription.LastStatus)
	}
}
