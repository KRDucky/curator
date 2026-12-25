package library

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// Two anime entries on TVDB series 500: the TV series, and a film that
// sits at S00E02 (default season 0, offset 1). A third film entry names
// two films and is skipped; a fourth maps to a special the series lacks.
const filmLists = `<?xml version="1.0" encoding="utf-8"?>
<anime-list>
  <anime anidbid="100" tvdbid="500" defaulttvdbseason="1" episodeoffset="" tmdbtv="900" tmdbseason="1" tmdboffset="" tmdbid="" imdbid="">
    <name>Series</name>
  </anime>
  <anime anidbid="101" tvdbid="500" defaulttvdbseason="0" episodeoffset="1" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="7001" imdbid="tt7001">
    <name>Series: The Movie</name>
  </anime>
  <anime anidbid="102" tvdbid="500" defaulttvdbseason="0" episodeoffset="2" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="7002,7003" imdbid="">
    <name>Series: Two Films</name>
  </anime>
  <anime anidbid="103" tvdbid="500" defaulttvdbseason="0" episodeoffset="8" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="7009" imdbid="">
    <name>Series: Missing Special</name>
  </anime>
</anime-list>`

type fakeLists struct{ ix *animelists.Index }

func (f fakeLists) Index() (*animelists.Index, string) {
	if f.ix == nil {
		return nil, "the anime lists haven't been downloaded yet"
	}
	return f.ix, ""
}

func filmIndex(t *testing.T) *animelists.Index {
	t.Helper()
	entries, err := animelists.ParseAnimeLists(strings.NewReader(filmLists))
	if err != nil {
		t.Fatal(err)
	}
	return animelists.NewIndex(entries, nil)
}

