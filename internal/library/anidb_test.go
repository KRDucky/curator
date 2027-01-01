package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

type fakeAniDB struct {
	anime map[string]metadata.Title
	names map[string][]anidbapi.Named
	asked []string
	off   string
}

func (f *fakeAniDB) Unavailable(context.Context) (string, error) { return f.off, nil }

func (f *fakeAniDB) Anime(_ context.Context, id metadata.ID) (metadata.Title, error) {
	if t, ok := f.anime[id.Value]; ok {
		return t, nil
	}
	return metadata.Title{}, metadata.ErrNotCached
}

func (f *fakeAniDB) Want(_ context.Context, ids []metadata.ID, p anidbapi.Priority, refresh bool) error {
	for _, id := range ids {
		f.asked = append(f.asked, fmt.Sprint(id.Value, " ", p, " ", refresh))
	}
	return nil
}

func (f *fakeAniDB) Named(_ context.Context, name string) ([]anidbapi.Named, bool, error) {
	return f.names[MatchKey(name)], true, nil
}

// Solo has no TVDB or TMDB entry. Solo 2 starts season 2 of a TVDB series
// that can't be reached. Cour 2 starts in the middle of one.
func newAniDBFixture(t *testing.T) (*identifyFixture, *fakeAniDB) {
	t.Helper()
	f := newIdentifyFixture(t)
	entries, err := animelists.ParseAnimeLists(strings.NewReader(`<anime-list>
  <anime anidbid="100" tvdbid="5000" defaulttvdbseason="1"><name>Show Two</name></anime>
  <anime anidbid="200" tvdbid="5000" defaulttvdbseason="2"><name>Show Two 2</name></anime>
  <anime anidbid="600" tvdbid="unknown"><name>Solo</name></anime>
  <anime anidbid="601" tvdbid="6100" defaulttvdbseason="2"><name>Solo 2</name></anime>
  <anime anidbid="602" tvdbid="6100" defaulttvdbseason="2" episodeoffset="12"><name>Solo 2 Cour 2</name></anime>
  <anime anidbid="603" tvdbid="movie" tmdbid="949"><name>Film</name></anime>
  <anime anidbid="604" tvdbid="unknown"><name>Solo Again</name></anime></anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	fribb, err := animelists.ParseFribb(strings.NewReader(`[{"type":"TV","anidb_id":600,"anilist_id":1600},{"type":"TV","anidb_id":601,"anilist_id":1601},
  {"type":"TV","anidb_id":602,"anilist_id":1602},{"type":"TV","anidb_id":604,"anilist_id":1604},{"type":"TV","anidb_id":200,"anilist_id":1200}]`))
	if err != nil {
		t.Fatal(err)
	}
	ix := animelists.NewIndex(entries, fribb)
	f.meta.ix = ix
	for id, ti := range map[string]metadata.Title{
		"1600": {Name: "Solo", Year: 2026, EpisodeCount: 12, Status: metadata.StatusAiring}, "1601": {Name: "Solo 2", Year: 2026},
		"1602": {Name: "Solo 2 Cour 2", Year: 2026}, "1604": {Name: "Solo Again", Year: 2020}, "1200": {Name: "Show Two 2", Year: 2016},
	} {
		f.meta.titles[nsKey{metadata.Series, anilist(id)}] = ti
	}
	a := &fakeAniDB{anime: map[string]metadata.Title{}, names: map[string][]anidbapi.Named{}}
	svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: f.meta, Items: f.fixture.meta, Anime: fakeLists{ix: ix}, AniDB: a, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f, a
}

// entry is an AniDB anime with n weekly episodes, the last one a week from
// now, and a special.
func entry(n int) metadata.Title {
	s := metadata.Season{Number: 1}
	for i := 1; i <= n; i++ {
		e := ep(1, i, fmt.Sprintf("a%d", i), now.AddDate(0, 0, 7*(i-n+1)))
		e.Name, e.Absolute = fmt.Sprintf("Title %d", i), i
		s.Episodes = append(s.Episodes, e)
	}
	return metadata.Title{Name: "Solo", Year: 2026, Kind: metadata.Series,
		Seasons: []metadata.Season{{Number: 0, Episodes: []metadata.Episode{ep(0, 1, "s1", now)}}, s}}
}

func (f *identifyFixture) codes(t *testing.T, ti Title) string {
	t.Helper()
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range eps {
		c := e.Code()
		if e.Pending {
			c += "?"
		}
		if e.Tracked {
			c += "+"
		}
		out = append(out, c)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func (f *identifyFixture) queued(t *testing.T, kind string) int {
	t.Helper()
	n, err := f.db.Bun.NewSelect().Table("jobs").Where("kind = ? AND state = 'pending'", kind).Count(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return int(n)
}

// The answer comes later than the title, and then fills its episodes in.
func TestAniListTitleGetsAniDBEpisodesOnUpcoming(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv", "Solo - 02.mkv")
	if r.Title == nil || r.Title.Source() != anilist("1600") {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(strings.Join(r.Notes, " "), "come from AniDB") || !slices.Contains(a.asked, "600 2 false") {
		t.Errorf("notes %q, asked %v", r.Notes, a.asked)
	}
	a.anime["600"] = entry(3)
	if err := f.svc.AniDBAnswered(f.ctx, anidb("600")); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AniDBAnswered(f.ctx, anidb("601")); err != nil {
		t.Fatal(err)
	}
	if n := f.queued(t, JobAniDBEpisodes); n != 1 {
		t.Fatalf("%d titles queued", n)
	}
	n, note, err := f.svc.syncAniList(f.ctx, *r.Title)
	if err != nil || n != 4 || !strings.Contains(note, "anidb-600") {
		t.Fatal(n, note, err)
	}
	if got := f.codes(t, *r.Title); !strings.HasPrefix(got, "S00E01 S01E01") || !strings.Contains(got, "S01E03+") || strings.Contains(got, "?") {
		t.Errorf("episodes %q", got)
	}
	if n := f.queued(t, JobRescanTitle); n != 1 {
		t.Errorf("%d rescans queued, want 1 for files with absolute numbers", n)
	}
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	files, err := f.lib.Files(f.ctx, r.Title.ID)
	if err != nil || len(files) != 2 || len(files[0].EpisodeIDs) != 1 || len(files[1].EpisodeIDs) != 1 {
		t.Errorf("files %+v, %v", files, err)
	}
	agenda, err := f.lib.Agenda(f.ctx, now.AddDate(0, 0, 1), "", "", 0)
	if err != nil || !strings.Contains(fmt.Sprintf("%+v", agenda), "Title 3") {
		t.Errorf("Upcoming %+v, %v", agenda, err)
	}
	// Running it again changes nothing.
	before := f.codes(t, *r.Title)
	if _, _, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil || f.codes(t, *r.Title) != before {
		t.Error("second sync changed the episodes", err)
	}
}

func TestAniDBSeasonNumbers(t *testing.T) {
	for _, c := range []struct{ folder, id, file, want string }{
		{"Solo 2 [anilist-1601]", "601", "Solo - S02E01.mkv", "S00E01 S02E01+ S02E02+"},   // as at TVDB
		{"Solo 2 [anilist-1601]", "601", "Solo 2 - S01E01.mkv", "S00E01 S01E01+ S01E02+"}, // as the files have it
		{"Solo C [anilist-1602]", "602", "Solo - S01E01.mkv", "S00E01 S01E01+ S01E02+"},   // not the season's start
	} {
		t.Run(c.folder+c.file, func(t *testing.T) {
			f, a := newAniDBFixture(t)
			a.anime[c.id] = entry(2)
			r := f.adopt(t, f.anime, c.folder, c.file)
			if r.Title == nil {
				t.Fatalf("%+v", r)
			}
			for range 2 { // and it stays that way
				if _, _, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil {
					t.Fatal(err)
				}
				if got := f.codes(t, *r.Title); got != c.want {
					t.Errorf("episodes %q, want %q", got, c.want)
				}
			}
		})
	}
}

func TestAniDBEpisodesThatDisagreeAreNotUsed(t *testing.T) {
	old, long := entry(3), entry(13)
	old.Year = 2001
	for want, a13 := range map[string]metadata.Title{"2001": old, "13 episodes": long, "no episodes": {Name: "Solo", Year: 2026}} {
		f, a := newAniDBFixture(t)
		a.anime["600"] = a13
		r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
		if r.Title == nil || !strings.Contains(strings.Join(r.Notes, " "), want) {
			t.Errorf("%s: %+v", want, r)
		} else if got := f.codes(t, *r.Title); strings.Contains(got, "S00") || strings.Contains(got, "S01E13") || !strings.Contains(got, "S01E12+") {
			t.Errorf("%s: episodes %q, want the 12 AniList counts", want, got)
		}
	}
}

// Without AniDB nothing may promise that episodes are on their way.
func TestAniDBSwitchedOffIsSaid(t *testing.T) {
	f, a := newAniDBFixture(t)
	a.off = "it's switched off"
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if notes := strings.Join(r.Notes, " "); !strings.Contains(notes, "it's switched off") || strings.Contains(notes, "by themselves") || len(a.asked) != 0 {
		t.Errorf("notes %q, asked %v", notes, a.asked)
	}
}

// A link the user removed isn't used again.
func TestAniDBRemovedLinkIsNotUsed(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if _, err := f.db.Bun.NewRaw("DELETE FROM metadata_ids WHERE provider = 'anidb'").Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	a.anime["600"] = entry(3)
	if n, note, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil || n != 12 || !strings.Contains(note, "isn't one of this title's IDs") {
		t.Error(n, note, err)
	}
}

// unlinkAtLookup removes the link while the title is being looked up.
type unlinkAtLookup struct {
	Metadata
	unlink func()
}

func (u unlinkAtLookup) Get(ctx context.Context, k metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error) {
	u.unlink()
	return u.Metadata.Get(ctx, k, id)
}

// Found in review: a link removed after it was checked still gave episodes.
func TestAniDBLinkRemovedMeanwhile(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if err := f.svc.store.trackLate(f.ctx, r.Title.ID, TrackNone); err != nil {
		t.Fatal(err)
	}
	state := func() (out string) {
		if err := f.db.Bun.NewRaw(`SELECT (SELECT count(*) || ' confirmed' FROM episodes WHERE title_id = ?0 AND NOT pending) ||
			', ' || (SELECT count(*) || ' all' FROM episodes WHERE title_id = ?0) || ', ' || (SELECT string_agg(track, '') FROM late_episodes WHERE title_id = ?0)`, r.Title.ID).Scan(f.ctx, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := state()
	a.anime["600"] = entry(3)
	f.svc.meta = unlinkAtLookup{f.svc.meta, func() {
		if err := metadata.NewStore(f.db).Unlink(f.ctx, metadata.Series, anidb("600"), "wrong entry"); err != nil {
			t.Fatal(err)
		}
	}}
	if _, _, err := f.svc.syncAniList(f.ctx, *r.Title); err == nil || !strings.Contains(err.Error(), "removed meanwhile") {
		t.Errorf("error %v", err)
	}
	if after := state(); after != before {
		t.Errorf("before %q, after %q", before, after)
	}
}

// "Only future episodes" still holds when the list comes days later.
func TestLateEpisodesKeepTheTrackChoice(t *testing.T) {
	f, a := newAniDBFixture(t)
	rfs, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
	if err != nil {
		t.Fatal(err)
	}
	for mode, want := range map[TrackMode]string{
		TrackFuture: "S00E01 S01E01 S01E02 S01E03+", TrackNone: "S00E01 S01E01 S01E02 S01E03", TrackFirstSeason: "S00E01 S01E01+ S01E02+ S01E03+",
	} {
		delete(a.anime, "600")
		added, err := f.svc.Add(f.ctx, AddRequest{Library: metadata.LibraryAnime, ID: anilist("1600"), RootFolder: rfs[0].ID, Track: mode})
		if err != nil {
			t.Fatal(err)
		}
		a.anime["600"] = entry(3)
		if _, _, err := f.svc.syncAniList(f.ctx, added.Title); err != nil {
			t.Fatal(err)
		}
		if got := f.codes(t, added.Title); got != want {
			t.Errorf("%s: %q, want %q", mode, got, want)
		}
		if _, err := f.db.Bun.NewRaw("DELETE FROM titles").Exec(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAniDBJobSkipsAChangedSource(t *testing.T) {
	f, a := newAniDBFixture(t)
	a.anime["600"] = entry(3)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if _, err := f.db.Bun.NewRaw("DELETE FROM episode_files; DELETE FROM episodes").Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Bun.NewRaw("UPDATE titles SET source_provider = 'tvdb', source_id = '5000'").Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	// r.Title is what the job read before the user changed the source.
	if _, _, err := f.svc.syncAniList(f.ctx, *r.Title); err == nil || !jobs.IsPermanent(jobError(err)) {
		t.Errorf("err = %v", err)
	}
	if got := f.codes(t, *r.Title); got != "" {
		t.Errorf("episodes %q", got)
	}
}

// Only the entry a title uses is asked for, however many it's linked to.
func TestOnlyTheEntryATitleUsesIsAsked(t *testing.T) {
	f, a := newAniDBFixture(t)
	opened := func(t *testing.T, title Title, want string) {
		t.Helper()
		a.asked = nil
		if err := f.svc.Opened(f.ctx, title, true); err != nil || fmt.Sprint(a.asked) != want {
			t.Errorf("asked %v, want %s (%v)", a.asked, want, err)
		}
	}
	tvdb := f.adopt(t, f.anime, "Show Two [tvdbid-5000]", "Show Two - S01E01.mkv")
	opened(t, *tvdb.Title, "[]") // two seasons, and its episodes come from TVDB
	if links, err := f.svc.AniDBLinks(f.ctx); err != nil || len(links) != 0 {
		t.Error(links, err)
	}
	solo := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if _, err := f.db.Bun.NewRaw("INSERT INTO metadata_ids (provider, kind, provider_id, item_id, source) VALUES ('anidb', 'series', '604', ?, 'manual')", solo.Title.ItemID).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	opened(t, *solo.Title, "[600 0 true]")
	links, err := f.svc.AniDBLinks(f.ctx)
	if err != nil || len(links) != 1 || links[0].ID != anidb("600") || links[0].Airing {
		t.Error(links, err)
	}
	if err := f.fixture.meta.CachePut(f.ctx, metadata.CacheKey{Provider: "anilist", Resource: "media", Key: "1600"}, []byte(`{"Status":"airing"}`), "", time.Now(), time.Hour, time.Hour); err != nil {
		t.Fatal(err)
	}
	if links, err = f.svc.AniDBLinks(f.ctx); err != nil || len(links) != 1 || !links[0].Airing {
		t.Error(links, err)
	}
	// Adding or refreshing many titles doesn't put them before opened ones.
	a.asked = nil
	if _, _, err := f.svc.syncAniList(f.ctx, *solo.Title); err != nil || fmt.Sprint(a.asked) != "[600 2 false]" {
		t.Error(a.asked, err)
	}
}

func TestOpeningATitleWithOneAniDBID(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Show Two [tvdbid-5000]", "Show Two - S01E01.mkv")
	if _, err := f.db.Bun.NewRaw("DELETE FROM metadata_ids WHERE provider = 'anidb' AND provider_id = '200'").Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	a.asked = nil
	if err := f.svc.Opened(f.ctx, *r.Title, false); err != nil || fmt.Sprint(a.asked) != "[100 0 false]" {
		t.Error(a.asked, err)
	}
}

func TestAniDBTitleList(t *testing.T) {
	one := func(aid, name string) []anidbapi.Named { return []anidbapi.Named{{ID: anidb(aid), Name: name}} }
	for _, c := range []struct {
		name   string
		folder string
		files  []string
		known  []anidbapi.Named
		source metadata.ID
		reason []string
		cands  int
	}{
		{name: "one anime", folder: "ソロ (2026)", known: one("600", "Solo"), source: anilist("1600")},
		{name: "no year in the folder", folder: "ソロ", known: one("600", "Solo"), source: anilist("1600")},
		{name: "several share the name", folder: "ソロ", known: append(one("600", "Solo"), one("604", "Solo Again")...),
			reason: []string{"2 anime at AniDB", "Solo (anidb-600)", "Solo Again (anidb-604)"}, cands: 2},
		{name: "several share it, though the year fits one", folder: "ソロ (2026)", known: append(one("600", "Solo"), one("604", "Solo Again")...),
			reason: []string{"2 anime at AniDB"}, cands: 2},
		{name: "another year", folder: "ソロ (2011)", known: one("600", "Solo"), reason: []string{"from 2026", "says 2011"}, cands: 1},
		{name: "more episodes than it has", folder: "ソロ", files: []string{"13.mkv"}, known: one("600", "Solo"), reason: []string{"has 12 episodes, but the folder has 13"}, cands: 1},
		{name: "a film", folder: "ソロ", known: one("603", "Film"), reason: []string{"anidb-603", "it's a movie"}},
		{name: "a later season of a series", folder: "ソロ", known: one("200", "Show Two 2"), reason: []string{"a later part of a series at TVDB"}, cands: 1},
		{name: "nothing known", folder: "ソロ", reason: []string{"no series named"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, a := newAniDBFixture(t)
			a.names[MatchKey("ソロ")] = c.known
			files := c.files
			if files == nil {
				files = []string{"01.mkv"}
			} else {
				for i := 1; i < 13; i++ {
					files = append(files, fmt.Sprintf("Solo - S01E%02d.mkv", i))
				}
				files[0] = "Solo - S01E13.mkv"
			}
			r := f.adopt(t, f.anime, c.folder, files...)
			if c.source != (metadata.ID{}) {
				if r.Title == nil || r.Title.Source() != c.source || !strings.Contains(r.MatchedBy, "AniDB's title list") {
					t.Fatalf("%+v", r)
				}
				return
			}
			if r.Title != nil {
				t.Fatalf("adopted as %s", r.Title.Name)
			}
			u := f.unmatched(t, metadata.LibraryAnime)[filepath.Base(c.folder)]
			for _, s := range c.reason {
				if !strings.Contains(u.Reason, s) {
					t.Errorf("reason %q lacks %q", u.Reason, s)
				}
			}
			if len(u.Candidates) != c.cands {
				t.Errorf("candidates %v", u.Candidates)
			}
		})
	}
}

// What a provider's search settles isn't put to the title list.
func TestAniDBTitleListOnlyHelpsOut(t *testing.T) {
	f, a := newAniDBFixture(t)
	f.meta.names["Solo"] = []metadata.SearchResult{result(metadata.AniList, "1600", "Solo", 2026, metadata.Series)}
	a.names[MatchKey("Solo")] = []anidbapi.Named{{ID: anidb("604"), Name: "Solo Again"}}
	if r := f.adopt(t, f.anime, "Solo (2026)", "Solo - S01E01.mkv"); r.Title == nil || r.Title.Source() != anilist("1600") {
		t.Errorf("%+v", r)
	}
	// Another year than the search found is for the user, not for the list.
	if r := f.adopt(t, f.anime, "Solo (1999)", "Solo - S01E01.mkv"); r.Title != nil || !strings.Contains(r.Reason, "not from 1999") {
		t.Errorf("%+v", r)
	}
}

func TestSeasonFor(t *testing.T) {
	at := func(season, offset int) animelists.Match {
		return animelists.Match{TVDB: &animelists.Placement{Season: animelists.Season{Number: season, Set: true}, Offset: offset}}
	}
	for _, c := range []struct {
		name string
		m    animelists.Match
		have []Episode
		want int
	}{
		{"no place in the lists", animelists.Match{}, nil, 1},
		{"starts season 3", at(3, 0), nil, 3},
		{"starts halfway through season 3", at(3, 12), nil, 1},
		{"only specials", at(0, 0), nil, 1},
		{"files in season 1", at(3, 0), []Episode{{Season: 1, Number: 1, Pending: true}, {Season: 3, Number: 1}}, 1},
		{"files in both", at(3, 0), []Episode{{Season: 1, Number: 1, Pending: true}, {Season: 3, Number: 1, Pending: true}}, 3},
		{"listed as season 1 before", at(3, 0), []Episode{{Season: 1, Number: 1}}, 1},
	} {
		if got := seasonFor(c.m, c.have, nil); got != c.want {
			t.Errorf("%s: season %d, want %d", c.name, got, c.want)
		}
	}
}

// With TVDB first, a name that AniDB knows as season 2 leads to the series.
func TestAniDBTitleListLaterSeasonAtTVDB(t *testing.T) {
	f, a := newAniDBFixture(t)
	if err := f.fixture.meta.SetPriority(f.ctx, metadata.Priority{metadata.LibraryAnime: {metadata.TVDB, metadata.AniList}}); err != nil {
		t.Fatal(err)
	}
	a.names[MatchKey("ショー")] = []anidbapi.Named{{ID: anidb("200"), Name: "Show Two 2"}}
	if r := f.adopt(t, f.anime, "ショー", "01.mkv"); r.Title != nil || !strings.Contains(r.Reason, "a later part of Show Two") {
		t.Errorf("%+v", r)
	}
	a.names[MatchKey("ショー 1")] = []anidbapi.Named{{ID: anidb("100"), Name: "Show Two"}}
	if r := f.adopt(t, f.anime, "ショー 1", "01.mkv"); r.Title == nil || r.Title.Source() != tvdb("5000") {
		t.Errorf("%+v", r)
	}
}

// AniDB answers long after the title was added, so its sidecars have to be
// written then, and only then.
func TestAniDBEpisodesQueueSidecars(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if r.Title == nil {
		t.Fatalf("%+v", r)
	}
	if err := f.lib.SetNFOSettings(f.ctx, metadata.LibraryAnime, NFOSettings{Read: true, AutoWrite: true, Detail: nfo.IdentificationOnly}); err != nil {
		t.Fatal(err)
	}
	before := f.queued(t, JobNFOExport)
	a.anime["600"] = entry(12)
	for i := range 2 {
		if _, _, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil {
			t.Fatal(err)
		}
		if n := f.queued(t, JobNFOExport) - before; n != 1 {
			t.Errorf("sync %d: %d exports queued, want 1", i+1, n)
		}
	}
}

// Without AniList's own record there's nothing to check AniDB's against.
func TestAniDBEpisodesWaitForAniList(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if r.Title == nil {
		t.Fatalf("%+v", r)
	}
	before := f.codes(t, *r.Title)
	a.anime["600"] = entry(13) // AniList says 12, so it counts differently
	k := nsKey{metadata.Series, anilist("1600")}
	ti := f.meta.titles[k]
	delete(f.meta.titles, k)
	if _, _, err := f.svc.syncAniList(f.ctx, *r.Title); err == nil || jobs.IsPermanent(jobError(err)) {
		t.Errorf("%v; want an error that is tried again", err)
	}
	f.meta.err = &provider.Error{Provider: "AniList", Kind: provider.NotFound}
	if n, note, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil || n != 0 || !strings.Contains(note, "no longer has") {
		t.Errorf("%d %q %v", n, note, err)
	}
	f.meta.err = nil
	if got := f.codes(t, *r.Title); got != before {
		t.Errorf("%s; before %s", got, before)
	}
	f.meta.titles[k] = ti
	a.anime["600"] = entry(12)
	if n, _, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil || n != 13 {
		t.Errorf("%d, %v", n, err)
	}
}

// Adopting a folder doesn't fail over that, and a job tries again.
func TestAdoptionGoesOnWithoutAniListsAnswer(t *testing.T) {
	f, a := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if r.Title == nil {
		t.Fatalf("%+v", r)
	}
	a.anime["600"] = entry(12)
	delete(f.meta.titles, nsKey{metadata.Series, anilist("1600")})
	n, note, err := f.svc.syncAniListOrLater(f.ctx, *r.Title, true)
	if err != nil || n != 0 || !strings.Contains(note, "tries again") || f.queued(t, JobAniDBEpisodes) != 1 {
		t.Errorf("%d %q %v, %d jobs", n, note, err, f.queued(t, JobAniDBEpisodes))
	}
}

// AniDB's own titles wait for their folder like AniList's do.
func TestAniDBTitleWaitsForItsFolder(t *testing.T) {
	f, a := newAniDBFixture(t)
	a.anime["600"] = entry(12)
	id := metadata.ID{Provider: metadata.AniDB, Value: "600"}
	item, m, err := f.meta.Get(f.ctx, metadata.Series, anilist("1600"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.anime, "Solo [anidb-600]")
	touch(t, dir, "Solo - S01E01.mkv")
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: item, Source: id, Name: m.Name, Year: m.Year, Path: dir, Track: TrackAll, Existing: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, note, err := f.svc.syncAniList(f.ctx, ti); err != nil || n != 0 || f.codes(t, ti) != "" {
		t.Errorf("before the scan: %d %q %v, %s", n, note, err, f.codes(t, ti))
	}
	// With its disk away, a rescan has read nothing.
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RescanTitle(f.ctx, ti.ID); err != nil || f.codes(t, ti) != "" {
		t.Errorf("offline: %v, %s", err, f.codes(t, ti))
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.AdoptFolder(f.ctx, dir, metadata.LibraryAnime)
	if err != nil || !r.Existing || r.Files != 1 {
		t.Errorf("%+v, %v", r, err)
	}
	if got := f.codes(t, ti); !strings.HasSuffix(got, "S01E12+") {
		t.Errorf("after the scan: %s", got)
	}
}
