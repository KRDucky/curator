package library

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/parser"
)

// Identification turns evidence (provider IDs found in folder and file
// names, and later in NFO files) into one title. IDs are compared by the
// metadata item they lead to, never by which came first or sits nearest:
// when two lead to different titles, or one can't be confirmed, the user
// decides ("Needs you").

// Scope is the part of a title a piece of evidence was found on. It's where
// the ID was, not what it names: an episode file often carries its series'
// ID, and a season folder one cour's.
type Scope string

const (
	ScopeTitle  Scope = "title"  // the title folder, or a folder above it
	ScopeSeason Scope = "season" // a season or specials folder
	ScopeFolder Scope = "folder" // another folder inside the title folder
	ScopeFile   Scope = "file"
)

// OriginPath marks evidence read from a file or folder name.
const OriginPath = "path"

// Evidence is a provider ID found for a folder or file, and where. Any
// source can supply it; Identify doesn't care which.
type Evidence struct {
	ID metadata.ID `json:"id"`
	// Kind is set when the source says what the ID names (an NFO's root
	// element does; a tag in a name doesn't).
	Kind      metadata.Kind `json:"kind,omitempty"`
	Scope     Scope         `json:"scope"`
	Origin    string        `json:"origin"`
	Component string        `json:"component"` // the file or folder name it was found in
	Tag       string        `json:"tag"`       // as written
}

// text names the evidence in a reason: "tvdb-73244", with where it was found
// unless that's the title folder's own name.
func (e Evidence) text() string {
	if e.Origin == OriginPath && e.Scope == ScopeTitle {
		return tagText(e.ID)
	}
	return fmt.Sprintf("%s (in %q)", tagText(e.ID), e.Component)
}

// PathEvidence reads the ID tags in p's names below the root folder, the
// nearest first. title is the title folder p is, or is in.
func PathEvidence(p, root, title string) []Evidence {
	cands, err := parser.ExtractPathIDs(p, root)
	if errors.Is(err, parser.ErrOutsideRoot) {
		// Reached through a symlink: read from the title folder down.
		cands, err = parser.ExtractPathIDs(p, path.Dir(title))
	}
	if err != nil {
		return nil // too long or not a name; it carries no usable tag
	}
	inside := 0 // names below the title folder
	if rel, ok := strings.CutPrefix(p, strings.TrimSuffix(title, "/")+"/"); ok {
		inside = strings.Count(rel, "/") + 1
	}
	var out []Evidence
	for _, c := range cands {
		for _, src := range c.Sources {
			scope := ScopeFolder
			switch {
			case src.Level >= inside:
				scope = ScopeTitle
			case src.Level == 0:
				scope = ScopeFile
			case src.Place == parser.PlaceSeason:
				scope = ScopeSeason
			}
			out = append(out, Evidence{ID: metaID(c.ProviderID), Scope: scope, Origin: OriginPath, Component: src.Component, Tag: src.Tag})
		}
	}
	return out
}

func metaID(id parser.ProviderID) metadata.ID {
	return metadata.ID{Provider: metadata.Provider(id.Provider), Value: id.Value}
}

// distinct keeps the first evidence for each ID (and stated kind).
func distinct(ev []Evidence) []Evidence {
	var out []Evidence
	for _, e := range ev {
		if !slices.ContainsFunc(out, func(o Evidence) bool { return o.ID == e.ID && o.Kind == e.Kind }) {
			out = append(out, e)
		}
	}
	return out
}

// reading is what one ID leads to.
type reading struct {
	found bool
	src   metadata.ID // the ID to add the title by
	route metadata.ID // the ID that was looked up: itself, or the lists' for it
	item  metadata.Item
	title metadata.Title
	// why says why nothing was found. checked is false when Curator has no
	// way to look the ID up at all, so nothing speaks against it.
	why     string
	checked bool
	// wrongKind is set when the lists say it's a movie's ID in a series
	// library, or a series' in a movie library.
	wrongKind bool
	// also holds the other titles it leads to, when it's ambiguous.
	also []reading
}

func (r reading) name() string {
	out := nameYear(r.title)
	for _, o := range r.also {
		out += " or " + nameYear(o.title)
	}
	return out
}

