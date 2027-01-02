package library

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// touch makes files (and their folders) under base.
func touch(t *testing.T, base string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func result(p metadata.Provider, id, name string, year int, kind metadata.Kind) metadata.SearchResult {
	return metadata.SearchResult{Kind: kind, ID: metadata.ID{Provider: p, Value: id}, Name: name, Year: year}
}

const adoptLists = `<?xml version="1.0" encoding="utf-8"?>
<anime-list>
  <anime anidbid="17617" tvdbid="424536" defaulttvdbseason="a" episodeoffset="" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="" imdbid="">
    <name>Sousou no Frieren</name>
  </anime>
</anime-list>`

func adoptFixture(t *testing.T) (*fixture, *Service, *fakeMeta) {
	t.Helper()
	f := newFixture(t)
	day := func(d int) time.Time { return time.Date(2008, 1, 20, 0, 0, 0, 0, time.UTC).AddDate(0, 0, d) }
	frieren := func(n int) metadata.Episode {
		e := ep(1, n, "fr"+string(rune('a'+n)), now)
		e.Absolute = n
		return e
	}
	meta := &fakeMeta{f: f, t: t,
		titles: map[metadata.ID]metadata.Title{
			tvdb("73244"):  {Name: "The Office (US)", Year: 2005},
			tvdb("81189"):  {Name: "Breaking Bad", Year: 2008},
			tmdb("603"):    {Name: "The Matrix", Year: 1999},
			tvdb("424536"): {Name: "Frieren: Beyond Journey's End", Year: 2023},
		},
		episodes: map[metadata.ID][]metadata.Season{
			tvdb("73244"):  seasons(ep(1, 1, "o1", now), ep(1, 2, "o2", now)),
			tvdb("81189"):  seasons(ep(1, 1, "b1", day(0)), ep(1, 2, "b2", day(7))),
			tvdb("424536"): seasons(frieren(4), frieren(5)),
		},
		search: map[string][]metadata.SearchResult{
			"tvdb:73244":   {result(metadata.TVDB, "73244", "The Office (US)", 2005, metadata.Series)},
			"tmdb:603":     {result(metadata.TMDB, "603", "The Matrix", 1999, metadata.Movie)},
			"tvdb:424536":  {result(metadata.TVDB, "424536", "Frieren: Beyond Journey's End", 2023, metadata.Series)},
			"Breaking Bad": {result(metadata.TVDB, "81189", "Breaking Bad", 2008, metadata.Series), result(metadata.TMDB, "1396", "Breaking Bad", 2008, metadata.Series), result(metadata.TVDB, "999", "Breaking Bad: Original Minisodes", 2009, metadata.Series)},
			"Doctor Who":   {result(metadata.TVDB, "76107", "Doctor Who", 1963, metadata.Series), result(metadata.TVDB, "78804", "Doctor Who", 2005, metadata.Series)},
			"Wrong Year":   {result(metadata.TVDB, "5", "Wrong Year", 2001, metadata.Series)},
		},
	}
	entries, err := animelists.ParseAnimeLists(strings.NewReader(adoptLists))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: meta, Items: f.meta,
		Anime: fakeLists{ix: animelists.NewIndex(entries, nil)}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return f, svc, meta
}

func TestScanRootFolder(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	outside := t.TempDir()
	touch(t, outside, "secret.mkv")
	touch(t, f.tv,
		"The Office (US) (2005) {tvdb-73244}/Season 01/The Office (US) - S01E01 - Pilot.mkv",
		"The Office (US) (2005) {tvdb-73244}/Season 01/The Office (US) - S01E01 - Pilot.nfo",
		"The Office (US) (2005) {tvdb-73244}/Season 01/The Office (US) - S01E02.mkv",
		"The Office (US) (2005) {tvdb-73244}/Season 02/The Office (US) - S02E01.mkv",
		"The Office (US) (2005) {tvdb-73244}/Extras/Bloopers.mkv",
		"The Office (US) (2005) {tvdb-73244}/@eaDir/thumb.mkv",
		"The Office (US) (2005) {tvdb-73244}/random video.mkv",
		"Breaking Bad (2008)/Season 1/Breaking.Bad.S01E01.720p.HDTV-GRP.mkv",
		"Breaking Bad (2008)/Breaking Bad - 2008-01-27 - Air Date.mkv",
		"Doctor Who/Season 1/Doctor Who - S01E01.mkv",
		"Mystery Show/Mystery Show - S01E01.mkv",
		"Wrong Year (1999)/Wrong Year - S01E01.mkv",
		".hidden/x.mkv",
		"loose S01E01.mkv",
		"notes.txt",
	)
	office := filepath.Join(f.tv, "The Office (US) (2005) {tvdb-73244}")
	if err := os.Symlink(filepath.Join(outside, "secret.mkv"), filepath.Join(office, "escape.mkv")); err != nil {
		t.Fatal(err)
	}
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)

	res, err := svc.ScanRootFolder(f.ctx, rfs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Adopted) != 2 || len(res.Unmatched) != 3 || res.LooseFiles != 1 || res.Existing != 0 {
		t.Fatalf("scan = %d adopted, %d unmatched, %d loose, %d existing; want 2, 3, 1, 0\n%+v", len(res.Adopted), len(res.Unmatched), res.LooseFiles, res.Existing, res)
	}
	by := map[string]AdoptResult{}
	for _, r := range append(res.Adopted, res.Unmatched...) {
		by[filepath.Base(r.Path)] = r
	}

	o := by["The Office (US) (2005) {tvdb-73244}"]
	if o.MatchedBy != "tvdb-73244 tag" || o.Files != 3 || o.Pending != 1 || o.Unmatched != 1 {
		t.Errorf("The Office = %+v", o)
	}
	if !strings.Contains(strings.Join(o.Notes, "\n"), "escape.mkv skipped") {
		t.Errorf("symlink out of the root folders not reported: %v", o.Notes)
	}
	if got := f.state(t, o.Title.ID); got != "S01E01 o1 tracked\nS01E02 o2 tracked\nS02E01  pending" {
		t.Errorf("Office episodes:\n%s", got)
	}
	files, _ := f.lib.Files(f.ctx, o.Title.ID)
	if len(files) != 3 || files[0].ImportMethod != ImportAdopted || len(files[0].EpisodeIDs) != 1 ||
		!strings.Contains(string(files[0].Parsed), `"season": 1`) || files[0].ReleaseName != "The Office (US) - S01E01 - Pilot" {
		t.Errorf("Office files = %+v", files)
	}

	b := by["Breaking Bad (2008)"]
	if b.MatchedBy != "title and year" || b.Files != 2 || b.Title.Source() != tvdb("81189") {
		t.Errorf("Breaking Bad = %+v", b)
	}
	bfiles, _ := f.lib.Files(f.ctx, b.Title.ID)
	beps, _ := f.lib.Episodes(f.ctx, b.Title.ID)
	for _, fl := range bfiles {
		if strings.Contains(fl.Path, "2008-01-27") && (len(fl.EpisodeIDs) != 1 || fl.EpisodeIDs[0] != beps[1].ID) {
			t.Errorf("air-date file placed on %v; want %s", fl.EpisodeIDs, beps[1].Code())
		}
	}

	reasons := map[string]string{
		"Doctor Who":        "2 titles are named \"Doctor Who\"",
		"Mystery Show":      "no series named \"Mystery Show\" found",
		"Wrong Year (1999)": "\"Wrong Year\" matches, but not from 1999",
	}
	for name, want := range reasons {
		if r := by[name]; r.Title != nil || !strings.Contains(r.Reason, want) {
			t.Errorf("%s = %+v; want reason %q", name, r, want)
		}
	}

	um, _ := f.lib.UnmatchedIn(f.ctx, metadata.LibraryTV)
	var got []string
	for _, u := range um {
		rel, _ := filepath.Rel(f.tv, u.Path)
		got = append(got, string(u.Kind)+" "+rel)
		if rel == "Doctor Who" && len(u.Candidates) != 2 {
			t.Errorf("Doctor Who candidates = %+v", u.Candidates)
		}
		if strings.HasSuffix(rel, "random video.mkv") && (u.TitleID != o.Title.ID || u.Size == nil) {
			t.Errorf("random video entry = %+v", u)
		}
	}
	sort.Strings(got)
	want := "file The Office (US) (2005) {tvdb-73244}/random video.mkv|file loose S01E01.mkv|folder Doctor Who|folder Mystery Show|folder Wrong Year (1999)"
	if strings.Join(got, "|") != want {
		t.Errorf("unmatched:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.ReplaceAll(want, "|", "\n"))
	}

	// A second scan adds nothing and keeps one entry per path.
	res, err = svc.ScanRootFolder(f.ctx, rfs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Existing != 2 || len(res.Adopted) != 0 || len(res.Unmatched) != 3 {
		t.Errorf("second scan = %+v", res)
	}
	if n, _ := f.lib.UnmatchedCount(f.ctx); n != 5 {
		t.Errorf("unmatched count after rescan = %d; want 5", n)
	}

	// Fixing the folder name and adopting it clears its entry.
	fixed := filepath.Join(f.tv, "Doctor Who (2005)")
	if err := os.Rename(filepath.Join(f.tv, "Doctor Who"), fixed); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AdoptFolder(f.ctx, fixed, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.lib.DismissUnmatched(f.ctx, um[0].ID); err != nil {
		t.Fatal(err)
	}
	wantRefused(t, f.lib.DismissUnmatched(f.ctx, um[0].ID), "already gone")

	// Adopting is confined to the root folders.
	_, err = svc.AdoptFolder(f.ctx, outside, "")
	wantRefused(t, err, "outside every root folder")
}

func TestAdoptMoviesAndAnime(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	touch(t, f.mov,
		"The Matrix (1999) {tmdb-603}/The Matrix (1999) [Bluray-1080p].mkv",
		"The Matrix (1999) {tmdb-603}/Trailers/Trailer.mkv",
		"The Matrix (1999) {tmdb-603}/The Matrix (1999)-trailer.mkv",
	)
	r, err := svc.AdoptFolder(f.ctx, filepath.Join(f.mov, "The Matrix (1999) {tmdb-603}"), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Title == nil || r.Title.Kind != metadata.Movie || r.Files != 1 || r.Skipped != 2 {
		t.Fatalf("movie adopt = %+v", r)
	}
	again, err := svc.AdoptFolder(f.ctx, r.Title.Path, "")
	if err != nil || !again.Existing {
		t.Errorf("adopting again = %+v, %v", again, err)
	}

	anime, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, filepath.Join(filepath.Dir(f.tv), "anime"), true)
	if err != nil {
		t.Fatal(err)
	}
	touch(t, anime.Path,
		"Frieren [anidb-17617]/[SubsPlease] Sousou no Frieren - 05 (1080p) [ABCD1234].mkv",
		"Frieren [anidb-17617]/[SubsPlease] Sousou no Frieren - 30 (1080p) [EEEE0000].mkv",
	)
	r, err = svc.AdoptFolder(f.ctx, filepath.Join(anime.Path, "Frieren [anidb-17617]"), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Title == nil || r.MatchedBy != "tvdb-424536 tag" || r.Files != 1 || r.Unmatched != 1 {
		t.Fatalf("anime adopt = %+v", r)
	}
	um, _ := f.lib.UnmatchedIn(f.ctx, metadata.LibraryAnime)
	if len(um) != 1 || !strings.Contains(um[0].Reason, "absolute episode 30 isn't listed at TVDB yet") {
		t.Errorf("anime unmatched = %+v", um)
	}

	// An anime folder put in the TV root folder (as Migrate does) can be
	// adopted into Anime.
	touch(t, f.tv, "Frieren Again [anidb-17617]/x - 05.mkv")
	_, err = svc.AdoptFolder(f.ctx, filepath.Join(f.tv, "Frieren Again [anidb-17617]"), metadata.LibraryAnime)
	um, _ = f.lib.UnmatchedIn(f.ctx, metadata.LibraryAnime)
	if err != nil || len(um) != 2 || !strings.Contains(um[0].Reason+um[1].Reason, "is already in Anime") {
		t.Errorf("second folder for the same anime: %v, %+v", err, um)
	}
}

func TestRescanTitle(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	dir := filepath.Join(f.tv, "The Office (US) (2005) {tvdb-73244}")
	touch(t, dir, "Season 01/The Office (US) - S01E01.mkv", "Season 01/The Office (US) - S01E02.mkv", "unknown.mkv")
	r, err := svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || r.Files != 2 || r.Unmatched != 1 {
		t.Fatalf("adopt = %+v, %v", r, err)
	}
	id := r.Title.ID

	// Nothing changed: nothing to report.
	res, err := svc.RescanTitle(f.ctx, id)
	if err != nil || res.Files+res.Missing+res.Changed+res.Returned+res.Unmatched != 0 {
		t.Fatalf("idle rescan = %+v, %v", res, err)
	}

	// E01 goes, E02 changes, a new episode file arrives, the unknown file
	// is renamed to something readable.
	if err := os.Remove(filepath.Join(dir, "Season 01/The Office (US) - S01E01.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Season 01/The Office (US) - S01E02.mkv"), []byte("a bigger file now"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "unknown.mkv"), filepath.Join(dir, "The Office (US) - S01E01 - Proper.mkv")); err != nil {
		t.Fatal(err)
	}
	res, err = svc.RescanTitle(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if res.Missing != 1 || res.Changed != 1 || res.Files != 1 || res.Unmatched != 0 {
		t.Errorf("rescan = %+v; want 1 missing, 1 changed, 1 new", res)
	}
	if um, _ := f.lib.UnmatchedIn(f.ctx, metadata.LibraryTV); len(um) != 0 {
		t.Errorf("the renamed file's unmatched entry is still there: %+v", um)
	}
	files, _ := f.lib.Files(f.ctx, id)
	state := map[string]string{}
	for _, fl := range files {
		s := "present"
		if !fl.MissingSince.IsZero() {
			s = "missing"
		}
		if fl.ProbeNeeded {
			s += " probe"
		}
		state[filepath.Base(fl.Path)] = s
	}
	want := map[string]string{
		"The Office (US) - S01E01.mkv":          "missing probe",
		"The Office (US) - S01E02.mkv":          "present probe",
		"The Office (US) - S01E01 - Proper.mkv": "present probe",
	}
	for k, v := range want {
		if state[k] != v {
			t.Errorf("%s = %q; want %q", k, state[k], v)
		}
	}

	// The file comes back; the whole folder then goes away (an unmounted
	// volume): everything is missing, nothing is deleted.
	touch(t, dir, "Season 01/The Office (US) - S01E01.mkv")
	if res, _ = svc.RescanTitle(f.ctx, id); res.Returned != 1 {
		t.Errorf("returned = %+v", res)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	res, err = svc.RescanTitle(f.ctx, id)
	if err != nil || res.Missing != 3 || len(res.Notes) == 0 {
		t.Errorf("rescan of a gone folder = %+v, %v", res, err)
	}
	if files, _ := f.lib.Files(f.ctx, id); len(files) != 3 {
		t.Errorf("records deleted: %d files left", len(files))
	}

	all, err := svc.RescanLibrary(f.ctx, metadata.LibraryTV)
	if err != nil || len(all) != 1 {
		t.Errorf("RescanLibrary = %+v, %v", all, err)
	}
}

func TestUnmatchedReview(t *testing.T) {
	f, s, _ := adoptFixture(t)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.tv, "Unknown")
	touch(t, f.tv, "Unknown/file.mkv")
	u := Unmatched{Kind: UnmatchedFolder, Path: path, Library: metadata.LibraryTV, RootFolderID: roots[0].ID, Reason: "uncertain"}
	if err := putUnmatched(f.ctx, f.db.Bun, &u); err != nil {
		t.Fatal(err)
	}
	rows, total, err := f.lib.ReviewPage(f.ctx, metadata.LibraryTV, "unknown", 0)
	if err != nil || total != 1 || len(rows) != 1 || len(rows[0].Parsed) != 0 {
		t.Fatal(total, rows, err)
	}
	row := rows[0]
	if err := s.ReviewUnmatched(f.ctx, row.ID, row.UpdatedAt.Add(-time.Second), true); err == nil {
		t.Fatal("stale dismissal")
	}
	if err := s.ReviewUnmatched(f.ctx, row.ID, row.UpdatedAt, false); err != nil {
		t.Fatal(err)
	}
	if err := s.ReviewUnmatched(f.ctx, row.ID, row.UpdatedAt, true); err != nil {
		t.Fatal(err)
	}
	if n, err := f.lib.UnmatchedCount(f.ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := os.Stat(filepath.Join(path, "file.mkv")); err != nil {
		t.Fatal(err)
	}
}

func TestRetryMissingFolder(t *testing.T) {
	f, s, _ := adoptFixture(t)
	roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	u := Unmatched{Path: filepath.Join(f.tv, "Moved"), Kind: UnmatchedFolder, Library: metadata.LibraryTV, RootFolderID: roots[0].ID, Reason: "not found"}
	if err := putUnmatched(f.ctx, f.db.Bun, &u); err != nil {
		t.Fatal(err)
	}
	rows, err := f.lib.UnmatchedIn(f.ctx, metadata.LibraryTV)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	p := retryPayload{ID: rows[0].ID, Updated: rows[0].UpdatedAt}
	if err := s.retryUnmatched(f.ctx, retryPayload{ID: p.ID, Updated: p.Updated.Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.lib.UnmatchedCount(f.ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := s.retryUnmatched(f.ctx, p); err != nil {
		t.Fatal(err)
	}
	if n, err := f.lib.UnmatchedCount(f.ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestMatchReviewedFolder(t *testing.T) {
	f, svc, _ := adoptFixture(t)
	path := filepath.Join(f.tv, "Unknown Folder")
	touch(t, path, "The Office - S01E01.mkv")
	rf, err := rootFolderFor(f.ctx, f.db.Bun, path)
	if err != nil {
		t.Fatal(err)
	}
	u := Unmatched{Path: path, Kind: UnmatchedFolder, Library: metadata.LibraryTV, RootFolderID: rf.ID, Reason: "ambiguous"}
	if err := putUnmatched(f.ctx, f.db.Bun, &u); err != nil {
		t.Fatal(err)
	}
	rows, err := f.lib.UnmatchedIn(f.ctx, metadata.LibraryTV)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	u = rows[0]
	if _, err := svc.MatchReviewedFolder(f.ctx, u.ID, u.UpdatedAt.Add(time.Second), tvdb("73244"), true); err == nil {
		t.Fatal("stale review")
	}
	added, err := svc.MatchReviewedFolder(f.ctx, u.ID, u.UpdatedAt, tvdb("73244"), false)
	if err != nil || added.Title.Path != path || added.Title.Tracked {
		t.Fatal(added, err)
	}
	if n, err := f.lib.UnmatchedCount(f.ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := svc.MatchReviewedFolder(f.ctx, u.ID, u.UpdatedAt, tvdb("81189"), true); err == nil {
		t.Fatal("review reused")
	}
}
