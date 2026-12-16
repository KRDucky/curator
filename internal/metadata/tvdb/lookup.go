package tvdb

import (
	"context"

	"github.com/KRDucky/curator/internal/metadata"
)

// SearchKind searches series or movies by name for metadata.Service
// (metadata.TVDBClient), in Curator's own types. year 0 means any year;
// lang works as for Series.
func (c *Client) SearchKind(ctx context.Context, kind metadata.Kind, query string, year int, lang string) ([]metadata.SearchResult, error) {
	return c.Search(ctx, query, SearchOptions{Kind: kind, Year: year, Language: lang})
}
