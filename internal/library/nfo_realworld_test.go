package library

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// Sidecars as Jellyfin, Kodi, Sonarr, Radarr and release groups write them.
// None of them contradicts the folder it sits in, so none may stop adoption.
func TestNFORealWorldSidecarsDontBlockAdoption(t *testing.T) {
	const (
		office  = "The Office {tvdb-73244}"
		single  = "Season 01/The Office - S01E01.mkv"
		double  = "Season 01/The Office - S01E01-E02.mkv"
		matrix  = "The Matrix (1999) {tmdb-603}"
		release = "The.Matrix.1999.1080p.BluRay.x264-GRP"
	)
	dayOff := now.UTC().AddDate(0, 0, 1).Format("2006-01-02")
	for _, c := range []struct{ name, folder, video, nfo, body string }{
		{"jellyfin show season -1", office, single, "tvshow.nfo", `<tvshow><title>The Office (US)</title><season>-1</season><episode>-1</episode><tvdbid>73244</tvdbid></tvshow>`},
		{"zero runtime", office, single, "tvshow.nfo", `<tvshow><title>The Office (US)</title><runtime>0</runtime><tvdbid>73244</tvdbid></tvshow>`},
		{"sonarr XML then URL", office, single, "tvshow.nfo", "<tvshow><title>The Office (US)</title><tvdbid>73244</tvdbid></tvshow>\nhttps://www.thetvdb.com/?tab=series&id=73244"},
		{"empty ID", matrix, "The Matrix (1999).mkv", "The Matrix (1999).nfo", `<movie><title>The Matrix</title><tmdbid>603</tmdbid><imdbid></imdbid></movie>`},
		{"zero ID", matrix, "The Matrix (1999).mkv", "The Matrix (1999).nfo", `<movie><title>The Matrix</title><tmdbid>603</tmdbid><tvdbid>0</tvdbid></movie>`},
		{"radarr two URLs", matrix, "The Matrix (1999).mkv", "The Matrix (1999).nfo", "https://www.themoviedb.org/movie/603\nhttps://www.imdb.com/title/tt0133093"},
		{"scene art", matrix, release + ".mkv", release + ".nfo", "\xdb\xdb\xb2\xb1\xb0 GRP presents \xb0\xb1\xb2\xdb\xdb\r\nThe Matrix 1999"},
		{"scene text", matrix, release + ".mkv", release + ".nfo", "GRP presents The Matrix 1999"},
		{"damaged NFO, tagged folder", matrix, "The Matrix (1999).mkv", "movie.nfo", `<movie><title>The Mat`},
		{"damaged episode NFO, numbered file", office, single, "Season 01/The Office - S01E01.nfo", `<episodedetails><season>1`},
		{"air date a day off", office, single, "Season 01/The Office - S01E01.nfo", `<episodedetails><season>1</season><episode>1</episode><aired>` + dayOff + `</aired></episodedetails>`},
		{"jellyfin episodenumberend", office, double, "Season 01/The Office - S01E01-E02.nfo", `<episodedetails><season>1</season><episode>1</episode><episodenumberend>2</episodenumberend></episodedetails>`},
		{"XML header per episode", office, double, "Season 01/The Office - S01E01-E02.nfo", "<?xml version=\"1.0\"?>\n<episodedetails><season>1</season><episode>1</episode></episodedetails>\n<?xml version=\"1.0\"?>\n<episodedetails><season>1</season><episode>2</episode></episodedetails>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIdentifyFixture(t)
			root, lib := f.tv, metadata.LibraryTV
			if c.folder == matrix {
				root, lib = f.mov, metadata.LibraryMovies
			}
			dir := filepath.Join(root, c.folder)
			touch(t, dir, c.video)
			putTestNFO(t, dir, c.nfo, c.body)
			r, err := f.svc.AdoptFolder(f.ctx, dir, "")
			if err != nil || r.Title == nil || r.Files != 1 || r.Unmatched != 0 {
				t.Fatalf("adopt: %+v, %v; unmatched: %+v", r, err, f.unmatched(t, lib))
			}
			if c.video == double {
				if fs, err := f.lib.Files(f.ctx, r.Title.ID); err != nil || len(fs[0].EpisodeIDs) != 2 {
					t.Fatalf("episodes: %+v %v", fs, err)
				}
			}
			// The same sidecar must not turn up as a review later.
			res, err := f.svc.RescanTitle(f.ctx, r.Title.ID)
			if err != nil || res.Unmatched != 0 || len(f.unmatched(t, lib)) != 0 {
				t.Fatalf("rescan: %+v %v", res, err)
			}
		})
	}
}

