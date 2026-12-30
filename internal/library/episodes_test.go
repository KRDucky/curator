package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

var now = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func ep(season, number int, src string, aired time.Time) metadata.Episode {
	return metadata.Episode{SourceID: src, Season: season, Number: number, Name: src, Aired: aired}
}

func seasons(eps ...metadata.Episode) []metadata.Season {
	by := map[int]*metadata.Season{}
	var order []int
	for _, e := range eps {
		if by[e.Season] == nil {
			by[e.Season] = &metadata.Season{Number: e.Season}
			order = append(order, e.Season)
		}
		by[e.Season].Episodes = append(by[e.Season].Episodes, e)
	}
	out := make([]metadata.Season, 0, len(order))
	for _, n := range order {
		out = append(out, *by[n])
	}
	return out
}

// state renders a title's episodes as "S01E01 src tracked" lines.
func (f *fixture) state(t *testing.T, title uuid.UUID) string {
	t.Helper()
	eps, err := f.lib.Episodes(f.ctx, title)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range eps {
		l := fmt.Sprintf("%s %s", e.Code(), e.SourceID)
		if e.Tracked {
			l += " tracked"
		}
		if e.Pending {
			l += " pending"
		}
		if e.Note != "" {
			l += " noted"
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func TestSyncEpisodesTracking(t *testing.T) {
	past, future := now.AddDate(0, -1, 0), now.AddDate(0, 1, 0)
	list := seasons(ep(0, 1, "sp1", past), ep(1, 1, "a", past), ep(1, 2, "b", future), ep(2, 1, "c", time.Time{}))
	want := map[TrackMode]string{
		TrackAll:         "S00E01 sp1\nS01E01 a tracked\nS01E02 b tracked\nS02E01 c tracked",
		TrackFuture:      "S00E01 sp1\nS01E01 a\nS01E02 b tracked\nS02E01 c tracked",
		TrackFirstSeason: "S00E01 sp1\nS01E01 a tracked\nS01E02 b tracked\nS02E01 c",
		TrackNone:        "S00E01 sp1\nS01E01 a\nS01E02 b\nS02E01 c",
	}
	f := newFixture(t)
	i := 0
	for mode, w := range want {
		i++
		show := f.series(t, "Show "+string(mode), tvdb(fmt.Sprint(i)), mode)
		res, err := f.lib.SyncEpisodes(f.ctx, show, list, mode, now)
		if err != nil {
			t.Fatal(err)
		}
		if res.Added != 4 {
			t.Errorf("%s: added %d; want 4", mode, res.Added)
		}
		if got := f.state(t, show.ID); got != w {
			t.Errorf("%s:\n%s\nwant\n%s", mode, got, w)
		}
		// Later syncs follow the title's Track new setting for new episodes.
		list2 := append(list, seasons(ep(2, 2, "d", future))...)
		if _, err := f.lib.SyncEpisodes(f.ctx, show, list2, "", now); err != nil {
			t.Fatal(err)
		}
		wantNew := show.Tracked && show.TrackNew
		got := f.state(t, show.ID)
		if strings.HasSuffix(got, "S02E02 d tracked") != wantNew {
			t.Errorf("%s: new episode after first sync: %q; want tracked=%v", mode, got, wantNew)
		}
	}

	movie := Title{Kind: metadata.Movie, Name: "A movie"}
	if _, err := f.lib.SyncEpisodes(f.ctx, movie, list, TrackAll, now); err == nil {
		t.Error("SyncEpisodes on a movie didn't fail")
	}
}

func TestSyncEpisodesKeepsCuratorFields(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "Show", tvdb("1"), TrackAll)
	day := func(d int) time.Time { return now.AddDate(0, 0, d) }
	first := seasons(ep(1, 1, "a", day(-30)), ep(1, 2, "b", day(-23)), ep(1, 3, "c", day(-16)), ep(1, 4, "gone", day(-9)), ep(1, 5, "dropped-with-file", day(-2)))
	if _, err := f.lib.SyncEpisodes(f.ctx, show, first, TrackAll, now); err != nil {
		t.Fatal(err)
	}
	eps, _ := f.lib.Episodes(f.ctx, show.ID)
	id := map[string]uuid.UUID{}
	for _, e := range eps {
		id[e.SourceID] = e.ID
	}
	// The user stops tracking b; files hold a and the episode that will be dropped.
	if err := f.lib.SetEpisodesTracked(f.ctx, show.ID, []uuid.UUID{id["b"]}, false); err != nil {
		t.Fatal(err)
	}
	fileA := f.file(t, show, "a.mkv", id["a"])
	f.file(t, show, "dropped.mkv", id["dropped-with-file"])
	// A file for an episode the provider doesn't list yet.
	pend, err := f.lib.AddPendingEpisode(f.ctx, show.ID, 1, 7, 0)
	if err != nil || !pend.Pending || pend.Tracked {
		t.Fatalf("AddPendingEpisode = %+v, %v", pend, err)
	}
	if again, err := f.lib.AddPendingEpisode(f.ctx, show.ID, 1, 7, 0); err != nil || again.ID != pend.ID {
		t.Errorf("AddPendingEpisode twice = %+v, %v; want the same episode", again, err)
	}
	f.file(t, show, "e07.mkv", pend.ID)

	// The provider swaps a and b, drops two episodes, renames c, and now
	// lists episode 7 and a new episode 6.
	renamed := ep(1, 3, "c", day(-16))
	renamed.Name = "New name"
	second := seasons(ep(1, 2, "a", day(-30)), ep(1, 1, "b", day(-23)), renamed, ep(1, 6, "f", day(5)), ep(1, 7, "g", day(12)))
	res, err := f.lib.SyncEpisodes(f.ctx, show, second, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Updated != 3 || res.Removed != 1 || res.Kept != 1 || res.Filled != 1 {
		t.Errorf("result = %+v; want 1 added (f), 3 updated (a, b, c), 1 removed (gone), 1 kept, 1 filled (g)", res)
	}
	want := "S01E01 b\nS01E02 a tracked\nS01E03 c tracked\nS01E05 dropped-with-file tracked noted\nS01E06 f tracked\nS01E07 g"
	if got := f.state(t, show.ID); got != want {
		t.Errorf("after sync:\n%s\nwant\n%s", got, want)
	}
	// a's file followed a to its new number; the filled episode kept its file.
	files, _ := f.lib.Files(f.ctx, show.ID)
	for _, fl := range files {
		if fl.ID == fileA.ID && (len(fl.EpisodeIDs) != 1 || fl.EpisodeIDs[0] != id["a"]) {
			t.Errorf("a's file holds %v; want episode a", fl.EpisodeIDs)
		}
		if filepath.Base(fl.Path) == "e07.mkv" && (len(fl.EpisodeIDs) != 1 || fl.EpisodeIDs[0] != pend.ID) {
			t.Errorf("the pending episode's file holds %v; want %s", fl.EpisodeIDs, pend.ID)
		}
	}
	eps, _ = f.lib.Episodes(f.ctx, show.ID)
	for _, e := range eps {
		if e.SourceID == "c" && e.Name != "New name" {
			t.Errorf("c's name = %q", e.Name)
		}
		if e.SourceID == "dropped-with-file" && !strings.Contains(e.Note, "TVDB stopped listing this episode on 17 Dec 2026") {
			t.Errorf("kept episode note = %q", e.Note)
		}
	}

	// A synced episode moving into a pending episode's slot takes over its file.
	pend2, _ := f.lib.AddPendingEpisode(f.ctx, show.ID, 1, 8, 0)
	f.file(t, show, "e08.mkv", pend2.ID)
	third := seasons(ep(1, 2, "a", day(-30)), ep(1, 1, "b", day(-23)), renamed, ep(1, 6, "f", day(5)), ep(1, 8, "g", day(12)))
	if _, err := f.lib.SyncEpisodes(f.ctx, show, third, "", now); err != nil {
		t.Fatal(err)
	}
	want = "S01E01 b\nS01E02 a tracked\nS01E03 c tracked\nS01E05 dropped-with-file tracked noted\nS01E06 f tracked\nS01E08 g"
	if got := f.state(t, show.ID); got != want {
		t.Errorf("after moving g onto a pending slot:\n%s\nwant\n%s", got, want)
	}
	files, _ = f.lib.Files(f.ctx, show.ID)
	for _, fl := range files {
		if base := filepath.Base(fl.Path); (base == "e07.mkv" || base == "e08.mkv") && (len(fl.EpisodeIDs) != 1 || fl.EpisodeIDs[0] != pend.ID) {
			t.Errorf("%s holds %v; want g (%s)", base, fl.EpisodeIDs, pend.ID)
		}
	}
}

func TestSyncEpisodesBadProviderData(t *testing.T) {
	f := newFixture(t)
	show := f.series(t, "Show", tvdb("1"), TrackAll)
	list := seasons(ep(1, 1, "a", now), ep(1, 1, "dup-slot", now), ep(1, 2, "a", now), ep(1, 3, "", now), ep(-1, 1, "neg", now))
	if _, err := f.lib.SyncEpisodes(f.ctx, show, list, TrackAll, now); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t, show.ID); got != "S01E01 a tracked" {
		t.Errorf("got %q; want only the first good episode", got)
	}
}

func (f *fixture) file(t *testing.T, ti Title, name string, eps ...uuid.UUID) MediaFile {
	t.Helper()
	fl, err := f.lib.AddFile(f.ctx, NewFile{TitleID: ti.ID, Path: filepath.Join(ti.Path, name), Method: ImportAdopted, ModifiedAt: now, Episodes: eps})
	if err != nil {
		t.Fatal(err)
	}
	return fl
}

// fakeMeta resolves IDs through a real metadata store and serves canned
// titles and episodes.
type fakeMeta struct {
	f        *fixture
	t        *testing.T
	titles   map[metadata.ID]metadata.Title
	episodes map[metadata.ID][]metadata.Season
	epErr    error
	stale    string
	// search answers Search by query ("tvdb:123" or a title).
	search map[string][]metadata.SearchResult
}

func (m *fakeMeta) Search(ctx context.Context, lib metadata.Library, query string, year int) (metadata.SearchOutcome, error) {
	return metadata.SearchOutcome{Results: m.search[query]}, nil
}

func (m *fakeMeta) Get(ctx context.Context, kind metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error) {
	ti, ok := m.titles[id]
	if !ok {
		return metadata.Item{}, metadata.Title{}, errors.New("not found at the provider")
	}
	return m.f.item(m.t, kind, id), ti, nil
}

func (m *fakeMeta) Episodes(ctx context.Context, id metadata.ID, ordering string) ([]metadata.Season, string, error) {
	return m.episodes[id], m.stale, m.epErr
}

func TestServiceAddAndRefresh(t *testing.T) {
	f := newFixture(t)
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	meta := &fakeMeta{f: f, t: t,
		titles: map[metadata.ID]metadata.Title{
			tvdb("1"): {Name: "Show: The Return", Year: 2021},
			tmdb("9"): {Name: "Film", Year: 2020},
		},
		episodes: map[metadata.ID][]metadata.Season{tvdb("1"): seasons(ep(1, 1, "a", now), ep(1, 2, "b", now))},
		stale:    "served a stale copy",
	}
	svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: meta, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	added, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("1"), RootFolder: rfs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if added.Title.Path != filepath.Join(f.tv, "Show The Return (2021) [tvdbid-1]") || added.Episodes.Added != 2 ||
		len(added.Notes) != 1 || added.Notes[0] != "served a stale copy" {
		t.Errorf("Add = %+v", added)
	}

	_, err = svc.Add(f.ctx, AddRequest{Library: metadata.LibraryMovies, ID: tmdb("9")})
	wantRefused(t, err, "pick a root folder")
	film, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryMovies, ID: tmdb("9"), Folder: filepath.Join(f.mov, "Film")})
	if err != nil || film.Title.Kind != metadata.Movie || film.Episodes.Added != 0 {
		t.Errorf("Add movie = %+v, %v", film, err)
	}

	// Episodes failing doesn't lose the title.
	meta.titles[tvdb("2")] = metadata.Title{Name: "Other"}
	meta.epErr = errors.New("TVDB is down")
	other, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("2"), RootFolder: rfs[0].ID})
	if err != nil || len(other.Notes) != 1 || !strings.Contains(other.Notes[0], "TVDB is down") {
		t.Errorf("Add with episodes failing = %+v, %v", other, err)
	}
	meta.epErr = nil

	meta.titles[tvdb("1")] = metadata.Title{Name: "The Show Renamed", Year: 2021}
	meta.episodes[tvdb("1")] = seasons(ep(1, 1, "a", now), ep(1, 2, "b", now), ep(1, 3, "c", now))
	res, _, err := svc.Refresh(f.ctx, added.Title.ID)
	if err != nil || res.Added != 1 {
		t.Errorf("Refresh = %+v, %v", res, err)
	}
	if ti, _ := f.lib.Title(f.ctx, added.Title.ID); ti.Name != "The Show Renamed" || ti.SortName != "show renamed" {
		t.Errorf("after Refresh: %+v", ti)
	}
	if _, _, err := svc.Refresh(f.ctx, uuid.New()); !errors.Is(err, ErrNoTitle) {
		t.Errorf("Refresh(unknown) error = %v", err)
	}
}

