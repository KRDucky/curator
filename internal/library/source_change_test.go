package library

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// --- Provider choice, further cases ---

func TestProviderDifferentEpisodeCountsAreNotIncomplete(t *testing.T) {
	f := newEvidenceFixture(t)
	// TVDB splits the run into two seasons and joins the last two episodes.
	eps := run("t", 1, 8, date(2020, 1, 1))
	eps = append(eps, run("u", 2, 7, date(2020, 2, 26))...)
	f.meta.episodes[tvdb("8001")] = seasons(eps...)
	f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
}

func TestProviderFurtherSeasonIsOnlyNoted(t *testing.T) {
	f := newEvidenceFixture(t)
	eps := run("t", 1, 16, date(2020, 1, 1))
	f.meta.episodes[tvdb("8001")] = seasons(eps...)
	f.meta.episodes[tmdb("8801")] = seasons(append(slices.Clone(eps), run("v", 2, 4, date(2022, 1, 1))...)...)
	k := f.meta.titles[nsKey{metadata.Series, tmdb("8801")}]
	k.EpisodeCount = 20
	f.meta.titles[nsKey{metadata.Series, tmdb("8801")}] = k
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "TMDB also lists season 2") {
		t.Errorf("notes %q", r.Notes)
	}
}

func TestProviderSameNameWithAnotherIMDbIDIsNotUsed(t *testing.T) {
	f := newEvidenceFixture(t)
	for id, imdb := range map[metadata.ID]string{tvdb("8001"): "tt1000001", tmdb("8801"): "tt1000002"} {
		k := f.meta.titles[nsKey{metadata.Series, id}]
		k.IDs = []metadata.ID{pid(metadata.IMDb, imdb)}
		f.meta.titles[nsKey{metadata.Series, id}] = k
	}
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "another IMDb ID") {
		t.Errorf("notes %q", r.Notes)
	}
}

func TestNameOfALaterCourNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.adopt(t, f.anime, "Split Show Part 2 (2018)", "Split Show Part 2 - S01E01.mkv")
	if r.Title != nil || !strings.Contains(r.Reason, "later part") {
		t.Errorf("adopt = %+v", r)
	}
}

func TestProviderRefreshSuggestsButNeverSwitches(t *testing.T) {
	f := newEvidenceFixture(t)
	eps := run("t", 1, 16, date(2020, 1, 1))
	f.meta.episodes[tvdb("8001")] = seasons(eps...)
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E03.mkv")
	before := f.placed(t, *r.Title)
	f.meta.episodes[tvdb("8001")] = nil // TVDB drops them
	_, notes, err := f.svc.Refresh(f.ctx, r.Title.ID)
	if err != nil || !strings.Contains(strings.Join(notes, "\n"), "TMDB could serve") {
		t.Fatalf("Refresh notes %q, %v", notes, err)
	}
	now, _ := f.lib.Title(f.ctx, r.Title.ID)
	if now.Source() != tvdb("8001") || f.placed(t, now) != before {
		t.Errorf("refresh changed the title: %s, %s", now.Source(), f.placed(t, now))
	}
}

// --- Changing a title's metadata source ---

// splitTitle has Split Show at TVDB with one file per listed place.
func (f *evidenceFixture) splitTitle(t *testing.T, files ...string) Title {
	t.Helper()
	return *f.mustAdopt(t, f.anime, "Split Show [tvdbid-6000]", tvdb("6000"), files...).Title
}

