package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// pageSize is TMDB's fixed page size for search results.
const pageSize = 20

// SearchOptions narrows a search.
type SearchOptions struct {
	// Year filters by first air year (TV) or primary release year (movies);
	// 0 for any.
	Year int
	// Page is 1-based; 0 means 1.
	Page int
	// IncludeAdult asks for adult titles too. Off by default.
	IncludeAdult bool
}

// SearchPage is one page of search results.
type SearchPage struct {
	Results      []metadata.SearchResult
	Page         int
	TotalPages   int
	TotalResults int
}

// result is a search, find or collection hit for either kind.
type result struct {
	ID               int64   `json:"id"`
	Adult            bool    `json:"adult"`
	Name             string  `json:"name"`  // TV, collection parts
	Title            string  `json:"title"` // movies
	OriginalName     string  `json:"original_name"`
	OriginalTitle    string  `json:"original_title"`
	OriginalLanguage string  `json:"original_language"`
	Overview         string  `json:"overview"`
	FirstAirDate     string  `json:"first_air_date"`
	ReleaseDate      string  `json:"release_date"`
	PosterPath       string  `json:"poster_path"`
	MediaType        string  `json:"media_type"`
	Popularity       float64 `json:"popularity"`
}

type searchAnswer struct {
	Page         int      `json:"page"`
	Results      []result `json:"results"`
	TotalPages   int      `json:"total_pages"`
	TotalResults int      `json:"total_results"`
}

// SearchTV searches series by name.
func (c *Client) SearchTV(ctx context.Context, query string, opt SearchOptions) (SearchPage, error) {
	return c.search(ctx, "search/tv", "first_air_date_year", metadata.Series, query, opt)
}

// SearchMovie searches movies by title.
func (c *Client) SearchMovie(ctx context.Context, query string, opt SearchOptions) (SearchPage, error) {
	return c.search(ctx, "search/movie", "primary_release_year", metadata.Movie, query, opt)
}

func (c *Client) search(ctx context.Context, path, yearParam string, kind metadata.Kind, query string, opt SearchOptions) (SearchPage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchPage{}, errors.New("TMDB search: the search text is empty")
	}
	if len(query) > 500 {
		return SearchPage{}, errors.New("TMDB search: the search text is longer than 500 characters")
	}
	page := max(opt.Page, 1)
	if page > 500 {
		return SearchPage{}, errors.New("TMDB search: TMDB returns at most 500 pages")
	}
	q := c.langQuery()
	q.Set("query", query)
	q.Set("include_adult", strconv.FormatBool(opt.IncludeAdult))
	q.Set("page", strconv.Itoa(page))
	if opt.Year != 0 {
		if opt.Year < 1800 || opt.Year > 3000 {
			return SearchPage{}, fmt.Errorf("TMDB search: year %d is out of range", opt.Year)
		}
		q.Set(yearParam, strconv.Itoa(opt.Year))
	}
	var a searchAnswer
	if err := c.get(ctx, path, q, &a); err != nil {
		return SearchPage{}, err
	}
	out := SearchPage{Page: max(a.Page, page), TotalPages: max(a.TotalPages, 0), TotalResults: max(a.TotalResults, 0)}
	out.Results = c.results(kind, a.Results, (page-1)*pageSize, opt.IncludeAdult)
	return out, nil
}

// results converts hits, skipping ones without an ID and, unless asked
// for, adult titles. Rank starts at rank0.
func (c *Client) results(kind metadata.Kind, list []result, rank0 int, adult bool) []metadata.SearchResult {
	var out []metadata.SearchResult
	for i, r := range list {
		if len(out) == maxResults {
			break
		}
		id := idString(r.ID)
		if id == "" || (r.Adult && !adult) {
			continue
		}
		sr := metadata.SearchResult{
			Kind:             kind,
			ID:               metadata.ID{Provider: metadata.TMDB, Value: id},
			OriginalLanguage: lang(r.OriginalLanguage),
			Overview:         r.Overview,
			Poster:           c.ImageURL(r.PosterPath),
			Adult:            r.Adult,
			Rank:             rank0 + i,
		}
		if kind == metadata.Series {
			sr.Name, sr.OriginalName, sr.Year = r.Name, r.OriginalName, year(date(r.FirstAirDate))
		} else {
			sr.Name, sr.OriginalName, sr.Year = first(r.Title, r.Name), first(r.OriginalTitle, r.OriginalName), year(date(r.ReleaseDate))
		}
		out = append(out, sr)
	}
	return out
}

