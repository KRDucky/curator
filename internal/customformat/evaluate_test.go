package customformat

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/language"
)

const gb = int64(1 << 30)

func parsed(t *testing.T, kind parser.Kind, name string) Release {
	t.Helper()
	p, err := parser.Parse(name, kind)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return NewRelease(p)
}

func format(app App, conditions ...Condition) Format {
	return Format{ID: db.NewID(), App: app, Origin: User, Definition: Definition{Name: "F", Conditions: conditions}}
}

func TestNewRelease(t *testing.T) {
	r := parsed(t, parser.TV, "Show.S01E01E02.German.1080p.WEB-DL.x264-GRP")
	if r.Type != parser.ReleaseTypeMultiEpisode || len(r.Languages) != 1 || r.Languages[0] != language.German {
		t.Errorf("got %+v", r)
	}
	if r := parsed(t, parser.Movies, "Movie.2020.French.1080p.WEB-DL.x264-GRP"); len(r.Languages) != 1 || r.Languages[0] != language.French || r.Type != parser.ReleaseTypeUnknown {
		t.Errorf("got %+v", r)
	}
	if r := NewRelease(parser.Release{Name: "x", Kind: parser.TV}); len(r.Languages) != 1 || r.Languages[0] != language.Unknown {
		t.Errorf("an unread name has languages %v", r.Languages)
	}
}

