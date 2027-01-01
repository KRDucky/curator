package library

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// The regression scenarios of the identification follow-up: evidence from
// NFOs, folders, file names and providers has to agree, and a provider that
// lacks a series' episodes isn't the last word on it.

// Split Show is one TVDB season in two cours (AniDB 400 and 401) and a second
// season (402). Far Show is only placed at TMDB. Loose Show has no series ID.
const evidenceLists = `<?xml version="1.0" encoding="utf-8"?>
<anime-list>
  <anime anidbid="100" tvdbid="5000" defaulttvdbseason="1"><name>Show Two</name></anime>
  <anime anidbid="200" tvdbid="5000" defaulttvdbseason="2"><name>Show Two 2</name></anime>
  <anime anidbid="400" tvdbid="6000" defaulttvdbseason="1" tmdbtv="6600" tmdbseason="1"><name>Split Show</name></anime>
  <anime anidbid="401" tvdbid="6000" defaulttvdbseason="1" episodeoffset="2" tmdbtv="6600" tmdbseason="2"><name>Split Show Part 2</name></anime>
  <anime anidbid="402" tvdbid="6000" defaulttvdbseason="2" tmdbtv="6600" tmdbseason="3"><name>Split Show 2</name>
    <mapping-list><mapping anidbseason="0" tvdbseason="0">;1-1;</mapping></mapping-list></anime>
  <anime anidbid="500" tvdbid="movie" tmdbid="9500"><name>Paper Moon Film</name></anime>
</anime-list>`

const evidenceFribb = `[
  {"type":"TV","anidb_id":100,"anilist_id":1100,"mal_id":2100,"tvdb_id":5000},
  {"type":"TV","anidb_id":200,"anilist_id":1200,"mal_id":2200,"tvdb_id":5000},
  {"type":"TV","anidb_id":400,"anilist_id":1400,"mal_id":2400,"tvdb_id":6000},
  {"type":"TV","anidb_id":401,"anilist_id":1401,"mal_id":2401,"tvdb_id":6000},
  {"type":"TV","anidb_id":402,"anilist_id":1402,"mal_id":2402,"tvdb_id":6000},
  {"type":"MOVIE","anidb_id":500,"anilist_id":1500,"themoviedb_id":{"movie":[9500]}}]`

func anilist(v string) metadata.ID { return pid(metadata.AniList, v) }
func anidb(v string) metadata.ID   { return pid(metadata.AniDB, v) }

// run lists n episodes of a season, a week apart, with names of their own.
func run(prefix string, season, n int, from time.Time) []metadata.Episode {
	var out []metadata.Episode
	for i := 1; i <= n; i++ {
		e := ep(season, i, fmt.Sprintf("%s-%d-%d", prefix, season, i), from.AddDate(0, 0, 7*(i-1)))
		e.Name = fmt.Sprintf("Chapter %s", e.Aired.Format("Jan 2"))
		out = append(out, e)
	}
	return out
}

func date(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC) }

type evidenceFixture struct{ *identifyFixture }

