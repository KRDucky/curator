package recommend

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// Input is a point-in-time view of accepted (not merely downloaded) guide
// content and stored formats. Draft is Service.Draft for Select's template;
// Current replaces Draft on a rerun. The caller owns loading/saving and must
// Refresh and show any changes before Create or Replace (see M5.5 handoff).
type Input struct {
	DefaultGuide customformat.Origin
	Accepted     []guide.Snapshot
	Formats      []customformat.Format
	Draft        *profile.Profile
	Current      *profile.Profile
}

// Preview applies explicit answers to a clone. Neither the guide layer nor
// unrelated user choices are changed. A conflict means do not save the result.
func Preview(prefs Preferences, in Input) (Recommendation, error) {
	sel, err := Select(prefs, in.DefaultGuide, in.Accepted, in.Current)
	if err != nil {
		return Recommendation{}, err
	}
	r := Recommendation{Guide: sel.Guide, Conflicts: sel.Conflicts}
	if len(r.Conflicts) > 0 {
		return r, nil
	}
	base := in.Current
	if base == nil {
		base = in.Draft
		if base == nil || base.ID != uuid.Nil || base.Origin != sel.Guide || base.GuideID != sel.TemplateID || base.MixGuides {
			return r, fmt.Errorf("supply an unsaved, unmixed draft of the selected %s template %q", sel.Guide.Name(), sel.TemplateID)
		}
	}
	r.Profile = base.Clone()
	if r.Profile.App != customformat.AppFor(prefs.Library) {
		return r, fmt.Errorf("draft belongs to the wrong app")
	}
	if r.Profile.Prefer == "" {
		r.Profile.Prefer = sel.Guide
	}
	b := builder{r: &r, prefs: prefs, accepted: in.Accepted, formats: make(map[uuid.UUID]customformat.Format), changed: make(map[uuid.UUID]string)}
	for _, f := range in.Formats {
		if f.App != r.Profile.App {
			continue
		}
		if f.ID == uuid.Nil {
			return r, fmt.Errorf("format %q has no stored ID", f.Effective().Name)
		}
		if _, dup := b.formats[f.ID]; dup {
			return r, fmt.Errorf("format ID %s is supplied twice", f.ID)
		}
		b.formats[f.ID] = f
	}
	// Never introduce the other guide, even in a pre-existing mixed profile.
	for _, g := range r.Profile.GuidesUsed(b.formats) {
		if g != sel.Guide && (in.Current == nil || !r.Profile.MixGuides) {
			b.problem(nil, "The base profile uses a different guide; create a separate profile rather than switching or mixing.")
		}
	}

	b.reason(Subject{Setting: "guide"}, sel.Guide, "", "Use the selected guide's accepted content; other guides are alternatives, not additional score sources.")
	if in.Current == nil {
		b.reason(Subject{Setting: "guide_id"}, sel.Guide, "", fmt.Sprintf("Start from accepted template %q.", base.Name))
	}
	// Retire only wizard-owned overrides for explicitly answered questions.
	// Unanswered questions and manual/legacy overrides retain their values.
	for _, q := range Questions() {
		if prefs.answer(q.ID) != "" {
			r.Profile.ClearWizardScores(q.ID)
		}
	}
	b.qualities()
	b.checkTemplateConstraints()
	b.answers()
	b.recheckOwnedBlocks()
	b.finishScores()
	b.checkManualRoleScores()
	b.finishSettings()
	r.Profile.Overlaps = profile.DetectOverlaps(r.Profile, b.formats)
	for _, o := range r.Profile.Overlaps {
		for _, id := range o.Formats {
			if q, changed := b.changed[id]; changed && !slices.Contains(o.Scoring, id) {
				b.problem([]string{q}, "An existing overlap decision suppresses "+b.formats[id].Effective().Name+"; review the overlap rather than silently changing your choice.")
			}
		}
	}
	if r.Profile.Guide == "" {
		if slices.Contains(r.Profile.GuidesUsed(b.formats), sel.Guide) {
			r.Profile.Guide = sel.Guide
		}
	}
	if err := r.Profile.Check(b.formats); err != nil {
		b.problem(nil, "The preview cannot be saved: "+err.Error())
	}
	slices.SortFunc(r.Profile.Scores, func(a, b profile.Score) int { return strings.Compare(a.FormatID.String(), b.FormatID.String()) })
	for _, s := range r.Profile.Scores {
		f, ok := b.formats[s.FormatID]
		if !ok {
			continue // Check reports the missing definition.
		}
		// The JSON round trip also isolates nested slices from the caller.
		var copy customformat.Format
		raw, err := json.Marshal(f)
		if err != nil {
			return r, err
		}
		if err = json.Unmarshal(raw, &copy); err != nil {
			return r, err
		}
		r.Formats = append(r.Formats, copy)
		if _, changed := b.changed[s.FormatID]; !changed {
			origin := f.Origin
			if s.User != nil {
				origin = customformat.User
			}
			if s.WizardQuestion != "" {
				b.reason(Subject{FormatID: &s.FormatID}, origin, s.WizardQuestion, fmt.Sprintf("Keep the prior wizard score of %d for %s.", s.Value(), f.Effective().Name))
				continue
			}
			b.reason(Subject{FormatID: &s.FormatID}, origin, "", fmt.Sprintf("Keep %s's score of %d.", f.Effective().Name, s.Value()))
		}
	}
	r.Sizes = sizeSet(prefs.Library, r.Profile, in.Accepted)
	if r.Sizes.GuideID != "" {
		b.reason(Subject{Setting: "quality_sizes"}, sel.Guide, "", fmt.Sprintf("Keep the accepted %q quality-size limits.", r.Sizes.Name))
	} else {
		b.reason(Subject{Setting: "quality_sizes"}, sel.Guide, "", "No accepted size set applies; this preview adds no size limits.")
	}
	b.baselineReasons()
	if in.Current != nil {
		r.Changes = Diff(*in.Current, r.Profile)
	}
	return r, nil
}

