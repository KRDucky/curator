package library

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

// Changing a series' metadata source to an anime entry, which is one season,
// and back (Ian, 2027-01-01).

func (f *evidenceFixture) counts(id string, n int) {
	k := nsKey{metadata.Series, anilist(id)}
	m := f.meta.titles[k]
	m.EpisodeCount = n
	f.meta.titles[k] = m
}

// link makes the lists' IDs of an AniList entry known to its item.
func (f *evidenceFixture) link(t *testing.T, id metadata.ID) {
	t.Helper()
	if _, _, err := f.meta.Get(f.ctx, metadata.Series, id); err != nil {
		t.Fatal(err)
	}
}

func (f *evidenceFixture) changeTo(t *testing.T, ti Title, to metadata.ID) SourcePlan {
	t.Helper()
	p, err := f.svc.PreviewSource(f.ctx, ti.ID, to, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: to, Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *evidenceFixture) refused(t *testing.T, ti uuid.UUID, to metadata.ID, episodes bool, want string) {
	t.Helper()
	preview := f.svc.PreviewSource
	if episodes {
		preview = f.svc.PreviewEpisodeSource
	}
	_, err := preview(f.ctx, ti, to, "")
	if r, ok := IsRefused(err); !ok || !strings.Contains(r.Reason, want) {
		t.Errorf("%v; want a refusal with %q", err, want)
	}
}

func TestSourceChangeToAniListChangesTheTag(t *testing.T) {
	f := newEvidenceFixture(t)
	f.counts("1400", 4)
	ti := *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), "x - S01E01.mkv", "x - S01E02.mkv", "x - S02E01.mkv").Title
	f.link(t, anilist("1400"))
	p := f.changeTo(t, ti, anilist("1400"))
	now := f.title(t, ti.ID)
	want := filepath.Join(f.anime, "Split Show TV (2018) [anilist-1400]")
	if now.Source() != anilist("1400") || now.EpisodeProvider != "" || now.Path != want || p.NewFolder != want {
		t.Errorf("%+v", now)
	}
	if _, err := os.Stat(filepath.Join(want, "x - S02E01.mkv")); err != nil {
		t.Error(err)
	}
	// The entry is season 1. The file of season 2 keeps its number and its title.
	placed := "x - S01E01.mkv=S01E01|x - S01E02.mkv=S01E02|x - S02E01.mkv=S02E01"
	if got := f.placed(t, now); got != placed {
		t.Error(got)
	}
	if got := f.codes(t, now); got != "S01E01+ S01E02+ S01E03+ S01E04+ S02E01?+" {
		t.Error(got)
	}
	// What keeps an AniList title up to date leaves that as it is.
	if _, _, err := f.svc.syncAniList(f.ctx, now); err != nil {
		t.Fatal(err)
	}
	if got := f.placed(t, now); got != placed {
		t.Error("after a sync: ", got)
	}
	// And back, with the tag.
	f.changeTo(t, now, tvdb("6000"))
	now = f.title(t, ti.ID)
	if now.Path != ti.Path || now.Source() != tvdb("6000") {
		t.Errorf("%+v", now)
	}
	if got := f.placed(t, now); got != placed {
		t.Error("back at TVDB: ", got)
	}
}

func TestEpisodeSourceGoesBackToAniList(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv", "a - S01E03.mkv", "a - S02E01.mkv")
	f.counts("1400", 4)
	before := f.placed(t, ti)
	f.takeEpisodes(t, ti, tvdb("6000"))
	p := f.takeEpisodes(t, f.title(t, ti.ID), anilist("1400"))
	now := f.title(t, ti.ID)
	if now.EpisodeProvider != "" || now.Path != ti.Path || now.Name != ti.Name {
		t.Errorf("%+v", now)
	}
	if got := f.placed(t, now); got != before {
		t.Errorf("%s; before %s", got, before)
	}
	if len(p.Notes) == 0 || !strings.Contains(strings.Join(p.Notes, " "), "1 monitored episode") {
		t.Errorf("notes %q don't say that S02E02 goes", p.Notes)
	}
	for _, m := range p.Files {
		if m.Outcome != MoveUnchanged {
			t.Errorf("%+v", m)
		}
	}
}

// Part 2 counts from 1, and TVDB has it as episodes 3 and 4.
func TestSourceChangeToTheSecondCour(t *testing.T) {
	f := newEvidenceFixture(t)
	f.counts("1401", 2)
	ti := *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), "x - S01E01.mkv", "x - S01E03.mkv", "x - S01E04.mkv").Title
	f.link(t, anilist("1401"))
	p := f.changeTo(t, ti, anilist("1401"))
	if got := f.placed(t, f.title(t, ti.ID)); got != "x - S01E01.mkv=|x - S01E03.mkv=S01E01|x - S01E04.mkv=S01E02" {
		t.Error(got)
	}
	if p.Files[0].Outcome != MoveNeedsYou || p.Files[0].Reason == "" {
		t.Errorf("S01E01 isn't in that entry, and its number is taken: %+v", p.Files[0])
	}
}