// candidates adds the titles r may be to cands, five at most.
func (r reading) candidates(cands []Candidate) []Candidate {
	for _, x := range append([]reading{r}, r.also...) {
		if len(cands) < 5 && !slices.Contains(cands, x.candidate()) {
			cands = append(cands, x.candidate())
		}
	}
	return cands
}

func (r reading) candidate() Candidate {
	return Candidate{ID: r.src, Name: r.title.Name, Year: r.title.Year}
}

func nameYear(t metadata.Title) string {
	if t.Year > 0 {
		return fmt.Sprintf("%s (%d)", t.Name, t.Year)
	}
	return t.Name
}

// lookup reads IDs for one library, each at most once.
type lookup struct {
	s    *Service
	lib  metadata.Library
	prio []metadata.Provider
	read map[metadata.ID]reading
}

func (s *Service) newLookup(ctx context.Context, lib metadata.Library) (*lookup, error) {
	l := &lookup{s: s, lib: lib, prio: metadata.DefaultPriority()[lib], read: map[metadata.ID]reading{}}
	if s.items != nil {
		p, _, err := s.items.LibraryPriority(ctx, lib)
		if err != nil {
			return nil, err
		}
		l.prio = p
	}
	return l, nil
}

// rank orders IDs by the library's provider order, IMDb last; -1 means the
// library can't be searched by it.
func (l *lookup) rank(p metadata.Provider) int {
	if i := slices.Index(l.prio, p); i >= 0 {
		return i
	}
	if p == metadata.IMDb {
		return len(l.prio)
	}
	return -1
}

// routes gives the IDs to look id up by, in the library's provider order: id
// itself, or what the anime lists map it to. With none, why says why, and
// wrongKind is set when the lists know it as the other kind of title.
func (l *lookup) routes(id metadata.ID) (ids []metadata.ID, why string, wrongKind bool) {
	if l.rank(id.Provider) >= 0 {
		return []metadata.ID{id}, "", false
	}
	switch id.Provider {
	case metadata.AniDB, metadata.AniList, metadata.MAL, metadata.Kitsu:
	default:
		return nil, fmt.Sprintf("%s isn't one of this library's providers", id.Provider.Name()), false
	}
	if l.s.anime == nil {
		return nil, "the anime lists aren't used here", false
	}
	ix, reason := l.s.anime.Index()
	if ix == nil {
		return nil, reason, false
	}
	matches := ix.Lookup(l.lib.Kind(), id)
	if len(matches) == 0 {
		return nil, fmt.Sprintf("the anime lists don't have %s %s", id.Provider.Name(), id.Value), false
	}
	films, series := 0, 0
	for _, m := range matches {
		films += len(m.TMDBMovies)
		for _, x := range m.IDs {
			if x.Provider == metadata.TVDB || x.Provider == metadata.TMDB {
				series++
			}
			// The lists' IMDb IDs for series are mostly films'.
			if l.lib.Kind() == metadata.Series && x.Provider != metadata.IMDb && x != id && l.rank(x.Provider) >= 0 {
				ids = append(ids, x)
			}
		}
		if l.lib.Kind() == metadata.Movie && len(m.TMDBMovies) == 1 && l.rank(metadata.TMDB) >= 0 {
			ids = append(ids, m.TMDBMovies[0])
		}
	}
	slices.SortStableFunc(ids, func(a, b metadata.ID) int { return l.rank(a.Provider) - l.rank(b.Provider) })
	ids = slices.Compact(ids)
	switch {
	case l.lib.Kind() == metadata.Movie && films > 1:
		return nil, fmt.Sprintf("it covers %d films", films), true
	case len(ids) > 0:
		return ids, "", false
	case l.lib.Kind() == metadata.Series && films > 0 && series == 0:
		return nil, "it's a movie", true
	case l.lib.Kind() == metadata.Movie && films == 0 && series > 0:
		return nil, "it's a series", true
	}
	return nil, fmt.Sprintf("the anime lists don't map %s %s to a provider Curator searches", id.Provider.Name(), id.Value), false
}

// find looks an ID up in the library's kind. The error is only for a
// cancelled context.
func (l *lookup) find(ctx context.Context, id metadata.ID) (reading, error) {
	if r, ok := l.read[id]; ok {
		return r, nil
	}
	r, err := l.lookUp(ctx, id)
	if err == nil {
		l.read[id] = r
	}
	return r, err
}