// Every condition type, met and not met. Each case also runs negated, which
// must turn the outcome around.
func TestConditionTypes(t *testing.T) {
	const (
		show  = "Show.S01E01.1080p.WEB-DL.x264-GRP"
		movie = "Movie.Title.2016.1080p.BluRay.x264-GRP"
	)
	pattern := func(typ ConditionType, p string) Condition { return Condition{Type: typ, Pattern: p} }
	lang := func(l string, except bool) Condition {
		return Condition{Type: TypeLanguage, Language: l, ExceptLanguage: except}
	}
	source := func(s, m string) Condition { return Condition{Type: TypeSource, Source: s, Modifier: m} }
	size := func(minimum, maximum *int64) Condition { return Condition{Type: TypeSize, Min: minimum, Max: maximum} }
	year := func(minimum, maximum *int64) Condition { return Condition{Type: TypeYear, Min: minimum, Max: maximum} }
	for _, tc := range []struct {
		what string
		kind parser.Kind
		name string
		set  func(*Release)
		c    Condition
		want bool
	}{
		{"title", parser.TV, show, nil, pattern(TypeReleaseTitle, `\bX264\b`), true},
		{"title without a match", parser.TV, show, nil, pattern(TypeReleaseTitle, `x265`), false},
		{"title sees the series name", parser.TV, show, nil, pattern(TypeReleaseTitle, `^show`), true},
		{"title has no file extension", parser.TV, show + ".mkv", nil, pattern(TypeReleaseTitle, `mkv`), false},
		{"title doesn't see the movie's name", parser.Movies, "Extended.Title.2016.1080p.BluRay.x264-GRP", nil, pattern(TypeReleaseTitle, `extended`), false},
		{"title is in the rest of a movie name", parser.Movies, "Title.2016.Extended.1080p.BluRay.x264-GRP", nil, pattern(TypeReleaseTitle, `extended`), true},

		{"group", parser.TV, show, nil, pattern(TypeReleaseGroup, `^(grp)$`), true},
		{"another group", parser.Movies, movie, nil, pattern(TypeReleaseGroup, `^(other)$`), false},
		{"no group matches no pattern", parser.TV, "Show.S01E01.1080p.WEB-DL.x264", nil, pattern(TypeReleaseGroup, `^(?!grp)`), false},

		{"edition", parser.Movies, "Movie.Title.2016.Directors.Cut.1080p.BluRay.x264-GRP", nil, pattern(TypeEdition, `^directors cut$`), true},
		{"another edition", parser.Movies, "Movie.Title.2016.Directors.Cut.1080p.BluRay.x264-GRP", nil, pattern(TypeEdition, `imax`), false},
		// Unlike a missing group, Radarr matches a missing edition as "".
		{"no edition is empty text", parser.Movies, movie, nil, pattern(TypeEdition, `^(?!.*imax)`), true},

		{"language", parser.TV, "Show.S01E01.German.1080p.WEB-DL.x264-GRP", nil, lang("german", false), true},
		{"other language", parser.TV, "Show.S01E01.German.1080p.WEB-DL.x264-GRP", nil, lang("french", false), false},
		{"unknown language", parser.TV, show, nil, lang("unknown", false), true},
		{"any but German", parser.TV, show, func(r *Release) { r.Languages = []language.Language{language.German, language.English} }, lang("german", true), true},
		{"only German", parser.TV, show, func(r *Release) { r.Languages = []language.Language{language.German} }, lang("german", true), false},
		{"original", parser.TV, show, func(r *Release) {
			r.OriginalLanguage, r.Languages = language.Japanese, []language.Language{language.Japanese}
		}, lang("original", false), true},
		{"not the original", parser.Movies, movie, func(r *Release) {
			r.OriginalLanguage, r.Languages = language.Japanese, []language.Language{language.English}
		}, lang("original", false), false},
		{"other than the original", parser.Movies, movie, func(r *Release) {
			r.OriginalLanguage, r.Languages = language.Japanese, []language.Language{language.Japanese, language.English}
		}, lang("original", true), true},
		{"no title known", parser.TV, show, func(r *Release) { r.Languages = []language.Language{language.English} }, lang("original", false), false},
		{"original language unknown", parser.TV, show, func(r *Release) {
			r.OriginalLanguage, r.Languages = language.Unknown, []language.Language{language.Unknown}
		}, lang("original", false), false},
		{"no languages", parser.TV, show, func(r *Release) { r.Languages = nil }, lang("german", true), false},

		{"source", parser.TV, show, nil, source("web", "none"), true},
		{"another source", parser.TV, show, nil, source("webrip", "none"), false},
		{"Sonarr's Bluray is not a remux", parser.TV, "Show.S01E01.1080p.BluRay.Remux.AVC-GRP", nil, source("bluray", "none"), false},
		{"Sonarr's Bluray remux", parser.TV, "Show.S01E01.1080p.BluRay.Remux.AVC-GRP", nil, source("bluray", "remux"), true},
		{"Radarr's Bluray includes remuxes", parser.Movies, "Movie.Title.2016.1080p.BluRay.Remux.AVC-GRP", nil, source("bluray", ""), true},

		{"resolution", parser.TV, show, nil, Condition{Type: TypeResolution, Resolution: 1080}, true},
		{"another resolution", parser.TV, show, nil, Condition{Type: TypeResolution, Resolution: 2160}, false},
		// The apps disagree on a DVD's resolution.
		{"DVD in Sonarr", parser.TV, "Show.S01E01.DVDRip.x264-GRP", nil, Condition{Type: TypeResolution, Resolution: 480}, true},
		{"DVD in Radarr", parser.Movies, "Movie.Title.2016.DVDRip.x264-GRP", nil, Condition{Type: TypeResolution, Resolution: 480}, false},

		{"quality modifier", parser.Movies, "Movie.Title.2016.1080p.BluRay.Remux.AVC-GRP", nil, Condition{Type: TypeQualityModifier, Modifier: "remux"}, true},
		{"no quality modifier", parser.Movies, movie, nil, Condition{Type: TypeQualityModifier, Modifier: "none"}, true},
		{"another quality modifier", parser.Movies, movie, nil, Condition{Type: TypeQualityModifier, Modifier: "brdisk"}, false},

		{"size within", parser.TV, show, func(r *Release) { r.Size = 5 * gb }, size(ptr(gb), ptr(10*gb)), true},
		{"size at the minimum", parser.TV, show, func(r *Release) { r.Size = gb }, size(ptr(gb), ptr(10*gb)), false},
		{"size just over the minimum", parser.TV, show, func(r *Release) { r.Size = gb + 1 }, size(ptr(gb), ptr(10*gb)), true},
		{"size at the maximum", parser.TV, show, func(r *Release) { r.Size = 10 * gb }, size(ptr(gb), ptr(10*gb)), true},
		{"size over the maximum", parser.TV, show, func(r *Release) { r.Size = 10*gb + 1 }, size(ptr(gb), ptr(10*gb)), false},
		{"size with only a minimum", parser.TV, show, func(r *Release) { r.Size = 500 * gb }, size(ptr(gb), nil), true},
		{"size with only a maximum", parser.TV, show, func(r *Release) { r.Size = 1 }, size(nil, ptr(gb)), true},
		{"unknown size", parser.TV, show, nil, size(nil, ptr(gb)), false},

		{"flag", parser.TV, show, func(r *Release) { r.Flags = []Flag{FlagScene, FlagFreeleech} }, Condition{Type: TypeIndexerFlag, Flag: FlagFreeleech}, true},
		{"another flag", parser.TV, show, func(r *Release) { r.Flags = []Flag{FlagFreeleech75} }, Condition{Type: TypeIndexerFlag, Flag: FlagFreeleech}, false},
		{"no flags", parser.Movies, movie, nil, Condition{Type: TypeIndexerFlag, Flag: FlagInternal}, false},

		{"release type", parser.TV, "Show.S01.1080p.WEB-DL.x264-GRP", nil, Condition{Type: TypeReleaseType, ReleaseType: "season_pack"}, true},
		{"another release type", parser.TV, show, nil, Condition{Type: TypeReleaseType, ReleaseType: "season_pack"}, false},
		{"unknown release type", parser.TV, show, func(r *Release) { r.Type = parser.ReleaseTypeUnknown }, Condition{Type: TypeReleaseType, ReleaseType: "unknown"}, true},

		{"year", parser.Movies, movie, nil, year(ptr(int64(2016)), ptr(int64(2016))), true},
		{"year before", parser.Movies, movie, nil, year(ptr(int64(2017)), ptr(int64(2020))), false},
		{"year after", parser.Movies, movie, nil, year(nil, ptr(int64(2015))), false},
		{"year in the name wins", parser.Movies, movie, func(r *Release) { r.TitleYear = 1999 }, year(ptr(int64(2016)), nil), true},
		{"year from the title", parser.Movies, movie, func(r *Release) { r.Parsed.Movie.Year, r.TitleYear = 0, 1999 }, year(ptr(int64(1999)), ptr(int64(1999))), true},
		{"no year", parser.Movies, movie, func(r *Release) { r.Parsed.Movie.Year = 0 }, year(ptr(int64(0)), ptr(int64(3000))), false},
	} {
		r := parsed(t, tc.kind, tc.name)
		if tc.set != nil {
			tc.set(&r)
		}
		for _, negate := range []bool{false, true} {
			tc.c.Name, tc.c.Negate = tc.what, negate
			f := format(r.App(), tc.c)
			if err := f.Validate(); err != nil {
				t.Fatalf("%s: %v", tc.what, err)
			}
			want := NotMet
			if tc.want != negate {
				want = Met
			}
			got := Evaluate(f, r)
			if err := got.Validate(); err != nil {
				t.Errorf("%s: %v", tc.what, err)
			}
			if got.Outcome != want || got.Conditions[0].Outcome != want {
				t.Errorf("%s, negate %v: %s (%s), want %s", tc.what, negate, got.Outcome, got.Conditions[0].Reason, want)
			}
			if c := got.Conditions[0]; c.Name != tc.what || c.Type != tc.c.Type || c.Negate != negate || strings.Contains(c.Reason, "negated") != negate {
				t.Errorf("%s: result %+v", tc.what, c)
			}
			if got.FormatID != f.ID || got.Name != "F" {
				t.Errorf("%s: result names %v %q", tc.what, got.FormatID, got.Name)
			}
		}
	}
}

