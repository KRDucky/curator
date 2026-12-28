package decision

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/profile"
)

var testNow = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

// uid gives the fixtures fixed IDs, so that a decision can be compared whole.
func uid(n byte) uuid.UUID { return uuid.UUID{15: n} }

func ptr[T any](v T) *T { return &v }

func pid(p metadata.Provider, v string) metadata.ID { return metadata.ID{Provider: p, Value: v} }

// scored is a format on the release title with a score in the test profile.
type scored struct {
	name, pattern string
	score         int
}

func (s scored) format(n byte, o customformat.Origin) customformat.Format {
	f := customformat.Format{ID: uid(n), App: customformat.Sonarr, Origin: o, Definition: customformat.Definition{Name: s.name,
		Conditions: []customformat.Condition{{Name: s.name, Type: customformat.TypeReleaseTitle, Pattern: s.pattern}}}}
	if o.IsGuide() {
		f.GuideID = s.name
	}
	return f
}

func testRules(formats ...scored) Rules {
	r := Rules{AssignedBy: profile.ByLibrary, Profile: profile.Profile{ID: uid(200), App: customformat.Sonarr, Origin: customformat.User,
		Name: "Test", Prefer: customformat.TRaSH, Revision: 3, Settings: profile.Settings{
			Qualities: []profile.QualityItem{
				{Name: "bluray-1080p", Qualities: []string{"bluray-1080p"}, Allowed: true},
				{Name: "WEB 1080p", Qualities: []string{"webdl-1080p", "webrip-1080p"}, Allowed: true},
				{Name: "hdtv-1080p", Qualities: []string{"hdtv-1080p"}, Allowed: true},
				{Name: "webdl-720p", Qualities: []string{"webdl-720p"}},
			},
			UpgradesAllowed: true, UpgradeUntil: "bluray-1080p", UpgradeUntilScore: 10000, MinUpgradeScore: 1, Language: "any"}}}
	for i, s := range formats {
		f := s.format(byte(100+i), customformat.User)
		r.Formats = append(r.Formats, f)
		r.Profile.Scores = append(r.Profile.Scores, profile.Score{FormatID: f.ID, User: ptr(s.score)})
	}
	return r
}

// frieren is an anime of two seasons, the last episode still to come.
func frieren() *Title {
	t := &Title{
		Title: library.Title{ID: uid(1), ItemID: uid(2), Kind: metadata.Series, Library: metadata.LibraryAnime,
			SourceProvider: metadata.TVDB, SourceID: "424536", Name: "Frieren: Beyond Journey's End", Year: 2023},
		Info: metadata.Title{Kind: metadata.Series, Source: metadata.TVDB, SourceID: "424536", Name: "Frieren: Beyond Journey's End",
			OriginalName: "葬送のフリーレン", OriginalLanguage: "ja", Year: 2023, Runtime: 24, Aliases: []metadata.AltTitle{
				{Name: "Sousou no Frieren", Language: "ja", Type: metadata.AltRomaji},
				{Name: "Frieren at the Funeral", Language: "en", Type: metadata.AltSynonym},
			}},
		IDs:     []metadata.ID{pid(metadata.TVDB, "424536"), pid(metadata.TMDB, "209867"), pid(metadata.IMDb, "tt22248376"), pid(metadata.AniList, "154587"), pid(metadata.AniDB, "17617")},
		Removed: []metadata.ID{pid(metadata.TMDB, "999")},
		Owners:  []Owner{{pid(metadata.TVDB, "81797"), "One Piece"}},
	}
	for i := 1; i <= 6; i++ {
		e := library.Episode{ID: uid(byte(10 + i)), TitleID: t.ID, Season: 1, Number: i, Absolute: i, SourceID: "ep" + string(rune('0'+i)),
			Name: "Part", Runtime: 24, Aired: testNow.AddDate(0, 0, -100+i)}
		if i > 3 {
			e.Season, e.Number, e.Aired = 2, i-3, testNow.AddDate(0, 0, -12+7*(i-4))
		}
		t.Episodes = append(t.Episodes, e)
	}
	return t
}

const groupTag = "[Group] "

// offer is the release given for the first episode, unless name says else.
func offer(name string) Input {
	return Input{Release: Release{Name: name, Size: 1 << 30, Protocol: profile.Torrent, Published: testNow.Add(-time.Hour)},
		Library: metadata.LibraryAnime, Title: frieren(), Now: testNow}
}

const goodName = "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL.H.264-GRP"

func decide(t *testing.T, r Rules, in Input) Decision {
	t.Helper()
	e, err := NewEngine(r)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.Decide(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("%s: %v", in.Release.Name, err)
	}
	var kinds []CheckKind
	for _, c := range d.Checks {
		kinds = append(kinds, c.Kind)
	}
	if !slices.Equal(kinds, CheckKinds) {
		t.Fatalf("checks = %v, want each once in order", kinds)
	}
	return d
}

func (d Decision) check(k CheckKind) Check {
	for _, c := range d.Checks {
		if c.Kind == k {
			return c
		}
	}
	return Check{}
}

// want checks the verdict, the outcome of one check and part of its reason.
func want(t *testing.T, d Decision, v Verdict, k CheckKind, o CheckOutcome, reason string) {
	t.Helper()
	c := d.check(k)
	if d.Verdict != v || c.Outcome != o || !strings.Contains(c.Reason, reason) {
		t.Errorf("%s:\n got %s (%s); %s %s: %q\nwant %s; %s %s: %q", d.Release.Name, d.Verdict, d.Reason, k, c.Outcome, c.Reason, v, k, o, reason)
	}
}

func matchesBy(t *testing.T, name string, kind NameKind, matched string) {
	t.Helper()
	d := decide(t, testRules(), offer(name))
	want(t, d, Grabbed, CheckTitle, Passed, matched)
	if d.Identity.NameKind != kind || d.Identity.Name != matched {
		t.Errorf("matched %q (%s), want %q (%s)", d.Identity.Name, d.Identity.NameKind, matched, kind)
	}
}

func TestDecisionMatchesEnglishTitle(t *testing.T) {
	matchesBy(t, goodName, NameMain, "Frieren: Beyond Journey's End")
	// The library shows the native name, and the provider has an English one.
	in := offer(goodName)
	in.Title.Name = "葬送のフリーレン"
	d := decide(t, testRules(), in)
	want(t, d, Grabbed, CheckTitle, Passed, "English title")
	if d.Identity.NameKind != NameEnglish {
		t.Errorf("name kind %s", d.Identity.NameKind)
	}
}

func TestDecisionMatchesRomajiTitle(t *testing.T) {
	matchesBy(t, groupTag+"Sousou no Frieren - 01 (WEB 1080p) [ABCD1234]", NameRomaji, "Sousou no Frieren")
}

func TestDecisionMatchesNativeTitle(t *testing.T) {
	matchesBy(t, groupTag+"葬送のフリーレン - 01 (WEB 1080p)", NameNative, "葬送のフリーレン")
}

func TestDecisionMatchesTitleAlias(t *testing.T) {
	matchesBy(t, "Frieren.at.the.Funeral.S01E01.1080p.WEB-DL.H.264-GRP", NameAlias, "Frieren at the Funeral")
}

func TestDecisionMatchesVerifiedProviderID(t *testing.T) {
	// The name alone is none of the title's; each provider's ID confirms it.
	for _, tag := range []string{"{tvdb-424536}", "{tmdb-209867}", "{imdb-tt22248376}", "{anidb-17617}", "{anilist-154587}"} {
		d := decide(t, testRules(), offer("Fri Ren "+tag+" - S01E01 (WEB-DL 1080p)-GRP"))
		want(t, d, Grabbed, CheckTitle, Passed, "ID")
		if !d.Identity.Verified || len(d.Identity.IDs) != 1 || d.Identity.IDs[0].Finding != IDMatches || d.Identity.IDs[0].From != "name" {
			t.Errorf("%s: identity %+v", tag, d.Identity)
		}
	}
	in := offer("Fri.Ren.S01E01.1080p.WEB-DL-GRP")
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "Fri Ren")
	// The indexer's word isn't the name's own: see TestDecisionDoubtsIndexerIDs.
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	d := decide(t, testRules(), in)
	want(t, d, Rejected, CheckTitle, Failed, "repeat")
	if d.Identity.Verified || d.Identity.IDs[0].From != "indexer" || d.Identity.IDs[0].Finding != IDMatches {
		t.Errorf("the indexer's ID: %+v", d.Identity)
	}
}

