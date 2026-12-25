package parser

// Corpus test for provider ID tags: testdata/parser/provider-ids.json. How
// tags leave titles, groups and qualities alone is covered by the
// provider-ids families of the episode and movie corpora.
//
// Common keys (testdata/parser/README.md): name, from.
//
// "func" selects what is called with name (default "name"):
//   name   ExtractIDs(name), and StripIDs(name) against title
//   path   ExtractPathIDs(name, root)
//
// Keys:
//   ids       the distinct candidates in order, "provider:value"
//   sources   every place a tag was found, by candidate:
//             "provider:value place level tag"
//   title     StripIDs(name)
//   root      path: the library root folder
//   error     path: "outside root"
//   why_not   why a name that looks like it has an ID has none

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type providerIDCase struct {
	Name    string    `json:"name"`
	From    string    `json:"from"`
	Func    string    `json:"func"`
	Root    string    `json:"root"`
	IDs     []string  `json:"ids"`
	Sources *[]string `json:"sources"`
	Title   *string   `json:"title"`
	Error   string    `json:"error"`
	WhyNot  string    `json:"why_not"`
}

func loadProviderIDCorpus(t testing.TB) []providerIDCase {
	t.Helper()
	data, err := os.ReadFile("../../testdata/parser/provider-ids.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cases []providerIDCase
	if err := dec.Decode(&cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func describeIDs(cands []IDCandidate) (ids, sources []string) {
	for _, c := range cands {
		ids = append(ids, c.String())
		for _, s := range c.Sources {
			sources = append(sources, fmt.Sprintf("%s %s %d %s", c, s.Place, s.Level, s.Tag))
		}
	}
	return ids, sources
}

// checkSources checks what holds for every source: it locates its own tag
// in the input exactly as given.
func checkSources(t *testing.T, input string, cands []IDCandidate) {
	t.Helper()
	seen := map[string]bool{}
	for _, c := range cands {
		if seen[c.String()] {
			t.Errorf("%s is listed twice", c)
		}
		seen[c.String()] = true
		if len(c.Sources) == 0 {
			t.Errorf("%s has no source", c)
		}
		for _, s := range c.Sources {
			if s.Input != input || s.Start < 0 || s.End > len(input) || s.Start >= s.End || input[s.Start:s.End] != s.Tag {
				t.Fatalf("%s: source %+v doesn't locate its tag in %q", c, s, input)
			}
			if !strings.Contains(s.Component, s.Tag) || !strings.Contains(input, s.Component) {
				t.Errorf("%s: component %q doesn't hold the tag %q", c, s.Component, s.Tag)
			}
		}
	}
}

func TestProviderIDCorpus(t *testing.T) {
	for i, c := range loadProviderIDCorpus(t) {
		t.Run(fmt.Sprintf("%03d %s", i, c.Name), func(t *testing.T) {
			var got []IDCandidate
			var err error
			switch c.Func {
			case "":
				got, err = ExtractIDs(c.Name)
			case "path":
				got, err = ExtractPathIDs(c.Name, c.Root)
			default:
				t.Fatalf("unknown func %q", c.Func)
			}
			switch c.Error {
			case "":
				if err != nil {
					t.Fatal(err)
				}
			case "outside root":
				if !errors.Is(err, ErrOutsideRoot) {
					t.Errorf("error = %v, want ErrOutsideRoot", err)
				}
			default:
				t.Fatalf("unknown error %q", c.Error)
			}
			ids, sources := describeIDs(got)
			if !slices.Equal(ids, c.IDs) {
				t.Errorf("ids = %q, want %q", ids, c.IDs)
			}
			if c.Sources != nil && !slices.Equal(sources, *c.Sources) {
				t.Errorf("sources = %q, want %q", sources, *c.Sources)
			}
			checkSources(t, c.Name, got)
			if c.Title != nil {
				if title := StripIDs(c.Name); title != *c.Title {
					t.Errorf("StripIDs = %q, want %q", title, *c.Title)
				}
			}
		})
	}
}

// Offsets are bytes, also after characters of several bytes, characters
// outside the BMP and bytes that aren't UTF-8.
func TestProviderIDOffsets(t *testing.T) {
	for _, name := range []string{"葬送のフリーレン {anidb-17617}", "🎬 Film {anidb-17617}", "a\xff\xfeb {anidb-17617} \xff"} {
		got, err := ExtractIDs(name)
		if err != nil || len(got) != 1 || got[0].Value != "17617" {
			t.Errorf("%q: %v %v", name, got, err)
		}
		checkSources(t, name, got)
	}
	path := "/アニメ/葬送のフリーレン {anidb-17617}/01.mkv"
	got, err := ExtractPathIDs(path, "/アニメ")
	if err != nil || len(got) != 1 || got[0].Sources[0].Component != "葬送のフリーレン {anidb-17617}" {
		t.Fatalf("%v %v", got, err)
	}
	checkSources(t, path, got)
}

func TestProviderIDLimits(t *testing.T) {
	pad := func(n int) string { return strings.Repeat("a", n-len(" {tvdb-1}")) + " {tvdb-1}" }
	if got, err := ExtractIDs(pad(MaxNameLength)); err != nil || len(got) != 1 {
		t.Errorf("name at the limit: %v %v", got, err)
	}
	long := pad(MaxNameLength + 1)
	if got, err := ExtractIDs(long); !errors.Is(err, ErrTooLong) || got != nil {
		t.Errorf("long name: %v %v", got, err)
	}
	if got := StripIDs(long); got != long {
		t.Errorf("StripIDs changed a name over the limit: %q", got)
	}
	if _, err := ExtractPathIDs("/tv/"+long+"/x.mkv", ""); !errors.Is(err, ErrTooLong) {
		t.Errorf("long folder: %v", err)
	}
	if _, err := ExtractPathIDs(strings.Repeat("/ab", MaxPathLength), ""); !errors.Is(err, ErrTooLong) {
		t.Errorf("long path: %v", err)
	}
	if _, err := ExtractIDs("Show \x00{tvdb-1}"); !errors.Is(err, ErrNotRecognised) {
		t.Errorf("NUL in a name: %v", err)
	}
	if _, err := ExtractPathIDs("/tv/Show {tvdb-1}\x00/x.mkv", "/tv"); !errors.Is(err, ErrNotRecognised) {
		t.Errorf("NUL in a path: %v", err)
	}
}

// Crafted input at the limits stays fast: the patterns are linear, so even a
// path full of near-tags is far below one regex timeout per component.
func TestProviderIDHostileInputIsBounded(t *testing.T) {
	names := hostileNames()
	for _, unit := range []string{"tvdb-", "{tvdb-1 ", "[tvdb-1,", "tt1234567", "{tvdb-1}", "[ ", "tmdb-1-", "mal-1 ", "{tvdb-99999999999", "9"} {
		r := []rune(strings.Repeat(unit, MaxNameLength))
		names["repeat "+unit] = string(r[:MaxNameLength])
	}
	for label, name := range names {
		name = strings.ReplaceAll(name, "/", "|")
		path := name
		for len(path)+1+len(name) <= MaxPathLength {
			path += "/" + name
		}
		start := time.Now()
		got, err := ExtractPathIDs(path, "")
		StripIDs(name)
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("%s took %v", label, d)
		}
		if err != nil {
			t.Errorf("%s: %v", label, err)
		}
		checkSources(t, path, got)
	}
}

func FuzzProviderIDs(f *testing.F) {
	for _, c := range loadProviderIDCorpus(f) {
		f.Add(c.Name, c.Root)
	}
	f.Fuzz(func(t *testing.T, input, root string) {
		if cands, err := ExtractIDs(input); err == nil {
			checkSources(t, input, cands)
			for _, c := range cands {
				// A canonical value reads back as itself.
				again, err := ExtractIDs("{" + string(c.Provider) + "-" + c.Value + "}")
				if err != nil || len(again) != 1 || again[0].ProviderID != c.ProviderID {
					t.Errorf("%s reads back as %v (%v)", c, again, err)
				}
			}
			if s := StripIDs(input); len(cands) == 0 && s != input {
				t.Errorf("StripIDs changed %q to %q without a tag", input, s)
			}
		}
		if cands, err := ExtractPathIDs(input, root); err == nil {
			checkSources(t, input, cands)
		}
		if utf8.ValidString(input) && !utf8.ValidString(StripIDs(input)) {
			t.Errorf("StripIDs broke the encoding of %q", input)
		}
	})
}
