package decision

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

// Engine decides on releases by one set of rules, its patterns compiled. It
// is safe for concurrent use and keeps nothing between decisions.
type Engine struct {
	rules    Rules
	settings profile.Settings
	matchers []*customformat.Matcher
	blocked  map[string][]Blocked // by name and by hash
}

// NewEngine prepares the rules. It refuses ones it can't judge by.
func NewEngine(r Rules) (*Engine, error) {
	e := &Engine{rules: r, settings: r.Profile.Effective(), blocked: map[string][]Blocked{}}
	if err := e.settings.Validate(); err != nil {
		return nil, fmt.Errorf("quality profile %q: %w", r.Profile.EffectiveName(), err)
	}
	have := map[uuid.UUID]bool{}
	for _, f := range r.Formats {
		if f.App != r.Profile.App {
			return nil, fmt.Errorf("custom format %q follows %s, and the profile %s", f.Effective().Name, f.App, r.Profile.App)
		}
		have[f.ID] = true
		e.matchers = append(e.matchers, customformat.NewMatcher(f, r.FixesOff))
	}
	for _, s := range r.Profile.Scores {
		if !have[s.FormatID] {
			return nil, fmt.Errorf("quality profile %q scores custom format %s, which wasn't given", r.Profile.EffectiveName(), s.FormatID)
		}
	}
	for _, b := range r.Blocked {
		for _, k := range blockKeys(b.Name, b.Hash) {
			e.blocked[k] = append(e.blocked[k], b)
		}
	}
	return e, nil
}

// Decide judges one release. It returns an error only for input that can't be
// judged at all; anything wrong with the release itself is in the decision.
func (e *Engine) Decide(in Input) (Decision, error) {
	if err := e.accepts(in); err != nil {
		return Decision{}, fmt.Errorf("decide: %w", err)
	}
	in.Release.Name, in.Release.Indexer, in.Release.Hash = clean(in.Release.Name), clean(in.Release.Indexer), clean(in.Release.Hash)
	r := e.read(in)
	d := Decision{At: in.Now.UTC(), Against: AgainstTitle, Library: in.Library, Want: slices.Clone(in.Want), Notes: slices.Clone(in.Notes), Release: r.trace(in.Release), SizeSet: e.rules.Sizes.Name,
		Profile: ProfileTrace{ID: e.rules.Profile.ID, Name: e.rules.Profile.EffectiveName(), Revision: e.rules.Profile.Revision,
			AssignedBy: e.rules.AssignedBy, Settings: e.settings, Delay: e.rules.Profile.Delay}}
	if in.Title == nil {
		d.Against = AgainstLibrary
	} else {
		d.TitleID, d.Title = in.Title.ID, in.Title.Name
	}

	checks := map[CheckKind]Check{}
	set := func(k CheckKind, o CheckOutcome, reason string) {
		checks[k] = Check{Kind: k, Outcome: o, Reason: reason}
	}

	identity, titleOutcome, why := identify(in, r, e.rules.Anime)
	d.Identity = identity
	set(CheckTitle, titleOutcome, why)
	covered, coverage, outcome, why := e.episodes(in, r, titleOutcome, identity)
	d.Coverage = coverage
	set(CheckEpisodes, outcome, why)
	outcome, why = e.quality(r.quality)
	set(CheckQuality, outcome, why)
	outcome, why = e.language(r, in.Title != nil)
	set(CheckLanguage, outcome, why)
	outcome, why = e.size(in, r, covered, checks[CheckEpisodes].Outcome)
	set(CheckSize, outcome, why)

	score, err := e.score(r.release)
	if err != nil {
		return Decision{}, fmt.Errorf("decide: %w", err)
	}
	d.Formats, d.Score = score.Formats, score.Total
	d.ScoreLow, d.ScoreHigh = bounds(score)
	d.Overlaps = e.overlaps(score)
	outcome, why = e.minScore(d, score)
	set(CheckMinScore, outcome, why)

	if titleOutcome == Failed || checks[CheckEpisodes].Outcome == Failed {
		const not = "Not compared with the files here: the release isn't what was looked for"
		set(CheckUpgrade, Skipped, not)
		set(CheckCutoff, Skipped, not)
	} else {
		files, upgrade, cutoff, err := e.files(in, r, covered, d, score)
		if err != nil {
			return Decision{}, fmt.Errorf("decide: %w", err)
		}
		d.Files, checks[CheckUpgrade], checks[CheckCutoff] = files, upgrade, cutoff
	}
	outcome, why, d.WaitUntil = e.delay(in)
	set(CheckDelay, outcome, why)
	outcome, why = e.neverGrab(in)
	set(CheckNeverGrab, outcome, why)

	for _, k := range CheckKinds {
		d.Checks = append(d.Checks, checks[k])
	}
	d.Verdict, d.Reason = verdict(d)
	if d.Verdict != Waiting {
		d.WaitUntil = nil
	}
	if err := d.Validate(); err != nil {
		return Decision{}, fmt.Errorf("decide: %w", err)
	}
	return d, nil
}

