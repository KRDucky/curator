// Package decision holds the verdict on a release and the checks behind it
// (DESIGN.md "Decision engine").
//
// Engine.Decide is the whole judgement. It is pure: everything it goes by is
// in its Rules and Input, time included, and the same input gives the same
// Decision. Service gathers that input from the database, for a real decision
// and for the release tester alike, and Store keeps the traces.
package decision

import (
	"errors"
	"fmt"
	"slices"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/profile"
)

// Verdict is what Curator does with a release.
type Verdict string

const (
	Grabbed   Verdict = "grabbed"
	NotNeeded Verdict = "not_needed" // fine, but not better than the file there
	Waiting   Verdict = "waiting"    // wanted once the delay is over
	Rejected  Verdict = "rejected"
	Override  Verdict = "override" // grabbed by the user despite a failed check; see CheckKind.Overridable
)

// Verdicts lists every verdict.
var Verdicts = []Verdict{Grabbed, NotNeeded, Waiting, Rejected, Override}

// CheckKind is what a check looks at.
type CheckKind string

const (
	CheckTitle     CheckKind = "title"
	CheckEpisodes  CheckKind = "episodes"
	CheckQuality   CheckKind = "quality"
	CheckLanguage  CheckKind = "language"
	CheckSize      CheckKind = "size"
	CheckMinScore  CheckKind = "min_score"
	CheckUpgrade   CheckKind = "upgrade"
	CheckCutoff    CheckKind = "cutoff"
	CheckDelay     CheckKind = "delay"
	CheckNeverGrab CheckKind = "never_grab"
)

// CheckKinds lists every check, in the order they are shown.
var CheckKinds = []CheckKind{CheckTitle, CheckEpisodes, CheckQuality, CheckLanguage, CheckSize,
	CheckMinScore, CheckUpgrade, CheckCutoff, CheckDelay, CheckNeverGrab}

// Overridable reports whether the user may grab a release that failed this
// check. The user's own rules can be overridden. That the release is the
// right title and episodes can't: the download would be filed under
// something it isn't. A wrong match is corrected first instead.
func (k CheckKind) Overridable() bool {
	return slices.Contains(CheckKinds, k) && k != CheckTitle && k != CheckEpisodes
}

// CheckOutcome is the result of one check.
type CheckOutcome string

const (
	Passed CheckOutcome = "passed"
	Failed CheckOutcome = "failed"
	// Skipped means the check didn't apply or couldn't run, as when the
	// release tester has no title to compare with.
	Skipped CheckOutcome = "skipped"
	// Undecided means Curator lacks a fact that would settle the check. A
	// release isn't grabbed on one; like a failure, the user may override it.
	Undecided CheckOutcome = "undecided"
)

// blocks reports whether the outcome keeps a release from being grabbed.
func (o CheckOutcome) blocks() bool { return o == Failed || o == Undecided }

// verb continues "the size check …" for an outcome that blocks.
func (o CheckOutcome) verb() string {
	if o == Undecided {
		return "is undecided"
	}
	return "failed"
}

// Check is one step of a decision.
type Check struct {
	Kind    CheckKind    `json:"kind"`
	Outcome CheckOutcome `json:"outcome"`
	Reason  string       `json:"reason"` // always set, also when it passed
}

// FormatScore is a format's result and its part in the total, as the profile
// worked it out.
type FormatScore = profile.FormatScore

// Result is a decision on one release.
type Result struct {
	Verdict Verdict       `json:"verdict"`
	Reason  string        `json:"reason"` // always set
	Checks  []Check       `json:"checks"`
	Formats []FormatScore `json:"formats"`
	Score   int           `json:"score"` // total of the counted formats
}

// Validate checks that the result explains itself and agrees with itself.
func (r Result) Validate() error {
	if !slices.Contains(Verdicts, r.Verdict) {
		return fmt.Errorf("unknown verdict %q", r.Verdict)
	}
	if r.Reason == "" {
		return errors.New("a verdict needs a reason")
	}
	if len(r.Checks) == 0 {
		return errors.New("a verdict needs the checks behind it")
	}
	failed := false
	for _, c := range r.Checks {
		switch {
		case !slices.Contains(CheckKinds, c.Kind):
			return fmt.Errorf("unknown check %q", c.Kind)
		case !slices.Contains([]CheckOutcome{Passed, Failed, Skipped, Undecided}, c.Outcome):
			return fmt.Errorf("the %s check has no outcome", c.Kind)
		case c.Reason == "":
			return fmt.Errorf("the %s check has no reason", c.Kind)
		case c.Outcome.blocks() && r.Verdict == Grabbed:
			return fmt.Errorf("grabbed although the %s check %s; that is an override", c.Kind, c.Outcome.verb())
		case c.Outcome.blocks() && r.Verdict == Override && !c.Kind.Overridable():
			return fmt.Errorf("the %s check %s, which can't be overridden", c.Kind, c.Outcome.verb())
		case c.Outcome.blocks():
			failed = true
		}
	}
	if r.Verdict == Override && !failed {
		return errors.New("an override needs a failed check")
	}
	total := 0
	for _, f := range r.Formats {
		if err := f.MatchResult.Validate(); err != nil {
			return fmt.Errorf("format %q: %w", f.Name, err)
		}
		switch {
		case f.Counted && f.Outcome != customformat.Met:
			return fmt.Errorf("format %q is counted but didn't match", f.Name)
		case !f.Counted && f.Outcome == customformat.Met && f.NotCountedReason == "":
			return fmt.Errorf("format %q matched but wasn't counted, without a reason", f.Name)
		case f.Counted:
			total += f.Score
		}
	}
	if total != r.Score {
		return fmt.Errorf("the score is %d but the counted formats add up to %d", r.Score, total)
	}
	return nil
}
