package rules

import "testing"

func TestIsVarietyOrSpecial(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"先导片.mp4", true},
		{"第1期花絮.mkv", true},
		{"SP01.mkv", true},
		{"OVA1.mp4", true},
		{"OAD2.mkv", true},
		{"超前企划.mp4", true},
		{"加更版.mp4", true},
		{"加更.mp4", true},
		{"番外篇.mkv", true},
		{"番外.mkv", true},
		{"特辑.mp4", true},
		{"纯享版.mp4", true},
		{"纯享.mp4", true},
		{"彩蛋.mp4", true},
		{"特别篇.mkv", true},
		{"Show.S01.SP01.1080p.mkv", true},
		{"[SP].mp4", true},
		{"第01集.mkv", false},
		{"S01E02.mp4", false},
		{"Spider-Man.2002.1080p.mkv", false},
		{"Space.Odyssey.mp4", false},
		{"ESPORTS.mp4", false},
		{"SPAM.mp4", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := IsVarietyOrSpecial(tc.in); got != tc.want {
			t.Errorf("IsVarietyOrSpecial(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestHasExplicitTVEpisodePattern(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"S01E01.mp4", true},
		{"S1 E12.mkv", true},
		{"EP01.mp4", true},
		{"E01.mp4", true},
		{"Show.S01E01v2.mp4", true},
		{"Show.S01E01E02.mp4", true},
		{"Show.S01E01-E02.mp4", true},
		{"Show.S01.E01.mp4", true},
		{"Show_EP01_220G.mkv", true},
		{"狂飙S01E01.mp4", true},
		{"狂飙E01.mp4", true},
		{"第01集.mkv", true},
		{"第1集.mp4", true},
		{"第十二话.mkv", true},
		{"第一百零一話.mkv", true},
		{"第1期.mp4", true},
		{"歌手2024第1期.mp4", true},
		{"Episode 05.mkv", true},
		{"EP.01.mp4", true},
		{"Episode.2024.1080p.mkv", false},
		{"The.Episode.2024.mkv", false},
		{"Step.1.mp4", false},
		{"Type1.mp4", false},
		{"1080p.mp4", false},
		{"2160p.HEVC.x265.mkv", false},
		{"Wall-E (2008).mp4", false},
		{"Formula E 2024.mp4", false},
		{"A Quiet Place.mp4", false},
		{"I Am Legend.mp4", false},
		{"5G时代.mp4", false},
		{"第2部.mp4", false},
		{"风骚律师 第6季.mp4", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := HasExplicitTVEpisodePattern(tc.in); got != tc.want {
			t.Errorf("HasExplicitTVEpisodePattern(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestIsCollectionHint(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"漫威电影合集", true},
		{"宫崎骏动画合集", true},
		{"新海诚作品集", true},
		{"哈利波特系列", true},
		{"哈利波特 全8部", true},
		{"全 10 部", true},
		{"经典电影精选", true},
		{"蓝光珍藏版", true},
		{"漫威珍藏", true},
		{"前三季", true},
		{"黑客帝国三部曲", true},
		{"第2部", false},
		{"冰雪奇缘2", false},
		{"流浪地球", false},
		{"A Quiet Place", false},
		{"5G时代", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := IsCollectionHint(tc.in); got != tc.want {
			t.Errorf("IsCollectionHint(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
