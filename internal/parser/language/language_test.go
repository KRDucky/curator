package language

// Corpus: ../../../testdata/parser/language*.json, an array of cases.
//
// Keys (see testdata/parser/README.md for name, from, upstream, why, skip):
//
//	app        "sonarr" or "radarr": which app's behaviour the case checks
//	           (ParseSeries/ParseMovie, FindISOSeries/FindISOMovie, ...).
//	kind       what "name" is; absent means a release name:
//	             (absent)       ParseSeries / ParseMovie
//	             "subtitle"     SubtitleLanguageSeries / SubtitleLanguageMovie
//	             "subtitle_info" SubtitleInfoSeries / SubtitleInfoMovie
//	             "iso"          FindISOSeries / FindISOMovie ("name" is the code)
//	languages  release: the exact languages returned, as Keys, in any order.
//	contains   release: Keys that must be among the languages returned
//	           (upstream fixtures mostly assert only this).
//	first      release: the Key of the first language returned.
//	full_parse release: upstream's test ran the name through the whole parser
//	           (Parser.ParseTitle / ParseMovieTitle), which hands the language
//	           parser a trimmed name; this package gets the name as is.
//	           internal/parser's TestLanguageCorpusFullParse also checks these
//	           cases through ParseEpisode / ParseMovie (importing the parser
//	           here would be a cycle).
//	language   subtitle, subtitle_info, iso: the expected language Key.
//	found      iso: false when the code must not resolve (default true).
//	tags       subtitle_info: expected tags, in order.
//	title      subtitle_info: expected Title.
//	no_title   subtitle_info: RawTitle must be empty (upstream null).
//
// "upstream" for a curator case is {"<app>": {"languages": [keys]}}: what the
// app's /api/v3/parse returned.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/parser/rx"
)

type corpusCase struct {
	Name      string          `json:"name"`
	From      string          `json:"from"`
	App       string          `json:"app"`
	Kind      string          `json:"kind"`
	Languages []string        `json:"languages"`
	Contains  []string        `json:"contains"`
	First     string          `json:"first"`
	FullParse bool            `json:"full_parse"`
	Language  string          `json:"language"`
	Found     *bool           `json:"found"`
	Tags      []string        `json:"tags"`
	Title     *string         `json:"title"`
	NoTitle   bool            `json:"no_title"`
	Upstream  json.RawMessage `json:"upstream"`
	Why       string          `json:"why"`
	Skip      string          `json:"skip"`
}

func loadCorpus(t *testing.T) map[string][]corpusCase {
	t.Helper()
	files, err := filepath.Glob("../../../testdata/parser/language*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	out := map[string][]corpusCase{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		var cases []corpusCase
		if err := dec.Decode(&cases); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out[filepath.Base(f)] = cases
	}
	return out
}

func keys(ls []Language) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Key
	}
	return out
}

func TestCorpus(t *testing.T) {
	for file, cases := range loadCorpus(t) {
		t.Run(file, func(t *testing.T) {
			for i, c := range cases {
				t.Run(fmt.Sprintf("%d %s", i, c.Name), func(t *testing.T) {
					checkCase(t, c)
				})
			}
		})
	}
}

func checkCase(t *testing.T, c corpusCase) {
	if c.Skip != "" {
		t.Skip(c.Skip)
	}
	if (c.Upstream != nil) != (c.Why != "") {
		t.Fatal(`"upstream" and "why" go together`)
	}
	for _, k := range slices.Concat(c.Languages, c.Contains, []string{c.First, c.Language}) {
		if _, ok := ByKey(k); k != "" && !ok {
			t.Fatalf("unknown language key %q", k)
		}
	}
	series := c.App == "sonarr"
	if !series && c.App != "radarr" {
		t.Fatalf(`app must be "sonarr" or "radarr", got %q`, c.App)
	}

	switch c.Kind {
	case "":
		var got []Language
		if series {
			got = ParseSeries(c.Name)
		} else {
			got = ParseMovie(c.Name)
		}
		g := keys(got)
		if c.Languages != nil {
			want := slices.Clone(c.Languages)
			gs := slices.Clone(g)
			sort.Strings(want)
			sort.Strings(gs)
			if !slices.Equal(gs, want) {
				t.Errorf("languages = %v, want %v", g, c.Languages)
			}
		}
		for _, k := range c.Contains {
			if !slices.Contains(g, k) {
				t.Errorf("languages = %v, want it to contain %q", g, k)
			}
		}
		if c.First != "" && g[0] != c.First {
			t.Errorf("first language = %q, want %q (all %v)", g[0], c.First, g)
		}
	case "subtitle":
		var got Language
		if series {
			got = SubtitleLanguageSeries(c.Name)
		} else {
			got = SubtitleLanguageMovie(c.Name)
		}
		if got.Key != c.Language {
			t.Errorf("language = %q, want %q", got.Key, c.Language)
		}
	case "subtitle_info":
		var got SubtitleInfo
		if series {
			got = SubtitleInfoSeries(c.Name)
		} else {
			got = SubtitleInfoMovie(c.Name)
		}
		if got.Language.Key != c.Language {
			t.Errorf("language = %q, want %q", got.Language.Key, c.Language)
		}
		if c.Tags != nil && !slices.Equal(got.Tags, c.Tags) {
			t.Errorf("tags = %q, want %q", got.Tags, c.Tags)
		}
		if c.Title != nil && got.Title != *c.Title {
			t.Errorf("title = %q, want %q", got.Title, *c.Title)
		}
		if c.NoTitle && got.RawTitle != "" {
			t.Errorf("raw title = %q, want none", got.RawTitle)
		}
	case "iso":
		find := FindISOMovie
		if series {
			find = FindISOSeries
		}
		got, ok := find(c.Name)
		wantFound := c.Found == nil || *c.Found
		if ok != wantFound {
			t.Fatalf("found = %v (%q), want %v", ok, got.Key, wantFound)
		}
		if ok && got.Key != c.Language {
			t.Errorf("language = %q, want %q", got.Key, c.Language)
		}
	default:
		t.Fatalf("unknown kind %q", c.Kind)
	}
}

