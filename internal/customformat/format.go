// Package customformat holds custom formats: named sets of conditions that a
// release either matches or doesn't (DESIGN.md "Custom formats").
//
// A format belongs to one App, because the guides write separate formats and
// scores for Sonarr and Radarr and the two apps read some conditions
// differently. Sonarr's formats serve TV and Anime, Radarr's serve Movies and
// Anime Movies. Conditions hold Curator's own names and units; ParseArr and
// Definition.ArrJSON translate to and from each app's JSON without loss.
package customformat

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/metadata"
)

// App is the app whose rules and numbers a format or profile follows.
type App string

const (
	Sonarr App = "sonarr" // TV and Anime
	Radarr App = "radarr" // Movies and Anime Movies
)

// Apps lists both apps.
var Apps = []App{Sonarr, Radarr}

// Valid reports whether a is one of Apps.
func (a App) Valid() bool { return slices.Contains(Apps, a) }

// Name is the display name.
func (a App) Name() string {
	switch a {
	case Sonarr:
		return "Sonarr"
	case Radarr:
		return "Radarr"
	}
	return string(a)
}

// AppFor is the app whose formats and profiles a library uses.
func AppFor(lib metadata.Library) App {
	if lib.Kind() == metadata.Movie {
		return Radarr
	}
	return Sonarr
}

// Origin is where a format or profile comes from.
type Origin string

const (
	TRaSH       Origin = "trash"
	Dictionarry Origin = "dictionarry"
	User        Origin = "user" // made or imported by hand
)

// Guides lists the origins that are guides.
var Guides = []Origin{TRaSH, Dictionarry}

// IsGuide reports whether o is a guide rather than the user.
func (o Origin) IsGuide() bool { return slices.Contains(Guides, o) }

// Valid reports whether o is a known origin.
func (o Origin) Valid() bool { return o == User || o.IsGuide() }

// Name is the display name.
func (o Origin) Name() string {
	switch o {
	case TRaSH:
		return "TRaSH-Guides"
	case Dictionarry:
		return "Dictionarry"
	case User:
		return "You"
	}
	return string(o)
}

// ValidateIdentity checks an origin and guide ID pair: guide items have an
// ID, the user's own don't.
func ValidateIdentity(o Origin, guideID string) error {
	switch {
	case !o.Valid():
		return fmt.Errorf("unknown origin %q", o)
	case o.IsGuide() && guideID == "":
		return fmt.Errorf("%s items need a guide ID", o.Name())
	case !o.IsGuide() && guideID != "":
		return errors.New("your own items can't have a guide ID")
	}
	return nil
}

// Format is one stored custom format (table custom_formats).
type Format struct {
	bun.BaseModel `bun:"table:custom_formats"`

	ID     uuid.UUID `bun:"id,pk,type:uuid"`
	App    App       `bun:"app"`
	Origin Origin    `bun:"origin"`
	// GuideID identifies the format within its guide and app: TRaSH's
	// trash_id, or the name for Dictionarry, which has no other stable ID.
	// "" for the user's own formats.
	GuideID string `bun:"guide_id"`
	// Definition is the origin's own version. For a guide's format only a
	// guide update writes it; the user's changes go in Edits.
	Definition Definition `bun:"definition,type:jsonb"`
	// Edits are the user's changes to a guide's format, or nil. A user's own
	// format is changed in Definition and never has any.
	Edits     *Edits    `bun:"edits,type:jsonb"`
	CreatedAt time.Time `bun:"created_at,nullzero,default:current_timestamp"`
	UpdatedAt time.Time `bun:"updated_at,nullzero,default:current_timestamp"`
}

