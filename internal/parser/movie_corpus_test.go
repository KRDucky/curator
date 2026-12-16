package parser

// Corpus test for the movie parser: every testdata/parser/movie-*.json file.
// Each file is one fixture family (title, edition, language, path, reject,
// release-group, scene-checker, normalize, slug, roman, curator); all share
// the keys below. A key that is absent isn't checked; an unknown key fails.
//
// Common keys (testdata/parser/README.md): name, from, skip, upstream, why.
//
// "func" selects what is called with name (default "parse"):
//   parse              ParseMovieWith(name, Options{Folder: folder})
//   path               ParseMoviePath(name); paths use "/" (upstream C:\
//                      paths converted as on Linux)
//   release_group      ParseMovieReleaseGroup(name) must equal release_group
//   scene              IsMovieSceneTitle(name) == expected_bool
//   scene_title        MovieSceneTitle(name) == expected ("" = not scene)
//   clean_title        CleanMovieTitle(name) == expected
//   normalize_imdb_id  NormalizeImdbID(name) == expected ("" = invalid)
//   slug               ToURLSlug(name, dash, trim, dedupe) == expected;
//                      trim and dedupe default to Radarr's "-_"
//   roman              ParseRomanNumeral(name) == number and
//                      ToRomanNumeral(number) == name
//
// Keys checked on a parse result (parse, path):
//   folder          parse: the name is a folder name (Radarr's isDir)
//   null            true: the name must not parse; false: it must
//   title           PrimaryMovieTitle
//   title_cleaned   CleanMovieTitle(PrimaryMovieTitle) == CleanMovieTitle(value)
//   titles          MovieTitles, exact order
//   year, edition, release_hash, imdb_id, tmdb_id
//   release_group   string, or null for "no group"
//   hardcoded_subs  string, or null for none
//   quality         quality Key ("bluray-1080p")
//   languages       language Keys, exact order
//   contains        language Keys that must be among the languages
//
// "upstream" for a curator case is {"radarr": {<keys as above>}}: what
// Radarr's /api/v3/parse returned where Curator differs.

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type movieCase struct {
	Name     string          `json:"name"`
	From     string          `json:"from"`
	Skip     string          `json:"skip"`
	Upstream json.RawMessage `json:"upstream"`
	Why      string          `json:"why"`

	Func         string  `json:"func"`
	Folder       bool    `json:"folder"`
	Null         *bool   `json:"null"`
	Expected     *string `json:"expected"`
	ExpectedBool *bool   `json:"expected_bool"`
	Dash         bool    `json:"dash"`
	Trim         *string `json:"trim"`
	Dedupe       *string `json:"dedupe"`
	Number       *int    `json:"number"`

	Title         *string         `json:"title"`
	TitleCleaned  *string         `json:"title_cleaned"`
	Titles        *[]string       `json:"titles"`
	Year          *int            `json:"year"`
	Edition       *string         `json:"edition"`
	ReleaseGroup  json.RawMessage `json:"release_group"`
	ReleaseHash   *string         `json:"release_hash"`
	ImdbID        *string         `json:"imdb_id"`
	TmdbID        *int            `json:"tmdb_id"`
	HardcodedSubs json.RawMessage `json:"hardcoded_subs"`
	Quality       *string         `json:"quality"`
	Languages     *[]string       `json:"languages"`
	Contains      []string        `json:"contains"`
}

func loadMovieCorpus(t *testing.T, file string) []movieCase {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cases []movieCase
	if err := dec.Decode(&cases); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return cases
}

// optionalString decodes a string-or-null key: set reports whether the key
// was present, and null decodes to "".
func optionalString(t *testing.T, raw json.RawMessage) (value string, set bool) {
	t.Helper()
	if len(raw) == 0 {
		return "", false
	}
	var s *string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("bad string-or-null %s: %v", raw, err)
	}
	if s == nil {
		return "", true
	}
	return *s, true
}

func TestMovieCorpus(t *testing.T) {
	files, err := filepath.Glob("../../testdata/parser/movie-*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	for _, file := range files {
		family := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(file), "movie-"), ".json")
		t.Run(family, func(t *testing.T) {
			for i, c := range loadMovieCorpus(t, file) {
				t.Run(fmt.Sprintf("%03d_%s", i, c.Name), func(t *testing.T) {
					if c.Skip != "" {
						t.Skip(c.Skip)
					}
					if (c.From == "curator") != (c.Why != "") {
						t.Fatalf("a curator case needs why, and only a curator case has one")
					}
					if len(c.Upstream) > 0 && c.Why == "" {
						t.Fatalf("upstream without why")
					}
					runMovieCase(t, c)
				})
			}
		})
	}
}