type builder struct {
	r        *Recommendation
	prefs    Preferences
	accepted []guide.Snapshot
	formats  map[uuid.UUID]customformat.Format
	changed  map[uuid.UUID]string
	blocks   []block
}

type block struct {
	id       uuid.UUID
	question string
}

func (b *builder) problem(q []string, message string) {
	b.r.Conflicts = append(b.r.Conflicts, conflict(q, message))
}

func (b *builder) reason(subject Subject, origin customformat.Origin, q, msg string) {
	b.r.Reasons = append(b.r.Reasons, Reason{Subject: subject, Guide: origin, Question: q, Text: msg})
}

func (b *builder) setting(name, q, msg string) {
	b.reason(Subject{Setting: name}, customformat.User, q, msg)
}

// find identifies a verified role in the selected accepted snapshot, then
// resolves its current stored UUID. No title/name fuzzy matching, other guide
// lookup, or generation of new formats is allowed.
func (b *builder) find(role, question string) (customformat.Format, bool) {
	g, app := b.r.Guide, b.r.Profile.App
	ids := roles[role]
	id := ids.sonarr
	if app == customformat.Radarr {
		id = ids.radarr
	}
	if g == customformat.Dictionarry {
		id = ids.dictionarry
	}
	var candidates []guide.Format
	if s, ok := snapshot(b.accepted, g); ok && id != "" {
		for _, f := range s.Formats {
			if f.App == app && (f.GuideID == id || slices.Contains(f.RenamedFrom, id)) {
				candidates = append(candidates, f)
			}
		}
	}
	if len(candidates) == 1 {
		c := candidates[0]
		var found []customformat.Format
		for _, f := range b.formats {
			if f.Origin == g && f.GuideID == c.GuideID {
				found = append(found, f)
			}
		}
		if len(found) == 1 {
			f := found[0]
			want, wok := customformat.ConditionKey(c.Definition.Conditions)
			got, gok := customformat.ConditionKey(f.Effective().Conditions)
			if wok && gok && want == got && f.Validate() == nil && f.Effective().CheckPatterns() == nil {
				return f, true
			}
			b.problem([]string{question}, fmt.Sprintf("%s's %q has changed or unreadable conditions. Review that format before applying this recommendation.", g.Name(), f.Effective().Name))
			return customformat.Format{}, false
		}
	}
	other := customformat.TRaSH
	if g == other {
		other = customformat.Dictionarry
	}
	b.problem([]string{question}, fmt.Sprintf("%s has no uniquely identified, accepted %s format for %q. Review the guide's content or explicitly choose a new profile using %s; no formats were borrowed.", g.Name(), app.Name(), role, other.Name()))
	return customformat.Format{}, false
}