// A damaged sidecar is only passed over when something else is certain.
func TestNFOUnreadableStillAsks(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.mov, "The Matrix (1999)")
	touch(t, dir, "The Matrix (1999).mkv")
	putTestNFO(t, dir, "movie.nfo", `<movie><title>The Mat`)
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title != nil || !strings.Contains(r.Reason, "movie.nfo") {
		t.Fatalf("untagged folder: %+v %v", r, err)
	}

	dir = filepath.Join(f.tv, "The Office {tvdb-73244}")
	touch(t, dir, "Season 01/picture.mkv")
	putTestNFO(t, dir, "Season 01/picture.nfo", `<episodedetails><season>1`)
	r, err = f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil || r.Files != 0 || r.Unmatched != 1 {
		t.Fatalf("opaque file: %+v %v", r, err)
	}
	if u := f.unmatched(t, metadata.LibraryTV)["picture.mkv"]; !strings.Contains(u.Reason, "picture.nfo") {
		t.Fatalf("reason: %+v", u)
	}
}

// The note says what was passed over.
func TestNFOUnreadableIsNoted(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.mov, "The Matrix (1999) {tmdb-603}")
	touch(t, dir, "The Matrix (1999).mkv")
	putTestNFO(t, dir, "movie.nfo", `<movie><title>The Mat`)
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "movie.nfo") }) {
		t.Fatalf("notes: %+v %v", r, err)
	}
}

// URLs after the XML are evidence like any other.
func TestNFOTrailingURLConflict(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.tv, "The Office {tvdb-73244}")
	touch(t, dir, "Season 01/The Office - S01E01.mkv")
	putTestNFO(t, dir, "tvshow.nfo", "<tvshow><title>The Office (US)</title></tvshow>\nhttps://www.thetvdb.com/?tab=series&id=81189")
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title != nil || !strings.Contains(r.Reason, "81189") {
		t.Fatalf("conflict: %+v %v", r, err)
	}
}

