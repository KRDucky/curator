package search

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func short(q indexer.Query) string {
	s := string(q.Mode)
	for _, id := range q.IDs {
		s += " " + string(id.Provider) + ":" + id.Value
	}
	if q.Text != "" {
		s += " '" + q.Text + "'"
	}
	if q.Season != "" {
		s += " s" + q.Season
	}
	if q.Episode != "" {
		s += " e" + q.Episode
	}
	return s
}

func TestQueries(t *testing.T) {
	full := &indexer.Caps{Search: indexer.Capability{Available: true, Params: []string{"q"}},
		TV:    indexer.Capability{Available: true, Params: []string{"q", "season", "ep", "tvdbid"}},
		Movie: indexer.Capability{Available: true, Params: []string{"q", "imdbid", "tmdbid"}}}
	plain := &indexer.Caps{Search: indexer.Capability{Available: true, Params: []string{"q"}}}
	ep := func(season, number, abs int) library.Episode {
		return library.Episode{Season: season, Number: number, Absolute: abs, Aired: time.Date(2026, 12, number, 20, 0, 0, 0, time.UTC)}
	}
	ids := []metadata.ID{{Provider: metadata.TMDB, Value: "7"}, {Provider: metadata.TVDB, Value: "5"}, {Provider: metadata.IMDb, Value: "tt9"}}
	show := func(lib metadata.Library, eps ...library.Episode) target {
		return target{lib: lib, names: []string{"It's: Show & Tell!", "Other", "Third", "Fourth"}, ids: ids, year: 2020, eps: eps}
	}
	daily := show(metadata.LibraryTV, ep(3, 9, 0))
	daily.daily = true
	for name, x := range map[string]struct {
		t    target
		caps *indexer.Caps
		want [numRounds]string
	}{
		"movie":               {show(metadata.LibraryMovies), full, [numRounds]string{"movie imdb:tt9", "movie 'Its Show and Tell 2020', movie 'Other 2020', movie 'Third 2020'"}},
		"movie, search only":  {show(metadata.LibraryAnimeMovies), plain, [numRounds]string{"", "search 'Its Show and Tell 2020', search 'Other 2020', search 'Third 2020'"}},
		"episode":             {show(metadata.LibraryTV, ep(1, 2, 2)), full, [numRounds]string{"tvsearch tvdb:5 s1 e2", "tvsearch 'Its Show and Tell' s1 e2, tvsearch 'Other' s1 e2"}},
		"episode, plain":      {show(metadata.LibraryTV, ep(1, 2, 2)), plain, [numRounds]string{"", "search 'Its Show and Tell S01E02', search 'Other S01E02'"}},
		"season and an extra": {show(metadata.LibraryTV, ep(2, 1, 0), ep(1, 2, 0), ep(1, 1, 0)), full, [numRounds]string{"tvsearch tvdb:5 s1, tvsearch tvdb:5 s2 e1", "tvsearch 'Its Show and Tell' s1, tvsearch 'Its Show and Tell' s2 e1, tvsearch 'Other' s1, tvsearch 'Other' s2 e1", "tvsearch tvdb:5 s1 e1, tvsearch tvdb:5 s1 e2"}},
		"season, plain":       {show(metadata.LibraryTV, ep(1, 1, 0), ep(1, 2, 0)), plain, [numRounds]string{"", "search 'Its Show and Tell S01', search 'Other S01'", "search 'Its Show and Tell S01E01', search 'Its Show and Tell S01E02'"}},
		"anime episode":       {show(metadata.LibraryAnime, ep(2, 3, 28)), plain, [numRounds]string{"", "search 'Its Show and Tell 28', search 'Other 28', search 'Third 28', search 'Its Show and Tell S02E03'"}},
		"anime season":        {show(metadata.LibraryAnime, ep(1, 1, 1), ep(1, 2, 2)), plain, [numRounds]string{"", "search 'Its Show and Tell', search 'Other', search 'Third', search 'Its Show and Tell S01'", "search 'Its Show and Tell S01E01', search 'Its Show and Tell S01E02'"}},
		"anime, no absolute":  {show(metadata.LibraryAnime, ep(0, 1, 0)), plain, [numRounds]string{"", "search 'Its Show and Tell S00E01'"}},
		"daily":               {daily, full, [numRounds]string{"tvsearch tvdb:5 s3 e9", "tvsearch 'Its Show and Tell' s3 e9, tvsearch 'Other' s3 e9", "", "search 'Its Show and Tell 2026.12.09'"}},
		"caps unread":         {show(metadata.LibraryTV, ep(1, 2, 2)), nil, [numRounds]string{"", "search 'Its Show and Tell S01E02', search 'Other S01E02'"}},
	} {
		ix := indexer.Listed{Indexer: indexer.Indexer{Caps: x.caps}}
		for r := range numRounds {
			var got []string
			for _, q := range x.t.queries(r, ix) {
				got = append(got, short(q))
				if q.Limit != 100 || len(q.Categories) == 0 {
					t.Errorf("%s: %+v", name, q)
				}
			}
			if g := strings.Join(got, ", "); g != x.want[r] {
				t.Errorf("%s, round %d:\n got %s\nwant %s", name, r, g, x.want[r])
			}
		}
	}
	var many []library.Episode
	for i := range 90 {
		many = append(many, ep(1, i+1, 0))
	}
	if n := len(show(metadata.LibraryTV, many...).queries(oneByOne, indexer.Listed{Indexer: indexer.Indexer{Caps: full}})); n != budget {
		t.Errorf("%d requests for 90 episodes, want %d", n, budget)
	}
}

func TestCategories(t *testing.T) {
	for want, got := range map[string][]int{
		"[1 2]":            categories(indexer.Settings{Categories: []int{1, 2}}, metadata.LibraryTV),
		"[5000 5070 2000]": categories(indexer.Settings{}, metadata.LibraryTV, metadata.LibraryAnime, metadata.LibraryMovies, metadata.LibraryAnimeMovies),
	} {
		if fmt.Sprint(got) != want {
			t.Errorf("%v, want %s", got, want)
		}
	}
	if !slices.Equal(categories(indexer.Settings{}, metadata.LibraryMovies), []int{2000}) {
		t.Error("films")
	}
	if got := words("葬送のフリーレン: 第2期 — L’été"); got != "葬送のフリーレン 第2期 Lété" {
		t.Errorf("%q", got)
	}
}