// prefer and deprioritize set only the targeted user score. Keep a stronger
// score in the requested direction; never change other guide/user scores.
func (b *builder) setRole(q, role string, value int, exact bool) {
	f, ok := b.find(role, q)
	if !ok {
		return
	}
	if old := b.r.Profile.ScoreOf(f.ID); old != nil && value > 0 && old.Guide != nil && old.User == nil && hardGuidePenalty(b.r.Guide, *old.Guide) {
		b.problem([]string{q}, fmt.Sprintf("The selected template explicitly blocks %s (guide score %d). Choose a compatible template or review that penalty yourself.", f.Effective().Name, *old.Guide))
		return
	}
	if old := b.r.Profile.ScoreOf(f.ID); old != nil && !exact {
		if value > 0 {
			value = max(value, old.Value())
		} else {
			value = min(value, old.Value())
		}
	}
	b.setFormat(f, q, value)
}

func (b *builder) setFormat(f customformat.Format, q string, value int) {
	// The wizard can acknowledge a compatible manual value but cannot claim
	// ownership or replace it. Even an equal manual edit stays manual.
	if old := b.r.Profile.ScoreOf(f.ID); old != nil && old.User != nil && old.WizardQuestion != q {
		if old.Value() != value {
			b.problem([]string{q}, fmt.Sprintf("Your existing score for %s is %d, but this answer asks for %d. Review it manually; the wizard will not overwrite it.", f.Effective().Name, old.Value(), value))
		} else {
			b.reason(Subject{FormatID: &f.ID}, customformat.User, q, fmt.Sprintf("Keep your manual score of %d for %s.", value, f.Effective().Name))
			b.changed[f.ID] = q
		}
		return
	}
	if err := b.r.Profile.SetWizardScore(f.ID, q, value); err != nil {
		b.problem([]string{q}, err.Error())
		return
	}
	b.changed[f.ID] = q
	b.reason(Subject{FormatID: &f.ID}, f.Origin, q, fmt.Sprintf("%s: set your score to %d for this answer; the guide's own score stays separate.", f.Effective().Name, value))
}

func (b *builder) blockRole(q, role string) {
	if f, ok := b.find(role, q); ok {
		b.blocks = append(b.blocks, block{f.ID, q})
	}
}

const preference = 1000