func (l *lookup) lookUp(ctx context.Context, id metadata.ID) (reading, error) {
	routes, why, wrongKind := l.routes(id)
	if len(routes) == 0 {
		return reading{why: why, checked: wrongKind, wrongKind: wrongKind}, nil
	}
	var whys []string
	var got, clashing []reading // different titles
	for _, route := range routes {
		out, err := l.s.meta.Search(ctx, l.lib, route.String(), 0)
		if err != nil {
			if ctx.Err() != nil {
				return reading{}, ctx.Err()
			}
			whys = append(whys, err.Error())
			continue
		}
		for _, hit := range out.Results {
			if hit.Kind != l.lib.Kind() {
				continue
			}
			item, title, err := l.s.meta.Get(ctx, hit.Kind, hit.ID)
			if err != nil {
				if ctx.Err() != nil {
					return reading{}, ctx.Err()
				}
				var conflict *metadata.ConflictError
				if errors.As(err, &conflict) {
					// It's a title, but the metadata store can't say which.
					clashing = append(clashing, reading{src: hit.ID, title: title})
				}
				whys = append(whys, err.Error())
				continue
			}
			known := false
			for i := range got {
				same, err := l.sameItem(ctx, &got[i].item, item)
				if err != nil {
					return reading{}, err
				}
				known = known || same
			}
			if !known {
				got = append(got, reading{found: true, checked: true, src: hit.ID, route: route, item: item, title: title})
			}
		}
		if len(got) > 0 {
			got[0].also = append(got[1:], clashing...)
			return got[0], nil
		}
		for _, sk := range out.Skipped {
			whys = append(whys, sk.Reason)
		}
	}
	return reading{checked: true, why: strings.Join(dedupe(whys), "; ")}, nil
}

// leadsTo compares an ID with a title's metadata item: it's one of the
// item's IDs, or looking it up gives the same item. r is what it leads to
// when it isn't.
func (l *lookup) leadsTo(ctx context.Context, item *metadata.Item, id metadata.ID) (same bool, r reading, err error) {
	if item.Has(id) {
		return true, r, nil
	}
	if r, err = l.find(ctx, id); err != nil || !r.found {
		return false, r, err
	}
	if len(r.also) > 0 {
		return false, r, nil
	}
	same, err = l.sameItem(ctx, item, r.item)
	return same, r, err
}

// sameItem compares two items as they are now: a later lookup may have shown
// them to be one title and merged them. a is brought up to date.
func (l *lookup) sameItem(ctx context.Context, a *metadata.Item, b metadata.Item) (bool, error) {
	if a.ID == b.ID || l.s.items == nil {
		return a.ID == b.ID, nil
	}
	now, err := l.s.items.Get(ctx, a.ID)
	if err != nil {
		return false, err
	}
	if b, err = l.s.items.Get(ctx, b.ID); err != nil {
		return false, err
	}
	*a = now
	return a.ID == b.ID, nil
}

// removed returns why the user took id off the item, if they did.
func (l *lookup) removed(ctx context.Context, item metadata.Item, id metadata.ID) (string, bool, error) {
	if l.s.items == nil {
		return "", false, nil
	}
	rs, err := l.s.items.Rejections(ctx, item.ID)
	if err != nil {
		return "", false, err
	}
	for _, r := range rs {
		if r.ID == id {
			return r.Reason, true, nil
		}
	}
	return "", false, nil
}

// Identity is the title some evidence leads to, or why there's no sure one.
type Identity struct {
	Found bool
	ID    metadata.ID // the provider ID to add the title by
	Item  metadata.Item
	By    string // "tvdb-73244 tag"
	Notes []string
	// same are IDs at other providers that a folder's name and year fit just
	// as well. ByName: only the name says which title it is.
	same   []metadata.ID
	ByName bool
	// tagged is set when ID is the source the folder's own name asks for.
	tagged bool
	// unnamed is set when no provider's search knows the folder's name.
	unnamed bool

	// Reason says why not, for "Needs you", with the titles it might be.
	Reason     string
	Candidates []Candidate
	// Conflict is set when the evidence contradicts itself or the library,
	// rather than leading nowhere.
	Conflict bool
}

