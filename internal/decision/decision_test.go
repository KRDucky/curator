package decision

import (
	"testing"

	"github.com/KRDucky/curator/internal/customformat"
)

func TestResultValidate(t *testing.T) {
	good := func() Result {
		return Result{Verdict: Rejected, Reason: "Blocked by AV1", Score: -10000,
			Checks: []Check{{Kind: CheckTitle, Outcome: Passed, Reason: "matches by TVDB ID"}, {Kind: CheckMinScore, Outcome: Failed, Reason: "-10000 is below 0"}},
			Formats: []FormatScore{
				{MatchResult: customformat.MatchResult{Name: "AV1", Outcome: customformat.Met, Reason: "r"}, Score: -10000, Counted: true},
				{MatchResult: customformat.MatchResult{Name: "AV1 too", Outcome: customformat.Met, Reason: "r"}, Score: -5, NotCountedReason: "overlaps AV1"},
			}}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Result){
		"unknown verdict":                        func(r *Result) { r.Verdict = "maybe" },
		"verdict without reason":                 func(r *Result) { r.Reason = "" },
		"no checks":                              func(r *Result) { r.Checks = nil },
		"unknown check":                          func(r *Result) { r.Checks[0].Kind = "x" },
		"check without reason":                   func(r *Result) { r.Checks[0].Reason = "" },
		"check without outcome":                  func(r *Result) { r.Checks[0].Outcome = "" },
		"not counted, without why":               func(r *Result) { r.Formats[1].NotCountedReason = "" },
		"unmatched format counted":               func(r *Result) { r.Formats[0].Outcome = customformat.NotMet },
		"score that isn't their sum":             func(r *Result) { r.Score = -10005 },
		"grabbed despite a failure":              func(r *Result) { r.Verdict = Grabbed },
		"grabbed on an undecided check":          func(r *Result) { r.Verdict, r.Checks[1].Outcome = Grabbed, Undecided },
		"override of an undecided title":         func(r *Result) { r.Verdict, r.Checks[0].Outcome = Override, Undecided },
		"override of nothing":                    func(r *Result) { r.Verdict, r.Checks[1].Outcome = Override, Passed },
		"override of a skipped check":            func(r *Result) { r.Verdict, r.Checks[1].Outcome = Override, Skipped },
		"override of the wrong title":            func(r *Result) { r.Verdict, r.Checks[0].Outcome, r.Checks[1].Outcome = Override, Failed, Passed },
		"override of the wrong title and a rule": func(r *Result) { r.Verdict, r.Checks[0].Outcome = Override, Failed },
	} {
		r := good()
		change(&r)
		if r.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Your own rules can be overridden; what the release is can't.
func TestOverridableChecks(t *testing.T) {
	for _, kind := range CheckKinds {
		r := Result{Verdict: Override, Reason: "grabbed by hand", Checks: []Check{{Kind: kind, Outcome: Failed, Reason: "r"}}}
		want := kind != CheckTitle && kind != CheckEpisodes
		if err := r.Validate(); (err == nil) != want {
			t.Errorf("override of a failed %s check: got %v, want allowed %v", kind, err, want)
		}
	}
}
