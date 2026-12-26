// Package guide keeps what Curator reads from TRaSH-Guides and Dictionarry:
// the last good copy of each guide, and the changes waiting for the user
// (DESIGN.md "Custom formats").
//
// The importers (customformat/trash and customformat/dictionarry) are pure
// readers that produce a Snapshot. Syncing belongs to milestone 5, task 3.
package guide

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

// Snapshot is everything Curator uses from one revision of a guide (the
// build plan's GuideSnapshot). Every item belongs to one App: an importer
// turns a Dictionarry item that serves both into one for each, with only
// that app's conditions and scores.
//
// Items refer to each other by guide ID within the same App.
type Snapshot struct {
	Guide        customformat.Origin `json:"guide"`
	Revision     string              `json:"revision"` // the guide's Git commit
	Formats      []Format            `json:"formats"`
	ScoreSets    []ScoreSet          `json:"score_sets"`
	Profiles     []Profile           `json:"profiles"`
	Groups       []Group             `json:"groups"`
	Conflicts    []Conflict          `json:"conflicts"`
	QualitySizes []QualitySizes      `json:"quality_sizes"`
	// Problems are the parts that couldn't be used, each with its reason.
	Problems []Problem `json:"problems"`
}

// Format is a guide's custom format.
type Format struct {
	App         customformat.App        `json:"app"`
	GuideID     string                  `json:"guide_id"` // see customformat.Format.GuideID
	Definition  customformat.Definition `json:"definition"`
	Description string                  `json:"description,omitempty"`
	Tags        []string                `json:"tags,omitempty"`
	// RenamedFrom are guide IDs it had in earlier revisions. Dictionarry's
	// ID is the name, so without this a rename would look like a removal and
	// lose the user's edits and scores.
	RenamedFrom []string `json:"renamed_from,omitempty"`
}

// ScoreSet is a named set of scores ("default", "german"), by format guide ID.
type ScoreSet struct {
	App    customformat.App `json:"app"`
	Name   string           `json:"name"`
	Scores map[string]int   `json:"scores"`
}

// Profile is a guide's quality profile.
type Profile struct {
	App         customformat.App `json:"app"`
	GuideID     string           `json:"guide_id"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	URL         string           `json:"url,omitempty"`
	Category    string           `json:"category,omitempty"` // "Anime", "German"
	Tags        []string         `json:"tags,omitempty"`
	Settings    profile.Settings `json:"settings"`
	// Scores has every format the profile uses, by guide ID, with the final
	// score: the importer has already looked it up in ScoreSet, falling back
	// to the guide's default set.
	Scores       map[string]int `json:"scores"`
	ScoreSet     string         `json:"score_set,omitempty"`     // ScoreSet.Name; "" if the guide has none
	QualitySizes string         `json:"quality_sizes,omitempty"` // QualitySizes.GuideID, if it names one
	RenamedFrom  []string       `json:"renamed_from,omitempty"`  // as for Format
}

// Group is a set of formats a guide offers together, on top of a profile's
// own.
type Group struct {
	App         customformat.App `json:"app"`
	GuideID     string           `json:"guide_id"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Default     bool             `json:"default,omitempty"` // on unless the user turns it off
	Formats     []GroupFormat    `json:"formats"`
	Profiles    []string         `json:"profiles"` // guide IDs of the profiles it is for
}

// GroupFormat is one format of a group.
type GroupFormat struct {
	GuideID  string `json:"guide_id"`
	Required bool   `json:"required,omitempty"` // can't be left out if the group is used
	Default  bool   `json:"default,omitempty"`  // on unless the user turns it off
}

// Conflict lists formats the guide says not to use together.
type Conflict struct {
	App     customformat.App `json:"app"`
	Formats []string         `json:"formats"` // guide IDs, two or more
	Reason  string           `json:"reason,omitempty"`
}

