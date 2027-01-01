package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

// split adds Split Show from AniList, as before its links were known. Its entry is only the first two
// episodes of TVDB's list.
func (f *evidenceFixture) split(t *testing.T, files ...string) Title {
	t.Helper()
	id := anilist("1400")
	m := f.meta.titles[nsKey{metadata.Series, id}]
	m.EpisodeCount = 2
	f.meta.titles[nsKey{metadata.Series, id}] = m
	return f.fromAniList(t, id, "Split Show (2018) [anilist-1400]", files...)
}

func (f *evidenceFixture) fromAniList(t *testing.T, id metadata.ID, folder string, files ...string) Title {
	t.Helper()
	item, m, err := f.meta.Get(f.ctx, metadata.Series, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.anime, folder)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: item, Source: id, Name: m.Name, Year: m.Year, Path: dir, Track: TrackAll, Existing: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RescanTitle(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	return ti
}

func (f *evidenceFixture) title(t *testing.T, id uuid.UUID) Title {
	t.Helper()
	ti, err := f.lib.Title(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return ti
}

func (f *evidenceFixture) takeEpisodes(t *testing.T, ti Title, to metadata.ID) SourcePlan {
	t.Helper()
	p, err := f.svc.PreviewEpisodeSource(f.ctx, ti.ID, to, "")
	if err != nil {
		t.Fatal(err)
	}
	if now := f.title(t, ti.ID); now.EpisodeSource() != ti.EpisodeSource() {
		t.Fatal("the preview changed the title")
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: to, Episodes: true, Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *evidenceFixture) queuedRescans(t *testing.T) int {
	t.Helper()
	n, err := f.db.Bun.NewSelect().Table("jobs").Where("kind = ?", JobRescanTitle).Count(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return int(n)
}

func (f *evidenceFixture) prefer(t *testing.T, lib metadata.Library, p ...metadata.Provider) {
	t.Helper()
	if err := metadata.NewStore(f.db).SetEpisodeProviders(f.ctx, lib, p); err != nil {
		t.Fatal(err)
	}
}

func TestEpisodeSourceKeepsNameFolderAndTag(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv", "a - S01E02.mkv", "a - S02E01.mkv")
	p := f.takeEpisodes(t, ti, tvdb("6000"))
	if p.NewFolder != p.Folder || p.Name != ti.Name {
		t.Errorf("the preview changes more than episodes: %+v", p)
	}
	now := f.title(t, ti.ID)
	if now.Source() != ti.Source() || now.EpisodeSource() != tvdb("6000") || now.Name != ti.Name || now.Year != ti.Year || now.Path != ti.Path {
		t.Errorf("%+v", now)
	}
	if _, err := os.Stat(filepath.Join(ti.Path, "a - S01E01.mkv")); err != nil {
		t.Error(err)
	}
	if got := f.placed(t, now); got != "a - S01E01.mkv=S01E01|a - S01E02.mkv=S01E02|a - S02E01.mkv=S02E01" {
		t.Error(got)
	}
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil || len(eps) != 7 {
		t.Fatalf("%d episodes, %v", len(eps), err)
	}
	for _, e := range eps {
		if e.Season == 2 && !e.Tracked {
			t.Errorf("%s isn't tracked, and the title has a file of its season", e.Code())
		}
		if e.Pending || e.SourceID == "" {
			t.Errorf("%s isn't TVDB's", e.Code())
		}
	}
	// A refresh keeps both sources.
	if _, _, err := f.svc.Refresh(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	if now := f.title(t, ti.ID); now.Name != ti.Name || now.EpisodeSource() != tvdb("6000") {
		t.Errorf("after a refresh: %+v", now)
	}
	if eps, err := f.lib.Episodes(f.ctx, ti.ID); err != nil || len(eps) != 7 {
		t.Errorf("after a refresh: %d episodes, %v", len(eps), err)
	}
}

// A later season is an entry of its own at AniList, counted from 1. Its files
// belong to that season at TVDB, whatever number they had here.
func TestEpisodeSourcePutsALaterEntryOnItsSeason(t *testing.T) {
	for _, numberedAsAtTVDB := range []bool{false, true} {
		t.Run(fmt.Sprint(numberedAsAtTVDB), func(t *testing.T) { laterEntry(t, numberedAsAtTVDB) })
	}
}

func laterEntry(t *testing.T, numberedAsAtTVDB bool) {
	f := newEvidenceFixture(t)
	id := anilist("1402")
	f.meta.titles[nsKey{metadata.Series, id}] = metadata.Title{Name: "Split Show 2", Year: 2019, Status: metadata.StatusEnded, EpisodeCount: 2}
	file := "b - S01E0%d.mkv"
	if numberedAsAtTVDB {
		file = "b - S02E0%d.mkv"
	}
	one, two := fmt.Sprintf(file, 1), fmt.Sprintf(file, 2)
	ti := f.fromAniList(t, id, "Split Show 2 (2019) [anilist-1402]", one, two)
	p := f.takeEpisodes(t, ti, tvdb("6000"))
	if got := f.placed(t, f.title(t, ti.ID)); got != one+"=S02E01|"+two+"=S02E02" {
		t.Errorf("%s (%+v)", got, p.Files)
	}
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range eps {
		if want := e.Season == 2; e.Tracked != want {
			t.Errorf("%s tracked: %v, want %v", e.Code(), e.Tracked, want)
		}
	}
}

// The folder's tag names the title's source, which doesn't change.
func TestEpisodeSourceLeavesAnotherProvidersTag(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020) [tmdb-8801]", tmdb("8801"), "x - S01E01.mkv").Title
	f.meta.episodes[tvdb("8001")] = seasons(run("t", 1, 16, date(2020, 1, 1))...)
	if p := f.takeEpisodes(t, ti, tvdb("8001")); p.NewFolder != ti.Path || p.Name != ti.Name {
		t.Errorf("the preview shows another folder or name: %+v", p)
	}
	if n := f.queuedRescans(t); n != 1 {
		t.Errorf("%d rescans queued", n)
	}
	now := f.title(t, ti.ID)
	if now.Path != ti.Path || now.Source() != tmdb("8801") || now.EpisodeSource() != tvdb("8001") {
		t.Errorf("%+v", now)
	}
	if _, err := os.Stat(filepath.Join(ti.Path, "x - S01E01.mkv")); err != nil {
		t.Error(err)
	}
	// And back to the title's own source.
	f.takeEpisodes(t, now, tmdb("8801"))
	if now := f.title(t, ti.ID); now.EpisodeProvider != "" || now.Path != ti.Path {
		t.Errorf("%+v", now)
	}
}

func TestEpisodeSourceHasToBeLinked(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv")
	for _, to := range []metadata.ID{tvdb("7900"), anilist("1401"), ti.Source()} {
		if _, err := f.svc.PreviewEpisodeSource(f.ctx, ti.ID, to, ""); err == nil {
			t.Errorf("%s was accepted", to)
		} else if _, ok := IsRefused(err); !ok {
			t.Errorf("%s: %v", to, err)
		}
	}
	p, err := f.svc.PreviewEpisodeSource(f.ctx, ti.ID, tvdb("6000"), "")
	if err != nil {
		t.Fatal(err)
	}
	// The token is for the episodes alone, not for the whole source.
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tvdb("6000"), Token: p.Token}); err == nil {
		t.Error("a preview of the episodes changed the whole source")
	}
}

func TestEpisodeSourceTracksNoSeasonTheTitleHasNothingOf(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv")
	p := f.takeEpisodes(t, ti, tvdb("6000"))
	if !strings.Contains(strings.Join(p.Notes, " "), "2 aired episodes") {
		t.Errorf("notes: %q", p.Notes)
	}
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range eps {
		if want := e.Season == 1; e.Tracked != want {
			t.Errorf("%s tracked: %v, want %v", e.Code(), e.Tracked, want)
		}
	}
}

func TestNewTitlesFollowTheLibrarysEpisodeSource(t *testing.T) {
	f := newEvidenceFixture(t)
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB, metadata.TMDB)
	ti := *f.mustAdopt(t, f.anime, "Split Show (2018) [anilist-1400]", anilist("1400"), "a - S01E01.mkv", "a - S02E01.mkv").Title
	if ti.EpisodeSource() != tvdb("6000") || filepath.Base(ti.Path) != "Split Show (2018) [anilist-1400]" {
		t.Errorf("%+v", ti)
	}
	if got := f.placed(t, ti); got != "a - S01E01.mkv=S01E01|a - S02E01.mkv=S02E01" {
		t.Error(got)
	}
	// Not linked to either: its own source numbers it.
	other := *f.mustAdopt(t, f.anime, "Nowhere Anime (2011)", anilist("1950"), "b - S01E01.mkv").Title
	if other.EpisodeProvider != "" {
		t.Errorf("%+v", other)
	}
}

func TestEpisodeSourceFallsBackWhenTheFirstListsNothing(t *testing.T) {
	f := newEvidenceFixture(t)
	f.prefer(t, metadata.LibraryTV, metadata.TVDB, metadata.TMDB)
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020) [tmdb-8801]", tmdb("8801"), "x - S01E01.mkv").Title
	if ti.Source() != tmdb("8801") || ti.EpisodeProvider != "" {
		t.Errorf("TVDB has no episodes for it: %+v", ti)
	}
}

