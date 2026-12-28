// Package profile holds quality profiles: which qualities a title accepts
// and in what order, when Curator stops upgrading, and what each custom
// format scores (DESIGN.md "Custom formats", "Decision engine").
//
// Store keeps profiles in PostgreSQL (migration 00011). overlap.go finds the
// formats that would count the same thing twice, and Profile.Score adds up a
// release's formats. This package knows nothing of guide snapshots, as the
// guide package imports it: profile/guidesync connects the two.
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
)

// Profile is one quality profile. Like formats, it belongs to one app: the
// formats it scores must be of the same App.
type Profile struct {
	ID  uuid.UUID        `json:"id"`
	App customformat.App `json:"app"`
	// Origin and GuideID link a profile made from a guide's to it, so that
	// guide updates reach it. User and "" for one built by hand.
	Origin  customformat.Origin `json:"origin"`
	GuideID string              `json:"guide_id,omitempty"`

	// Name and Settings are the origin's own. For a guide's profile only a
	// guide update writes them; the user's changes go in Edits.
	Name     string   `json:"name"`
	Settings Settings `json:"settings"`
	// Edits are the user's changes to a guide's profile, or nil. A profile
	// built by hand is changed directly and never has any.
	Edits *Edits `json:"edits,omitempty"`

	Delay  Delay   `json:"delay"`
	Scores []Score `json:"scores"`
	// Groups are the guides' format groups the user turned on.
	Groups []GroupUse `json:"groups,omitempty"`

	// Guide is the guide the profile is built on, or "" while it uses none.
	// The store sets it the first time the profile takes anything from a
	// guide, and keeps it: also after Detach, and with MixGuides on. It is not
	// Prefer, which only settles overlaps.
	Guide customformat.Origin `json:"guide,omitempty"`
	// Prefer is the origin whose formats the user wants where formats
	// overlap: a guide's, or their own. It starts as the profile's own guide,
	// or for one built by hand the default guide at that time. Changing the
	// default guide later doesn't change it.
	Prefer customformat.Origin `json:"prefer,omitempty"`
	// MixGuides is the user's explicit choice to use both guides' formats in
	// this profile. Without it the profile keeps to one guide, beside the
	// user's own formats.
	MixGuides bool `json:"mix_guides,omitempty"`
	// Overlaps are the groups of formats that match the same releases. Every
	// save works them out from the scores and Choices.
	Overlaps []Overlap `json:"overlaps,omitempty"`
	// Choices are the user's picks among overlapping formats. One is kept
	// also while its formats don't overlap, and counts again when they do.
	Choices []Choice `json:"choices,omitempty"`

	// Revision goes up with every change. Saving an older one is refused.
	Revision int64 `json:"revision,omitempty"`
}

// GroupUse is a guide's format group that a profile uses. Its formats and
// scores follow the guide; a format in the profile's own template keeps the
// template's score.
type GroupUse struct {
	Guide   customformat.Origin `json:"guide"`
	GroupID string              `json:"group_id"`
	// ScoreSet names the scores to use: "" for the template's set if the
	// profile follows the same guide, or else the guide's default set.
	ScoreSet string `json:"score_set,omitempty"`
	// On and Off are the user's changes to which of its formats are used.
	On  []uuid.UUID `json:"on,omitempty"`
	Off []uuid.UUID `json:"off,omitempty"`
}

// Choice is the user's pick among formats that overlap: Scoring are the ones
// that count, and may be all of them.
type Choice struct {
	Formats []uuid.UUID `json:"formats"`
	Scoring []uuid.UUID `json:"scoring"`
}

// Settings are the parts of a profile that a guide also has.
type Settings struct {
	// Qualities is every quality the profile knows about, best first.
	// (Sonarr's and Radarr's APIs list them worst first.)
	Qualities       []QualityItem `json:"qualities"`
	UpgradesAllowed bool          `json:"upgrades_allowed"`
	// UpgradeUntil is the Name of the item at which quality upgrades stop.
	UpgradeUntil string `json:"upgrade_until"`
	// MinScore is the lowest total format score that is accepted.
	MinScore int `json:"min_score"`
	// UpgradeUntilScore is the total at which score upgrades stop.
	UpgradeUntilScore int `json:"upgrade_until_score"`
	// MinUpgradeScore is the smallest gain that counts as an upgrade.
	MinUpgradeScore int `json:"min_upgrade_score"`
	// Language is a language.Language Key; "any" and "original" included.
	Language string `json:"language"`
}

