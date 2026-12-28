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
// and by its name. One conflicting ID rejects it, whatever its name says.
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
	conflict, verifiedBy, tagged := "", "", false
	for _, id := range idsOf(in.Release) {
		if id.Finding == "" {
			id.Finding, id.Reason = t.finding(metadata.ID{Provider: id.Provider, Value: id.Value}, anime)
		}
		switch {
		case id.Finding == IDConflicts && conflict == "":
			conflict = id.Reason
		case id.Finding == IDMatches && verifiedBy == "":
			// The IDs in the name come first.
			verifiedBy, tagged = fmt.Sprintf("%s ID %s", id.Provider.Name(), id.Value), id.From == fromName
		}
		out.IDs = append(out.IDs, id)
	}
	out.Verified = verifiedBy != "" && conflict == ""

	matched, year, yearless, near := t.byName(r.titles())
	if matched != nil {
		out.Name, out.NameKind = matched.name, matched.kind
	}
	if conflict != "" {
		return out, Failed, conflict
	}
	if r.unread != nil {
		if tagged {
			return out, Passed, "Matched by " + verifiedBy
		}
		out.Verified = false
		return out, Failed, fmt.Sprintf("The name can't be read: %s", r.unread)
	}
	given := "no title"
	if ts := r.titles(); len(ts) > 0 {
		given = fmt.Sprintf("%q", ts[0].name)
	}
	switch {
	case out.Verified && matched != nil:
		return out, Passed, fmt.Sprintf("Matches %s, confirmed by %s", matched.text(), verifiedBy)
	case out.Verified:
		// An indexer often repeats the ID it was asked for beside whatever it
		// found.
		if o := t.otherNamed(r.titles()); o != "" {
			out.Verified = false
			return out, Failed, fmt.Sprintf("The name is that of %s, although it's listed with the %s of %s", o, verifiedBy, t.Name)
		}
		return out, Passed, fmt.Sprintf("Matched by %s; the name has %s, which isn't one of the title's known names", verifiedBy, given)
	case matched == nil && near != nil:
		return out, Failed, fmt.Sprintf("The name says %d, and %s is from %d", year, t.Name, t.year())
	case matched == nil:
		return out, Failed, fmt.Sprintf("The name has %s, which isn't a known name of %s", given, t.Name)
	}
	if yearless {
		for _, o := range t.Others {
			if o.ID == t.ID || o.ItemID == t.ItemID || o.Kind != t.Kind || library.MatchKey(o.Name) != library.MatchKey(matched.name) {
				continue
			}
			which := o.Name
			if o.Year != 0 {
				which = fmt.Sprintf("%s (%d)", o.Name, o.Year)
			}
			return out, Failed, fmt.Sprintf("The library also has %s, and the name has no year or ID to tell them apart", which)
		}
	}
	return out, Passed, "Matches " + matched.text()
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
			known := slices.DeleteFunc([]int{t.Year, t.Info.Year}, func(y int) bool { return y == 0 })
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
	if why, ok := t.inLists(id, anime); ok {
		if why == "" {
			return IDMatches, fmt.Sprintf("%s is part of %s in the anime lists", tag, t.Name)
		}
		return IDConflicts, fmt.Sprintf("%s is %s, not %s", tag, why, t.Name)
	}
	if id.Provider.OnePerTitle(t.Kind) {
		for _, have := range t.IDs {
			if have.Provider == id.Provider {
				return IDConflicts, fmt.Sprintf("%s isn't %s, which is %s-%s", tag, t.Name, have.Provider, have.Value)
			}
		}
	}
	return IDUnknown, fmt.Sprintf("Curator can't tell whose %s is", tag)
}

// inLists looks an ID up in the anime lists. ok means they settle it: other is
// "" for this title, or else the name of the one it is.
func (t *Title) inLists(id metadata.ID, anime *animelists.Index) (other string, ok bool) {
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
		for _, i := range ids {
			if slices.Contains(t.IDs, i) {
				return "", true
			}
			// Only a provider with one ID per title can tell two titles apart.
			if i != id && i.Provider.OnePerTitle(t.Kind) && slices.ContainsFunc(t.IDs, func(h metadata.ID) bool { return h.Provider == i.Provider }) && other == "" {
				other = m.Name
				if other == "" {
					other = fmt.Sprintf("%s-%s", i.Provider, i.Value)
				}
			}
		}
	}
	return other, other != ""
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
