package customformat

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
)

// ConditionType is what a condition looks at.
type ConditionType string

const (
	TypeReleaseTitle    ConditionType = "release_title"
	TypeReleaseGroup    ConditionType = "release_group"
	TypeEdition         ConditionType = "edition" // Radarr only
	TypeLanguage        ConditionType = "language"
	TypeSource          ConditionType = "source"
	TypeResolution      ConditionType = "resolution"
	TypeQualityModifier ConditionType = "quality_modifier" // Radarr only
	TypeSize            ConditionType = "size"
	TypeIndexerFlag     ConditionType = "indexer_flag"
	TypeReleaseType     ConditionType = "release_type" // Sonarr only
	TypeYear            ConditionType = "year"         // Radarr only
	// TypeUnsupported is a condition Curator can't read: a type or value
	// newer than this version, or a malformed one. It is kept so nothing is
	// lost, and its outcome is always Undecided, never a silent "no match".
	TypeUnsupported ConditionType = "unsupported"
)

// Condition is one test in a format. Type says which of the fields below
// Required are used; the others stay empty.
type Condition struct {
	// Name is only a label: two conditions of one format may share it.
	Name string        `json:"name"`
	Type ConditionType `json:"type"`
	// Negate turns the result around.
	Negate bool `json:"negate,omitempty"`
	// Required conditions must all be met. Of the others, one of each type
	// is enough.
	Required bool `json:"required,omitempty"`

	// Pattern is a .NET regular expression, matched ignoring case
	// (release_title, release_group, edition).
	Pattern string `json:"pattern,omitempty"`
	// Language is a language.Language Key; "original" is the title's own.
	Language string `json:"language,omitempty"`
	// ExceptLanguage asks for any language other than Language.
	ExceptLanguage bool `json:"except_language,omitempty"`
	// Source is a quality.Source name (source).
	Source string `json:"source,omitempty"`
	// Modifier is a quality.Modifier name. In a source condition "" means any
	// modifier: Radarr's Bluray includes remuxes, Sonarr's doesn't.
	Modifier string `json:"modifier,omitempty"`
	// Resolution is the vertical resolution; 0 is unknown.
	Resolution  int    `json:"resolution,omitempty"`
	Flag        Flag   `json:"flag,omitempty"`
	ReleaseType string `json:"release_type,omitempty"` // one of ReleaseTypes
	// Min and Max limit a size in bytes (over Min, up to and including Max)
	// or a year (both included). nil: no limit.
	Min *int64 `json:"min,omitempty"`
	Max *int64 `json:"max,omitempty"`

	// Problem says why an unsupported condition can't be read.
	Problem string `json:"problem,omitempty"`
	// Raw is the Sonarr/Radarr JSON this was read from, kept when the fields
	// above can't rebuild it exactly. Only ArrJSON uses it, and the fields
	// above win over it. It belongs to the format's App.
	Raw json.RawMessage `json:"raw,omitempty"`
}

// Flag is something an indexer says about a release.
type Flag string

// Flags, named as Dictionarry names them. Not every app has every flag.
const (
	FlagFreeleech      Flag = "freeleech"
	FlagHalfleech      Flag = "halfleech"
	FlagDoubleUpload   Flag = "double_upload"
	FlagPTPGolden      Flag = "ptp_golden"
	FlagPTPApproved    Flag = "ptp_approved"
	FlagInternal       Flag = "internal"
	FlagAHDInternal    Flag = "ahd_internal" // obsolete in Radarr
	FlagScene          Flag = "scene"
	FlagFreeleech75    Flag = "freeleech_75"
	FlagFreeleech25    Flag = "freeleech_25"
	FlagAHDUserRelease Flag = "ahd_user_release" // obsolete in Radarr
	FlagNuked          Flag = "nuked"
	FlagSubtitles      Flag = "subtitles"
)

// ReleaseTypes are the values of Condition.ReleaseType. The index is both
// Sonarr's number and parser.ReleaseType's.
var ReleaseTypes = []string{"unknown", "single_episode", "multi_episode", "season_pack", "multi_season_pack"}

// Validate checks that the condition has what its type needs and nothing
// else, and that app has such a condition. It doesn't compile patterns.
//
// One thing passes that app's JSON can't hold: a size or year with only one
// limit, which Dictionarry has and Curator evaluates itself. ArrJSON refuses
// to write it. An unsupported condition passes too, as it keeps its original
// JSON and reason and can only be Undecided.
func (c Condition) Validate(app App) error {
	if err := c.validateShape(); err != nil || c.Type == TypeUnsupported {
		return err
	}
	if _, err := implementation(app, c.Type); err != nil {
		return err
	}
	if c.Type == TypeSize || c.Type == TypeYear {
		return nil
	}
	_, err := c.arrFields(app)
	return err
}

func (c Condition) validateShape() error {
	used := Condition{Name: c.Name, Type: c.Type, Negate: c.Negate, Required: c.Required, Raw: c.Raw}
	switch c.Type {
	case TypeReleaseTitle, TypeReleaseGroup, TypeEdition:
		used.Pattern = c.Pattern
		if c.Pattern == "" {
			return errors.New("the pattern is empty")
		}
	case TypeLanguage:
		used.Language, used.ExceptLanguage = c.Language, c.ExceptLanguage
		if _, ok := language.ByKey(c.Language); !ok {
			return fmt.Errorf("unknown language %q", c.Language)
		}
	case TypeSource:
		used.Source, used.Modifier = c.Source, c.Modifier
		if _, ok := quality.ParseSource(c.Source); !ok {
			return fmt.Errorf("unknown source %q", c.Source)
		}
		if _, ok := quality.ParseModifier(c.Modifier); !ok && c.Modifier != "" {
			return fmt.Errorf("unknown quality modifier %q", c.Modifier)
		}
	case TypeQualityModifier:
		used.Modifier = c.Modifier
		if _, ok := quality.ParseModifier(c.Modifier); !ok {
			return fmt.Errorf("unknown quality modifier %q", c.Modifier)
		}
	case TypeResolution:
		used.Resolution = c.Resolution
		if c.Resolution < 0 {
			return fmt.Errorf("resolution %d is below zero", c.Resolution)
		}
	case TypeIndexerFlag:
		used.Flag = c.Flag
		if !slices.ContainsFunc(flagNumbers, func(f flagNumber) bool { return f.flag == c.Flag }) {
			return fmt.Errorf("unknown indexer flag %q", c.Flag)
		}
	case TypeReleaseType:
		used.ReleaseType = c.ReleaseType
		if !slices.Contains(ReleaseTypes, c.ReleaseType) {
			return fmt.Errorf("unknown release type %q", c.ReleaseType)
		}
	case TypeSize, TypeYear:
		used.Min, used.Max = c.Min, c.Max
		switch {
		case c.Min == nil && c.Max == nil:
			return errors.New("set a minimum, a maximum or both")
		case c.Min != nil && *c.Min < 0:
			return errors.New("the minimum is below zero")
		case c.Max != nil && *c.Max < 0:
			return errors.New("the maximum is below zero")
		case c.Min != nil && c.Max != nil && *c.Max < *c.Min:
			return errors.New("the maximum is below the minimum")
		}
	case TypeUnsupported:
		used.Problem = c.Problem
		if c.Problem == "" || len(c.Raw) == 0 {
			return errors.New("an unsupported condition needs its original JSON and a reason")
		}
	default:
		return fmt.Errorf("unknown condition type %q", c.Type)
	}
	if !reflect.DeepEqual(c, used) {
		return fmt.Errorf("it has settings that don't belong to a %s condition", c.Type)
	}
	return nil
}
