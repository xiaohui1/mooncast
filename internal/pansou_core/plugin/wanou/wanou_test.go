package wanou

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWanouHTMLSearchAndCache(t *testing.T) {
	var detailHits int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/index.php/vodsearch/"):
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`
<!DOCTYPE html>
<html>
<body>
  <div class="module-items">
    <a href="/voddetail/101.html" title="下载测试电影">下载</a>
    <a href="/voddetail/101.html" title="测试电影 &amp; 4K">测试电影</a>
    <a href="/voddetail/101.html" title="测试电影 &amp; 4K">重复项</a>
    <a href="/voddetail/202.html" title="下载另一部">下载</a>
  </div>
</body>
</html>`))
		case r.URL.Path == "/voddetail/101.html":
			atomic.AddInt32(&detailHits, 1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`
<!DOCTYPE html>
<html>
<body>
  <h1>测试电影 &amp; 4K</h1>
  <div class="video-info-aux"><a href="/year/2025.html">2025</a></div>
  <div class="video-info-items">
    <span class="video-info-itemtitle">备注：</span><div class="video-info-item">4K杜比视界</div>
  </div>
  <div class="module-row-info">
    <a href="https://pan.quark.cn/s/abc123XYZ?pwd=8888">夸克网盘</a>
    <span>https://pan.quark.cn/s/abc123XYZ</span>
    <a href="https://pan.quark.cn/s/def456UVW">夸克无密码</a>
  </div>
</body>
</html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("WOGG_BASE_URL", srv.URL)

	p := NewWanouPlugin()

	results, err := p.Search("测试电影", map[string]interface{}{"refresh": true})
	if err != nil {
		t.Fatalf("first Search failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 deduplicated result, got %d", len(results))
	}

	res := results[0]
	if res.UniqueID != "wanou-101" {
		t.Errorf("expected UniqueID wanou-101, got %q", res.UniqueID)
	}
	if !strings.Contains(res.Title, "测试电影 & 4K") || !strings.Contains(res.Title, "4K杜比视界") {
		t.Errorf("unexpected title: %q", res.Title)
	}
	if len(res.Tags) != 1 || res.Tags[0] != "2025" {
		t.Errorf("expected year tag [2025], got %v", res.Tags)
	}
	if len(res.Links) != 2 {
		t.Fatalf("expected 2 unique quark links, got %d: %+v", len(res.Links), res.Links)
	}
	if res.Links[0].Type != "quark" || res.Links[0].URL != "https://pan.quark.cn/s/abc123XYZ?pwd=8888" || res.Links[0].Password != "8888" {
		t.Errorf("unexpected first link: %+v", res.Links[0])
	}
	if res.Links[1].Type != "quark" || res.Links[1].URL != "https://pan.quark.cn/s/def456UVW" || res.Links[1].Password != "" {
		t.Errorf("unexpected second link: %+v", res.Links[1])
	}
	if got := atomic.LoadInt32(&detailHits); got != 1 {
		t.Fatalf("expected detail endpoint hit count 1 after first search, got %d", got)
	}

	// Second search (force refresh to bypass search-level cache) must hit detailCache.
	results2, err := p.Search("测试电影", map[string]interface{}{"refresh": true})
	if err != nil {
		t.Fatalf("second Search failed: %v", err)
	}
	if len(results2) != 1 {
		t.Fatalf("expected 1 result on second search, got %d", len(results2))
	}
	if got := atomic.LoadInt32(&detailHits); got != 1 {
		t.Fatalf("expected detail endpoint hit count to stay 1 via detail cache, got %d", got)
	}
}