func runMovieCase(t *testing.T, c movieCase) {
	switch c.Func {
	case "", "parse", "path":
		var info *MovieInfo
		var ok bool
		if c.Func == "path" {
			info, ok = ParseMoviePath(c.Name)
		} else {
			info, ok = ParseMovieWith(c.Name, Options{Folder: c.Folder})
		}
		checkMovieInfo(t, c, info, ok)
	case "release_group":
		want, set := optionalString(t, c.ReleaseGroup)
		if !set {
			t.Fatal("release_group case without release_group")
		}
		if got := ParseMovieReleaseGroup(c.Name); got != want {
			t.Errorf("release group = %q, want %q", got, want)
		}
	case "scene":
		if c.ExpectedBool == nil {
			t.Fatal(`func "scene" needs "expected_bool"`)
		}
		if got := IsMovieSceneTitle(c.Name); got != *c.ExpectedBool {
			t.Errorf("IsMovieSceneTitle = %v, want %v", got, *c.ExpectedBool)
		}
	case "scene_title":
		if c.Expected == nil {
			t.Fatal(`func "scene_title" needs "expected"`)
		}
		got, ok := MovieSceneTitle(c.Name)
		if got != *c.Expected || ok != (*c.Expected != "") {
			t.Errorf("MovieSceneTitle = %q, %v; want %q", got, ok, *c.Expected)
		}
	case "clean_title":
		if c.Expected == nil {
			t.Fatal(`func "clean_title" needs "expected"`)
		}
		if got := CleanMovieTitle(c.Name); got != *c.Expected {
			t.Errorf("CleanMovieTitle = %q, want %q", got, *c.Expected)
		}
	case "normalize_imdb_id":
		if c.Expected == nil {
			t.Fatal(`func "normalize_imdb_id" needs "expected"`)
		}
		if got := NormalizeImdbID(c.Name); got != *c.Expected {
			t.Errorf("NormalizeImdbID = %q, want %q", got, *c.Expected)
		}
	case "slug":
		if c.Expected == nil {
			t.Fatal(`func "slug" needs "expected"`)
		}
		trim, dedupe := "-_", "-_"
		if c.Trim != nil {
			trim = *c.Trim
		}
		if c.Dedupe != nil {
			dedupe = *c.Dedupe
		}
		if got := ToURLSlug(c.Name, c.Dash, trim, dedupe); got != *c.Expected {
			t.Errorf("ToURLSlug = %q, want %q", got, *c.Expected)
		}
	case "roman":
		if c.Number == nil {
			t.Fatal(`func "roman" needs "number"`)
		}
		if n, ok := ParseRomanNumeral(c.Name); !ok || n != *c.Number {
			t.Errorf("ParseRomanNumeral = %d, %v; want %d", n, ok, *c.Number)
		}
		if r, ok := ToRomanNumeral(*c.Number); !ok || r != c.Name {
			t.Errorf("ToRomanNumeral = %q, %v; want %q", r, ok, c.Name)
		}
	default:
		t.Fatalf("unknown func %q", c.Func)
	}
}

func languageKeys(info *MovieInfo) []string {
	out := make([]string, len(info.Languages))
	for i, l := range info.Languages {
		out[i] = l.Key
	}
	return out
}

func checkMovieInfo(t *testing.T, c movieCase, info *MovieInfo, ok bool) {
	t.Helper()
	if ok != (info != nil) {
		t.Fatalf("ok = %v but info nil = %v", ok, info == nil)
	}
	if c.Null != nil {
		if *c.Null {
			if ok {
				t.Fatalf("parsed, want no parse: %+v", *info)
			}
			return
		}
	}
	if !ok {
		t.Fatalf("did not parse")
	}

	eq := func(field string, got, want any) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s = %q, want %q", field, fmt.Sprint(got), fmt.Sprint(want))
		}
	}
	if c.Title != nil {
		eq("title", info.PrimaryMovieTitle(), *c.Title)
	}
	if c.TitleCleaned != nil {
		eq("cleaned title", CleanMovieTitle(info.PrimaryMovieTitle()), CleanMovieTitle(*c.TitleCleaned))
	}
	if c.Titles != nil && !slices.Equal(info.MovieTitles, *c.Titles) {
		t.Errorf("titles = %q, want %q", info.MovieTitles, *c.Titles)
	}
	if c.Year != nil {
		eq("year", info.Year, *c.Year)
	}
	if c.Edition != nil {
		eq("edition", info.Edition, *c.Edition)
	}
	if want, set := optionalString(t, c.ReleaseGroup); set {
		eq("release group", info.ReleaseGroup, want)
	}
	if c.ReleaseHash != nil {
		eq("release hash", info.ReleaseHash, *c.ReleaseHash)
	}
	if c.ImdbID != nil {
		eq("imdb id", info.ImdbID, *c.ImdbID)
	}
	if c.TmdbID != nil {
		eq("tmdb id", info.TmdbID, *c.TmdbID)
	}
	if want, set := optionalString(t, c.HardcodedSubs); set {
		eq("hardcoded subs", info.HardcodedSubs, want)
	}
	if c.Quality != nil {
		eq("quality", info.Quality.Quality.Key, *c.Quality)
	}
	got := languageKeys(info)
	if c.Languages != nil && !slices.Equal(got, *c.Languages) {
		t.Errorf("languages = %q, want %q", got, *c.Languages)
	}
	for _, k := range c.Contains {
		if !slices.Contains(got, k) {
			t.Errorf("languages = %q, want to contain %q", got, k)
		}
	}
}

