package customformat

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/rx"
)

// fixedFormat is the guide's own format that a fix is for, as pinned in
// testdata.
func fixedFormat(t *testing.T, fix Fix, app App) Format {
	t.Helper()
	var all []struct {
		App     App             `json:"app"`
		Fix     string          `json:"fix"`
		Origin  Origin          `json:"origin"`
		GuideID string          `json:"guide_id"`
		Format  json.RawMessage `json:"format"`
	}
	readTestdata(t, "disc-formats.json", &all)
	for _, f := range all {
		if f.App == app && f.Fix == fix.ID {
			d, err := ParseArr(app, f.Format)
			if err != nil {
				t.Fatal(err)
			}
			return Format{App: app, Origin: f.Origin, GuideID: f.GuideID, Definition: d}
		}
	}
	t.Fatalf("there is no %s format for %s", fix.ID, app)
	return Format{}
}

func readTestdata(t *testing.T, name string, to any) {
	t.Helper()
	b, err := os.ReadFile("../../testdata/customformat/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, to); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestFixesAreComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range Fixes() {
		if f.ID == "" || seen[f.ID] || f.Name == "" || f.Reason == "" || !f.Origin.IsGuide() || len(f.GuideIDs) == 0 || f.Original == f.Pattern {
			t.Errorf("fix %+v is incomplete or repeated", f)
		}
		seen[f.ID] = true
		for _, p := range []string{f.Original, f.Pattern} {
			if _, err := rx.Compile(p); err != nil {
				t.Errorf("%s: %v", f.ID, err)
			}
		}
	}
	if !seen["br-disk"] || !seen["full-disc"] {
		t.Errorf("fixes are %v", seen)
	}
}

func TestFixOnlyForTheGuidesFormat(t *testing.T) {
	for _, fix := range Fixes() {
		for app := range fix.GuideIDs {
			f := fixedFormat(t, fix, app)
			if got, ok := f.Fix(nil); !ok || got.ID != fix.ID {
				t.Errorf("%s %s isn't fixed", app, fix.ID)
			}
			if _, ok := f.Fix(FixesOff{fix.ID: true}); ok {
				t.Errorf("%s %s is fixed while the fix is off", app, fix.ID)
			}
			at := slices.IndexFunc(f.Effective().Conditions, func(c Condition) bool { return c.Pattern == fix.Original })
			if at < 0 {
				t.Fatalf("%s: the fix changed the format itself", fix.ID)
			}
			for name, change := range map[string]func(*Format){
				"another format":      func(f *Format) { f.GuideID = "x" },
				"the user's own":      func(f *Format) { f.Origin, f.GuideID = User, "" },
				"the user changed it": func(f *Format) { f.Edits = &Edits{Conditions: []Condition{title("mine", `mine`)}} },
				"another condition type": func(f *Format) {
					f.Definition.Conditions[at].Type = TypeReleaseGroup
				},
			} {
				other := fixedFormat(t, fix, app)
				change(&other)
				if _, ok := other.Fix(nil); ok {
					t.Errorf("%s %s: fixed although it is %s", app, fix.ID, name)
				}
			}
			// A fix outranks the guide, also after the guide changes its pattern.
			extra := title("extra", `extra`)
			for name, change := range map[string]func(*Format){
				"changed the pattern": func(f *Format) { f.Definition.Conditions[at].Pattern = `^.` },
				"changed the pattern and the condition's name": func(f *Format) {
					f.Definition.Conditions[at].Pattern, f.Definition.Conditions[at].Name = `^.`, "Disc"
				},
				"changed the pattern and added a condition": func(f *Format) {
					f.Definition.Conditions[at].Pattern = `^.`
					f.Definition.Conditions = append(f.Definition.Conditions, extra)
				},
				"changed the pattern, and the user added a condition": func(f *Format) {
					f.Definition.Conditions[at].Pattern = `^.`
					f.Edits = &Edits{Conditions: append(slices.Clone(f.Definition.Conditions), extra)}
				},
			} {
				later := fixedFormat(t, fix, app)
				change(&later)
				got, ok := later.Fix(nil)
				if !ok || got.Original != `^.` {
					t.Errorf("%s %s: the guide %s: fixed %v, original %q", app, fix.ID, name, ok, got.Original)
				}
				// The guide's new pattern matches everything; the fix doesn't.
				kind, encode := parser.TV, "[Group] Series Title - 05 (BD 1080p HEVC FLAC) [5BCD56B8]"
				if app == Radarr {
					kind, encode = parser.Movies, "[Group] Movie Title (2016) [BD 1080p HEVC FLAC]"
				}
				res := NewMatcher(later, nil).Evaluate(parsed(t, kind, encode))
				if res.Outcome != NotMet || !mentionsFix(res) {
					t.Errorf("%s %s: the guide %s: an encode is %s", app, fix.ID, name, res.Outcome)
				}
			}
			renamed := fixedFormat(t, fix, app)
			renamed.Edits = &Edits{Name: ptr("My discs")}
			if _, ok := renamed.Fix(nil); !ok {
				t.Errorf("%s %s: renaming the format lost the fix", app, fix.ID)
			}
		}
	}
}