// An indexer often repeats the ID it was asked for beside whatever it found, so
// its ID doesn't outweigh a name that is plainly another title's, or no name.
func TestDecisionDoubtsIndexerIDs(t *testing.T) {
	in := offer("One.Piece.S01E01.1080p.WEB-DL-GRP")
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	in.Title.Others = append(in.Title.Others, library.Title{ID: uid(90), ItemID: uid(91), Kind: metadata.Series, Library: metadata.LibraryTV, Name: "One Piece", Year: 1999})
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "One Piece")
	// Beside a name that fits it is only mentioned.
	in.Release.Name = goodName
	d := decide(t, testRules(), in)
	want(t, d, Grabbed, CheckTitle, Passed, "424536")
	if d.Identity.Verified {
		t.Errorf("an ID only the indexer gives verified the title: %+v", d.Identity)
	}
	// Nor can it tell two titles of one name apart: a year or a tag can.
	in.Title.Others[len(in.Title.Others)-1].Name = in.Title.Name
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "1999")
	in.Release.Name = "Frieren.Beyond.Journeys.End.2023.S01E01.1080p.WEB-DL-GRP"
	want(t, decide(t, testRules(), in), Grabbed, CheckTitle, Passed, "")
	in.Release.Name = "Frieren Beyond Journeys End {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP"
	want(t, decide(t, testRules(), in), Grabbed, CheckTitle, Passed, "confirmed by TVDB ID 424536")

	in = offer("d41d8cd98f00b204e9800998ecf8427e")
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "can't be read")
}

func TestDecisionRejectsConflictingProviderID(t *testing.T) {
	const good = "Frieren Beyond Journeys End {%} - S01E01 (WEB-DL 1080p)-GRP"
	for tag, reason := range map[string]string{
		"tvdb-81797":   "One Piece", // known to be another title's
		"tvdb-5":       "424536",    // the title has another one
		"imdb-tt00005": "tt22248376",
		"tmdb-999":     "removed",
	} {
		if tag == "imdb-tt00005" {
			tag = "imdb-tt0000005"
		}
		d := decide(t, testRules(), offer(strings.Replace(good, "%", tag, 1)))
		want(t, d, Rejected, CheckTitle, Failed, reason)
		if len(d.Identity.IDs) != 1 || d.Identity.IDs[0].Finding != IDConflicts {
			t.Errorf("%s: %+v", tag, d.Identity.IDs)
		}
	}
	// A good ID doesn't outweigh a bad one.
	in := offer(goodName)
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536"), pid(metadata.TMDB, "5")}
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "tmdb-5")
}

