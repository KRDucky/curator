package customformat

import (
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/language"
)

// Release is what formats are matched against: a release an indexer offers,
// a pasted name, or a file already in the library.
type Release struct {
	// Parsed is the name as the parser read it, with its library kind,
	// quality, group and edition.
	Parsed parser.Release
	// Size is in bytes; 0 is unknown.
	Size  int64
	Flags []Flag
	// Languages are the ones the release is taken to have. They start as the
	// parsed ones; an indexer or the file itself may know better.
	Languages []language.Language
	Type      parser.ReleaseType
	// OriginalLanguage and TitleYear come from the matched title's metadata:
	// what "original" means, and the year when the name has none. Zero when
	// no title is known.
	OriginalLanguage language.Language
	TitleYear        int
}

// App is the app whose formats apply to the release.
func (r Release) App() App {
	if r.Parsed.Kind.IsMovie() {
		return Radarr
	}
	return Sonarr
}

// Outcome is the result of a condition or a whole format.
type Outcome string

const (
	Met    Outcome = "met"
	NotMet Outcome = "not_met"
	// Undecided means Curator couldn't tell: the pattern timed out or the
	// condition is unsupported. Callers must not treat it as NotMet, or a
	// rule that blocks releases would let them through.
	Undecided Outcome = "undecided"
)

func (o Outcome) valid() bool { return o == Met || o == NotMet || o == Undecided }

// ConditionResult is how one condition turned out, after Negate.
type ConditionResult struct {
	Name     string        `json:"name"`
	Type     ConditionType `json:"type"`
	Negate   bool          `json:"negate,omitempty"`
	Required bool          `json:"required,omitempty"`
	Outcome  Outcome       `json:"outcome"`
	Reason   string        `json:"reason"` // always set
}

// MatchResult is how one format turned out for one release. It is stored in
// decision traces, so it stands alone if the format is later changed.
type MatchResult struct {
	FormatID uuid.UUID `json:"format_id"`
	Name     string    `json:"name"`
	Outcome  Outcome   `json:"outcome"`
	Reason   string    `json:"reason"` // always set
	// Conditions has one result per condition, in the format's order.
	Conditions []ConditionResult `json:"conditions"`
}

// Validate checks that every outcome is set and has its reason.
func (m MatchResult) Validate() error {
	if !m.Outcome.valid() || m.Reason == "" {
		return errors.New("a format result needs an outcome and a reason")
	}
	for i, c := range m.Conditions {
		if !c.Outcome.valid() || c.Reason == "" {
			return fmt.Errorf("condition %d (%s) needs an outcome and a reason", i+1, c.Name)
		}
	}
	return nil
}
