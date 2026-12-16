package metadata

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(dbtest.Migrated(t))
}

func tmdb(v string) ID    { return ID{TMDB, v} }
func tvdb(v string) ID    { return ID{TVDB, v} }
func imdb(v string) ID    { return ID{IMDb, v} }
func anilist(v string) ID { return ID{AniList, v} }

func TestResolveCreatesThenReuses(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a, err := s.Resolve(ctx, Series, []ID{tmdb("1399"), tvdb("121361")}, "tmdb")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.IDs) != 2 || a.Kind != Series {
		t.Fatalf("item = %+v", a)
	}
	b, err := s.Resolve(ctx, Series, []ID{tvdb("121361"), imdb("tt0944947")}, "tvdb")
	if err != nil {
		t.Fatal(err)
	}
	if b.ID != a.ID || len(b.IDs) != 3 || !b.Has(imdb("tt0944947")) {
		t.Fatalf("second resolve = %+v, want same item with 3 IDs", b)
	}
	if v, ok := b.Get(TMDB); !ok || v != "1399" {
		t.Fatalf("Get(TMDB) = %q %v", v, ok)
	}
	got, err := s.Find(ctx, Series, imdb("tt0944947"))
	if err != nil || got.ID != a.ID {
		t.Fatalf("Find = %+v, %v", got, err)
	}
}

func TestSeriesAndMovieIDsAreSeparate(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	tv, err := s.Resolve(ctx, Series, []ID{tmdb("550")}, "tmdb")
	if err != nil {
		t.Fatal(err)
	}
	mv, err := s.Resolve(ctx, Movie, []ID{tmdb("550")}, "tmdb")
	if err != nil {
		t.Fatal(err)
	}
	if tv.ID == mv.ID {
		t.Fatal("TMDB tv 550 and movie 550 became one item")
	}
	if _, err := s.Find(ctx, Movie, tmdb("999")); !errors.Is(err, ErrUnknownItem) {
		t.Fatalf("Find unknown = %v", err)
	}
}

func TestMergeFoldsNewerIntoOlderAndRecordsWhy(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	old, _ := s.Resolve(ctx, Series, []ID{tmdb("1")}, "tmdb")
	newer, _ := s.Resolve(ctx, Series, []ID{tvdb("2")}, "tvdb")
	if old.ID == newer.ID {
		t.Fatal("setup: expected two items")
	}
	merged, err := s.Resolve(ctx, Series, []ID{tmdb("1"), tvdb("2")}, "tmdb")
	if err != nil {
		t.Fatal(err)
	}
	if merged.ID != old.ID || len(merged.IDs) != 2 {
		t.Fatalf("merged = %+v, want the older item holding both", merged)
	}
	// The newer ID still resolves, and says why.
	got, err := s.Get(ctx, newer.ID)
	if err != nil || got.ID != old.ID {
		t.Fatalf("Get(old newer id) = %+v, %v", got, err)
	}
	into, reason, err := s.MergeReason(ctx, newer.ID)
	if err != nil || into != old.ID || !strings.Contains(reason, "tvdb:2") {
		t.Fatalf("MergeReason = %v %q %v", into, reason, err)
	}

	// A third item merged later carries earlier merges along.
	third, _ := s.Resolve(ctx, Series, []ID{imdb("tt3")}, "imdb")
	if _, err := s.Resolve(ctx, Series, []ID{imdb("tt3"), tmdb("1")}, "tmdb"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, third.ID); got.ID != old.ID {
		t.Fatalf("third item resolves to %v", got.ID)
	}
}