// Edits are the settings the user has replaced in a guide's profile. One that
// isn't set follows the guide. One that is set stays the user's, also while
// it happens to equal the guide's value, until the user clears it: whether
// something was edited is never worked out by comparing values.
type Edits struct {
	Name              *string       `json:"name,omitempty"`
	Qualities         []QualityItem `json:"qualities,omitempty"` // the whole list
	UpgradesAllowed   *bool         `json:"upgrades_allowed,omitempty"`
	UpgradeUntil      *string       `json:"upgrade_until,omitempty"`
	MinScore          *int          `json:"min_score,omitempty"`
	UpgradeUntilScore *int          `json:"upgrade_until_score,omitempty"`
	MinUpgradeScore   *int          `json:"min_upgrade_score,omitempty"`
	Language          *string       `json:"language,omitempty"`
}

// EffectiveName is the name in use.
func (p Profile) EffectiveName() string {
	if p.Edits != nil && p.Edits.Name != nil {
		return *p.Edits.Name
	}
	return p.Name
}

// Effective are the settings in use: the origin's with the user's edits.
func (p Profile) Effective() Settings {
	s, e := p.Settings, p.Edits
	if e == nil {
		return s
	}
	if len(e.Qualities) > 0 {
		s.Qualities = e.Qualities
	}
	set(&s.UpgradesAllowed, e.UpgradesAllowed)
	set(&s.UpgradeUntil, e.UpgradeUntil)
	set(&s.MinScore, e.MinScore)
	set(&s.UpgradeUntilScore, e.UpgradeUntilScore)
	set(&s.MinUpgradeScore, e.MinUpgradeScore)
	set(&s.Language, e.Language)
	return s
}

func set[T any](to *T, edit *T) {
	if edit != nil {
		*to = *edit
	}
}

// QualityItem is one quality, or a group whose qualities count as equal.
type QualityItem struct {
	// Name is the quality's Key for a single quality, or the group's name.
	// It is unique in the profile.
	Name string `json:"name"`
	// Qualities are quality.Quality Keys; one for a single quality.
	Qualities []string `json:"qualities"`
	Allowed   bool     `json:"allowed"`
}

// Protocol is how a release is downloaded.
type Protocol string

const (
	Usenet  Protocol = "usenet"
	Torrent Protocol = "torrent"
)

// Delay is how long to wait for something better before grabbing.
type Delay struct {
	Prefer         Protocol `json:"prefer,omitempty"` // "" for no preference
	UsenetMinutes  int      `json:"usenet_minutes,omitempty"`
	TorrentMinutes int      `json:"torrent_minutes,omitempty"`
}

// Score is what one format is worth in a profile. The guide's value and the
// user's are kept apart, so a guide update never overwrites the user's.
type Score struct {
	FormatID uuid.UUID `json:"format_id"`
	Guide    *int      `json:"guide,omitempty"` // nil: not in the guide's profile
	User     *int      `json:"user,omitempty"`  // nil: follow the guide; set: the user's, even if equal
	// WizardQuestion identifies a local score generated by one wizard question.
	// Empty means manual/legacy: the wizard must not claim or clear it.
	WizardQuestion string `json:"wizard_question,omitempty"`
}

// Value is the score in use.
func (s Score) Value() int {
	switch {
	case s.User != nil:
		return *s.User
	case s.Guide != nil:
		return *s.Guide
	}
	return 0
}

// Edited reports whether the user's score replaces a guide's.
func (s Score) Edited() bool { return s.Guide != nil && s.User != nil }

// Basis is why formats count as overlapping.
type Basis string

const (
	BasisSameConditions Basis = "same_conditions"
)

// Overlap is a group of formats that match the same releases, of which only
// one origin's score, so that a profile doesn't count the same thing twice.
type Overlap struct {
	Formats []uuid.UUID `json:"formats"`
	// Scoring are the ones that count: all of one origin's, unless the user
	// chose otherwise.
	Scoring []uuid.UUID `json:"scoring"`
	Basis   Basis       `json:"basis"`
	Reason  string      `json:"reason"` // always set
	// ByUser means Scoring comes from the user's Choices.
	ByUser bool `json:"by_user,omitempty"`
	// LeavesOut is the lowest negative score that the user's choice leaves
	// out, if what scores instead is higher; else 0. Show it: such a format
	// may be meant to block releases.
	LeavesOut int `json:"leaves_out,omitempty"`
}

