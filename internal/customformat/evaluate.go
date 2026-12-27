// The matching rules follow Sonarr (https://github.com/Sonarr/Sonarr)
// develop@5c6c271 and Radarr (https://github.com/Radarr/Radarr)
// develop@6aaf5d3, src/NzbDrone.Core/CustomFormats: Specifications/*.cs,
// SpecificationMatchesGroup.cs and CustomFormatCalculationService.cs.
// Copyright the Sonarr and Radarr contributors. GPL-3.0.
// Curator changes: a third outcome, Undecided, for what the apps can't have
// or would run forever on; a reason for every outcome; a size or year may
// have one limit; a downloaded file's own name isn't matched beside the
// release's.

package customformat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/parser/rx"
)

// NewRelease starts a Release from a parsed name, with the languages and
// release type the name gives. The caller adds what else it knows.
func NewRelease(p parser.Release) Release {
	r := Release{Parsed: p, Languages: []language.Language{language.Unknown}}
	switch {
	case p.Episode != nil:
		r.Languages, r.Type = p.Episode.Languages, p.Episode.ReleaseType()
	case p.Movie != nil:
		r.Languages = p.Movie.Languages
	}
	return r
}

// CheckPatterns compiles every pattern. Whoever saves a format calls it after
// Validate and refuses the format on an error.
func (d Definition) CheckPatterns() error {
	for i, c := range d.Conditions {
		if !c.Type.hasPattern() {
			continue
		}
		if _, err := rx.Compile(c.Pattern); err != nil {
			return fmt.Errorf("custom format %q, condition %d (%s): %w", d.Name, i+1, c.Name, err)
		}
	}
	return nil
}

func (t ConditionType) hasPattern() bool {
	return t == TypeReleaseTitle || t == TypeReleaseGroup || t == TypeEdition
}

// Evaluate matches one release against one format, with every Curator fix on.
// To match many releases, or with fixes off, keep a Matcher.
func Evaluate(f Format, r Release) MatchResult { return NewMatcher(f, nil).Evaluate(r) }

// Matcher is a format ready to match, its patterns compiled. It is safe for
// concurrent use.
type Matcher struct {
	format     Format
	name       string
	notFixed   string // why the format's Curator fix isn't in effect
	conditions []matchCondition
}

type matchCondition struct {
	Condition
	// group is what alternatives share: the app's name for the type. "" is a
	// condition whose type can't be read, so it could belong to any group.
	group   string
	pattern *rx.Pattern
	fixed   bool // pattern is a Curator fix, not Condition.Pattern
	// problem says why the condition can only be Undecided.
	problem string
}

// NewMatcher prepares f, applying the user's edits and then the Curator fix
// for it, if there is one that isn't off. It always succeeds: a condition that
// can't be evaluated, such as a pattern that doesn't compile, is Undecided.
func NewMatcher(f Format, off FixesOff) *Matcher {
	d := f.Effective()
	fix, fixAt, notFixed := f.findFix(off)
	m := &Matcher{format: f, name: d.Name, notFixed: notFixed, conditions: make([]matchCondition, len(d.Conditions))}
	for i, c := range d.Conditions {
		mc := matchCondition{Condition: c}
		switch impl, err := implementation(f.App, c.Type); {
		case c.Type == TypeUnsupported:
			mc.problem = "Curator can't read this condition: " + c.Problem
			var raw struct {
				Implementation string `json:"implementation"`
			}
			if json.Unmarshal(c.Raw, &raw) == nil {
				mc.group = raw.Implementation
			}
		case err != nil:
			mc.problem = err.Error()
			if !slices.ContainsFunc(implementations, func(i implementationName) bool { return i.typ == c.Type }) {
				mc.problem = fmt.Sprintf("unknown condition type %q", c.Type)
			}
		default:
			mc.group = impl
		}
		if c.Type.hasPattern() {
			pattern := c.Pattern
			if i == fixAt {
				pattern, mc.fixed = fix.Pattern, true
			}
			var err error
			if mc.pattern, err = rx.Compile(pattern); err != nil && mc.problem == "" {
				mc.problem = err.Error()
			}
		}
		m.conditions[i] = mc
	}
	return m
}

