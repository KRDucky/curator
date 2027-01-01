package library

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
)

// A provider that drops a series, or empties its list, never takes episodes
// away by itself (Ian, 2027-01-01).

func (f *evidenceFixture) refresh(t *testing.T, id uuid.UUID) Title {
	t.Helper()
	if err := f.svc.refreshTitle(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	return f.title(t, id)
}

// drop does what the metadata service does when a provider answers 404.
func (f *evidenceFixture) drop(t *testing.T, id metadata.ID) {
	t.Helper()
	if _, err := f.db.Bun.NewRaw("INSERT INTO metadata_dropped (provider, kind, provider_id, reason, noticed_at) VALUES (?, 'series', ?, ?, now())",
		string(id.Provider), id.Value, id.Provider.Name()+" no longer has series "+id.Value).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func (f *evidenceFixture) tvShow(t *testing.T, files ...string) Title {
	t.Helper()
	return *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), files...).Title
}

func TestRefreshAddsNewEpisodes(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.tvShow(t, "x - S01E01.mkv")
	f.meta.episodes[tvdb("6000")] = append(f.meta.episodes[tvdb("6000")], seasons(run("s3", 3, 2, now.AddDate(0, 0, -7))...)...)
	got := f.refresh(t, ti.ID)
	if c := f.codes(t, got); !strings.Contains(c, "S03E01+ S03E02+") {
		t.Error(c)
	}
	if got.SourceIssue != "" || got.SourceWarning != "" {
		t.Errorf("%+v", got)
	}
}

func TestRefreshKeepsEpisodesWhenTheListIsLost(t *testing.T) {
	one := run("s1", 1, 4, date(2018, 4, 1))
	for name, list := range map[string][]metadata.Season{
		"empty":              nil,
		"no season 2":        seasons(one...),
		"most of it missing": seasons(append(one[:1:1], run("s2", 2, 1, date(2019, 4, 1))...)...),
	} {
		t.Run(name, func(t *testing.T) {
			f := newEvidenceFixture(t)
			ti := f.tvShow(t, "x - S01E01.mkv")
			before, all := f.codes(t, ti), f.meta.episodes[tvdb("6000")]
			f.meta.episodes[tvdb("6000")] = list
			got := f.refresh(t, ti.ID)
			if c := f.codes(t, got); c != before {
				t.Errorf("%s; before %s", c, before)
			}
			if got.SourceIssue != IssueEpisodes || !strings.Contains(got.SourceWarning, "TVDB") {
				t.Errorf("%q %q", got.SourceIssue, got.SourceWarning)
			}
			// It's over when the list is back.
			f.meta.episodes[tvdb("6000")] = all
			if got := f.refresh(t, ti.ID); got.SourceIssue != "" || got.SourceWarning != "" {
				t.Errorf("%q %q", got.SourceIssue, got.SourceWarning)
			}
		})
	}
}

func TestRefreshTakesASmallCorrection(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.tvShow(t, "x - S01E01.mkv")
	// S01E04 was a mistake, and season 2 became episodes 4 and 5.
	eps := append(run("s1", 1, 3, date(2018, 4, 1)), run("s2", 2, 2, date(2019, 4, 1))...)
	eps[3].Season, eps[3].Number, eps[4].Season, eps[4].Number = 1, 4, 1, 5
	f.meta.episodes[tvdb("6000")] = seasons(eps...)
	got := f.refresh(t, ti.ID)
	if c := f.codes(t, got); got.SourceIssue != "" || c != "S01E01+ S01E02+ S01E03+ S01E04+ S01E05+" {
		t.Errorf("%s, %q", c, got.SourceWarning)
	}
}

