package parser

// Corpus test for the episode parser: every testdata/parser/episode-*.json
// file. Each file is one fixture family (single, multi, absolute, daily,
// season, mini-series, special, path, reject, hashed, unicode, release-group,
// normalize, series-title, anime-metadata, scene-checker, season-title,
// release-type, anime, limits); all share the keys below. "limits" holds the
// names that expand to too many episodes or seasons (limits.go). "anime" holds real-world
// anime names (Chinese, Japanese, Russian and English groups) checked
// against the Sonarr oracle, all "from": "curator". A key that is absent isn't checked.
//
// Common keys (testdata/parser/README.md): name, from, skip, upstream, why.
//
// "func" selects what is called with name (default "parse"):
//   parse                    ParseEpisodeWith(name, opts)
//   path                     ParseEpisodePathWith(name, opts); paths use "/"
//                            (upstream C:\ paths converted as on Linux)
//   season_title             ParseSeasonTitle(name)
//   series_name              CleanSeriesTitle(ParseSeriesName(name)) must equal
//                            CleanSeriesTitle(expected)
//   release_group            ParseReleaseGroup(name) must equal release_group
//   clean_series_title       CleanSeriesTitle(name) == expected
//   normalize_episode_title  NormalizeEpisodeTitle(name) == expected
//   scene                    IsSceneTitleWith(name, opts) == expected_bool
//
// Keys checked on a parse result (parse, path, season_title):
//   null                     true: the name must not parse; false: it must
//   now                      "yyyy-mm-dd": the date the future-air-date limit
//                            counts from (upstream used DateTime.Now)
//   series_title, release_title, air_date (yyyy-mm-dd), release_hash
//   release_group            string, or null for "no group"
//   season_numbers           exact order
//   episode_numbers, absolute_episode_numbers   order-insensitive
//   special_absolute_episode_numbers            e.g. [13.5]
//   full_season, is_partial_season, season_part, is_multi_season,
//   is_season_extra, is_season_title, is_split_episode, is_mini_series,
//   special, daily_part, is_possible_special_episode
//   release_type             SingleEpisode | MultiEpisode | SeasonPack | MultiSeasonPack | Unknown
//   year, title_without_year, title_info_title, all_titles   SeriesTitleInfo
//   quality                  Curator quality key ("hdtv-720p"); "known" means any
//                            quality but unknown
//   source_detection, resolution_detection   "name" | "extension" | "unknown"
//   languages                language keys, order-insensitive ("unknown" when none)

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/parser/quality"
)

type episodeCase struct {
	Name     string          `json:"name"`
	From     string          `json:"from"`
	Skip     string          `json:"skip"`
	Upstream json.RawMessage `json:"upstream"`
	Why      string          `json:"why"`

	Func         string  `json:"func"`
	Null         *bool   `json:"null"`
	Now          string  `json:"now"`
	Expected     *string `json:"expected"`
	ExpectedBool *bool   `json:"expected_bool"`

	SeriesTitle                   *string         `json:"series_title"`
	ReleaseTitle                  *string         `json:"release_title"`
	AirDate                       *string         `json:"air_date"`
	ReleaseHash                   *string         `json:"release_hash"`
	ReleaseGroup                  json.RawMessage `json:"release_group"`
	SeasonNumbers                 *[]int          `json:"season_numbers"`
	EpisodeNumbers                *[]int          `json:"episode_numbers"`
	AbsoluteEpisodeNumbers        *[]int          `json:"absolute_episode_numbers"`
	SpecialAbsoluteEpisodeNumbers *[]float64      `json:"special_absolute_episode_numbers"`
	FullSeason                    *bool           `json:"full_season"`
	IsPartialSeason               *bool           `json:"is_partial_season"`
	SeasonPart                    *int            `json:"season_part"`
	IsMultiSeason                 *bool           `json:"is_multi_season"`
	IsSeasonExtra                 *bool           `json:"is_season_extra"`
	IsSeasonTitle                 *bool           `json:"is_season_title"`
	IsSplitEpisode                *bool           `json:"is_split_episode"`
	IsMiniSeries                  *bool           `json:"is_mini_series"`
	Special                       *bool           `json:"special"`
	DailyPart                     *int            `json:"daily_part"`
	IsPossibleSpecialEpisode      *bool           `json:"is_possible_special_episode"`
	ReleaseType                   *string         `json:"release_type"`
	Year                          *int            `json:"year"`
	TitleWithoutYear              *string         `json:"title_without_year"`
	TitleInfoTitle                *string         `json:"title_info_title"`
	AllTitles                     *[]string       `json:"all_titles"`
	Quality                       *string         `json:"quality"`
	SourceDetection               *string         `json:"source_detection"`
	ResolutionDetection           *string         `json:"resolution_detection"`
	Languages                     *[]string       `json:"languages"`
}

func testOptions(now string, t *testing.T) Options {
	o := defaultOptions
	if now != "" {
		d, err := time.ParseInLocation("2006-01-02", now, time.Local)
		if err != nil {
			t.Fatalf("bad now %q: %v", now, err)
		}
		o.Now = d.Add(12 * time.Hour)
	}
	return o
}