// TestAppIDs pins every language's Sonarr and Radarr ID to upstream's
// Language.cs; custom formats depend on them.
func TestAppIDs(t *testing.T) {
	sonarr := map[string]int{
		"Unknown": 0, "English": 1, "French": 2, "Spanish": 3, "German": 4, "Italian": 5, "Danish": 6,
		"Dutch": 7, "Japanese": 8, "Icelandic": 9, "Chinese": 10, "Russian": 11, "Polish": 12,
		"Vietnamese": 13, "Swedish": 14, "Norwegian": 15, "Finnish": 16, "Turkish": 17, "Portuguese": 18,
		"Flemish": 19, "Greek": 20, "Korean": 21, "Hungarian": 22, "Hebrew": 23, "Lithuanian": 24,
		"Czech": 25, "Arabic": 26, "Hindi": 27, "Bulgarian": 28, "Malayalam": 29, "Ukrainian": 30,
		"Slovak": 31, "Thai": 32, "Portuguese (Brazil)": 33, "Spanish (Latino)": 34, "Romanian": 35,
		"Latvian": 36, "Persian": 37, "Catalan": 38, "Croatian": 39, "Serbian": 40, "Bosnian": 41,
		"Estonian": 42, "Tamil": 43, "Indonesian": 44, "Macedonian": 45, "Slovenian": 46,
		"Azerbaijani": 47, "Uzbek": 48, "Malay": 49, "Urdu": 50, "Romansh": 51, "Georgian": 52,
		"Irish": 53, "Original": -2,
	}
	radarr := map[string]int{
		"Unknown": 0, "English": 1, "French": 2, "Spanish": 3, "German": 4, "Italian": 5, "Danish": 6,
		"Dutch": 7, "Japanese": 8, "Icelandic": 9, "Chinese": 10, "Russian": 11, "Polish": 12,
		"Vietnamese": 13, "Swedish": 14, "Norwegian": 15, "Finnish": 16, "Turkish": 17, "Portuguese": 18,
		"Flemish": 19, "Greek": 20, "Korean": 21, "Hungarian": 22, "Hebrew": 23, "Lithuanian": 24,
		"Czech": 25, "Hindi": 26, "Romanian": 27, "Thai": 28, "Bulgarian": 29, "Portuguese (Brazil)": 30,
		"Arabic": 31, "Ukrainian": 32, "Persian": 33, "Bengali": 34, "Slovak": 35, "Latvian": 36,
		"Spanish (Latino)": 37, "Catalan": 38, "Croatian": 39, "Serbian": 40, "Bosnian": 41,
		"Estonian": 42, "Tamil": 43, "Indonesian": 44, "Telugu": 45, "Macedonian": 46, "Slovenian": 47,
		"Malayalam": 48, "Kannada": 49, "Albanian": 50, "Afrikaans": 51, "Marathi": 52, "Tagalog": 53,
		"Urdu": 54, "Romansh": 55, "Mongolian": 56, "Georgian": 57, "Irish": 58, "Any": -1, "Original": -2,
	}
	check := func(app string, want map[string]int, id func(Language) (int, bool), by func(int) (Language, bool), list []Language) {
		seen := 0
		for _, l := range All() {
			n, ok := id(l)
			w, wok := want[l.Name]
			if ok != wok || n != w {
				t.Errorf("%s ID of %s = %d,%v, want %d,%v", app, l.Key, n, ok, w, wok)
			}
			if ok {
				seen++
				if got, _ := by(n); got != l {
					t.Errorf("%s ID %d looks up %q, want %q", app, n, got.Key, l.Key)
				}
			}
		}
		if seen != len(want) || len(list) != len(want) {
			t.Errorf("%s: %d languages mapped, %d listed, want %d", app, seen, len(list), len(want))
		}
	}
	check("sonarr", sonarr, Language.SonarrID, BySonarrID, AllSeries())
	check("radarr", radarr, Language.RadarrID, ByRadarrID, AllMovie())
}