func newEvidenceFixture(t *testing.T) *evidenceFixture {
	t.Helper()
	f := newIdentifyFixture(t)
	entries, err := animelists.ParseAnimeLists(strings.NewReader(evidenceLists))
	if err != nil {
		t.Fatal(err)
	}
	fribb, err := animelists.ParseFribb(strings.NewReader(evidenceFribb))
	if err != nil {
		t.Fatal(err)
	}
	ix := animelists.NewIndex(entries, fribb)
	m := f.meta
	m.ix = ix
	series, movie := metadata.Series, metadata.Movie
	add := func(kind metadata.Kind, id metadata.ID, name string, year int, ids ...metadata.ID) {
		m.titles[nsKey{kind, id}] = metadata.Title{Name: name, Year: year, IDs: ids, Status: metadata.StatusEnded}
		m.names[name] = append(m.names[name], result(id.Provider, id.Value, name, year, kind))
	}
	add(series, anilist("1100"), "Show Two Romaji", 2015)
	add(series, anilist("1400"), "Split Show", 2018)
	add(series, anilist("1401"), "Split Show Part 2", 2018)
	add(series, tvdb("6000"), "Split Show TV", 2018)
	add(series, tmdb("6600"), "Split Show TV", 2018)
	add(series, anilist("1900"), "Lost Anime", 2010) // the lists don't have it
	add(series, tvdb("7900"), "Lost Anime", 2010)
	add(series, anilist("1950"), "Nowhere Anime", 2011)
	add(movie, anilist("1500"), "Paper Moon Film", 2019)
	add(movie, tmdb("9500"), "Paper Moon Film", 2019)

	split := append(run("s1", 1, 4, date(2018, 4, 1)), run("s2", 2, 2, date(2019, 4, 1))...)
	for i := range split {
		split[i].Absolute = i + 1
	}
	special := ep(0, 1, "s0", date(2019, 6, 1))
	m.episodes[tvdb("6000")] = seasons(append(split, special)...)
	other := append(run("m1", 1, 2, date(2018, 4, 1)), run("m2", 2, 2, date(2018, 4, 15))...)
	m.episodes[tmdb("6600")] = seasons(append(other, run("m3", 3, 2, date(2019, 4, 1))...)...)
	m.episodes[tvdb("7900")] = seasons(run("l", 1, 2, date(2010, 1, 1))...)

	// Dramas at TVDB and TMDB. The English names differ from the folder's.
	for _, d := range []struct {
		n          int
		name, orig string
	}{{1, "Winter Letter", "겨울 편지"}, {2, "Jade Palace", "玉宫"}, {3, "Night Ferry", "夜の船"}, {4, "Lotus Road", "ถนนบัว"}} {
		tv, tm := tvdb(fmt.Sprint(8000+d.n)), tmdb(fmt.Sprint(8800+d.n))
		add(series, tv, d.name, 2020, tm)
		add(series, tm, d.name, 2020, tv)
		k := m.titles[nsKey{series, tm}]
		k.OriginalName, k.EpisodeCount = d.orig, 16
		k.Aliases = []metadata.AltTitle{{Name: d.name + " Romanised", Type: metadata.AltSynonym}}
		m.titles[nsKey{series, tm}] = k
		m.episodes[tm] = seasons(run(fmt.Sprintf("d%d", d.n), 1, 16, date(2020, 1, 1))...)
	}

	svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: m, Items: f.fixture.meta, Anime: fakeLists{ix: ix}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return &evidenceFixture{f}
}

