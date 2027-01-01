package metadata

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
)

// Presentation never resolves identities or updates the user's metadata.
// The seasons are those of episodes, the rest puts primary first.
// Only currently linked IDs of the same kind can contribute cached fields.
type Presentation struct {
	IDs     []ID
	Sources []Title
	Seasons []Season
}

func (s *Store) Presentation(ctx context.Context, itemID uuid.UUID, primary, episodes ID, order string, lib Library) (Presentation, error) {
	it, err := s.Get(ctx, itemID)
	if err != nil {
		return Presentation{}, err
	}
	p := Presentation{IDs: it.IDs}
	priority, _, err := s.LibraryPriority(ctx, lib)
	if err != nil {
		return p, err
	}
	// Keep the selected title source first, even if later removed from defaults.
	rank := func(t Title) int {
		if t.Source == primary.Provider && t.SourceID == primary.Value {
			return -1
		}
		if n := slices.Index(priority, t.Source); n >= 0 {
			return n
		}
		return len(priority)
	}
	var records []struct {
		Provider Provider
		Key      string
		Payload  json.RawMessage
	}
	err = s.db.NewRaw(`SELECT DISTINCT ON (m.provider,m.provider_id) m.provider,c.key,c.payload
 FROM metadata_ids m JOIN metadata_cache c ON c.provider=m.provider AND c.key=m.provider_id
 WHERE m.item_id=? AND c.expires_at>now() AND c.resource=CASE
 WHEN m.provider='anilist' THEN 'media' WHEN m.provider='anidb' THEN 'anime' WHEN m.kind='movie' THEN 'movie'
 WHEN m.provider='tmdb' THEN 'tv' WHEN m.provider='tvdb' THEN 'series' END
 ORDER BY m.provider,m.provider_id,c.fetched_at DESC,c.language`, itemID).Scan(ctx, &records)
	if err != nil {
		return p, err
	}
	for _, r := range records {
		var t Title
		if json.Unmarshal(r.Payload, &t) != nil || t.Kind != it.Kind || t.Source != r.Provider || t.SourceID != r.Key || !consistent(it, t) {
			continue
		}
		id := ID{Provider: r.Provider, Value: r.Key}
		if id == episodes {
			p.Seasons = t.Seasons
		}
		if id == primary {
			t.Seasons = nil
			p.Sources = slices.Insert(p.Sources, 0, t)
		} else {
			t.Seasons = nil
			p.Sources = append(p.Sources, t)
		}
	}
	slices.SortStableFunc(p.Sources, func(a, b Title) int { return rank(a) - rank(b) })
	if it.Kind == Series && it.Has(episodes) && (episodes.Provider == TVDB || episodes.Provider == TMDB) {
		res := resTVDBEpisodes
		if episodes.Provider == TMDB {
			res = resTMDBEpisodes
		}
		var raw []string
		err = s.db.NewRaw("SELECT payload::text FROM metadata_cache WHERE provider=? AND resource=? AND key=? AND expires_at>now() ORDER BY fetched_at DESC,language LIMIT 1", episodes.Provider, res, episodes.Value+"/"+order).Scan(ctx, &raw)
		if err != nil {
			return p, err
		}
		var seasons []Season
		if len(raw) > 0 && json.Unmarshal([]byte(raw[0]), &seasons) == nil && len(seasons) > 0 {
			for i := range seasons {
				for _, base := range p.Seasons {
					if base.Number == seasons[i].Number && len(seasons[i].Artwork) == 0 {
						seasons[i].Artwork = base.Artwork
					}
				}
			}
			p.Seasons = seasons
		}
	}
	return p, nil
}

// CheckLinked fetches only already verified links. Unlike Get this cannot
// introduce new links from a provider's reply or merge metadata items.
func (s *Service) CheckLinked(ctx context.Context, item uuid.UUID, lib Library, primary ID) ([]string, error) {
	it, err := s.store.Get(ctx, item)
	if err != nil {
		return nil, err
	}
	order, notes, err := s.store.LibraryPriority(ctx, lib)
	if err != nil {
		return nil, err
	}
	order = append([]Provider{primary.Provider}, order...)
	seen := map[Provider]bool{}
	for _, provider := range order {
		if seen[provider] || !provider.Supports(lib) {
			continue
		}
		seen[provider] = true
		value, ok := it.Get(provider)
		if provider == primary.Provider && it.Has(primary) {
			value = primary.Value
			ok = true
		}
		if !ok {
			continue
		}
		result, stale, err := s.title(ctx, it.Kind, ID{Provider: provider, Value: value})
		switch {
		case err != nil:
			notes = append(notes, provider.Name()+" unavailable. Check provider keys and connectivity.")
		case !consistent(it, result):
			notes = append(notes, provider.Name()+" reports a conflicting linked ID. Review provider links.")
		case stale != "":
			notes = append(notes, provider.Name()+" is using cached data.")
		}
	}
	return notes, nil
}

func consistent(it Item, t Title) bool {
	for _, id := range t.IDs {
		if _, ok := it.Get(id.Provider); ok && !it.Has(id) {
			return false
		}
	}
	return true
}

// PreviewLinked reads a provider record without adding or merging identities.
func (s *Service) PreviewLinked(ctx context.Context, kind Kind, id ID) (Title, error) {
	t, _, err := s.title(ctx, kind, id)
	return t, err
}
