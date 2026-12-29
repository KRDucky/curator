package compatcheck

import (
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
)

func TestPinnedDecisionMatrix(t *testing.T) {
	snapshots, err := Load(fixtureRoot)
	if err != nil {
		t.Fatal(err)
	}
	m, err := BuildDecisionMatrix(snapshots)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	modeCounts := map[string]int{}
	seen := map[string]bool{}
	for _, c := range m.Cases {
		t.Run(c.ID, func(t *testing.T) {
			if seen[c.ID] {
				t.Fatal("duplicate case")
			}
			seen[c.ID] = true
			if c.Scope == "" || !slices.Contains([]string{"interactive", "rss", "curator-only"}, c.Mode) {
				t.Fatal("missing capture scope")
			}
			counts[decisionKey(c.App, c.Guide, "")]++
			modeCounts[c.Mode]++
			d, err := m.Evaluate(c)
			if err != nil {
				t.Fatal(err)
			}
			if d.Verdict != c.Want {
				t.Errorf("verdict %s (%s), want %s", d.Verdict, d.Reason, c.Want)
			}
			i := slices.IndexFunc(d.Checks, func(k decision.Check) bool { return k.Kind == c.Check })
			if i < 0 || d.Checks[i].Outcome != c.Outcome {
				t.Errorf("check %s want %s: %+v", c.Check, c.Outcome, d.Checks)
			}
			// Verdict alone could pass if the actual format failed to match.
			// Assert both acquisition and retention scores on the AV1 cases.
			type scores struct{ release, acquisition, retained int }
			want := map[string]scores{
				"library-av1-ignores-codec-penalty":   {0, -10000, 0},
				"library-av1-ignores-h264-only-bonus": {100, 0, 100},
				"library-av1-ignores-hevc-only-bonus": {100, 0, 100},
				"library-av1-keeps-non-codec-penalty": {0, -10500, -500},
				"non-av1-codec-penalty-still-counts":  {0, -500, -500},
				"probed-av1-with-stale-hevc-name":     {0, 0, 0},
				"probed-hevc-with-stale-av1-name":     {0, -500, -500},
			}
			parts := strings.Split(c.ID, "/")
			if expected, ok := want[parts[len(parts)-1]]; ok {
				if len(d.Files) != 1 {
					t.Fatalf("missing file trace: %+v", d.Files)
				}
				got := scores{d.Score, d.Files[0].AcquisitionScore, d.Files[0].Score}
				if got != expected {
					t.Errorf("score evidence %+v, want %+v", got, expected)
				}
			}
			if strings.HasSuffix(c.ID, "/incoming-av1-below-minimum-score") && d.Score != -10000 {
				t.Errorf("actual guide AV1 score: %d, want -10000", d.Score)
			}
			if strings.HasSuffix(c.ID, "/scene-flag-penalty") && d.Score != -500 {
				t.Errorf("scene flag score: %d, want -500", d.Score)
			}
		})
	}
	for _, app := range []customformat.App{customformat.Sonarr, customformat.Radarr} {
		for _, origin := range []customformat.Origin{customformat.TRaSH, customformat.Dictionarry} {
			n := 28
			if app == customformat.Sonarr {
				n++
			}
			if got := counts[decisionKey(app, origin, "")]; got != n {
				t.Errorf("%s/%s: got %d cases, want %d", app, origin, got, n)
			}
			for _, key := range []string{"av1", "hevc"} {
				f := m.Formats[decisionKey(app, origin, key)].Format
				if f.Origin != origin || f.GuideID == "" {
					t.Errorf("%s/%s %s is not actual guide material", app, origin, key)
				}
			}
		}
	}
	t.Logf("%d cases: %v", len(m.Cases), modeCounts)
}
