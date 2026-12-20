package updater

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestGiteeRawRedirect(t *testing.T) {
	path := "/yueguang145/mooncast-endpoints/raw/master/server_packages.json"
	first, _ := http.NewRequest("GET", "https://gitee.com"+path+"?t=1", nil)
	for _, link := range []string{"https://raw.giteeusercontent.com" + path + "?signature=sample", "https://raw.giteeusercontent.com/other", "https://raw.giteeusercontent.com.example.org" + path, "http://raw.giteeusercontent.com" + path} {
		next, _ := http.NewRequest("GET", link, nil)
		allowed := client(0).CheckRedirect(next, []*http.Request{first}) == nil
		if allowed != strings.HasSuffix(link, "?signature=sample") {
			t.Fatal(link)
		}
	}
}
func TestLiveGiteeNotes(t *testing.T) {
	if os.Getenv("MOONCAST_CHECK_LIVE") != "1" {
		t.Skip("opt-in live read")
	}
	for _, node := range []string{"gitee", "auto"} {
		c, e := CheckUpdate(context.Background(), node)
		if e != nil {
			t.Fatal(e)
		}
		t.Log(node, c.LatestVersion, len(c.Notes), c.SelectedNode, c.Status)
		if len(c.Notes) == 0 || !strings.Contains(c.SelectedNode, "Gitee") || c.Status != "verified" && c.CanApply {
			t.Fatal("invalid online notes")
		}
	}
}
