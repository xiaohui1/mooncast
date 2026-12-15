package quark

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func jsonHTTPResp(payload any) *http.Response {
	b, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestListFilesPaginationCap100(t *testing.T) {
	ctx := context.Background()
	var pages []string
	var sizes []string

	c := &Client{
		http: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/1/clouddrive"+pathList {
					t.Fatalf("unexpected path: %s", r.URL.Path)
				}
				q := r.URL.Query()
				pageStr := q.Get("_page")
				sizeStr := q.Get("_size")
				pages = append(pages, pageStr)
				sizes = append(sizes, sizeStr)

				page := 1
				_, _ = fmt.Sscanf(pageStr, "%d", &page)
				const total = 250
				const serverCap = 100
				start := (page - 1) * serverCap
				end := start + serverCap
				if end > total {
					end = total
				}
				var list []map[string]any
				if start < total {
					for i := start; i < end; i++ {
						list = append(list, map[string]any{
							"fid":       fmt.Sprintf("fid_%03d", i+1),
							"file_name": fmt.Sprintf("%03d.mkv", i+1),
							"size":      int64(1024 + i),
							"dir":       false,
							"file_type": 1,
							"pdir_fid":  "dir_root",
						})
					}
				}
				return jsonHTTPResp(map[string]any{
					"status":   200,
					"code":     0,
					"data":     map[string]any{"list": list},
					"metadata": map[string]any{"_total": total},
				}), nil
			}),
		},
		cookie: "test=1",
	}

	items, err := c.ListFiles(ctx, "dir_root")
	if err != nil {
		t.Fatalf("ListFiles failed: %v", err)
	}
	if len(items) != 250 {
		t.Fatalf("expected 250 items across 3 pages, got %d", len(items))
	}
	if len(pages) != 3 || pages[0] != "1" || pages[1] != "2" || pages[2] != "3" {
		t.Fatalf("expected 3 page requests [1 2 3], got %v", pages)
	}
	for i, s := range sizes {
		if s != "100" {
			t.Fatalf("expected _size=100 on page %d, got %q", i+1, s)
		}
	}
	if items[0].ID != "fid_001" || items[249].ID != "fid_250" {
		t.Fatalf("unexpected boundary items: first=%s last=%s", items[0].ID, items[249].ID)
	}
}