// Validate checks that the settings can be used at all. Whether the score
// limits make sense together is checked when a profile is saved
// (ValidateLimits).
func (s Settings) Validate() error {
	names, seen := map[string]QualityItem{}, map[string]bool{}
	allowed := false
	for _, q := range s.Qualities {
		if len(q.Qualities) == 0 {
			return fmt.Errorf("%q has no qualities", q.Name)
		}
		for _, k := range q.Qualities {
			if _, ok := quality.ByKey(k); !ok {
				return fmt.Errorf("unknown quality %q", k)
			}
			if seen[k] {
				return fmt.Errorf("quality %q is listed twice", k)
			}
			seen[k] = true
		}
		if q.Name == "" {
			return errors.New("a quality or group has no name")
		}
		if _, isKey := quality.ByKey(q.Name); isKey != (len(q.Qualities) == 1 && q.Qualities[0] == q.Name) {
			return fmt.Errorf("the group name %q is also the name of a quality", q.Name)
		}
		if _, dup := names[q.Name]; dup {
			return fmt.Errorf("the group name %q is used twice", q.Name)
		}
		names[q.Name] = q
		allowed = allowed || q.Allowed
	}
	if !allowed {
		return errors.New("allow at least one quality")
	}
	if s.UpgradesAllowed && !names[s.UpgradeUntil].Allowed {
		return fmt.Errorf("upgrade until %q isn't one of the allowed qualities", s.UpgradeUntil)
	}
	if _, ok := language.ByKey(s.Language); !ok {
		return fmt.Errorf("unknown language %q", s.Language)
	}
	return nil
}

// Validate checks the profile's structure, both as the origin has it and as
// edited. An update can make an edit unusable, for example by dropping the
// group UpgradeUntil names; that must be shown to the user, and the edit
// kept. That its formats exist and are of
// the same App is up to the caller.
func (p Profile) Validate() error {
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.EffectiveName()) == "" {
		return errors.New("a quality profile needs a name")
	}
	if !p.App.Valid() {
		return fmt.Errorf("unknown app %q", p.App)
	}
	if err := customformat.ValidateIdentity(p.Origin, p.GuideID); err != nil {
		return err
	}
	if p.Edits != nil && !p.Origin.IsGuide() {
		return errors.New("your own profile is changed directly, not through edits")
	}
	if err := p.Settings.Validate(); err != nil {
		return err
	}
	if err := p.Effective().Validate(); err != nil {
		return fmt.Errorf("with your changes: %w", err)
	}
	if d := p.Delay; d.UsenetMinutes < 0 || d.TorrentMinutes < 0 || (d.Prefer != "" && d.Prefer != Usenet && d.Prefer != Torrent) {
		return errors.New("the delay isn't valid")
	}
	scored := map[uuid.UUID]bool{}
	for _, s := range p.Scores {
		if scored[s.FormatID] {
			return fmt.Errorf("format %s is scored twice", s.FormatID)
		}
		if s.Guide == nil && s.User == nil {
			return fmt.Errorf("format %s has no score", s.FormatID)
		}
		if s.WizardQuestion != "" && (s.User == nil || strings.TrimSpace(s.WizardQuestion) != s.WizardQuestion) {
			return fmt.Errorf("format %s has invalid wizard score provenance", s.FormatID)
		}
		scored[s.FormatID] = true
	}
	grouped := map[uuid.UUID]bool{}
	for _, o := range p.Overlaps {
		if err := o.validate(scored); err != nil {
			return err
		}
		for _, id := range o.Formats {
			if grouped[id] {
				return fmt.Errorf("format %s is in two overlaps", id)
			}
			grouped[id] = true
		}
	}
	return p.validateChoices()
}