// placed lists where a title's files are: "name=S01E01+S01E02", by name.
func (f *evidenceFixture) placed(t *testing.T, ti Title) string {
	t.Helper()
	eps, err := f.lib.Episodes(f.ctx, ti.ID)
	if err != nil {
		t.Fatal(err)
	}
	files, err := f.lib.Files(f.ctx, ti.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, fl := range files {
		var on []string
		for _, e := range eps {
			if slices.Contains(fl.EpisodeIDs, e.ID) {
				on = append(on, e.Code())
			}
		}
		out = append(out, filepath.Base(fl.Path)+"="+strings.Join(on, "+"))
	}
	slices.Sort(out)
	return strings.Join(out, "|")
}

func (f *evidenceFixture) mustAdopt(t *testing.T, root, folder string, source metadata.ID, files ...string) AdoptResult {
	t.Helper()
	r := f.adopt(t, root, folder, files...)
	if r.Title == nil {
		t.Fatalf("%s not adopted: %s", folder, r.Reason)
	}
	if r.Title.Source() != source {
		t.Fatalf("%s: metadata from %s; want %s (notes %q)", folder, r.Title.Source(), source, r.Notes)
	}
	return r
}

func (f *evidenceFixture) wantReview(t *testing.T, lib metadata.Library, file string, says ...string) {
	t.Helper()
	u, ok := f.unmatched(t, lib)[file]
	if !ok {
		t.Fatalf("%s isn't in Needs you", file)
	}
	for _, s := range says {
		if !strings.Contains(u.Reason, s) {
			t.Errorf("%s: reason %q doesn't say %q", file, u.Reason, s)
		}
	}
}

// --- Seasons, cours and specials ---

func TestEvidenceWrongCourFileTagNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	for _, tag := range []string{"anidb-200", "anilist-1200", "malid-2200"} {
		file := "Show Two - S01E01 [" + tag + "].mkv"
		f.adopt(t, f.anime, "Show Two [tvdbid-5000]", "Season 01/"+file)
		ti, err := f.lib.TitleByPath(f.ctx, filepath.Join(f.anime, "Show Two [tvdbid-5000]"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.RescanTitle(f.ctx, ti.ID); err != nil {
			t.Fatal(err)
		}
		f.wantReview(t, metadata.LibraryAnime, file, "another part of Show Two", "S01E01")
	}
}

func TestEvidenceWrongCourSeasonFolderNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	f.mustAdopt(t, f.anime, "Show Two [tvdbid-5000]", tvdb("5000"), "Season 01 [anidb-200]/Show Two - S01E01.mkv")
	f.wantReview(t, metadata.LibraryAnime, "Show Two - S01E01.mkv", "anidb-200", "another part of Show Two")
}

func TestEvidenceTitleFolderOfLaterCourNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Show Two 2 [anidb-200]", tvdb("5000"), "a - S01E01.mkv", "b - S02E01.mkv")
	f.wantReview(t, metadata.LibraryAnime, "a - S01E01.mkv", "anidb-200")
	if got := f.placed(t, *r.Title); got != "b - S02E01.mkv=S02E01" {
		t.Errorf("placed %s", got)
	}
}

func TestEvidencePendingEpisodeOfAnotherCourNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Show Two [tvdbid-5000]", tvdb("5000"), "Show Two - S01E30 [anidb-200].mkv")
	f.wantReview(t, metadata.LibraryAnime, "Show Two - S01E30 [anidb-200].mkv", "S01E30")
	if r.Pending != 0 {
		t.Errorf("%d pending episodes made for a contradictory file", r.Pending)
	}
}

func TestEvidenceNFOAndFileNameCoursConflict(t *testing.T) {
	f := newEvidenceFixture(t)
	dir := filepath.Join(f.anime, "Show Two [tvdbid-5000]")
	putTestNFO(t, dir, "Season 01/season.nfo", `<season><seasonnumber>1</seasonnumber><uniqueid type="anidb">200</uniqueid></season>`)
	f.mustAdopt(t, f.anime, "Show Two [tvdbid-5000]", tvdb("5000"), "Season 01/Show Two - S01E01.mkv")
	f.wantReview(t, metadata.LibraryAnime, "Show Two - S01E01.mkv", "anidb-200", "season.nfo", "S01E01")
}

func TestEvidenceValidCourPlacementsAccepted(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Split Show [tvdbid-6000]", tvdb("6000"),
		"Season 01 [anidb-400]/a - S01E01.mkv",
		"Season 01 [anidb-400]/b - S01E03.mkv", // the season's first cour stands for the season
		"Season 01/c - S01E04 [anidb-401].mkv",
		"Season 02 [anilist-1402]/d - S02E01.mkv",
		"Season 01/e - S01E02E03 [anidb-400] [anidb-401].mkv", // two cours in one file
	)
	want := "a - S01E01.mkv=S01E01|b - S01E03.mkv=S01E03|c - S01E04 [anidb-401].mkv=S01E04|d - S02E01.mkv=S02E01|e - S01E02E03 [anidb-400] [anidb-401].mkv=S01E02+S01E03"
	if got := f.placed(t, *r.Title); got != want {
		t.Errorf("placed\n%s\nwant\n%s\n%+v", got, want, f.unmatched(t, metadata.LibraryAnime))
	}
}