// clean makes text from an indexer fit to store and to match on: it is
// untrusted, may not be valid UTF-8, and may be of any length. A name cut here
// is still too long for the parser, which refuses it.
func clean(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
	if r := []rune(s); len(r) > parser.MaxNameLength+1 {
		s = string(r[:parser.MaxNameLength+1])
	}
	return s
}

// accepts refuses input that would give a verdict about something else.
func (e *Engine) accepts(in Input) error {
	switch {
	case !slices.Contains(metadata.Libraries, in.Library):
		return fmt.Errorf("unknown library %q", in.Library)
	case customformat.AppFor(in.Library) != e.rules.Profile.App:
		return fmt.Errorf("quality profile %q can't be used in the %s library", e.rules.Profile.EffectiveName(), in.Library)
	case in.Now.IsZero():
		return errors.New("no time given")
	case strings.TrimSpace(in.Release.Name) == "":
		return errors.New("the release has no name")
	case in.Release.Size < 0:
		return fmt.Errorf("the release's size is %d", in.Release.Size)
	case in.Title == nil && (len(in.Want) > 0 || len(in.Files) > 0):
		return errors.New("episodes or files given without their title")
	case in.Title == nil:
		return nil
	case in.Title.Library != in.Library || in.Title.Kind != in.Library.Kind():
		return fmt.Errorf("%s is a %s in the %s library, not in %s", in.Title.Name, in.Title.Kind, in.Title.Library, in.Library)
	}
	for _, id := range in.Want {
		if !slices.ContainsFunc(in.Title.Episodes, func(ep library.Episode) bool { return ep.ID == id }) {
			return fmt.Errorf("%s has no episode %s", in.Title.Name, id)
		}
	}
	return nil
}

// verdict settles the outcome from the checks, the most telling first: what a
// release is and whether it's acceptable, then whether it's needed, then when.
func verdict(d Decision) (Verdict, string) {
	v, reason := Grabbed, ""
	for _, step := range []struct {
		v     Verdict
		kinds []CheckKind
	}{
		{Rejected, []CheckKind{CheckTitle, CheckEpisodes, CheckQuality, CheckLanguage, CheckSize, CheckMinScore, CheckNeverGrab}},
		{NotNeeded, []CheckKind{CheckUpgrade, CheckCutoff}},
		{Waiting, []CheckKind{CheckDelay}},
	} {
		for _, c := range d.Checks {
			if reason == "" && c.Outcome.blocks() && slices.Contains(step.kinds, c.Kind) {
				v, reason = step.v, c.Reason
			}
		}
	}
	if reason == "" {
		reason = "Passes every check"
		for _, c := range d.Checks {
			if c.Kind == CheckUpgrade && d.Against == AgainstTitle {
				reason += ". " + c.Reason
			}
		}
	}
	if d.Against == AgainstLibrary {
		reason += fmt.Sprintf(". Only the %s library's rules were tested: the title wasn't checked", d.Library)
	}
	return v, reason
}

// reading is a release name as read, with what the title adds to it.
type reading struct {
	parsed  parser.Release
	unread  error
	release customformat.Release
	quality quality.Quality
	version int
	// stated is false when neither the name nor the indexer has a language.
	stated   bool
	original language.Language // the title's; zero when unknown
}