func (f *evidenceFixture) plan(t *testing.T, ti Title, to metadata.ID) SourcePlan {
	t.Helper()
	p, err := f.svc.PreviewSource(f.ctx, ti.ID, to, "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func outcomes(p SourcePlan) string {
	var out []string
	for _, m := range p.Files {
		out = append(out, filepath.Base(m.Path)+": "+strings.Join(m.From, "+")+" > "+strings.Join(m.To, "+")+" "+string(m.Outcome))
	}
	slices.Sort(out)
	return strings.Join(out, "|")
}

func TestSourceChangePreviewRenumbersByAnimeLists(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E01.mkv", "b - S01E03.mkv", "c - S01E02E03.mkv", "d - S02E02.mkv")
	before := f.placed(t, ti)
	p := f.plan(t, ti, tmdb("6600"))
	want := "a - S01E01.mkv: S01E01 > S01E01 unchanged|b - S01E03.mkv: S01E03 > S02E01 renumbered|" +
		"c - S01E02E03.mkv: S01E02+S01E03 > S01E02+S02E01 renumbered|d - S02E02.mkv: S02E02 > S03E02 renumbered"
	if got := outcomes(p); got != want {
		t.Errorf("plan\n%s\nwant\n%s", got, want)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if now.Source() != tvdb("6000") || f.placed(t, now) != before {
		t.Error("a preview changed the title")
	}
}

func TestSourceChangeAppliesThePreview(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E01.mkv", "b - S01E03.mkv", "d - S02E02.mkv")
	eps, _ := f.lib.Episodes(f.ctx, ti.ID)
	at := func(eps []Episode, s, n int) Episode {
		i := slices.IndexFunc(eps, func(e Episode) bool { return e.Season == s && e.Number == n })
		if i < 0 {
			t.Fatalf("no S%02dE%02d", s, n)
		}
		return eps[i]
	}
	if err := f.lib.SetEpisodesTracked(f.ctx, ti.ID, []uuid.UUID{at(eps, 1, 4).ID}, false); err != nil {
		t.Fatal(err)
	}
	p := f.plan(t, ti, tmdb("6600"))
	// Not while a merge has files on their way: only it knows where they are.
	if _, err := f.lib.db.ExecContext(f.ctx, "INSERT INTO season_merges (id, title_id, season, root, folder, state) VALUES (?, ?, 1, '/x', 'a/b', 'moving')", db.NewID(), ti.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}); err == nil || !strings.Contains(err.Error(), "season folders") {
		t.Fatalf("while a merge is open: %v", err)
	}
	if _, err := f.lib.db.ExecContext(f.ctx, "UPDATE season_merges SET state = 'done'"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if now.Source() != tmdb("6600") {
		t.Errorf("source = %s", now.Source())
	}
	if got := f.placed(t, now); got != "a - S01E01.mkv=S01E01|b - S01E03.mkv=S02E01|d - S02E02.mkv=S03E02" {
		t.Errorf("placed %s", got)
	}
	after, _ := f.lib.Episodes(f.ctx, ti.ID)
	if at(after, 2, 1).ID != at(eps, 1, 3).ID || at(after, 2, 2).Tracked || !at(after, 1, 1).Tracked {
		t.Error("episodes lost their identity or their Tracked choice")
	}
	it, err := f.fixture.meta.Get(f.ctx, now.ItemID)
	if err != nil || !it.Has(tvdb("6000")) || !it.Has(anidb("401")) {
		t.Errorf("IDs lost: %+v, %v", it, err)
	}
	// And back again.
	p = f.plan(t, now, tvdb("6000"))
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tvdb("6000"), Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	now, _ = f.lib.Title(f.ctx, ti.ID)
	if got := f.placed(t, now); got != "a - S01E01.mkv=S01E01|b - S01E03.mkv=S01E03|d - S02E02.mkv=S02E02" {
		t.Errorf("placed after changing back: %s", got)
	}
}

func TestSourceChangeWithoutListsGoesByAirDateAndName(t *testing.T) {
	f := newEvidenceFixture(t)
	eps := run("t", 1, 16, date(2020, 1, 1))
	f.meta.episodes[tvdb("8001")] = seasons(eps...)
	// TMDB has a second season from episode 9 on.
	f.meta.episodes[tmdb("8801")] = seasons(append(run("m", 1, 8, date(2020, 1, 1)), run("n", 2, 8, date(2020, 2, 26))...)...)
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E08.mkv", "x - S01E09.mkv").Title
	if got := outcomes(f.plan(t, ti, tmdb("8801"))); got != "x - S01E08.mkv: S01E08 > S01E08 unchanged|x - S01E09.mkv: S01E09 > S02E01 renumbered" {
		t.Errorf("plan %s", got)
	}
}

func TestSourceChangeUncertainEpisodeNeedsYou(t *testing.T) {
	f := newEvidenceFixture(t)
	eps := run("t", 1, 16, date(2020, 1, 1))
	f.meta.episodes[tvdb("8001")] = seasons(eps...)
	f.meta.episodes[tmdb("8801")] = seasons(run("m", 1, 10, date(2020, 1, 1))...) // lacks 11 to 16
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv", "x - S01E12.mkv", "x - S01E13.mkv").Title
	p := f.plan(t, ti, tmdb("8801"))
	var hand uuid.UUID
	for _, m := range p.Files {
		if m.Outcome == MoveNeedsYou && m.Reason == "" {
			t.Errorf("%s has no reason", m.Path)
		}
		if filepath.Base(m.Path) == "x - S01E13.mkv" {
			hand = m.File
		}
	}
	if got := outcomes(p); got != "x - S01E01.mkv: S01E01 > S01E01 unchanged|x - S01E12.mkv: S01E12 >  needs_you|x - S01E13.mkv: S01E13 >  needs_you" {
		t.Fatalf("plan %s", got)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("8801"), Token: p.Token,
		Place: map[uuid.UUID][][2]int{hand: {{1, 10}}}}); err != nil {
		t.Fatal(err)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if got := f.placed(t, now); got != "x - S01E01.mkv=S01E01|x - S01E12.mkv=|x - S01E13.mkv=S01E10" {
		t.Errorf("placed %s", got)
	}
	f.wantReview(t, metadata.LibraryTV, "x - S01E12.mkv", "S01E12", "TMDB")
	// A rescan doesn't guess where it goes either.
	if _, err := f.svc.RescanTitle(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	f.wantReview(t, metadata.LibraryTV, "x - S01E12.mkv", "S01E12")
}

func TestSourceChangeListsAgainstAirDatesNeedsYou(t *testing.T) {
	f := newEvidenceFixture(t)
	// The lists put S01E03 at TMDB's S02E01, but its date and name are S01E02's.
	odd := append(run("m1", 1, 2, date(2018, 4, 8)), run("m2", 2, 2, date(2021, 1, 1))...)
	f.meta.episodes[tmdb("6600")] = seasons(odd...)
	ti := f.splitTitle(t, "b - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	if len(p.Files) != 1 || p.Files[0].Outcome != MoveNeedsYou || !strings.Contains(p.Files[0].Reason, "anime lists") {
		t.Errorf("plan %+v", p.Files)
	}
}

func TestSourceChangeFillsPendingEpisodes(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.episodes[tvdb("8001")] = seasons(run("t", 1, 10, date(2020, 1, 1))...)
	f.meta.episodes[tmdb("8801")] = nil
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv", "x - S01E12.mkv").Title
	f.meta.episodes[tmdb("8801")] = seasons(run("m", 1, 16, date(2020, 1, 1))...)
	p := f.plan(t, ti, tmdb("8801"))
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("8801"), Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	eps, _ := f.lib.Episodes(f.ctx, ti.ID)
	if len(eps) != 16 || slices.ContainsFunc(eps, func(e Episode) bool { return e.Pending }) {
		t.Errorf("%d episodes, some pending", len(eps))
	}
}

func TestSourceChangeRefusesAnOldPreview(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E01.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	touch(t, ti.Path, "b - S01E03.mkv")
	if _, err := f.svc.RescanTitle(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token})
	wantRefused(t, err, "preview")
	if now, _ := f.lib.Title(f.ctx, ti.ID); now.Source() != tvdb("6000") {
		t.Errorf("source changed to %s", now.Source())
	}
}

func TestSourceChangeRefusesAnotherTitle(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E01.mkv")
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tvdb("81189"), "")
	wantRefused(t, err, "Breaking Bad")
	_, err = f.svc.PreviewSource(f.ctx, ti.ID, anilist("1400"), "")
	wantRefused(t, err, "episode")
}

func TestSourceChangeKeepsLinkedFilms(t *testing.T) {
	f := newEvidenceFixture(t)
	special := ep(0, 1, "ms", date(2019, 6, 1))
	f.meta.episodes[tmdb("6600")] = append(f.meta.episodes[tmdb("6600")], metadata.Season{Episodes: []metadata.Episode{special}})
	ti := f.splitTitle(t, "a - S01E01.mkv")
	eps, _ := f.lib.Episodes(f.ctx, ti.ID)
	i := slices.IndexFunc(eps, func(e Episode) bool { return e.Season == 0 })
	film := f.item(t, metadata.Movie, tmdb("9300"))
	if err := f.lib.LinkFilm(f.ctx, ti.ID, eps[i].ID, film, tmdb("9300")); err != nil {
		t.Fatal(err)
	}
	p := f.plan(t, ti, tmdb("6600"))
	if len(p.Films) != 1 || p.Films[0].Outcome != MoveLinked {
		t.Fatalf("films %+v", p.Films)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.lib.LinkedFilms(f.ctx, ti.ID); len(got) != 1 || !got[0].Linked || got[0].Source != FilmManual {
		t.Errorf("linked films %+v", got)
	}
}

// Two lists whose numbers agree but whose dates or counts say one of them is
// shifted. Names are in other languages, so they don't help.
func TestSourceChangeShiftedListsNeedYou(t *testing.T) {
	for _, c := range []struct {
		name string
		step int // days between episodes
	}{{"a daily show, one day apart", 1}, {"a season released on one day", 0}} {
		t.Run(c.name, func(t *testing.T) {
			var have []Episode
			var in []metadata.Episode
			for i := 1; i <= 6; i++ {
				have = append(have, Episode{ID: uuid.New(), Season: 1, Number: i, SourceID: "a", Aired: date(2020, 1, 1+c.step*i), Name: "Tag " + string(rune('A'+i))})
				if i > 1 { // the new list lacks the first, and counts from the second
					in = append(in, metadata.Episode{SourceID: "b" + string(rune('A'+i)), Season: 1, Number: i - 1, Aired: date(2020, 1, 1+c.step*i), Name: "Day " + string(rune('A'+i))})
				}
			}
			got := mapEpisodes(nil, tvdb("1"), tmdb("2"), have, in, 0)
			for _, e := range have {
				if m := got[e.ID]; len(m.to) > 0 && in[m.to[0]].Number == e.Number {
					t.Errorf("%s was taken for the same number", e.Code())
				}
			}
		})
	}
}

func TestSourceChangeWholeSeasonOnOneDayKeepsNumbers(t *testing.T) {
	var have []Episode
	var in []metadata.Episode
	for i := 1; i <= 6; i++ {
		have = append(have, Episode{ID: uuid.New(), Season: 1, Number: i, SourceID: "a", Aired: date(2020, 1, 1)})
		in = append(in, metadata.Episode{SourceID: "b" + string(rune('A'+i)), Season: 1, Number: i, Aired: date(2020, 1, 2)})
	}
	got := mapEpisodes(nil, tvdb("1"), tmdb("2"), have, in, 0)
	for i, e := range have {
		if m := got[e.ID]; !slices.Equal(m.to, []int{i}) {
			t.Errorf("%s: %+v", e.Code(), m)
		}
	}
}

// --- The folder follows the source (Ian, 2026-12-28) ---

func (f *evidenceFixture) change(t *testing.T, ti Title, to metadata.ID) error {
	t.Helper()
	p := f.plan(t, ti, to)
	return f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: to, Token: p.Token})
}

func TestSourceChangeRenamesTheTaggedFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	dir := filepath.Join(f.anime, "Split Show [tvdbid-6000]")
	putTestNFO(t, dir, "tvshow.nfo", `<tvshow><title>Split Show</title><uniqueid type="tvdb">6000</uniqueid></tvshow>`)
	touch(t, dir, "poster.jpg", "Season 01/a - S01E01.srt")
	ti := f.splitTitle(t, "Season 01/a - S01E01.mkv", "Season 01/odd name.mkv")
	want := filepath.Join(f.anime, "Split Show [tmdbid-6600]")
	p := f.plan(t, ti, tmdb("6600"))
	if p.Folder != dir || p.NewFolder != want {
		t.Errorf("preview says %q > %q", p.Folder, p.NewFolder)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("a preview touched the folder: %v", err)
	}
	if err := f.change(t, ti, tmdb("6600")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"poster.jpg", "tvshow.nfo", "Season 01/a - S01E01.mkv", "Season 01/a - S01E01.srt", "Season 01/odd name.mkv"} {
		if _, err := os.Stat(filepath.Join(want, n)); err != nil {
			t.Errorf("%s didn't move along: %v", n, err)
		}
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the old folder is still there: %v", err)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	files, _ := f.lib.Files(f.ctx, ti.ID)
	if now.Path != want || len(files) != 1 || files[0].Path != filepath.Join(want, "Season 01/a - S01E01.mkv") {
		t.Errorf("recorded at %s, files %+v", now.Path, files)
	}
	for _, q := range []string{"SELECT count(*) FROM unmatched WHERE starts_with(path, ?)", "SELECT count(*) FROM library_nfo_sidecars WHERE starts_with(path, ?) OR starts_with(title_path, ?0)"} {
		var n int
		if err := f.db.Bun.NewRaw(q, dir).Scan(f.ctx, &n); err != nil || n != 0 {
			t.Errorf("%d rows still at the old folder (%v): %s", n, err, q)
		}
	}
	// Nothing is new or missing to a rescan, or to a scan of the root folder.
	res, err := f.svc.RescanTitle(f.ctx, ti.ID)
	if err != nil || res.Files != 0 || res.Missing != 0 {
		t.Errorf("rescan = %+v, %v", res, err)
	}
	if r, err := f.svc.AdoptFolder(f.ctx, want, ""); err != nil || !r.Existing {
		t.Errorf("adopting again = %+v, %v", r, err)
	}
}