func TestEvidenceMultiEpisodeAcrossCoursNeedsBothIDs(t *testing.T) {
	f := newEvidenceFixture(t)
	f.mustAdopt(t, f.anime, "Split Show [tvdbid-6000]", tvdb("6000"), "x - S01E02E03 [anidb-400].mkv")
	f.wantReview(t, metadata.LibraryAnime, "x - S01E02E03 [anidb-400].mkv", "anidb-400", "S01E03")
}

func TestEvidenceAbsoluteNumbersAndSpecialsStillPlaced(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Split Show [tvdbid-6000]", tvdb("6000"),
		"[Grp] Split Show - 05 [1080p].mkv",
		"Specials/Split Show - S00E01 [anidb-402].mkv")
	if got := f.placed(t, *r.Title); got != "Split Show - S00E01 [anidb-402].mkv=S00E01|[Grp] Split Show - 05 [1080p].mkv=S02E01" {
		t.Errorf("placed %s\n%+v", got, f.unmatched(t, metadata.LibraryAnime))
	}
}

func TestEvidenceSeriesTaggedWithItsFirstCourAccepted(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Split Show [anidb-400]", tvdb("6000"), "a - S01E01.mkv", "b - S01E03.mkv", "c - S02E01.mkv")
	if r.Files != 3 {
		t.Errorf("adopted %d of 3 files: %+v", r.Files, f.unmatched(t, metadata.LibraryAnime))
	}
}

func TestEvidenceRecordedFilesKeepTheirEpisodes(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Show Two [tvdbid-5000]", tvdb("5000"), "Season 01/a - S01E02.mkv")
	eps, _ := f.lib.Episodes(f.ctx, r.Title.ID)
	f.file(t, *r.Title, "Season 01/Show Two - S01E01 [anidb-200].mkv", eps[0].ID)
	touch(t, r.Title.Path, "Season 01/Show Two - S01E01 [anidb-200].mkv")
	before := f.placed(t, *r.Title)
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.placed(t, *r.Title); got != before || !strings.Contains(got, "[anidb-200].mkv=S01E01") {
		t.Errorf("recorded files moved: %s; were %s", got, before)
	}
}

func TestEvidenceEditedNFOIsReviewedButKeepsTheFile(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Show Two [tvdbid-5000]", tvdb("5000"), "Season 01/a - S01E01.mkv")
	before := f.placed(t, *r.Title)
	putTestNFO(t, r.Title.Path, "Season 01/season.nfo", `<season><seasonnumber>1</seasonnumber><uniqueid type="anidb">200</uniqueid></season>`)
	if _, err := f.svc.RescanTitle(f.ctx, r.Title.ID); err != nil {
		t.Fatal(err)
	}
	f.wantReview(t, metadata.LibraryAnime, "a - S01E01.mkv", "NFO review", "anidb-200")
	if got := f.placed(t, *r.Title); got != before {
		t.Errorf("recorded file moved: %s; was %s", got, before)
	}
}

// --- Choosing the provider ---

func TestProviderAnimeIdentifiedByAniListGetsListedEpisodes(t *testing.T) {
	f := newEvidenceFixture(t)
	// By name, and by an AniList tag: AniList can't list episodes.
	r := f.mustAdopt(t, f.anime, "Split Show (2018)", tvdb("6000"), "Split Show - S02E01.mkv")
	if r.Files != 1 || r.Pending != 0 {
		t.Errorf("adopt = %+v", r)
	}
	r = f.mustAdopt(t, f.anime, "Show Two [anilist-1100]", tvdb("5000"), "[Grp] Show Two - 03 [1080p].mkv")
	if got := f.placed(t, *r.Title); got != "[Grp] Show Two - 03 [1080p].mkv=S02E01" {
		t.Errorf("placed %q %+v", got, f.unmatched(t, metadata.LibraryAnime))
	}
}

