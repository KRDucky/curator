package recommend

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
)

// ConversionInput lets the user explicitly bring one accepted format from the
// other guide into their own formats. It never creates a live link to that
// guide. Existing is the target app's stored formats (target guide + user's).
// Score is optional and must be chosen on the target profile's scale, never
// copied automatically from the source guide.
type ConversionInput struct {
	Source      customformat.Format
	TargetGuide customformat.Origin
	Existing    []customformat.Format
	Name        string
	Score       *int
	FixesOff    customformat.FixesOff
}

type FormatReference struct {
	ID      uuid.UUID           `json:"id"`
	Origin  customformat.Origin `json:"origin"`
	GuideID string              `json:"guide_id,omitempty"`
	Name    string              `json:"name"`
}

// Conversion is an unsaved user-owned format and standard app JSON. Source
// records provenance for the review, not a second guide to sync. Save the
// format through the custom-format editor/import workflow, then assign its
// freshly allocated UUID with the user's chosen score through profile store.
type Conversion struct {
	Source      FormatReference     `json:"source"`
	TargetGuide customformat.Origin `json:"target_guide"`
	Format      customformat.Format `json:"format"`
	ArrJSON     json.RawMessage     `json:"arr_json"`
	Score       *int                `json:"score,omitempty"`
	Equivalent  []FormatReference   `json:"equivalent,omitempty"`
	Conflicts   []Conflict          `json:"conflicts,omitempty"`
	Notes       []string            `json:"notes"`
}

func ref(f customformat.Format) FormatReference {
	return FormatReference{ID: f.ID, Origin: f.Origin, GuideID: f.GuideID, Name: f.Effective().Name}
}

// ConvertFormat copies a format, not a profile or guide identity. Keep the
// same Sonarr/Radarr app: their conditions aren't interchangeable. A known
// equivalent in the target is surfaced rather than silently double-scored.
func ConvertFormat(in ConversionInput) (Conversion, error) {
	f := in.Source
	out := Conversion{Source: ref(f), TargetGuide: in.TargetGuide}
	if !in.TargetGuide.IsGuide() || !f.Origin.IsGuide() || f.Origin == in.TargetGuide ||
		f.ID == uuid.Nil || strings.HasPrefix(f.GuideID, "rename-retirement:") {
		return out, fmt.Errorf("choose a stored format from the other guide and a target guide")
	}
	if err := f.Validate(); err != nil {
		return out, err
	}
	if in.Score != nil {
		if *in.Score < math.MinInt32 || *in.Score > math.MaxInt32 {
			return out, fmt.Errorf("the chosen score is outside the supported range")
		}
		v := *in.Score
		out.Score = &v
	}
	d, fix, err := conversionDefinition(f, in.FixesOff)
	if err != nil {
		return out, err
	}
	out.Notes = append(out.Notes, "This is your own independent copy; future guide updates will not change it. No source score or guide ID is imported.")
	if fix != "" {
		out.Notes = append(out.Notes, "The currently enabled Curator fix "+fix+" is copied into the pattern; review it as part of the local definition.")
	}
	out.Notes = append(out.Notes, "Choose a score on the target profile's scale before assigning this format. Review overlapping formats and penalties in the release tester.")
	if strings.TrimSpace(in.Name) != "" {
		d.Name = strings.TrimSpace(in.Name)
	} else {
		d.Name = fmt.Sprintf("%s (from %s)", d.Name, f.Origin.Name())
	}
	out.Format = customformat.Format{App: f.App, Origin: customformat.User, Definition: d}
	if err = out.Format.Validate(); err != nil {
		return out, err
	}
	out.ArrJSON, err = d.ArrJSON(f.App)
	if err != nil {
		return out, err
	}
	key, _ := customformat.ConditionKey(d.Conditions)
	for _, candidate := range in.Existing {
		if candidate.App != f.App || (candidate.Origin != in.TargetGuide && candidate.Origin != customformat.User) {
			continue
		}
		if cd, _, err := conversionDefinition(candidate, in.FixesOff); err == nil {
			if k, ok := customformat.ConditionKey(cd.Conditions); ok && k == key {
				out.Equivalent = append(out.Equivalent, ref(candidate))
			}
		}
		if strings.EqualFold(candidate.Effective().Name, d.Name) {
			out.Conflicts = append(out.Conflicts, conflict(nil, fmt.Sprintf("A format named %q already exists; reuse it or choose another name.", d.Name)))
		}
	}
	slices.SortFunc(out.Equivalent, func(a, b FormatReference) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	if len(out.Equivalent) > 0 {
		out.Conflicts = append(out.Conflicts, conflict(nil, "The target guide or your own formats already contain an equivalent definition. Use the existing format rather than duplicating its score."))
	}
	return out, nil
}

// The new format has no guide identity, so an enabled Curator fix must be
// materialised. When multiple conditions contain the original pattern we
// cannot identify the private fix target unambiguously; refuse instead of
// changing more than the matcher would. Retain typed/condition JSON, strip
// guide-specific top-level metadata and rename lineage.
func conversionDefinition(f customformat.Format, off customformat.FixesOff) (customformat.Definition, string, error) {
	var d customformat.Definition
	raw, err := json.Marshal(f.Effective())
	if err != nil {
		return d, "", err
	}
	if err = json.Unmarshal(raw, &d); err != nil {
		return d, "", err
	}
	d.FormerIDs, d.Raw = nil, nil
	if _, ok := customformat.ConditionKey(d.Conditions); !ok {
		return d, "", fmt.Errorf("%q has unreadable conditions; cannot convert losslessly", d.Name)
	}
	var fixID string
	if fix, ok := f.Fix(off); ok {
		at := -1
		for i, c := range d.Conditions {
			if c.Type == customformat.TypeReleaseTitle && c.Pattern == fix.Original {
				if at >= 0 {
					return d, "", fmt.Errorf("%q has an ambiguous Curator fix target; review its conditions first", d.Name)
				}
				at = i
			}
		}
		if at < 0 {
			return d, "", fmt.Errorf("%q has no identifiable Curator fix target", d.Name)
		}
		d.Conditions[at].Pattern = fix.Pattern
		fixID = fix.ID
	}
	if err = d.Validate(f.App); err != nil {
		return d, "", err
	}
	if err = d.CheckPatterns(); err != nil {
		return d, "", err
	}
	return d, fixID, nil
}
