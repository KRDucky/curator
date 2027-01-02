package search

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

// budget is the most requests one search makes to one indexer.
const budget = 20

// target is what a search is for.
type target struct {
	lib   metadata.Library
	names []string // the most common first
	ids   []metadata.ID
	year  int
	eps   []library.Episode // those still to be found; none for a movie
	daily bool              // releases go by date
}

// The rounds of a search. The next one is only asked for what the ones before
// didn't find.
const (
	byID      = iota // whole seasons or single episodes, by provider ID
	byName           // the same, for indexers and releases without IDs
	oneByOne         // episodes that no season's search found
	byDate           // daily shows
	numRounds = iota
)

// queries are what to ask an indexer in a round.
func (t target) queries(round int, ix indexer.Listed) []indexer.Query {
	var caps indexer.Caps
	if ix.Caps != nil {
		caps = *ix.Caps
	}
	var out []indexer.Query
	if t.lib.Kind() == metadata.Movie {
		out = t.movie(round, caps)
	} else {
		out = t.series(round, caps)
	}
	cats := categories(ix.Settings, t.lib)
	for i := range out {
		out[i].Categories, out[i].Limit = cats, pageSize
	}
	return out[:min(len(out), budget)]
}

const pageSize = 100

// categories are those the user set, or Newznab's usual ones.
func categories(s indexer.Settings, libs ...metadata.Library) []int {
	if len(s.Categories) > 0 {
		return s.Categories
	}
	var out []int
	for _, l := range libs {
		usual := []int{2000}
		switch l {
		case metadata.LibraryTV:
			usual = []int{5000}
		case metadata.LibraryAnime:
			usual = []int{5000, 5070} // some don't count a category in its parent
		}
		for _, c := range usual {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

func (t target) movie(round int, caps indexer.Caps) []indexer.Query {
	switch round {
	case byID:
		if id, ok := t.id(caps.Movie, metadata.IMDb, metadata.TMDB); ok {
			return []indexer.Query{{Mode: indexer.ModeMovie, IDs: []metadata.ID{id}}}
		}
	case byName:
		var out []indexer.Query
		for _, n := range t.names[:min(len(t.names), 3)] {
			q := indexer.Query{Mode: indexer.ModeSearch, Text: words(n)}
			if caps.Movie.Has("q") {
				q.Mode = indexer.ModeMovie
			}
			if t.year > 0 {
				q.Text += " " + strconv.Itoa(t.year)
			}
			out = append(out, q)
		}
		return out
	}
	return nil
}

// id is the title's first ID that the indexer can search by.
func (t target) id(c indexer.Capability, order ...metadata.Provider) (metadata.ID, bool) {
	for _, p := range order {
		for _, id := range t.ids {
			if id.Provider == p && c.Has(indexer.IDParam(p)) {
				return id, true
			}
		}
	}
	return metadata.ID{}, false
}

func (t target) series(round int, caps indexer.Caps) []indexer.Query {
	var seasons [][]library.Episode
	eps := slices.Clone(t.eps)
	slices.SortFunc(eps, func(a, b library.Episode) int { return (a.Season-b.Season)*100000 + a.Number - b.Number })
	for _, e := range eps {
		if n := len(seasons); n > 0 && seasons[n-1][0].Season == e.Season {
			seasons[n-1] = append(seasons[n-1], e)
		} else {
			seasons = append(seasons, []library.Episode{e})
		}
	}
	id, hasID := t.id(caps.TV, metadata.TVDB, metadata.TMDB, metadata.TVMaze, metadata.IMDb)
	hasID = hasID && caps.TV.Has("season")
	names := t.names[:min(len(t.names), 2)]
	if t.lib == metadata.LibraryAnime {
		names = t.names[:min(len(t.names), 3)]
	}
	var out []indexer.Query
	ask := func(season []library.Episode, q indexer.Query) {
		q.Mode, q.Season = indexer.ModeTV, strconv.Itoa(season[0].Season)
		if len(season) == 1 && caps.TV.Has("ep") {
			q.Episode = strconv.Itoa(season[0].Number)
		}
		out = append(out, q)
	}
	named := func(name string, season []library.Episode) {
		if caps.TV.Has("q") && caps.TV.Has("season") {
			ask(season, indexer.Query{Text: words(name)})
			return
		}
		code := fmt.Sprintf(" S%02d", season[0].Season)
		if len(season) == 1 {
			code += fmt.Sprintf("E%02d", season[0].Number)
		}
		out = append(out, indexer.Query{Mode: indexer.ModeSearch, Text: words(name) + code})
	}
	switch round {
	case byID:
		for _, s := range seasons {
			if hasID {
				ask(s, indexer.Query{IDs: []metadata.ID{id}})
			}
		}
	case byName:
		if t.lib == metadata.LibraryAnime {
			out = absolute(names, seasons)
		}
		for i, n := range names {
			if t.lib == metadata.LibraryAnime && i > 0 {
				break // fansubs number through, and the rest use the main name
			}
			for _, s := range seasons {
				named(n, s)
			}
		}
	case oneByOne:
		for _, s := range seasons {
			for i := range s {
				if len(s) == 1 {
					continue // asked for already
				}
				if hasID {
					ask(s[i:i+1], indexer.Query{IDs: []metadata.ID{id}})
				} else if len(names) > 0 {
					named(names[0], s[i:i+1])
				}
			}
		}
	case byDate:
		for _, e := range eps {
			if t.daily && !e.Aired.IsZero() && len(names) > 0 {
				out = append(out, indexer.Query{Mode: indexer.ModeSearch, Text: words(names[0]) + e.Aired.UTC().Format(" 2006.01.02")})
			}
		}
	}
	return out
}

// absolute asks as fansubs name their releases, "Name 28". For several
// episodes the name alone lists the batches too.
func absolute(names []string, seasons [][]library.Episode) []indexer.Query {
	var eps []library.Episode
	for _, s := range seasons {
		eps = append(eps, s...)
	}
	var out []indexer.Query
	for _, n := range names {
		text := words(n)
		if len(eps) == 1 {
			if eps[0].Absolute <= 0 {
				continue
			}
			text += fmt.Sprintf(" %02d", eps[0].Absolute)
		}
		out = append(out, indexer.Query{Mode: indexer.ModeSearch, Text: text})
	}
	return out
}

// words is a name as release names and search engines have it.
func words(name string) string {
	name = strings.ReplaceAll(name, "&", " and ")
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case r == '\'' || r == '’' || r == '`':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			return r
		}
		return ' '
	}, name)), " ")
}