func TestProviderAnimeWithoutListsUsesSameNameAndYear(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.anime, "Lost Anime (2010)", tvdb("7900"), "Lost Anime - S01E01.mkv")
	if r.Pending != 0 || r.Files != 1 {
		t.Errorf("adopt = %+v", r)
	}
	// Nothing else has it: it's kept, and the reason said.
	r = f.mustAdopt(t, f.anime, "Nowhere Anime (2011)", anilist("1950"), "Nowhere Anime - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "AniList has no full episode lists") {
		t.Errorf("notes %q", r.Notes)
	}
}

func TestProviderAnimeFilmPrefersAniList(t *testing.T) {
	f := newEvidenceFixture(t)
	root := filepath.Join(filepath.Dir(f.mov), "anime-films")
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnimeMovies, root, true); err != nil {
		t.Fatal(err)
	}
	r := f.mustAdopt(t, root, "Paper Moon Film (2019)", anilist("1500"), "film.mkv")
	it, err := f.fixture.meta.Get(f.ctx, r.Title.ItemID)
	if err != nil || !it.Has(tmdb("9500")) || !it.Has(anilist("1500")) || !it.Has(anidb("500")) {
		t.Errorf("IDs not kept: %+v, %v", it, err)
	}
}

func TestProviderEmptyRegionalDramasFallBack(t *testing.T) {
	for i, name := range []string{"Winter Letter", "Jade Palace", "Night Ferry", "Lotus Road"} {
		t.Run([]string{"Korean", "Chinese", "Japanese", "Thai"}[i], func(t *testing.T) {
			f := newEvidenceFixture(t)
			r := f.mustAdopt(t, f.tv, name+" (2020)", tmdb(fmt.Sprint(8801+i)), "Season 01/x - S01E01.mkv", "Season 01/x - S01E16.mkv")
			if r.Files != 2 || r.Pending != 0 {
				t.Errorf("adopt = %+v", r)
			}
			it, err := f.fixture.meta.Get(f.ctx, r.Title.ItemID)
			if err != nil || !it.Has(tvdb(fmt.Sprint(8001+i))) {
				t.Errorf("the TVDB ID wasn't kept: %+v, %v", it, err)
			}
			if !strings.Contains(strings.Join(r.Notes, "\n"), "TVDB lists no episodes") {
				t.Errorf("notes %q don't say why", r.Notes)
			}
		})
	}
}

func TestProviderIncompleteSeriesFallsBack(t *testing.T) {
	f := newEvidenceFixture(t)
	eps := run("t", 1, 16, date(2020, 1, 1))
	for name, list := range map[string][]metadata.Episode{
		"a hole in the season": append(slices.Clone(eps[:4]), eps[8:]...),
		"the end is missing":   eps[:10],
	} {
		t.Run(name, func(t *testing.T) {
			f := newEvidenceFixture(t)
			f.meta.episodes[tvdb("8001")] = seasons(list...)
			f.mustAdopt(t, f.tv, "Winter Letter (2020)", tmdb("8801"), "x - S01E06.mkv", "x - S01E16.mkv")
		})
	}
	// Complete where it's first: nobody else is asked for episodes.
	f.meta.episodes[tvdb("8001")] = seasons(eps...)
	f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E06.mkv")
}

func TestProviderUnreleasedSeriesKeepsItsProvider(t *testing.T) {
	f := newEvidenceFixture(t)
	for _, id := range []metadata.ID{tvdb("8001"), tmdb("8801")} {
		k := f.meta.titles[nsKey{metadata.Series, id}]
		k.Status, k.FirstAired, k.Year, k.EpisodeCount = metadata.StatusUpcoming, now.AddDate(0, 3, 0), now.Year()+1, 0
		f.meta.titles[nsKey{metadata.Series, id}] = k
	}
	f.meta.episodes[tmdb("8801")] = seasons(run("p", 1, 2, now.AddDate(0, 3, 0))...) // placeholders
	f.meta.names["Winter Letter"] = []metadata.SearchResult{
		result(metadata.TVDB, "8001", "Winter Letter", now.Year()+1, metadata.Series), result(metadata.TMDB, "8801", "Winter Letter", now.Year()+1, metadata.Series)}
	f.mustAdopt(t, f.tv, "Winter Letter", tvdb("8001"), "readme.txt")
}