func TestSourceChangeRefusesAnEntryOfOtherEpisodes(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.titles[nsKey{metadata.Series, anilist("1402")}] = metadata.Title{Name: "Split Show 2", Year: 2019, EpisodeCount: 2, Status: metadata.StatusEnded}
	ti := *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), "x - S01E01.mkv").Title
	f.link(t, anilist("1402"))
	f.refused(t, ti.ID, anilist("1402"), false, "none of this title's files")
	if f.title(t, ti.ID).Path != ti.Path {
		t.Error("the folder moved")
	}
}

func TestSourceChangeToAniListNeedsACount(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), "x - S01E01.mkv").Title
	f.link(t, anilist("1400"))
	f.refused(t, ti.ID, anilist("1400"), false, "how many episodes")
	// Only the title's own entry can number episodes apart from the details.
	f.counts("1400", 4)
	f.refused(t, ti.ID, anilist("1400"), true, "whole source")
}

func TestSourceChangeToAniDB(t *testing.T) {
	f := newEvidenceFixture(t)
	a := &fakeAniDB{anime: map[string]metadata.Title{}}
	f.svc.anidb = a
	ti := *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), "x - S01E01.mkv", "x - S02E02.mkv").Title
	f.link(t, anilist("1400"))
	a.asked = nil
	a.off = "it's switched off in Settings"
	f.refused(t, ti.ID, anidb("400"), false, "switched off")
	a.off = ""
	f.refused(t, ti.ID, anidb("400"), false, "queue")
	if len(a.asked) != 1 || !strings.HasPrefix(a.asked[0], "400 ") {
		t.Errorf("asked %q", a.asked)
	}
	eps := run("db", 1, 2, date(2018, 4, 1))
	a.anime["400"] = metadata.Title{Kind: metadata.Series, Source: metadata.AniDB, SourceID: "400", Name: "Split Show", Year: 2018, Seasons: seasons(eps...)}
	f.changeTo(t, ti, anidb("400"))
	now := f.title(t, ti.ID)
	if now.Source() != anidb("400") || filepath.Base(now.Path) != "Split Show TV (2018) [anidb-400]" || now.Name != "Split Show" {
		t.Errorf("%+v", now)
	}
	if got := f.placed(t, now); got != "x - S01E01.mkv=S01E01|x - S02E02.mkv=S02E02" {
		t.Error(got)
	}
	// A refresh uses what AniDB said, and the queue keeps it fresh.
	eps = run("db", 1, 3, date(2018, 4, 1))
	a.anime["400"] = metadata.Title{Kind: metadata.Series, Source: metadata.AniDB, SourceID: "400", Name: "Split Show", Year: 2018, Seasons: seasons(eps...)}
	if _, _, err := f.svc.Refresh(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.codes(t, now); got != "S01E01+ S01E02+ S01E03+ S02E02?+" {
		t.Error(got)
	}
	links, err := f.svc.AniDBLinks(f.ctx)
	if err != nil || len(links) != 1 || links[0].ID != anidb("400") {
		t.Errorf("links %v, %v", links, err)
	}
	if err := f.svc.AniDBAnswered(f.ctx, anidb("400")); err != nil {
		t.Fatal(err)
	}
	if n := f.queued(t, JobAniDBEpisodes); n != 1 {
		t.Errorf("%d jobs for the answer", n)
	}
}

// AniDB's details can be missing for a day or more. Neither that nor missing
// anime lists holds up what doesn't need them.
func TestAniDBTitleWithoutItsDetailsOrTheLists(t *testing.T) {
	f := newEvidenceFixture(t)
	a := &fakeAniDB{anime: map[string]metadata.Title{"400": {Kind: metadata.Series, Source: metadata.AniDB, SourceID: "400", Name: "Split Show", Year: 2018,
		Seasons: seasons(run("db", 1, 2, date(2018, 4, 1))...)}}}
	f.svc.anidb = a
	ti := *f.mustAdopt(t, f.anime, "Split Show TV (2018) [tvdbid-6000]", tvdb("6000"), "x - S01E01.mkv").Title
	f.link(t, anilist("1400"))
	f.changeTo(t, ti, anidb("400"))

	lists := f.svc.anime
	f.svc.anime = nil
	if links, err := f.svc.AniDBLinks(f.ctx); err != nil || len(links) != 1 || links[0].ID != anidb("400") {
		t.Errorf("links without the lists: %v, %v", links, err)
	}
	f.svc.anime = lists

	f.takeEpisodes(t, f.title(t, ti.ID), tvdb("6000"))
	delete(a.anime, "400")
	all := f.meta.episodes[tvdb("6000")]
	all = append(all[:len(all):len(all)], seasons(run("s3", 3, 1, now.AddDate(0, 0, -7))...)...)
	f.meta.episodes[tvdb("6000")] = all
	got := f.refresh(t, ti.ID)
	if c := f.codes(t, got); !strings.Contains(c, "S03E01") || got.SourceIssue != "" {
		t.Errorf("%s, %q", c, got.SourceWarning)
	}
	f.meta.episodes[tvdb("6000")] = nil
	if got := f.refresh(t, ti.ID); got.SourceIssue != IssueEpisodes {
		t.Errorf("the lost list wasn't noticed: %q", got.SourceWarning)
	}
	f.meta.episodes[tvdb("6000")] = all
	if got := f.refresh(t, ti.ID); got.SourceIssue != "" || got.SourceWarning != "" {
		t.Errorf("the old warning stayed: %q", got.SourceWarning)
	}
}
