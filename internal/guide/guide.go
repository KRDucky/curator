// Package guide keeps what Curator reads from TRaSH-Guides and Dictionarry:
// the last good copy of each guide, and the changes waiting for the user
// (DESIGN.md "Custom formats").
//
// The importers (customformat/trash and customformat/dictionarry) are pure
// readers that produce a Snapshot. Syncing belongs to milestone 5, task 3.
package guide

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	Guide    customformat.Origin `json:"guide"`
	Revision string              `json:"revision"` // the guide's Git commit
	// ReaderVersion invalidates cached snapshots when the reader changes.
	ReaderVersion int            `json:"reader_version,omitempty"`
	Formats       []Format       `json:"formats"`
	ScoreSets     []ScoreSet     `json:"score_sets"`
	Profiles      []Profile      `json:"profiles"`
	Groups        []Group        `json:"groups"`
	Conflicts     []Conflict     `json:"conflicts"`
	QualitySizes  []QualitySizes `json:"quality_sizes"`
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
	// lose the user's edits and scores. Only names the importer can prove
	// from the guide's own history belong here, never look-alikes, and no
	// two items of an app may claim the same one.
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

// ID identifies the conflict, as guides give it no ID: the same formats in
// any order have the same one. It is a hash, as the names can be long.
func (c Conflict) ID() string {
	b, _ := json.Marshal(slices.Sorted(slices.Values(c.Formats))) // strings always encode
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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
	Preferred float64 `json:"preferred"` // within Min and Max
	Max       float64 `json:"max"`       // 0: no limit
}