func loadEpisodeCorpus(t *testing.T, file string) []episodeCase {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cases []episodeCase
	if err := dec.Decode(&cases); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return cases
}

func TestEpisodeCorpus(t *testing.T) {
	files, err := filepath.Glob("../../testdata/parser/episode-*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	for _, file := range files {
		family := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(file), "episode-"), ".json")
		t.Run(family, func(t *testing.T) {
			for i, c := range loadEpisodeCorpus(t, file) {
				t.Run(fmt.Sprintf("%03d %s", i, c.Name), func(t *testing.T) {
					if c.Skip != "" {
						t.Skip(c.Skip)
					}
					if (len(c.Upstream) > 0) != (c.Why != "") {
						t.Fatal("upstream and why must come together")
					}
					runEpisodeCase(t, c)
				})
			}
		})
	}
}

// episodeCaseError reports a case that lacks the key its func compares
// against, so a typo fails the case instead of panicking the run.
func episodeCaseError(c episodeCase) error {
	switch c.Func {
	case "series_name", "clean_series_title", "normalize_episode_title":
		if c.Expected == nil {
			return fmt.Errorf(`func %q needs "expected"`, c.Func)
		}
	case "scene":
		if c.ExpectedBool == nil {
			return fmt.Errorf(`func %q needs "expected_bool"`, c.Func)
		}
	}
	return nil
}

func runEpisodeCase(t *testing.T, c episodeCase) {
	if err := episodeCaseError(c); err != nil {
		t.Fatal(err)
	}
	opts := testOptions(c.Now, t)
	var info *EpisodeInfo
	switch c.Func {
	case "", "parse":
		info, _ = ParseEpisodeWith(c.Name, opts)
	case "path":
		info, _ = ParseEpisodePathWith(c.Name, opts)
	case "season_title":
		info, _ = ParseSeasonTitle(c.Name)
	case "series_name":
		got, want := CleanSeriesTitle(ParseSeriesName(c.Name)), CleanSeriesTitle(*c.Expected)
		if got != want {
			t.Errorf("clean series name = %q, want %q", got, want)
		}
		return
	case "release_group":
		checkGroup(t, ParseReleaseGroup(c.Name), c.ReleaseGroup)
		return
	case "clean_series_title":
		if got := CleanSeriesTitle(c.Name); got != *c.Expected {
			t.Errorf("CleanSeriesTitle = %q, want %q", got, *c.Expected)
		}
		return
	case "normalize_episode_title":
		if got := NormalizeEpisodeTitle(c.Name); got != *c.Expected {
			t.Errorf("NormalizeEpisodeTitle = %q, want %q", got, *c.Expected)
		}
		return
	case "scene":
		if got := IsSceneTitleWith(c.Name, opts); got != *c.ExpectedBool {
			t.Errorf("IsSceneTitle = %v, want %v", got, *c.ExpectedBool)
		}
		return
	default:
		t.Fatalf("unknown func %q", c.Func)
	}

	if c.Null != nil {
		if *c.Null {
			if info != nil {
				t.Fatalf("parsed, want no parse: %+v", *info)
			}
			return
		}
	}
	if info == nil {
		t.Fatal("no parse")
	}
	checkEpisode(t, c, info)
}

func checkGroup(t *testing.T, got string, want json.RawMessage) {
	t.Helper()
	if len(want) == 0 {
		return
	}
	var w *string
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("release_group: %v", err)
	}
	exp := ""
	if w != nil {
		exp = *w
	}
	if got != exp {
		t.Errorf("release group = %q, want %q", got, exp)
	}
}

func eqStr(t *testing.T, field, got string, want *string) {
	t.Helper()
	if want != nil && got != *want {
		t.Errorf("%s = %q, want %q", field, got, *want)
	}
}

func eqBool(t *testing.T, field string, got bool, want *bool) {
	t.Helper()
	if want != nil && got != *want {
		t.Errorf("%s = %v, want %v", field, got, *want)
	}
}

func eqInt(t *testing.T, field string, got int, want *int) {
	t.Helper()
	if want != nil && got != *want {
		t.Errorf("%s = %d, want %d", field, got, *want)
	}
}

func eqInts(t *testing.T, field string, got []int, want *[]int, ordered bool) {
	t.Helper()
	if want == nil {
		return
	}
	g, w := slices.Clone(got), slices.Clone(*want)
	if !ordered {
		slices.Sort(g)
		slices.Sort(w)
	}
	if !slices.Equal(g, w) {
		t.Errorf("%s = %v, want %v", field, got, *want)
	}
}