func first(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// ExternalSource names an ID kind /find can look up.
type ExternalSource string

const (
	FromIMDb ExternalSource = "imdb_id"
	FromTVDB ExternalSource = "tvdb_id"
)

// Find looks a title up by its IMDb ("tt0944947") or TVDB ("121361") ID and
// returns the series and movies it matches, series first.
func (c *Client) Find(ctx context.Context, source ExternalSource, id string) ([]metadata.SearchResult, error) {
	id = strings.TrimSpace(id)
	switch source {
	case FromIMDb:
		if !imdbRe.MatchString(id) {
			return nil, fmt.Errorf("TMDB find: %q isn't an IMDb ID like tt0944947", id)
		}
	case FromTVDB:
		if !idRe.MatchString(id) {
			return nil, fmt.Errorf("TMDB find: %q isn't a TVDB ID (digits only)", id)
		}
	default:
		return nil, fmt.Errorf("TMDB find: unsupported source %q", source)
	}
	q := c.langQuery()
	q.Set("external_source", string(source))
	var a struct {
		Movies []result `json:"movie_results"`
		TV     []result `json:"tv_results"`
	}
	if err := c.get(ctx, "find/"+url.PathEscape(id), q, &a); err != nil {
		return nil, err
	}
	out := c.results(metadata.Series, a.TV, 0, true)
	return append(out, c.results(metadata.Movie, a.Movies, len(out), true)...), nil
}

// CollectionDetails is a TMDB collection with its movies.
type CollectionDetails struct {
	metadata.Collection
	Overview string
	Parts    []metadata.SearchResult // in TMDB's order
	Artwork  []metadata.Artwork
}

// Collection returns a movie collection and its parts.
func (c *Client) Collection(ctx context.Context, id string) (*CollectionDetails, error) {
	if !idRe.MatchString(id) {
		return nil, fmt.Errorf("TMDB collection: %q isn't a TMDB ID", id)
	}
	path := "collection/" + id
	var a struct {
		ID           int64    `json:"id"`
		Name         string   `json:"name"`
		Overview     string   `json:"overview"`
		PosterPath   string   `json:"poster_path"`
		BackdropPath string   `json:"backdrop_path"`
		Parts        []result `json:"parts"`
	}
	if err := c.get(ctx, path, c.langQuery(), &a); err != nil {
		return nil, err
	}
	if idString(a.ID) != id {
		return nil, badResponse("GET", path, "answer is for another collection")
	}
	return &CollectionDetails{
		Collection: metadata.Collection{ID: id, Name: a.Name},
		Overview:   a.Overview,
		Parts:      c.results(metadata.Movie, a.Parts, 0, true),
		Artwork:    c.imageSet(images{}, a.PosterPath, a.BackdropPath),
	}, nil
}

// MaxChangeWindow is the longest span TMDB's change feeds accept.
const MaxChangeWindow = 14 * 24 * time.Hour

// Changes returns the IDs of series (kind metadata.Series) or movies
// changed between start and end (dates, at most 14 days apart), reading
// every page.
func (c *Client) Changes(ctx context.Context, kind metadata.Kind, start, end time.Time) ([]string, error) {
	var path string
	switch kind {
	case metadata.Series:
		path = "tv/changes"
	case metadata.Movie:
		path = "movie/changes"
	default:
		return nil, fmt.Errorf("TMDB changes: unknown kind %q", kind)
	}
	s, e := start.UTC().Truncate(24*time.Hour), end.UTC().Truncate(24*time.Hour)
	if e.Before(s) {
		return nil, errors.New("TMDB changes: end is before start")
	}
	if e.Sub(s) > MaxChangeWindow {
		return nil, errors.New("TMDB changes: TMDB takes at most 14 days at a time")
	}
	var ids []string
	seen := map[string]bool{}
	for page := 1; ; page++ {
		q := url.Values{
			"start_date": {s.Format(time.DateOnly)},
			"end_date":   {e.Format(time.DateOnly)},
			"page":       {strconv.Itoa(page)},
		}
		var a struct {
			Results []struct {
				ID int64 `json:"id"`
			} `json:"results"`
			Page       int `json:"page"`
			TotalPages int `json:"total_pages"`
		}
		if err := c.get(ctx, path, q, &a); err != nil {
			return nil, err
		}
		for _, r := range a.Results {
			if id := idString(r.ID); id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if page >= a.TotalPages || len(a.Results) == 0 {
			return ids, nil
		}
		if page == maxChangePages {
			return nil, badResponse("GET", path, fmt.Sprintf("more than %d pages of changes", maxChangePages))
		}
	}
}