func (p Profile) validateChoices() error {
	chosen := map[uuid.UUID]bool{}
	for _, c := range p.Choices {
		if len(c.Formats) < 2 {
			return errors.New("choosing between overlapping formats needs at least two of them")
		}
		if len(c.Scoring) == 0 {
			return errors.New("choose at least one of the overlapping formats to score")
		}
		for _, id := range c.Formats {
			if chosen[id] {
				return fmt.Errorf("format %s is in two choices between overlapping formats", id)
			}
			chosen[id] = true
		}
		for i, id := range c.Scoring {
			if !slices.Contains(c.Formats, id) || slices.Contains(c.Scoring[:i], id) {
				return fmt.Errorf("format %s can't be chosen to score: it isn't one of the overlapping formats, or is listed twice", id)
			}
		}
	}
	return nil
}

func (o Overlap) validate(scored map[uuid.UUID]bool) error {
	if len(o.Formats) < 2 {
		return errors.New("an overlap needs at least two formats")
	}
	for i, id := range o.Formats {
		if slices.Contains(o.Formats[:i], id) {
			return fmt.Errorf("an overlap lists format %s twice", id)
		}
		if !scored[id] {
			return fmt.Errorf("overlapping format %s isn't in the profile", id)
		}
	}
	for i, id := range o.Scoring {
		if slices.Contains(o.Scoring[:i], id) {
			return fmt.Errorf("an overlap scores format %s twice", id)
		}
		if !slices.Contains(o.Formats, id) {
			return fmt.Errorf("format %s scores for an overlap it is outside of", id)
		}
	}
	switch {
	case len(o.Scoring) == 0:
		return errors.New("an overlap has none of its formats scoring")
	case o.Reason == "" || o.Basis != BasisSameConditions:
		return errors.New("an overlap needs a basis and a reason")
	}
	return nil
}

// maxDelay is a year, in minutes.
const maxDelay = 365 * 24 * 60

// ValidateLimits checks what a profile in use needs beyond Validate: score
// limits that can be met, and only qualities app has. Guides' templates are
// imported without it, so that an odd one is refused where it is used.
func (s Settings) ValidateLimits(app customformat.App) error {
	if s.MinScore > s.UpgradeUntilScore {
		return fmt.Errorf("the minimum format score (%d) is above the upgrade-until score (%d); lower the first or raise the second", s.MinScore, s.UpgradeUntilScore)
	}
	if s.UpgradesAllowed && s.MinUpgradeScore < 1 {
		return fmt.Errorf("the smallest upgrade is %d points; it must be at least 1, or equal releases would replace each other", s.MinUpgradeScore)
	}
	for _, item := range s.Qualities {
		for _, k := range item.Qualities {
			q, _ := quality.ByKey(k)
			if (app == customformat.Sonarr && !q.InSonarr()) || (app == customformat.Radarr && !q.InRadarr()) {
				return fmt.Errorf("the quality %q doesn't exist in %s, which this profile follows", k, app.Name())
			}
		}
	}
	return nil
}

// Check is everything a profile must meet to be saved. formats must hold
// every format it refers to. It judges the settings in use, after the user's
// edits: a guide's own limits may be odd as long as the edits correct them.
func (p Profile) Check(formats map[uuid.UUID]customformat.Format) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if err := p.Effective().ValidateLimits(p.App); err != nil {
		return err
	}
	if p.Delay.UsenetMinutes > maxDelay || p.Delay.TorrentMinutes > maxDelay {
		return errors.New("the delay can't be longer than a year")
	}
	if !p.Prefer.Valid() {
		return fmt.Errorf("the preferred origin can't be %q", p.Prefer)
	}
	for _, s := range p.Scores {
		f, ok := formats[s.FormatID]
		if !ok {
			return fmt.Errorf("custom format %s doesn't exist", s.FormatID)
		}
		if f.App != p.App {
			return fmt.Errorf("custom format %q is for %s, but this profile is for %s", f.Effective().Name, f.App.Name(), p.App.Name())
		}
		if s.Guide != nil && !f.Origin.IsGuide() {
			return fmt.Errorf("%q is your own format, so it can't have a guide's score", f.Effective().Name)
		}
		for _, v := range []*int{s.Guide, s.User} {
			if v != nil && (*v > math.MaxInt32 || *v < math.MinInt32) {
				return fmt.Errorf("the score of %q is out of range", f.Effective().Name)
			}
		}
	}
	for _, o := range p.Overlaps {
		if !o.ByUser && slices.ContainsFunc(o.Scoring, func(id uuid.UUID) bool { return formats[id].Origin != formats[o.Scoring[0]].Origin }) {
			return errors.New("only formats of one origin score in an overlap unless the user chose otherwise")
		}
	}
	if g := p.GuidesUsed(formats); len(g) > 1 && !p.MixGuides {
		return fmt.Errorf("it would use both %s and %s; keep to one, or turn on mixing guides for this profile", g[0].Name(), g[1].Name())
	}
	for i, g := range p.Groups {
		if !g.Guide.IsGuide() || g.GroupID == "" {
			return errors.New("a format group needs its guide and ID")
		}
		if slices.ContainsFunc(p.Groups[:i], func(o GroupUse) bool { return o.Guide == g.Guide && o.GroupID == g.GroupID }) {
			return fmt.Errorf("the format group %q is used twice", g.GroupID)
		}
	}
	return nil
}

