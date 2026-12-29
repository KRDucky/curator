// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core.Test/ParserTests (ParsedEpisodeInfoFixture,
// IsPossibleSpecialEpisodeFixture, SeasonNumbersFormatterFixture,
// ValidateParsedEpisodeInfoFixture, CrapParserFixture). Copyright the Sonarr
// contributors. GPL-3.0.
// Curator changes: the random-name test uses a fixed seed; ParseSeasonFolder
// and no-panic tests added.

package parser

// Unit tests ported from Sonarr fixtures that build objects or generate
// names instead of listing release names: ParsedEpisodeInfoFixture,
// IsPossibleSpecialEpisodeFixture, SeasonNumbersFormatterFixture,
// ValidateParsedEpisodeInfoFixture and CrapParserFixture (md5/random).

import (
	"crypto/md5"
	"encoding/hex"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestPossibleSceneSeasonSpecial(t *testing.T) {
	cases := []struct {
		seasons, episodes []int
		want              bool
	}{
		{[]int{2}, []int{0}, true},
		{[]int{0}, []int{0}, false},
		{[]int{}, []int{0}, false},
	}
	for _, c := range cases {
		e := &EpisodeInfo{SeasonNumbers: c.seasons, EpisodeNumbers: c.episodes}
		if got := e.IsPossibleSceneSeasonSpecial(); got != c.want {
			t.Errorf("seasons %v episodes %v: got %v, want %v", c.seasons, c.episodes, got, c.want)
		}
	}
}

func TestPossibleSpecialEpisodeWithoutTitle(t *testing.T) {
	cases := []struct {
		name              string
		seasons, episodes []int
		want              bool
	}{
		{"should_not_treat_files_without_a_series_title_as_a_special", []int{1}, []int{7}, false},
		{"should_return_true_when_episode_numbers_is_empty", []int{1}, nil, true},
		{"should_not_be_possible_special_episode_without_a_season_or_series_title", []int{}, []int{7}, false},
		{"should_be_possible_special_episode_in_season_zero_without_series_title", []int{0}, []int{7}, true},
	}
	for _, c := range cases {
		e := &EpisodeInfo{SeasonNumbers: c.seasons, EpisodeNumbers: c.episodes}
		if got := e.IsPossibleSpecialEpisode(); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestEpisodeInfoString(t *testing.T) {
	for _, c := range []struct {
		seasons []int
		want    string
	}{
		{[]int{1, 2, 3}, "Seasons 01-03"},
		{[]int{1, 3, 5}, "Seasons 01, 03, 05"},
		{[]int{2}, "Season 02"},
		{[]int{}, "[Unknown Season]"},
	} {
		e := &EpisodeInfo{SeriesTitle: "Series Title", SeasonNumbers: c.seasons, FullSeason: true}
		if got := e.String(); !strings.Contains(got, c.want) {
			t.Errorf("%v: %q doesn't contain %q", c.seasons, got, c.want)
		}
	}
	e := &EpisodeInfo{SeriesTitle: "Series Title", SeasonNumbers: []int{2}, EpisodeNumbers: []int{5, 6}}
	if got := e.String(); !strings.Contains(got, "S02E05-06") {
		t.Errorf("%q doesn't contain S02E05-06", got)
	}
}

func TestFormatSeasonNumbers(t *testing.T) {
	for _, c := range []struct {
		seasons []int
		width   int
		want    string
	}{
		{[]int{2}, 1, "Season 2"},
		{[]int{2, 2}, 1, "Season 2"},
		{[]int{1, 2, 3}, 1, "Seasons 1-3"},
		{[]int{3, 1, 2}, 1, "Seasons 1-3"},
		{[]int{1, 3, 5}, 1, "Seasons 1, 3, 5"},
		{[]int{2}, 2, "Season 02"},
		{[]int{1, 2}, 2, "Seasons 01-02"},
		{[]int{1, 3}, 2, "Seasons 01, 03"},
	} {
		if got := FormatSeasonNumbers(c.seasons, c.width); got != c.want {
			t.Errorf("%v/%d: got %q, want %q", c.seasons, c.width, got, c.want)
		}
	}
}

func TestValidateForSeriesType(t *testing.T) {
	notDaily := &EpisodeInfo{}
	daily := &EpisodeInfo{AirDate: "2018-05-21"}
	if !ValidateForSeriesType(notDaily, SeriesTypeStandard) {
		t.Error("non-daily parse should fit a standard series")
	}
	if !ValidateForSeriesType(daily, SeriesTypeDaily) {
		t.Error("daily parse should fit a daily series")
	}
	if ValidateForSeriesType(daily, SeriesTypeStandard) {
		t.Error("daily parse shouldn't fit a standard series")
	}
}

// CrapParserFixture.should_not_parse_md5: a chain of 100 MD5 hex digests.
func TestMD5NamesDontParse(t *testing.T) {
	hash := "CRAPPY TEST SEED"
	for range 100 {
		sum := md5.Sum([]byte(hash))
		hash = strings.ToUpper(hex.EncodeToString(sum[:]))
		if _, ok := ParseEpisode(hash); ok {
			t.Errorf("%s parsed", hash)
		}
	}
}

// CrapParserFixture.should_not_parse_random: random alphanumeric strings of
// 32 and 40 characters (fixed seed, so failures reproduce).
func TestRandomNamesDontParse(t *testing.T) {
	const charset = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	r := rand.New(rand.NewPCG(1, 2))
	for _, length := range []int{32, 40} {
		for range 500 {
			b := make([]byte, length)
			for i := range b {
				b[i] = charset[r.IntN(len(charset))]
			}
			if _, ok := ParseEpisode(string(b)); ok {
				t.Errorf("%s parsed", b)
			}
		}
	}
}

func TestParseSeasonFolder(t *testing.T) {
	for _, c := range []struct {
		name string
		want int
		ok   bool
	}{
		{"Season 3", 3, true},
		{"S02", 2, true},
		{"Series.Title.S04.1080p.BluRay.x264-GRP", 4, true},
		{"Extras", 0, false},
	} {
		got, ok := ParseSeasonFolder(c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("%q: got %d,%v want %d,%v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// Untrusted names must never panic, whatever their shape.
func TestParseNeverPanics(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	pieces := []string{"[", "]", "(", ")", "S01", "E02", "-", ".", " ", "1080p", "第", "话", "１", "٢", "2024", "13.5", "~", "/", "\\", "Part", "x", "ep", "\x00", "�"}
	for range 1000 {
		var b strings.Builder
		for range r.IntN(20) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		s := b.String()
		ParseEpisode(s)
		ParseEpisodePath(s)
		ParseSeasonTitle(s)
		ParseReleaseGroup(s)
		CleanSeriesTitle(s)
		NormalizeEpisodeTitle(s)
	}
}

// Ranges expand to at most maxEpisodeSpan episode or absolute numbers and
// maxSeasonSpan seasons; one more makes the whole name not recognised.
func TestEpisodeSpanLimits(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int // expected count; 0 means no parse
		get  func(*EpisodeInfo) []int
	}{
		{"Title S01 ep00001 ep01000", 1000, func(e *EpisodeInfo) []int { return e.EpisodeNumbers }},
		{"Title S01 ep00001 ep01001", 0, nil},
		{"[Grp] Title - 0001~1000", 1000, func(e *EpisodeInfo) []int { return e.AbsoluteEpisodeNumbers }},
		{"[Grp] Title - 0001~1001", 0, nil},
		{"Title S0001E01 S0100E02", 100, func(e *EpisodeInfo) []int { return e.SeasonNumbers }},
		{"Title S0001E01 S0101E02", 0, nil},
	} {
		info, ok := ParseEpisode(tc.name)
		switch {
		case tc.n == 0 && ok:
			t.Errorf("%s: parsed, want not recognised", tc.name)
		case tc.n > 0 && !ok:
			t.Errorf("%s: not recognised, want %d numbers", tc.name, tc.n)
		case tc.n > 0 && len(tc.get(info)) != tc.n:
			t.Errorf("%s: %d numbers, want %d", tc.name, len(tc.get(info)), tc.n)
		}
	}
}

// The release-group helpers read untrusted names on their own, so they
// refuse names over MaxNameLength (their patterns slow down on long input).
func TestReleaseGroupHelpersCapLength(t *testing.T) {
	short := "Show.Name.S01E01.720p.HDTV.x264-GRP"
	long := strings.Repeat("Ab.", MaxNameLength) + short
	if ParseReleaseGroup(short) != "GRP" || ParseMovieReleaseGroup(short) != "GRP" {
		t.Fatal("control names lost their group")
	}
	if g := ParseReleaseGroup(long); g != "" {
		t.Errorf("ParseReleaseGroup on a long name = %q, want \"\"", g)
	}
	if g := ParseMovieReleaseGroup(long); g != "" {
		t.Errorf("ParseMovieReleaseGroup on a long name = %q, want \"\"", g)
	}
}

// TestBilingualSeasonWithoutSpace is the real M5.8 Sonarr capture gap:
// both titles explicitly name the same season, with no whitespace before '('.
func TestBilingualSeasonWithoutSpace(t *testing.T) {
	name := "Книга Боби Фетта(Сезон 1) / Series Title(Season 1) (2021) WEB-DLRip Ukr/Eng"
	got, ok := ParseEpisode(name)
	if !ok || !got.FullSeason || len(got.SeasonNumbers) != 1 || got.SeasonNumbers[0] != 1 ||
		len(got.EpisodeNumbers) != 0 || len(got.AbsoluteEpisodeNumbers) != 0 ||
		got.SeriesTitle != "Series Title" || !strings.Contains(strings.Join(got.SeriesTitleInfo.AllTitles, "|"), "Книга Боби Фетта") {
		t.Fatalf("expected both titles and season 1, got %+v", got)
	}
}

func TestBilingualSeasonWithoutSpaceConflictingNumbers(t *testing.T) {
	name := "Книга Боби Фетта(Сезон 1) / Series Title(Season 2) (2021) WEB-DLRip Ukr/Eng"
	if got, ok := ParseEpisode(name); ok {
		t.Fatalf("conflicting bilingual season numbers must not be guessed: %+v", got)
	}
}