func TestProviderThatFailsFallsBack(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.epErr = map[metadata.ID]error{tvdb("8001"): errors.New("TVDB is down")}
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tmdb("8801"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "TVDB is down") {
		t.Errorf("notes %q", r.Notes)
	}
}

func TestProviderConfiguredOrderDecides(t *testing.T) {
	f := newEvidenceFixture(t)
	if err := f.fixture.meta.SetPriority(f.ctx, metadata.Priority{metadata.LibraryAnime: {metadata.TMDB, metadata.TVDB}}); err != nil {
		t.Fatal(err)
	}
	f.mustAdopt(t, f.anime, "Split Show [anidb-400]", tmdb("6600"), "x - S01E01.mkv")
	f = newEvidenceFixture(t)
	f.mustAdopt(t, f.anime, "Split Show [anidb-400]", tvdb("6000"), "x - S01E01.mkv")
}

func TestProviderUnlinkedLookalikeIsNotUsed(t *testing.T) {
	f := newEvidenceFixture(t)
	// TMDB has a series of the same name and year, but nothing links the two,
	// and the folder says which one it is by ID.
	k := f.meta.titles[nsKey{metadata.Series, tvdb("8001")}]
	k.IDs = nil
	f.meta.titles[nsKey{metadata.Series, tvdb("8001")}] = k
	k = f.meta.titles[nsKey{metadata.Series, tmdb("8801")}]
	k.IDs = nil
	f.meta.titles[nsKey{metadata.Series, tmdb("8801")}] = k
	f.mustAdopt(t, f.tv, "Winter Letter (2020) {tvdb-8001}", tvdb("8001"), "x - S01E01.mkv")
	// By name and year alone both fit equally, so the one with episodes is used.
	f = newEvidenceFixture(t)
	for _, id := range []metadata.ID{tvdb("8001"), tmdb("8801")} {
		k := f.meta.titles[nsKey{metadata.Series, id}]
		k.IDs = nil
		f.meta.titles[nsKey{metadata.Series, id}] = k
	}
	f.mustAdopt(t, f.tv, "Winter Letter (2020)", tmdb("8801"), "x - S01E01.mkv")
}

func TestProviderWrongCrossLinkIsNotUsed(t *testing.T) {
	f := newEvidenceFixture(t)
	// TVDB's record links a TMDB series of another name and year.
	f.meta.titles[nsKey{metadata.Series, tmdb("8801")}] = metadata.Title{Name: "Cooking Hour", Year: 1996, Status: metadata.StatusEnded}
	f.meta.names["Winter Letter"] = f.meta.names["Winter Letter"][:1]
	r := f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "Cooking Hour (1996)") {
		t.Errorf("notes %q don't name the odd link", r.Notes)
	}
}

func TestProviderRemovedLinkIsNotUsed(t *testing.T) {
	f := newEvidenceFixture(t)
	f.item(t, metadata.Series, tvdb("8001"), tmdb("8801"))
	if err := f.fixture.meta.Unlink(f.ctx, metadata.Series, tmdb("8801"), "another show"); err != nil {
		t.Fatal(err)
	}
	f.mustAdopt(t, f.tv, "Winter Letter (2020)", tvdb("8001"), "x - S01E01.mkv")
}

// --- A folder's own tag chooses the provider (Ian, 2026-12-28) ---