// Identify finds the one title all the evidence for a folder leads to. name
// is what the folder's name says, used only to notice an ID of the other
// kind: TMDB and TVDB number movies and series separately, so a movie's ID in
// a series library may lead to an unrelated series.
//
// Every ID must lead to the same title. An ID Curator has no way to look up
// is noted; one that's looked up in vain stops the match, unless the evidence
// comes only from inside the folder, where an ID may be an episode's. In an
// NFO such an ID is only noted once another has identified the title: media
// managers write every ID they have, including ones no provider here knows.
func (s *Service) Identify(ctx context.Context, lib metadata.Library, name FolderName, ev []Evidence) (Identity, error) {
	l, err := s.newLookup(ctx, lib)
	if err != nil {
		return Identity{}, err
	}
	return l.identify(ctx, name, ev)
}

func (l *lookup) identify(ctx context.Context, name FolderName, ev []Evidence) (Identity, error) {
	kind := l.lib.Kind()
	ev = distinct(ev)
	if len(ev) == 0 {
		return Identity{Reason: "there's no provider ID to go by"}, nil
	}
	for _, e := range ev {
		if e.Kind != "" && e.Kind != kind {
			return Identity{Conflict: true, Reason: fmt.Sprintf("%s is a %s's, and this library holds %s", e.text(), kindSingular(e.Kind), kindPlural(kind))}, nil
		}
	}
	strict := slices.ContainsFunc(ev, func(e Evidence) bool { return e.Scope == ScopeTitle || e.Origin == OriginNFO })
	// The library's preferred provider comes first: the title is added by it.
	rank := func(e Evidence) int {
		if ids, _, _ := l.routes(e.ID); len(ids) > 0 {
			return l.rank(ids[0].Provider)
		}
		return len(l.prio) + 1
	}
	slices.SortStableFunc(ev, func(a, b Evidence) int { return rank(a) - rank(b) })

	var first, unclear reading
	var by, unclearBy Evidence
	for _, e := range ev {
		r, err := l.find(ctx, e.ID)
		if err != nil {
			return Identity{}, err
		}
		if r.found && len(r.also) == 0 {
			first, by = r, e
			break
		}
		if r.found && !unclear.found {
			unclear, unclearBy = r, e
		}
	}
	if !first.found && unclear.found {
		return Identity{Conflict: true, Candidates: unclear.candidates(nil),
			Reason: fmt.Sprintf("%s could be %s; pick one", unclearBy.text(), unclear.name())}, nil
	}
	if !first.found {
		return l.leadsNowhere(ctx, name, ev)
	}

	out := Identity{ID: first.src, Item: first.item, By: tagText(first.route) + " tag"}
	if by.Origin != OriginPath || by.Scope != ScopeTitle {
		out.By = by.text()
	}
	cands := []Candidate{first.candidate()}
	var other, unsure []string
	backed := false // by an ID from another provider
	for _, e := range ev {
		why, gone, err := l.removed(ctx, out.Item, e.ID)
		if err != nil {
			return Identity{}, err
		}
		if gone {
			return Identity{Conflict: true, Candidates: cands,
				Reason: fmt.Sprintf("%s was removed from %s (%s); pick the title", e.text(), first.name(), why)}, nil
		}
		if e.ID == by.ID {
			continue
		}
		same, r, err := l.leadsTo(ctx, &out.Item, e.ID)
		switch {
		case err != nil:
			return Identity{}, err
		case same:
			backed = backed || e.ID.Provider != by.ID.Provider
		case r.found:
			other = append(other, fmt.Sprintf("%s is %s", e.text(), r.name()))
			cands = r.candidates(cands)
		case !r.checked:
			out.Notes = append(out.Notes, fmt.Sprintf("%s couldn't be checked: %s", e.text(), r.why))
		default:
			why := fmt.Sprintf("%s doesn't lead to a %s Curator can look up (%s)", e.text(), kindSingular(kind), r.why)
			if e.Origin == OriginNFO && !r.wrongKind {
				out.Notes = append(out.Notes, why)
			} else {
				unsure = append(unsure, why)
			}
		}
	}
	if len(other) > 0 {
		return Identity{Conflict: true, Candidates: cands, Reason: fmt.Sprintf("its IDs name different titles: %s is %s, but %s; pick one",
			by.text(), first.name(), strings.Join(other, ", and "))}, nil
	}
	if strict && len(unsure) > 0 {
		return Identity{Conflict: true, Candidates: cands, Reason: fmt.Sprintf("%s is %s, but %s; pick one, or remove the wrong ID",
			by.text(), first.name(), strings.Join(unsure, ", and "))}, nil
	}
	out.Notes = append(out.Notes, unsure...)
	if !backed && by.Kind == "" && !titleMatches(name, first.title) {
		t, ok, err := l.otherKind(ctx, name, by.ID)
		if err != nil {
			return Identity{}, err
		}
		if ok {
			return Identity{Conflict: true, Candidates: cands, Reason: fmt.Sprintf(
				"%s is the %s %s as well as the %s %s, and the folder's name fits the %s; this library holds %s",
				by.text(), kindSingular(t.Kind), nameYear(t), kindSingular(kind), first.name(), kindSingular(t.Kind), kindPlural(kind))}, nil
		}
	}
	out.Found = true
	return out, nil
}