// slow never finishes on slowName in time.
const (
	slow     = `(\w+)+$`
	slowName = "Show.S01E01.1080p.WEB-DL.aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa!"
)

func unsupported(raw string) Condition {
	return Condition{Name: "new", Type: TypeUnsupported, Problem: "newer than Curator", Raw: json.RawMessage(raw)}
}

func with(c Condition, name string, required, negate bool) Condition {
	c.Name, c.Required, c.Negate = name, required, negate
	return c
}

// Conditions of one type are alternatives unless required, and every type
// present must be satisfied (SpecificationMatchesGroup.cs).
func TestGrouping(t *testing.T) {
	yes, no := title("", `1080p`), title("", `2160p`)
	res, noRes := Condition{Type: TypeResolution, Resolution: 1080}, Condition{Type: TypeResolution, Resolution: 720}
	unsure := title("", slow)
	otherType := unsupported(`{"implementation":"FutureSpecification"}`)
	sameType := unsupported(`{"implementation":"ReleaseTitleSpecification"}`)
	noType := unsupported(`{}`)
	r := parsed(t, parser.TV, slowName)
	for _, tc := range []struct {
		what string
		cs   []Condition
		want Outcome
		says string
	}{
		{"one of a type is enough", []Condition{no, yes}, Met, ""},
		{"none of a type", []Condition{no, no}, NotMet, "release title"},
		{"every type counts", []Condition{yes, noRes}, NotMet, "resolution"},
		{"two types", []Condition{yes, no, noRes, res}, Met, ""},
		{"required and met", []Condition{with(yes, "r", true, false), no}, Met, ""},
		{"required and not met", []Condition{with(no, "r", true, false), yes}, NotMet, `"r"`},
		{"two required", []Condition{with(yes, "r", true, false), with(no, "s", true, false)}, NotMet, `"s"`},
		{"required negated", []Condition{yes, with(no, "r", true, true)}, Met, ""},
		{"required negated, found", []Condition{yes, with(yes, "r", true, true)}, NotMet, `"r"`},
		{"an optional negated one is enough", []Condition{no, with(no, "n", false, true)}, Met, ""},

		{"undecided alone", []Condition{unsure}, Undecided, "too long"},
		{"undecided and negated", []Condition{with(unsure, "u", false, true)}, Undecided, `"u"`},
		{"undecided beside one that is met", []Condition{unsure, yes}, Met, ""},
		{"undecided beside one that isn't", []Condition{no, unsure}, Undecided, ""},
		{"undecided and required", []Condition{with(unsure, "u", true, false), yes}, Undecided, `"u"`},
		{"undecided beside a required failure", []Condition{with(unsure, "u", true, false), with(no, "r", true, false)}, NotMet, `"r"`},
		{"undecided beside another type's failure", []Condition{unsure, noRes}, NotMet, "resolution"},

		{"unsupported alone", []Condition{otherType}, Undecided, "newer than Curator"},
		{"unsupported of another type", []Condition{yes, otherType}, Undecided, "newer than Curator"},
		{"unsupported and optional of a type that is met", []Condition{yes, sameType}, Met, ""},
		{"unsupported could have satisfied its type", []Condition{no, sameType}, Undecided, "newer than Curator"},
		{"unsupported of an unknown type could satisfy any", []Condition{no, noType}, Undecided, "newer than Curator"},
		{"unsupported can't undo a required failure", []Condition{with(no, "r", true, false), noType}, NotMet, `"r"`},
	} {
		got := Evaluate(format(Sonarr, tc.cs...), r)
		if err := got.Validate(); err != nil {
			t.Errorf("%s: %v", tc.what, err)
		}
		if got.Outcome != tc.want || !strings.Contains(got.Reason, tc.says) {
			t.Errorf("%s: %s (%s), want %s mentioning %q", tc.what, got.Outcome, got.Reason, tc.want, tc.says)
		}
		if len(got.Conditions) != len(tc.cs) {
			t.Errorf("%s: %d results for %d conditions", tc.what, len(got.Conditions), len(tc.cs))
		}
	}
}

