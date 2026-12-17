package fnos

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"mooncast/internal/httpx"
)

type Hit struct {
	ID, Title, Year, MediaType, Poster string
	SeasonCount                       int
}

var (
	imdbID    = regexp.MustCompile(`^tt[0-9]+$`)
	tmdbID    = regexp.MustCompile(`^[1-9][0-9]*$`)
	imageName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,254}$`)
	yearPart  = regexp.MustCompile(`^[0-9]{4}`)
)

func normalizeSearchInput(keywordType, q string) (string, error) {
	q = strings.TrimSpace(q)
	switch keywordType {
	case "title":
		if q == "" || len(q) > 512 {
			return "", errors.New("影片名称为空或过长")
		}
	case "imdb_id":
		if !imdbID.MatchString(q) {
			return "", errors.New("IMDb ID 格式错误")
		}
	case "tmdb_id":
		if !tmdbID.MatchString(q) {
			return "", errors.New("TMDB ID 格式错误")
		}
	default:
		return "", errors.New("不支持的搜索方式")
	}
	return q, nil
}

func (c *Client) Search(ctx context.Context, keywordType, q string) ([]Hit, error) {
	normQ, err := normalizeSearchInput(keywordType, q)
	if err != nil {
		return nil, err
	}
	local, cloud, envMode := c.endpoints()
	if local.root != "" && (local.cookie != "" || envMode) {
		var rows []struct {
			ID          string `json:"source_id"`
			Title       string `json:"title"`
			Type        string `json:"type"`
			Poster      string `json:"poster_link"`
			Date        string `json:"first_air_date"`
			SeasonCount int    `json:"number_of_seasons"`
		}
		fields := map[string]any{"source": keywordType, "source_keyword": normQ, "lan": "zh-CN"}
		if err := local.post(ctx, "/v/api/v1/scrap/search", fields, &rows); err != nil {
			if !errors.Is(err, ErrCookieExpired) && cloud.root != "" && !envMode {
				if cloudHits, cloudErr := cloudSearch(ctx, cloud, keywordType, normQ); cloudErr == nil {
					return cloudHits, nil
				}
			}
			return nil, err
		}
		hits := make([]Hit, 0, len(rows))
		for _, row := range rows {
			mt := strings.ToLower(row.Type)
			if (mt != "movie" && mt != "tv") || row.ID == "" || strings.TrimSpace(row.Title) == "" {
				continue
			}
			hits = append(hits, Hit{
				ID: row.ID, Title: row.Title, MediaType: mt, Year: yearPart.FindString(row.Date),
				Poster: row.Poster, SeasonCount: row.SeasonCount,
			})
		}
		return hits, nil
	}
	if cloud.root != "" && !envMode {
		return cloudSearch(ctx, cloud, keywordType, normQ)
	}
	return nil, errors.New("飞牛搜索服务未配置")
}

func (c *Client) FetchImage(ctx context.Context, link string) ([]byte, error) {
	name := strings.TrimPrefix(strings.TrimSpace(link), "/")
	if !imageName.MatchString(name) || strings.Contains(name, "..") {
		return nil, errors.New("无效的飞牛图片名")
	}
	local, _, envMode := c.endpoints()
	if local.root == "" {
		return nil, errors.New("飞牛影视服务地址未配置")
	}
	if !envMode && local.cookie == "" {
		return nil, errors.New("未配置飞牛 Cookie，无法下载本机图片")
	}

	path := "/v/api/v1/sys/img/" + name
	// Try 500x750 webp first (fast & small), fallback to original when 404 or gateway test omits query.
	q := url.Values{"w": {"500"}, "h": {"750"}, "q": {"90"}}
	data, status, err := local.request(ctx, path, q, nil, 12<<20)
	if err != nil && status == http.StatusNotFound {
		data, status, err = local.request(ctx, path, nil, nil, 12<<20)
	}
	if err != nil {
		if status == http.StatusNotFound {
			return nil, ErrImageNotFound
		}
		return nil, err
	}
	if !httpx.IsValidImageBytes(data) {
		return nil, errors.New("飞牛返回的图片无效")
	}
	return data, nil
}