func TestSourceChangeFolderNames(t *testing.T) {
	for _, c := range []struct {
		in, out  string
		from, to metadata.ID
	}{
		{"Show [tvdbid-1]", "Show [tmdbid-2]", tvdb("1"), tmdb("2")},
		{"Show (2020) {tvdb-1}", "Show (2020) {tmdb-2}", tvdb("1"), tmdb("2")},
		{"Show {tmdb-2} [1080p]", "Show {tvdb-1} [1080p]", tmdb("2"), tvdb("1")},
		{"Show [TVDBID-1]", "Show [TMDBID-2]", tvdb("1"), tmdb("2")},
		{"Show [tvdb=1]", "Show [tmdb=2]", tvdb("1"), tmdb("2")},
		{"Show [tvdbid-1] [tmdbid-2]", "Show [tmdbid-2]", tvdb("1"), tmdb("2")},
		{"Show [tvdbid-1] [anidb-7] {imdb-tt0000009}", "Show [tmdbid-2] [anidb-7] {imdb-tt0000009}", tvdb("1"), tmdb("2")},
		{"Show [anidb-7]", "Show [anidb-7]", tvdb("1"), tmdb("2")},
		{"Show (2020)", "Show (2020)", tvdb("1"), tmdb("2")},
		// The names Jellyfin's AniList and AniDB plugins know, and back.
		{"Show [tvdbid-1]", "Show [anilist-3]", tvdb("1"), anilist("3")},
		{"Show [tvdbid-1]", "Show [anidb-7]", tvdb("1"), anidb("7")},
		{"Show {TMDB-2}", "Show {ANILIST-3}", tmdb("2"), anilist("3")},
		{"Show [anilist-3]", "Show [tvdbid-1]", anilist("3"), tvdb("1")},
		{"Show [anidb-7]", "Show [tmdbid-2]", anidb("7"), tmdb("2")},
		{"Show [anilist-3]", "Show [anidb-7]", anilist("3"), anidb("7")},
		{"Show [anilistid-3]", "Show [tvdbid-1]", anilist("3"), tvdb("1")},
		{"Show [tvdbid-1] [anidb-7]", "Show [anidb-7]", tvdb("1"), anidb("7")},
		{"Show [tvdbid-1] [anidb-7]", "Show [anilist-3] [anidb-7]", tvdb("1"), anilist("3")},
		// Only the brackets around the tag go with it.
		{"Show [x]tvdbid-1 (2020) [tmdbid-2]", "Show [x] (2020) [tmdbid-2]", tvdb("1"), tmdb("2")},
		{"Show tvdbid-1(2020) [tmdbid-2]", "Show(2020) [tmdbid-2]", tvdb("1"), tmdb("2")},
	} {
		if got := folderForSource(c.in, metadata.Series, c.from, c.to); got != c.out {
			t.Errorf("%s from %s to %s: %s; want %s", c.in, c.from, c.to, got, c.out)
		}
	}
}

func TestSourceChangeNeverOverwritesAFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	taken := filepath.Join(f.anime, "Split Show [tmdbid-6600]")
	touch(t, taken, "other.txt")
	before := f.placed(t, ti)
	wantRefused(t, f.change(t, ti, tmdb("6600")), "already exists")
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if now.Source() != tvdb("6000") || now.Path != ti.Path || f.placed(t, now) != before {
		t.Errorf("changed all the same: %+v", now)
	}
	if _, err := os.Stat(filepath.Join(ti.Path, "a - S01E03.mkv")); err != nil {
		t.Error(err)
	}
}

func TestSourceChangeUnwritableFolderChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	if err := os.Chmod(f.anime, 0555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(f.anime, 0755) }()
	wantRefused(t, f.change(t, ti, tmdb("6600")), "couldn't be renamed")
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if now.Source() != tvdb("6000") || now.Path != ti.Path || f.placed(t, now) != "a - S01E03.mkv=S01E03" {
		t.Errorf("changed all the same: %+v", now)
	}
}

func TestSourceChangeFinishesAnInterruptedRename(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	// Curator stopped after the rename and before the database was saved.
	if err := os.Rename(p.Folder, p.NewFolder); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if now.Path != p.NewFolder || f.placed(t, now) != "a - S01E03.mkv=S02E01" {
		t.Errorf("not finished: %+v, %s", now, f.placed(t, now))
	}
}