// Every case runs with the fix on and off (testdata/customformat/README.md).
func TestFixCorpus(t *testing.T) {
	var cases []struct {
		Name     string          `json:"name"`
		App      App             `json:"app"`
		Want     map[string]bool `json:"want"`
		Original map[string]bool `json:"original"`
		Why      string          `json:"why"`
	}
	readTestdata(t, "disc-fixes.json", &cases)
	changed := map[string]int{}
	for _, tc := range cases {
		kind := parser.TV
		if tc.App == Radarr {
			kind = parser.Movies
		}
		r := parsed(t, kind, tc.Name)
		for _, results := range []map[string]bool{tc.Want, tc.Original} {
			for _, fix := range Fixes() {
				if _, ok := results[fix.ID]; !ok || len(results) != len(Fixes()) {
					t.Fatalf("%s: the results must be for exactly the fixes there are, not %v", tc.Name, results)
				}
			}
		}
		if differs := !maps.Equal(tc.Want, tc.Original); differs != (tc.Why != "") {
			t.Errorf("%s: a difference needs a reason, and only a difference", tc.Name)
		}
		for _, fix := range Fixes() {
			f := fixedFormat(t, fix, tc.App)
			if got := NewMatcher(f, nil).Evaluate(r); (got.Outcome == Met) != tc.Want[fix.ID] || got.Outcome == Undecided {
				t.Errorf("%s with the %s fix: %s, want met %v", tc.Name, fix.ID, got.Outcome, tc.Want[fix.ID])
			} else if !mentionsFix(got) {
				t.Errorf("%s: the %s result doesn't mention the fix", tc.Name, fix.ID)
			}
			got := NewMatcher(f, FixesOff{fix.ID: true}).Evaluate(r)
			if (got.Outcome == Met) != tc.Original[fix.ID] || got.Outcome == Undecided {
				t.Errorf("%s without the %s fix: %s, want met %v", tc.Name, fix.ID, got.Outcome, tc.Original[fix.ID])
			}
			if mentionsFix(got) {
				t.Errorf("%s: the reason mentions a fix that is off", tc.Name)
			}
			if tc.Want[fix.ID] != tc.Original[fix.ID] {
				changed[string(tc.App)+" "+fix.ID]++
			}
		}
	}
	for _, app := range Apps {
		for _, fix := range Fixes() {
			if changed[string(app)+" "+fix.ID] == 0 {
				t.Errorf("no case shows the %s fix changing anything in %s", fix.ID, app)
			}
		}
	}
}

func mentionsFix(m MatchResult) bool {
	return slices.ContainsFunc(m.Conditions, func(c ConditionResult) bool { return strings.Contains(c.Reason, "Curator fix") })
}

func TestFixSwitch(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	s := NewStore(d)
	check := func(want FixesOff, wantNote bool) {
		t.Helper()
		got, note, err := s.FixesOff(ctx)
		if err != nil || !maps.Equal(got, want) || (note != "") != wantNote {
			t.Errorf("got %v, note %q, %v; want %v", got, note, err, want)
		}
	}
	set := func(id string, on bool) {
		t.Helper()
		if err := s.SetFix(ctx, id, on); err != nil {
			t.Fatal(err)
		}
	}
	check(nil, false)
	set("br-disk", false)
	check(FixesOff{"br-disk": true}, false)
	set("full-disc", false)
	check(FixesOff{"br-disk": true, "full-disc": true}, false)
	set("br-disk", true)
	check(FixesOff{"full-disc": true}, false)
	if err := s.SetFix(ctx, "nope", false); err == nil {
		t.Error("an unknown fix was switched")
	}
	if _, err := d.SQL.ExecContext(ctx, `UPDATE settings SET value = '"gone"'::jsonb WHERE key = 'customformat.fix.full-disc'`); err != nil {
		t.Fatal(err)
	}
	check(nil, true)
}
