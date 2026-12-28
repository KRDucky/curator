package library

import (
	"context"
	"path/filepath"

	"github.com/KRDucky/curator/internal/metadata"
)

// TaggedSource returns a title folder's explicit source in the configured
// provider order. The importer must verify identity before using the result.
func (s *Service) TaggedSource(ctx context.Context, lib metadata.Library, folder string) (metadata.ID, bool, error) {
	lookup, err := s.newLookup(ctx, lib)
	if err != nil {
		return metadata.ID{}, false, err
	}
	id, ok := lookup.taggedSource(filepath.Base(folder), PathEvidence(folder, filepath.Dir(folder), folder))
	return id, ok, nil
}
