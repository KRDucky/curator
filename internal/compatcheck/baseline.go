package compatcheck

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
)

type AppRun struct {
	Version     string   `json:"version"`
	ImageID     string   `json:"image_id"`
	RepoDigests []string `json:"repo_digests"`
}
type Baseline struct {
	PlanDigest string                      `json:"plan_digest"`
	CapturedAt time.Time                   `json:"captured_at"`
	Apps       map[customformat.App]AppRun `json:"apps"`
	Results    map[string]Result           `json:"results"`
}
type Difference struct {
	Case     string `json:"case"`
	Field    string `json:"field"`
	Upstream string `json:"upstream"`
	Curator  string `json:"curator"`
	Why      string `json:"why,omitempty"`
}

func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func validSHA256(s string) bool {
	d, ok := strings.CutPrefix(s, "sha256:")
	_, err := hex.DecodeString(d)
	return ok && len(d) == 64 && err == nil
}

func (b Baseline) Validate(p Plan) error {
	d, err := PlanDigest(p)
	if err != nil {
		return err
	}
	if b.PlanDigest != d || b.CapturedAt.IsZero() {
		return fmt.Errorf("oracle plan digest or capture date is missing/stale")
	}
	if len(b.Apps) != 2 {
		return fmt.Errorf("oracle must include both apps")
	}
	for _, app := range customformat.Apps {
		m := b.Apps[app]
		if m.Version == "" || !validSHA256(m.ImageID) || len(m.RepoDigests) == 0 {
			return fmt.Errorf("missing version or immutable image provenance for %s", app)
		}
		for _, ref := range m.RepoDigests {
			name, sha, ok := strings.Cut(ref, "@")
			if !ok || name == "" || !validSHA256(sha) {
				return fmt.Errorf("invalid immutable image reference for %s", app)
			}
		}
	}
	formats := map[string]customformat.App{}
	for _, f := range p.Formats {
		formats[f.ID] = f.App
	}
	if len(b.Results) != len(p.Cases) {
		return fmt.Errorf("oracle case count: got %d want %d", len(b.Results), len(p.Cases))
	}
	for _, c := range p.Cases {
		r, ok := b.Results[c.ID]
		if !ok || r.Matches == nil || len(r.Undecided) != 0 || !r.Parsed && len(r.Matches) != 0 {
			return fmt.Errorf("invalid/missing upstream result: %s", c.ID)
		}
		if !slices.IsSorted(r.Matches) {
			return fmt.Errorf("unsorted upstream matches: %s", c.ID)
		}
		seen := map[string]bool{}
		for _, id := range r.Matches {
			if formats[id] != c.App || seen[id] {
				return fmt.Errorf("unknown, wrong-app or duplicate match %s for %s", id, c.ID)
			}
			seen[id] = true
		}
	}
	return nil
}

func Differences(p Plan, b Baseline, actual map[string]Result) ([]Difference, error) {
	if err := b.Validate(p); err != nil {
		return nil, err
	}
	if len(actual) != len(p.Cases) {
		return nil, fmt.Errorf("incomplete Curator evaluation")
	}
	var diffs []Difference
	for _, c := range p.Cases {
		u := b.Results[c.ID]
		g, ok := actual[c.ID]
		if !ok {
			return nil, fmt.Errorf("missing Curator result %s", c.ID)
		}
		if u.Parsed != g.Parsed {
			diffs = append(diffs, Difference{Case: c.ID, Field: "parsed", Upstream: fmt.Sprint(u.Parsed), Curator: fmt.Sprint(g.Parsed)})
		}
		// If one side refused the name, no format result comparison is
		// meaningful. The parse difference is itself a failure.
		if !u.Parsed || !g.Parsed {
			continue
		}
		for _, f := range p.Formats {
			if f.App != c.App {
				continue
			}
			want := string(customformat.NotMet)
			if _, ok := slices.BinarySearch(u.Matches, f.ID); ok {
				want = string(customformat.Met)
			}
			got := string(customformat.NotMet)
			if _, ok := slices.BinarySearch(g.Matches, f.ID); ok {
				got = string(customformat.Met)
			}
			if _, ok := slices.BinarySearch(g.Undecided, f.ID); ok {
				got = string(customformat.Undecided)
			}
			if want != got {
				diffs = append(diffs, Difference{Case: c.ID, Field: f.ID, Upstream: want, Curator: got})
			}
		}
	}
	return diffs, nil
}

// CheckDifferences accepts only enumerated exact results, not wildcard names,
// counts or broad categories. Stale exemptions are also failures.
func CheckDifferences(actual, allow []Difference) error {
	key := func(d Difference) string { return d.Case + "\x00" + d.Field }
	expected := map[string]Difference{}
	for _, d := range allow {
		k := key(d)
		if _, ok := expected[k]; ok || strings.TrimSpace(d.Why) == "" || d.Upstream == d.Curator || strings.TrimSpace(d.Case) == "" || strings.TrimSpace(d.Field) == "" {
			return fmt.Errorf("invalid/duplicate exemption for %s / %s", d.Case, d.Field)
		}
		expected[k] = d
	}
	var missing, stale int
	var first string
	for _, d := range actual {
		k := key(d)
		old, ok := expected[k]
		if !ok || old.Upstream != d.Upstream || old.Curator != d.Curator {
			missing++
			if first == "" {
				first = fmt.Sprintf("%s / %s: upstream %s, Curator %s", d.Case, d.Field, d.Upstream, d.Curator)
			}
		} else {
			delete(expected, k)
		}
	}
	stale = len(expected)
	if missing != 0 || stale != 0 {
		return fmt.Errorf("%d unapproved differences, %d stale exemptions; first new difference: %s", missing, stale, first)
	}
	return nil
}
