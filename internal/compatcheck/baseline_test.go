package compatcheck

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
)

func sample(t *testing.T) (Plan, Baseline) {
	t.Helper()
	p := Plan{Cases: []Case{{ID: "a", App: customformat.Sonarr, Name: "Foo.S01E01"}, {ID: "b", App: customformat.Radarr, Name: "Foo.2020"}}, Formats: []Format{{ID: "s", App: customformat.Sonarr}, {ID: "r", App: customformat.Radarr}}}
	d, err := PlanDigest(p)
	if err != nil {
		t.Fatal(err)
	}
	info := AppRun{Version: "test-version", ImageID: "sha256:" + strings.Repeat("a", 64), RepoDigests: []string{"image@sha256:" + strings.Repeat("a", 64)}}
	b := Baseline{PlanDigest: d, CapturedAt: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), Apps: map[customformat.App]AppRun{customformat.Sonarr: info, customformat.Radarr: info}, Results: map[string]Result{"a": {Parsed: true, Matches: []string{"s"}}, "b": {Parsed: true, Matches: []string{}}}}
	return p, b
}

func TestBaselineRequiresExactCompleteOracle(t *testing.T) {
	tests := map[string]func(*Baseline){
		"stale-plan":          func(b *Baseline) { b.PlanDigest = "other" },
		"missing-case":        func(b *Baseline) { delete(b.Results, "a") },
		"missing-image":       func(b *Baseline) { delete(b.Apps, customformat.Sonarr) },
		"unknown-match":       func(b *Baseline) { b.Results["a"] = Result{Parsed: true, Matches: []string{"unknown"}} },
		"wrong-app-match":     func(b *Baseline) { b.Results["a"] = Result{Parsed: true, Matches: []string{"r"}} },
		"duplicate-match":     func(b *Baseline) { b.Results["a"] = Result{Parsed: true, Matches: []string{"s", "s"}} },
		"missing-match-list":  func(b *Baseline) { b.Results["a"] = Result{Parsed: true} },
		"unparsed-with-match": func(b *Baseline) { b.Results["a"] = Result{Matches: []string{"s"}} },
		"upstream-undecided": func(b *Baseline) {
			b.Results["a"] = Result{Parsed: true, Matches: []string{}, Undecided: []string{"s"}}
		},
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			p, b := sample(t)
			mutate(&b)
			if b.Validate(p) == nil {
				t.Fatal("accepted invalid oracle")
			}
		})
	}
	p, b := sample(t)
	if err := b.Validate(p); err != nil {
		t.Fatal(err)
	}
}

func TestDifferencesRequireExactReviewedValues(t *testing.T) {
	p, b := sample(t)
	actual := map[string]Result{"a": {Parsed: true, Matches: []string{}, Undecided: []string{"s"}}, "b": {Parsed: false, Matches: []string{}}}
	diffs, err := Differences(p, b, actual)
	if err != nil || len(diffs) != 2 {
		t.Fatalf("got %+v, %v", diffs, err)
	}
	if diffs[0].Upstream != "met" || diffs[0].Curator != "undecided" || diffs[1].Field != "parsed" {
		t.Fatalf("wrong differences: %+v", diffs)
	}
	if CheckDifferences(diffs, nil) == nil {
		t.Fatal("unapproved difference passed")
	}
	allow := append([]Difference(nil), diffs...)
	for i := range allow {
		allow[i].Why = "independently reviewed exact difference"
	}
	if err := CheckDifferences(diffs, allow); err != nil {
		t.Fatal(err)
	}
	tests := map[string][]Difference{
		"changed-value":       {{Case: "a", Field: "s", Upstream: "met", Curator: "not_met", Why: "old result"}, allow[1]},
		"missing-rationale":   {diffs[0], allow[1]},
		"stale-exemption":     append(append([]Difference(nil), allow...), Difference{Case: "gone", Field: "parsed", Upstream: "true", Curator: "false", Why: "old"}),
		"duplicate-exemption": append(append([]Difference(nil), allow...), allow[0]),
		"wildcard":            {{Case: "*", Field: "s", Upstream: "met", Curator: "undecided", Why: "broad"}, allow[1]},
	}
	for name, items := range tests {
		t.Run(name, func(t *testing.T) {
			if CheckDifferences(diffs, items) == nil {
				t.Fatal("accepted invalid exemption")
			}
		})
	}
}