func TestMergeIntoNewerKeepsChains(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a, _ := s.Resolve(ctx, Movie, []ID{tmdb("10")}, "tmdb")
	b, _ := s.Resolve(ctx, Movie, []ID{imdb("tt10")}, "imdb")
	c, _ := s.Resolve(ctx, Movie, []ID{tvdb("10")}, "tvdb")
	// b+c first: c folds into b. Then a+b: b folds into a, and c's record
	// must follow to a.
	if _, err := s.Resolve(ctx, Movie, []ID{imdb("tt10"), tvdb("10")}, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(ctx, Movie, []ID{tmdb("10"), imdb("tt10")}, "x"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, b.ID); got.ID != a.ID {
		t.Errorf("b resolves to %v, want %v", got.ID, a.ID)
	}
	if got, _ := s.Get(ctx, c.ID); got.ID != a.ID {
		t.Errorf("c resolves to %v, want %v", got.ID, a.ID)
	}
}

func TestConflictingIDsAreRefused(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if _, err := s.Resolve(ctx, Series, []ID{tmdb("1"), tmdb("2")}, "x"); !isConflict(err) {
		t.Fatalf("two TMDB IDs in one call: %v", err)
	}
	a, _ := s.Resolve(ctx, Series, []ID{tmdb("1"), imdb("tt1")}, "tmdb")
	b, _ := s.Resolve(ctx, Series, []ID{tmdb("2"), tvdb("2")}, "tmdb")
	// tvdb:2 says it's b, imdb:tt1 says it's a, and they hold different
	// TMDB IDs: no merge.
	_, err := s.Resolve(ctx, Series, []ID{imdb("tt1"), tvdb("2")}, "anime-lists")
	if !isConflict(err) || !strings.Contains(err.Error(), "two tmdb IDs") {
		t.Fatalf("conflicting merge: %v", err)
	}
	if got, _ := s.Get(ctx, a.ID); len(got.IDs) != 2 {
		t.Errorf("a changed after a refused merge: %+v", got)
	}
	if got, _ := s.Get(ctx, b.ID); got.ID != b.ID || len(got.IDs) != 2 {
		t.Errorf("b changed after a refused merge: %+v", got)
	}
	// Adding a second TMDB ID to an existing item is refused too.
	if _, err := s.Resolve(ctx, Series, []ID{imdb("tt1"), tmdb("3")}, "x"); !isConflict(err) {
		t.Fatalf("second TMDB ID on an item: %v", err)
	}
}

func TestAnimeSeriesHoldSeveralAniListIDs(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	// Frieren-like: one TVDB series, one AniList entry per season.
	a, err := s.Resolve(ctx, Series, []ID{tvdb("424536"), anilist("154587")}, "anime-lists")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Resolve(ctx, Series, []ID{tvdb("424536"), anilist("182255")}, "anime-lists")
	if err != nil || b.ID != a.ID || len(b.IDs) != 3 {
		t.Fatalf("second season: %+v, %v", b, err)
	}
	if _, ok := b.Get(AniList); ok {
		t.Error("Get(AniList) should refuse when there are several")
	}
	// A movie still holds one.
	if _, err := s.Resolve(ctx, Movie, []ID{anilist("1"), anilist("2")}, "x"); !isConflict(err) {
		t.Fatalf("movie with two AniList IDs: %v", err)
	}
}

func TestResolveRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for name, call := range map[string]func() error{
		"no ids":       func() error { _, err := s.Resolve(ctx, Series, nil, "x"); return err },
		"bad kind":     func() error { _, err := s.Resolve(ctx, "show", []ID{tmdb("1")}, "x"); return err },
		"bad provider": func() error { _, err := s.Resolve(ctx, Series, []ID{{"netflix", "1"}}, "x"); return err },
		"empty id":     func() error { _, err := s.Resolve(ctx, Series, []ID{tmdb("")}, "x"); return err },
		"space in id":  func() error { _, err := s.Resolve(ctx, Series, []ID{tmdb("1 2")}, "x"); return err },
		"long id":      func() error { _, err := s.Resolve(ctx, Series, []ID{tmdb(strings.Repeat("9", 65))}, "x"); return err },
		"no source":    func() error { _, err := s.Resolve(ctx, Series, []ID{tmdb("1")}, ""); return err },
	} {
		if call() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestConcurrentResolveMakesOneItem(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	const n = 12
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			// Half come in by TMDB ID, half by TVDB, all with both.
			in := []ID{tmdb("77"), tvdb("88")}
			if i%2 == 1 {
				in = []ID{tvdb("88"), tmdb("77")}
			}
			it, err := s.Resolve(ctx, Series, in, "x")
			ids[i], errs[i] = it.ID.String(), err
		})
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("resolve %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("resolve %d made a different item", i)
		}
	}
}

func TestUnlink(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a, _ := s.Resolve(ctx, Series, []ID{tmdb("5"), tvdb("6")}, "x")
	if err := s.Unlink(ctx, Series, tvdb("6"), ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.ID)
	if len(got.IDs) != 1 || got.Has(tvdb("6")) {
		t.Fatalf("after unlink %+v", got)
	}
	if err := s.Unlink(ctx, Series, tvdb("6"), ""); !errors.Is(err, ErrUnknownItem) {
		t.Fatalf("second unlink: %v", err)
	}
	// Resolve doesn't link it back.
	b, err := s.Resolve(ctx, Series, []ID{tmdb("5"), tvdb("6")}, "x")
	if err != nil || b.ID != a.ID || b.Has(tvdb("6")) || len(b.Notes) != 1 {
		t.Fatalf("resolve after unlink = %+v, %v", b, err)
	}
}

