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

// SameIdentity checks the stored item, including IDs from before a source
// change. Any conflicting unique provider ID prevents automatic reuse.
func (s *Service) SameIdentity(ctx context.Context, title Title, ids []metadata.ID) (bool, error) {
	matched := false
	known := []metadata.ID{title.Source()}
	if s.items != nil {
		item, err := s.items.Get(ctx, title.ItemID)
		if err != nil {
			return false, err
		}
		known = item.IDs
	}
	for _, id := range ids {
		for _, other := range known {
			if id == other {
				matched = true
				continue
			}
			if id.Provider == other.Provider && id.Provider.OnePerTitle(title.Kind) {
				return false, nil
			}
		}
	}
	return matched, nil
}
