package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
)

type fixture struct {
	ctx  context.Context
	db   *db.DB
	lib  *Store
	meta *metadata.Store
	tv   string // TV root folder
	mov  string // Movies root folder
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.Migrated(t)
	f := &fixture{ctx: context.Background(), db: d, lib: NewStore(d), meta: metadata.NewStore(d)}
	f.meta.OnMerge(f.lib.FollowMerge)
	base := t.TempDir()
	f.tv, f.mov = filepath.Join(base, "tv"), filepath.Join(base, "movies")
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryTV, f.tv, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryMovies, f.mov, true); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) item(t *testing.T, kind metadata.Kind, ids ...metadata.ID) metadata.Item {
	t.Helper()
	it, err := f.meta.Resolve(f.ctx, kind, ids, "test")
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func tmdb(v string) metadata.ID { return metadata.ID{Provider: metadata.TMDB, Value: v} }
func tvdb(v string) metadata.ID { return metadata.ID{Provider: metadata.TVDB, Value: v} }

func (f *fixture) series(t *testing.T, name string, id metadata.ID, track TrackMode) Title {
	t.Helper()
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{
		Library: metadata.LibraryTV, Item: f.item(t, metadata.Series, id), Source: id,
		Name: name, Year: 2020, Path: filepath.Join(f.tv, name), Track: track,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ti
}

func (f *fixture) episode(t *testing.T, title uuid.UUID, season, number int) Episode {
	t.Helper()
	e := Episode{ID: db.NewID(), TitleID: title, Season: season, Number: number, SourceID: "ep", Tracked: true}
	if _, err := f.db.Bun.NewInsert().Model(&e).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAddTitle(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "The Office", tvdb("73244"), TrackAll)
	if !show.Tracked || !show.TrackNew || show.SortName != "office" || show.Kind != metadata.Series || show.AddedAt.IsZero() {
		t.Errorf("added %+v", show)
	}
	got, err := f.lib.Title(f.ctx, show.ID)
	if err != nil || got.Path != show.Path || got.Source() != tvdb("73244") || got.Year != 2020 {
		t.Errorf("Title() = %+v, %v", got, err)
	}
	if got, err := f.lib.TitleByItem(f.ctx, show.ItemID); err != nil || got.ID != show.ID {
		t.Errorf("TitleByItem = %+v, %v", got, err)
	}
	if got, err := f.lib.TitleByPath(f.ctx, show.Path+"/"); err != nil || got.ID != show.ID {
		t.Errorf("TitleByPath = %+v, %v", got, err)
	}
	if _, err := f.lib.Title(f.ctx, db.NewID()); !errors.Is(err, ErrNoTitle) {
		t.Errorf("Title(unknown) error = %v", err)
	}

	modes := map[TrackMode][2]bool{
		TrackFuture: {true, true}, TrackFirstSeason: {true, false}, TrackNone: {false, false},
	}
	i := 0
	for mode, want := range modes {
		i++
		ti := f.series(t, "Show "+string(mode), tvdb(string(rune('0'+i))), mode)
		if ti.Tracked != want[0] || ti.TrackNew != want[1] {
			t.Errorf("track %s: tracked %v, track new %v; want %v", mode, ti.Tracked, ti.TrackNew, want)
		}
	}

	movie := f.item(t, metadata.Movie, tmdb("603"))
	add := func(n NewTitle) error {
		_, err := f.lib.AddTitle(f.ctx, n)
		return err
	}
	base := NewTitle{Library: metadata.LibraryMovies, Item: movie, Source: tmdb("603"), Name: "The Matrix", Year: 1999, Path: filepath.Join(f.mov, "The Matrix (1999)")}
	if err := add(base); err != nil {
		t.Fatal(err)
	}

	n := base
	n.Library = metadata.LibraryTV
	wantRefused(t, add(n), "is a movie; TV holds series")
	n = base
	n.Path = filepath.Join(f.mov, "Other folder")
	wantRefused(t, add(n), "The Matrix is already in Movies")
	n = base
	n.Item = f.item(t, metadata.Movie, tmdb("604"))
	wantRefused(t, add(n), "is already the folder of The Matrix")
	n.Path = f.mov
	wantRefused(t, add(n), "is a root folder")
	n.Path = "/somewhere/else"
	wantRefused(t, add(n), "outside every root folder")
	n.Path = filepath.Join(f.tv, "A movie in the TV root") // allowed: any root folder
	if err := add(n); err != nil {
		t.Errorf("a title in another library's root folder: %v", err)
	}
	n = base
	n.Ordering = "dvd"
	if err := add(n); err == nil {
		t.Error("a movie with an episode order was accepted")
	}

	list, err := f.lib.Titles(f.ctx, metadata.LibraryTV)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, ti := range list {
		names = append(names, ti.Name)
	}
	if strings.Join(names, "|") != "The Office|Show first_season|Show future|Show none" {
		t.Errorf("Titles(tv) = %v", names)
	}
}

func TestSortName(t *testing.T) {
	cases := map[string]string{
		"The Office":     "office",
		"A Bug's Life":   "bug's life",
		"An Education":   "education",
		"The":            "the",
		"Pokémon":        "pokemon",
		"  Ållo  ":       "allo",
		"Theory":         "theory",
		"進撃の巨人":          "進撃の巨人",
		"ÉCOLE":          "ecole",
		"Another Show":   "another show",
		"The The Office": "the office",
	}
	for in, want := range cases {
		if got := SortName(in); got != want {
			t.Errorf("SortName(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestFilesAndEpisodes(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "Show", tvdb("1"), TrackAll)
	other := f.series(t, "Other", tvdb("2"), TrackAll)
	e1, e2, e3 := f.episode(t, show.ID, 1, 1), f.episode(t, show.ID, 1, 2), f.episode(t, show.ID, 0, 1)
	foreign := f.episode(t, other.ID, 1, 1)

	eps, err := f.lib.Episodes(f.ctx, show.ID)
	if err != nil || len(eps) != 3 || eps[0].ID != e3.ID || eps[1].Code() != "S01E01" {
		t.Fatalf("Episodes = %+v, %v", eps, err)
	}

	mod := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	double, err := f.lib.AddFile(f.ctx, NewFile{
		TitleID: show.ID, Path: filepath.Join(show.Path, "Season 01", "Show - S01E01-E02.mkv"), Size: 1 << 30, ModifiedAt: mod,
		ReleaseName: "Show.S01E01E02.1080p.WEB-DL-GRP", Parsed: map[string]any{"quality": "WEBDL-1080p"},
		Method: ImportAdopted, Episodes: []uuid.UUID{e2.ID, e1.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.lib.AddFile(f.ctx, NewFile{TitleID: show.ID, Path: double.Path, Method: ImportAdopted, ModifiedAt: mod})
	wantRefused(t, err, "already recorded")
	_, err = f.lib.AddFile(f.ctx, NewFile{TitleID: show.ID, Path: "relative.mkv", Method: ImportAdopted, ModifiedAt: mod})
	if err == nil {
		t.Error("a relative file path was accepted")
	}
	// A file can't hold another title's episode.
	_, err = f.lib.AddFile(f.ctx, NewFile{TitleID: show.ID, Path: filepath.Join(show.Path, "x.mkv"), Method: ImportAdopted, ModifiedAt: mod, Episodes: []uuid.UUID{foreign.ID}})
	if err == nil {
		t.Error("a file was linked to another title's episode")
	}
	if _, err := os.Stat(filepath.Join(show.Path, "x.mkv")); err == nil {
		t.Error("AddFile touched the disk")
	}
	// No episode yet: waiting for the user.
	loose, err := f.lib.AddFile(f.ctx, NewFile{TitleID: show.ID, Path: filepath.Join(show.Path, "unknown.mkv"), Method: ImportAdopted, ModifiedAt: mod})
	if err != nil {
		t.Fatal(err)
	}

	files, err := f.lib.Files(f.ctx, show.ID)
	if err != nil || len(files) != 2 {
		t.Fatalf("Files = %+v, %v", files, err)
	}
	got := files[0]
	if got.ID != double.ID || len(got.EpisodeIDs) != 2 || got.EpisodeIDs[0] != e1.ID || got.EpisodeIDs[1] != e2.ID ||
		!got.ModifiedAt.Equal(mod) || got.Size != 1<<30 || !strings.Contains(string(got.Parsed), "WEBDL-1080p") {
		t.Errorf("Files()[0] = %+v", got)
	}
	if files[1].ID != loose.ID || len(files[1].EpisodeIDs) != 0 || string(files[1].Parsed) != "{}" {
		t.Errorf("Files()[1] = %+v", files[1])
	}

	if err := f.lib.SetFileEpisodes(f.ctx, loose.ID, []uuid.UUID{e3.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.lib.SetFileEpisodes(f.ctx, loose.ID, []uuid.UUID{foreign.ID}); err == nil {
		t.Error("SetFileEpisodes linked another title's episode")
	}
	files, _ = f.lib.Files(f.ctx, show.ID)
	if len(files[1].EpisodeIDs) != 1 || files[1].EpisodeIDs[0] != e3.ID {
		t.Errorf("after SetFileEpisodes: %+v", files[1])
	}
	wantRefused(t, f.lib.SetFileEpisodes(f.ctx, db.NewID(), nil), "no longer recorded")

	if err := f.lib.SetEpisodesTracked(f.ctx, show.ID, []uuid.UUID{e1.ID, foreign.ID}, false); err != nil {
		t.Fatal(err)
	}
	eps, _ = f.lib.Episodes(f.ctx, show.ID)
	oeps, _ := f.lib.Episodes(f.ctx, other.ID)
	if eps[1].Tracked || !eps[2].Tracked || !oeps[0].Tracked {
		t.Errorf("SetEpisodesTracked changed the wrong episodes: %+v %+v", eps, oeps)
	}
	if err := f.lib.SetTrackNew(f.ctx, show.ID, false); err != nil {
		t.Fatal(err)
	}
	if ti, err := f.lib.Title(f.ctx, show.ID); err != nil || ti.TrackNew || !ti.Tracked {
		t.Errorf("expected tracked series with new episodes off, got %+v, %v", ti, err)
	}
	if err := f.lib.SetTracked(f.ctx, show.ID, false); err != nil {
		t.Fatal(err)
	}
	if ti, _ := f.lib.Title(f.ctx, show.ID); ti.Tracked {
		t.Error("SetTracked(false) didn't stick")
	}

	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	wantRefused(t, f.lib.RemoveRootFolder(f.ctx, rfs[0].ID), "2 titles are in")

	if err := f.lib.DeleteTitle(f.ctx, show.ID); err != nil {
		t.Fatal(err)
	}
	if eps, _ := f.lib.Episodes(f.ctx, show.ID); len(eps) != 0 {
		t.Errorf("episodes left after DeleteTitle: %v", eps)
	}
	if files, _ := f.lib.Files(f.ctx, show.ID); len(files) != 0 {
		t.Errorf("files left after DeleteTitle: %v", files)
	}
	if !errors.Is(f.lib.DeleteTitle(f.ctx, show.ID), ErrNoTitle) {
		t.Error("deleting a deleted title didn't say so")
	}
}

func TestFollowMerge(t *testing.T) {
	f := newFixture(t)
	// Two items that are one show, each known by one provider ID so far.
	older := f.item(t, metadata.Series, tmdb("1399"))
	newer := f.item(t, metadata.Series, tvdb("121361"))
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryTV, Item: newer, Source: tvdb("121361"), Name: "Game of Thrones", Path: filepath.Join(f.tv, "GoT")})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := f.meta.Resolve(f.ctx, metadata.Series, []metadata.ID{tmdb("1399"), tvdb("121361")}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if merged.ID != older.ID {
		t.Fatalf("merge kept %s; want the older item %s", merged.ID, older.ID)
	}
	if got, _ := f.lib.Title(f.ctx, ti.ID); got.ItemID != older.ID {
		t.Errorf("title still points at %s after the merge; want %s", got.ItemID, older.ID)
	}

	// Both already in the library: the merge stops and nothing changes.
	a := f.item(t, metadata.Series, tmdb("2000"))
	b := f.item(t, metadata.Series, tvdb("3000"))
	for i, it := range []metadata.Item{a, b} {
		src := it.IDs[0]
		if _, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryTV, Item: it, Source: src, Name: []string{"Copy A", "Copy B"}[i], Path: filepath.Join(f.tv, src.Value)}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.meta.Resolve(f.ctx, metadata.Series, []metadata.ID{tmdb("2000"), tvdb("3000")}, "test")
	var ce *metadata.ConflictError
	if !errors.As(err, &ce) || !strings.Contains(ce.Reason, "Copy A (TV) and Copy B (TV) in your library are the same title") {
		t.Fatalf("merging two library titles: error = %v", err)
	}
	if it, err := f.meta.Find(f.ctx, metadata.Series, tvdb("3000")); err != nil || it.ID != b.ID {
		t.Errorf("after the refused merge tvdb:3000 = %+v, %v; want item %s unchanged", it, err, b.ID)
	}
}

func TestTrackSelection(t *testing.T) {
	f := newFixture(t)
	a := f.series(t, "First", tvdb("201"), TrackAll)
	b := f.series(t, "Second", tvdb("202"), TrackAll)
	if !errors.Is(f.lib.TrackSelection(f.ctx, []uuid.UUID{a.ID, db.NewID()}, false), ErrNoTitle) {
		t.Fatal("missing title accepted")
	}
	rows, err := f.lib.Browse(f.ctx, "tv", "", "true", "empty", 0)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if err := f.lib.TrackSelection(f.ctx, []uuid.UUID{a.ID, b.ID}, false); err != nil {
		t.Fatal(err)
	}
	rows, err = f.lib.Browse(f.ctx, "tv", "", "false", "", 0)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	rows, err = f.lib.Browse(f.ctx, "tv", "", "", "missing", 0)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestAgenda(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "Example", tvdb("101"), TrackAll)
	e := f.episode(t, show.ID, 1, 2)
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := f.db.Bun.NewUpdate().Model(&e).Set("aired=?", now).WherePK().Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		view  string
		after time.Duration
		want  int
	}{
		{"upcoming", 0, 1}, {"recent", 0, 0}, {"missing", 0, 0}, {"recent", time.Hour, 1}, {"missing", time.Hour, 1}, {"recent", 8 * 24 * time.Hour, 0},
	} {
		rows, err := f.lib.Agenda(f.ctx, now.Add(c.after), "tv", c.view, 0)
		if err != nil || len(rows) != c.want {
			t.Fatal(c, rows, err)
		}
	}
	if err := f.lib.SetTracked(f.ctx, show.ID, false); err != nil {
		t.Fatal(err)
	}
	rows, err := f.lib.Agenda(f.ctx, now, "", "upcoming", 0)
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

// The calendar shows what is tracked or on disk, movies too, and names the
// series that it can't place.
func TestCalendar(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "Example", tvdb("101"), TrackAll)
	bare := f.series(t, "No dates", tvdb("102"), TrackAll)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	date := func(number, days int, tracked bool) Episode {
		e := Episode{ID: db.NewID(), TitleID: show.ID, Season: 1, Number: number, SourceID: fmt.Sprint(number), Tracked: tracked, Aired: day.AddDate(0, 0, days)}
		if _, err := f.db.Bun.NewInsert().Model(&e).Exec(f.ctx); err != nil {
			t.Fatal(err)
		}
		return e
	}
	date(1, -3, true)
	held := date(2, -2, false)
	date(3, -1, false)
	date(4, 2, true)
	date(5, 40, true)
	f.file(t, show, "e2.mkv", held.ID)
	pending := Episode{ID: db.NewID(), TitleID: bare.ID, Season: 1, Number: 1, Pending: true}
	if _, err := f.db.Bun.NewInsert().Model(&pending).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	got := func(lib string) (out []string) {
		t.Helper()
		rows, err := f.lib.Calendar(f.ctx, day.AddDate(0, 0, -7), day.AddDate(0, 0, 7), lib)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			out = append(out, fmt.Sprint(r.Name, " ", r.Number, " ", r.Present))
		}
		return out
	}
	if rows := got("tv"); !slices.Equal(rows, []string{"Example 1 false", "Example 2 true", "Example 4 false"}) {
		t.Fatal(rows)
	}
	if rows := got("anime"); len(rows) != 0 {
		t.Fatal(rows)
	}
	id := metadata.ID{Provider: metadata.TMDB, Value: "7"}
	film, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryMovies, Item: f.item(t, metadata.Movie, id), Source: id,
		Name: "A film", Year: day.Year(), Path: filepath.Join(f.mov, "A film"), Track: TrackAll})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Bun.ExecContext(f.ctx, `INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES('tmdb','movie','7',?::jsonb,now(),now()+interval '1 day',now()+interval '2 days')`,
		`{"Kind":"movie","FirstAired":"`+day.AddDate(0, 0, 3).Format(time.RFC3339)+`"}`); err != nil {
		t.Fatal(err)
	}
	if rows := got(""); len(rows) != 4 || rows[3] != "A film 0 false" {
		t.Fatal(film.ID, rows)
	}
	undated, err := f.lib.Undated(f.ctx, "")
	if err != nil || len(undated) != 1 || undated[0].Name != "No dates" {
		t.Fatal(undated, err)
	}
}

func TestImportFile(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "Show", tvdb("1"), TrackAll)
	if _, err := f.lib.SyncEpisodes(f.ctx, show, seasons(ep(1, 1, "a", now), ep(1, 2, "b", now)), TrackAll, now); err != nil {
		t.Fatal(err)
	}
	eps, err := f.lib.Episodes(f.ctx, show.ID)
	if err != nil {
		t.Fatal(err)
	}
	old, other := f.file(t, show, "old.mkv", eps[0].ID), f.file(t, show, "other.mkv", eps[1].ID)
	paths := func(want ...string) {
		t.Helper()
		fs, err := f.lib.Files(f.ctx, show.ID)
		var got []string
		for _, x := range fs {
			got = append(got, filepath.Base(x.Path))
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%q, want %q (%v)", got, want, err)
		}
	}
	n := NewFile{TitleID: show.ID, Path: filepath.Join(show.Path, "new.mkv"), Method: ImportMove, ModifiedAt: now, Episodes: []uuid.UUID{eps[0].ID}}
	// All of it or nothing.
	broken := errors.New("broken")
	if _, err := f.lib.ImportFile(f.ctx, n, []uuid.UUID{old.ID}, func(context.Context, bun.Tx) error { return broken }); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	paths("old.mkv", "other.mkv")
	got, err := f.lib.ImportFile(f.ctx, n, []uuid.UUID{old.ID}, func(context.Context, bun.Tx) error { return nil })
	if err != nil || !slices.Equal(got.EpisodeIDs, n.Episodes) {
		t.Fatal(got, err)
	}
	paths("new.mkv", "other.mkv")
	// Another title's file is never dropped.
	movie := f.series(t, "Another", tvdb("2"), TrackAll)
	n.TitleID, n.Path, n.Episodes = movie.ID, filepath.Join(movie.Path, "x.mkv"), nil
	if _, err := f.lib.ImportFile(f.ctx, n, []uuid.UUID{other.ID}, func(context.Context, bun.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	paths("new.mkv", "other.mkv")
}

func TestTitleSortUsesPrimaryReleaseAndLastAired(t *testing.T) {
	f := newFixture(t)
	a := f.series(t, "Alpha", tvdb("101"), TrackAll)
	b := f.series(t, "Bravo", tvdb("102"), TrackAll)
	c := f.series(t, "Charlie", tvdb("103"), TrackAll)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.Bun.ExecContext(f.ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE titles SET year=NULL WHERE id=?", c.ID)
	exec(`INSERT INTO metadata_cache(provider,resource,key,payload,fetched_at,refresh_after,expires_at)
 VALUES ('tvdb','series','101','{"Source":"tvdb","Kind":"series","SourceID":"101","FirstAired":"2020-02-02T00:00:00Z"}',now(),now()+interval '1 day',now()+interval '2 days'),
 ('tvdb','series','102','{"Source":"tvdb","Kind":"series","SourceID":"102","FirstAired":"2020-09-11T00:00:00Z"}',now(),now()+interval '1 day',now()+interval '2 days')`)
	for _, id := range []uuid.UUID{a.ID, b.ID, c.ID} {
		f.episode(t, id, 1, 1)
	}
	exec("UPDATE episodes SET aired='2021-03-01' WHERE title_id=?", a.ID)
	exec("UPDATE episodes SET aired='2022-05-01' WHERE title_id=?", b.ID)
	exec("UPDATE episodes SET aired=now()+interval '1 day' WHERE title_id=?", c.ID)
	for sort, want := range map[string]string{"name": "ABC", "name-desc": "CBA", "release": "BAC", "release-asc": "ABC", "episode": "BAC", "episode-asc": "ABC"} {
		rows, err := f.lib.BrowseSorted(f.ctx, "tv", "", "", "", 0, sort)
		if err != nil {
			t.Fatal(err)
		}
		var got string
		for _, r := range rows {
			got += r.Name[:1]
		}
		if got != want {
			t.Errorf("%s got %s want %s", sort, got, want)
		}
	}
	rows, err := f.lib.BrowseSorted(f.ctx, "tv", "", "", "", 1, "release")
	if err != nil || len(rows) != 2 || rows[0].ID != a.ID || rows[0].Total != 3 || rows[0].SortDate != "2020-02-02" {
		t.Fatal(rows, err)
	}
	if _, err := f.lib.BrowseSorted(f.ctx, "tv", "", "", "", 0, "name;"); !errors.Is(err, ErrTitleSort) {
		t.Fatal(err)
	}
}

func TestTitleSortAcrossPages(t *testing.T) {
	f := newFixture(t)
	for i := range 61 {
		ti := f.series(t, fmt.Sprintf("Series %02d", i), tvdb(fmt.Sprint(900+i)), TrackAll)
		if i == 60 {
			if _, err := f.db.Bun.ExecContext(f.ctx, "UPDATE titles SET year=2025 WHERE id=?", ti.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, offset := range []int{0, 60} {
		rows, err := f.lib.BrowseSorted(f.ctx, "tv", "Series", "true", "empty", offset, "release")
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != min(60, 61-offset) || rows[0].Total != 61 {
			t.Fatalf("page %d: %d results", offset, len(rows))
		}
		for i, r := range rows {
			want := fmt.Sprintf("Series %02d", (offset+i+60)%61)
			if r.Name != want {
				t.Fatalf("position %d got %s want %s", offset+i, r.Name, want)
			}
		}
	}
}