func TestSourceChangeToAWronglyLinkedIDRenamesNothing(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.episodes[tvdb("8001")] = seasons(run("t", 1, 16, date(2020, 1, 1))...)
	f.meta.titles[nsKey{metadata.Series, tmdb("8801")}] = metadata.Title{Name: "Cooking Hour", Year: 1996}
	ti := *f.mustAdopt(t, f.tv, "Winter Letter {tvdb-8001}", tvdb("8001"), "x - S01E01.mkv").Title
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tmdb("8801"), "")
	wantRefused(t, err, "Cooking Hour (1996)")
	if _, err := os.Stat(ti.Path); err != nil {
		t.Error(err)
	}
}

func TestSourceChangeMovieRenamesItsFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	root := filepath.Join(filepath.Dir(f.mov), "anime-films")
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnimeMovies, root, true); err != nil {
		t.Fatal(err)
	}
	ti := *f.mustAdopt(t, root, "Paper Moon Film {tmdb-9500}", tmdb("9500"), "film.mkv").Title
	if err := f.change(t, ti, anilist("1500")); err != nil {
		t.Fatal(err)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if now.Source() != anilist("1500") || filepath.Base(now.Path) != "Paper Moon Film {anilist-1500}" {
		t.Errorf("title %+v", now)
	}
}

func TestSourceChangeRefusedWhileIdentityIsInDispute(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E01.mkv")
	putTestNFO(t, ti.Path, "tvshow.nfo", `<tvshow><title>Breaking Bad</title><uniqueid type="tvdb">81189</uniqueid></tvshow>`)
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tmdb("6600"), "")
	wantRefused(t, err, "Breaking Bad")
	if _, err := os.Stat(ti.Path); err != nil {
		t.Error(err)
	}
}

func TestSourceChangeRunsAsAJob(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "a - S01E03.mkv")
	p := f.plan(t, ti, tmdb("6600"))
	files, _ := f.lib.Files(f.ctx, ti.ID)
	if _, err := f.svc.QueueChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: p.Token,
		Place: map[uuid.UUID][][2]int{files[0].ID: {{3, 1}}}}); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := f.db.Bun.NewRaw("SELECT payload FROM jobs WHERE kind = ?", JobChangeSource).Scan(f.ctx, &raw); err != nil {
		t.Fatal(err)
	}
	var c SourceChange
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeSource(f.ctx, c); err != nil {
		t.Fatal(err)
	}
	now, _ := f.lib.Title(f.ctx, ti.ID)
	if got := f.placed(t, now); got != "a - S01E03.mkv=S03E01" {
		t.Errorf("placed %s", got)
	}
}

func TestSourceChangeRefusesAnUnlinkedLookalike(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.episodes[tvdb("8001")] = seasons(run("t", 1, 16, date(2020, 1, 1))...)
	for _, id := range []metadata.ID{tvdb("8001"), tmdb("8801")} {
		k := f.meta.titles[nsKey{metadata.Series, id}]
		k.IDs = nil
		f.meta.titles[nsKey{metadata.Series, id}] = k
	}
	ti := *f.mustAdopt(t, f.tv, "Winter Letter {tvdb-8001}", tvdb("8001"), "x - S01E01.mkv").Title
	_, err := f.svc.PreviewSource(f.ctx, ti.ID, tmdb("8801"), "")
	wantRefused(t, err, "nothing says that's the same title")
}

func TestSourceChangeQueueFailureKeepsOriginalFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.splitTitle(t, "Season 01/a - S01E01.mkv")
	pv := f.plan(t, ti, tmdb("6600"))
	failed := errors.New("cannot queue")
	err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tmdb("6600"), Token: pv.Token, Renamed: func(ctx context.Context, tx bun.Tx, old, next Title) error {
		if old.Path != pv.Folder || next.Path != pv.NewFolder || old.Path == next.Path {
			t.Fatal(old.Path, next.Path)
		}
		var stored string
		if err := tx.NewRaw("SELECT path FROM titles WHERE id=?", ti.ID).Scan(ctx, &stored); err != nil || stored != next.Path {
			t.Fatal(stored, err)
		}
		return failed
	}})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	got, err := f.svc.Store().Title(f.ctx, ti.ID)
	if err != nil || got.Path != pv.Folder || got.Source() != ti.Source() {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(pv.Folder); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pv.NewFolder); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