// A merge carries the user's removals over to the item kept.
func TestMergeKeepsRejections(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	older, _ := s.Resolve(ctx, Series, []ID{tvdb("6")}, "x")
	newer, _ := s.Resolve(ctx, Series, []ID{tmdb("5"), {Provider: IMDb, Value: "tt1"}}, "x")
	if err := s.Unlink(ctx, Series, ID{Provider: IMDb, Value: "tt1"}, "franchise ID"); err != nil {
		t.Fatal(err)
	}
	merged, err := s.Resolve(ctx, Series, []ID{tmdb("5"), tvdb("6")}, "x")
	if err != nil || merged.ID != older.ID {
		t.Fatalf("merge = %+v, %v", merged, err)
	}
	if rj, _ := s.Rejections(ctx, older.ID); len(rj) != 1 || rj[0].Reason != "franchise ID" {
		t.Fatalf("rejections after merge = %+v (newer was %s)", rj, newer.ID)
	}
	again, err := s.Resolve(ctx, Series, []ID{tmdb("5"), {Provider: IMDb, Value: "tt1"}}, "x")
	if err != nil || again.Has(ID{Provider: IMDb, Value: "tt1"}) || len(again.Notes) != 1 || !strings.Contains(again.Notes[0], "franchise ID") {
		t.Errorf("resolve after merge = %+v, %v", again, err)
	}
}

func isConflict(err error) bool {
	var ce *ConflictError
	return errors.As(err, &ce)
}

func TestCache(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	k := CacheKey{Provider: "tmdb", Resource: "tv", Key: "1399", Language: "en-US"}

	if _, err := s.CacheGet(ctx, k, now); !errors.Is(err, ErrNotCached) {
		t.Fatalf("empty cache: %v", err)
	}
	if err := s.CachePut(ctx, k, []byte(`{"id":1399}`), `"e1"`, now, 24*time.Hour, 180*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	c, err := s.CacheGet(ctx, k, now.Add(time.Hour))
	if err != nil || strings.ReplaceAll(string(c.Payload), " ", "") != `{"id":1399}` || c.ETag != `"e1"` {
		t.Fatalf("CacheGet = %s %q %v", c.Payload, c.ETag, err)
	}
	if c.Stale(now.Add(time.Hour)) || !c.Stale(now.Add(25*time.Hour)) {
		t.Error("Stale is wrong")
	}
	// Other language is another entry.
	if _, err := s.CacheGet(ctx, CacheKey{"tmdb", "tv", "1399", "ja-JP"}, now); !errors.Is(err, ErrNotCached) {
		t.Fatalf("other language: %v", err)
	}

	// Change feed marks it for refresh.
	n, err := s.CacheExpire(ctx, "tmdb", "tv", []string{"1399", "1"}, now.Add(2*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("CacheExpire = %d, %v", n, err)
	}
	if c, _ := s.CacheGet(ctx, k, now.Add(2*time.Hour)); !c.Stale(now.Add(2 * time.Hour)) {
		t.Error("not stale after CacheExpire")
	}

	// Past expiry it's never served, and the sweep deletes it.
	gone := now.Add(181 * 24 * time.Hour)
	if _, err := s.CacheGet(ctx, k, gone); !errors.Is(err, ErrNotCached) {
		t.Fatalf("expired entry served: %v", err)
	}
	if n, err := s.CacheSweep(ctx, gone); err != nil || n != 1 {
		t.Fatalf("CacheSweep = %d, %v", n, err)
	}

	for name, err := range map[string]error{
		"not json":     s.CachePut(ctx, k, []byte(`{`), "", now, time.Hour, time.Hour),
		"bad times":    s.CachePut(ctx, k, []byte(`{}`), "", now, 2*time.Hour, time.Hour),
		"zero refresh": s.CachePut(ctx, k, []byte(`{}`), "", now, 0, time.Hour),
		"no key":       s.CachePut(ctx, CacheKey{Provider: "tmdb"}, []byte(`{}`), "", now, time.Hour, time.Hour),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
