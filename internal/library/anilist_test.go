package library

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	al "github.com/KRDucky/curator/internal/metadata/anilist"
)

// counted sets what AniList says about Solo: n episodes, and the days from now
// on which those with a date air.
func (f *identifyFixture) counted(st metadata.Status, n int, airs map[int]int) {
	t := metadata.Title{Name: "Solo", Year: 2026, EpisodeCount: n, Status: st, Seasons: al.Episodes("1600", n, 24)}
	for i, days := range airs {
		t.Seasons[0].Episodes[i-1].Aired = now.AddDate(0, 0, days)
		t.Seasons[0].Episodes[i-1].Name = fmt.Sprintf("Name %d", i)
	}
	f.meta.titles[nsKey{metadata.Series, anilist("1600")}] = t
}

// AniList's own count gives the episodes when AniDB can't, files are placed on
// them, and AniDB's list takes over later without losing anything.
func TestAniListNumbersEpisodes(t *testing.T) {
	f, a := newAniDBFixture(t)
	a.off = "it's switched off"
	f.counted(metadata.StatusAiring, 3, map[int]int{1: -7, 3: 7})
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv", "Solo - 02.mkv")
	if r.Title == nil || !strings.Contains(strings.Join(r.Notes, " "), "numbered by AniList") {
		t.Fatalf("%+v", r)
	}
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	placed := func() {
		t.Helper()
		files, err := f.lib.Files(f.ctx, r.Title.ID)
		if err != nil || len(files) != 2 || len(files[0].EpisodeIDs) != 1 || len(files[1].EpisodeIDs) != 1 {
			t.Errorf("files %+v, %v", files, err)
		}
	}
	placed()
	if got := f.codes(t, *r.Title); got != "S01E01+ S01E02+ S01E03+" {
		t.Errorf("episodes %q", got)
	}
	agenda, err := f.lib.Agenda(f.ctx, now.AddDate(0, 0, 1), "", "", 0)
	if err != nil || !strings.Contains(fmt.Sprintf("%+v", agenda), "Name 3") {
		t.Errorf("Upcoming %+v, %v", agenda, err)
	}
	ids := func() (out string) {
		if err := f.db.Bun.NewRaw("SELECT string_agg(id::text, ' ' ORDER BY number) FROM episodes WHERE title_id = ? AND season = 1", r.Title.ID).Scan(f.ctx, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := ids()
	a.off, a.anime["600"] = "", entry(3)
	if _, note, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil || !strings.Contains(note, "at AniDB") {
		t.Fatal(note, err)
	}
	if got := f.codes(t, *r.Title); got != "S00E01 S01E01+ S01E02+ S01E03+" || ids() != before {
		t.Errorf("AniDB's list replaced the episodes instead of filling them in: %q", got)
	}
	placed()
	// Once AniDB's list is in, the bare count doesn't wipe its names.
	delete(a.anime, "600")
	if n, note, err := f.svc.syncAniList(f.ctx, *r.Title); err != nil || n != 4 || !strings.Contains(note, "stay as they are") {
		t.Error(n, note, err)
	}
	if got := f.codes(t, *r.Title); got != "S00E01 S01E01+ S01E02+ S01E03+" {
		t.Errorf("episodes %q", got)
	}
}

// Files that are numbered otherwise mean it's another count, not a dozen
// missing episodes.
func TestAniListCountThatTheFilesContradict(t *testing.T) {
	for _, file := range []string{"Solo - S02E01.mkv", "Solo - S01E13.mkv"} {
		f, _ := newAniDBFixture(t)
		r := f.adopt(t, f.anime, "Solo [anilist-1600]", file)
		if r.Title == nil || !strings.Contains(strings.Join(r.Notes, " "), "numbered otherwise") {
			t.Errorf("%s: %+v", file, r)
		} else if got := f.codes(t, *r.Title); strings.Count(got, "E") != 1 {
			t.Errorf("%s: episodes %q", file, got)
		}
	}
	// At TVDB it's season 2, and so are the files.
	f, _ := newAniDBFixture(t)
	f.meta.titles[nsKey{metadata.Series, anilist("1601")}] = metadata.Title{Name: "Solo 2", Year: 2026, EpisodeCount: 2}
	r := f.adopt(t, f.anime, "Solo 2 [anilist-1601]", "Solo - S02E01.mkv")
	if r.Title == nil {
		t.Fatalf("%+v", r)
	}
	if got := f.codes(t, *r.Title); got != "S02E01+ S02E02+" {
		t.Errorf("episodes %q", got)
	}
}

// A folder picked in Needs you, or carried over from Sonarr, is read later; its
// files still come before the count.
func TestAniListCountWaitsForTheFiles(t *testing.T) {
	for file, want := range map[string]string{"Solo - S01E01.mkv": "S01E12+", "Solo - S02E05.mkv": "S02E05?"} {
		f, _ := newAniDBFixture(t)
		dir := filepath.Join(f.anime, "Solo")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
		added, err := f.svc.Add(f.ctx, AddRequest{Library: metadata.LibraryAnime, ID: anilist("1600"), Folder: dir, Track: TrackAll})
		if err != nil {
			t.Fatal(err)
		}
		if n, _, err := f.svc.syncAniList(f.ctx, added.Title); err != nil || n != 0 {
			t.Fatalf("background sync before scan: %d, %v", n, err)
		}
		if got := f.codes(t, added.Title); got != "" {
			t.Errorf("%s: %q before its files were read", file, got)
		}
		r, err := f.svc.RescanTitle(f.ctx, added.Title.ID)
		if err != nil || len(r.Notes) == 0 {
			t.Fatal(r, err)
		}
		if got := f.codes(t, added.Title); !strings.Contains(got, want) {
			t.Errorf("%s: episodes %q, want %s", file, got, want)
		}
	}
}

func TestAniListFutureEpisodesOnly(t *testing.T) {
	rfs := func(f *identifyFixture) AddRequest {
		roots, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
		if err != nil {
			t.Fatal(err)
		}
		return AddRequest{Library: metadata.LibraryAnime, ID: anilist("1600"), RootFolder: roots[0].ID, Track: TrackFuture}
	}
	for _, c := range []struct {
		name string
		st   metadata.Status
		airs map[int]int
		want string
	}{
		{"ended, no dates", metadata.StatusEnded, nil, "S01E01 S01E02 S01E03 S01E04"},
		{"the next one has a date", metadata.StatusAiring, map[int]int{3: 2}, "S01E01 S01E02 S01E03+ S01E04+"},
		{"the last one has a date", metadata.StatusAiring, map[int]int{2: -2}, "S01E01 S01E02 S01E03+ S01E04+"},
		{"not out yet", metadata.StatusUpcoming, nil, "S01E01+ S01E02+ S01E03+ S01E04+"},
		{"airing without dates", metadata.StatusAiring, nil, ""},
	} {
		f, _ := newAniDBFixture(t)
		f.counted(c.st, 4, c.airs)
		added, err := f.svc.Add(f.ctx, rfs(f))
		if err != nil {
			t.Fatal(err)
		}
		if got := f.codes(t, added.Title); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAniListSeriesAreLookedAtAgain(t *testing.T) {
	f, _ := newAniDBFixture(t)
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	f.adopt(t, f.anime, "Show Two [tvdbid-5000]", "Show Two - S01E01.mkv")
	key := metadata.CacheKey{Provider: "anilist", Resource: "media", Key: "1600"}
	for _, c := range []struct {
		name, payload string
		want          int
	}{
		{"ended and read", `{"Status":"ended","EpisodeCount":12,"Seasons":[{"Number":1}]}`, 0},
		{"stored before the dates were read", `{"Status":"ended","EpisodeCount":12,"Seasons":null}`, 1},
		{"airing", `{"Status":"airing","EpisodeCount":12,"Seasons":[{"Number":1}]}`, 1},
	} {
		if _, err := f.db.Bun.NewRaw("DELETE FROM jobs").Exec(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := f.fixture.meta.CachePut(f.ctx, key, []byte(c.payload), "", time.Now(), time.Hour, time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.queueAniList(f.ctx); err != nil {
			t.Fatal(err)
		}
		if n := f.queued(t, JobAniDBEpisodes); n != c.want {
			t.Errorf("%s: %d queued, want %d", c.name, n, c.want)
		}
	}
	if _, err := f.db.Bun.NewRaw("DELETE FROM jobs; DELETE FROM episode_files; DELETE FROM episodes").Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.fixture.meta.CachePut(f.ctx, key, []byte(`{"Status":"ended","EpisodeCount":12,"Seasons":[{"Number":1}]}`), "", time.Now(), time.Hour, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.queueAniList(f.ctx); err != nil || f.queued(t, JobAniDBEpisodes) != 1 {
		t.Error("a series without episodes isn't looked at", err)
	}
}

// AniDB allows few requests, so an ended series that has everything needs none.
func TestCompleteSeriesDoNotAskAniDB(t *testing.T) {
	f, _ := newAniDBFixture(t)
	f.counted(metadata.StatusEnded, 2, map[int]int{1: -9, 2: -2})
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S01E01.mkv")
	links := func(st string) int {
		t.Helper()
		if err := f.fixture.meta.CachePut(f.ctx, metadata.CacheKey{Provider: "anilist", Resource: "media", Key: "1600"}, []byte(`{"Status":"`+st+`"}`), "", time.Now(), time.Hour, time.Hour); err != nil {
			t.Fatal(err)
		}
		l, err := f.svc.AniDBLinks(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(l)
	}
	if links("ended") != 0 || links("airing") != 1 {
		t.Error("only the ended one is complete")
	}
	if _, err := f.db.Bun.NewRaw("UPDATE episodes SET name = '' WHERE title_id = ? AND number = 2", r.Title.ID).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	if links("ended") != 1 {
		t.Error("a missing name isn't asked for")
	}
}

// The count is a stopgap: looking for a listing still finds TVDB's.
func TestEpisodeRecoveryPrefersAListingToTheCount(t *testing.T) {
	f := newEvidenceFixture(t)
	id := anilist("1400")
	m := f.meta.titles[nsKey{metadata.Series, id}]
	m.EpisodeCount = 4
	f.meta.titles[nsKey{metadata.Series, id}] = m
	item, m, err := f.meta.Get(f.ctx, metadata.Series, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.anime, "Split Show (2018)")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: item, Source: id, Name: m.Name, Year: m.Year, Path: dir, Track: TrackAll})
	if err != nil {
		t.Fatal(err)
	}
	if n, _, err := f.svc.syncAniList(f.ctx, ti); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	listing := f.meta.episodes[tvdb("6000")]
	delete(f.meta.episodes, tvdb("6000"))
	fallback, err := f.svc.RecoverEpisodes(f.ctx, ti)
	if err != nil || !strings.Contains(strings.Join(fallback.Notes, " "), "TVDB could not prepare") {
		t.Fatalf("lost listing failure: %+v, %v", fallback, err)
	}
	f.meta.episodes[tvdb("6000")] = listing
	r, err := f.svc.RecoverEpisodes(f.ctx, ti)
	if err != nil || r.Preview == nil || r.Preview.To != tvdb("6000") {
		t.Fatalf("%+v, %v", r, err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: r.Preview.To, Episodes: true, Token: r.Preview.Token}); err != nil {
		t.Fatal(err)
	}
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil || len(eps) != r.Count {
		t.Errorf("%d episodes, want %d: %v", len(eps), r.Count, err)
	}
	for _, e := range eps {
		if e.counted() {
			t.Errorf("%s still comes from AniList's count", e.Code())
		}
	}
}

func TestEpisodeRecoveryFallsBackToTheCount(t *testing.T) {
	f, a := newAniDBFixture(t)
	a.off = "it's switched off"
	r := f.adopt(t, f.anime, "Solo [anilist-1600]", "Solo - S02E01.mkv") // numbered otherwise
	if _, err := f.db.Bun.NewRaw("DELETE FROM episode_files; DELETE FROM episodes").Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{12, 0} { // the second time there's nothing new
		got, err := f.svc.RecoverEpisodes(f.ctx, *r.Title)
		if err != nil || got.Count != want || got.Preview != nil || len(got.Notes) != 1 {
			t.Errorf("%+v, %v, want %d", got, err, want)
		}
	}
}

func TestInterruptedAniListAdoptionWaitsForMountAndResumes(t *testing.T) {
	f, _ := newAniDBFixture(t)
	dir := filepath.Join(f.anime, "Solo")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	added, err := f.svc.Add(f.ctx, AddRequest{Library: metadata.LibraryAnime, ID: anilist("1600"), Folder: dir, Track: TrackAll})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RescanTitle(f.ctx, added.Title.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.codes(t, added.Title); got != "" {
		t.Fatalf("numbered offline: %s", got)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Solo - S01E01.mkv"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.AdoptFolder(f.ctx, dir, metadata.LibraryAnime)
	if err != nil || !r.Existing || r.Files != 1 || !strings.Contains(f.codes(t, added.Title), "S01E12+") {
		t.Fatalf("retry: %+v, %v", r, err)
	}
}