// What can't be evaluated is Undecided, never quietly NotMet.
func TestUndecided(t *testing.T) {
	show := parsed(t, parser.TV, "Show.S01E01.1080p.WEB-DL.x264-GRP")
	for name, tc := range map[string]struct {
		f    Format
		says string
	}{
		"pattern that doesn't compile": {format(Sonarr, title("bad", `(`)), "can't be read"},
		"unknown condition type":       {format(Sonarr, Condition{Name: "x", Type: "x"}), "unknown condition type"},
		"no conditions":                {format(Sonarr), "no conditions"},
		"format for the other app":     {format(Radarr, title("t", `1080p`)), "Radarr"},
	} {
		got := Evaluate(tc.f, show)
		if err := got.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got.Outcome != Undecided || !strings.Contains(got.Reason, tc.says) {
			t.Errorf("%s: %s (%s)", name, got.Outcome, got.Reason)
		}
	}
}

// Radarr and Sonarr fall back to the plain name when they can't read it.
func TestUnreadName(t *testing.T) {
	for _, kind := range []parser.Kind{parser.TV, parser.Movies} {
		r := NewRelease(parser.Release{Name: "whatever? x265", Kind: kind})
		for want, c := range map[Outcome]Condition{Met: title("t", `whatever x265|whatever\? x265`), NotMet: {Name: "g", Type: TypeReleaseGroup, Pattern: `.*`}} {
			if got := Evaluate(format(r.App(), c), r); got.Outcome != want {
				t.Errorf("%s %s: %s (%s)", kind, c.Name, got.Outcome, got.Reason)
			}
		}
		if got := Evaluate(format(r.App(), Condition{Name: "r", Type: TypeResolution}), r); got.Outcome != Met {
			t.Errorf("%s: an unread name's resolution isn't 0: %s", kind, got.Reason)
		}
	}
}

