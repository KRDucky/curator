package anilist

import (
	"context"

	"github.com/KRDucky/curator/internal/metadata"
)

// Formats AniList is searched with per kind of title.
var (
	seriesFormats = []metadata.Format{metadata.FormatTV, metadata.FormatTVShort, metadata.FormatOVA, metadata.FormatONA, metadata.FormatSpecial}
	movieFormats  = []metadata.Format{metadata.FormatMovie}
)

// SearchKind searches anime series (TV, short, OVA, ONA, special) or
// anime films by name, for metadata.Service (metadata.AniListClient).
// Adult titles are left out.
func (c *Client) SearchKind(ctx context.Context, kind metadata.Kind, query string) ([]metadata.SearchResult, error) {
	formats := seriesFormats
	if kind == metadata.Movie {
		formats = movieFormats
	}
	return c.Search(ctx, query, SearchOptions{Formats: formats, PerPage: 15})
}