func TestSaveShareFilesAutoBatching(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var batchLens []int
	taskResults := make(map[string][]string)

	c := &Client{
		http: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/1/clouddrive" + pathShareSave:
					var body struct {
						FIDList      []string `json:"fid_list"`
						FIDTokenList []string `json:"fid_token_list"`
						ToPdirFID    string   `json:"to_pdir_fid"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatalf("decode save body: %v", err)
					}
					if body.ToPdirFID != "dest_dir" {
						t.Fatalf("unexpected to_pdir_fid: %q", body.ToPdirFID)
					}
					mu.Lock()
					batchIdx := len(batchLens) + 1
					batchLens = append(batchLens, len(body.FIDList))
					taskID := fmt.Sprintf("task_%d", batchIdx)
					saved := make([]string, 0, len(body.FIDList))
					for _, f := range body.FIDList {
						saved = append(saved, "saved_"+f)
					}
					taskResults[taskID] = saved
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"task_id": taskID},
					}), nil
				case "/1/clouddrive" + pathTask:
					taskID := r.URL.Query().Get("task_id")
					mu.Lock()
					saved := taskResults[taskID]
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data": map[string]any{
							"status": 2,
							"save_as": map[string]any{
								"save_as_top_fids": saved,
							},
						},
					}), nil
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					return nil, nil
				}
			}),
		},
		cookie: "test=1",
	}

	items := make([]ShareFileItem, 135)
	for i := range items {
		items[i] = ShareFileItem{
			FID:           fmt.Sprintf("src_%03d", i+1),
			FileName:      fmt.Sprintf("%03d.mkv", i+1),
			ShareFidToken: fmt.Sprintf("tok_%03d", i+1),
			IsVideo:       true,
		}
	}

	got, err := c.SaveShareFiles(ctx, "pwd1", "stoken1", "dest_dir", items)
	if err != nil {
		t.Fatalf("SaveShareFiles failed: %v", err)
	}
	if len(batchLens) != 3 || batchLens[0] != 50 || batchLens[1] != 50 || batchLens[2] != 35 {
		t.Fatalf("expected batches [50 50 35], got %v", batchLens)
	}
	if len(got) != 135 {
		t.Fatalf("expected 135 returned topFIDs, got %d", len(got))
	}
	if got[0] != "saved_src_001" || got[134] != "saved_src_135" {
		t.Fatalf("unexpected returned FIDs: first=%q last=%q", got[0], got[134])
	}
}

func TestSaveShareFilesBySubDirAndRelativeSubDir(t *testing.T) {
	if got := RelativeSubDir("F R X X Z 韩老魔~/[001-017] 风起天南/001.mkv", "F R X X Z 韩老魔~"); got != "[001-017] 风起天南" {
		t.Fatalf("unexpected RelativeSubDir: %q", got)
	}
	if got := RelativeSubDir("F R X X Z 韩老魔~/001.mkv", "F R X X Z 韩老魔~"); got != "" {
		t.Fatalf("expected empty subdir for root file under prefix, got %q", got)
	}
	if got := RelativeSubDir("F R X X Z 韩老魔~", "F R X X Z 韩老魔~"); got != "" {
		t.Fatalf("expected empty subdir when rel equals basePrefix, got %q", got)
	}
	if got := DirOfRelPath("../001.mkv"); got != "" {
		t.Fatalf("expected empty DirOfRelPath for parent traversal, got %q", got)
	}
	if got := DirOfRelPath("001.mkv"); got != "" {
		t.Fatalf("expected empty DirOfRelPath for flat filename, got %q", got)
	}

	ctx := context.Background()
	var mu sync.Mutex
	folders := map[string][]fileEntry{
		"root_fid": {},
	}
	createdSeq := 0
	savesByDest := make(map[string][]string)
	taskResults := make(map[string][]string)
	taskSeq := 0

	c := &Client{
		http: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/1/clouddrive" + pathList:
					pdir := r.URL.Query().Get("pdir_fid")
					mu.Lock()
					list := append([]fileEntry(nil), folders[pdir]...)
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status":   200,
						"code":     0,
						"data":     map[string]any{"list": list},
						"metadata": map[string]any{"_total": len(list)},
					}), nil
				case "/1/clouddrive" + pathCreate:
					var body struct {
						PdirFID  string `json:"pdir_fid"`
						FileName string `json:"file_name"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					createdSeq++
					newFID := fmt.Sprintf("sub_fid_%d", createdSeq)
					folders[body.PdirFID] = append(folders[body.PdirFID], fileEntry{
						FID:      newFID,
						FileName: body.FileName,
						Dir:      true,
						FileType: 0,
						PdirFID:  body.PdirFID,
					})
					folders[newFID] = nil
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"fid": newFID},
					}), nil
				case "/1/clouddrive" + pathShareSave:
					var body struct {
						FIDList   []string `json:"fid_list"`
						ToPdirFID string   `json:"to_pdir_fid"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					taskSeq++
					taskID := fmt.Sprintf("t_%d", taskSeq)
					savesByDest[body.ToPdirFID] = append(savesByDest[body.ToPdirFID], body.FIDList...)
					saved := make([]string, 0, len(body.FIDList))
					for _, fid := range body.FIDList {
						saved = append(saved, "dst_"+fid)
					}
					taskResults[taskID] = saved
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"task_id": taskID},
					}), nil
				case "/1/clouddrive" + pathTask:
					taskID := r.URL.Query().Get("task_id")
					mu.Lock()
					saved := taskResults[taskID]
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data": map[string]any{
							"status": 2,
							"save_as": map[string]any{
								"save_as_top_fids": saved,
							},
						},
					}), nil
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					return nil, nil
				}
			}),
		},
		cookie: "test=1",
	}

	items := []ShareFileItem{
		{
			FID:           "f1",
			FileName:      "001.mkv",
			RelPath:       "F R X X Z 韩老魔~/[001-017] 风起天南/001.mkv",
			ShareFidToken: "t1",
			IsVideo:       true,
		},
		{
			FID:           "f2",
			FileName:      "018.mkv",
			RelPath:       "F R X X Z 韩老魔~/[018-040] 初入星海/018.mkv",
			ShareFidToken: "t2",
			IsVideo:       true,
		},
		{
			FID:           "f0",
			FileName:      "000.mkv",
			RelPath:       "F R X X Z 韩老魔~/000.mkv",
			ShareFidToken: "t0",
			IsVideo:       true,
		},
	}

	topFIDs, err := c.SaveShareFilesBySubDir(ctx, "pwd1", "stoken1", "root_fid", "F R X X Z 韩老魔~", items, nil, nil)
	if err != nil {
		t.Fatalf("SaveShareFilesBySubDir failed: %v", err)
	}
	if len(topFIDs) != 3 {
		t.Fatalf("expected 3 topFIDs, got %v", topFIDs)
	}
	if len(folders["root_fid"]) != 2 {
		t.Fatalf("expected 2 created subfolders under root_fid, got %+v", folders["root_fid"])
	}
	if folders["root_fid"][0].FileName != "[001-017] 风起天南" || folders["root_fid"][1].FileName != "[018-040] 初入星海" {
		t.Fatalf("unexpected created folder names: %+v", folders["root_fid"])
	}
	if got := strings.Join(savesByDest[folders["root_fid"][0].FID], ","); got != "f1" {
		t.Fatalf("expected f1 saved to first subfolder, got %q", got)
	}
	if got := strings.Join(savesByDest[folders["root_fid"][1].FID], ","); got != "f2" {
		t.Fatalf("expected f2 saved to second subfolder, got %q", got)
	}
	if got := strings.Join(savesByDest["root_fid"], ","); got != "f0" {
		t.Fatalf("expected f0 saved to root_fid, got %q", got)
	}
}

func TestSaveShareFilesBySubDirWholeFolderFastPath(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	shareDirs := map[string][]map[string]any{
		"0": {
			{"fid": "d1", "file_name": "[001-017] 风起天南", "dir": true, "file_type": 0, "share_fid_token": "dt1"},
			{"fid": "d2", "file_name": "[018-040] 初入星海", "dir": true, "file_type": 0, "share_fid_token": "dt2"},
			{"fid": "d3", "file_name": "[041-080] 魔道入侵", "dir": true, "file_type": 0, "share_fid_token": "dt3"},
			{"fid": "f0", "file_name": "000.mkv", "size": int64(500), "dir": false, "file_type": 1, "share_fid_token": "ft0"},
		},
		"d1": {
			{"fid": "f1", "file_name": "001.mkv", "size": int64(1000), "dir": false, "file_type": 1, "share_fid_token": "ft1"},
			{"fid": "f2", "file_name": "002.mkv", "size": int64(1001), "dir": false, "file_type": 1, "share_fid_token": "ft2"},
		},
		"d2": {
			{"fid": "f3", "file_name": "018.mkv", "size": int64(1002), "dir": false, "file_type": 1, "share_fid_token": "ft3"},
		},
		"d3": {
			{"fid": "f4", "file_name": "041.mkv", "size": int64(1003), "dir": false, "file_type": 1, "share_fid_token": "ft4"},
		},
	}

	createFolderCalls := 0
	saveCalls := 0
	var savedFIDs []string
	var savedToDest string
	taskResults := make(map[string][]string)

	c := &Client{
		http: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/1/clouddrive" + pathShareToken:
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"stoken": "st_fast", "title": "FastShow"},
					}), nil
				case "/1/clouddrive" + pathShareDetail:
					pdir := r.URL.Query().Get("pdir_fid")
					list := shareDirs[pdir]
					return jsonHTTPResp(map[string]any{
						"status":   200,
						"code":     0,
						"data":     map[string]any{"list": list},
						"metadata": map[string]any{"_total": len(list)},
					}), nil
				case "/1/clouddrive" + pathCreate:
					mu.Lock()
					createFolderCalls++
					mu.Unlock()
					t.Fatalf("CreateFolder should not be called on whole-folder fast path")
					return nil, nil
				case "/1/clouddrive" + pathShareSave:
					var body struct {
						FIDList   []string `json:"fid_list"`
						ToPdirFID string   `json:"to_pdir_fid"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					saveCalls++
					savedToDest = body.ToPdirFID
					savedFIDs = append(savedFIDs, body.FIDList...)
					top := make([]string, 0, len(body.FIDList))
					for _, fid := range body.FIDList {
						top = append(top, "dst_"+fid)
					}
					taskResults["t_fast"] = top
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"task_id": "t_fast"},
					}), nil
				case "/1/clouddrive" + pathTask:
					taskID := r.URL.Query().Get("task_id")
					mu.Lock()
					top := taskResults[taskID]
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data": map[string]any{
							"status":  2,
							"save_as": map[string]any{"save_as_top_fids": top},
						},
					}), nil
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					return nil, nil
				}
			}),
		},
		cookie:         "test=1",
		shareCache:     make(map[string]cachedShareInspect),
		shareDirsByPwd: make(map[string]map[string]ShareFileItem),
	}

	_, pwdID, stoken, items, err := c.InspectShareFiles(ctx, "https://pan.quark.cn/s/fastpath123", "")
	if err != nil {
		t.Fatalf("InspectShareFiles failed: %v", err)
	}
	// 非空目录不得进入返回给前端的 items 列表
	for _, it := range items {
		if it.IsDir {
			t.Fatalf("InspectShareFiles should not expose non-empty dir in result: %+v", it)
		}
	}
	if len(items) != 5 {
		t.Fatalf("expected 5 leaf files from InspectShareFiles, got %d", len(items))
	}

	topFIDs, err := c.SaveShareFilesBySubDir(ctx, pwdID, stoken, "root_fid", "", items, nil, items)
	if err != nil {
		t.Fatalf("SaveShareFilesBySubDir failed: %v", err)
	}
	if createFolderCalls != 0 {
		t.Fatalf("expected 0 CreateFolder calls, got %d", createFolderCalls)
	}
	if saveCalls != 1 {
		t.Fatalf("expected 1 single batch save call, got %d", saveCalls)
	}
	if savedToDest != "root_fid" {
		t.Fatalf("expected save to root_fid, got %q", savedToDest)
	}
	if strings.Join(savedFIDs, ",") != "d1,d2,d3,f0" {
		t.Fatalf("expected whole folders + root file [d1 d2 d3 f0], got %v", savedFIDs)
	}
	if len(topFIDs) != 4 {
		t.Fatalf("expected 4 topFIDs returned, got %v", topFIDs)
	}
}