// QualitySizes is a named set of size limits per quality.
type QualitySizes struct {
	App     customformat.App `json:"app"`
	GuideID string           `json:"guide_id"`
	Name    string           `json:"name"`
	Sizes   []QualitySize    `json:"sizes"`
}

// QualitySize limits one quality, in megabytes per minute of running time.
type QualitySize struct {
	Quality   string  `json:"quality"` // quality.Quality Key
	Min       float64 `json:"min"`
	Preferred float64 `json:"preferred"`
	Max       float64 `json:"max"` // 0: no limit
}

// Problem is something in the guide that Curator left out.
type Problem struct {
	App    customformat.App `json:"app,omitempty"` // "" when it concerns both
	Item   string           `json:"item"`
	Reason string           `json:"reason"`
}

type key struct {
	app customformat.App
	id  string
}

// Validate checks every item and that they only refer to items that exist.
// A snapshot that fails must not replace the last good copy.
func (s Snapshot) Validate() error {
	if !s.Guide.IsGuide() {
		return fmt.Errorf("%q isn't a guide", s.Guide)
	}
	if s.Revision == "" {
		return errors.New("the snapshot has no revision")
	}
	formats, profiles, sets, groups, sizes := map[key]bool{}, map[key]bool{}, map[key]bool{}, map[key]bool{}, map[key]bool{}
	add := func(seen map[key]bool, what string, app customformat.App, id string) error {
		switch {
		case !app.Valid():
			return fmt.Errorf("%s %q: unknown app %q", what, id, app)
		case id == "":
			return fmt.Errorf("a %s has no guide ID", what)
		case seen[key{app, id}]:
			return fmt.Errorf("%s %q is in the %s guide twice", what, id, app.Name())
		}
		seen[key{app, id}] = true
		return nil
	}

	for _, f := range s.Formats {
		if err := add(formats, "format", f.App, f.GuideID); err != nil {
			return err
		}
		if err := f.Definition.Validate(); err != nil {
			return err
		}
	}
	for _, p := range s.Profiles {
		if err := add(profiles, "profile", p.App, p.GuideID); err != nil {
			return err
		}
	}
	renamed := func(seen map[key]bool, what string, app customformat.App, id string, from []string) error {
		for _, old := range from {
			if seen[key{app, old}] {
				return fmt.Errorf("%s %q can't be renamed from %q, which still exists", what, id, old)
			}
		}
		return nil
	}
	for _, f := range s.Formats {
		if err := renamed(formats, "format", f.App, f.GuideID, f.RenamedFrom); err != nil {
			return err
		}
	}
	scores := func(what string, app customformat.App, m map[string]int) error {
		for id := range m {
			if !formats[key{app, id}] {
				return fmt.Errorf("%s scores format %q, which the %s guide doesn't have", what, id, app.Name())
			}
		}
		return nil
	}
	for _, set := range s.ScoreSets {
		if err := add(sets, "score set", set.App, set.Name); err != nil {
			return err
		}
		if err := scores("score set "+set.Name, set.App, set.Scores); err != nil {
			return err
		}
	}
	for _, q := range s.QualitySizes {
		if err := add(sizes, "quality size set", q.App, q.GuideID); err != nil {
			return err
		}
		for _, z := range q.Sizes {
			if _, ok := quality.ByKey(z.Quality); !ok {
				return fmt.Errorf("quality size set %q: unknown quality %q", q.GuideID, z.Quality)
			}
			if z.Min < 0 || z.Preferred < 0 || z.Max < 0 || (z.Max > 0 && z.Max < z.Min) {
				return fmt.Errorf("quality size set %q, %s: a limit is below zero or the maximum is below the minimum", q.GuideID, z.Quality)
			}
		}
	}
	for _, p := range s.Profiles {
		if err := renamed(profiles, "profile", p.App, p.GuideID, p.RenamedFrom); err != nil {
			return err
		}
		if p.Name == "" {
			return fmt.Errorf("profile %q has no name", p.GuideID)
		}
		if err := p.Settings.Validate(); err != nil {
			return fmt.Errorf("profile %q: %w", p.Name, err)
		}
		if err := scores("profile "+p.Name, p.App, p.Scores); err != nil {
			return err
		}
		if p.ScoreSet != "" && !sets[key{p.App, p.ScoreSet}] {
			return fmt.Errorf("profile %q uses the missing score set %q", p.Name, p.ScoreSet)
		}
		if p.QualitySizes != "" && !sizes[key{p.App, p.QualitySizes}] {
			return fmt.Errorf("profile %q uses the missing quality size set %q", p.Name, p.QualitySizes)
		}
	}
	for _, g := range s.Groups {
		if err := add(groups, "group", g.App, g.GuideID); err != nil {
			return err
		}
		for _, f := range g.Formats {
			if !formats[key{g.App, f.GuideID}] {
				return fmt.Errorf("group %q has the missing format %q", g.Name, f.GuideID)
			}
		}
		for _, id := range g.Profiles {
			if !profiles[key{g.App, id}] {
				return fmt.Errorf("group %q is for the missing profile %q", g.Name, id)
			}
		}
	}
	for _, c := range s.Conflicts {
		if len(c.Formats) < 2 {
			return errors.New("a conflict needs at least two formats")
		}
		for _, id := range c.Formats {
			if !formats[key{c.App, id}] {
				return fmt.Errorf("a conflict names the missing format %q", id)
			}
		}
	}
	for _, p := range s.Problems {
		if p.Item == "" || p.Reason == "" {
			return errors.New("a problem needs an item and a reason")
		}
	}
	return nil
}