// leadsNowhere explains evidence none of which leads to a title.
func (l *lookup) leadsNowhere(ctx context.Context, name FolderName, ev []Evidence) (Identity, error) {
	kind := l.lib.Kind()
	var tags, whys []string
	for _, e := range ev {
		t, ok, err := l.otherKind(ctx, name, e.ID)
		if err != nil {
			return Identity{}, err
		}
		if ok {
			return Identity{Conflict: true, Reason: fmt.Sprintf("%s is the %s %s, and this library holds %s",
				e.text(), kindSingular(t.Kind), nameYear(t), kindPlural(kind))}, nil
		}
		tags = append(tags, e.text())
		r, err := l.find(ctx, e.ID)
		if err != nil {
			return Identity{}, err
		}
		whys = append(whys, r.why)
	}
	reason := fmt.Sprintf("its %s %s lead to a %s Curator can look up", strings.Join(tags, ", "), plural(len(tags), "tag doesn't", "tags don't"), kindSingular(kind))
	if whys = slices.DeleteFunc(dedupe(whys), func(s string) bool { return s == "" }); len(whys) > 0 {
		reason += " (" + strings.Join(whys, "; ") + ")"
	}
	return Identity{Reason: reason}, nil
}

// otherKind looks an ID up as the library's other kind, for providers that
// number movies and series separately, and reports a title that fits the
// folder's name.
func (l *lookup) otherKind(ctx context.Context, name FolderName, id metadata.ID) (metadata.Title, bool, error) {
	if id.Provider != metadata.TMDB && id.Provider != metadata.TVDB {
		return metadata.Title{}, false, nil
	}
	kind := metadata.Movie
	if l.lib.Kind() == metadata.Movie {
		kind = metadata.Series
	}
	_, t, err := l.s.meta.Get(ctx, kind, id)
	if err != nil {
		return metadata.Title{}, false, ctx.Err()
	}
	t.Kind = kind
	return t, titleMatches(name, t), nil
}

// titleMatches reports whether a folder's name fits a title by any of its
// names, and by year when both have one.
func titleMatches(name FolderName, t metadata.Title) bool {
	key := MatchKey(name.Title)
	if key == "" || (name.Year != 0 && t.Year != 0 && name.Year != t.Year) {
		return false
	}
	r := t.Result()
	r.Aliases = t.Aliases
	return nameMatches(key, r)
}

// maxFileIDs is the most different IDs found inside an untagged folder that
// are looked up to identify it.
const maxFileIDs = 8

// insideEvidence gathers the evidence inside a title folder: its season
// folders' and video files' tags. In a series folder an ID on a single file
// is left out, because it may be that episode's own.
func insideEvidence(files []foundFile, root, dir string, kind metadata.Kind) []Evidence {
	var all []Evidence
	onFiles := map[metadata.ID]int{}
	for _, f := range files {
		if !IsVideo(f.rel) || extraReason(f.rel) != "" {
			continue
		}
		seen := map[metadata.ID]bool{}
		for _, e := range PathEvidence(f.path, root, dir) {
			if e.Scope == ScopeTitle {
				continue
			}
			all = append(all, e)
			if e.Scope == ScopeFile && !seen[e.ID] {
				seen[e.ID] = true
				onFiles[e.ID]++
			}
		}
	}
	return distinct(slices.DeleteFunc(all, func(e Evidence) bool {
		return kind == metadata.Series && e.Scope == ScopeFile && onFiles[e.ID] < 2
	}))
}