func TestLibraryEpisodePreviewAppliesOnlySureTitles(t *testing.T) {
	f := newEvidenceFixture(t)
	sure := f.split(t, "a - S01E01.mkv", "a - S01E02.mkv")
	unlinked := *f.mustAdopt(t, f.anime, "Nowhere Anime (2011)", anilist("1950"), "b - S01E01.mkv").Title
	if _, err := f.svc.ReviewLibraryEpisodes(f.ctx, metadata.LibraryAnime); err == nil {
		t.Error("previewed without a chosen source")
	}
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB)
	if now := f.title(t, sure.ID); now.EpisodeProvider != "" {
		t.Fatal("saving the choice changed a title")
	}
	n, err := f.svc.ReviewLibraryEpisodes(f.ctx, metadata.LibraryAnime)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	states := func() map[uuid.UUID]EpisodeReview {
		list, err := f.lib.EpisodeReviews(f.ctx, metadata.LibraryAnime)
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]EpisodeReview{}
		for _, r := range list {
			out[r.Title] = r
		}
		return out
	}
	if got := states(); got[sure.ID].State != ReviewWaiting {
		t.Errorf("%+v", got)
	}
	if _, err := f.svc.ApplyLibraryEpisodes(f.ctx, metadata.LibraryAnime); err == nil {
		t.Error("applied before anything was previewed")
	}
	for _, id := range []uuid.UUID{sure.ID, unlinked.ID} {
		if err := f.svc.reviewEpisodes(f.ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	got := states()
	if r := got[sure.ID]; r.State != ReviewReady || r.Files != 2 || r.NeedsYou != 0 || r.Provider != "tvdb" {
		t.Errorf("%+v", r)
	}
	if r := got[unlinked.ID]; r.State != ReviewNeedsYou || r.Reason == "" {
		t.Errorf("%+v", r)
	}
	if now := f.title(t, sure.ID); now.EpisodeProvider != "" {
		t.Fatal("the preview changed a title")
	}
	if n, err := f.svc.ApplyLibraryEpisodes(f.ctx, metadata.LibraryAnime); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := f.svc.ReviewLibraryEpisodes(f.ctx, metadata.LibraryAnime); err == nil {
		t.Error("a new preview started while the last is being applied")
	}
	if err := f.svc.applyEpisodeReview(f.ctx, sure.ID); err != nil {
		t.Fatal(err)
	}
	// Stopped after the change, before it was recorded: running it again is fine.
	if _, err := f.db.Bun.NewRaw("UPDATE episode_source_reviews SET state = 'applying' WHERE title_id = ?", sure.ID).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.applyEpisodeReview(f.ctx, sure.ID); err != nil {
		t.Fatal(err)
	}
	if r := states()[sure.ID]; r.State != ReviewApplied {
		t.Errorf("%+v", r)
	}
	if now := f.title(t, sure.ID); now.EpisodeSource() != tvdb("6000") {
		t.Errorf("%+v", now)
	}
	if now := f.title(t, unlinked.ID); now.EpisodeProvider != "" {
		t.Error("a title with an open question was changed")
	}
}

func TestLibraryEpisodeApplyLeavesTitlesWithAnUnplacedFile(t *testing.T) {
	f := newEvidenceFixture(t)
	id := anilist("1400")
	m := f.meta.titles[nsKey{metadata.Series, id}]
	m.EpisodeCount = 6 // TVDB's season has four
	f.meta.titles[nsKey{metadata.Series, id}] = m
	ti := f.fromAniList(t, id, "Split Show (2018) [anilist-1400]", "a - S01E01.mkv", "a - S01E06.mkv")
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB)
	if _, err := f.svc.ReviewLibraryEpisodes(f.ctx, metadata.LibraryAnime); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.reviewEpisodes(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	list, err := f.lib.EpisodeReviews(f.ctx, metadata.LibraryAnime)
	if err != nil || len(list) != 1 || list[0].State != ReviewNeedsYou || list[0].NeedsYou != 1 || list[0].Files != 2 || list[0].Reason == "" {
		t.Errorf("%+v, %v", list, err)
	}
	if n, err := f.svc.ApplyLibraryEpisodes(f.ctx, metadata.LibraryAnime); err == nil {
		t.Errorf("%d titles applied", n)
	}
}

func TestLibraryEpisodeApplyRefusesATitleChangedSinceThePreview(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv")
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB)
	if _, err := f.svc.ReviewLibraryEpisodes(f.ctx, metadata.LibraryAnime); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.reviewEpisodes(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ApplyLibraryEpisodes(f.ctx, metadata.LibraryAnime); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Bun.NewRaw("DELETE FROM episode_files WHERE title_id = ?", ti.ID).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.applyEpisodeReview(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	list, err := f.lib.EpisodeReviews(f.ctx, metadata.LibraryAnime)
	if err != nil || len(list) != 1 || list[0].State != ReviewNeedsYou || !strings.Contains(list[0].Reason, "changed since the preview") {
		t.Errorf("%+v, %v", list, err)
	}
	if now := f.title(t, ti.ID); now.EpisodeProvider != "" {
		t.Error("it was changed all the same")
	}
}

// Until the files of a folder that was there already are read, nothing says
// which episodes they are.
func TestSourceStaysUntilTheFolderIsRead(t *testing.T) {
	f := newEvidenceFixture(t)
	dir := filepath.Join(f.anime, "Split Show (2018) [anilist-1400]")
	touch(t, dir, "a - S01E01.mkv")
	item, m, err := f.meta.Get(f.ctx, metadata.Series, anilist("1400"))
	if err != nil {
		t.Fatal(err)
	}
	ti, err := f.lib.AddTitle(f.ctx, NewTitle{Library: metadata.LibraryAnime, Item: item, Source: anilist("1400"), Name: m.Name, Year: m.Year, Path: dir, Track: TrackFuture, Existing: true})
	if err != nil {
		t.Fatal(err)
	}
	for what, preview := range map[string]func(context.Context, uuid.UUID, metadata.ID, string) (SourcePlan, error){
		"source": f.svc.PreviewSource, "episodes": f.svc.PreviewEpisodeSource,
	} {
		if _, err := preview(f.ctx, ti.ID, tvdb("6000"), ""); err == nil || !strings.Contains(err.Error(), "rescan") {
			t.Errorf("%s: %v", what, err)
		}
		err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tvdb("6000"), Episodes: what == "episodes", Token: "x"})
		if _, ok := IsRefused(err); !ok || !strings.Contains(err.Error(), "rescan") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if now := f.title(t, ti.ID); now.Source() != ti.Source() || now.EpisodeSource() != ti.EpisodeSource() || now.Path != dir {
		t.Errorf("%+v", now)
	}
	if _, err := f.svc.RescanTitle(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	f.takeEpisodes(t, ti, tvdb("6000"))
	if now := f.title(t, ti.ID); now.EpisodeSource() != tvdb("6000") {
		t.Errorf("%+v", now)
	}
}

// Only AniList's numbering waits for the files, not its details.
func TestEpisodesFromElsewhereDontWaitForTheFolder(t *testing.T) {
	f := newEvidenceFixture(t)
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB)
	ti := *f.mustAdopt(t, f.anime, "Split Show (2018) [anilist-1400]", anilist("1400"), "a - S01E01.mkv").Title
	if n, err := f.db.Bun.NewSelect().Table("late_episodes").Where("title_id = ?", ti.ID).Count(f.ctx); err != nil || n != 0 {
		t.Errorf("%d waiting, %v", n, err)
	}
	if _, err := f.svc.PreviewSource(f.ctx, ti.ID, tvdb("6000"), ""); err != nil {
		t.Error(err)
	}
}

// What the user wanted tracked before there was a list counts for the first
// one, also when the whole source changes.
func TestSourceChangeUsesTheTrackChoice(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.episodes[tvdb("6000")] = append(f.meta.episodes[tvdb("6000")], seasons(run("s3", 3, 1, now.AddDate(0, 0, 7))...)...)
	ti := f.fromAniList(t, anilist("1400"), "Split Show (2018) [anilist-1400]")
	if f.codes(t, ti) != "" {
		t.Fatal(f.codes(t, ti))
	}
	if _, err := f.db.Bun.NewRaw("INSERT INTO late_episodes (title_id, track) VALUES (?0, ?1) ON CONFLICT (title_id) DO UPDATE SET track = ?1", ti.ID, string(TrackFuture)).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.PreviewSource(f.ctx, ti.ID, tvdb("6000"), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ChangeSource(f.ctx, SourceChange{Title: ti.ID, To: tvdb("6000"), Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	if got := f.codes(t, f.title(t, ti.ID)); strings.Count(got, "+") != 1 || !strings.Contains(got, "S03E01+") {
		t.Errorf("only the episode to come should be tracked: %s", got)
	}
	if n, err := f.db.Bun.NewSelect().Table("late_episodes").Where("title_id = ?", ti.ID).Count(f.ctx); err != nil || n != 0 {
		t.Errorf("%d choices left, %v", n, err)
	}
}

func (f *evidenceFixture) tvRoot(t *testing.T) uuid.UUID {
	t.Helper()
	rfs, err := f.lib.RootFolders(f.ctx, metadata.LibraryTV)
	if err != nil || len(rfs) == 0 {
		t.Fatal(rfs, err)
	}
	return rfs[0].ID
}

// The title's own source is one of the library's choices, but lists nothing:
// the next choice is tried. Not if it only couldn't be asked.
func TestEpisodeSourceFallsBackFromTheTitlesOwn(t *testing.T) {
	for _, down := range []bool{false, true} {
		f := newEvidenceFixture(t)
		f.prefer(t, metadata.LibraryTV, metadata.TVDB, metadata.TMDB)
		if down {
			f.meta.epErr = map[metadata.ID]error{tvdb("8001"): errors.New("TVDB is down")}
		}
		r, err := f.svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tvdb("8001"), RootFolder: f.tvRoot(t)})
		if err != nil {
			t.Fatal(err)
		}
		want := tmdb("8801")
		if down {
			want = tvdb("8001")
		}
		if r.Title.Source() != tvdb("8001") || r.Title.EpisodeSource() != want {
			t.Errorf("down %v: %+v", down, r.Title)
		}
	}
}

func TestEpisodeSourceSaysWhyAProviderWasntAsked(t *testing.T) {
	f := newEvidenceFixture(t)
	f.prefer(t, metadata.LibraryTV, metadata.TVDB, metadata.TMDB)
	f.meta.epErr = map[metadata.ID]error{tvdb("8001"): errors.New("TVDB is down")}
	r, err := f.svc.Add(f.ctx, AddRequest{Library: metadata.LibraryTV, ID: tmdb("8801"), RootFolder: f.tvRoot(t)})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Notes, "\n"); !strings.Contains(got, "TVDB is down") || strings.Contains(got, "lists no episodes") {
		t.Errorf("%q", got)
	}
}

// A lookup that fails once must not move a title to another provider.
func TestAddStopsAtAFailedLookup(t *testing.T) {
	f := newEvidenceFixture(t)
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB)
	rfs, err := f.lib.RootFolders(f.ctx, metadata.LibraryAnime)
	if err != nil {
		t.Fatal(err)
	}
	f.meta.once = errors.New("AniList is busy")
	r, err := f.svc.Add(f.ctx, AddRequest{Library: metadata.LibraryAnime, ID: anilist("1400"), RootFolder: rfs[0].ID})
	if err == nil || !strings.Contains(err.Error(), "AniList is busy") {
		t.Errorf("%+v, %v", r.Title, err)
	}
}