// Evaluate matches one release.
func (m *Matcher) Evaluate(r Release) MatchResult {
	res := MatchResult{FormatID: m.format.ID, Name: m.name, Conditions: make([]ConditionResult, len(m.conditions))}
	wrongApp := ""
	if r.App() != m.format.App {
		wrongApp = fmt.Sprintf("this format follows %s's rules, and the release is for a %s library", m.format.App.Name(), r.Parsed.Kind)
	}
	for i, c := range m.conditions {
		cr := ConditionResult{Name: c.Name, Type: c.Type, Negate: c.Negate, Required: c.Required, Outcome: Undecided, Reason: wrongApp}
		if wrongApp == "" {
			cr.Outcome, cr.Reason = c.evaluate(r)
		}
		res.Conditions[i] = cr
	}
	switch {
	case wrongApp != "":
		res.Outcome, res.Reason = Undecided, wrongApp
	case len(m.conditions) == 0:
		res.Outcome, res.Reason = Undecided, "the format has no conditions"
	default:
		res.Outcome, res.Reason = m.combine(res.Conditions)
	}
	if m.notFixed != "" {
		res.Reason += "; the Curator fix for this format isn't used: " + m.notFixed
	}
	return res
}

// combine applies the apps' grouping: within a type every required condition
// must be met, and at least one condition; every type must pass. NotMet and
// Met are only returned when no Undecided condition could change them.
func (m *Matcher) combine(results []ConditionResult) (Outcome, string) {
	undecided := func(c ConditionResult) string {
		return fmt.Sprintf("can't tell whether condition %s is met: %s", quote(c.Name), c.Reason)
	}
	// anyGroup is an undecided condition that may belong to any group.
	var anyGroup *ConditionResult
	var groups []string
	for i, c := range m.conditions {
		if c.group == "" {
			if anyGroup == nil {
				anyGroup = &results[i]
			}
		} else if !slices.Contains(groups, c.group) {
			groups = append(groups, c.group)
		}
	}
	unsure := ""
	for _, g := range groups {
		met := false
		var open, openRequired *ConditionResult
		for i, c := range m.conditions {
			if c.group != g {
				continue
			}
			switch r := &results[i]; {
			case r.Outcome == NotMet && r.Required:
				return NotMet, fmt.Sprintf("required condition %s isn't met: %s", quote(r.Name), r.Reason)
			case r.Outcome == Met:
				met = true
			case r.Outcome == Undecided && r.Required && openRequired == nil:
				openRequired = r
			case r.Outcome == Undecided && open == nil:
				open = r
			}
		}
		if openRequired != nil {
			open = openRequired
		} else if met {
			continue
		} else if open == nil {
			open = anyGroup
		}
		if open == nil {
			return NotMet, fmt.Sprintf("none of its %s conditions is met", typeName(m.conditions, g))
		}
		if unsure == "" {
			unsure = undecided(*open)
		}
	}
	if unsure == "" && anyGroup != nil {
		unsure = undecided(*anyGroup)
	}
	if unsure != "" {
		return Undecided, unsure
	}
	return Met, "it has everything the format asks for"
}

func typeName(cs []matchCondition, group string) string {
	for _, c := range cs {
		if c.group == group && c.Type != TypeUnsupported {
			return strings.ReplaceAll(string(c.Type), "_", " ")
		}
	}
	return group
}

// evaluate gives the outcome after Negate, and why.
func (c matchCondition) evaluate(r Release) (Outcome, string) {
	if c.problem != "" {
		return Undecided, c.problem
	}
	met, fact, err := c.test(r)
	if c.fixed {
		fact += " (with a Curator fix to the guide's pattern)"
	}
	if err != nil {
		return Undecided, err.Error()
	}
	if c.Negate {
		met = !met
		fact += "; the condition is negated"
	}
	if met {
		return Met, fact
	}
	return NotMet, fact
}

