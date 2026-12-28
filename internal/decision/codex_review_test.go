package decision

import (
	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"strings"
	"testing"
)

// The seven TestReview tests are from Codex's review of pull request 24, as
// given. The rest cover the cases around them.

func TestReviewIndexerEchoUntrackedWrongTitle(t *testing.T) {
	in := offer("One.Piece.S01E01.1080p.WEB-DL-GRP")
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	d := decide(t, testRules(), in)
	want(t, d, Rejected, CheckTitle, Failed, "One Piece")
}
func TestReviewIndexerEchoWrongYear(t *testing.T) {
	in := offer("Frieren.Beyond.Journeys.End.1999.S01E01.1080p.WEB-DL-GRP")
	in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "1999")
}
func TestReviewAmbiguousMapping(t *testing.T) {
	r := testRules()
	r.Anime = animelists.NewIndex([]animelists.AniDBEntry{
		{AniDBID: 500, TVDBID: 81797, Name: "One Piece"},
		{AniDBID: 501, TVDBID: 424536, Name: "Frieren"},
	}, []animelists.FribbEntry{
		{AniDBID: 500, AniListID: 505},
		{AniDBID: 501, AniListID: 505},
	})
	in := offer("Sousou no Frieren {anilist-505} - S01E01 (WEB-DL 1080p)-GRP")
	if n := len(r.Anime.Lookup(metadata.Series, pid(metadata.AniList, "505"))); n != 2 {
		t.Fatalf("fixture entry count=%d", n)
	}
	d := decide(t, r, in)
	want(t, d, Rejected, CheckTitle, Failed, "")
}
func TestReviewSeasonSpecificIDConflictsWithEpisode(t *testing.T) {
	entries, err := animelists.ParseAnimeLists(strings.NewReader(`<anime-list><anime anidbid="18886" tvdbid="424536" defaulttvdbseason="2"><name>Sousou no Frieren 2</name></anime></anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	r := testRules()
	r.Anime = animelists.NewIndex(entries, nil)
	in := offer("Sousou no Frieren {anidb-18886} - S01E01 (WEB-DL 1080p)-GRP")
	d := decide(t, r, in)
	t.Logf("coverage: %+v", d.Coverage)
	want(t, d, Rejected, CheckEpisodes, Failed, "")
}
func TestReviewAV1GroupPenaltyNotCodec(t *testing.T) {
	r := testRules(noAV1, scored{"Unwanted group", "-AVC$", -500})
	f := fileOf("webdl-1080p", named("AV1", "AVC"))
	d := against(t, r, goodName, f)
	t.Logf("file score: %d; %v", d.Files[0].Score, d.Files[0].Notes)
	want(t, d, Grabbed, CheckUpgrade, Passed, "")
}
func TestReviewAV1KnownResolutionForCompoundBonus(t *testing.T) {
	r := testRules(noAV1)
	addFormat(&r, "1080p HEVC", 100, title(`x265`, false, true), customformat.Condition{Name: "1080p", Type: customformat.TypeResolution, Resolution: 1080, Required: true})
	f := fileOf("webdl-1080p", "")
	f.Path = "/data/anime/Frieren/Frieren - S01E01 [AV1].mkv"
	f.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	d := against(t, r, named("x265", "GRP"), f)
	t.Logf("file score %d, quality %s; %v", d.Files[0].Score, d.Files[0].Quality, d.Files[0].Notes)
	want(t, d, NotNeeded, CheckUpgrade, Failed, "")
}
func TestReviewAV1ProbeOverridesDeprecatedFileName(t *testing.T) {
	r := testRules(noAV1, scored{"HEVC", `x265`, 100})
	f := fileOf("webdl-1080p", goodName)
	f.Path = "/data/anime/Frieren/Frieren - S01E01 [AV1].mkv"
	f.Probe = &Probe{Width: 1920, Height: 1080, Codec: "h264"}
	d := against(t, r, named("x265", "GRP"), f)
	want(t, d, Grabbed, CheckUpgrade, Passed, "")
}

func animeLists(t *testing.T, xml string, fribb ...animelists.FribbEntry) *animelists.Index {
	t.Helper()
	entries, err := animelists.ParseAnimeLists(strings.NewReader("<anime-list>" + xml + "</anime-list>"))
	if err != nil {
		t.Fatal(err)
	}
	return animelists.NewIndex(entries, fribb)
}

func TestDecisionMatchesKnownNamesWithoutAnyID(t *testing.T) {
	r := testRules()
	r.Anime = animeLists(t, `<anime anidbid="18886" tvdbid="424536" defaulttvdbseason="2"><name>Sousou no Frieren 2</name></anime>`)
	for _, name := range []string{goodName, "Frieren.Beyond.Journeys.End.2023.S01E01.1080p.WEB-DL-GRP", "Frieren.at.the.Funeral.S01E01.1080p.WEB-DL-GRP",
		groupTag + "Sousou no Frieren - 01 (WEB 1080p)", groupTag + "葬送のフリーレン - 01 (WEB 1080p)"} {
		d := decide(t, r, offer(name))
		want(t, d, Grabbed, CheckTitle, Passed, "Matches")
		if d.Identity.Verified || len(d.Identity.IDs) != 0 {
			t.Errorf("%s: identity %+v", name, d.Identity)
		}
	}
}

func TestDecisionTaggedIDDoesNotOutweighYearOrOtherTitle(t *testing.T) {
	// A tag alone identifies a name Curator doesn't know.
	want(t, decide(t, testRules(), offer("Fri Ren {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP")), Grabbed, CheckTitle, Passed, "Matched by TVDB ID 424536")
	want(t, decide(t, testRules(), offer("Fri Ren (2023) {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP")), Grabbed, CheckTitle, Passed, "Matched by TVDB ID 424536")
	for _, name := range []string{"Fri Ren (1999) {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP", "Frieren Beyond Journeys End (1999) {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP"} {
		want(t, decide(t, testRules(), offer(name)), Rejected, CheckTitle, Failed, "1999")
		cannotOverride(t, testRules(), offer(name), "title")
	}
	in := offer("One Piece {tvdb-424536} - S01E01 (WEB-DL 1080p)-GRP")
	in.Title.Others = []library.Title{{ID: uid(90), ItemID: uid(91), Kind: metadata.Series, Name: "One Piece", Year: 1999}}
	want(t, decide(t, testRules(), in), Rejected, CheckTitle, Failed, "that of One Piece")
	// Movies go by the same rules.
	r := testRules()
	r.Profile.App = customformat.Radarr
	want(t, decide(t, r, movieInput("Matriks (1999) {tmdb-603} 1080p BluRay x264-GRP")), Grabbed, CheckTitle, Passed, "Matched by TMDB ID 603")
	want(t, decide(t, r, movieInput("Matriks (2021) {tmdb-603} 1080p BluRay x264-GRP")), Rejected, CheckTitle, Failed, "2021")
	in = movieInput("The.Matrix.Resurrections.2021.1080p.BluRay.x264-GRP")
	in.Release.IDs = []metadata.ID{pid(metadata.TMDB, "603"), pid(metadata.IMDb, "tt0133093")}
	want(t, decide(t, r, in), Rejected, CheckTitle, Failed, "Resurrections")
}

func TestDecisionCannotOverrideEchoedOrContradictoryIDs(t *testing.T) {
	r := testRules(noAV1)
	r.Anime = animeLists(t, `<anime anidbid="18886" tvdbid="424536" defaulttvdbseason="2"><name>Sousou no Frieren 2</name></anime>`)
	for name, check := range map[string]string{
		"One.Piece.S01E01.1080p.WEB-DL.AV1-GRP":                        "title",
		"Frieren.Beyond.Journeys.End.1999.S01E01.1080p.WEB-DL.AV1-GRP": "title",
		"Sousou no Frieren {anidb-18886} - S01E01 (WEB-DL 1080p AV1)":  "episode",
	} {
		in := offer(name)
		in.Release.IDs = []metadata.ID{pid(metadata.TVDB, "424536")}
		cannotOverride(t, r, in, check)
	}
}

func TestDecisionRejectsDirectIDConflictDespiteAnimeLists(t *testing.T) {
	// The lists tie tvdb-5 and imdb-tt0000005 to this title's AniList ID, and
	// the title has another ID at each provider.
	r := testRules()
	r.Anime = animelists.NewIndex([]animelists.AniDBEntry{{AniDBID: 17617, TVDBID: 5, IMDbIDs: []string{"tt0000005"}}},
		[]animelists.FribbEntry{{AniDBID: 17617, AniListID: 154587}})
	for _, tag := range []string{"tvdb-5", "imdb-tt0000005"} {
		name := "Sousou no Frieren {" + tag + "} - S01E01 (WEB-DL 1080p)-GRP"
		d := decide(t, r, offer(name))
		want(t, d, Rejected, CheckTitle, Failed, tag)
		cannotOverride(t, r, offer(name), "title")
		// From the indexer, and beside a good one, it's the same.
		in := offer(goodName)
		p, v, _ := strings.Cut(tag, "-")
		in.Release.IDs = []metadata.ID{pid(metadata.TMDB, "209867"), pid(metadata.Provider(p), v)}
		want(t, decide(t, r, in), Rejected, CheckTitle, Failed, tag)
	}
}

func TestDecisionRejectsDirectIDConflictBesideAListedMatch(t *testing.T) {
	// An entry of this very series, which the lists give an IMDb ID and a TMDB
	// ID other than the title's.
	r := testRules()
	r.Anime = animelists.NewIndex([]animelists.AniDBEntry{{AniDBID: 17617, TVDBID: 424536, TMDBTV: 6, IMDbIDs: []string{"tt0000006"}}}, nil)
	for _, tag := range []string{"tmdb-6", "imdb-tt0000006"} {
		want(t, decide(t, r, offer("Sousou no Frieren {"+tag+"} - S01E01 (WEB-DL 1080p)-GRP")), Rejected, CheckTitle, Failed, tag)
	}
}

func TestDecisionRejectsAnimeListConflictInAnyOrder(t *testing.T) {
	for _, ids := range [][2]int{{500, 501}, {501, 500}} { // looked up in AniDB order
		for _, swap := range []bool{false, true} {
			entries := []animelists.AniDBEntry{{AniDBID: ids[0], TVDBID: 81797, Name: "One Piece"}, {AniDBID: ids[1], TVDBID: 424536, Name: "Frieren"}}
			links := []animelists.FribbEntry{{AniDBID: ids[0], AniListID: 505}, {AniDBID: ids[1], AniListID: 505}}
			if swap {
				entries[0], entries[1], links[0], links[1] = entries[1], entries[0], links[1], links[0]
			}
			r := testRules()
			r.Anime = animelists.NewIndex(entries, links)
			d := decide(t, r, offer("Sousou no Frieren {anilist-505} - S01E01 (WEB-DL 1080p)-GRP"))
			want(t, d, Rejected, CheckTitle, Failed, "One Piece")
		}
	}
}

func TestDecisionAcceptsSeveralCoursOfOneSeries(t *testing.T) {
	r := testRules()
	// One ID on two cours, and entries that IMDb and TMDB list apart. TVDB,
	// which numbers this title, has them all under it.
	r.Anime = animelists.NewIndex([]animelists.AniDBEntry{
		{AniDBID: 1, TVDBID: 424536, TVDBSeason: animelists.Season{Number: 1, Set: true}},
		{AniDBID: 2, TVDBID: 424536, TVDBSeason: animelists.Season{Number: 1, Set: true}, TVDBOffset: 2},
		{AniDBID: 3, TVDBID: 424536, TVDBSeason: animelists.Season{Number: 2, Set: true}, TMDBTV: 77, IMDbIDs: []string{"tt7777777"}},
	}, []animelists.FribbEntry{{AniDBID: 1, AniListID: 505}, {AniDBID: 2, AniListID: 505}, {AniDBID: 3, MALID: 33}})
	for _, name := range []string{"{anilist-505} - S01E01", "{anilist-505} - S01E03", "{anidb-1} - S01E02", "{anidb-2} - S01E03", "{anidb-3} - S02E01", "{mal-33} - S02E02"} {
		d := decide(t, r, offer("Sousou no Frieren "+name+" (WEB-DL 1080p)-GRP"))
		want(t, d, Grabbed, CheckTitle, Passed, "confirmed by")
		want(t, d, Grabbed, CheckEpisodes, Passed, name[len(name)-6:])
	}
}

func TestDecisionSeasonIDLimitsTheEpisodes(t *testing.T) {
	// The first season in two cours, the second as one, a special of the
	// first that the lists place, and a film between the two.
	lists := animeLists(t, `
		<anime anidbid="1" tvdbid="424536" defaulttvdbseason="1"><name>A</name><mapping-list><mapping anidbseason="0" tvdbseason="0">;1-1;</mapping></mapping-list></anime>
		<anime anidbid="2" tvdbid="424536" defaulttvdbseason="1" episodeoffset="2"><name>B</name></anime>
		<anime anidbid="3" tvdbid="424536" defaulttvdbseason="2"><name>C</name></anime>
		<anime anidbid="4" tvdbid="424536" defaulttvdbseason="0" episodeoffset="1"><name>Film</name></anime>
		<anime anidbid="5" tvdbid="424536"><name>Not placed</name></anime>`)
	for _, c := range []struct {
		name    string
		indexer string // an AniDB ID from the indexer
		has     string // the first episode covered; "" when it's rejected
	}{
		{"{anidb-1} - S01E01", "", "S01E01"},
		{"{anidb-1} - S01E03", "", ""}, // the second cour's
		{"{anidb-2} - S01E03", "", "S01E03"},
		{"{anidb-2} - S01E02", "", ""},
		{"{anidb-3} - S02E01", "", "S02E01"},
		{"{anidb-3} - S01E01", "", ""},
		{"{anidb-1} - S02E01", "", ""},
		{"{anidb-1} - S01E01E02", "", "S01E01"},
		{"{anidb-1} - S01E02E03", "", ""}, // half of it
		{"{anidb-1} {anidb-2} - S01E02E03", "", "S01E02"},
		{"{anidb-1} {anidb-3} - S01E01", "", ""}, // one of them is wrong
		// The indexer's IDs count against a release too.
		{"- S01E01", "1", "S01E01"},
		{"- S01E01", "3", ""},
		{"- S02E01", "3", "S02E01"},
		// Absolute numbers: 3 is S01E03, and 5 is S02E02.
		{"- 03", "2", "S01E03"},
		{"- 03", "3", ""},
		{"- 05", "3", "S02E02"},
		{"- 05", "1", ""},
		{"{anidb-3} - 05", "", "S02E02"},
		{"{anidb-3} - 01", "", ""}, // the series' first or the season's
		// Season packs.
		{"{anidb-1} {anidb-2} - S01", "", "S01E01"},
		{"{anidb-1} - S01", "", ""}, // only its first cour
		{"{anidb-3} - S01", "", ""},
		{"- S01", "3", ""},
		// Specials, and an entry that the lists don't place.
		{"{anidb-1} - S00E01", "", "S00E01"},
		{"{anidb-3} - S00E01", "", ""},
		{"{anidb-4} - S00E02", "", "S00E02"},
		{"{anidb-4} - S01E01", "", ""},
		{"{anidb-3} - S00E03", "", "S00E03"}, // no entry has it, so nothing says it isn't
		{"{anidb-5} - S01E01", "", "S01E01"},
	} {
		r := testRules()
		r.Anime = lists
		in := offer("Sousou no Frieren " + c.name + " (WEB-DL 1080p)-GRP")
		for i := 1; i <= 3; i++ {
			in.Title.Episodes = append(in.Title.Episodes, library.Episode{ID: uid(byte(30 + i)), TitleID: in.Title.ID, Season: 0, Number: i, Aired: testNow.AddDate(0, 0, -50)})
		}
		if c.indexer != "" {
			in.Release.IDs = []metadata.ID{pid(metadata.AniDB, c.indexer)}
		}
		d := decide(t, r, in)
		if c.has == "" {
			want(t, d, Rejected, CheckEpisodes, Failed, "")
			if d.check(CheckTitle).Outcome != Passed || len(d.Files) != 0 {
				t.Errorf("%s: %+v", in.Release.Name, d.Checks)
			}
			cannotOverride(t, r, in, "episode")
			continue
		}
		want(t, d, Grabbed, CheckEpisodes, Passed, c.has)
		if d.Coverage == nil || len(d.Coverage.Episodes) == 0 || d.Coverage.Episodes[0].Code != c.has {
			t.Errorf("%s: coverage %+v", in.Release.Name, d.Coverage)
		}
	}
	// The lists follow the provider's own order, not one the user chose.
	r := testRules()
	r.Anime = lists
	in := offer("Sousou no Frieren {anidb-3} - S01E01 (WEB-DL 1080p)-GRP")
	in.Title.Ordering = "dvd"
	want(t, decide(t, r, in), Grabbed, CheckEpisodes, Passed, "S01E01")
}

func TestDecisionCodecWordsInGroupAndTitleAreNotTheCodec(t *testing.T) {
	// A file from a group called AV1 isn't AV1 when its name gives a codec.
	r := testRules(scored{"HEVC", `x265`, 100})
	want(t, against(t, r, named("x265", "GRP"), fileOf("webdl-1080p", named("H.264", "AV1"))), Grabbed, CheckUpgrade, Passed, "100 is higher than the 0")
	// Without another codec it is taken for one, as is one the parser reads as
	// half of the group.
	for _, name := range []string{"Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-AV1", "Frieren.Beyond.Journeys.End.S01E01.WEB-DL.1080p-AV1-GRP"} {
		want(t, against(t, r, named("x265", "GRP"), fileOf("webdl-1080p", name)), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	}
	// The parser takes this one for part of the title, and the title has none.
	want(t, against(t, r, named("x265", "GRP"), fileOf("webdl-1080p", "Frieren.Beyond.Journeys.End.AV1.S01E01.1080p.WEB-DL-GRP")), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	// A title with AV1 in it.
	for _, c := range []struct {
		file string
		v    Verdict
	}{{"AV1.Story.S01E01.1080p.WEB-DL.H.264-GRP", Grabbed}, {"AV1.Story.S01E01.1080p.WEB-DL.AV1-GRP", NotNeeded}} {
		in := offer("AV1.Story.S01E01.1080p.WEB-DL.x265-GRP")
		in.Title.Name = "AV1 Story"
		in.Files = []File{fileOf("webdl-1080p", c.file)}
		if d := decide(t, r, in); d.Verdict != c.v {
			t.Errorf("%s: %s (%s)", c.file, d.Verdict, d.Reason)
		}
	}
	// A rule on that title is about the title, on both sides.
	r = testRules(noAV1, scored{"The title", `^AV1\.Story`, 40}, scored{"HEVC", `x265`, 100})
	r.Profile.Settings.MinScore = -100000
	in := offer("AV1.Story.S01E01.1080p.WEB-DL.x265-GRP")
	in.Title.Name = "AV1 Story"
	in.Files = []File{fileOf("webdl-1080p", "AV1.Story.S01E01.1080p.WEB-DL.AV1-GRP")}
	if d := decide(t, r, in); !strings.Contains(strings.Join(d.Files[0].Notes, " "), `"HEVC" (100)`) || d.Files[0].CodecCredit != 100 {
		t.Errorf("file %+v", d.Files[0])
	}
}

func TestDecisionCodecLikeGroupKeepsItsRules(t *testing.T) {
	for _, g := range []string{"AVC", "HEVC", "x265"} {
		file := fileOf("webdl-1080p", named("AV1", g))
		// Penalties and bonuses for the group count, by title or by group.
		for _, c := range []struct {
			score int
			v     Verdict
		}{{-500, Grabbed}, {50, NotNeeded}} {
			r := testRules(noAV1, scored{"By title", "-" + g + "$", c.score})
			d := against(t, r, named("H.264", "GRP"), file)
			if d.Verdict != c.v || d.Files[0].Score != c.score {
				t.Errorf("%s by title: %s, file %d, want %s, %d", g, d.Verdict, d.Files[0].Score, c.v, c.score)
			}
			r = testRules(noAV1)
			addFormat(&r, "By group", c.score, group("^"+g+"$"))
			if d := against(t, r, named("H.264", "GRP"), file); d.Verdict != c.v || d.Files[0].Score != c.score {
				t.Errorf("%s by group: %s, file %d, want %s, %d", g, d.Verdict, d.Files[0].Score, c.v, c.score)
			}
		}
		// Its AV1 penalty and the release's codec bonus still don't.
		r := testRules(noAV1, scored{"H.264", `H\.264`, 100})
		want(t, against(t, r, named("H.264", g), file), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
		// Compound: AV1 from this group is about the codec.
		r = testRules()
		addFormat(&r, "AV1 from it", -500, title(`\bAV1\b`, false, true), group("^"+g+"$"))
		want(t, against(t, r, named("H.264", "GRP"), file), NotNeeded, CheckUpgrade, Failed, "0 is not higher than 0")
	}
	// The group in front, at the end after a dash, and followed by a tag.
	for _, name := range []string{"[AVC] Frieren Beyond Journeys End - S01E01 [1080p][WEB-DL][AV1]", "Frieren Beyond Journeys End - S01E01 [1080p] [WEB-DL] [AV1] - AVC", named("AV1", "AVC") + "[rartv]"} {
		r := testRules(noAV1, scored{"The group", `^\[AVC\]|- ?AVC(\[|$)`, -500})
		want(t, against(t, r, goodName, fileOf("webdl-1080p", name)), Grabbed, CheckUpgrade, Passed, "0 is higher than the -500")
	}
	// Probed as AV1, with no codec in its name but that of the group.
	r := testRules(noAV1, scored{"The group", "-AVC$", -500})
	f := fileOf("webdl-1080p", "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-AVC")
	f.Probe = &Probe{Width: 1920, Height: 1080, Codec: "av1"}
	want(t, against(t, r, goodName, f), Grabbed, CheckUpgrade, Passed, "0 is higher than the -500")
}

func TestDecisionValuesFilesByTheirKnownQuality(t *testing.T) {
	compound := func(score int, res int) Rules {
		r := testRules(noAV1)
		addFormat(&r, "HEVC at a resolution", score, title(`x265`, false, true), customformat.Condition{Name: "r", Type: customformat.TypeResolution, Resolution: res, Required: true})
		return r
	}
	bare := func(quality string) File {
		f := fileOf(quality, "")
		f.Path = "/data/anime/Frieren/Frieren - S01E01 [AV1].mkv"
		return f
	}
	// The stored quality is enough, without a probe, also if the name can't be
	// read at all.
	want(t, against(t, compound(100, 1080), named("x265", "GRP"), bare("webdl-1080p")), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	odd := bare("webdl-1080p")
	odd.Path = "/data/anime/Frieren/AV1.mkv"
	want(t, against(t, compound(100, 1080), named("x265", "GRP"), odd), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	r := compound(100, 1080)
	r.Profile.App = customformat.Radarr
	for i := range r.Formats {
		r.Formats[i].App = customformat.Radarr
	}
	for _, path := range []string{"/m/AV1.mkv", "/m/The Matrix (1999) [AV1].mkv"} {
		in := movieInput("The.Matrix.1999.1080p.BluRay.x265-GRP")
		in.Files = []File{{ID: uid(50), Path: path, Quality: "bluray-1080p"}}
		want(t, decide(t, r, in), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	}
	// Source conditions go by it too.
	r = testRules(noAV1)
	addFormat(&r, "HEVC WEB-DL", 100, title(`x265`, false, true), customformat.Condition{Name: "s", Type: customformat.TypeSource, Source: "web", Required: true})
	addFormat(&r, "HEVC WEB-DL", 100, title(`x265`, false, true), customformat.Condition{Name: "s", Type: customformat.TypeSource, Source: "webdl", Required: true})
	d := against(t, r, named("x265", "GRP"), bare("webdl-1080p"))
	if d.Verdict != NotNeeded || d.Files[0].Score != d.Score {
		t.Errorf("source: %s, %d against %d", d.Verdict, d.Score, d.Files[0].Score)
	}
	// A better resolution or source is still an upgrade, and what the probe
	// saw outranks what was recorded.
	r = compound(100, 1080)
	want(t, against(t, r, named("x265", "GRP"), bare("webdl-720p")), Grabbed, CheckUpgrade, Passed, "WEBDL-720p")
	small := bare("webdl-1080p")
	small.Probe = &Probe{Width: 1280, Height: 720, Codec: "av1"}
	d = against(t, r, named("x265", "GRP"), small)
	want(t, d, Grabbed, CheckUpgrade, Passed, "WEBDL-720p")
	if d.Files[0].Score != 0 {
		t.Errorf("a 720p file has the bonus for 1080p: %+v", d.Files[0])
	}
	want(t, against(t, r, "Frieren.Beyond.Journeys.End.S01E01.1080p.BluRay.x265-GRP", bare("webdl-1080p")), Grabbed, CheckUpgrade, Passed, "Bluray")
	// Files in other codecs are valued by it as well.
	r = testRules()
	addFormat(&r, "1080p", 30, customformat.Condition{Name: "r", Type: customformat.TypeResolution, Resolution: 1080, Required: true})
	f := bare("webdl-1080p")
	f.Path = "/data/anime/Frieren/Frieren - S01E01.mkv"
	want(t, against(t, r, goodName, f), NotNeeded, CheckUpgrade, Failed, "30 is not higher than 30")
}

func TestDecisionProbeDecidesTheCodec(t *testing.T) {
	probe := func(f File, codec string) File {
		f.Probe = &Probe{Width: 1920, Height: 1080, Codec: codec}
		return f
	}
	r := testRules(noAV1, scored{"H.264", `[xh]\.?264`, 10}, scored{"HEVC", `x265|HEVC`, 100})
	r.Profile.Settings.MinScore = -100000
	av1 := fileOf("webdl-1080p", av1Name)
	// Named AV1 everywhere and really H.264: neither protected nor penalised.
	for _, codec := range []string{"h264", "H264"} {
		d := against(t, r, named("x265", "GRP"), probe(av1, codec))
		want(t, d, Grabbed, CheckUpgrade, Passed, "100 is higher than the 10 ")
		if !strings.Contains(strings.Join(d.Files[0].Notes, " "), "the video is "+codec) {
			t.Errorf("notes %q", d.Files[0].Notes)
		}
	}
	want(t, against(t, r, named("x265", "GRP"), probe(av1, "hevc")), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	// Named H.264 or nothing, and really AV1: protected.
	for _, name := range []string{goodName, "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-GRP"} {
		want(t, against(t, r, named("x265", "GRP"), probe(fileOf("webdl-1080p", name), "av1")), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	}
	// A codec no format knows, and a name that agrees in part.
	want(t, against(t, r, named("x265", "GRP"), probe(av1, "prores")), Grabbed, CheckUpgrade, Passed, "100 is higher than the 0 ")
	want(t, against(t, r, named("x265", "GRP"), probe(fileOf("webdl-1080p", named("AV1.H.264", "GRP")), "h264")), Grabbed, CheckUpgrade, Passed, "100 is higher than the 10 ")
	// It's known even if no name says it, and the file's own word for it stays.
	want(t, against(t, r, named("x265", "GRP"), probe(fileOf("webdl-1080p", "Frieren.Beyond.Journeys.End.S01E01.1080p.WEB-DL-GRP"), "h264")), Grabbed, CheckUpgrade, Passed, "100 is higher than the 10 ")
	x := testRules(scored{"x265 encodes", `x265`, 100})
	want(t, against(t, x, named("x265", "GRP"), probe(fileOf("webdl-1080p", named("AV1.x265", "GRP")), "hevc")), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	// What a processed file was made from had its own codec.
	made := probe(av1, "av1")
	made.Processed = &Processed{By: "FileFlows", Release: goodName, Quality: "webdl-1080p"}
	want(t, against(t, r, named("VP9", "GRP"), made), NotNeeded, CheckUpgrade, Failed, "0 is not higher than 10,")
	// Without a probe, or with one that found no codec, the names decide.
	for _, f := range []File{av1, probe(av1, "")} {
		want(t, against(t, r, named("x265", "GRP"), f), NotNeeded, CheckUpgrade, Failed, "100 is not higher than 100")
	}
}