func TestAcceptEpisodeList(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.tvShow(t, "x - S02E01.mkv")
	f.meta.episodes[tvdb("6000")] = seasons(run("s1", 1, 4, date(2018, 4, 1))...)
	f.refresh(t, ti.ID)
	if err := f.svc.AcceptEpisodeList(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	got := f.title(t, ti.ID)
	// The episode with a file stays, as always.
	if c := f.codes(t, got); got.SourceIssue != "" || c != "S01E01+ S01E02+ S01E03+ S01E04+ S02E01+" {
		t.Errorf("%s, %q", c, got.SourceWarning)
	}
	if got := f.refresh(t, ti.ID); got.SourceIssue != "" {
		t.Errorf("the accepted list is flagged again: %q", got.SourceWarning)
	}
	f.meta.episodes[tvdb("6000")] = nil
	f.refresh(t, ti.ID)
	if r, ok := IsRefused(f.svc.AcceptEpisodeList(f.ctx, ti.ID)); !ok || r.Reason == "" {
		t.Error("an empty list was accepted")
	}
}

func TestRefreshFlagsADroppedTitle(t *testing.T) {
	f := newEvidenceFixture(t)
	f.counts("1400", 4)
	ti := f.tvShow(t, "x - S01E01.mkv")
	f.link(t, anilist("1400"))
	before := f.codes(t, ti)
	// TVDB answers 404, and nothing stored is left.
	f.drop(t, tvdb("6000"))
	delete(f.meta.titles, nsKey{metadata.Series, tvdb("6000")})
	delete(f.meta.episodes, tvdb("6000"))
	got := f.refresh(t, ti.ID)
	if got.SourceIssue != IssueDropped || !strings.Contains(got.SourceWarning, "TVDB no longer has this title") || f.codes(t, got) != before {
		t.Errorf("%q %q %s", got.SourceIssue, got.SourceWarning, f.codes(t, got))
	}
	// Another provider can still take over, and that settles it.
	f.changeTo(t, got, anilist("1400"))
	if got = f.title(t, ti.ID); got.SourceIssue != "" || got.SourceWarning != "" || got.Source() != anilist("1400") {
		t.Errorf("%+v", got)
	}
	if got := f.refresh(t, ti.ID); got.SourceIssue != "" {
		t.Errorf("%q", got.SourceWarning)
	}
}

func TestRefreshFlagsADroppedEpisodeSource(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv")
	f.counts("1400", 4)
	f.takeEpisodes(t, ti, tvdb("6000"))
	f.drop(t, tvdb("6000"))
	delete(f.meta.titles, nsKey{metadata.Series, tvdb("6000")})
	delete(f.meta.episodes, tvdb("6000"))
	got := f.refresh(t, ti.ID)
	if got.SourceIssue != IssueDropped {
		t.Errorf("%q %q", got.SourceIssue, got.SourceWarning)
	}
	f.takeEpisodes(t, got, anilist("1400"))
	if got = f.title(t, ti.ID); got.SourceIssue != "" || got.EpisodeProvider != "" {
		t.Errorf("%+v", got)
	}
}

func TestRecoveryWorksWithoutTheOldSource(t *testing.T) {
	f := newEvidenceFixture(t)
	id := anilist("1400")
	ti := f.fromAniList(t, id, "Split Show (2018) [anilist-1400]", "a - S01E01.mkv")
	f.drop(t, id)
	delete(f.meta.titles, nsKey{metadata.Series, id})
	r, err := f.svc.RecoverEpisodes(f.ctx, ti)
	if err != nil || r.Preview == nil || r.Preview.To != tvdb("6000") {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestRefreshJobsCoverEveryTitleOnce(t *testing.T) {
	f := newEvidenceFixture(t)
	f.tvShow(t, "x - S01E01.mkv")
	f.mustAdopt(t, f.anime, "Lost Anime (2010) [tvdbid-7900]", tvdb("7900"), "l - S01E01.mkv")
	for range 2 {
		if err := f.svc.queueRefreshes(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.queued(t, JobRefreshTitle); n != 2 {
		t.Errorf("%d jobs", n)
	}
}

// A refresh that finds nothing new writes nothing.
func TestRefreshWithoutNewsLeavesTheTitle(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.tvShow(t, "x - S01E01.mkv")
	first := f.refresh(t, ti.ID)
	time.Sleep(5 * time.Millisecond)
	if again := f.refresh(t, ti.ID); !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Error("the title was written again")
	}
}

// Other episodes don't bring back a dropped title.
func TestEpisodeChangeKeepsADroppedSourcesWarning(t *testing.T) {
	f := newEvidenceFixture(t)
	f.counts("1400", 4)
	ti := f.split(t, "a - S01E01.mkv")
	f.drop(t, anilist("1400"))
	before := f.refresh(t, ti.ID)
	if before.SourceIssue != IssueDropped {
		t.Fatalf("%+v", before)
	}
	f.takeEpisodes(t, before, tvdb("6000"))
	if got := f.title(t, ti.ID); got.SourceIssue != IssueDropped || got.SourceWarning != before.SourceWarning {
		t.Errorf("%q %q", got.SourceIssue, got.SourceWarning)
	}
}

// What a refresh noticed, or a change of source, while a list was being
// accepted isn't undone by it.
func TestAcceptingAListLeavesNewerNews(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.tvShow(t, "x - S01E01.mkv", "x - S02E01.mkv")
	all := f.meta.episodes[tvdb("6000")]
	f.meta.episodes[tvdb("6000")] = seasons(run("s1", 1, 4, date(2018, 4, 1))...)
	seen := f.refresh(t, ti.ID)
	if seen.SourceIssue != IssueEpisodes {
		t.Fatalf("%+v", seen)
	}
	set := func(issue SourceIssue, warning string) {
		t.Helper()
		if _, err := f.db.Bun.NewRaw("UPDATE titles SET source_issue = ?, source_warning = ? WHERE id = ?", string(issue), warning, ti.ID).Exec(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	set(IssueDropped, "newer")
	if err := f.svc.settled(f.ctx, seen); err != nil {
		t.Fatal(err)
	}
	if got := f.title(t, ti.ID); got.SourceIssue != IssueDropped || got.SourceWarning != "newer" {
		t.Errorf("%q %q", got.SourceIssue, got.SourceWarning)
	}
	set(seen.SourceIssue, seen.SourceWarning)
	if err := f.svc.settled(f.ctx, seen); err != nil || f.title(t, ti.ID).SourceIssue != "" {
		t.Errorf("%v, %+v", err, f.title(t, ti.ID))
	}

	f.meta.episodes[tvdb("6000")] = all
	f.counts("1400", 4)
	f.link(t, anilist("1400"))
	f.changeTo(t, ti, anilist("1400"))
	before := f.codes(t, ti)
	if _, ok := IsRefused(f.svc.takeList(f.ctx, seen, all)); !ok || f.codes(t, ti) != before {
		t.Errorf("TVDB's list was used for AniList: %s, before %s", f.codes(t, ti), before)
	}
}

// An entry is one season, whichever number it has.
func TestSourceChangeToALaterEntryTracksItsFirstSeason(t *testing.T) {
	if got := entryTrack(TrackFirstSeason, anilist("1400")); got != TrackAll {
		t.Error(got)
	}
	if got := entryTrack(TrackFirstSeason, tvdb("6000")); got != TrackFirstSeason {
		t.Error(got)
	}
	if got := entryTrack(TrackFuture, anilist("1400")); got != TrackFuture {
		t.Error(got)
	}
}

// A refresh that was still asking the old source doesn't bring its name back.
func TestRefreshLeavesANewSourcesName(t *testing.T) {
	for what, refresh := range map[string]func(*evidenceFixture, uuid.UUID) error{
		"daily":   func(f *evidenceFixture, id uuid.UUID) error { return f.svc.refreshTitle(f.ctx, id) },
		"by hand": func(f *evidenceFixture, id uuid.UUID) error { _, _, err := f.svc.Refresh(f.ctx, id); return err },
	} {
		t.Run(what, func(t *testing.T) {
			f := newEvidenceFixture(t)
			ti := f.tvShow(t, "x - S01E01.mkv")
			f.counts("1400", 4)
			f.link(t, anilist("1400"))
			f.meta.onGet = func(id metadata.ID) {
				if id == tvdb("6000") {
					f.meta.onGet = nil
					f.changeTo(t, ti, anilist("1400"))
				}
			}
			_ = refresh(f, ti.ID) // it may say that the source changed
			if now := f.title(t, ti.ID); now.Source() != anilist("1400") || now.Name != "Split Show" {
				t.Errorf("%s from %s", now.Name, now.Source())
			}
		})
	}
}

func TestRefreshWritesSidecarsWhenTheFilmsFail(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.tvShow(t, "x - S01E01.mkv")
	if err := f.lib.SetNFOSettings(f.ctx, metadata.LibraryAnime, NFOSettings{Read: true, AutoWrite: true, Detail: nfo.IdentificationOnly}); err != nil {
		t.Fatal(err)
	}
	before := f.queued(t, JobNFOExport)
	f.meta.episodes[tvdb("6000")] = append(f.meta.episodes[tvdb("6000")], seasons(run("s3", 3, 1, now.AddDate(0, 0, -7))...)...)
	if _, err := f.db.Bun.Exec("ALTER TABLE linked_films RENAME TO films_away"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.refreshTitle(f.ctx, ti.ID); err == nil {
		t.Error("the failure wasn't reported")
	}
	if n := f.queued(t, JobNFOExport) - before; n != 1 {
		t.Errorf("%d exports queued", n)
	}
}

func TestRefreshedNameStaysOnItsTitle(t *testing.T) {
	f := newFixture(t)
	a, b := f.series(t, "One", tvdb("1"), TrackAll), f.series(t, "Two", tvdb("2"), TrackAll)
	if err := f.lib.UpdateTitleInfo(f.ctx, a, metadata.Title{Name: "New", Year: 1999}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[uuid.UUID]string{a.ID: "New", b.ID: "Two"} {
		if got, err := f.lib.Title(f.ctx, id); err != nil || got.Name != want {
			t.Errorf("%s, want %s (%v)", got.Name, want, err)
		}
	}
}

func TestAnEmptyListLosesEveryKindOfEpisode(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	listed := []metadata.Episode{{Season: 1, Number: 1}}
	for name, c := range map[string]struct {
		have Episode
		in   []metadata.Episode
		lost bool
	}{
		"undated":                 {Episode{Season: 1, Number: 1}, nil, true},
		"upcoming":                {Episode{Season: 1, Number: 1, Aired: now.AddDate(0, 1, 0)}, nil, true},
		"special":                 {Episode{Season: 0, Number: 1, Aired: now.AddDate(-1, 0, 0)}, nil, true},
		"not from the list":       {Episode{Season: 1, Number: 1, Pending: true}, nil, false},
		"undated, others listed":  {Episode{Season: 1, Number: 2}, listed, false},
		"undated and still there": {Episode{Season: 1, Number: 1}, listed, false},
	} {
		if got := lostEpisodes([]Episode{c.have}, c.in, now); (got != "") != c.lost {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := lostEpisodes(nil, nil, now); got != "" {
		t.Errorf("nothing to lose: %q", got)
	}
}
