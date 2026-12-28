package decision

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// releaseTitle is a title a release name gives, and the year it states beside
// it; 0 when the year is part of the title or absent.
type releaseTitle struct {
	name string
	year int
}

func (r reading) titles() []releaseTitle {
	var out []releaseTitle
	add := func(name string, year int) {
		t := releaseTitle{name, year}
		if library.MatchKey(name) != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	switch p := r.parsed; {
	case p.Episode != nil:
		i := p.Episode.SeriesTitleInfo
		// "Doctor Who 2005" may be the name itself, or a name and its year.
		add(i.Title, 0)
		if i.Year != 0 {
			add(i.TitleWithoutYear, i.Year)
		}
		for _, a := range i.AllTitles {
			add(a, i.Year)
		}
	case p.Movie != nil:
		for _, a := range p.Movie.MovieTitles {
			add(a, p.Movie.Year)
		}
	}
	return out
}

// titleName is one of the names a title goes by.
type titleName struct {
	name string
	kind NameKind
}

func (t *Title) names() []titleName {
	out := []titleName{{t.Name, NameMain}, {t.Info.OriginalName, NameNative}, {t.Info.Name, NameEnglish}}
	for _, a := range t.Info.Aliases {
		k := NameAlias
		switch {
		case a.Type == metadata.AltRomaji:
			k = NameRomaji
		case a.Type == metadata.AltNative:
			k = NameNative
		case a.Type == metadata.AltTranslation && a.Language == "en":
			k = NameEnglish
		}
		out = append(out, titleName{a.Name, k})
	}
	return slices.DeleteFunc(out, func(n titleName) bool { return library.MatchKey(n.name) == "" })
}

func (n titleName) text() string {
	switch n.kind {
	case NameEnglish:
		return fmt.Sprintf("the English title %q", n.name)
	case NameRomaji:
		return fmt.Sprintf("the romaji title %q", n.name)
	case NameNative:
		return fmt.Sprintf("the native title %q", n.name)
	case NameAlias:
		return fmt.Sprintf("the alias %q", n.name)
	}
	return fmt.Sprintf("the title %q", n.name)
}

// identify compares a release with the title, by the provider IDs it states
// and by its name. One conflicting ID rejects it, whatever its name says, and
// so does a name or year that is another title's, whatever its IDs say.
//
// An ID tagged in the name is the releaser's word for what it is. One that
// only the indexer gives often just repeats what was asked for, whatever was
// found. So it can speak against a release, never for it.
func identify(in Input, r reading, anime *animelists.Index) (IdentityTrace, CheckOutcome, string) {
	if in.Title == nil {
		ids := idsOf(in.Release)
		for i := range ids {
			if ids[i].Finding == "" {
				ids[i].Finding, ids[i].Reason = IDUnknown, "There's no title to compare it with"
			}
		}
		return IdentityTrace{IDs: ids}, Skipped, "No title was given to compare with"
	}
	t, out := in.Title, IdentityTrace{}
	conflict, tagged, listed := "", "", ""
	for _, id := range idsOf(in.Release) {
		if id.Finding == "" {
			id.Finding, id.Reason = t.finding(metadata.ID{Provider: id.Provider, Value: id.Value}, anime)
		}
		text := fmt.Sprintf("%s ID %s", id.Provider.Name(), id.Value)
		switch {
		case id.Finding == IDConflicts && conflict == "":
			conflict = id.Reason
		case id.Finding == IDMatches && id.From == fromName && tagged == "":
			tagged = text
		case id.Finding == IDMatches && id.From != fromName && listed == "":
			listed = text
		}
		out.IDs = append(out.IDs, id)
	}
	given := r.titles()
	matched, year, yearless, near := t.byName(given)
	if matched != nil {
		out.Name, out.NameKind = matched.name, matched.kind
	}
	fail := func(format string, args ...any) (IdentityTrace, CheckOutcome, string) {
		return out, Failed, fmt.Sprintf(format, args...)
	}
	switch {
	case conflict != "":
		return fail("%s", conflict)
	case r.unread != nil && tagged == "":
		return fail("The name can't be read: %s", r.unread)
	case matched == nil && near != nil:
		return fail("The name says %d, and %s is from %d", year, t.Name, t.year())
	case matched == nil && tagged != "":
		if o := t.otherNamed(given); o != "" {
			return fail("The name is that of %s, although it's tagged with the %s of %s", o, tagged, t.Name)
		}
		if y := t.wrongYear(given); y != 0 {
			return fail("The name says %d, and %s is from %d, although it's tagged with its %s", y, t.Name, t.year(), tagged)
		}
	case matched == nil:
		name := "no title"
		if len(given) > 0 {
			name = fmt.Sprintf("%q", given[0].name)
		}
		if listed != "" {
			return fail("The name has %s, which isn't a known name of %s. The indexer gives its %s, but indexers often repeat the ID they were asked for", name, t.Name, listed)
		}
		return fail("The name has %s, which isn't a known name of %s", name, t.Name)
	case yearless && tagged == "":
		for _, o := range t.Others {
			if o.ID == t.ID || o.ItemID == t.ItemID || o.Kind != t.Kind || library.MatchKey(o.Name) != library.MatchKey(matched.name) {
				continue
			}
			which := o.Name
			if o.Year != 0 {
				which = fmt.Sprintf("%s (%d)", o.Name, o.Year)
			}
			return fail("The library also has %s, and the name has no year or ID to tell them apart", which)
		}
	}
	out.Verified = tagged != ""
	switch {
	case matched == nil && len(given) == 0:
		return out, Passed, "Matched by " + tagged
	case matched == nil:
		return out, Passed, fmt.Sprintf("Matched by %s; the name has %q, which isn't one of the title's known names", tagged, given[0].name)
	case tagged != "":
		return out, Passed, fmt.Sprintf("Matches %s, confirmed by %s", matched.text(), tagged)
	case listed != "":
		return out, Passed, fmt.Sprintf("Matches %s; the indexer gives its %s too", matched.text(), listed)
	}
	return out, Passed, "Matches " + matched.text()
}

// years are those the title is known to be from.
func (t *Title) years() []int {
	return slices.DeleteFunc([]int{t.Year, t.Info.Year}, func(y int) bool { return y == 0 })
}

// wrongYear is a year that a name states and the title isn't from, or 0.
func (t *Title) wrongYear(given []releaseTitle) int {
	for _, g := range given {
		if known := t.years(); g.year != 0 && len(known) > 0 && !slices.Contains(known, g.year) {
			return g.year
		}
	}
	return 0
}

// byName finds the title's name a release goes by. yearless means the release
// states no year beside it. With no match, near is a name that fits apart from
// the year stated.
func (t *Title) byName(given []releaseTitle) (matched *titleName, year int, yearless bool, near *titleName) {
	for _, n := range t.names() {
		for _, g := range given {
			if library.MatchKey(n.name) != library.MatchKey(g.name) {
				continue
			}
			known := t.years()
			if g.year == 0 || len(known) == 0 || slices.Contains(known, g.year) {
				return &n, g.year, g.year == 0, nil
			}
			if near == nil {
				near, year = &n, g.year
			}
		}
	}
	return nil, year, false, near
}

// otherNamed finds another title of the library that goes by a name given.
func (t *Title) otherNamed(given []releaseTitle) string {
	for _, o := range t.Others {
		for _, g := range given {
			if o.ID != t.ID && o.ItemID != t.ItemID && o.Kind == t.Kind && library.MatchKey(o.Name) == library.MatchKey(g.name) &&
				(g.year == 0 || o.Year == 0 || g.year == o.Year) {
				return o.Name
			}
		}
	}
	return ""
}

// idsOf lists the provider IDs a release states, each once. Finding is left
// for the comparison, except for one that can't be an ID.
func idsOf(r Release) []IDTrace {
	var out []IDTrace
	add := func(id metadata.ID, from string) {
		t := IDTrace{Provider: id.Provider, Value: id.Value, From: from}
		if err := id.Check(); err != nil {
			t = IDTrace{Provider: metadata.Provider(clean(string(id.Provider))), Value: clean(id.Value), From: from,
				Finding: IDUnknown, Reason: "It doesn't count: " + clean(err.Error())}
		}
		if !slices.ContainsFunc(out, func(o IDTrace) bool { return o.Provider == t.Provider && o.Value == t.Value }) {
			out = append(out, t)
		}
	}
	for _, id := range library.ReleaseIDs(r.Name) {
		add(id, fromName)
	}
	for _, id := range r.IDs {
		add(id, fromIndexer)
	}
	return out
}

// finding says whether an ID is the title's. It goes by the title's verified
// IDs, its episodes' own, the other titles Curator knows, and the anime lists.
func (t *Title) finding(id metadata.ID, anime *animelists.Index) (IDFinding, string) {
	tag := fmt.Sprintf("%s-%s", id.Provider, id.Value)
	if slices.Contains(t.IDs, id) {
		return IDMatches, fmt.Sprintf("%s is %s", tag, t.Name)
	}
	if ep, ok := t.episode(id); ok {
		return IDMatches, fmt.Sprintf("%s is its episode %s", tag, ep.Code())
	}
	if slices.Contains(t.Removed, id) {
		return IDConflicts, fmt.Sprintf("%s was removed from %s, so it's another title's", tag, t.Name)
	}
	for _, o := range t.Owners {
		if o.ID == id {
			return IDConflicts, fmt.Sprintf("%s is %s, not %s", tag, o.Name, t.Name)
		}
	}
	other, ours := t.inLists(id, anime)
	if other != "" {
		return IDConflicts, fmt.Sprintf("%s is %s, not %s", tag, other, t.Name)
	}
	// Where a title has one ID, a different one is another title's, also if
	// the lists link it to this one some other way.
	if have, ok := t.only(id.Provider); ok {
		return IDConflicts, fmt.Sprintf("%s isn't %s, which is %s-%s", tag, t.Name, have.Provider, have.Value)
	}
	if ours {
		return IDMatches, fmt.Sprintf("%s is part of %s in the anime lists", tag, t.Name)
	}
	return IDUnknown, fmt.Sprintf("Curator can't tell whose %s is", tag)
}

// only is the title's ID at a provider that has one per title.
func (t *Title) only(p metadata.Provider) (metadata.ID, bool) {
	i := slices.IndexFunc(t.IDs, func(id metadata.ID) bool { return id.Provider == p })
	if i < 0 || !p.OnePerTitle(t.Kind) {
		return metadata.ID{}, false
	}
	return t.IDs[i], true
}

// inLists looks an ID up in the anime lists. Every entry that has the ID
// counts, in any order: one that is another title's gives that title's name in
// other, and otherwise one that is this title's sets ours. Several seasons or
// cours of one series are all that series'.
func (t *Title) inLists(id metadata.ID, anime *animelists.Index) (other string, ours bool) {
	if anime == nil {
		return "", false
	}
	for _, m := range anime.Lookup(t.Kind, id) {
		ids := m.IDs
		if t.Kind == metadata.Movie {
			// An entry's TVDB and TMDB IDs are those of the series around it.
			ids = slices.DeleteFunc(slices.Clone(ids), func(i metadata.ID) bool { return i.Provider == metadata.TVDB || i.Provider == metadata.TMDB })
			ids = append(ids, m.TMDBMovies...)
		}
		switch is, not := t.compare(ids); {
		case not != metadata.ID{} && other == "":
			if other = m.Name; other == "" {
				other = fmt.Sprintf("%s-%s", not.Provider, not.Value)
			}
		case is:
			ours = true
		}
	}
	return other, ours && other == ""
}

// compare says whether the IDs of one anime entry are the title's: is, or not
// with an ID that shows it. The provider that numbers the title's episodes
// decides if the entry has its ID, since others divide a series differently:
// IMDb often lists a later season apart. Without it, one that disagrees is
// enough.
func (t *Title) compare(ids []metadata.ID) (is bool, not metadata.ID) {
	at := func(p metadata.Provider) (same bool, other metadata.ID) {
		have, ok := t.only(p)
		if !ok {
			return false, metadata.ID{}
		}
		for _, i := range ids {
			if i == have {
				return true, metadata.ID{}
			}
			if i.Provider == p && other == (metadata.ID{}) {
				other = i
			}
		}
		return false, other
	}
	if same, other := at(t.SourceProvider); same || other != (metadata.ID{}) {
		return same, other
	}
	for _, i := range ids {
		if _, other := at(i.Provider); other != (metadata.ID{}) {
			return false, other
		}
		is = is || slices.Contains(t.IDs, i)
	}
	return is, metadata.ID{}
}

// otherSeason compares the episodes a release holds by its numbers with the
// part of the series its anime IDs are for, and says how they contradict each
// other, if they do. AniDB, AniList, MyAnimeList and Kitsu have an ID for each
// season or cour. Every one stated has to have some of the episodes, and
// between them they need all.
func (t *Title) otherSeason(ids []IDTrace, placed []uuid.UUID, anime *animelists.Index) string {
	if anime == nil || t.Ordering != "" { // the lists follow the provider's own order
		return ""
	}
	left, first := slices.Clone(placed), ""
	for _, i := range ids {
		if i.Finding != IDMatches || i.Provider.OnePerTitle(t.Kind) {
			continue
		}
		tag, any, sure := fmt.Sprintf("%s-%s", i.Provider, i.Value), false, false
		for _, ep := range t.Episodes {
			if !slices.Contains(placed, ep.ID) {
				continue
			}
			has, known := anime.Holds(metadata.ID{Provider: i.Provider, Value: i.Value}, t.Source(), animelists.Slot{Season: ep.Season, Number: ep.Number, Absolute: ep.Absolute})
			any, sure = any || has || !known, sure || known
			if has || !known {
				left = slices.DeleteFunc(left, func(id uuid.UUID) bool { return id == ep.ID })
			}
		}
		if !any {
			return fmt.Sprintf("%s is another part of %s, which doesn't have %s", tag, t.Name, codes(t.refs(placed)))
		}
		if sure && first == "" {
			first = tag
		}
	}
	if first != "" && len(left) > 0 {
		return fmt.Sprintf("%s is only part of that: it doesn't have %s", first, codes(t.refs(left)))
	}
	return ""
}

// episode finds the episode an ID names: by the provider's own episode ID, or
// by the film a special is linked to.
func (t *Title) episode(id metadata.ID) (library.Episode, bool) {
	for _, ep := range t.Episodes {
		if id.Provider == t.SourceProvider && ep.SourceID != "" && ep.SourceID == id.Value {
			return ep, true
		}
		for _, f := range t.Films {
			if f.Linked && f.EpisodeID == ep.ID && f.Film() == id {
				return ep, true
			}
		}
	}
	return library.Episode{}, false
}

var seasonEpisode = regexp.MustCompile(`(?i)\bS\d{1,3}[ ._-]?E\d{1,4}\b`)

// packGrace is how soon before its last episode airs a season pack may be out,
// as in Sonarr.
const packGrace = 24 * time.Hour

// episodes finds what the release holds, and compares it with what's wanted.
func (e *Engine) episodes(in Input, r reading, title CheckOutcome, id IdentityTrace) ([]library.Episode, *Coverage, CheckOutcome, string) {
	if in.Library.Kind() == metadata.Movie {
		if m := seasonEpisode.FindString(in.Release.Name); m != "" {
			return nil, nil, Failed, fmt.Sprintf("The name has the episode number %s, and this library holds movies", m)
		}
		return nil, nil, Skipped, "A movie has no episodes"
	}
	switch {
	case in.Title == nil:
		return nil, nil, Skipped, "Without a title there are no episodes to compare with"
	case title == Failed:
		return nil, nil, Skipped, "Not compared: it's another title's release"
	case r.unread != nil:
		return nil, &Coverage{}, Failed, "The name can't be read, so Curator can't tell which episodes it has"
	}
	t := in.Title
	at := library.PlaceRelease(t.Title, t.Episodes, r.parsed, e.rules.Anime, in.Now.Add(packGrace))
	c := &Coverage{How: at.How, Pack: at.Pack, Episodes: t.refs(at.Episodes), Unlisted: at.Unlisted, Unaired: t.refs(at.Unaired)}
	c.Missing = t.refs(slices.DeleteFunc(slices.Clone(in.Want), func(w uuid.UUID) bool { return slices.Contains(at.Episodes, w) }))
	if at.Problem != "" {
		return nil, c, Failed, "Curator can't tell which episodes it has: " + at.Problem
	}
	if info := r.parsed.Episode; at.Pack && len(info.SeasonNumbers) > 1 {
		return nil, c, Failed, "It holds several seasons, which Curator doesn't grab as one release"
	}
	if len(c.Unaired) > 0 {
		return nil, c, Failed, fmt.Sprintf("It says it's the whole season, and %s hasn't aired yet", codes(c.Unaired))
	}
	for _, i := range id.IDs {
		if ep, ok := t.episode(metadata.ID{Provider: i.Provider, Value: i.Value}); ok && !slices.Contains(at.Episodes, ep.ID) {
			return nil, c, Failed, fmt.Sprintf("%s-%s is %s, and the name says %s", i.Provider, i.Value, ep.Code(), codes(c.Episodes))
		}
	}
	if why := t.otherSeason(id.IDs, at.Episodes, e.rules.Anime); why != "" {
		return nil, c, Failed, fmt.Sprintf("The name says %s, and %s", codes(c.Episodes), why)
	}
	if len(in.Want) > 0 && len(c.Missing) == len(in.Want) {
		return nil, c, Failed, fmt.Sprintf("It has %s, and %s was looked for", codes(c.Episodes), codes(c.Missing))
	}
	var eps []library.Episode
	for _, ep := range t.Episodes {
		if slices.Contains(at.Episodes, ep.ID) {
			eps = append(eps, ep)
		}
	}
	reason := fmt.Sprintf("It has %s, %s", codes(c.Episodes), at.How)
	if len(c.Missing) > 0 {
		reason += fmt.Sprintf("; %s was looked for too, and isn't in it", codes(c.Missing))
	}
	if len(c.Unlisted) > 0 {
		reason += fmt.Sprintf("; %s isn't listed at %s", strings.Join(c.Unlisted, ", "), t.SourceProvider.Name())
	}
	return eps, c, Passed, reason
}

func (t *Title) refs(ids []uuid.UUID) []EpisodeRef {
	var out []EpisodeRef
	for _, id := range ids {
		for _, ep := range t.Episodes {
			if ep.ID == id {
				out = append(out, EpisodeRef{ID: ep.ID, Code: ep.Code(), Name: ep.Name})
			}
		}
	}
	return out
}

// codes writes a list of episodes, a long one by its ends.
func codes(eps []EpisodeRef) string {
	var out []string
	for _, ep := range eps {
		out = append(out, ep.Code)
	}
	if n := len(out); n > 4 {
		return fmt.Sprintf("%s to %s (%d episodes)", out[0], out[n-1], n)
	}
	return strings.Join(out, ", ")
}

// Where a release's provider ID was stated (IDTrace.From).
const (
	fromName    = "name"
	fromIndexer = "indexer"
)