func TestEvaluateUsesEdits(t *testing.T) {
	f := guideFormat()
	r := parsed(t, parser.Movies, "Movie.Title.2016.1080p.BluRay.x265-GRP")
	f.Edits = &Edits{Name: ptr("Mine"), Conditions: []Condition{title("x265", `x265`)}}
	if got := Evaluate(f, r); got.Outcome != Met || got.Name != "Mine" {
		t.Errorf("got %+v", got)
	}
}

// Reasons are stored as jsonb and shown, so text from a release name must be
// short and printable.
func TestReasonsAreSafe(t *testing.T) {
	r := NewRelease(parser.Release{Name: "a\n\x1b[31m" + strings.Repeat("b", 250), Kind: parser.TV})
	reason := Evaluate(format(Sonarr, title("t", `a[\s\S]+`)), r).Conditions[0].Reason
	if len(reason) > 160 || strings.ContainsAny(reason, "\n\x1b") {
		t.Errorf("reason %q", reason)
	}
}

func TestCheckPatterns(t *testing.T) {
	ok := Definition{Name: "F", Conditions: []Condition{title("a", `x`), {Name: "s", Type: TypeSize, Max: ptr(gb)}, unsupported(`{}`)}}
	if err := ok.CheckPatterns(); err != nil {
		t.Error(err)
	}
	for _, typ := range []ConditionType{TypeReleaseTitle, TypeReleaseGroup, TypeEdition} {
		bad := Definition{Name: "F", Conditions: []Condition{title("a", `x`), {Name: "b", Type: typ, Pattern: `\p{Greek}`}}}
		if err := bad.CheckPatterns(); err == nil || !strings.Contains(err.Error(), `"F", condition 2 (b)`) || !strings.Contains(err.Error(), "Greek") {
			t.Errorf("%s: %v", typ, err)
		}
	}
}

func TestMatcherIsConcurrent(t *testing.T) {
	m := NewMatcher(guideFormat(), nil)
	r := parsed(t, parser.Movies, "Movie.Title.2016.1080p.BluRay.AV1-GRP")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				if got := m.Evaluate(r); got.Outcome != Met {
					t.Errorf("%s: %s", got.Outcome, got.Reason)
				}
			}
		})
	}
	wg.Wait()
}

// Every condition type and mix of required and negated conditions, on real
// names, against what Sonarr and Radarr answered
// (testdata/customformat/README.md).
func TestMatchesRealApps(t *testing.T) {
	var sets []struct {
		App      App               `json:"app"`
		Formats  []json.RawMessage `json:"formats"`
		Releases []struct {
			Name    string   `json:"name"`
			Formats []string `json:"formats"`
		} `json:"releases"`
	}
	readTestdata(t, "app-matches.json", &sets)
	if len(sets) != len(Apps) {
		t.Fatalf("%d sets", len(sets))
	}
	for _, set := range sets {
		var ms []*Matcher
		types := map[ConditionType]bool{}
		for _, raw := range set.Formats {
			d, err := ParseArr(set.App, raw)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range d.Conditions {
				types[c.Type] = true
			}
			ms = append(ms, NewMatcher(Format{App: set.App, Origin: User, Definition: d}, nil))
		}
		for _, i := range implementations {
			if (i.only == "" || i.only == set.App) && !types[i.typ] {
				t.Errorf("%s: no format has a %s condition", set.App, i.typ)
			}
		}
		kind := parser.TV
		if set.App == Radarr {
			kind = parser.Movies
		}
		for _, rel := range set.Releases {
			r := parsed(t, kind, rel.Name)
			for _, m := range ms {
				want := NotMet
				if slices.Contains(rel.Formats, m.name) {
					want = Met
				}
				if got := m.Evaluate(r); got.Outcome != want {
					t.Errorf("%s, %s on %s: %s (%s), want %s", set.App, m.name, rel.Name, got.Outcome, got.Reason, want)
				}
			}
		}
	}
}