// test reports whether the condition holds before Negate, and the fact behind
// it. An error means it can't be known.
func (c matchCondition) test(r Release) (met bool, fact string, err error) {
	n := readName(r)
	switch c.Type {
	case TypeReleaseTitle:
		return c.find("the release title", n.title)
	case TypeReleaseGroup:
		// The apps have null here, which no pattern matches.
		if n.group == "" {
			return false, "the name has no release group", nil
		}
		return c.find("the release group", n.group)
	case TypeEdition:
		// Radarr has "" here, which a pattern can match.
		return c.find("the edition", n.edition)
	case TypeLanguage:
		met, fact = c.testLanguage(r)
		return met, fact, nil
	case TypeSource:
		q := n.quality
		met = q.Source.String() == c.Source && (c.Modifier == "" || q.Modifier.String() == c.Modifier)
		return met, "the source is " + sourceName(q.Source.String(), q.Modifier.String()), nil
	case TypeQualityModifier:
		return n.quality.Modifier.String() == c.Modifier, "the quality modifier is " + n.quality.Modifier.String(), nil
	case TypeResolution:
		if n.resolution == 0 {
			return c.Resolution == 0, "the resolution isn't known", nil
		}
		return n.resolution == c.Resolution, fmt.Sprintf("the resolution is %dp", n.resolution), nil
	case TypeSize:
		if r.Size <= 0 {
			return false, "the size isn't known", nil
		}
		met = (c.Min == nil || r.Size > *c.Min) && (c.Max == nil || r.Size <= *c.Max)
		return met, fmt.Sprintf("the size is %.2f GB", float64(r.Size)/bytesPerGB), nil
	case TypeIndexerFlag:
		if slices.Contains(r.Flags, c.Flag) {
			return true, fmt.Sprintf("the indexer marks it %s", c.Flag), nil
		}
		return false, fmt.Sprintf("the indexer doesn't mark it %s", c.Flag), nil
	case TypeReleaseType:
		name := ReleaseTypes[0]
		if i := int(r.Type); i > 0 && i < len(ReleaseTypes) {
			name = ReleaseTypes[i]
		}
		return name == c.ReleaseType, "the release type is " + strings.ReplaceAll(name, "_", " "), nil
	case TypeYear:
		year := int64(n.year)
		if year <= 0 {
			year = int64(r.TitleYear)
		}
		if year <= 0 {
			return false, "the year isn't known", nil
		}
		return (c.Min == nil || year >= *c.Min) && (c.Max == nil || year <= *c.Max), fmt.Sprintf("the year is %d", year), nil
	}
	return false, "", fmt.Errorf("unknown condition type %q", c.Type)
}

func (c matchCondition) find(where, s string) (met bool, fact string, err error) {
	text, ok, err := c.pattern.Find(s)
	switch {
	case err != nil:
		return false, "", fmt.Errorf("%w on %s", err, where)
	case ok:
		return true, fmt.Sprintf("the pattern matches %s in %s", quote(text), where), nil
	}
	return false, "the pattern doesn't match " + where, nil
}

func (c matchCondition) testLanguage(r Release) (met bool, fact string) {
	want, _ := language.ByKey(c.Language)
	// Without a known original language the apps compare with "Original"
	// itself, which no release has.
	note := ""
	if want == language.Original {
		if r.OriginalLanguage.IsZero() || r.OriginalLanguage == language.Unknown {
			note = ", and the title's original language isn't known"
		} else {
			want = r.OriginalLanguage
			note = ", and the title's original language is " + want.Name
		}
	}
	names := make([]string, len(r.Languages))
	for i, l := range r.Languages {
		names[i] = l.Name
		if (l == want) != c.ExceptLanguage {
			met = true
		}
	}
	if len(names) == 0 {
		return met, "the release has no languages" + note
	}
	return met, "the release's languages are " + strings.Join(names, ", ") + note
}

// nameFacts is what conditions read from a name, for either app.
type nameFacts struct {
	title, group, edition string
	quality               quality.Quality
	resolution, year      int
}

// readName falls back to the name itself when the parser couldn't read it, as
// both apps do for history and files.
func readName(r Release) nameFacts {
	switch p := r.Parsed; {
	case p.Episode != nil:
		q := p.Episode.Quality.Quality
		return nameFacts{title: p.Episode.ReleaseTitle, group: p.Episode.ReleaseGroup, quality: q, resolution: q.Resolution}
	case p.Movie != nil:
		q := p.Movie.Quality.Quality
		return nameFacts{title: p.Movie.SimpleReleaseTitle, group: p.Movie.ReleaseGroup, edition: p.Movie.Edition, quality: q, resolution: q.RadarrResolution, year: p.Movie.Year}
	case p.Kind.IsMovie():
		return nameFacts{title: parser.SimplifyMovieReleaseTitle(p.Name)}
	default:
		return nameFacts{title: p.Name}
	}
}

func sourceName(source, modifier string) string {
	if modifier == quality.ModifierNone.String() {
		return source
	}
	return source + " (" + modifier + ")"
}

// quote makes untrusted text short and printable.
func quote(s string) string {
	const most = 60
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "…"
	}
	return fmt.Sprintf("%q", s)
}