func TestCompatibilityPlanCoverage(t *testing.T) {
	s, err := Load(fixtureRoot)
	if err != nil {
		t.Fatal(err)
	}
	p, err := BuildPlan("../../testdata/parser", s)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Formats) != 968 || len(p.Cases) != 4114 {
		t.Fatalf("format/case coverage: %d/%d", len(p.Formats), len(p.Cases))
	}
	cases, formats := map[customformat.App]int{}, map[customformat.App]int{}
	for _, c := range p.Cases {
		cases[c.App]++
	}
	for _, f := range p.Formats {
		formats[f.App]++
	}
	if cases[customformat.Sonarr] != 1991 || cases[customformat.Radarr] != 2123 || formats[customformat.Sonarr] != 477 || formats[customformat.Radarr] != 491 {
		t.Fatalf("unexpected app coverage: %v %v", cases, formats)
	}
	t.Logf("plan: %v cases, %v formats; exclusions: %v", cases, formats, p.Excluded)
}

func TestEvaluateRunsParserAndFormatMatcher(t *testing.T) {
	raw := []byte(`{"name":"AV1","specifications":[{"name":"codec","implementation":"ReleaseTitleSpecification","negate":false,"required":true,"fields":{"value":"\\bAV1\\b"}}]}`)
	d, err := customformat.ParseArr(customformat.Sonarr, raw)
	if err != nil {
		t.Fatal(err)
	}
	p := Plan{
		Formats: []Format{{ID: "s", App: customformat.Sonarr, Format: customformat.Format{App: customformat.Sonarr, Origin: customformat.TRaSH, GuideID: "test", Definition: d}}},
		Cases: []Case{
			{ID: "av1", App: customformat.Sonarr, Name: "Series.Title.S01E01.1080p.WEB-DL.AV1"},
			{ID: "hevc", App: customformat.Sonarr, Name: "Series.Title.S01E01.1080p.WEB-DL.HEVC"},
			{ID: "reject", App: customformat.Sonarr, Name: "\x00"},
		},
	}
	got := Evaluate(p, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), false)
	if !got["av1"].Parsed || len(got["av1"].Matches) != 1 || got["av1"].Matches[0] != "s" || !got["hevc"].Parsed || len(got["hevc"].Matches) != 0 || got["reject"].Parsed {
		t.Fatalf("unexpected evaluation: %+v", got)
	}
}

// TestCapturedDiscCorrectionsMatchOriginalWhenDisabled proves that the
// reviewed disc-format deviations follow the actual fix toggles, not merely
// a coincidental difference in parser/matcher behavior.
func TestCapturedDiscCorrectionsMatchOriginalWhenDisabled(t *testing.T) {
	s, err := Load(fixtureRoot)
	if err != nil {
		t.Fatal(err)
	}
	p, err := BuildPlan("../../testdata/parser", s)
	if err != nil {
		t.Fatal(err)
	}
	var b Baseline
	if err := ReadJSON(filepath.Join(fixtureRoot, "upstream-capture.json"), &b); err != nil {
		t.Fatal(err)
	}
	if err := b.Validate(p); err != nil {
		t.Fatal(err)
	}
	var ledger []Difference
	if err := ReadJSON(filepath.Join(fixtureRoot, "allowlist.json"), &ledger); err != nil {
		t.Fatal(err)
	}
	discs := map[string]bool{}
	sub := Plan{}
	for _, f := range p.Formats {
		if f.Name == "BR-DISK" || f.Name == "Full Disc" {
			discs[f.ID] = true
			sub.Formats = append(sub.Formats, f)
		}
	}
	cases := map[string]bool{}
	var entries []Difference
	for _, d := range ledger {
		if discs[d.Field] {
			entries = append(entries, d)
			cases[d.Case] = true
		}
	}
	if len(entries) != 45 {
		t.Fatalf("disc format correction count: got %d, want 45", len(entries))
	}
	for _, c := range p.Cases {
		if cases[c.ID] {
			sub.Cases = append(sub.Cases, c)
		}
	}
	on, off := Evaluate(sub, b.CapturedAt, false), Evaluate(sub, b.CapturedAt, true)
	for _, d := range entries {
		t.Run(d.Case+"/"+d.Field, func(t *testing.T) {
			if d.Upstream != "met" || d.Curator != "not_met" ||
				!slices.Contains(b.Results[d.Case].Matches, d.Field) ||
				!off[d.Case].Parsed || !slices.Contains(off[d.Case].Matches, d.Field) ||
				!on[d.Case].Parsed || slices.Contains(on[d.Case].Matches, d.Field) ||
				slices.Contains(on[d.Case].Undecided, d.Field) {
				t.Fatalf("expected original match and corrected nonmatch: upstream=%v off=%v on=%v", b.Results[d.Case], off[d.Case], on[d.Case])
			}
		})
	}
}