// CrapParserFixture.should_not_parse_md5: a chain of upper-case MD5 hex
// digests never parses.
func TestMovieRejectsMD5Chain(t *testing.T) {
	hash := "CRAPPY TEST SEED"
	for range 100 {
		sum := md5.Sum([]byte(hash))
		hash = strings.ToUpper(hex.EncodeToString(sum[:]))
		if _, ok := ParseMovie(hash); ok {
			t.Errorf("parsed %q", hash)
		}
	}
}

// CrapParserFixture.should_not_parse_random: random alphanumeric strings of
// 32 and 40 characters never parse.
func TestMovieRejectsRandom(t *testing.T) {
	const charset = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	r := rand.New(rand.NewPCG(1, 2))
	for _, length := range []int{32, 40} {
		for range 500 {
			b := make([]byte, length)
			for i := range b {
				b[i] = charset[r.IntN(len(charset))]
			}
			if _, ok := ParseMovie(string(b)); ok {
				t.Errorf("parsed %q", b)
			}
		}
	}
}

func TestArabicRomanNumerals(t *testing.T) {
	m := ArabicRomanNumerals()
	if len(m) != 20 || m[0].Roman != "I" || m[19].Roman != "XX" || m[3].ArabicString != "4" || m[3].Roman != "IV" {
		t.Fatalf("unexpected mapping %+v", m)
	}
	for _, bad := range []string{"", "IIII", "ABC", "MMMM"} {
		if _, ok := ParseRomanNumeral(bad); ok {
			t.Errorf("ParseRomanNumeral(%q) succeeded", bad)
		}
	}
	if n, ok := ParseRomanNumeral("mcmxcix"); !ok || n != 1999 {
		t.Errorf("mcmxcix = %d, %v", n, ok)
	}
	for _, n := range []int{0, 4000, -1} {
		if _, ok := ToRomanNumeral(n); ok {
			t.Errorf("ToRomanNumeral(%d) succeeded", n)
		}
	}
}

func TestMovieInfoString(t *testing.T) {
	info, ok := ParseMovie("Blade Runner 2049 (2017) 1080p BluRay x264-RlsGrp")
	if !ok {
		t.Fatal("no parse")
	}
	if got := info.String(); got != "Blade Runner 2049 - 2017 Bluray-1080p v1" {
		t.Errorf("String() = %q", got)
	}
}

func TestMovieNoPanic(t *testing.T) {
	for _, s := range []string{"", " ", "-", "[", "(", "[]", "【", "a", "1999", "(1999)", "[x] (1999)", "\x00\xff", strings.Repeat("[", 300),
		"tt", "tmdb-99999999999999999999 2010", "Movie 2010 tt1234567890123", "p0801.", ".mkv", "/", "a/b/", "/.mkv"} {
		ParseMovie(s)
		ParseMovieWith(s, Options{Folder: true})
		ParseMoviePath(s)
		ParseMovieReleaseGroup(s)
		IsMovieSceneTitle(s)
		CleanMovieTitle(s)
		ToURLSlug(s, true, "-_", "-_")
	}
}

func TestLatinMovieTitle(t *testing.T) {
	for name, want := range map[string]string{
		"君の名は。 Your.Name.2016.1080p.BluRay.x264-GROUP":                        "Your Name",
		"기생충 / Parasite (2019) 1080p BluRay x264-GROUP":                       "Parasite",
		"Brother / Брат (1997) BDRip 1080p":                                   "Brother",
		"[DBD-Raws][铃芽之旅/Suzume no Tojimari][1080P][BDRip][HEVC-10bit][FLAC]": "Suzume no Tojimari",
		"Movie.Title.2010.1080p.BluRay.x264-GRP":                              "Movie Title",
	} {
		info, ok := ParseMovie(name)
		if !ok {
			t.Errorf("%q did not parse", name)
			continue
		}
		if got := info.LatinMovieTitle(); got != want {
			t.Errorf("%q: LatinMovieTitle = %q, want %q", name, got, want)
		}
	}
}
