package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"mooncast/internal/pansou_core/model"
)

func TestMergeResultsByTypeDigestPostIsolation(t *testing.T) {
	var lines []string
	var links []model.Link
	for i := 1; i <= 10; i++ {
		title := fmt.Sprintf("无关剧集%d (2026) 4K", i)
		if i == 7 {
			title = "两|京|十|五|日 (2026) 4K HDR 更16集"
		}
		u := fmt.Sprintf("https://pan.quark.cn/s/digest%02d", i)
		lines = append(lines, title)
		lines = append(lines, "夸克链接："+u)
		links = append(links, model.Link{
			Type: "quark",
			URL:  u,
		})
	}

	digestResult := model.SearchResult{
		MessageID: "1001",
		Channel:   "TG654TG",
		Datetime:  time.Now(),
		Title:     "11/23 影视更新",
		Content:   strings.Join(lines, "\n"),
		Links:     links,
	}

	merged := mergeResultsByType([]model.SearchResult{digestResult}, "两京十五日", []string{"quark"})
	got := merged["quark"]
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 matched link from 10-link digest post, got %d: %+v", len(got), got)
	}
	if got[0].URL != "https://pan.quark.cn/s/digest07" {
		t.Fatalf("expected digest07 link, got %s", got[0].URL)
	}
	if got[0].Source != "tg:TG654TG" {
		t.Fatalf("expected source tg:TG654TG, got %s", got[0].Source)
	}

	// 单部作品帖（<= 2 条链接且非泛汇总标题）仍支持正文关键词兜底放行与防和谐归一化匹配
	singlePost := model.SearchResult{
		MessageID: "1002",
		Channel:   "TG654TG",
		Datetime:  time.Now(),
		Title:     "热门新剧分享",
		Content:   "剧名：两·京·十·五·日 (2026)\n画质：4K HDR\n链接：https://pan.quark.cn/s/single01",
		Links: []model.Link{
			{Type: "quark", URL: "https://pan.quark.cn/s/single01"},
		},
	}
	mergedSingle := mergeResultsByType([]model.SearchResult{singlePost}, "两京十五日", []string{"quark"})
	if len(mergedSingle["quark"]) != 1 || mergedSingle["quark"][0].URL != "https://pan.quark.cn/s/single01" {
		t.Fatalf("expected single post fallback match to keep link, got %+v", mergedSingle["quark"])
	}
}