// A new preview while a title of the last one is being looked at: the old
// answer isn't used, and the title is looked at again.
func TestLibraryEpisodePreviewAnew(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := f.split(t, "a - S01E01.mkv")
	f.prefer(t, metadata.LibraryAnime, metadata.TVDB)
	start := func() {
		t.Helper()
		if _, err := f.svc.ReviewLibraryEpisodes(f.ctx, metadata.LibraryAnime); err != nil {
			t.Fatal(err)
		}
	}
	review := func() EpisodeReview {
		t.Helper()
		list, err := f.lib.EpisodeReviews(f.ctx, metadata.LibraryAnime)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		return list[0]
	}
	start()
	if _, err := f.db.Bun.NewRaw("UPDATE jobs SET state = 'running', lease_until = now() + interval '1 hour' WHERE kind = ?", JobEpisodeReview).Exec(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.meta.onList = func(metadata.ID) {
		f.meta.onList = nil
		f.prefer(t, metadata.LibraryAnime, metadata.TMDB)
		start()
	}
	if err := f.svc.reviewEpisodes(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	if r := review(); r.State != ReviewWaiting {
		t.Errorf("the old preview's answer: %+v", r)
	}
	if n, err := f.db.Bun.NewSelect().Table("jobs").Where("kind = ? AND state = 'pending'", JobEpisodeReview).Count(f.ctx); err != nil || n != 1 {
		t.Errorf("%d jobs for the new preview; %v", n, err)
	}
	if err := f.svc.reviewEpisodes(f.ctx, ti.ID); err != nil {
		t.Fatal(err)
	}
	if r := review(); r.State == ReviewWaiting || r.Provider == "tvdb" {
		t.Errorf("%+v", r)
	}
}

func TestBetterEpisodeSourceNote(t *testing.T) {
	f := newEvidenceFixture(t)
	ti := *f.mustAdopt(t, f.tv, "Winter Letter (2020) [tmdb-8801]", tmdb("8801"), "x - S01E01.mkv").Title
	for _, separate := range []bool{false, true} {
		got := betterSourceText(ti, tvdb("8001"), nil)
		want := "preview the change of metadata source first"
		if separate {
			want = "preview the change of its episode source first"
		}
		if !strings.HasSuffix(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
		ti.EpisodeProvider, ti.EpisodeID = metadata.TVDB, "8002"
	}
}
