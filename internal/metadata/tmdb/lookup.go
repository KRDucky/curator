package tmdb

import (
	"context"
	"fmt"

	"github.com/KRDucky/curator/internal/metadata"
)

// The methods below give metadata.Service what it needs in Curator's own
// types (metadata.TMDBClient), so package metadata needn't import this one.

// SearchKind searches series or movies by name: the first page, adult
// titles left out. year 0 means any year.
func (c *Client) SearchKind(ctx context.Context, kind metadata.Kind, query string, year int) ([]metadata.SearchResult, error) {
	opt := SearchOptions{Year: year}
	var (
		page SearchPage
		err  error
	)
	switch kind {
	case metadata.Series:
		page, err = c.SearchTV(ctx, query, opt)
	case metadata.Movie:
		page, err = c.SearchMovie(ctx, query, opt)
	default:
		return nil, fmt.Errorf("TMDB search: kind must be series or movie, not %q", kind)
	}
	return page.Results, err
}

// FindIMDb finds the series and movies with an IMDb ID.
func (c *Client) FindIMDb(ctx context.Context, imdbID string) ([]metadata.SearchResult, error) {
	return c.Find(ctx, FromIMDb, imdbID)
}