func (e *Engine) read(in Input) reading {
	return readName(in.Release.Name, in.Release.Size, in.Release.Flags, in.Release.Languages, in)
}

func kindOf(lib metadata.Library) parser.Kind {
	switch lib {
	case metadata.LibraryAnime:
		return parser.Anime
	case metadata.LibraryMovies:
		return parser.Movies
	case metadata.LibraryAnimeMovies:
		return parser.AnimeMovies
	}
	return parser.TV
}

// readName reads a release's or file's name for formats to match on. Without
// a language of its own, a release of a known title is taken to be in the
// title's original language, as Sonarr and Radarr do.
func readName(name string, size int64, flags []customformat.Flag, langs []language.Language, in Input) reading {
	r := reading{}
	r.parsed, r.unread = parser.ParseAt(name, kindOf(in.Library), in.Now)
	r.release = customformat.NewRelease(r.parsed)
	r.release.Size, r.release.Flags = size, flags
	if len(langs) > 0 {
		r.release.Languages = slices.Clone(langs)
	}
	var q quality.Model
	switch p := r.parsed; {
	case p.Episode != nil:
		q = p.Episode.Quality
	case p.Movie != nil:
		q = p.Movie.Quality
	case in.Library.Kind() == metadata.Movie:
		q = quality.ParseMovie(name)
	default:
		q = quality.ParseSeries(name)
	}
	r.quality, r.version = q.Quality, q.Revision.Version
	r.stated = slices.ContainsFunc(r.release.Languages, func(l language.Language) bool { return l != language.Unknown })
	if in.Title != nil {
		r.original = languageOf(in.Title.Info.OriginalLanguage)
		r.release.OriginalLanguage = r.original
		r.release.TitleYear = in.Title.year()
		if !r.stated && !r.original.IsZero() {
			r.release.Languages = []language.Language{r.original}
		}
	}
	return r
}

// languageOf finds a language by its ISO 639-1 code; zero for none.
func languageOf(code string) language.Language {
	if code != "" {
		for _, l := range language.All() {
			if strings.EqualFold(l.ISO6391, code) {
				return l
			}
		}
	}
	return language.Language{}
}

func (t *Title) year() int {
	if t.Year != 0 {
		return t.Year
	}
	return t.Info.Year
}

func (r reading) trace(in Release) ReleaseTrace {
	out := ReleaseTrace{Name: in.Name, Size: in.Size, Protocol: in.Protocol, Indexer: in.Indexer, Hash: in.Hash, Flags: slices.Clone(in.Flags),
		Quality: r.quality.Key, Version: r.version}
	if !in.Published.IsZero() {
		at := in.Published.UTC()
		out.Published = &at
	}
	for _, l := range in.Languages {
		out.Stated = append(out.Stated, l.Key)
	}
	if r.unread != nil {
		out.Unread = r.unread.Error()
	}
	for _, l := range r.release.Languages {
		out.Languages = append(out.Languages, l.Key)
	}
	switch p := r.parsed; {
	case p.Episode != nil:
		i := p.Episode
		out.Year, out.Group, out.Numbers = i.SeriesTitleInfo.Year, i.ReleaseGroup, numbers(i)
	case p.Movie != nil:
		out.Year, out.Group, out.Edition = p.Movie.Year, p.Movie.ReleaseGroup, p.Movie.Edition
	}
	for _, n := range r.titles() {
		out.Titles = append(out.Titles, n.name)
	}
	return out
}

// numbers writes the numbers of a name as it has them.
func numbers(i *parser.EpisodeInfo) string {
	var seasons, out []string
	for _, s := range i.SeasonNumbers {
		seasons = append(seasons, fmt.Sprintf("S%02d", s))
	}
	switch {
	case i.FullSeason:
		return strings.Join(seasons, " ")
	case i.AirDate != "":
		return i.AirDate
	case len(i.EpisodeNumbers) > 0:
		for _, n := range i.EpisodeNumbers {
			out = append(out, fmt.Sprintf("E%02d", n))
		}
		return strings.Join(seasons, "") + strings.Join(out, "")
	}
	for _, n := range i.AbsoluteEpisodeNumbers {
		out = append(out, fmt.Sprint(n))
	}
	return strings.Join(out, " ")
}