// Source is what Curator last read from a guide (table guide_sources).
type Source struct {
	bun.BaseModel `bun:"table:guide_sources"`

	Guide customformat.Origin `bun:"guide,pk"`
	// Revision and Snapshot are the last good copy: "" and nil before the
	// first, and both unchanged when a check fails.
	Revision   string     `bun:"revision"`
	Snapshot   *Snapshot  `bun:"snapshot,type:jsonb"`
	FetchedAt  *time.Time `bun:"fetched_at"`
	CheckedAt  *time.Time `bun:"checked_at"`
	CheckError string     `bun:"check_error"` // why the last check failed, or ""
}

// ChangeItem is the kind of thing a change is about.
type ChangeItem string

const (
	ItemFormat  ChangeItem = "format"
	ItemProfile ChangeItem = "profile"
)

// ChangeState is what became of a change.
type ChangeState string

const (
	ChangePending    ChangeState = "pending"
	ChangeApplied    ChangeState = "applied"
	ChangeSkipped    ChangeState = "skipped"
	ChangeUndone     ChangeState = "undone"     // applied, then taken back
	ChangeSuperseded ChangeState = "superseded" // a newer revision came first
)

// Change is one difference between a guide and what Curator uses (table
// guide_changes). There is at most one pending change per item.
type Change struct {
	bun.BaseModel `bun:"table:guide_changes"`

	ID       uuid.UUID           `bun:"id,pk,type:uuid"`
	Guide    customformat.Origin `bun:"guide"`
	App      customformat.App    `bun:"app"`
	Item     ChangeItem          `bun:"item"`
	GuideID  string              `bun:"guide_id"`
	Revision string              `bun:"revision"` // the one that brought it
	// Before and After are a Format or Profile, as Item says. No Before: new
	// in the guide. No After: gone from it.
	Before    json.RawMessage `bun:"before,type:jsonb,nullzero"`
	After     json.RawMessage `bun:"after,type:jsonb,nullzero"`
	State     ChangeState     `bun:"state"`
	Reason    string          `bun:"reason"` // set once decided
	CreatedAt time.Time       `bun:"created_at,nullzero,default:current_timestamp"`
	DecidedAt *time.Time      `bun:"decided_at"`
}
