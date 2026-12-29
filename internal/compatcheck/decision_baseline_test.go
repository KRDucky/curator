package compatcheck

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/metadata"
)

// Use the genuine four-case smoke report to exercise the comparator, but
// never accept its smoke marker as a full checked-in decision oracle.
func TestDecisionCaptureRejectsSmokeAndIncompleteEvidence(t *testing.T) {
	snapshots, err := Load(fixtureRoot)
	if err != nil {
		t.Fatal(err)
	}
	matrix, err := BuildDecisionMatrix(snapshots)
	if err != nil {
		t.Fatal(err)
	}
	var smoke DecisionCapture
	if err := ReadJSON(filepath.Join(fixtureRoot, "decision-smoke.json"), &smoke); err != nil {
		t.Fatal(err)
	}
	var parse Baseline
	if err := ReadJSON(filepath.Join(fixtureRoot, "upstream-capture.json"), &parse); err != nil {
		t.Fatal(err)
	}
	if hash, err := DecisionPlanDigest(matrix); err != nil || hash != smoke.PlanSHA256 {
		t.Fatalf("smoke must bind to exact matrix: %s, %v", hash, err)
	}
	if err := smoke.Validate(matrix, parse.Apps); err == nil {
		t.Fatal("smoke masqueraded as full capture")
	}

	t.Run("initial-capture-without-readback-is-not-an-oracle", func(t *testing.T) {
		var initial DecisionCapture
		if err := ReadJSON(filepath.Join(fixtureRoot, "decision-capture-initial.json"), &initial); err != nil {
			t.Fatal(err)
		}
		if err := initial.Validate(matrix, parse.Apps); err == nil {
			t.Fatal("initial capture accepted without identity and blocklist evidence")
		}
	})
	t.Run("corrected-live-oracle-and-exact-reviewed-ledger", func(t *testing.T) {
		var corrected DecisionCapture
		if err := ReadJSON(filepath.Join(fixtureRoot, "decision-capture.json"), &corrected); err != nil {
			t.Fatal(err)
		}
		var ledger []Difference
		if err := ReadJSON(filepath.Join(fixtureRoot, "decision-allowlist.json"), &ledger); err != nil {
			t.Fatal(err)
		}
		diffs, err := CompareDecisions(matrix, corrected, parse.Apps)
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckDifferences(diffs, ledger); err != nil {
			t.Fatal(err)
		}
	})
	// In-memory test-only projection: four live records with a four-case
	// plan to test malformed evidence and score/verdict comparison. It is
	// deliberately never saved or presented as a full capture.
	small := matrix
	small.Cases = nil
	for _, c := range matrix.Cases {
		if _, ok := smoke.Results[c.ID]; ok {
			small.Cases = append(small.Cases, c)
		}
	}
	if len(small.Cases) != 4 {
		t.Fatalf("smoke has %d matched cases", len(small.Cases))
	}
	report := smoke
	report.Kind = "decision-capture"
	report.PlanSHA256, err = DecisionPlanDigest(small)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := CompareDecisions(small, report, parse.Apps)
	if err != nil {
		t.Fatal(err)
	}
	if len(actual) != 2 {
		t.Fatalf("got %+v; want two intentional AV1 differences", actual)
	}
	for i, d := range actual {
		if d.Field != "verdict" || d.Upstream != "approved" || d.Curator != "rejected" {
			t.Errorf("unexpected difference %+v", d)
		}
		actual[i].Why = "Test-only review: AV1 retention"
	}
	if err := CheckDifferences(actual, nil); err == nil {
		t.Fatal("unreviewed differences accepted")
	}
	if err := CheckDifferences(actual, actual); err != nil {
		t.Fatal(err)
	}
	id := small.Cases[0].ID
	original := report.Results[id]
	for _, tc := range []struct {
		name   string
		change func(*SearchResult)
	}{
		{"not-served", func(r *SearchResult) { r.Served = false }},
		{"wrong-mode", func(r *SearchResult) { r.Mode = "rss" }},
		{"missing-returned", func(r *SearchResult) { r.Returned = nil }},
		{"no-verdict-payload", func(r *SearchResult) { r.Decision = nil }},
		{"wrong-match-app", func(r *SearchResult) { d := *r.Decision; d.Matches = []string{"trash/radarr/av1"}; r.Decision = &d }},
		{"missing-score", func(r *SearchResult) { d := *r.Decision; d.Score = nil; r.Decision = &d }},
		{"wrong-size", func(r *SearchResult) { d := *r.Decision; size := int64(1); d.Size = &size; r.Decision = &d }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := original
			tc.change(&r)
			report.Results[id] = r
			if err := report.Validate(small, parse.Apps); err == nil {
				t.Fatal("invalid evidence accepted")
			}
			report.Results[id] = original
		})
	}
	t.Run("filter-is-not-a-verdict", func(t *testing.T) {
		r := original
		no := false
		r.Returned, r.Decision = &no, nil
		report.Results[id] = r
		defer func() { report.Results[id] = original }()
		diffs, err := CompareDecisions(small, report, parse.Apps)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diffs {
			if d.Case == id && d.Upstream == "not-returned" {
				found = true
			}
		}
		if !found {
			t.Fatal("filter silently treated as parity")
		}
	})
	delete(report.Results, id)
	if err := report.Validate(small, parse.Apps); err == nil {
		t.Fatal("missing case accepted")
	}
}

func TestDecisionOracleRequiresIdentityAndBlocklistReadback(t *testing.T) {
	c := DecisionCase{ID: "synthetic", App: customformat.Sonarr, Release: "Fixture",
		IndexerIDs: []metadata.ID{{Provider: metadata.TVDB, Value: "123"}}}
	r := SearchResult{Decision: &SearchDecision{TVDB: json.RawMessage("123")}}
	if err := validateOffer(c, r); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"", "null", "456"} {
		r.Decision.TVDB = json.RawMessage(raw)
		if err := validateOffer(c, r); err == nil {
			t.Fatalf("accepted wrong provider ID: %q", raw)
		}
	}
	r.Decision.TVDB = json.RawMessage("123")
	c.BlockedBy = decision.BlockedByFailure
	stamp := time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC)
	r.Blocklist = &BlocklistEvidence{SourceTitle: c.Release, TitleID: 7, Indexer: "Curator Fixture",
		Protocol: "usenet", SeededPublished: stamp, APIVerified: true}
	r.Decision.PublishDate = stamp
	r.Decision.MappedSeriesID = 7
	r.Decision.Protocol = json.RawMessage(`"usenet"`)
	r.Decision.Indexer = "Curator Fixture"
	if err := validateOffer(c, r); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*SearchResult)
	}{
		{"unverified entry", func(r *SearchResult) { r.Blocklist.APIVerified = false }},
		{"different publication", func(r *SearchResult) { r.Decision.PublishDate = stamp.Add(time.Second) }},
		{"different mapped title", func(r *SearchResult) { r.Decision.MappedSeriesID = 8 }},
		{"different indexer", func(r *SearchResult) { r.Decision.Indexer = "other" }},
		{"different protocol", func(r *SearchResult) { r.Decision.Protocol = json.RawMessage(`"torrent"`) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, d := *r.Blocklist, *r.Decision
			bad := SearchResult{Blocklist: &b, Decision: &d}
			tc.change(&bad)
			if err := validateOffer(c, bad); err == nil {
				t.Fatal("accepted inconsistent blocklist evidence")
			}
		})
	}
}