// rank is a quality's place in the profile, 0 the best, with its item.
func (e *Engine) rank(key string) (int, profile.QualityItem, bool) {
	for i, it := range e.settings.Qualities {
		if slices.Contains(it.Qualities, key) {
			return i, it, true
		}
	}
	return 0, profile.QualityItem{}, false
}

// itemName is a profile item's name as shown: a single quality is stored
// under its key.
func itemName(it profile.QualityItem) string {
	if q, ok := quality.ByKey(it.Name); ok {
		return q.Name()
	}
	return it.Name
}

func (e *Engine) quality(q quality.Quality) (CheckOutcome, string) {
	_, it, ok := e.rank(q.Key)
	switch {
	case !ok && q.Key == quality.KeyUnknown:
		return Failed, "The name doesn't say what quality it is"
	case !ok:
		return Failed, q.Name() + " isn't in this profile"
	case !it.Allowed && itemName(it) != q.Name():
		return Failed, fmt.Sprintf("%s is in %s, which is turned off in this profile", q.Name(), itemName(it))
	case !it.Allowed:
		return Failed, q.Name() + " is turned off in this profile"
	case itemName(it) != q.Name():
		return Passed, fmt.Sprintf("%s is in %s", q.Name(), itemName(it))
	}
	return Passed, q.Name() + " is allowed"
}

func (e *Engine) language(r reading, titled bool) (CheckOutcome, string) {
	want, _ := language.ByKey(e.settings.Language)
	if want == language.Any || e.settings.Language == "" {
		return Passed, "Any language is accepted"
	}
	var names []string
	for _, l := range r.release.Languages {
		names = append(names, l.Name)
	}
	is := "The release is in " + strings.Join(names, ", ")
	if !r.stated {
		is = "The name states no language"
		if !r.original.IsZero() {
			is += ", so it counts as " + r.original.Name + ", the original"
		}
	}
	asked := want.Name
	if want == language.Original {
		switch {
		case !titled:
			return Skipped, "The profile asks for the original language, which takes a title to know"
		case r.original.IsZero() && !r.stated:
			return Passed, is + ", so it counts as the original"
		case r.original.IsZero():
			return Undecided, is + ", and the title's original language isn't known"
		}
		want, asked = r.original, "the original, "+r.original.Name
	}
	switch {
	case !r.stated && r.original.IsZero() && !titled:
		return Skipped, is + "; without a title Curator can't tell"
	case !r.stated && r.original.IsZero():
		return Undecided, is + ", and the title's original language isn't known"
	case slices.Contains(r.release.Languages, want):
		return Passed, is
	}
	return Failed, fmt.Sprintf("%s; the profile asks for %s", is, asked)
}

func (e *Engine) size(in Input, r reading, covered []library.Episode, episodes CheckOutcome) (CheckOutcome, string) {
	name := r.quality.Name()
	i := slices.IndexFunc(e.rules.Sizes.Sizes, func(s guide.QualitySize) bool { return s.Quality == r.quality.Key })
	if i < 0 || e.rules.Sizes.Sizes[i].Min <= 0 && e.rules.Sizes.Sizes[i].Max <= 0 {
		return Skipped, "There's no size limit for " + name
	}
	if in.Release.Size == 0 {
		return Skipped, "The release's size isn't known"
	}
	if in.Title == nil {
		return Skipped, "The size limits go by running time, which takes a title to know"
	}
	if episodes == Failed || in.Title.Kind == metadata.Series && len(covered) == 0 {
		return Skipped, "The size limits go by running time, and the episodes aren't known"
	}
	minutes := in.Title.Info.Runtime
	if in.Title.Kind == metadata.Series {
		minutes = 0
		for _, ep := range covered {
			run := ep.Runtime
			if run <= 0 {
				run = in.Title.Info.Runtime
			}
			if run <= 0 {
				minutes = 0
				break
			}
			minutes += run
		}
	}
	if minutes <= 0 {
		return Skipped, "The size limits go by running time, which the provider doesn't give"
	}
	const mb = 1 << 20
	lim := e.rules.Sizes.Sizes[i]
	size, lo, hi := float64(in.Release.Size), lim.Min*mb*float64(minutes), lim.Max*mb*float64(minutes)
	of := fmt.Sprintf("for %d minutes of %s", minutes, name)
	switch {
	case size < lo:
		return Failed, fmt.Sprintf("%s is smaller than the least %s, %s", bytesText(size), of, bytesText(lo))
	case lim.Max > 0 && size > hi:
		return Failed, fmt.Sprintf("%s is larger than the most %s, %s", bytesText(size), of, bytesText(hi))
	case lim.Max > 0:
		return Passed, fmt.Sprintf("%s is within %s–%s %s", bytesText(size), bytesText(lo), bytesText(hi), of)
	}
	return Passed, fmt.Sprintf("%s is over %s %s, and there's no upper limit", bytesText(size), bytesText(lo), of)
}