// Problem is something in the guide that Curator left out.
type Problem struct {
	App    customformat.App `json:"app,omitempty"` // "" when it concerns both
	Item   string           `json:"item"`
	Reason string           `json:"reason"`
	// Kind and ItemID identify a scoped omission. Unreadable items keep
	// their last accepted copy; NotApplicable marks an intentional absence.
	// Both identity fields are set together, within App.
	Kind   ItemKind `json:"kind,omitempty"`
	ItemID string   `json:"item_id,omitempty"`
	// RenamedFrom preserves proven format/profile lineage even when the
	// new contents cannot be parsed. It has the same rules as Format.RenamedFrom.
	RenamedFrom []string `json:"renamed_from,omitempty"`
	// NotApplicable is true only for a Dictionarry format with no conditions
	// for this app. Its last accepted copy may be offered for removal.
	NotApplicable bool `json:"not_applicable,omitempty"`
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
	problems := map[itemKey]bool{}
	for _, p := range s.Problems {
		if p.Item == "" || p.Reason == "" {
			return errors.New("a problem needs an item and a reason")
		}
		if p.NotApplicable && (s.Guide != customformat.Dictionarry || p.Kind != ItemFormat || !p.App.Valid() || p.ItemID == "") {
			return fmt.Errorf("invalid not-applicable problem for %q", p.Item)
		}
		if p.Kind == "" && p.ItemID == "" {
			if len(p.RenamedFrom) > 0 {
				return fmt.Errorf("unscoped problem %q cannot claim earlier names", p.Item)
			}
			continue
		}
		if !p.App.Valid() || p.ItemID == "" || !p.Kind.valid() {
			return fmt.Errorf("invalid problem identity for %q", p.Item)
		}
		if len(p.RenamedFrom) > 0 && p.Kind != ItemFormat && p.Kind != ItemProfile {
			return fmt.Errorf("%s problem %q cannot claim earlier names", p.Kind, p.ItemID)
		}
		k := itemKey{p.App, p.Kind, p.ItemID}
		if problems[k] {
			return fmt.Errorf("duplicate problem for %s %q", p.Kind, p.ItemID)
		}
		problems[k] = true
	}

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
		if err := f.Definition.Validate(f.App); err != nil {
			return err
		}
	}
	for _, p := range s.Profiles {
		if err := add(profiles, "profile", p.App, p.GuideID); err != nil {
			return err
		}
	}
	formatNames, profileNames := map[key]string{}, map[key]string{}
	renamed := func(seen map[key]bool, claimed map[key]string, what string, kind ItemKind, app customformat.App, id string, from []string) error {
		for _, old := range from {
			k := key{app, old}
			by, dup := claimed[k]
			switch {
			case old == "":
				return fmt.Errorf("%s %q has an empty old name", what, id)
			case seen[k] || problems[itemKey{app, kind, old}]:
				return fmt.Errorf("%s %q can't be renamed from %q, which still exists", what, id, old)
			case dup && by == id:
				return fmt.Errorf("%s %q lists the old name %q twice", what, id, old)
			case dup:
				return fmt.Errorf("%ss %q and %q both claim the old name %q", what, by, id, old)
			}
			claimed[k] = id
		}
		return nil
	}
	for _, f := range s.Formats {
		if err := renamed(formats, formatNames, "format", ItemFormat, f.App, f.GuideID, f.RenamedFrom); err != nil {
			return err
		}
	}
	for _, p := range s.Problems {
		switch p.Kind {
		case ItemFormat:
			if err := renamed(formats, formatNames, "format", ItemFormat, p.App, p.ItemID, p.RenamedFrom); err != nil {
				return err
			}
		case ItemProfile:
			if err := renamed(profiles, profileNames, "profile", ItemProfile, p.App, p.ItemID, p.RenamedFrom); err != nil {
				return err
			}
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
		for id := range set.Scores {
			if !formats[key{set.App, id}] && !problems[itemKey{set.App, ItemFormat, id}] {
				return fmt.Errorf("score set %q scores missing format %q", set.Name, id)
			}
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
			if z.Preferred < z.Min || (z.Max > 0 && z.Preferred > z.Max) {
				return fmt.Errorf("quality size set %q, %s: the preferred size %g is outside the limits", q.GuideID, z.Quality, z.Preferred)
			}
		}
	}
	for _, p := range s.Profiles {
		if err := renamed(profiles, profileNames, "profile", ItemProfile, p.App, p.GuideID, p.RenamedFrom); err != nil {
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
	conflicts := map[key]bool{}
	for _, c := range s.Conflicts {
		if err := add(conflicts, "conflict", c.App, c.ID()); err != nil {
			return err
		}
		if len(c.Formats) < 2 {
			return errors.New("a conflict needs at least two formats")
		}
		for _, id := range c.Formats {
			if !formats[key{c.App, id}] {
				return fmt.Errorf("a conflict names the missing format %q", id)
			}
		}
		if sorted := slices.Sorted(slices.Values(c.Formats)); len(slices.Compact(sorted)) != len(c.Formats) {
			return errors.New("a conflict names the same format twice")
		}
	}
	for k := range problems {
		var seen map[key]bool
		switch k.kind {
		case ItemFormat:
			seen = formats
		case ItemProfile:
			seen = profiles
		case ItemScoreSet:
			seen = sets
		case ItemGroup:
			seen = groups
		case ItemQualitySizes:
			seen = sizes
		case ItemConflict:
			seen = conflicts
		}
		if seen[key{k.app, k.id}] {
			return fmt.Errorf("%s %q is both imported and unreadable", k.kind, k.id)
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
	//
	// This is what the guide says, not what Curator uses. See Accepted.
	Revision   string     `bun:"revision"`
	Snapshot   *Snapshot  `bun:"snapshot,type:jsonb"`
	FetchedAt  *time.Time `bun:"fetched_at"`
	CheckedAt  *time.Time `bun:"checked_at"`
	CheckError string     `bun:"check_error"` // why the last check failed, or ""
}

// ItemKind is a kind of item that changes one at a time.
type ItemKind string

const (
	ItemFormat       ItemKind = "format"
	ItemProfile      ItemKind = "profile"
	ItemScoreSet     ItemKind = "score_set"
	ItemGroup        ItemKind = "group"
	ItemConflict     ItemKind = "conflict"
	ItemQualitySizes ItemKind = "quality_sizes"
)

func (k ItemKind) valid() bool {
	switch k {
	case ItemFormat, ItemProfile, ItemScoreSet, ItemGroup, ItemConflict, ItemQualitySizes:
		return true
	}
	return false
}

// Item is one part of a snapshot, as changes and Accepted hold it.
type Item struct {
	App  customformat.App
	Kind ItemKind
	// ID is stable between revisions and unique per guide, app and kind: the
	// guide ID, a score set's name, or Conflict.ID.
	ID string
	// Content is the Format, Profile, ScoreSet, Group, Conflict or
	// QualitySizes, as Kind says.
	Content json.RawMessage
}

// Items takes the snapshot apart. Everything in it that has an effect is in
// one of them, so comparing items finds every change worth reviewing.
// Importers list things in a stable order: a new order is a change.
func (s Snapshot) Items() ([]Item, error) {
	var items []Item
	var err error
	add := func(app customformat.App, kind ItemKind, id string, v any) {
		b, e := json.Marshal(v)
		if e != nil && err == nil {
			err = fmt.Errorf("%s %q: %w", kind, id, e)
		}
		items = append(items, Item{App: app, Kind: kind, ID: id, Content: b})
	}
	for _, f := range s.Formats {
		add(f.App, ItemFormat, f.GuideID, f)
	}
	for _, p := range s.Profiles {
		add(p.App, ItemProfile, p.GuideID, p)
	}
	for _, x := range s.ScoreSets {
		add(x.App, ItemScoreSet, x.Name, x)
	}
	for _, g := range s.Groups {
		add(g.App, ItemGroup, g.GuideID, g)
	}
	for _, c := range s.Conflicts {
		c.Formats = slices.Sorted(slices.Values(c.Formats))
		add(c.App, ItemConflict, c.ID(), c)
	}
	for _, q := range s.QualitySizes {
		add(q.App, ItemQualitySizes, q.GuideID, q)
	}
	return items, err
}

// Accepted is a score set, group, conflict or set of quality sizes that is
// in use (table guide_accepted). Only applying or undoing a change writes it;
// fetching a new revision doesn't. Accepted formats are in custom_formats,
// and accepted profile templates are held here once migration 00011 is installed. Linked user profiles live in the profile tables (task 5).
type Accepted struct {
	bun.BaseModel `bun:"table:guide_accepted"`

	Guide      customformat.Origin `bun:"guide,pk"`
	App        customformat.App    `bun:"app,pk"`
	Kind       ItemKind            `bun:"item,pk"`
	ItemID     string              `bun:"item_id,pk"` // Item.ID
	Revision   string              `bun:"revision"`   // the one it came from
	Content    json.RawMessage     `bun:"content,type:jsonb"`
	AcceptedAt time.Time           `bun:"accepted_at,nullzero,default:current_timestamp"`
}

// ChangeState is what became of a change.
type ChangeState string

const (
	ChangePending    ChangeState = "pending"
	ChangeApplied    ChangeState = "applied"
	ChangeSkipped    ChangeState = "skipped"
	ChangeUndone     ChangeState = "undone"     // applied, then taken back
	ChangeSuperseded ChangeState = "superseded" // a newer revision came first
)

// Change is one difference between what a guide says and what Curator uses
// (table guide_changes). There is at most one pending change per item.
//
// The comparison is with the accepted content, never with the previous
// snapshot. A change whose After equals that of the item's last decided one,
// if that was skipped or undone, isn't repeatedly offered unless the user explicitly offers it again; anything else is.
type Change struct {
	bun.BaseModel `bun:"table:guide_changes"`

	ID       uuid.UUID           `bun:"id,pk,type:uuid"`
	Guide    customformat.Origin `bun:"guide"`
	App      customformat.App    `bun:"app"`
	Kind     ItemKind            `bun:"item"`
	ItemID   string              `bun:"item_id"`  // Item.ID; the new one for a rename
	Revision string              `bun:"revision"` // the one that brought it
	// Before and After are Item.Content. No Before: new in the guide. No
	// After: gone from it.
	Before json.RawMessage `bun:"before,type:jsonb,nullzero"`
	After  json.RawMessage `bun:"after,type:jsonb,nullzero"`
	// Blocked says what the user has to settle before the change can be
	// applied, or "". One case is a rename whose old names belong to several
	// stored formats: Curator must ask which one continues, not guess.
	Blocked   string      `bun:"blocked"`
	State     ChangeState `bun:"state"`
	Reason    string      `bun:"reason"` // decision reason or explicit offer-again reason
	CreatedAt time.Time   `bun:"created_at,nullzero,default:current_timestamp"`
	DecidedAt *time.Time  `bun:"decided_at"`
}
