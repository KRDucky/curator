// Package recommend turns plain answers into a quality profile (DESIGN.md
// "Profile wizard"). Nothing here reads or writes the database.
package recommend

import (
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

// Question is one thing the wizard asks. Questions are data, so the screens
// need no knowledge of what they mean.
type Question struct {
	ID   string `json:"id"` // stable: stored answers refer to it
	Text string `json:"text"`
	Help string `json:"help,omitempty"`
	// Libraries it is asked for; nil: all four.
	Libraries []metadata.Library `json:"libraries,omitempty"`
	Choices   []Choice           `json:"choices"`
	Multiple  bool               `json:"multiple,omitempty"` // more than one choice allowed
}

// Choice is one possible answer.
type Choice struct {
	ID            string                `json:"id"` // stable, unique in its question
	Text          string                `json:"text"`
	Help          string                `json:"help,omitempty"`
	UnavailableIn []customformat.Origin `json:"unavailable_in,omitempty"`
}

// Preferences are the answers for one library.
type Preferences struct {
	Library metadata.Library `json:"library"`
	// Guide to start from; "" for the default guide.
	Guide customformat.Origin `json:"guide,omitempty"`
	// Answers maps question IDs to choice IDs. A question that is missing
	// wasn't answered, and the guide's own choice stands.
	Answers map[string][]string `json:"answers"`
}

// Validate checks the answers against the questions. Whether they contradict
// each other is for the recommendation to report.
func (p Preferences) Validate(questions []Question) error {
	if !slices.Contains(metadata.Libraries, p.Library) {
		return fmt.Errorf("unknown library %q", p.Library)
	}
	if p.Guide != "" && !p.Guide.IsGuide() {
		return fmt.Errorf("%q isn't a guide", p.Guide)
	}
	for id, choices := range p.Answers {
		i := slices.IndexFunc(questions, func(q Question) bool { return q.ID == id })
		if i < 0 {
			return fmt.Errorf("there is no question %q", id)
		}
		q := questions[i]
		if len(q.Libraries) > 0 && !slices.Contains(q.Libraries, p.Library) {
			return fmt.Errorf("question %q isn't asked for this library", id)
		}
		if len(choices) > 1 && !q.Multiple {
			return fmt.Errorf("question %q takes one answer", id)
		}
		for n, c := range choices {
			if !slices.ContainsFunc(q.Choices, func(x Choice) bool { return x.ID == c }) {
				return fmt.Errorf("question %q has no choice %q", id, c)
			}
			if slices.Index(choices, c) != n {
				return fmt.Errorf("question %q has the choice %q twice", id, c)
			}
		}
	}
	return nil
}

// Recommendation is the profile the answers lead to, as a preview. Saving it
// goes through the profile package.
type Recommendation struct {
	// Guide is the one it started from.
	Guide   customformat.Origin `json:"guide"`
	Profile profile.Profile     `json:"profile"`
	// Formats contains the complete scored set, with the stored definitions and edits.
	Formats []customformat.Format `json:"formats"`
	// Sizes is the selected accepted quality-size set used by the decision engine.
	Sizes guide.QualitySizes `json:"sizes"`
	// Reasons explain every setting and score that an answer decided.
	Reasons []Reason `json:"reasons"`
	// Conflicts are answers that contradict each other. With any, Profile
	// isn't usable: the user has to settle them, Curator doesn't guess.
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// Changes is the difference from the current profile, if there is one.
	Changes []Change `json:"changes,omitempty"`
}

// Subject is what a reason or change is about: one format, or one of the
// profile's settings by its JSON name ("min_score").
type Subject struct {
	FormatID *uuid.UUID `json:"format_id,omitempty"`
	Setting  string     `json:"setting,omitempty"`
}

// Reason says where one part of the profile comes from.
type Reason struct {
	Subject
	// Guide the value comes from; User when it follows from the answer alone.
	Guide    customformat.Origin `json:"guide"`
	Question string              `json:"question,omitempty"` // "" when no answer was involved
	Text     string              `json:"text"`
}

// Conflict is a set of answers that can't all be met.
type Conflict struct {
	Questions []string `json:"questions"`
	Text      string   `json:"text"`
}

// Change is one difference from the current profile, as text to show. An
// empty From means added, an empty To removed.
type Change struct {
	Subject
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}