func bytesText(n float64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.2f GiB", n/(1<<30))
	}
	return fmt.Sprintf("%.1f MiB", n/(1<<20))
}

// score matches every format and has the profile add them up.
func (e *Engine) score(r customformat.Release) (profile.ScoreResult, error) {
	results := make([]customformat.MatchResult, len(e.matchers))
	for i, m := range e.matchers {
		results[i] = m.Evaluate(r)
	}
	return e.rules.Profile.Score(results)
}

// bounds are the lowest and highest a score can be, whichever way the formats
// Curator can't decide on would go.
func bounds(s profile.ScoreResult) (low, high int) {
	low, high = s.Total, s.Total
	for _, f := range s.Formats {
		if slices.Contains(s.Undecided, f.FormatID) {
			low += min(f.Score, 0)
			high += max(f.Score, 0)
		}
	}
	return low, high
}

// undecidedText names the formats Curator can't decide on, with their scores.
func undecidedText(ss ...profile.ScoreResult) string {
	var out []string
	for _, s := range ss {
		for _, f := range s.Formats {
			if t := fmt.Sprintf("%q (%d)", f.Name, f.Score); slices.Contains(s.Undecided, f.FormatID) && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return strings.Join(out, ", ")
}

// overlaps are those of the profile that kept a format out of this score.
func (e *Engine) overlaps(s profile.ScoreResult) []OverlapTrace {
	var out []OverlapTrace
	for _, o := range e.rules.Profile.Clone().Overlaps {
		t := OverlapTrace{Overlap: o, Names: make([]string, len(o.Formats))}
		for _, f := range s.Formats {
			if i := slices.Index(o.Formats, f.FormatID); i >= 0 {
				t.Names[i] = f.Name
				if len(f.SuppressedBy) > 0 && f.Outcome != customformat.NotMet {
					t.LeftOut = append(t.LeftOut, f.Name)
				}
			}
		}
		if len(t.LeftOut) > 0 {
			out = append(out, t)
		}
	}
	return out
}

func (e *Engine) minScore(d Decision, s profile.ScoreResult) (CheckOutcome, string) {
	least := e.settings.MinScore
	outcome, reason := Passed, fmt.Sprintf("%d reaches the minimum of %d", s.Total, least)
	switch {
	case d.ScoreHigh < least:
		outcome, reason = Failed, fmt.Sprintf("%d is below the minimum of %d", s.Total, least)
		var bad []string
		for _, f := range s.Formats {
			if f.Counted && f.Score < 0 {
				bad = append(bad, fmt.Sprintf("%q (%d)", f.Name, f.Score))
			}
		}
		if len(bad) > 0 {
			reason += ", because of " + strings.Join(bad, ", ")
		}
	case d.ScoreLow < least:
		outcome = Undecided
		reason = fmt.Sprintf("Curator can't tell whether the release matches %s, and whether its score reaches %d depends on it", undecidedText(s), least)
	case len(s.Undecided) > 0:
		reason += fmt.Sprintf(", also if it matches %s, which Curator can't tell", undecidedText(s))
	}
	for _, o := range d.Overlaps {
		for _, f := range s.Formats {
			if o.ByUser && f.Score < 0 && slices.Contains(o.LeftOut, f.Name) && slices.Contains(o.Formats, f.FormatID) {
				reason += fmt.Sprintf("; by your choice for overlapping formats, %q (%d) doesn't count", f.Name, f.Score)
			}
		}
	}
	return outcome, reason
}

func (e *Engine) delay(in Input) (CheckOutcome, string, *time.Time) {
	d := e.rules.Profile.Delay
	if d.UsenetMinutes <= 0 && d.TorrentMinutes <= 0 {
		return Passed, "The profile has no delay", nil
	}
	minutes := 0
	switch in.Release.Protocol {
	case profile.Usenet:
		minutes = d.UsenetMinutes
	case profile.Torrent:
		minutes = d.TorrentMinutes
	default:
		return Skipped, "The delay depends on whether it's usenet or a torrent, which isn't known", nil
	}
	preferred := ""
	if d.Prefer != "" {
		preferred = fmt.Sprintf("; %s is preferred", d.Prefer)
	}
	if minutes <= 0 {
		return Passed, fmt.Sprintf("There's no delay for %s%s", in.Release.Protocol, preferred), nil
	}
	if in.Release.Published.IsZero() {
		return Skipped, "The delay counts from when the release was posted, which isn't known", nil
	}
	until := in.Release.Published.UTC().Add(time.Duration(minutes) * time.Minute)
	if in.Now.Before(until) {
		return Failed, fmt.Sprintf("Waits %d minutes for something better, until %s%s", minutes, until.Format("2006-01-02 15:04 MST"), preferred), &until
	}
	return Passed, fmt.Sprintf("The delay of %d minutes is over%s", minutes, preferred), nil
}

// blockKeys are what a "Never grab" entry is found by.
func blockKeys(name, hash string) []string {
	var out []string
	if k := library.MatchKey(name); k != "" {
		out = append(out, "name:"+k)
	}
	if hash != "" {
		out = append(out, "hash:"+strings.ToLower(hash))
	}
	return out
}

func (e *Engine) neverGrab(in Input) (CheckOutcome, string) {
	for _, k := range blockKeys(in.Release.Name, in.Release.Hash) {
		for _, b := range e.blocked[k] {
			if b.TitleID != uuid.Nil && (in.Title == nil || b.TitleID != in.Title.ID) {
				continue
			}
			why := "you said never to grab this release"
			if b.By == BlockedByFailure {
				why = "an earlier download of this release failed"
			}
			if b.Reason != "" {
				why += " (" + b.Reason + ")"
			}
			return Failed, "On the Never grab list: " + why
		}
	}
	return Passed, "It isn't on the Never grab list"
}

// Refused is an override Curator won't make, with the reason to show.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// Overrule turns a decision into the user's Override of it. Only the user's
// own rules can be set aside, never what the release is: that has to have
// been checked, and right.
func Overrule(d Decision, reason string, now time.Time) (Decision, error) {
	reason = strings.TrimSpace(reason)
	var aside []CheckKind
	passed := map[CheckKind]bool{}
	for _, c := range d.Checks {
		passed[c.Kind] = c.Outcome == Passed
		if c.Outcome.blocks() && !c.Kind.Overridable() {
			return Decision{}, &Refused{fmt.Sprintf("This can't be overridden, because the release's %s: %s",
				map[CheckKind]string{CheckTitle: "title doesn't match", CheckEpisodes: "episodes don't match"}[c.Kind], c.Reason)}
		}
		if c.Outcome.blocks() {
			aside = append(aside, c.Kind)
		}
	}
	switch {
	case d.Against != AgainstTitle || d.TitleID == uuid.Nil || !passed[CheckTitle]:
		return Decision{}, &Refused{"This can't be overridden, because the release wasn't matched to a title"}
	case d.Verdict == Override:
		return Decision{}, &Refused{"This was overridden already"}
	case len(aside) == 0:
		return Decision{}, &Refused{"There's nothing to override: no check stopped this release"}
	case reason == "":
		return Decision{}, &Refused{"An override needs a reason"}
	case now.IsZero():
		return Decision{}, errors.New("override: no time given")
	}
	o := d
	o.Overridden = &Overridden{Reason: reason, At: now.UTC(), Verdict: d.Verdict, Why: d.Reason, Checks: aside}
	o.Verdict, o.Reason, o.WaitUntil = Override, "You chose to grab it anyway: "+reason, nil
	return o, o.Validate()
}