// A series has an AniList and AniDB ID for each season. One Curator hasn't
// stored is looked up in the anime lists, and says nothing by itself.
func TestDecisionReadsAnimeIDsPerSeason(t *testing.T) {
	entries, err := animelists.ParseAnimeLists(strings.NewReader(`<anime-list>
		<anime anidbid="17617" tvdbid="424536" defaulttvdbseason="1"><name>Sousou no Frieren</name></anime>
		<anime anidbid="18886" tvdbid="424536" defaulttvdbseason="2"><name>Sousou no Frieren 2</name></anime>
		<anime anidbid="69" tvdbid="81797" defaulttvdbseason="a"><name>One Piece</name></anime></anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	r := testRules()
	r.Anime = animelists.NewIndex(entries, nil)
	d := decide(t, r, offer("Sousou no Frieren {anidb-18886} - S02E01 (WEB-DL 1080p)-GRP"))
	want(t, d, Grabbed, CheckTitle, Passed, "Sousou no Frieren")
	if !d.Identity.Verified {
		t.Errorf("identity %+v", d.Identity)
	}
	want(t, decide(t, r, offer("Sousou no Frieren {anidb-69} - S01E01 (WEB-DL 1080p)-GRP")), Rejected, CheckTitle, Failed, "One Piece")
	d = decide(t, r, offer("Sousou no Frieren {anidb-5555} - S01E01 (WEB-DL 1080p)-GRP"))
	want(t, d, Grabbed, CheckTitle, Passed, "")
	if d.Identity.Verified || d.Identity.IDs[0].Finding != IDUnknown {
		t.Errorf("an unknown ID: %+v", d.Identity)
	}
	// It can't stand in for a name that doesn't match.
	want(t, decide(t, r, offer("Fri Ren {anidb-5555} - S01E01 (WEB-DL 1080p)-GRP")), Rejected, CheckTitle, Failed, "Fri Ren")
}

func TestDecisionRejectsWrongTitle(t *testing.T) {
	want(t, decide(t, testRules(), offer("One.Piece.S01E01.1080p.WEB-DL.H.264-GRP")), Rejected, CheckTitle, Failed, `"One Piece"`)
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.1999.S01E01.1080p.WEB-DL-GRP")), Rejected, CheckTitle, Failed, "1999")
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.2023.S01E01.1080p.WEB-DL-GRP")), Grabbed, CheckTitle, Passed, "")
	want(t, decide(t, testRules(), offer("not a release")), Rejected, CheckTitle, Failed, "read")

	// Two titles of one name need a year or an ID.
	in := offer(goodName)
	in.Title.Others = []library.Title{in.Title.Title,
		{ID: uid(3), ItemID: uid(4), Kind: metadata.Series, Name: "Frieren Beyond Journeys End", Year: 1999}}
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "1999")
	in.Release.Name = "Frieren.Beyond.Journeys.End.2023.S01E01.1080p.WEB-DL-GRP"
	want(t, decide(t, testRules(), in), Grabbed, CheckTitle, Passed, "")
	in.Release.Name = "Frieren Beyond Journeys End {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP"
	want(t, decide(t, testRules(), in), Grabbed, CheckTitle, Passed, "")
}

func TestDecisionRejectsWrongEpisode(t *testing.T) {
	in := offer(goodName)
	in.Want = []uuid.UUID{uid(12)}
	d := decide(t, testRules(), in)
	want(t, d, Rejected, CheckEpisodes, Failed, "S01E02")
	if len(d.Coverage.Missing) != 1 || d.Coverage.Missing[0].Code != "S01E02" {
		t.Errorf("coverage %+v", d.Coverage)
	}
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.S01E44.1080p.WEB-DL-GRP")), Rejected, CheckEpisodes, Failed, "S01E44")

	// An episode's own ID has to agree with the numbers.
	in = offer("Frieren Beyond Journeys End {tvdb-ep2} - S01E01 (WEB-DL 1080p)-GRP")
	in.Title.Episodes[1].SourceID = "7002"
	in.Release.Name = strings.Replace(in.Release.Name, "ep2", "7002", 1)
	want(t, decide(t, testRules(), in), Rejected, CheckEpisodes, Failed, "S01E02")
}

func TestDecisionMatchesAnimeAbsoluteEpisode(t *testing.T) {
	in := offer(groupTag + "Sousou no Frieren - 05 (WEB 1080p) [ABCD1234]")
	in.Want = []uuid.UUID{uid(15)}
	d := decide(t, testRules(), in)
	want(t, d, Grabbed, CheckEpisodes, Passed, "S02E02")
	if len(d.Coverage.Episodes) != 1 || d.Coverage.Episodes[0].ID != uid(15) || !strings.Contains(d.Coverage.How, "absolute") {
		t.Errorf("coverage %+v", d.Coverage)
	}
}

func TestDecisionMatchesMultiEpisodeRelease(t *testing.T) {
	in := offer("Frieren.Beyond.Journeys.End.S01E01E02.1080p.WEB-DL-GRP")
	in.Want = []uuid.UUID{uid(12)}
	d := decide(t, testRules(), in)
	want(t, d, Grabbed, CheckEpisodes, Passed, "S01E01")
	if len(d.Coverage.Episodes) != 2 || len(d.Coverage.Missing) != 0 {
		t.Errorf("coverage %+v", d.Coverage)
	}
}

func TestDecisionHandlesSeasonPackCoverage(t *testing.T) {
	in := offer("Frieren.Beyond.Journeys.End.S01.1080p.WEB-DL-GRP")
	in.Want = []uuid.UUID{uid(11), uid(13), uid(14)}
	d := decide(t, testRules(), in)
	want(t, d, Grabbed, CheckEpisodes, Passed, "season 1")
	if !d.Coverage.Pack || len(d.Coverage.Episodes) != 3 || len(d.Coverage.Missing) != 1 || d.Coverage.Missing[0].Code != "S02E01" {
		t.Errorf("coverage %+v", d.Coverage)
	}
	// The second season's last episode airs in two days.
	d = decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.S02.1080p.WEB-DL-GRP"))
	want(t, d, Rejected, CheckEpisodes, Failed, "S02E03")
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.S01-S02.1080p.WEB-DL-GRP")), Rejected, CheckEpisodes, Failed, "several seasons")
	// A pack replaces every file of the season, so it must improve on each.
	in.Files = []File{{ID: uid(50), Path: "/a/1.mkv", Quality: "bluray-1080p", Episodes: []uuid.UUID{uid(12)}}}
	want(t, decide(t, testRules(), in), NotNeeded, CheckUpgrade, Failed, "S01E02")
}

func TestDecisionRejectsDisallowedQuality(t *testing.T) {
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.S01E01.720p.WEB-DL-GRP")), Rejected, CheckQuality, Failed, "turned off")
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.S01E01.2160p.WEB-DL-GRP")), Rejected, CheckQuality, Failed, "isn't in")
	want(t, decide(t, testRules(), offer("Frieren.Beyond.Journeys.End.S01E01-GRP")), Rejected, CheckQuality, Failed, "")
}

func fileOf(quality, release string) File {
	return File{ID: uid(50), Path: "/data/anime/Frieren/S01E01.mkv", Release: release, Quality: quality, Episodes: []uuid.UUID{uid(11)}, Size: 1 << 30}
}

func TestDecisionRespectsQualityGroups(t *testing.T) {
	in := offer(goodName)
	want(t, decide(t, testRules(), in), Grabbed, CheckQuality, Passed, "WEB 1080p")
	// WEBDL and WEBRip are one group: neither is an upgrade over the other.
	in.Files = []File{fileOf("webrip-1080p", "Frieren.S01E01.1080p.WEBRip-X")}
	d := decide(t, testRules(), in)
	want(t, d, NotNeeded, CheckUpgrade, Failed, "0 is not higher than 0")
	in.Files = []File{fileOf("hdtv-1080p", "")}
	want(t, decide(t, testRules(), in), Grabbed, CheckUpgrade, Passed, "HDTV")
}

func TestDecisionRejectsRequiredLanguageMismatch(t *testing.T) {
	r := testRules()
	r.Profile.Settings.Language = "english"
	french := "Frieren.Beyond.Journeys.End.S01E01.FRENCH.1080p.WEB-DL-GRP"
	want(t, decide(t, r, offer(french)), Rejected, CheckLanguage, Failed, "French")
	// Without a language in the name, it is taken to be the original.
	want(t, decide(t, r, offer(goodName)), Rejected, CheckLanguage, Failed, "Japanese")
	r.Profile.Settings.Language = "original"
	want(t, decide(t, r, offer(goodName)), Grabbed, CheckLanguage, Passed, "Japanese")
	want(t, decide(t, r, offer(french)), Rejected, CheckLanguage, Failed, "Japanese")
	// What isn't known isn't guessed.
	in := offer(french)
	in.Title.Info.OriginalLanguage = ""
	want(t, decide(t, r, in), Rejected, CheckLanguage, Undecided, "original language")
	// The indexer may know better than the name.
	stated := offer(goodName)
	stated.Release.Languages = []language.Language{language.French}
	want(t, decide(t, r, stated), Rejected, CheckLanguage, Failed, "French")
	// The user's edit counts, not the profile's own setting.
	r.Profile.Edits = &profile.Edits{Language: ptr("any")}
	want(t, decide(t, r, in), Grabbed, CheckLanguage, Passed, "")
}

func sizeRules() Rules {
	r := testRules()
	r.Sizes = guide.QualitySizes{GuideID: "anime", Name: "Anime", Sizes: []guide.QualitySize{{Quality: "webdl-1080p", Min: 5, Max: 100}}}
	return r
}

func TestDecisionRejectsSizeBelowMinimum(t *testing.T) {
	in := offer(goodName)
	in.Release.Size = 119 << 20 // 24 minutes of 5 MB is 120
	want(t, decide(t, sizeRules(), in), Rejected, CheckSize, Failed, "smaller")
	in.Release.Size = 120 << 20
	want(t, decide(t, sizeRules(), in), Grabbed, CheckSize, Passed, "24 minutes")
	in.Release.Size = 0
	want(t, decide(t, sizeRules(), in), Grabbed, CheckSize, Skipped, "size")
}

func TestDecisionRejectsSizeAboveMaximum(t *testing.T) {
	in := offer(goodName)
	in.Release.Size = 2401 << 20
	want(t, decide(t, sizeRules(), in), Rejected, CheckSize, Failed, "larger")
	// Two episodes may be twice the size, a season pack three times.
	in.Release.Name = "Frieren.Beyond.Journeys.End.S01E01E02.1080p.WEB-DL-GRP"
	want(t, decide(t, sizeRules(), in), Grabbed, CheckSize, Passed, "48 minutes")
	// 0 is no limit.
	r := sizeRules()
	r.Sizes.Sizes[0].Max = 0
	in.Release.Size = 1 << 40
	want(t, decide(t, r, in), Grabbed, CheckSize, Passed, "")
}

func TestDecisionRejectsScoreBelowMinimum(t *testing.T) {
	r := testRules(scored{"Bad group", "GRP", -50})
	want(t, decide(t, r, offer(goodName)), Rejected, CheckMinScore, Failed, "-50")
	r.Profile.Settings.MinScore = -50
	if d := decide(t, r, offer(goodName)); d.Verdict != Grabbed || d.Score != -50 {
		t.Errorf("%s with %d", d.Verdict, d.Score)
	}
}

// H.264 is worth 100, and "Good" what the tests need.
func upgradeRules(good int) Rules {
	return testRules(scored{"H.264", `h\.?264`, 100}, scored{"Good", "GOOD", good})
}

const betterName = "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL.H.264-GOOD"

func TestDecisionAcceptsEligibleUpgrade(t *testing.T) {
	in := offer(betterName)
	in.Files = []File{fileOf("webdl-1080p", goodName)}
	d := decide(t, upgradeRules(300), in)
	want(t, d, Grabbed, CheckUpgrade, Passed, "400")
	if d.Score != 400 || len(d.Files) != 1 || d.Files[0].Score != 100 {
		t.Errorf("score %d over %+v", d.Score, d.Files)
	}
	// A better quality wins whatever the scores.
	in.Release.Name = "Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.x265-GRP"
	want(t, decide(t, upgradeRules(300), in), Grabbed, CheckUpgrade, Passed, "Bluray")
	// A file that is gone is nothing to improve on.
	in.Release.Name, in.Files[0].Gone = goodName, "missing since 2026-12-01"
	d = decide(t, upgradeRules(300), in)
	want(t, d, Grabbed, CheckUpgrade, Skipped, "")
	if d.Files[0].Ignored == "" {
		t.Error("doesn't say the file was ignored")
	}
}

func TestDecisionRejectsDowngrade(t *testing.T) {
	in := offer(betterName)
	in.Files = []File{fileOf("bluray-1080p", "")}
	want(t, decide(t, upgradeRules(5000), in), NotNeeded, CheckUpgrade, Failed, "Bluray")
	in.Release.Name, in.Files = goodName, []File{fileOf("webdl-1080p", betterName)}
	want(t, decide(t, upgradeRules(300), in), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 400")
	// The file has an episode the release doesn't.
	in.Release.Name, in.Files = betterName, []File{fileOf("hdtv-1080p", "")}
	in.Files[0].Episodes = []uuid.UUID{uid(11), uid(12)}
	want(t, decide(t, upgradeRules(300), in), NotNeeded, CheckUpgrade, Failed, "S01E02")
	// Better than one file, and not than another it would replace.
	in.Release.Name = "Frieren.Beyond.Journeys.End.S01E01E02.1080p.WEB-DL.H.264-GOOD"
	second := fileOf("bluray-1080p", "")
	second.Episodes = []uuid.UUID{uid(12)}
	in.Files = []File{fileOf("hdtv-1080p", ""), second}
	want(t, decide(t, upgradeRules(300), in), NotNeeded, CheckUpgrade, Failed, "S01E02")
	in.Release.Name = betterName
	// Upgrades are turned off.
	in.Files = []File{fileOf("hdtv-1080p", "")}
	r := upgradeRules(300)
	r.Profile.Settings.UpgradesAllowed = false
	want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Failed, "turned off")
	// Curator can't tell what the file is.
	in.Files = []File{fileOf("", "")}
	want(t, decide(t, upgradeRules(300), in), NotNeeded, CheckUpgrade, Undecided, "quality")
}

func TestDecisionRespectsMinimumUpgradeImprovement(t *testing.T) {
	in := offer(betterName)
	in.Files = []File{fileOf("webdl-1080p", goodName)}
	r := upgradeRules(49)
	r.Profile.Settings.MinUpgradeScore = 50
	want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Failed, "at least 50")
	r = upgradeRules(50)
	r.Profile.Settings.MinUpgradeScore = 50
	want(t, decide(t, r, in), Grabbed, CheckUpgrade, Passed, "150")
}

func TestDecisionRespectsQualityCutoff(t *testing.T) {
	in := offer("Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.x265-GRP")
	in.Files = []File{fileOf("webdl-1080p", goodName)}
	r := upgradeRules(0)
	want(t, decide(t, r, in), Grabbed, CheckCutoff, Passed, "")
	r.Profile.Settings.UpgradeUntil = "WEB 1080p"
	want(t, decide(t, r, in), NotNeeded, CheckCutoff, Failed, "WEB 1080p")
}

func TestDecisionRespectsScoreCutoff(t *testing.T) {
	in := offer(betterName)
	in.Files = []File{fileOf("webdl-1080p", goodName)}
	r := upgradeRules(300)
	r.Profile.Settings.UpgradeUntilScore = 100
	want(t, decide(t, r, in), NotNeeded, CheckCutoff, Failed, "100")
	r.Profile.Settings.UpgradeUntilScore = 101
	want(t, decide(t, r, in), Grabbed, CheckCutoff, Passed, "101")
}

func TestDecisionWaitsForDelay(t *testing.T) {
	r := testRules()
	r.Profile.Delay = profile.Delay{Prefer: profile.Usenet, TorrentMinutes: 90}
	in := offer(goodName) // an hour old
	d := decide(t, r, in)
	want(t, d, Waiting, CheckDelay, Failed, "90 minutes")
	if d.WaitUntil == nil || !d.WaitUntil.Equal(testNow.Add(30*time.Minute)) {
		t.Errorf("waits until %v", d.WaitUntil)
	}
	in.Now = *d.WaitUntil
	want(t, decide(t, r, in), Grabbed, CheckDelay, Passed, "")
	in.Now = testNow
	in.Release.Protocol = profile.Usenet
	want(t, decide(t, r, in), Grabbed, CheckDelay, Passed, "no delay")
	in.Release.Protocol = ""
	want(t, decide(t, r, in), Grabbed, CheckDelay, Skipped, "")
	// Waiting is only for a release that is wanted.
	in = offer("Frieren.Beyond.Journeys.End.S01E01.720p.WEB-DL-GRP")
	if d := decide(t, r, in); d.Verdict != Rejected {
		t.Errorf("a disallowed quality: %s", d.Verdict)
	}
}

func TestDecisionRejectsNeverGrabRelease(t *testing.T) {
	r := testRules()
	r.Blocked = []Blocked{{Name: strings.ToLower(strings.ReplaceAll(goodName, ".", " ")), By: BlockedByUser, Reason: "bad audio"}}
	d := decide(t, r, offer(goodName))
	want(t, d, Rejected, CheckNeverGrab, Failed, "bad audio")
	want(t, d, Rejected, CheckNeverGrab, Failed, "you")
	r.Blocked[0].TitleID = uid(99) // another title's
	want(t, decide(t, r, offer(goodName)), Grabbed, CheckNeverGrab, Passed, "")
}

func TestDecisionRejectsBlocklistedRelease(t *testing.T) {
	r := testRules()
	r.Blocked = []Blocked{{Name: "renamed", Hash: "ABCDEF", TitleID: uid(1), By: BlockedByFailure, Reason: "no peers"}}
	in := offer(goodName)
	want(t, decide(t, r, in), Grabbed, CheckNeverGrab, Passed, "")
	in.Release.Hash = "abcdef"
	d := decide(t, r, in)
	want(t, d, Rejected, CheckNeverGrab, Failed, "no peers")
	want(t, d, Rejected, CheckNeverGrab, Failed, "failed")
}

func TestDecisionDoesNotTreatUndecidedFormatAsNoMatch(t *testing.T) {
	broken := func(score int) Rules { return testRules(scored{"Broken", "(", score}, scored{"H.264", `h\.?264`, 100}) }
	// It may be the penalty that blocks the release.
	d := decide(t, broken(-10000), offer(goodName))
	want(t, d, Rejected, CheckMinScore, Undecided, "Broken")
	if d.ScoreLow != -9900 || d.ScoreHigh != 100 || d.Score != 100 {
		t.Errorf("score %d in %d..%d", d.Score, d.ScoreLow, d.ScoreHigh)
	}
	// It may be what lifts it over the minimum.
	r := broken(1000)
	r.Profile.Settings.MinScore = 500
	want(t, decide(t, r, offer(goodName)), Rejected, CheckMinScore, Undecided, "Broken")
	// Either way the outcome is the same.
	r.Profile.Settings.MinScore = 5000
	want(t, decide(t, r, offer(goodName)), Rejected, CheckMinScore, Failed, "")
	r = broken(-50)
	want(t, decide(t, r, offer(goodName)), Grabbed, CheckMinScore, Passed, "Broken")
	// It may decide whether the release improves on the file.
	in := offer(betterName)
	in.Files = []File{fileOf("webdl-1080p", goodName)}
	r = testRules(scored{"Good", "GOOD", 40}, scored{"Broken", "(", -50})
	r.Profile.Settings.MinScore = -100
	want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Undecided, "Broken")
}

// overlapRules has one format of each guide that match the same releases.
func overlapRules(t *testing.T, a, b int, choose bool) Rules {
	t.Helper()
	r := testRules()
	x := scored{name: "AV1", pattern: "AV1"}.format(100, customformat.TRaSH)
	y := scored{name: "AV1 (D)", pattern: "AV1"}.format(101, customformat.Dictionarry)
	r.Formats = []customformat.Format{x, y}
	r.Profile.MixGuides = true
	r.Profile.Scores = []profile.Score{{FormatID: x.ID, User: ptr(a)}, {FormatID: y.ID, User: ptr(b)}}
	if choose {
		r.Profile.Choose([]uuid.UUID{x.ID, y.ID}, []uuid.UUID{y.ID})
	}
	r.Profile.Overlaps = profile.DetectOverlaps(r.Profile, map[uuid.UUID]customformat.Format{x.ID: x, y.ID: y})
	if len(r.Profile.Overlaps) != 1 {
		t.Fatalf("fixture: overlaps %+v", r.Profile.Overlaps)
	}
	return r
}

const av1Name = "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL.AV1-GRP"

func TestDecisionPreservesOverlapScoring(t *testing.T) {
	d := decide(t, overlapRules(t, 100, 70, false), offer(av1Name))
	if d.Verdict != Grabbed || d.Score != 100 {
		t.Errorf("%s with %d, want one of the two scores", d.Verdict, d.Score)
	}
	if len(d.Overlaps) != 1 || !slices.Equal(d.Overlaps[0].LeftOut, []string{"AV1 (D)"}) || d.Overlaps[0].Reason == "" {
		t.Errorf("overlaps %+v", d.Overlaps)
	}
	for _, f := range d.Formats {
		if f.Name == "AV1 (D)" && (f.Counted || f.Score != 70 || f.NotCountedReason == "" || !slices.Equal(f.SuppressedBy, []uuid.UUID{uid(100)})) {
			t.Errorf("suppressed format %+v", f)
		}
	}
	// Without a match the overlap has no part in the decision.
	if d := decide(t, overlapRules(t, 100, 70, false), offer(goodName)); len(d.Overlaps) != 0 {
		t.Errorf("overlaps %+v", d.Overlaps)
	}
}

func TestDecisionReportsSuppressedPenalty(t *testing.T) {
	// The penalty counts by itself, and the user may choose otherwise.
	want(t, decide(t, overlapRules(t, -10000, 0, false), offer(av1Name)), Rejected, CheckMinScore, Failed, "-10000")
	// A penalty the user didn't leave out isn't called their choice.
	if d := decide(t, overlapRules(t, -10000, -50, false), offer(av1Name)); d.Score != -10000 || strings.Contains(d.check(CheckMinScore).Reason, "your choice") {
		t.Errorf("%d: %s", d.Score, d.check(CheckMinScore).Reason)
	}
	d := decide(t, overlapRules(t, -10000, 0, true), offer(av1Name))
	want(t, d, Grabbed, CheckMinScore, Passed, "your choice")
	want(t, d, Grabbed, CheckMinScore, Passed, "-10000")
	if len(d.Overlaps) != 1 || !d.Overlaps[0].ByUser || d.Overlaps[0].LeavesOut != -10000 || !slices.Equal(d.Overlaps[0].LeftOut, []string{"AV1"}) {
		t.Errorf("overlaps %+v", d.Overlaps)
	}
}

var noAV1 = scored{"AV1", `\bAV1\b`, -10000}

func TestDecisionRejectsAV1Release(t *testing.T) {
	d := decide(t, testRules(noAV1), offer(av1Name))
	want(t, d, Rejected, CheckMinScore, Failed, "AV1")
	if d.Score != -10000 || !strings.Contains(d.Reason, "AV1") {
		t.Errorf("%d: %s", d.Score, d.Reason)
	}
}

// addFormat adds a format with conditions of its own to rules, with a score.
func addFormat(r *Rules, name string, score int, conditions ...customformat.Condition) {
	f := customformat.Format{ID: uid(byte(100 + len(r.Formats))), App: customformat.Sonarr, Origin: customformat.User,
		Definition: customformat.Definition{Name: name, Conditions: conditions}}
	r.Formats = append(r.Formats, f)
	r.Profile.Scores = append(r.Profile.Scores, profile.Score{FormatID: f.ID, User: ptr(score)})
}

func title(pattern string, negate, required bool) customformat.Condition {
	return customformat.Condition{Name: pattern, Type: customformat.TypeReleaseTitle, Pattern: pattern, Negate: negate, Required: required}
}

func group(pattern string) customformat.Condition {
	return customformat.Condition{Name: pattern, Type: customformat.TypeReleaseGroup, Pattern: pattern, Required: true}
}

// named is a WEB-DL of the first episode with the given codec and group.
func named(codec, group string) string {
	return "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL." + codec + "-" + group
}

// against decides on a release with one file already here.
func against(t *testing.T, r Rules, release string, f File) Decision {
	t.Helper()
	in := offer(release)
	in.Files = []File{f}
	return decide(t, r, in)
}

func TestDecisionRejectsNewAV1Release(t *testing.T) {
	// The format's name says nothing about AV1; its condition does.
	r := testRules(scored{"Hard to play", `\bAV1\b`, -10000}, scored{"HEVC", `x265|HEVC`, 100})
	want(t, decide(t, r, offer(av1Name)), Rejected, CheckMinScore, Failed, "Hard to play")
	// Whatever is here already, AV1 or not, a new AV1 release stays out, even
	// one of better quality.
	for _, have := range []string{av1Name, named("x265", "GRP")} {
		want(t, against(t, r, av1Name, fileOf("hdtv-1080p", have)), Rejected, CheckMinScore, Failed, "-10000")
	}
}

func TestDecisionPreservesExistingAV1WithoutProvenance(t *testing.T) {
	r := testRules(noAV1)
	path := fileOf("webdl-1080p", "")
	path.Path = "/data/anime/Frieren/Frieren - S01E01 - Part [WEBDL-1080p][AV1][Opus].mkv"
	probed := fileOf("webdl-1080p", named("x265", "GRP"))
	probed.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	for which, f := range map[string]File{"by release": fileOf("webdl-1080p", av1Name), "by file name": path, "by probe": probed} {
		for _, codec := range []string{"H.264", "x265", "HEVC", "AVC", "VP9"} {
			d := against(t, r, named(codec, "GRP"), f)
			want(t, d, NotNeeded, CheckUpgrade, Failed, "0 is not higher than 0")
			if v := d.Files[0]; v.Score != 0 || v.Processed != nil {
				t.Errorf("%s: file %+v", which, v)
			}
		}
	}
}

func TestDecisionPreventsCodecBonusOnlyReplacementOfAV1(t *testing.T) {
	r := testRules(noAV1, scored{"H.264", `[xh][ ._-]?264|AVC`, 100}, scored{"HEVC", `[xh][ ._-]?265|HEVC`, 200}, scored{"x265 encodes", `x265`, 25},
		scored{"Good group", `-GOOD\b`, 50})
	inPlace := fileOf("webdl-1080p", goodName) // encoded in place: the name still says H.264
	inPlace.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	unsaid := fileOf("webdl-1080p", "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-GRP")
	unsaid.Probe = inPlace.Probe
	for which, f := range map[string]File{"named": fileOf("webdl-1080p", av1Name), "in place": inPlace, "codec not named": unsaid} {
		for _, codec := range []string{"H.264", "x264", "AVC", "h265", "HEVC", "x265", "HEVC.x265"} {
			d := against(t, r, named(codec, "GRP"), f)
			want(t, d, NotNeeded, CheckUpgrade, Failed, "is not higher than")
			if d.Files[0].Score != d.Score {
				t.Errorf("%s against %s: %d for the file and %d for the release", which, codec, d.Files[0].Score, d.Score)
			}
			// What isn't about the codec still decides.
			d = against(t, r, named(codec, "GOOD"), f)
			want(t, d, Grabbed, CheckUpgrade, Passed, "is higher than")
			if d.Score-d.Files[0].Score != 50 {
				t.Errorf("%s against %s: gained %d, want 50", which, codec, d.Score-d.Files[0].Score)
			}
		}
	}
	// Only AV1 files are treated so: preferring HEVC over H.264 works.
	want(t, against(t, r, named("x265", "GRP"), fileOf("webdl-1080p", goodName)), Grabbed, CheckUpgrade, Passed, "225 is higher than the 100")
	// Someone who prefers AV1 keeps that preference.
	r = testRules(scored{"AV1", `\bAV1\b`, 300}, scored{"HEVC", `x265`, 200})
	want(t, against(t, r, named("x265", "GRP"), fileOf("webdl-1080p", av1Name)), NotNeeded, CheckUpgrade, Failed, "200 is not higher than 300")
	want(t, against(t, r, av1Name, fileOf("webdl-1080p", named("x265", "GRP"))), Grabbed, CheckUpgrade, Passed, "300 is higher than the 200")
}

func TestDecisionAllowsGenuineQualityUpgradeOfAV1(t *testing.T) {
	r := testRules(noAV1, scored{"HEVC", `x265`, 100}, scored{"Repack", `\bREPACK\b`, 5})
	web := fileOf("webdl-1080p", av1Name)
	bluray := "Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.x265-GRP"
	want(t, against(t, r, bluray, web), Grabbed, CheckUpgrade, Passed, "Bluray") // source
	low := fileOf("webdl-720p", strings.Replace(av1Name, "1080p", "720p", 1))
	want(t, against(t, r, goodName, low), Grabbed, CheckUpgrade, Passed, "WEBDL-720p") // resolution
	want(t, against(t, r, named("REPACK.x265", "GRP"), web), Grabbed, CheckUpgrade, Passed, "105 is higher than the 100")
	// The other way round it is no upgrade.
	want(t, against(t, r, goodName, fileOf("bluray-1080p", av1Name)), NotNeeded, CheckUpgrade, Failed, "lower")
}

func TestDecisionPreservesApplicableNonCodecPenalties(t *testing.T) {
	r := testRules(noAV1, scored{"Low quality", `-BAD\b`, -500})
	for _, codec := range []string{"AV1", "x265"} {
		d := against(t, r, goodName, fileOf("webdl-1080p", named(codec, "BAD")))
		want(t, d, Grabbed, CheckUpgrade, Passed, "0 is higher than the -500")
	}
	// Penalties about a codec still count against a file that isn't AV1.
	r = testRules(scored{"x265", `x265`, -50})
	want(t, against(t, r, goodName, fileOf("webdl-1080p", named("x265", "GRP"))), Grabbed, CheckUpgrade, Passed, "0 is higher than the -50")
	// One Curator can't decide on may or may not count: then it doesn't guess.
	r = testRules()
	addFormat(&r, "Newer than Curator", -50, customformat.Condition{Name: "?", Type: customformat.TypeUnsupported, Problem: "not known"})
	r.Profile.Settings.MinScore = -100
	d := against(t, r, goodName, fileOf("webdl-1080p", av1Name))
	want(t, d, NotNeeded, CheckUpgrade, Undecided, "Newer than Curator")
	if f := d.Files[0]; f.ScoreLow != -50 || f.Score != 0 || f.ScoreHigh != 0 {
		t.Errorf("file scores %d, %d, %d", f.ScoreLow, f.Score, f.ScoreHigh)
	}
}

func TestDecisionHandlesCompoundAV1Conditions(t *testing.T) {
	resolution := customformat.Condition{Name: "2160p", Type: customformat.TypeResolution, Resolution: 2160, Negate: true, Required: true}
	for _, c := range []struct {
		name       string
		score      int
		conditions []customformat.Condition
		file       string // group of the AV1 file
		release    string
		fileScore  int
		verdict    Verdict
	}{
		{"AV1 below 2160p", -1000, []customformat.Condition{title(`\bAV1\b`, false, true), resolution}, "GRP", goodName, 0, NotNeeded},
		{"AV1 from one group", -1000, []customformat.Condition{title(`\bAV1\b`, false, true), group(`^BAD$`)}, "BAD", goodName, 0, NotNeeded},
		// Either is enough, and the group is reason enough without the codec.
		{"AV1 or a bad group", -1000, []customformat.Condition{title(`\bAV1\b`, false, false), title(`-BAD\b`, false, false)}, "BAD", goodName, -1000, Grabbed},
		{"AV1 or a bad group", -1000, []customformat.Condition{title(`\bAV1\b`, false, false), title(`-BAD\b`, false, false)}, "GRP", goodName, 0, NotNeeded},
		{"in one pattern", -1000, []customformat.Condition{title(`AV1|-BAD\b`, false, true)}, "BAD", goodName, -1000, Grabbed},
		// Never names AV1, and still only hits it for its codec.
		{"neither H.264 nor HEVC", -1000, []customformat.Condition{title(`26[45]|HEVC|AVC`, true, true)}, "GRP", goodName, 0, NotNeeded},
		{"bad group, but not in AV1", -1000, []customformat.Condition{title(`\bAV1\b`, true, true), group(`^BAD$`)}, "BAD", goodName, 0, NotNeeded},
		// Bonuses: the file gets what it would have with the release's codec.
		{"HEVC below 2160p", 100, []customformat.Condition{title(`x265|HEVC`, false, true), resolution}, "GRP", named("x265", "GRP"), 100, NotNeeded},
		{"anything but AV1", 100, []customformat.Condition{title(`\bAV1\b`, true, true)}, "GRP", goodName, 100, NotNeeded},
		{"HEVC from a good group", 100, []customformat.Condition{title(`x265`, false, true), group(`^GOOD$`)}, "GOOD", named("x265", "GOOD"), 100, NotNeeded},
		{"HEVC from a good group", 100, []customformat.Condition{title(`x265`, false, true), group(`^GOOD$`)}, "GRP", named("x265", "GOOD"), 0, Grabbed},
	} {
		r := testRules()
		addFormat(&r, c.name, c.score, c.conditions...)
		d := against(t, r, c.release, fileOf("webdl-1080p", named("AV1", c.file)))
		if d.Verdict != c.verdict || d.Files[0].Score != c.fileScore {
			t.Errorf("%s, file by %s: %s with %d for the file, want %s with %d (%s)", c.name, c.file, d.Verdict, d.Files[0].Score, c.verdict, c.fileScore, d.Reason)
		}
	}
	// As a new release the compound rule counts in full.
	r := testRules()
	addFormat(&r, "AV1 below 2160p", -1000, title(`\bAV1\b`, false, true), resolution)
	want(t, decide(t, r, offer(av1Name)), Rejected, CheckMinScore, Failed, "AV1 below 2160p")
}

// Movies and names the parser can't read go by the same rule.
func TestDecisionKeepsAV1InEveryKindOfName(t *testing.T) {
	r := testRules(noAV1, scored{"HEVC", `x265`, 100})
	r.Profile.App = customformat.Radarr
	for i := range r.Formats {
		r.Formats[i].App = customformat.Radarr
	}
	for _, name := range []string{"The.Matrix.1999.1080p.BluRay.AV1-GRP", "AV1.x265-GRP", "AV1"} {
		in := movieInput("The.Matrix.1999.1080p.BluRay.x265-GRP")
		in.Files = []File{{ID: uid(50), Path: "/m.mkv", Quality: "bluray-1080p", Release: name}}
		want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	}
	// The codec has to be a word of the file's own name, not part of another
	// word or in a folder's name.
	r = testRules(scored{"HEVC", `x265`, 100})
	f := fileOf("webdl-1080p", named("H.264", "XAV1"))
	f.Path = "/data/AV1/Frieren/S01E01.mkv"
	want(t, against(t, r, named("x265", "GRP"), f), Grabbed, CheckUpgrade, Passed, "100 is higher than the 0")
}

func TestDecisionCreditsOnlyWhatTheReleaseGetsForItsCodec(t *testing.T) {
	// The file would match with HEVC, but this HEVC release doesn't.
	r := testRules(scored{"Repack", `\bREPACK\b`, 50})
	addFormat(&r, "HEVC from a good group", 100, title(`x265`, false, true), group(`^GOOD$`))
	d := against(t, r, named("REPACK.x265", "GRP"), fileOf("webdl-1080p", named("AV1", "GOOD")))
	want(t, d, Grabbed, CheckUpgrade, Passed, "50 is higher than the 0")
	// Two words for the codec in the file's name don't get a bonus twice, nor
	// one for the codec named twice.
	r = testRules(scored{"twice", `x265.*x265`, 100}, scored{"Repack", `\bREPACK\b`, 50})
	d = against(t, r, named("REPACK.x265", "GRP"), fileOf("webdl-1080p", named("AV1.HEVC", "GRP")))
	want(t, d, Grabbed, CheckUpgrade, Passed, "50 is higher than the 0")
	// A bonus for the word before the group stays the file's own when its
	// name has no codec.
	r = testRules(scored{"WEB of the group", `WEB-DL.*-GRP$`, 70})
	f := fileOf("webdl-1080p", "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-GRP")
	f.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	d = against(t, r, named("x265", "GRP"), f)
	if want(t, d, NotNeeded, CheckUpgrade, Failed, "70 is not higher than 70"); d.Files[0].CodecCredit != 0 || len(d.Files[0].Notes) != 0 {
		t.Errorf("file %+v", d.Files[0])
	}
}

func TestDecisionWeighsCodecPenaltiesOnlyOnTheRelease(t *testing.T) {
	// A mild penalty lets AV1 in, but not to replace the same thing for less
	// than the penalty.
	r := testRules(scored{"AV1", `\bAV1\b`, -50}, scored{"Good group", `-GOOD\b`, 20}, scored{"Bad group", `-BAD$`, -500})
	r.Profile.Settings.MinScore = -100
	want(t, against(t, r, named("AV1", "GOOD"), fileOf("webdl-1080p", av1Name)), NotNeeded, CheckUpgrade, Failed, "-30 is not higher than 0")
	r.Profile.Scores[1].User = ptr(80)
	want(t, against(t, r, named("AV1", "GOOD"), fileOf("webdl-1080p", av1Name)), Grabbed, CheckUpgrade, Passed, "30 is higher than the 0")
	// A group's penalty stays also when the file's name has no codec.
	f := fileOf("webdl-1080p", "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-BAD")
	f.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	want(t, against(t, r, goodName, f), Grabbed, CheckUpgrade, Passed, "0 is higher than the -500")
	// An AV1 rule Curator can't fully read isn't held against the file either.
	unread := customformat.Condition{Name: "?", Type: customformat.TypeUnsupported, Problem: "not known"}
	r = testRules()
	addFormat(&r, "AV1 and something new", -50, title(`\bAV1\b`, false, true), unread)
	want(t, against(t, r, goodName, fileOf("webdl-1080p", av1Name)), NotNeeded, CheckUpgrade, Failed, "0 is not higher than 0")
	addFormat(&r, "Something new", -50, unread)
	r.Profile.Settings.MinScore = -100
	d := against(t, r, goodName, fileOf("webdl-1080p", av1Name))
	want(t, d, NotNeeded, CheckUpgrade, Undecided, "Something new")
	if strings.Contains(d.check(CheckUpgrade).Reason, "AV1 and") {
		t.Errorf("blames a format that isn't held against the file: %s", d.Reason)
	}
}

// A score that upgrades stop at is reached only if it surely is.
func TestDecisionCutoffWithUndecidedPenalty(t *testing.T) {
	r := testRules(scored{"H.264", `H\.264`, 100}, scored{"Good group", `-GOOD\b`, 500})
	addFormat(&r, "Newer than Curator", -50, customformat.Condition{Name: "?", Type: customformat.TypeUnsupported, Problem: "not known"})
	r.Profile.Settings.MinScore, r.Profile.Settings.UpgradeUntilScore = -100, 100
	d := against(t, r, betterName, fileOf("webdl-1080p", goodName))
	want(t, d, NotNeeded, CheckCutoff, Undecided, "Newer than Curator")
}

func TestDecisionExplainsAcquisitionAndRetentionScoreDifferences(t *testing.T) {
	r := testRules(noAV1, scored{"HEVC", `x265`, 100}, scored{"Low quality", `-BAD\b`, -30})
	r.Profile.Settings.MinScore = -20000
	av1 := named("AV1", "BAD")
	asRelease := decide(t, r, offer(av1))
	d := against(t, r, named("x265", "BAD"), fileOf("webdl-1080p", av1))
	want(t, d, NotNeeded, CheckUpgrade, Failed, "70 is not higher than 70")
	want(t, d, NotNeeded, CheckUpgrade, Failed, "AV1")
	f := d.Files[0]
	if f.AcquisitionScore != -10030 || f.AcquisitionScore != asRelease.Score || f.Score != 70 || f.CodecCredit != 100 {
		t.Errorf("scores %d (as a release %d), %d, credit %d", f.AcquisitionScore, asRelease.Score, f.Score, f.CodecCredit)
	}
	notes := strings.Join(f.Notes, "\n")
	for _, s := range []string{`"AV1" (-10000)`, `"HEVC" (100)`, "-10030", "70"} {
		if !strings.Contains(notes, s) {
			t.Errorf("notes don't mention %s:\n%s", s, notes)
		}
	}
	if strings.Contains(notes, "Low quality") {
		t.Errorf("a penalty that counts is said not to:\n%s", notes)
	}
	sum := f.CodecCredit
	for _, x := range f.Formats {
		if x.Counted {
			sum += x.Score
		} else if x.Outcome == customformat.Met && x.NotCountedReason == "" {
			t.Errorf("%s matched and isn't counted, without a reason", x.Name)
		}
	}
	if sum != f.Score {
		t.Errorf("the formats and credit add up to %d, the score is %d", sum, f.Score)
	}
	// Without a difference there's nothing to explain.
	f = against(t, r, goodName, fileOf("webdl-1080p", named("x265", "BAD"))).Files[0]
	if f.AcquisitionScore != f.Score || f.CodecCredit != 0 || len(f.Notes) != 0 {
		t.Errorf("file that isn't AV1: %+v", f)
	}
}

func TestDecisionPreservesFileFlowsAV1Encode(t *testing.T) {
	r := testRules(noAV1, scored{"H.264", `h\.?264`, 100})
	in := offer(goodName) // the very release the file was made from, H.264 at 100
	file := fileOf("webdl-1080p", av1Name)
	file.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	file.Processed = &Processed{By: "FileFlows", Release: goodName, Quality: "webdl-1080p"}
	in.Files = []File{file}
	d := decide(t, r, in)
	want(t, d, NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	if f := d.Files[0]; f.ValuedAs != goodName || f.Score != 100 || f.Processed == nil || !strings.Contains(strings.Join(f.Notes, " "), "FileFlows") {
		t.Errorf("file %+v", f)
	}
	// Not knowing where the encode came from must not cost it its place
	// either: neither its codec nor its name is held against it.
	in.Files[0].Processed = nil
	in.Release.Name = "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL.H.265-GRP"
	d = decide(t, r, in)
	want(t, d, NotNeeded, CheckUpgrade, Failed, "0 is not higher than 0")
	if !strings.Contains(strings.Join(d.Files[0].Notes, " "), "AV1") {
		t.Errorf("doesn't say the penalty was left out: %q", d.Files[0].Notes)
	}
	// A real upgrade still replaces it.
	in.Release.Name = "Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.x265-GRP"
	want(t, decide(t, r, in), Grabbed, CheckUpgrade, Passed, "Bluray")
	// Scaled down on purpose: still worth what it was made from.
	in.Release.Name = goodName
	in.Files[0].Processed = &Processed{By: "FileFlows", Release: goodName, Quality: "webdl-1080p"}
	in.Files[0].Probe = &Probe{Width: 1280, Height: 720, Codec: "av1"}
	want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Failed, "")
	// Without provenance, what the probe saw outranks the old name.
	in.Files[0].Processed = nil
	want(t, decide(t, r, in), Grabbed, CheckUpgrade, Passed, "720p")
}

func TestDecisionAllowsExplicitRuleOverride(t *testing.T) {
	d := decide(t, testRules(noAV1), offer(av1Name))
	o, err := Overrule(d, "  small enough  ", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	if o.Verdict != Override || o.Overridden == nil || o.Overridden.Reason != "small enough" || o.Overridden.Verdict != Rejected ||
		!slices.Equal(o.Overridden.Checks, []CheckKind{CheckMinScore}) || !strings.Contains(o.Reason, "small enough") {
		t.Errorf("override %+v %s", o.Overridden, o.Reason)
	}
	if !reflect.DeepEqual(o.Checks, d.Checks) || d.Verdict != Rejected {
		t.Error("the checks or the original decision changed")
	}
	if _, err := Overrule(d, "  ", testNow); err == nil {
		t.Error("no reason accepted")
	}
	// An undecided check too, and one that said Not needed.
	d = decide(t, testRules(scored{"Broken", "(", -10000}), offer(goodName))
	if _, err := Overrule(d, "fine", testNow); err != nil {
		t.Error(err)
	}
}

func cannotOverride(t *testing.T, r Rules, in Input, reason string) {
	t.Helper()
	d := decide(t, r, in)
	if _, err := Overrule(d, "I want it", testNow); err == nil || !strings.Contains(err.Error(), reason) {
		t.Errorf("%s (%s): got %v, want a refusal mentioning %q", in.Release.Name, d.Verdict, err, reason)
	}
}

func TestDecisionCannotOverrideWrongTitle(t *testing.T) {
	cannotOverride(t, testRules(), offer("One.Piece.S01E01.1080p.WEB-DL-GRP"), "title")
	// Nor together with a rule that may be.
	cannotOverride(t, testRules(noAV1), offer("One.Piece.S01E01.1080p.WEB-DL.AV1-GRP"), "title")
	in := offer(av1Name)
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "81797")}
	cannotOverride(t, testRules(noAV1), in, "title")
	// A test against a library never compared the title.
	in = offer(av1Name)
	in.Title = nil
	cannotOverride(t, testRules(noAV1), in, "title")
}

func TestDecisionCannotOverrideWrongEpisode(t *testing.T) {
	in := offer(av1Name)
	in.Want = []uuid.UUID{uid(12)}
	cannotOverride(t, testRules(), in, "episode")
	cannotOverride(t, testRules(noAV1), in, "episode")
}

func TestDecisionRequiresFailedOverridableCheck(t *testing.T) {
	cannotOverride(t, testRules(), offer(goodName), "nothing to override")
	d, err := Overrule(decide(t, testRules(noAV1), offer(av1Name)), "ok", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Overrule(d, "again", testNow); err == nil {
		t.Error("an override was overridden")
	}
}

func TestDecisionEvaluationIsDeterministic(t *testing.T) {
	r := overlapRules(t, 100, 70, false)
	r.Sizes = sizeRules().Sizes
	in := offer(av1Name)
	in.Release.IDs = []metadata.ID{pid(metadata.TMDB, "209867"), pid(metadata.TVDB, "424536")}
	in.Files = []File{fileOf("webdl-1080p", goodName)}
	before, _ := json.Marshal(in)
	first, _ := json.Marshal(decide(t, r, in))
	for range 20 {
		if again, _ := json.Marshal(decide(t, r, in)); string(again) != string(first) {
			t.Fatalf("the same input gave\n%s\nand\n%s", first, again)
		}
	}
	// One engine used at once gives the same too, and leaves its input alone.
	e, err := NewEngine(r)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string)
	for range 8 {
		go func() {
			d, err := e.Decide(in)
			b, _ := json.Marshal(d)
			if err != nil {
				b = []byte(err.Error())
			}
			done <- string(b)
		}()
	}
	for range 8 {
		if got := <-done; got != string(first) {
			t.Errorf("concurrent use gave %s", got)
		}
	}
	if after, _ := json.Marshal(in); string(after) != string(before) {
		t.Error("the input was changed")
	}
}

func TestDecisionLibraryOnly(t *testing.T) {
	in := offer(goodName)
	in.Title = nil
	d := decide(t, testRules(), in)
	want(t, d, Grabbed, CheckTitle, Skipped, "No title")
	want(t, d, Grabbed, CheckEpisodes, Skipped, "")
	if d.Against != AgainstLibrary || d.TitleID != uuid.Nil || !strings.Contains(d.Reason, "title wasn't checked") {
		t.Errorf("against %q: %s", d.Against, d.Reason)
	}
	want(t, decide(t, testRules(noAV1), func() Input { i := offer(av1Name); i.Title = nil; return i }()), Rejected, CheckMinScore, Failed, "AV1")
}

func movieInput(name string) Input {
	return Input{Release: Release{Name: name, Size: 8 << 30}, Library: metadata.LibraryMovies, Now: testNow, Title: &Title{
		Title: library.Title{ID: uid(1), ItemID: uid(2), Kind: metadata.Movie, Library: metadata.LibraryMovies, SourceProvider: metadata.TMDB,
			SourceID: "603", Name: "The Matrix", Year: 1999},
		Info: metadata.Title{Name: "The Matrix", OriginalLanguage: "en", Year: 1999, Runtime: 136},
		IDs:  []metadata.ID{pid(metadata.TMDB, "603"), pid(metadata.IMDb, "tt0133093")}}}
}

func TestDecisionMovies(t *testing.T) {
	r := testRules()
	r.Profile.App = customformat.Radarr
	want(t, decide(t, r, movieInput("The.Matrix.1999.1080p.BluRay.x264-GRP")), Grabbed, CheckEpisodes, Skipped, "movie")
	want(t, decide(t, r, movieInput("The.Matrix.2021.1080p.BluRay.x264-GRP")), Rejected, CheckTitle, Failed, "2021")
	want(t, decide(t, r, movieInput("The.Matrix.1999.S01E01.1080p.BluRay.x264-GRP")), Rejected, CheckEpisodes, Failed, "S01E01")
	in := movieInput("The.Matrix.1999.1080p.BluRay.x264-GRP")
	in.Files = []File{{ID: uid(50), Path: "/m.mkv", Quality: "bluray-1080p"}}
	want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Failed, "")
}

// What the engine can't judge is an error, not a verdict.
func TestDecisionRefusesIncompleteInput(t *testing.T) {
	r := testRules(noAV1)
	r.Formats = nil
	if _, err := NewEngine(r); err == nil {
		t.Error("a profile whose format is missing was accepted")
	}
	r = testRules()
	r.Profile.Settings.Qualities = nil
	if _, err := NewEngine(r); err == nil {
		t.Error("an unusable profile was accepted")
	}
	e, err := NewEngine(testRules())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Input){
		"no time":              func(in *Input) { in.Now = time.Time{} },
		"no name":              func(in *Input) { in.Release.Name = " " },
		"other library":        func(in *Input) { in.Library = metadata.LibraryTV },
		"other app":            func(in *Input) { in.Library, in.Title = metadata.LibraryMovies, nil },
		"unknown library":      func(in *Input) { in.Library, in.Title = "x", nil },
		"negative size":        func(in *Input) { in.Release.Size = -1 },
		"episode it lacks":     func(in *Input) { in.Want = []uuid.UUID{uid(99)} },
		"files without title":  func(in *Input) { in.Title, in.Files = nil, []File{{}} },
		"unknown file quality": func(in *Input) { in.Files = []File{fileOf("x", "")} },
	} {
		in := offer(goodName)
		change(&in)
		if d, err := e.Decide(in); err == nil {
			t.Errorf("%s: accepted, %s", name, d.Verdict)
		}
	}
}