func TestSaveShareFilesBySubDirFilteredFallback(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	shareDirs := map[string][]map[string]any{
		"0": {
			{"fid": "s1", "file_name": "Season 1", "dir": true, "file_type": 0, "share_fid_token": "st1"},
			{"fid": "s2", "file_name": "Season 2", "dir": true, "file_type": 0, "share_fid_token": "st2"},
		},
		"s1": {
			{"fid": "s1_4k", "file_name": "01.4K.mkv", "size": int64(4000), "dir": false, "file_type": 1, "share_fid_token": "ft_s1_4k"},
			{"fid": "s1_1080", "file_name": "01.1080p.mkv", "size": int64(1000), "dir": false, "file_type": 1, "share_fid_token": "ft_s1_1080"},
		},
		"s2": {
			{"fid": "s2_4k", "file_name": "01.4K.mkv", "size": int64(4000), "dir": false, "file_type": 1, "share_fid_token": "ft_s2_4k"},
			{"fid": "s2_1080", "file_name": "01.1080p.mkv", "size": int64(1000), "dir": false, "file_type": 1, "share_fid_token": "ft_s2_1080"},
		},
	}

	listCalls := make(map[string]int)
	folders := map[string][]fileEntry{"root_fid": {}}
	createdSeq := 0
	savesByDest := make(map[string][]string)
	taskResults := make(map[string][]string)
	taskSeq := 0

	c := &Client{
		http: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/1/clouddrive" + pathShareToken:
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"stoken": "st_fb", "title": "FilteredShow"},
					}), nil
				case "/1/clouddrive" + pathShareDetail:
					pdir := r.URL.Query().Get("pdir_fid")
					list := shareDirs[pdir]
					return jsonHTTPResp(map[string]any{
						"status":   200,
						"code":     0,
						"data":     map[string]any{"list": list},
						"metadata": map[string]any{"_total": len(list)},
					}), nil
				case "/1/clouddrive" + pathList:
					pdir := r.URL.Query().Get("pdir_fid")
					mu.Lock()
					listCalls[pdir]++
					list := append([]fileEntry(nil), folders[pdir]...)
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status":   200,
						"code":     0,
						"data":     map[string]any{"list": list},
						"metadata": map[string]any{"_total": len(list)},
					}), nil
				case "/1/clouddrive" + pathCreate:
					var body struct {
						PdirFID  string `json:"pdir_fid"`
						FileName string `json:"file_name"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					createdSeq++
					newFID := fmt.Sprintf("sub_fid_%d", createdSeq)
					folders[body.PdirFID] = append(folders[body.PdirFID], fileEntry{
						FID:      newFID,
						FileName: body.FileName,
						Dir:      true,
						FileType: 0,
						PdirFID:  body.PdirFID,
					})
					folders[newFID] = nil
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"fid": newFID},
					}), nil
				case "/1/clouddrive" + pathShareSave:
					var body struct {
						FIDList   []string `json:"fid_list"`
						ToPdirFID string   `json:"to_pdir_fid"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					taskSeq++
					taskID := fmt.Sprintf("t_%d", taskSeq)
					savesByDest[body.ToPdirFID] = append(savesByDest[body.ToPdirFID], body.FIDList...)
					top := make([]string, 0, len(body.FIDList))
					for _, fid := range body.FIDList {
						top = append(top, "dst_"+fid)
					}
					taskResults[taskID] = top
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data":   map[string]any{"task_id": taskID},
					}), nil
				case "/1/clouddrive" + pathTask:
					taskID := r.URL.Query().Get("task_id")
					mu.Lock()
					top := taskResults[taskID]
					mu.Unlock()
					return jsonHTTPResp(map[string]any{
						"status": 200,
						"code":   0,
						"data": map[string]any{
							"status":  2,
							"save_as": map[string]any{"save_as_top_fids": top},
						},
					}), nil
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
					return nil, nil
				}
			}),
		},
		cookie:         "test=1",
		shareCache:     make(map[string]cachedShareInspect),
		shareDirsByPwd: make(map[string]map[string]ShareFileItem),
	}

	_, pwdID, stoken, allItems, err := c.InspectShareFiles(ctx, "https://pan.quark.cn/s/filtered123", "")
	if err != nil {
		t.Fatalf("InspectShareFiles failed: %v", err)
	}
	var chosen []ShareFileItem
	for _, it := range allItems {
		if strings.Contains(it.FileName, "4K") {
			chosen = append(chosen, it)
		}
	}
	if len(chosen) != 2 {
		t.Fatalf("expected 2 chosen 4K files, got %d", len(chosen))
	}

	topFIDs, err := c.SaveShareFilesBySubDir(ctx, pwdID, stoken, "root_fid", "", chosen, nil, allItems)
	if err != nil {
		t.Fatalf("SaveShareFilesBySubDir failed: %v", err)
	}
	if len(topFIDs) != 2 {
		t.Fatalf("expected 2 topFIDs, got %v", topFIDs)
	}
	if listCalls["root_fid"] != 1 {
		t.Fatalf("expected ListFiles(root_fid) called at most 1 time, got %d", listCalls["root_fid"])
	}
	if len(folders["root_fid"]) != 2 {
		t.Fatalf("expected 2 subfolders created under root_fid, got %+v", folders["root_fid"])
	}
	if got := strings.Join(savesByDest[folders["root_fid"][0].FID], ","); got != "s1_4k" {
		t.Fatalf("expected s1_4k saved to Season 1, got %q", got)
	}
	if got := strings.Join(savesByDest[folders["root_fid"][1].FID], ","); got != "s2_4k" {
		t.Fatalf("expected s2_4k saved to Season 2, got %q", got)
	}
}