// GuidesUsed are the guides the profile takes anything from: its template,
// its groups and its formats.
func (p Profile) GuidesUsed(formats map[uuid.UUID]customformat.Format) []customformat.Origin {
	var out []customformat.Origin
	for _, g := range customformat.Guides {
		if p.Origin == g || slices.ContainsFunc(p.Groups, func(u GroupUse) bool { return u.Guide == g }) ||
			slices.ContainsFunc(p.Scores, func(s Score) bool { return formats[s.FormatID].Origin == g }) {
			out = append(out, g)
		}
	}
	return out
}

// ScoreOf is the profile's entry for a format, or nil.
func (p Profile) ScoreOf(format uuid.UUID) *Score {
	for i := range p.Scores {
		if p.Scores[i].FormatID == format {
			return &p.Scores[i]
		}
	}
	return nil
}

// SetScore sets the user's score for a format, also to zero. nil clears it:
// the format follows the guide again, or leaves the profile if the guide
// gives it no score.
func (p *Profile) SetScore(format uuid.UUID, score *int) {
	i := slices.IndexFunc(p.Scores, func(s Score) bool { return s.FormatID == format })
	switch {
	case i < 0 && score != nil:
		p.Scores = append(p.Scores, Score{FormatID: format, User: score})
	case i >= 0 && score == nil && p.Scores[i].Guide == nil:
		p.Scores = slices.Delete(p.Scores, i, i+1)
	case i >= 0:
		p.Scores[i].User = score
		p.Scores[i].WizardQuestion = ""
	}
}

// SetWizardScore sets an override owned by one wizard question. It cannot
// take ownership of manual/legacy overrides or another question's score.
// A manual SetScore call deliberately clears ownership, even at the same value.
func (p *Profile) SetWizardScore(format uuid.UUID, question string, score int) error {
	if strings.TrimSpace(question) == "" || strings.TrimSpace(question) != question {
		return errors.New("a wizard score needs a question ID")
	}
	if old := p.ScoreOf(format); old != nil && old.User != nil && old.WizardQuestion != question {
		return errors.New("the score is already owned by the user or another question")
	}
	p.SetScore(format, &score)
	p.ScoreOf(format).WizardQuestion = question
	return nil
}

// ClearWizardScores clears only scores demonstrably owned by this question.
// Unanswered questions, manual scores, and guide scores are untouched.
func (p *Profile) ClearWizardScores(question string) {
	if question == "" {
		return
	}
	var ids []uuid.UUID
	for _, score := range p.Scores {
		if score.WizardQuestion == question {
			ids = append(ids, score.FormatID)
		}
	}
	for _, id := range ids {
		p.SetScore(id, nil)
	}
}

// Choose records which of these overlapping formats score, replacing earlier
// choices about any of them. No scoring formats clears those choices.
func (p *Profile) Choose(formats, scoring []uuid.UUID) {
	p.Choices = slices.DeleteFunc(slices.Clone(p.Choices), func(c Choice) bool {
		return slices.ContainsFunc(c.Formats, func(id uuid.UUID) bool { return slices.Contains(formats, id) })
	})
	if len(scoring) > 0 {
		p.Choices = append(p.Choices, Choice{Formats: slices.Clone(formats), Scoring: slices.Clone(scoring)})
	}
}

// Clone returns a copy that shares nothing with p.
func (p Profile) Clone() Profile {
	b, err := json.Marshal(p)
	if err == nil {
		var c Profile
		if err = json.Unmarshal(b, &c); err == nil {
			return c
		}
	}
	panic("profile: " + err.Error()) // plain data always encodes
}