// Edits are the parts of a guide's format the user has replaced; what isn't
// set follows the guide.
type Edits struct {
	Name                *string `json:"name,omitempty"`
	IncludeWhenRenaming *bool   `json:"include_when_renaming,omitempty"`
	// Conditions replaces the whole list. Conditions have no ID and may
	// share a name, so single ones can't be followed across an update. Set it
	// with Format.EditConditions, which keeps FixAt right.
	Conditions []Condition `json:"conditions,omitempty"`
	// FixAt says which of Conditions a Curator fix belongs to: the one that
	// was still the guide's own when the list was saved, or that the user
	// chose (Format.AttachFix). Else FixReplaced or FixUnclear. nil: not
	// recorded, or the format has no fix.
	FixAt *int `json:"fix_at,omitempty"`
}

// The values of Edits.FixAt when no condition gets the fix. Both stay until
// the user decides otherwise.
const (
	FixReplaced = -1 // the user changed or removed the guide's, so theirs wins
	FixUnclear  = -2 // several of the user's conditions could be the guide's
)

// Edited reports whether the user has changed the guide's format.
func (f Format) Edited() bool {
	return f.Edits != nil && (f.Edits.Name != nil || f.Edits.IncludeWhenRenaming != nil || len(f.Edits.Conditions) > 0)
}

// Effective is the definition in use: the origin's with the user's edits.
func (f Format) Effective() Definition {
	d := f.Definition
	if f.Edits == nil {
		return d
	}
	if f.Edits.Name != nil {
		d.Name = *f.Edits.Name
	}
	if f.Edits.IncludeWhenRenaming != nil {
		d.IncludeWhenRenaming = *f.Edits.IncludeWhenRenaming
	}
	if len(f.Edits.Conditions) > 0 {
		d.Conditions = f.Edits.Conditions
	}
	return d
}

// Validate checks the format's structure. It doesn't compile patterns.
func (f Format) Validate() error {
	if !f.App.Valid() {
		return fmt.Errorf("unknown app %q", f.App)
	}
	if err := ValidateIdentity(f.Origin, f.GuideID); err != nil {
		return err
	}
	if f.Edits != nil && !f.Origin.IsGuide() {
		return errors.New("your own format is changed directly, not through edits")
	}
	if err := f.Definition.Validate(f.App); err != nil {
		return err
	}
	if e := f.Edits; e != nil && e.FixAt != nil && *e.FixAt != FixReplaced && *e.FixAt != FixUnclear &&
		(*e.FixAt < 0 || *e.FixAt >= len(e.Conditions) || !fixable(e.Conditions[*e.FixAt])) {
		return fmt.Errorf("the edits put a Curator fix on condition %d, which can't have one", *e.FixAt+1)
	}
	return f.Effective().Validate(f.App)
}

// Definition is what a format is called and what it matches.
type Definition struct {
	Name                string      `json:"name"`
	IncludeWhenRenaming bool        `json:"include_when_renaming,omitempty"`
	Conditions          []Condition `json:"conditions"`
	// Raw is the Sonarr/Radarr JSON object this was read from, without its
	// specifications, kept when it holds more than the fields above (such as
	// trash_scores or an app's own ID). Only ArrJSON uses it, and the typed
	// fields win over it.
	Raw json.RawMessage `json:"raw,omitempty"`
	// FormerIDs are the guide IDs the format had before the guide renamed it
	// (guide.Format.RenamedFrom), so that a Curator fix follows it. Only a
	// guide's own definition has any.
	FormerIDs []string `json:"former_ids,omitempty"`
}

// Validate checks the name and that every condition is one app has.
func (d Definition) Validate(app App) error {
	if !app.Valid() {
		return fmt.Errorf("unknown app %q", app)
	}
	if strings.TrimSpace(d.Name) == "" {
		return errors.New("a custom format needs a name")
	}
	if len(d.Conditions) == 0 {
		return fmt.Errorf("custom format %q has no conditions, so it would match every release", d.Name)
	}
	for i, c := range d.Conditions {
		if err := c.Validate(app); err != nil {
			return fmt.Errorf("custom format %q, condition %d (%s): %w", d.Name, i+1, c.Name, err)
		}
	}
	return nil
}