func TestKeys(t *testing.T) {
	seen := map[string]bool{}
	for _, l := range All() {
		if seen[l.Key] {
			t.Errorf("duplicate key %q", l.Key)
		}
		seen[l.Key] = true
		if l.Key != strings.ToLower(l.Key) || strings.ContainsAny(l.Key, " ()") {
			t.Errorf("key %q breaks the scheme", l.Key)
		}
		if got, ok := ByKey(l.Key); !ok || got != l {
			t.Errorf("ByKey(%q) = %v, %v", l.Key, got, ok)
		}
		if got, ok := ByName(strings.ToUpper(l.Name)); !ok || got != l {
			t.Errorf("ByName(%q) = %v, %v", l.Name, got, ok)
		}
	}
	if _, ok := ByKey("klingon"); ok {
		t.Error("ByKey found a language that doesn't exist")
	}
}

func TestAppListOrder(t *testing.T) {
	for _, tc := range []struct {
		name string
		list []Language
		id   func(Language) (int, bool)
	}{
		{"sonarr", AllSeries(), Language.SonarrID},
		{"radarr", AllMovie(), Language.RadarrID},
	} {
		if tc.list[0] != Unknown || tc.list[len(tc.list)-1] != Original {
			t.Errorf("%s list must start with Unknown and end with Original", tc.name)
		}
		prev := -1
		for _, l := range tc.list {
			n, _ := tc.id(l)
			if n < 0 {
				break
			}
			if n <= prev {
				t.Errorf("%s list out of order at %s", tc.name, l.Key)
			}
			prev = n
		}
	}
}

func TestISOByName(t *testing.T) {
	for _, tc := range []struct {
		find func(string) (Language, bool)
		name string
		want string
		ok   bool
	}{
		{FindISOByNameSeries, "english", "english", true},
		{FindISOByNameSeries, "Portuguese (Brazil)", "portuguese-brazil", true},
		{FindISOByNameSeries, "Norwegian Bokmal", "", false},
		{FindISOByNameSeries, "Bengali", "", false},
		{FindISOByNameMovie, " Norwegian Bokmal ", "norwegian", true},
		{FindISOByNameMovie, "Bengali", "bengali", true},
		{FindISOByNameMovie, "Azerbaijani", "", false},
	} {
		got, ok := tc.find(tc.name)
		if ok != tc.ok || got.Key != tc.want {
			t.Errorf("find %q = %q,%v, want %q,%v", tc.name, got.Key, ok, tc.want, tc.ok)
		}
	}
}

func TestSubtitleTags(t *testing.T) {
	got := SubtitleTags("/media/Show/Show - S01E01.en.sdh.forced.srt")
	if !slices.Equal(got, []string{"sdh", "forced"}) {
		t.Errorf("tags = %q", got)
	}
	if got := SubtitleTags("x"); got == nil || len(got) != 0 {
		t.Errorf("tags of a bare name = %#v, want empty", got)
	}
}

// TestNoPanic feeds odd input to every entry point.
func TestNoPanic(t *testing.T) {
	for _, s := range []string{"", ".", "/", "-", "a-", "--", "\x00", "\xff\xfe", strings.Repeat("eng.", 250), "日本語.srt"} {
		ParseSeries(s)
		ParseMovie(s)
		SubtitleLanguageSeries(s)
		SubtitleLanguageMovie(s)
		SubtitleInfoSeries(s)
		SubtitleInfoMovie(s)
		SubtitleTags(s)
		FindISOSeries(s)
		FindISOMovie(s)
		FindISOByNameSeries(s)
		FindISOByNameMovie(s)
	}
}

// Long crafted names once took over a second in ParseSeries ("ita.eng."
// repeated); names over rx.MaxNameLength are now Unknown without being read.
func TestLongNamesAreUnknown(t *testing.T) {
	long := strings.Repeat("ita.eng.", 500)
	if got := keys(ParseSeries(long)); !slices.Equal(got, []string{"unknown"}) {
		t.Errorf("ParseSeries on a long name = %v, want [unknown]", got)
	}
	if got := keys(ParseSeries(long[:rx.MaxNameLength])); slices.Equal(got, []string{"unknown"}) {
		t.Errorf("ParseSeries at the limit = %v, want languages", got)
	}
	sub := strings.Repeat("a", 4000) + ".en.forced.srt"
	if l := SubtitleLanguageSeries(sub); l.Key != "unknown" {
		t.Errorf("SubtitleLanguageSeries on a long name = %q", l.Key)
	}
	if info := SubtitleInfoMovie(sub); info.Language.Key != "unknown" || len(info.Tags) != 0 || info.Tags == nil {
		t.Errorf("SubtitleInfoMovie on a long name = %+v", info)
	}
	if tags := SubtitleTags(sub); tags == nil || len(tags) != 0 {
		t.Errorf("SubtitleTags on a long name = %v", tags)
	}
	if l := SubtitleLanguageSeries("Show.S01E01.en.forced.srt"); l.Key != "english" {
		t.Errorf("control subtitle = %q", l.Key)
	}
}