func TestProviderFolderTagChoosesTheDatabase(t *testing.T) {
	for _, c := range []struct {
		folder string
		source metadata.ID
	}{
		{"Split Show [tvdbid-6000]", tvdb("6000")},
		{"Split Show [tmdbid-6600]", tmdb("6600")},
		{"Split Show {tmdb-6600} [anidb-400]", tmdb("6600")},
		{"Split Show [tvdb-6000] [tmdb-6600]", tvdb("6000")}, // both: the library's order
		{"Split Show [anilist-1400]", tvdb("6000")},          // no episode lists: the best that has
	} {
		f := newEvidenceFixture(t)
		r := f.mustAdopt(t, f.anime, c.folder, c.source, "x - S01E01.mkv")
		it, err := f.fixture.meta.Get(f.ctx, r.Title.ItemID)
		if err != nil || !it.Has(tvdb("6000")) || !it.Has(tmdb("6600")) {
			t.Errorf("%s: IDs not kept: %+v, %v", c.folder, it, err)
		}
	}
	f := newEvidenceFixture(t)
	root := filepath.Join(filepath.Dir(f.mov), "anime-films")
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnimeMovies, root, true); err != nil {
		t.Fatal(err)
	}
	f.mustAdopt(t, root, "Paper Moon Film {tmdb-9500}", tmdb("9500"), "film.mkv")
}

func TestProviderFolderTagStaysWhenItsListIsPoor(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.mustAdopt(t, f.tv, "Winter Letter {tvdb-8001}", tvdb("8001"), "x - S01E01.mkv")
	if !strings.Contains(strings.Join(r.Notes, "\n"), "TMDB could serve") {
		t.Errorf("notes %q don't suggest TMDB", r.Notes)
	}
	if _, err := os.Stat(filepath.Join(f.tv, "Winter Letter {tvdb-8001}")); err != nil {
		t.Errorf("adopting renamed the folder: %v", err)
	}
}

func TestProviderFolderTagOfAnotherTitleIsNotFollowed(t *testing.T) {
	f := newEvidenceFixture(t)
	r := f.adopt(t, f.tv, "Winter Letter {tvdb-81189} {tmdb-8801}", "x - S01E01.mkv")
	if r.Title != nil || !strings.Contains(r.Reason, "Breaking Bad") {
		t.Errorf("adopt = %+v", r)
	}
}

// --- Names ---

func TestNameSharedAcrossProvidersNeedsReview(t *testing.T) {
	f := newEvidenceFixture(t)
	f.meta.titles[nsKey{metadata.Series, tvdb("31")}] = metadata.Title{Name: "Voice", Year: 2017}
	f.meta.titles[nsKey{metadata.Series, tmdb("32")}] = metadata.Title{Name: "Voice", Year: 2009}
	f.meta.names["Voice"] = []metadata.SearchResult{
		result(metadata.TVDB, "31", "Voice", 2017, metadata.Series), result(metadata.TMDB, "32", "Voice", 2009, metadata.Series)}
	r := f.adopt(t, f.tv, "Voice", "Voice - S01E01.mkv")
	if r.Title != nil || !strings.Contains(r.Reason, "Voice (2017)") || !strings.Contains(r.Reason, "Voice (2009)") {
		t.Errorf("adopt = %+v", r)
	}
	f.mustAdopt(t, f.tv, "Voice (2009)", tmdb("32"), "Voice - S01E01.mkv")
}

func TestNameAlternativeTitleWithYearIdentifiesDrama(t *testing.T) {
	f := newEvidenceFixture(t)
	hit := []metadata.SearchResult{result(metadata.TMDB, "8801", "Winter Letter", 2020, metadata.Series)}
	f.meta.names["Winter Letter Romanised"], f.meta.names["겨울 편지"] = hit, hit
	f.mustAdopt(t, f.tv, "Winter Letter Romanised (2020)", tmdb("8801"), "x - S01E01.mkv")
	f = newEvidenceFixture(t)
	f.meta.names["겨울 편지"] = hit
	f.mustAdopt(t, f.tv, "겨울 편지 (2020)", tmdb("8801"), "x - S01E01.mkv")
	// Without a year, another name isn't enough.
	f = newEvidenceFixture(t)
	f.meta.names["Winter Letter Romanised"] = hit
	if r := f.adopt(t, f.tv, "Winter Letter Romanised", "x - S01E01.mkv"); r.Title != nil {
		t.Errorf("adopted as %s", r.Title.Name)
	}
}
