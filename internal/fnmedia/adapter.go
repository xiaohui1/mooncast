package fnmedia

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mooncast/internal/douban"
	"mooncast/internal/lifecycle"
	"mooncast/internal/pansou"
	"mooncast/internal/quark"
)

// MoonCastAdapter bridges MoonCast's existing pansou/lifecycle/quark/douban services into fnmedia's narrow interfaces.
type MoonCastAdapter struct {
	pansou    *pansou.Facade
	lifecycle *lifecycle.Service
	douban    *douban.Service
}

func NewMoonCastAdapter(ps *pansou.Facade, lc *lifecycle.Service, db *douban.Service) *MoonCastAdapter {
	return &MoonCastAdapter{
		pansou:    ps,
		lifecycle: lc,
		douban:    db,
	}
}

func (a *MoonCastAdapter) SearchQuarkForFnMedia(ctx context.Context, keyword string, limit int) ([]SearchCandidate, error) {
	if a.pansou == nil {
		return nil, errors.New("PanSou 搜索引擎未就绪")
	}
	if limit <= 0 {
		limit = 12
	}
	out, err := a.pansou.SearchQuarkPaged(ctx, keyword, false, true, 0, limit)
	if err != nil || out == nil {
		return nil, err
	}
	res := make([]SearchCandidate, 0, len(out.Items))
	for _, it := range out.Items {
		res = append(res, SearchCandidate{
			URL:          it.URL,
			Password:     it.Password,
			Title:        it.Title,
			Source:       it.Source,
			Datetime:     it.Datetime,
			Tags:         it.Tags,
			Score:        it.Score,
			EpisodeCount: it.EpisodeCount,
			Verified:     it.Verified,
		})
	}
	return res, nil
}

func (a *MoonCastAdapter) InspectShareForFnMedia(ctx context.Context, shareURL, passcode string) (string, []ShareFile, error) {
	if a.lifecycle == nil {
		return "", nil, errors.New("生命周期服务未就绪")
	}
	res, err := a.lifecycle.InspectShare(ctx, shareURL, passcode)
	if err != nil || res == nil {
		return "", nil, err
	}
	files := make([]ShareFile, 0, len(res.Files))
	for _, f := range res.Files {
		files = append(files, ShareFile{
			FID:      f.FID,
			FileName: f.FileName,
			RelPath:  f.RelPath,
			Size:     f.Size,
			IsVideo:  f.IsVideo,
		})
	}
	return res.Title, files, nil
}

// Resolve4K302ForFnMedia transfers the target share file into MoonCast's temp preview pool
// and selects the best Quark TV transcoded stream (4k -> 2k -> super -> high -> normal -> low).
// It intentionally NEVER selects Original raw streams.
func (a *MoonCastAdapter) Resolve4K302ForFnMedia(ctx context.Context, shareURL, passcode, fileID, titleHint, mediaType string) (QualityStream, error) {
	if a.lifecycle == nil {
		return QualityStream{}, errors.New("生命周期服务未就绪")
	}
	var fileIDs []string
	if strings.TrimSpace(fileID) != "" {
		fileIDs = []string{strings.TrimSpace(fileID)}
	}
	resp, err := a.lifecycle.PreparePreview(ctx, lifecycle.PrepareRequest{
		ShareURL:   shareURL,
		SharePwd:   passcode,
		FileIDs:    fileIDs,
		TitleHint:  titleHint,
		MediaType:  mediaType,
		ClientType: "fnmedia",
	})
	if err != nil {
		return QualityStream{}, err
	}
	if resp == nil || resp.Play == nil {
		return QualityStream{}, errors.New("夸克播放信息解析为空")
	}
	var origURL string
	var origHeaders map[string]string
	var webPlayable bool
	var directNoCookie bool
	if resp.Play.Original != nil {
		origURL = strings.TrimSpace(resp.Play.Original.DirectURL)
		origHeaders = resp.Play.Original.DirectHeaders
		if origURL == "" {
			origURL = strings.TrimSpace(resp.Play.Original.URL)
			origHeaders = resp.Play.Original.Headers
		}
		webPlayable = resp.Play.Original.WebPlayable
		directNoCookie = resp.Play.Original.DirectNoCookie
	}

	picked, ok := pickBestTranscode4K(resp.Play.Transcodes)
	if !ok {
		if origURL == "" {
			return QualityStream{}, errors.New("未获取到夸克 TV 4K/超清转码流或原画直连流（请确认已绑定 88VIP 夸克 TV 码）")
		}
		return QualityStream{
			URL:             origURL,
			Resolution:      "original",
			Format:          "mp4",
			ExpiresAt:       time.Now().Add(25 * time.Minute),
			OriginalURL:     origURL,
			OriginalHeaders: origHeaders,
			WebPlayable:     webPlayable,
			DirectNoCookie:  directNoCookie,
		}, nil
	}
	format := "mp4"
	lowURL := strings.ToLower(picked.URL)
	lowFmt := strings.ToLower(picked.Format)
	if strings.Contains(lowURL, ".m3u8") || strings.Contains(lowFmt, "hls") || strings.Contains(lowFmt, "m3u8") {
		format = "hls"
	}
	return QualityStream{
		URL:             picked.URL,
		Resolution:      picked.Resolution,
		Format:          format,
		ExpiresAt:       time.Now().Add(25 * time.Minute),
		OriginalURL:     origURL,
		OriginalHeaders: origHeaders,
		WebPlayable:     webPlayable,
		DirectNoCookie:  directNoCookie,
	}, nil
}

