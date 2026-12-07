package douban

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDoubanSingleflightDiskAndStaleFallback(t *testing.T) {
	var hits atomic.Int32
	var failUpstream atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if failUpstream.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"total":1,"subject_collection_items":[{"id":"123","title":"测试剧集","type":"tv","cover_url":"https://img1.doubanio.com/test.jpg","rating":{"value":8.8},"year":"2026"}]}`))
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	svc := NewService(dataDir, nil)
	svc.apiBase = srv.URL

	// 1. 并发 10 个请求应合并为 1 次上游请求
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := svc.Category(context.Background(), "tv_hot", 1)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if len(res.Items) != 1 || res.Items[0].Title != "测试剧集" {
				t.Errorf("unexpected items: %+v", res.Items)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight 1 upstream hit, got %d", got)
	}

	// 2. 模拟缓存过期且上游 429 限流 -> 必须回退旧缓存而非报错或返回空列表
	svc.mu.Lock()
	ent := svc.cache["tv_hot:1"]
	ent.expiresAt = time.Now().Add(-time.Minute)
	svc.cache["tv_hot:1"] = ent
	svc.mu.Unlock()

	failUpstream.Store(true)
	res, err := svc.Category(context.Background(), "tv_hot", 1)
	if err != nil {
		t.Fatalf("expected stale fallback without error, got %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Title != "测试剧集" {
		t.Fatalf("expected stale item preserved, got %+v", res.Items)
	}

	// 3. 模拟服务重启（新 Service 实例无内存缓存），但磁盘缓存仍存在 -> 秒回且不打挂
	svc2 := NewService(dataDir, nil)
	svc2.apiBase = srv.URL
	res2, err := svc2.Category(context.Background(), "tv_hot", 1)
	if err != nil {
		t.Fatalf("expected disk cache hit after restart, got %v", err)
	}
	if len(res2.Items) != 1 || res2.Items[0].Title != "测试剧集" {
		t.Fatalf("expected disk cached item, got %+v", res2.Items)
	}
}