func checkEpisode(t *testing.T, c episodeCase, info *EpisodeInfo) {
	t.Helper()
	eqStr(t, "series title", info.SeriesTitle, c.SeriesTitle)
	eqStr(t, "release title", info.ReleaseTitle, c.ReleaseTitle)
	eqStr(t, "air date", info.AirDate, c.AirDate)
	eqStr(t, "release hash", info.ReleaseHash, c.ReleaseHash)
	checkGroup(t, info.ReleaseGroup, c.ReleaseGroup)
	eqInts(t, "seasons", info.SeasonNumbers, c.SeasonNumbers, true)
	eqInts(t, "episodes", info.EpisodeNumbers, c.EpisodeNumbers, false)
	eqInts(t, "absolute episodes", info.AbsoluteEpisodeNumbers, c.AbsoluteEpisodeNumbers, false)
	if c.SpecialAbsoluteEpisodeNumbers != nil && !slices.Equal(info.SpecialAbsoluteEpisodeNumbers, *c.SpecialAbsoluteEpisodeNumbers) &&
		(len(info.SpecialAbsoluteEpisodeNumbers) != 0 || len(*c.SpecialAbsoluteEpisodeNumbers) != 0) {
		t.Errorf("special absolute episodes = %v, want %v", info.SpecialAbsoluteEpisodeNumbers, *c.SpecialAbsoluteEpisodeNumbers)
	}
	eqBool(t, "full season", info.FullSeason, c.FullSeason)
	eqBool(t, "partial season", info.IsPartialSeason, c.IsPartialSeason)
	eqInt(t, "season part", info.SeasonPart, c.SeasonPart)
	eqBool(t, "multi season", info.IsMultiSeason(), c.IsMultiSeason)
	eqBool(t, "season extra", info.IsSeasonExtra, c.IsSeasonExtra)
	eqBool(t, "season title", info.IsSeasonTitle, c.IsSeasonTitle)
	eqBool(t, "split episode", info.IsSplitEpisode, c.IsSplitEpisode)
	eqBool(t, "mini series", info.IsMiniSeries, c.IsMiniSeries)
	eqBool(t, "special", info.Special, c.Special)
	eqInt(t, "daily part", info.DailyPart, c.DailyPart)
	eqBool(t, "possible special", info.IsPossibleSpecialEpisode(), c.IsPossibleSpecialEpisode)
	if c.ReleaseType != nil && info.ReleaseType().String() != *c.ReleaseType {
		t.Errorf("release type = %s, want %s", info.ReleaseType(), *c.ReleaseType)
	}
	eqInt(t, "year", info.SeriesTitleInfo.Year, c.Year)
	eqStr(t, "title without year", info.SeriesTitleInfo.TitleWithoutYear, c.TitleWithoutYear)
	eqStr(t, "title info title", info.SeriesTitleInfo.Title, c.TitleInfoTitle)
	if c.AllTitles != nil {
		g, w := slices.Clone(info.SeriesTitleInfo.AllTitles), slices.Clone(*c.AllTitles)
		slices.Sort(g)
		slices.Sort(w)
		if !slices.Equal(g, w) {
			t.Errorf("all titles = %q, want %q", info.SeriesTitleInfo.AllTitles, *c.AllTitles)
		}
	}
	checkQualityAndLanguages(t, c, info)
	if t.Failed() {
		t.Logf("parse: %+v", *info)
	}
}

func checkQualityAndLanguages(t *testing.T, c episodeCase, info *EpisodeInfo) {
	t.Helper()
	q := info.Quality
	if c.Quality != nil {
		switch got := q.Quality.Key; {
		case *c.Quality == "known":
			if got == quality.KeyUnknown {
				t.Errorf("quality = unknown, want a known quality")
			}
		case got != *c.Quality:
			t.Errorf("quality = %q, want %q", got, *c.Quality)
		}
	}
	if c.SourceDetection != nil && q.SourceDetectionSource.String() != *c.SourceDetection {
		t.Errorf("source detection = %q, want %q", q.SourceDetectionSource, *c.SourceDetection)
	}
	if c.ResolutionDetection != nil && q.ResolutionDetectionSource.String() != *c.ResolutionDetection {
		t.Errorf("resolution detection = %q, want %q", q.ResolutionDetectionSource, *c.ResolutionDetection)
	}
	if c.Languages != nil {
		var got []string
		for _, l := range info.Languages {
			got = append(got, l.Key)
		}
		w := slices.Clone(*c.Languages)
		slices.Sort(got)
		slices.Sort(w)
		if !slices.Equal(got, w) {
			t.Errorf("languages = %q, want %q", got, w)
		}
	}
}

func TestEpisodeCaseNeedsExpected(t *testing.T) {
	want := "x"
	yes := true
	for _, c := range []struct {
		c  episodeCase
		ok bool
	}{
		{episodeCase{Func: "series_name"}, false},
		{episodeCase{Func: "clean_series_title"}, false},
		{episodeCase{Func: "normalize_episode_title"}, false},
		{episodeCase{Func: "scene"}, false},
		{episodeCase{Func: "scene", Expected: &want}, false},
		{episodeCase{Func: "series_name", Expected: &want}, true},
		{episodeCase{Func: "scene", ExpectedBool: &yes}, true},
		{episodeCase{}, true},
	} {
		if err := episodeCaseError(c.c); (err == nil) != c.ok {
			t.Errorf("%+v: error %v, want ok=%v", c.c, err, c.ok)
		}
	}
}
