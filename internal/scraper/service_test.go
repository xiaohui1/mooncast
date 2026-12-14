package scraper

import "testing"

func TestSanitizeTitleHint(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "preserve English A Quiet Place", in: "A Quiet Place", want: "A Quiet Place"},
		{name: "preserve English I Am Legend", in: "I Am Legend", want: "I Am Legend"},
		{name: "preserve English X Men", in: "X Men", want: "X Men"},
		{name: "preserve X战警 without space", in: "X战警", want: "X战警"},
		{name: "protect 5G bare", in: "5G", want: "5G"},
		{name: "protect 5G时代", in: "5G时代", want: "5G时代"},
		{name: "protect Hello 5G", in: "Hello 5G", want: "Hello 5G"},
		{name: "preserve sequel 冰雪奇缘2", in: "冰雪奇缘2", want: "冰雪奇缘2"},
		{name: "never break 第2部", in: "第2部", want: "第2部"},
		{name: "strip alpha index before Hanzi", in: "A 阿拉丁", want: "阿拉丁"},
		{name: "strip alpha index with emoji and year", in: "⭐ A 阿拉丁 (2019)", want: "阿拉丁"},
		{name: "strip season count and 220G", in: "风骚律师 6季 220G", want: "风骚律师"},
		{name: "strip 全6季 and 440GB", in: "风骚律师 全6季 440GB", want: "风骚律师"},
		{name: "strip 第6季 and 14.5TB", in: "风骚律师 第6季 14.5TB", want: "风骚律师"},
		{name: "strip douban rating and 蓝光珍藏版", in: "流浪地球 豆瓣评分：7.9 蓝光珍藏版", want: "流浪地球"},
		{name: "strip ASCII colon douban rating and 蓝光珍藏", in: "流浪地球 豆瓣评分:8.5 蓝光珍藏", want: "流浪地球"},
		{name: "strip 全8部 and bracketed size", in: "哈利波特 全 8 部 [440GB]", want: "哈利波特"},
		{name: "preserve 四季如春", in: "四季如春", want: "四季如春"},
		{name: "preserve 第1季度报告", in: "第1季度报告", want: "第1季度报告"},
		{name: "do not strip 220GHz", in: "220GHz", want: "220GHz"},
		{name: "do not strip 100Girlfriends", in: "100Girlfriends", want: "100Girlfriends"},
		{name: "dotted season and size", in: "风骚律师.6季.220G", want: "风骚律师"},
		{name: "5G with other size suffix", in: "Hello 5G 220G", want: "Hello 5G"},
		{name: "5G with year", in: "5G (2020)", want: "5G"},
		{name: "consecutive underscore size tokens", in: "电影_220G_440GB", want: "电影"},
		{name: "5G followed by underscore size token", in: "Hello_5G_220G", want: "Hello_5G"},
		{name: "5G bare with underscore size token", in: "5G_440GB", want: "5G"},
		{name: "size only underscore pair", in: "220G_440GB", want: ""},
		{name: "underscore season and double sizes", in: "风骚律师_全6季_220G_440GB", want: "风骚律师"},
		{name: "season range hyphen", in: "风骚律师 1-6季", want: "风骚律师"},
		{name: "season range with 第 and size", in: "风骚律师 第1-6季 220G", want: "风骚律师"},
		{name: "season range tilde and size", in: "黑镜 1~6季 440GB", want: "黑镜"},
		{name: "chinese numeral season 全六季", in: "风骚律师 全六季 220G", want: "风骚律师"},
		{name: "preserve 第一季度", in: "第一季度报告", want: "第一季度报告"},
		{name: "douban rating with 分 suffix", in: "流浪地球 豆瓣评分：7.9分 蓝光珍藏版", want: "流浪地球"},
		{name: "all parts range 全1-8部", in: "哈利波特 全1-8部", want: "哈利波特"},
		{name: "all parts chinese numeral 全八部", in: "哈利波特 全八部", want: "哈利波特"},
		{name: "do not corrupt 全1080p into p", in: "全1080p", want: "全"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeTitleHint(tc.in)
			if got != tc.want {
				t.Fatalf("sanitizeTitleHint(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestExtractTitleAndYear(t *testing.T) {
	tests := []struct {
		name      string
		hint      string
		filenames []string
		wantTitle string
		wantYear  int
	}{
		{name: "A Quiet Place", hint: "A Quiet Place", wantTitle: "A Quiet Place"},
		{name: "A Quiet Place with year and quality", hint: "A Quiet Place (2018) 1080p BluRay", wantTitle: "A Quiet Place", wantYear: 2018},
		{name: "I Am Legend", hint: "I Am Legend", wantTitle: "I Am Legend"},
		{name: "X Men", hint: "X Men", wantTitle: "X Men"},
		{name: "5G", hint: "5G", wantTitle: "5G"},
		{name: "5G时代", hint: "5G时代", wantTitle: "5G时代"},
		{name: "Hello 5G", hint: "Hello 5G", wantTitle: "Hello 5G"},
		{name: "冰雪奇缘2", hint: "冰雪奇缘2", wantTitle: "冰雪奇缘2"},
		{name: "第2部", hint: "第2部", wantTitle: "第2部"},
		{name: "A 阿拉丁", hint: "A 阿拉丁", wantTitle: "阿拉丁"},
		{name: "A 阿拉丁 from filenames", hint: "", filenames: []string{"A 阿拉丁 (2019) 1080p.mkv"}, wantTitle: "阿拉丁", wantYear: 2019},
		{name: "风骚律师 6季 220G", hint: "风骚律师 6季 220G", wantTitle: "风骚律师"},
		{name: "流浪地球 豆瓣评分：7.9 蓝光珍藏版", hint: "流浪地球 豆瓣评分：7.9 蓝光珍藏版", wantTitle: "流浪地球"},
		{name: "哈利波特 全8部 14.5TB", hint: "哈利波特 全8部 14.5TB", wantTitle: "哈利波特"},
		{name: "Hello_5G_220G", hint: "Hello_5G_220G", wantTitle: "Hello 5G"},
		{name: "风骚律师 第1-6季 220G", hint: "风骚律师 第1-6季 220G", wantTitle: "风骚律师"},
		{name: "流浪地球 豆瓣评分：7.9分 蓝光珍藏版", hint: "流浪地球 豆瓣评分：7.9分 蓝光珍藏版", wantTitle: "流浪地球"},
		{name: "风骚律师 全六季 220G", hint: "风骚律师 全六季 220G", wantTitle: "风骚律师"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTitle, gotYear := ExtractTitleAndYear(tc.hint, tc.filenames)
			if gotTitle != tc.wantTitle {
				t.Fatalf("ExtractTitleAndYear(%q, %v) title = %q, want %q", tc.hint, tc.filenames, gotTitle, tc.wantTitle)
			}
			if tc.wantYear > 0 {
				if gotYear == nil || *gotYear != tc.wantYear {
					t.Fatalf("ExtractTitleAndYear(%q, %v) year = %v, want %d", tc.hint, tc.filenames, gotYear, tc.wantYear)
				}
			}
		})
	}
}