func (b *builder) answers() {
	p := b.prefs
	switch p.answer("hdr") {
	case "dv-fallback":
		b.setRole("hdr", "hdr", preference, false)
		b.setRole("hdr", "hdr10plus", preference, false)
		b.setRole("hdr", "dv", preference, false)
		b.blockRole("hdr", "dv-only")
	case "hdr10":
		b.setRole("hdr", "hdr", preference, false)
		b.setRole("hdr", "hdr10plus", preference, false)
		// Do not remove the guide's deliberate Dolby Vision rejection just
		// to make this preference neutral.
		if f, ok := b.find("dv", "hdr"); ok {
			old := b.r.Profile.ScoreOf(f.ID)
			if old == nil || old.Value() >= 0 {
				b.setFormat(f, "hdr", 0)
			}
		}
		b.blockRole("hdr", "dv-only")
	case "sdr":
		b.setRole("hdr", "sdr", preference, false)
		if b.r.Guide == customformat.TRaSH {
			b.setRole("hdr", "sdr-nonweb", preference, false)
		}
		for _, role := range []string{"hdr", "hdr10plus", "dv"} {
			b.setRole("hdr", role, -preference, false)
		}
	}
	switch p.answer("audio") {
	case "atmos":
		for _, role := range []string{"atmos", "dtsx"} {
			b.setRole("audio", role, preference, false)
		}
		// Dictionarry's Atmos already matches lossy and lossless Atmos.
		if b.r.Guide == customformat.TRaSH {
			b.setRole("audio", "atmos-dd", preference, false)
		}
	case "lossless":
		for _, role := range []string{"truehd", "dtshd", "flac"} {
			b.setRole("audio", role, preference, false)
		}
		// TRaSH's TrueHD excludes Atmos, so score that separately.
		if b.r.Guide == customformat.TRaSH {
			b.setRole("audio", "atmos", preference, false)
			b.setRole("audio", "dtsx", preference, false)
		}
	case "standard":
		for _, role := range []string{"atmos", "atmos-dd", "dtsx", "truehd", "dtshd", "flac"} {
			b.setRole("audio", role, -preference, false)
		}
	}
	if lang := p.answer("language"); lang != "" {
		b.editLanguage(lang)
		b.setting("language", "language", "Require the selected language: "+lang+".")
	}
	if p.Library.Anime() && b.r.Profile.Effective().Language == "english" &&
		(p.answer("anime-audio") == "dual" || p.answer("anime-audio") == "dubbed" ||
			p.answer("anime-audio") == "" && p.answer("language") == "english" && b.priorDualOrDub()) {
		b.problem([]string{"language", "anime-audio"}, "English-only language checks reject dual/dubbed names that do not explicitly say English. Choose Any language with the anime-audio preference.")
	}
	switch p.answer("anime-audio") {
	case "dual":
		b.setRole("anime-audio", "dual", preference, false)
		// Dictionarry's DUBBED tag is not proof of dubbed-only, unlike TRaSH.
		if b.r.Guide == customformat.TRaSH {
			b.setRole("anime-audio", "dub", -preference, false)
		}
	case "subbed":
		if b.r.Profile.Effective().Language == "english" {
			b.problem([]string{"language", "anime-audio"}, "English-only audio does not establish original-language subbed anime. Choose original or any language.")
		}
		b.setRole("anime-audio", "dual", 0, true)
		b.setRole("anime-audio", "dub", -preference, false)
		b.setRole("anime-audio", "raw", -preference, false)
	case "dubbed":
		if b.r.Profile.Effective().Language == "original" {
			b.problem([]string{"language", "anime-audio"}, "Requiring original audio can exclude dubbed releases. Choose Any language, or prefer dual audio.")
		}
		b.setRole("anime-audio", "dub", preference, false)
		b.setRole("anime-audio", "dual", preference, false)
	}
	switch p.answer("anime-source") {
	case "official":
		b.setRole("anime-source", "fansub", -preference, false)
	case "fansub":
		b.setRole("anime-source", "fansub", preference, false)
	}
	switch p.answer("codec") {
	case "avoid-av1":
		b.blockRole("codec", "av1")
	case "hevc":
		b.setRole("codec", "hevc", preference, false)
	case "h264":
		b.setRole("codec", "h264", preference, false)
	}
}

// Account for *all* positive scores, including user's and other answers, so
// an acquisition block cannot be canceled out by a particularly good group.
func (b *builder) finishScores() {
	p := &b.r.Profile
	positive := int64(0)
	for _, s := range p.Scores {
		if s.Value() > 0 {
			positive += int64(s.Value())
		}
	}
	for _, x := range b.blocks {
		v := int64(p.Effective().MinScore) - positive - 1
		if v > -1 {
			v = -1
		}
		if v < math.MinInt32 {
			b.problem([]string{x.question}, "The other positive scores are too large for a reliable blocking score; review the profile's score limits.")
			continue
		}
		if s := p.ScoreOf(x.id); s != nil {
			v = min(v, int64(s.Value()))
		}
		b.setFormat(b.formats[x.id], x.question, int(v))
	}
}
