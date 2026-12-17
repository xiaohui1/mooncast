package fnos

import (
	"context"
	"errors"
	"strings"
)

type Metadata struct {
	Title, OriginalTitle, Year, Overview, Genres, Poster, Backdrop string
	Cast, Director                                                string
	TMDBID, DoubanID                                              int
	Rating                                                        float64
	SeasonCount                                                   int
}

type detailRecord struct {
	Title         string  `json:"title"`
	Name          string  `json:"name"`
	OriginalTitle string  `json:"original_title"`
	OriginalName  string  `json:"original_name"`
	ReleaseDate   string  `json:"release_date"`
	AirDate       string  `json:"first_air_date"`
	Overview      string  `json:"overview"`
	Rating        float64 `json:"vote_average"`
	SeasonCount   int     `json:"number_of_seasons"`
	Poster        string  `json:"poster_link"`
	Backdrop      string  `json:"backdrop_link"`
	PosterPath    string  `json:"poster_path"`
	BackdropPath  string  `json:"backdrop_path"`
	Genres        []struct {
		Name string `json:"name"`
	} `json:"genres"`
	Credits struct {
		Cast []struct {
			Name string `json:"name"`
		} `json:"cast"`
		Crew []struct {
			Name       string `json:"name"`
			Job        string `json:"job"`
			Department string `json:"department"`
		} `json:"crew"`
	} `json:"credits"`
	Images struct {
		Posters []struct {
			FilePath string `json:"file_path"`
		} `json:"posters"`
		Backdrops []struct {
			FilePath string `json:"file_path"`
		} `json:"backdrops"`
	} `json:"images"`
}

func cloudSearch(ctx context.Context, cloud gateway, keywordType, q string) ([]Hit, error) {
	var data struct {
		List []struct {
			ID          string `json:"sourceId"`
			Type        string `json:"type"`
			Name        string `json:"name"`
			PosterPath  string `json:"posterPath"`
			ReleaseDate string `json:"releaseDate"`
			Seasons     int    `json:"numberOfSeasons"`
		} `json:"list"`
	}
	fields := map[string]any{
		"keyword":      q,
		"keywordType":  keywordType,
		"language":     "zh-CN",
		"includeAdult": false,
	}
	if err := cloud.post(ctx, "/search/multi", fields, &data); err != nil {
		return nil, err
	}
	hits := make([]Hit, 0, len(data.List))
	for _, row := range data.List {
		mt := strings.ToLower(strings.TrimSpace(row.Type))
		if (mt != "movie" && mt != "tv") || strings.TrimSpace(row.ID) == "" || strings.TrimSpace(row.Name) == "" {
			continue
		}
		hits = append(hits, Hit{
			ID:          strings.TrimSpace(row.ID),
			Title:       strings.TrimSpace(row.Name),
			Year:        yearPart.FindString(row.ReleaseDate),
			MediaType:   mt,
			Poster:      strings.TrimSpace(row.PosterPath),
			SeasonCount: row.Seasons,
		})
	}
	return hits, nil
}

func (c *Client) Detail(ctx context.Context, mediaType, id string, langs ...string) (*Metadata, error) {
	if (mediaType != "movie" && mediaType != "tv") || strings.TrimSpace(id) == "" || len(id) > 128 {
		return nil, errors.New("无效的飞牛影片类型或标识")
	}
	lang := "zh-CN"
	if len(langs) > 0 && strings.TrimSpace(langs[0]) != "" {
		lang = strings.TrimSpace(langs[0])
	}
	_, detail, _ := c.endpoints()
	var result struct {
		CleanData struct {
			TMDBID   int `json:"tmdbId"`
			DoubanID int `json:"doubanId"`
		} `json:"cleanData"`
		Movie detailRecord `json:"movie"`
		TV    detailRecord `json:"tv"`
	}
	fields := map[string]any{"source": "trim_id", "sourceId": strings.TrimSpace(id), "language": lang}
	if err := detail.post(ctx, "/detail/"+mediaType, fields, &result); err != nil {
		return nil, err
	}
	record := result.Movie
	if mediaType == "tv" {
		record = result.TV
		record.Title = record.Name
		record.OriginalTitle = record.OriginalName
		record.ReleaseDate = record.AirDate
	}
	if strings.TrimSpace(record.Title) == "" {
		return nil, errors.New("飞牛详情中缺少影片标题")
	}
	var genres []string
	for _, genre := range record.Genres {
		if genre.Name != "" {
			genres = append(genres, genre.Name)
		}
	}
	if record.Poster == "" {
		record.Poster = record.PosterPath
	}
	if record.Poster == "" && len(record.Images.Posters) > 0 {
		record.Poster = record.Images.Posters[0].FilePath
	}
	if record.Backdrop == "" {
		record.Backdrop = record.BackdropPath
	}
	if record.Backdrop == "" && len(record.Images.Backdrops) > 0 {
		record.Backdrop = record.Images.Backdrops[0].FilePath
	}

	var castNames []string
	seenCast := map[string]bool{}
	for _, c := range record.Credits.Cast {
		name := strings.TrimSpace(c.Name)
		if name == "" || seenCast[name] {
			continue
		}
		seenCast[name] = true
		castNames = append(castNames, name)
		if len(castNames) >= 6 {
			break
		}
	}
	var dirNames []string
	seenDir := map[string]bool{}
	for _, cr := range record.Credits.Crew {
		name := strings.TrimSpace(cr.Name)
		if name == "" || seenDir[name] {
			continue
		}
		job := strings.ToLower(strings.TrimSpace(cr.Job))
		dept := strings.ToLower(strings.TrimSpace(cr.Department))
		if job == "director" || dept == "directing" || strings.Contains(cr.Job, "导演") {
			seenDir[name] = true
			dirNames = append(dirNames, name)
			if len(dirNames) >= 3 {
				break
			}
		}
	}

	return &Metadata{
		Title:         record.Title,
		OriginalTitle: record.OriginalTitle,
		Year:          yearPart.FindString(record.ReleaseDate),
		Overview:      strings.TrimSpace(record.Overview),
		Genres:        strings.Join(genres, " / "),
		SeasonCount:   record.SeasonCount,
		Poster:        record.Poster,
		Backdrop:      record.Backdrop,
		Cast:          strings.Join(castNames, " / "),
		Director:      strings.Join(dirNames, " / "),
		TMDBID:        result.CleanData.TMDBID,
		DoubanID:      result.CleanData.DoubanID,
		Rating:        record.Rating,
	}, nil
}