func TestTitleFolder(t *testing.T) {
	cases := []struct {
		name string
		year int
		want string
	}{
		{"Show: The Return", 2021, "Show - The Return (2021)"},
		{"AC/DC Live", 0, "AC-DC Live"},
		{`What? "Really" <now>|*`, 2000, "What Really now (2000)"},
		{"..", 0, "Untitled"},
		{"  . . ", 1999, "Untitled (1999)"},
		{"Line\nbreak\x00", 0, "Linebreak"},
		{"進撃の巨人", 2013, "進撃の巨人 (2013)"},
		{"Trailing dots...", 0, "Trailing dots"},
	}
	for _, c := range cases {
		if got := TitleFolder(c.name, c.year); got != c.want {
			t.Errorf("TitleFolder(%q, %d) = %q; want %q", c.name, c.year, got, c.want)
		}
	}
	long := TitleFolder(strings.Repeat("あ", 200), 2020)
	if len(long) > 255 || !strings.HasPrefix(long, "あ") {
		t.Errorf("long name: %d bytes", len(long))
	}
}

// Ian, 2026-12-30: a new title's folder is tagged with its source, unless the
// title has a folder already: there's never a second one.
func TestAddNamesTheFolder(t *testing.T) {
	f := newFixture(t)
	rfs, _ := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	meta := &fakeMeta{f: f, t: t, titles: map[metadata.ID]metadata.Title{}}
	add := func(cfg ServiceConfig, id metadata.ID, name string) string {
		t.Helper()
		meta.titles[id] = metadata.Title{Name: name, Year: 2021}
		cfg.Store, cfg.Metadata = f.lib, meta
		svc, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		got, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: id, RootFolder: rfs[0].ID})
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Base(got.Title.Path)
	}
	mkdir := func(name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(f.tv, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := add(ServiceConfig{}, tvdb("11"), "New"); got != "New (2021) [tvdbid-11]" {
		t.Errorf("a new title is in %q", got)
	}
	mkdir("Here (2021)")
	if got := add(ServiceConfig{}, tvdb("12"), "Here"); got != "Here (2021)" {
		t.Errorf("a second folder %q beside the one that's there", got)
	}
	mkdir("Both (2021)")
	mkdir("Both (2021) [tvdbid-13]")
	if got := add(ServiceConfig{}, tvdb("13"), "Both"); got != "Both (2021) [tvdbid-13]" {
		t.Errorf("the untagged folder %q won over the tagged one", got)
	}
	// The folder that's there belongs to another title of that name.
	mkdir("Twin (2021)")
	add(ServiceConfig{}, tvdb("14"), "Twin")
	if got := add(ServiceConfig{}, tvdb("15"), "Twin"); got != "Twin (2021) [tvdbid-15]" {
		t.Errorf("the other Twin is in %q", got)
	}
	mine := ServiceConfig{FolderFormat: func(context.Context, metadata.Library) (string, error) { return "{Series Title} {tmdb-{TmdbId}}", nil }}
	if got := add(mine, tvdb("16"), "Mine"); got != "Mine" {
		t.Errorf("the library's own format gave %q", got)
	}
	// A folder may be a link to one, also by its plain name.
	mkdir("elsewhere")
	mkdir("elsewhere2")
	for link, to := range map[string]string{"Linked (2021)": "elsewhere", "Tied": "elsewhere2"} {
		if err := os.Symlink(filepath.Join(f.tv, to), filepath.Join(f.tv, link)); err != nil {
			t.Fatal(err)
		}
	}
	if got := add(ServiceConfig{}, tvdb("19"), "Linked"); got != "Linked (2021)" {
		t.Errorf("a second folder %q beside the link", got)
	}
	if got := add(mine, tvdb("20"), "Tied"); got != "Tied" {
		t.Errorf("the linked folder gave %q", got)
	}
	// What's there isn't a folder, or is another title's.
	if err := os.WriteFile(filepath.Join(f.tv, "Plain (2021)"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	broken := ServiceConfig{Store: f.lib, Metadata: meta, FolderFormat: func(context.Context, metadata.Library) (string, error) { return "{Nonsense}", nil }}
	meta.titles[tvdb("21")] = metadata.Title{Name: "Plain", Year: 2021}
	if svc, err := NewService(broken); err != nil {
		t.Fatal(err)
	} else if _, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("21"), RootFolder: rfs[0].ID}); err == nil || !strings.Contains(err.Error(), "isn't a folder") {
		t.Errorf("without a name by the format: %v", err)
	}
	if err := os.WriteFile(filepath.Join(f.tv, "File"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for id, c := range map[string]struct{ name, reason string }{"17": {"File", "isn't a folder"}, "18": {"Mine", "is already the folder of Mine"}} {
		meta.titles[tvdb(id)] = metadata.Title{Name: c.name, Year: 2021}
		svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: meta, FolderFormat: mine.FolderFormat})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb(id), RootFolder: rfs[0].ID}); err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v; want %q", c.name, err, c.reason)
		}
	}
}