func (a *MoonCastAdapter) ListHotItemsForFnMedia(ctx context.Context) ([]HotMediaItem, error) {
	if a.douban == nil {
		return nil, errors.New("豆瓣服务未就绪")
	}
	tabIDs := []string{"tv_hot", "movie_hot", "tv_animation", "show_hot"}
	seen := make(map[string]struct{})
	out := make([]HotMediaItem, 0, 64)
	for _, tid := range tabIDs {
		res, err := a.douban.Category(ctx, tid, 1)
		if err != nil || res == nil {
			continue
		}
		for _, it := range res.Items {
			key := strings.TrimSpace(it.Title)
			if key == "" {
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			posterURL := strings.TrimSpace(it.PosterURL)
			if !strings.HasPrefix(posterURL, "http") && strings.Contains(posterURL, "/api/v1/douban/poster") {
				if parsed, pErr := url.Parse(posterURL); pErr == nil {
					if rawU := strings.TrimSpace(parsed.Query().Get("u")); rawU != "" {
						posterURL = rawU
					}
				}
			}
			out = append(out, HotMediaItem{
				ID:        it.ID,
				Title:     it.Title,
				PosterURL: posterURL,
				Rating:    it.Rating,
				Remarks:   it.Remarks,
				Year:      it.Year,
				Subtitle:  it.Subtitle,
				MediaType: it.MediaType,
			})
		}
	}
	return out, nil
}

func (a *MoonCastAdapter) ListTabItemsForFnMedia(ctx context.Context, tabID string) ([]HotMediaItem, error) {
	if a.douban == nil {
		return nil, errors.New("豆瓣服务未就绪")
	}
	seen := make(map[string]struct{})
	out := make([]HotMediaItem, 0, 48)
	for page := 1; page <= 2; page++ {
		res, err := a.douban.Category(ctx, tabID, page)
		if err != nil || res == nil || len(res.Items) == 0 {
			break
		}
		for _, it := range res.Items {
			key := strings.TrimSpace(it.Title)
			if key == "" {
				continue
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			posterURL := strings.TrimSpace(it.PosterURL)
			if !strings.HasPrefix(posterURL, "http") && strings.Contains(posterURL, "/api/v1/douban/poster") {
				if parsed, pErr := url.Parse(posterURL); pErr == nil {
					if rawU := strings.TrimSpace(parsed.Query().Get("u")); rawU != "" {
						posterURL = rawU
					}
				}
			}
			out = append(out, HotMediaItem{
				ID:        it.ID,
				Title:     it.Title,
				PosterURL: posterURL,
				Rating:    it.Rating,
				Remarks:   it.Remarks,
				Year:      it.Year,
				Subtitle:  it.Subtitle,
				MediaType: it.MediaType,
			})
		}
	}
	return out, nil
}

func (a *MoonCastAdapter) ServePosterForFnMedia(w http.ResponseWriter, r *http.Request, rawURL string) {
	if a.douban == nil {
		http.NotFound(w, r)
		return
	}
	a.douban.ServePoster(w, r, rawURL)
}

func transcodeRank(res string) int {
	switch strings.ToLower(strings.TrimSpace(res)) {
	case "4k":
		return 60
	case "2k":
		return 50
	case "super":
		return 40
	case "high":
		return 30
	case "normal":
		return 20
	case "low":
		return 10
	default:
		return 1
	}
}

func pickBestTranscode4K(list []quark.TranscodeStream) (quark.TranscodeStream, bool) {
	var best quark.TranscodeStream
	bestRank := -1
	for _, item := range list {
		if strings.TrimSpace(item.URL) == "" {
			continue
		}
		rank := transcodeRank(item.Resolution)
		if rank > bestRank {
			bestRank = rank
			best = item
		}
	}
	return best, bestRank >= 0
}
