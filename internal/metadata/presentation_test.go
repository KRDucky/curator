package metadata

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPresentationRejectsConflictsAndHonorsSelectedSource(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	it, err := s.Resolve(ctx, Series, []ID{tmdb("12"), tvdb("34")}, "manual")
	if err != nil {
		t.Fatal(err)
	}
	put := func(provider Provider, key, resource string, external ID, age time.Duration) {
		t.Helper()
		b, err := json.Marshal(Title{Name: "Same name", Kind: Series, Source: provider, SourceID: key, IDs: []ID{external}})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.CachePut(ctx, CacheKey{Provider: string(provider), Resource: resource, Key: key}, b, "", time.Now().Add(-age), time.Minute, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	check := func(ids ...string) {
		t.Helper()
		p, err := s.Presentation(ctx, it.ID, tvdb("34"), tvdb("34"), "aired", "tv")
		if err != nil || len(p.Sources) != len(ids) {
			t.Fatalf("%+v %v", p, err)
		}
		for i, id := range ids {
			if p.Sources[i].SourceID != id {
				t.Fatalf("%+v", p.Sources)
			}
		}
	}
	put(TMDB, "12", "tv", tvdb("34"), 0)
	put(TMDB, "56", "tv", tvdb("34"), 0)
	put(TVDB, "34", "series", tmdb("56"), 0)
	check("12")
	put(TVDB, "34", "series", tmdb("12"), 0)
	check("34", "12")
	put(TMDB, "12", "tv", tvdb("34"), 2*time.Hour)
	check("34")
}