// titleCheck compares the evidence on a title's files with the title.
type titleCheck struct {
	l     *lookup
	t     Title
	item  metadata.Item
	films []LinkedFilm
	notes *[]string
}

func (s *Service) newTitleCheck(ctx context.Context, t Title, notes *[]string) (*titleCheck, error) {
	l, err := s.newLookup(ctx, t.Library)
	if err != nil {
		return nil, err
	}
	c := &titleCheck{l: l, t: t, notes: notes}
	if s.items != nil {
		c.item, err = s.items.Get(ctx, t.ItemID)
	} else {
		c.item, _, err = s.meta.Get(ctx, t.Kind, t.Source())
	}
	if err != nil {
		return nil, err
	}
	if t.Kind == metadata.Series {
		if c.films, err = s.store.LinkedFilms(ctx, t.ID); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// check says why a file's own evidence doesn't fit the title, or "". The
// title folder's evidence was settled when the title was added. on holds the
// episodes the file's name puts it on, nil when it names none.
func (c *titleCheck) check(ctx context.Context, ev []Evidence, eps []Episode, on []uuid.UUID) (string, []Candidate, error) {
	for _, e := range distinct(ev) {
		if e.Scope == ScopeTitle && e.Origin != OriginNFO {
			continue
		}
		if e.Origin == OriginNFO && e.Kind != "" && e.Kind != c.t.Kind {
			return fmt.Sprintf("%s has the wrong metadata kind for %s", c.where(e), c.t.Name), nil, nil
		}
		if e.Kind != metadata.Movie || c.t.Kind == metadata.Movie {
			if c.item.Has(e.ID) {
				continue
			}
		}
		if e.Scope == ScopeFile {
			if ep, ok := c.episode(e, eps); ok {
				if on != nil && !slices.Contains(on, ep.ID) {
					return fmt.Sprintf("%s is %s, but its name says otherwise; pick the episode", tagText(e.ID), ep.Code()), nil, nil
				}
				continue
			}
		}
		if why, gone, err := c.l.removed(ctx, c.item, e.ID); err != nil {
			return "", nil, err
		} else if gone {
			return fmt.Sprintf("%s was removed from %s (%s)", c.where(e), c.t.Name, why), nil, nil
		}
		same, r, err := c.l.leadsTo(ctx, &c.item, e.ID)
		switch {
		case err != nil:
			return "", nil, err
		case same:
		case r.found:
			return fmt.Sprintf("%s is %s, not %s", c.where(e), r.name(), c.t.Name), r.candidates(nil), nil
		case !r.checked, e.Origin == OriginNFO && !r.wrongKind:
			if n := fmt.Sprintf("%s couldn't be checked: %s", tagText(e.ID), r.why); !slices.Contains(*c.notes, n) {
				*c.notes = append(*c.notes, n)
			}
		default:
			why := ""
			if r.why != "" {
				why = " (" + r.why + ")"
			}
			return fmt.Sprintf("%s isn't an ID of %s, and Curator can't tell what it is%s", c.where(e), c.t.Name, why), nil, nil
		}
	}
	return "", nil, nil
}

// where names file evidence in a reason about that file.
func (c *titleCheck) where(e Evidence) string {
	if e.Scope == ScopeFile && e.Origin == OriginPath {
		return tagText(e.ID)
	}
	return e.text()
}

// episode finds the episode an ID names: by the source provider's episode
// ID, or by the film a special is linked to.
func (c *titleCheck) episode(e Evidence, eps []Episode) (Episode, bool) {
	for _, ep := range eps {
		if e.Kind == "" && e.ID.Provider == c.t.EpisodeSource().Provider && ep.SourceID != "" && ep.SourceID == e.ID.Value {
			return ep, true
		}
		for _, f := range c.films {
			if f.Linked && f.EpisodeID == ep.ID && f.Film() == e.ID {
				return ep, true
			}
		}
	}
	return Episode{}, false
}

// courReading is a file's numbers counted from one anime entry.
type courReading struct {
	tag    string
	title  bool        // the tag is the title folder's
	ids    []uuid.UUID // nil when any of the episodes isn't listed
	codes  []string    // "S02E02", for a reason
	season int
}

// courReadings places a file's absolute numbers as episode numbers of the
// anime entries it's tagged with. AniDB, AniList, MyAnimeList and Kitsu
// number each season or cour from 1, so "02" under the second season's ID
// may be S02E02 rather than the series' second episode. Tags on the file or
// its folders come before the title folder's, which count only when they name
// one entry: a folder tagged for several holds several seasons.
func (s *Service) courReadings(t Title, eps []Episode, ev []Evidence, absolute []int) []courReading {
	if s.anime == nil {
		return nil
	}
	ix, _ := s.anime.Index()
	return courReadings(ix, t, eps, ev, absolute)
}

func courReadings(ix *animelists.Index, t Title, eps []Episode, ev []Evidence, absolute []int) []courReading {
	if ix == nil || t.Kind != metadata.Series || t.Ordering != "" || len(absolute) == 0 {
		return nil
	}
	var inner, outer []courReading
	seen := map[int]bool{}
	for _, onTitle := range []bool{false, true} {
		for _, e := range ev {
			switch e.ID.Provider {
			case metadata.AniDB, metadata.AniList, metadata.MAL, metadata.Kitsu:
			default:
				continue
			}
			m := ix.Lookup(metadata.Series, e.ID)
			if (e.Scope == ScopeTitle) != onTitle || len(m) != 1 || m[0].AniDBID == 0 || seen[m[0].AniDBID] {
				continue
			}
			seen[m[0].AniDBID] = true
			r, ok := readCour(ix, t, eps, m[0].AniDBID, absolute)
			if !ok {
				continue
			}
			r.tag, r.title = tagText(e.ID), onTitle
			if onTitle {
				outer = append(outer, r)
			} else {
				inner = append(inner, r)
			}
		}
	}
	if len(inner) > 0 {
		return inner
	}
	if len(outer) == 1 {
		return outer
	}
	return nil
}

func readCour(ix *animelists.Index, t Title, eps []Episode, anidb int, absolute []int) (courReading, bool) {
	var r courReading
	for _, n := range absolute {
		at, ok := ix.MapEpisode(t.EpisodeSource().Provider, anidb, 1, n)
		if !ok {
			return r, false
		}
		code := fmt.Sprintf("S%02dE%02d", at.Season, at.Number)
		if at.Season == animelists.AbsoluteSeason {
			code = fmt.Sprintf("absolute episode %d", at.Number)
		}
		r.codes, r.season = append(r.codes, code), at.Season
		if i := slices.IndexFunc(eps, func(ep Episode) bool {
			if at.Season == animelists.AbsoluteSeason {
				return ep.Absolute == at.Number
			}
			return ep.Season == at.Season && ep.Number == at.Number
		}); i >= 0 {
			r.ids = append(r.ids, eps[i].ID)
		}
	}
	if len(r.ids) != len(r.codes) {
		r.ids = nil
	}
	return r, true
}

// settleCour picks between a file's absolute numbers and the same numbers
// counted from its tagged season. byAbsolute is where the first reading put
// it; problem is set when that found no place. When both could be right and
// differ, neither is taken.
func (s *Service) settleCour(t Title, eps []Episode, ev []Evidence, absolute []int, byAbsolute []uuid.UUID, problem string) ([]uuid.UUID, string) {
	return settleCour(s.courReadings(t, eps, ev, absolute), eps, byAbsolute, problem)
}

func settleCour(readings []courReading, eps []Episode, byAbsolute []uuid.UUID, problem string) ([]uuid.UUID, string) {
	if problem != "" {
		if len(readings) == 1 && readings[0].ids != nil {
			return readings[0].ids, ""
		}
		return byAbsolute, problem
	}
	var abs []string
	seasons := map[int]bool{}
	for _, ep := range eps {
		if slices.Contains(byAbsolute, ep.ID) {
			abs = append(abs, ep.Code())
			seasons[ep.Season] = true
		}
	}
	for _, r := range readings {
		if slices.Equal(r.ids, byAbsolute) {
			continue
		}
		// The tagged season has no such episode. The absolute number stands
		// if it lands in that season, or if the tag is on the whole title.
		if r.ids == nil && (r.title || len(seasons) == 1 && seasons[r.season]) {
			continue
		}
		return nil, fmt.Sprintf("its number is %s counted from %s, but %s as the series' absolute number; pick one",
			strings.Join(r.codes, ", "), r.tag, strings.Join(abs, ", "))
	}
	return byAbsolute, ""
}