// filmState renders a title's links as "S00E02 tmdb:7001 anime-lists" lines.
func (f *fixture) filmState(t *testing.T, title uuid.UUID) string {
	t.Helper()
	links, err := f.lib.LinkedFilms(f.ctx, title)
	if err != nil {
		t.Fatal(err)
	}
	eps, _ := f.lib.Episodes(f.ctx, title)
	code := map[uuid.UUID]string{}
	for _, e := range eps {
		code[e.ID] = e.Code()
	}
	var lines []string
	for _, l := range links {
		line := code[l.EpisodeID] + " " + string(l.FilmProvider) + ":" + l.FilmID + " " + string(l.Source)
		if !l.Linked {
			line += " unlinked"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func TestLinkedFilms(t *testing.T) {
	if FilmLibrary(metadata.LibraryAnime) != metadata.LibraryAnimeMovies || FilmLibrary(metadata.LibraryTV) != metadata.LibraryMovies {
		t.Fatal("FilmLibrary picks the wrong library")
	}
	f := newFixture(t)
	anime, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, filepath.Join(filepath.Dir(f.tv), "anime"), true)
	if err != nil {
		t.Fatal(err)
	}
	special := func(n int, film string) metadata.Episode {
		e := ep(0, n, "sp"+string(rune('0'+n)), now)
		if film != "" {
			e.Film = tvdb(film)
		}
		return e
	}
	list := seasons(special(1, "8001"), special(2, ""), special(3, ""), ep(1, 1, "a", now))
	meta := &fakeMeta{f: f, t: t,
		titles:   map[metadata.ID]metadata.Title{tvdb("500"): {Name: "Series", Year: 2010}},
		episodes: map[metadata.ID][]metadata.Season{tvdb("500"): list},
	}
	lists := fakeLists{ix: filmIndex(t)}
	svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: meta, Items: f.meta, Anime: lists, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	added, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryAnime, ID: tvdb("500"), RootFolder: anime.ID})
	if err != nil {
		t.Fatal(err)
	}
	show := added.Title
	if got, want := f.filmState(t, show.ID), "S00E01 tvdb:8001 tvdb\nS00E02 tmdb:7001 anime-lists"; got != want {
		t.Errorf("links after add:\n%s\nwant\n%s", got, want)
	}
	// The films are metadata items now; the lists' TMDB film carries its IMDb ID along.
	if _, err := f.meta.Find(f.ctx, metadata.Movie, tvdb("8001")); err != nil {
		t.Errorf("TVDB film not resolved: %v", err)
	}

	eps, _ := f.lib.Episodes(f.ctx, show.ID)
	byCode := map[string]Episode{}
	for _, e := range eps {
		byCode[e.Code()] = e
	}
	// A linked special can't be tracked on the series; another special can.
	if err := f.lib.SetEpisodesTracked(f.ctx, show.ID, []uuid.UUID{byCode["S00E01"].ID, byCode["S00E03"].ID}, true); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t, show.ID); !strings.Contains(got, "S00E01 sp1\n") || !strings.Contains(got, "S00E03 sp3 tracked") {
		t.Errorf("tracking with links:\n%s", got)
	}

	// Unlink: tracked again (the series is), and the lists don't relink it.
	if err := f.lib.UnlinkFilm(f.ctx, show.ID, byCode["S00E02"].ID); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, f.lib.UnlinkFilm(f.ctx, show.ID, byCode["S00E02"].ID), "isn't a linked film")
	if _, _, err := svc.Refresh(f.ctx, show.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := f.filmState(t, show.ID), "S00E01 tvdb:8001 tvdb\nS00E02 tmdb:7001 manual unlinked"; got != want {
		t.Errorf("links after unlink and refresh:\n%s\nwant\n%s", got, want)
	}
	if got := f.state(t, show.ID); !strings.Contains(got, "S00E02 sp2 tracked") {
		t.Errorf("unlinked special not tracked again:\n%s", got)
	}

	// Link by hand: only specials, and a manual link stands over TVDB's.
	film := f.item(t, metadata.Movie, tmdb("7777"))
	wantRefused(t, f.lib.LinkFilm(f.ctx, show.ID, byCode["S01E01"].ID, film, tmdb("7777")), "only specials")
	wantRefused(t, f.lib.LinkFilm(f.ctx, show.ID, byCode["S00E03"].ID, f.item(t, metadata.Series, tvdb("1")), tvdb("1")), "pick a movie")
	if err := f.lib.LinkFilm(f.ctx, show.ID, byCode["S00E01"].ID, film, tmdb("7777")); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, f.lib.LinkFilm(f.ctx, show.ID, uuid.New(), film, tmdb("7777")), "no longer in the series")

	// TVDB drops its link and now names S00E03 instead.
	meta.episodes[tvdb("500")] = seasons(special(1, ""), special(2, ""), special(3, "8003"), ep(1, 1, "a", now))
	if _, _, err := svc.Refresh(f.ctx, show.ID); err != nil {
		t.Fatal(err)
	}
	want := "S00E01 tmdb:7777 manual\nS00E02 tmdb:7001 manual unlinked\nS00E03 tvdb:8003 tvdb"
	if got := f.filmState(t, show.ID); got != want {
		t.Errorf("links after TVDB changed:\n%s\nwant\n%s", got, want)
	}
	if got := f.state(t, show.ID); !strings.Contains(got, "S00E03 sp3\n") {
		t.Errorf("newly linked special still tracked:\n%s", got)
	}

	// The film's metadata item merges: the link follows it.
	merged, err := f.meta.Resolve(f.ctx, metadata.Movie, []metadata.ID{tvdb("8003"), tmdb("7777")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	links, _ := f.lib.LinkedFilms(f.ctx, show.ID)
	for _, l := range links {
		if l.Linked && l.MovieItemID != merged.ID {
			t.Errorf("link %s still points at %s after the merge into %s", l.Film(), l.MovieItemID, merged.ID)
		}
	}

	// Without the lists, their links stay as they are.
	svc.anime = fakeLists{}
	if _, _, err := svc.Refresh(f.ctx, show.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.filmState(t, show.ID); got != want {
		t.Errorf("links after a refresh without the lists:\n%s\nwant\n%s", got, want)
	}

	// Deleting the series deletes its links, not the films.
	if err := f.lib.DeleteTitle(f.ctx, show.ID); err != nil {
		t.Fatal(err)
	}
	if links, _ := f.lib.LinkedFilms(f.ctx, show.ID); len(links) != 0 {
		t.Errorf("links left after DeleteTitle: %+v", links)
	}
}