// PostgreSQL is authoritative: a sidecar Curator exported and nobody has
// touched since is only an old copy of it, never evidence against it.
func TestNFOOwnExportNeverNeedsReview(t *testing.T) {
	f := newIdentifyFixture(t)
	dir := filepath.Join(f.anime, "Show Two {tvdb-5000}")
	touch(t, dir, "Season 01/Show Two - S01E01.mkv")
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Title == nil || r.Files != 1 {
		t.Fatalf("adopt: %+v %v", r, err)
	}
	if out, err := f.svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID}); err != nil || out.Written != 3 {
		t.Fatalf("export: %+v %v", out, err)
	}
	// The provider corrects the air date and the absolute numbers.
	a, b := ep(1, 1, "eb", now.Add(48*time.Hour)), ep(1, 2, "ec", now)
	a.Absolute, b.Absolute = 2, 1
	f.meta.episodes[tvdb("5000")] = seasons(a, b)
	if _, _, err := f.svc.Refresh(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.RescanTitle(f.ctx, r.Title.ID)
	if err != nil || res.Unmatched != 0 {
		t.Fatalf("own export needs review: %+v %v", res, err)
	}
	out, err := f.svc.ExportNFO(f.ctx, NFOExportRequest{Title: r.Title.ID, Regenerate: true})
	if err != nil || out.Written != 1 || out.Protected != 0 {
		t.Fatalf("regenerate: %+v %v", out, err)
	}

	// Once someone edits it, it's evidence again.
	putTestNFO(t, dir, "Season 01/Show Two - S01E01.nfo", `<episodedetails><season>1</season><episode>2</episode></episodedetails>`)
	res, err = f.svc.RescanTitle(f.ctx, r.Title.ID)
	if err != nil || res.Unmatched != 1 {
		t.Fatalf("edited export: %+v %v", res, err)
	}
	// Removing it settles the review.
	if err := os.Remove(filepath.Join(dir, "Season 01/Show Two - S01E01.nfo")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil || len(f.unmatched(t, metadata.LibraryAnime)) != 0 {
		t.Fatalf("review remains: %v %v", f.unmatched(t, metadata.LibraryAnime), err)
	}
}

// Media managers write every ID they know. One Curator can't look up says
// nothing against a title another ID has identified; one that leads
// elsewhere still does, and so does a tag the user put in the folder's name.
func TestNFOExtraIDs(t *testing.T) {
	for _, c := range []struct{ name, folder, ids, reason string }{
		{"unknown to the provider and the lists", "Show Two", `<anilistid>999999</anilistid><malid>999999</malid><tvmazeid>5</tvmazeid>`, ""},
		{"another title", "Show Two", `<tmdbid>603</tmdbid>`, "Some Quiz"},
		{"unknown tag on the folder", "Show Two {tmdb-424242}", ``, "424242"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIdentifyFixture(t)
			dir := filepath.Join(f.anime, c.folder)
			touch(t, dir, "Season 01/Show Two - S01E01.mkv")
			putTestNFO(t, dir, "tvshow.nfo", `<tvshow><title>Show Two</title><tvdbid>5000</tvdbid>`+c.ids+`</tvshow>`)
			r, err := f.svc.AdoptFolder(f.ctx, dir, "")
			if err != nil {
				t.Fatal(err)
			}
			if c.reason != "" {
				if r.Title != nil || !strings.Contains(r.Reason, c.reason) {
					t.Fatalf("adopted despite %s: %+v", c.reason, r)
				}
				return
			}
			if r.Title == nil || r.Files != 1 || r.Unmatched != 0 {
				t.Fatalf("not adopted: %+v %+v", r, f.unmatched(t, metadata.LibraryAnime))
			}
			if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "999999") }) {
				t.Fatalf("not noted: %v", r.Notes)
			}
			if res, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil || res.Unmatched != 0 {
				t.Fatalf("rescan: %+v %v", res, err)
			}
		})
	}
}

// Emby keeps one episode's ID for a file of several, and not always the
// first's. It has to be one of the file's episodes.
func TestNFOEpisodeRangeID(t *testing.T) {
	for id, ok := range map[string]bool{"801": true, "802": true, "803": false} {
		t.Run(id, func(t *testing.T) {
			f := newIdentifyFixture(t)
			f.meta.episodes[tvdb("81189")] = seasons(ep(1, 1, "801", now), ep(1, 2, "802", now), ep(1, 3, "803", now))
			dir := filepath.Join(f.tv, "Breaking Bad {tvdb-81189}")
			touch(t, dir, "Season 01/Breaking Bad - S01E01-E02.mkv")
			putTestNFO(t, dir, "Season 01/Breaking Bad - S01E01-E02.nfo",
				`<episodedetails><season>1</season><episode>1</episode><episodenumberend>2</episodenumberend><tvdbid>`+id+`</tvdbid></episodedetails>`)
			r, err := f.svc.AdoptFolder(f.ctx, dir, "")
			if err != nil || r.Title == nil || (r.Files == 1) != ok {
				t.Fatalf("%+v %v %+v", r, err, f.unmatched(t, metadata.LibraryTV))
			}
		})
	}
}
