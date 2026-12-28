package animelists

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"github.com/KRDucky/curator/internal/metadata"
)

// Placement is where an anime entry sits in a TVDB or TMDB series: its
// season (or absolute numbering) and the offset added to AniDB's regular
// episode numbers.
type Placement struct {
	Season Season
	Offset int
}

// Match is one anime entry found by Index.Lookup, with everything both
// lists (and any override) link to it.
type Match struct {
	AniDBID    int    // 0 for an entry only Fribb knows
	Name       string // Anime-Lists' title, if it has the entry
	Type       string // Fribb's type: TV, MOVIE, OVA, ONA, SPECIAL, UNKNOWN or ""
	TVDBMarker string // why there's no TVDB series: "movie", "ova", "hentai"…
	// IDs are the entry's IDs: AniDB, AniList, MAL, Kitsu, TVDB, TMDB
	// (always the TV series) and IMDb, in that order. TVDB and TMDB IDs
	// name the whole series the entry belongs to, so several entries share
	// them; TVDB and TMDB say where in that series the entry sits.
	IDs []metadata.ID
	// TMDBMovies are TMDB movie IDs. They're kept apart because a TMDB ID
	// means nothing without its kind. Several films on one entry mean the
	// AniDB entry covers several films (IMDb then lists several too).
	TMDBMovies []metadata.ID
	TVDB       *Placement // nil when unknown
	TMDB       *Placement
	// Override is the reason a hand-made override gave, when one changed
	// this entry.
	Override string
}

// record is one anime entry with both lists merged.
type record struct {
	anidb      int
	name, typ  string
	marker     string
	ids        []metadata.ID // excluding TMDB movies
	tmdbMovies []metadata.ID
	tvdb, tmdb *Placement
	mappings   []Mapping
	override   string
}

type key struct {
	p     metadata.Provider
	movie bool // TMDB movie rather than TMDB tv
	v     string
}

// Index answers ID and episode lookups from both lists. Build it once per
// download; it's safe for concurrent use, and Apply may run while lookups
// do.
type Index struct {
	mu      sync.RWMutex
	base    []record
	recs    []record
	byKey   map[key][]int
	byAniDB map[int]int
}

// providerOrder is the order of IDs in a Match.
var providerOrder = []metadata.Provider{metadata.AniDB, metadata.AniList, metadata.MAL, metadata.Kitsu, metadata.TVDB, metadata.TMDB, metadata.IMDb}

// entryProviders hold one ID per anime entry; overrides find entries by them.
func entryProvider(p metadata.Provider) bool {
	return p == metadata.AniDB || p == metadata.AniList || p == metadata.MAL || p == metadata.Kitsu
}

func itoa(v int) string { return strconv.Itoa(v) }

// NewIndex joins both lists. Anime-Lists is the authority for TVDB and TMDB
// placement and episode mappings (Fribb copies them from it, without the
// "a" seasons or episode lists); Fribb adds AniList, MAL and Kitsu and fills
// IDs Anime-Lists lacks. Either list may be nil.
func NewIndex(anidb []AniDBEntry, fribb []FribbEntry) *Index {
	var recs []record
	at := map[int]int{}
	for _, e := range anidb {
		if _, dup := at[e.AniDBID]; dup || e.AniDBID <= 0 {
			continue
		}
		r := record{anidb: e.AniDBID, name: e.Name, marker: e.TVDBMarker, mappings: e.Mappings}
		r.add(metadata.AniDB, itoa(e.AniDBID))
		if e.TVDBID > 0 {
			r.add(metadata.TVDB, itoa(e.TVDBID))
			if e.TVDBSeason.Set {
				r.tvdb = &Placement{Season: e.TVDBSeason, Offset: e.TVDBOffset}
			}
		}
		if e.TMDBTV > 0 {
			r.add(metadata.TMDB, itoa(e.TMDBTV))
			if e.TMDBSeason.Set {
				r.tmdb = &Placement{Season: e.TMDBSeason, Offset: e.TMDBOffset}
			}
		}
		for _, id := range e.IMDbIDs {
			r.add(metadata.IMDb, id)
		}
		for _, id := range e.TMDBMovies {
			r.tmdbMovies = append(r.tmdbMovies, metadata.ID{Provider: metadata.TMDB, Value: itoa(id)})
		}
		at[e.AniDBID] = len(recs)
		recs = append(recs, r)
	}
	for _, f := range fribb {
		i, ok := at[f.AniDBID]
		if f.AniDBID <= 0 || !ok {
			i = len(recs)
			recs = append(recs, record{anidb: f.AniDBID})
			if f.AniDBID > 0 {
				at[f.AniDBID] = i
				recs[i].add(metadata.AniDB, itoa(f.AniDBID))
			}
		}
		r := &recs[i]
		r.typ = f.Type
		for _, p := range []struct {
			p  metadata.Provider
			id int
		}{{metadata.AniList, f.AniListID}, {metadata.MAL, f.MALID}, {metadata.Kitsu, f.KitsuID}} {
			if p.id > 0 && !r.has(p.p) {
				r.add(p.p, itoa(p.id))
			}
		}
		if f.TVDBID > 0 && !r.has(metadata.TVDB) && r.marker == "" {
			r.add(metadata.TVDB, itoa(f.TVDBID))
			if f.TVDBSeason.Set {
				r.tvdb = &Placement{Season: f.TVDBSeason, Offset: f.TVDBOffset}
			}
		}
		if f.TMDBTV > 0 && !r.has(metadata.TMDB) {
			r.add(metadata.TMDB, itoa(f.TMDBTV))
			if f.TMDBSeason.Set {
				r.tmdb = &Placement{Season: f.TMDBSeason, Offset: f.TMDBOffset}
			}
		}
		if !r.has(metadata.IMDb) {
			for _, id := range f.IMDbIDs {
				r.add(metadata.IMDb, id)
			}
		}
		if len(r.tmdbMovies) == 0 {
			for _, id := range f.TMDBMovies {
				r.tmdbMovies = append(r.tmdbMovies, metadata.ID{Provider: metadata.TMDB, Value: itoa(id)})
			}
		}
	}
	ix := &Index{base: recs}
	ix.rebuild(cloneRecords(recs))
	return ix
}

func (r *record) has(p metadata.Provider) bool {
	return slices.ContainsFunc(r.ids, func(id metadata.ID) bool { return id.Provider == p })
}

func (r *record) add(p metadata.Provider, v string) {
	id := metadata.ID{Provider: p, Value: v}
	if !slices.Contains(r.ids, id) {
		r.ids = append(r.ids, id)
	}
}

// sortIDs puts IDs in providerOrder, keeping list order within a provider.
func (r *record) sortIDs() {
	slices.SortStableFunc(r.ids, func(a, b metadata.ID) int {
		return slices.Index(providerOrder, a.Provider) - slices.Index(providerOrder, b.Provider)
	})
}

func cloneRecords(in []record) []record {
	out := make([]record, len(in))
	for i, r := range in {
		r.ids = slices.Clone(r.ids)
		r.tmdbMovies = slices.Clone(r.tmdbMovies)
		if r.tvdb != nil {
			p := *r.tvdb
			r.tvdb = &p
		}
		if r.tmdb != nil {
			p := *r.tmdb
			r.tmdb = &p
		}
		out[i] = r
	}
	return out
}

// rebuild swaps in recs and its lookup maps. Callers hold no lock.
func (ix *Index) rebuild(recs []record) {
	byKey := make(map[key][]int, len(recs)*4)
	byAniDB := make(map[int]int, len(recs))
	for i := range recs {
		r := &recs[i]
		r.sortIDs()
		if r.anidb > 0 {
			byAniDB[r.anidb] = i
		}
		for _, id := range r.ids {
			k := key{p: id.Provider, v: id.Value}
			byKey[k] = append(byKey[k], i)
		}
		for _, id := range r.tmdbMovies {
			k := key{p: metadata.TMDB, movie: true, v: id.Value}
			byKey[k] = append(byKey[k], i)
		}
	}
	ix.mu.Lock()
	ix.recs, ix.byKey, ix.byAniDB = recs, byKey, byAniDB
	ix.mu.Unlock()
}

// Len is the number of anime entries in the index.
func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.recs)
}

// Lookup finds the anime entries linked to id. kind matters only for TMDB,
// where it picks TV series or movie IDs. An AniDB, AniList, MAL or Kitsu ID
// finds at most one entry; a TVDB, TMDB or IMDb ID finds every entry
// (season, OVA, film) mapped to that series or film, in AniDB order.
func (ix *Index) Lookup(kind metadata.Kind, id metadata.ID) []Match {
	k := key{p: id.Provider, v: id.Value}
	if id.Provider == metadata.TMDB && kind == metadata.Movie {
		k.movie = true
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	var out []Match
	for _, i := range ix.byKey[k] {
		out = append(out, ix.recs[i].match())
	}
	slices.SortStableFunc(out, func(a, b Match) int { return a.AniDBID - b.AniDBID })
	return out
}

// AniDB returns the entry for an AniDB ID.
func (ix *Index) AniDB(anidbID int) (Match, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	i, ok := ix.byAniDB[anidbID]
	if !ok {
		return Match{}, false
	}
	return ix.recs[i].match(), true
}

func (r *record) match() Match {
	m := Match{AniDBID: r.anidb, Name: r.name, Type: r.typ, TVDBMarker: r.marker, Override: r.override,
		IDs: slices.Clone(r.ids), TMDBMovies: slices.Clone(r.tmdbMovies)}
	if r.tvdb != nil {
		p := *r.tvdb
		m.TVDB = &p
	}
	if r.tmdb != nil {
		p := *r.tmdb
		m.TMDB = &p
	}
	return m
}

// Episode is where one AniDB episode lands at TVDB or TMDB.
type Episode struct {
	// Season is the season number, or AbsoluteSeason when Number is the
	// series' absolute episode number.
	Season int
	Number int
	// Also lists further episodes of the same season when one AniDB
	// episode covers several ("1-1+2").
	Also []int
}

// EpisodeToTVDB turns an AniDB episode into its TVDB season and episode.
// anidbSeason is 1 for regular episodes and 0 for specials. tvdbSeason is
// AbsoluteSeason when the series is mapped with absolute numbering. ok is
// false when the entry has no TVDB series, the episode is mapped to
// nothing, or a special has no explicit mapping.
func (ix *Index) EpisodeToTVDB(anidbID, anidbSeason, episode int) (tvdbSeason, tvdbEpisode int, ok bool) {
	e, ok := ix.MapEpisode(metadata.TVDB, anidbID, anidbSeason, episode)
	return e.Season, e.Number, ok
}

// EpisodeToTMDB is EpisodeToTVDB for the entry's TMDB TV series.
func (ix *Index) EpisodeToTMDB(anidbID, anidbSeason, episode int) (tmdbSeason, tmdbEpisode int, ok bool) {
	e, ok := ix.MapEpisode(metadata.TMDB, anidbID, anidbSeason, episode)
	return e.Season, e.Number, ok
}

// MapEpisode places an AniDB episode in the entry's TVDB or TMDB series
// (to is metadata.TVDB or metadata.TMDB), following the Anime-Lists
// format as HAMA reads it:
//
//  1. an individual ";a-b;" pair for the episode wins; a target of 0 means
//     no equivalent in that row's season, and unless another row places
//     the episode, it stops the steps below;
//  2. then a mapping row whose start-end range holds it: episode+offset in
//     that row's season (no end means open-ended, no start means 1);
//  3. then, for regular episodes only, the entry's default season and
//     offset (defaulttvdbseason/episodeoffset). Specials need an explicit
//     mapping.
//
// A result below episode 1 is not a match.
func (ix *Index) MapEpisode(to metadata.Provider, anidbID, anidbSeason, episode int) (Episode, bool) {
	if to != metadata.TVDB && to != metadata.TMDB {
		return Episode{}, false
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	i, ok := ix.byAniDB[anidbID]
	if !ok {
		return Episode{}, false
	}
	return ix.recs[i].mapEpisode(to, anidbSeason, episode)
}

// target is the season a mapping row leads to at TVDB or TMDB.
func (m *Mapping) target(to metadata.Provider) Season {
	if to == metadata.TVDB {
		return m.TVDBSeason
	}
	return m.TMDBSeason
}

// placement is where the entry sits at TVDB or TMDB; nil when unknown.
func (r *record) placement(at metadata.Provider) *Placement {
	p := r.tvdb
	if at == metadata.TMDB {
		p = r.tmdb
	}
	if p == nil || !p.Season.Set {
		return nil
	}
	return p
}

func (r *record) mapEpisode(to metadata.Provider, anidbSeason, episode int) (Episode, bool) {
	if !r.has(to) {
		return Episode{}, false
	}
	unmapped := false
	for mi := range r.mappings {
		m := &r.mappings[mi]
		s := m.target(to)
		if !s.Set || m.AniDBSeason != anidbSeason {
			continue
		}
		for _, em := range m.Episodes {
			if em.AniDB != episode {
				continue
			}
			if em.Targets[0] <= 0 {
				// No equivalent in this season; another row may still
				// place it (Excel Saga special 1: ";1-0;" in season 0,
				// ";1-26;" in season 1).
				unmapped = true
				continue
			}
			e := Episode{Season: s.Number, Number: em.Targets[0]}
			for _, t := range em.Targets[1:] {
				if t > 0 {
					e.Also = append(e.Also, t)
				}
			}
			return e, true
		}
	}
	if unmapped {
		return Episode{}, false
	}
	for mi := range r.mappings {
		m := &r.mappings[mi]
		s := m.target(to)
		if !s.Set || !m.Range || m.AniDBSeason != anidbSeason || episode < m.Start || (m.End != 0 && episode > m.End) {
			continue
		}
		return episodeAt(s, episode+m.Offset)
	}
	p := r.placement(to)
	if anidbSeason != 1 || p == nil {
		return Episode{}, false
	}
	return episodeAt(p.Season, episode+p.Offset)
}

func episodeAt(s Season, n int) (Episode, bool) {
	if n < 1 {
		return Episode{}, false
	}
	return Episode{Season: s.Number, Number: n}, true
}

// Slot is an episode of a TVDB or TMDB series.
type Slot struct {
	Season, Number int
	Absolute       int // its number in the whole series; 0 when unknown
}

// in is the slot's number in a season as the lists write it: "a" counts
// through the whole series. ok is false for another season.
func (s Slot) in(season Season) (n int, ok bool) {
	if season.Absolute {
		return s.Absolute, s.Absolute > 0
	}
	return s.Number, season.Set && season.Number == s.Season
}

// Holds reports whether the anime entry with an ID (AniDB, AniList, MAL or
// Kitsu) has an episode of a TVDB or TMDB series: MapEpisode the other way
// round. known is false when the lists don't settle it: they don't place the
// entry in that series, or it's a special that they place nowhere.
//
// The lists don't say how many episodes an entry has. One that starts later in
// the same season ends the ones before it.
func (ix *Index) Holds(entry, series metadata.ID, s Slot) (holds, known bool) {
	to := series.Provider
	if to != metadata.TVDB && to != metadata.TMDB || !entryProvider(entry.Provider) {
		return false, false
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	unknown := false
	for _, i := range ix.byKey[key{p: entry.Provider, v: entry.Value}] {
		r := &ix.recs[i]
		if !slices.Contains(r.ids, series) {
			unknown = true
			continue
		}
		switch has, listed := r.holds(to, s); {
		case has && !listed && ix.later(series, r, s):
			known = true
		case has:
			return true, true
		case r.settles(to, s) || s.Season == 0 && slices.ContainsFunc(ix.byKey[key{p: to, v: series.Value}], func(o int) bool {
			// Of an entry placed among the specials only the first is sure.
			has, listed := ix.recs[o].holds(to, s)
			return has && (listed || s.Number == ix.recs[o].placement(to).Offset+1)
		}):
			known = true
		default:
			unknown = true
		}
	}
	return false, known && !unknown
}

// holds reports whether an episode of the entry leads to the slot. listed
// means a mapping row says so, rather than where the entry starts.
func (r *record) holds(to metadata.Provider, s Slot) (has, listed bool) {
	_, _, has, listed = r.source(to, s)
	return has, listed
}

// source is the entry's own episode that leads to the slot, with AniDB's
// season (1, or 0 for a special).
func (r *record) source(to metadata.Provider, s Slot) (season, episode int, has, listed bool) {
	leads := func(season, episode int) bool {
		if episode < 1 {
			return false
		}
		at, ok := r.mapEpisode(to, season, episode)
		if !ok {
			return false
		}
		n, ok := s.in(Season{Set: true, Number: at.Season, Absolute: at.Season == AbsoluteSeason})
		return ok && (at.Number == n || slices.Contains(at.Also, n))
	}
	for i := range r.mappings {
		m := &r.mappings[i]
		n, ok := s.in(m.target(to))
		if !ok {
			continue
		}
		for _, em := range m.Episodes {
			if slices.Contains(em.Targets, n) && leads(m.AniDBSeason, em.AniDB) {
				return m.AniDBSeason, em.AniDB, true, true
			}
		}
		if e := n - m.Offset; m.Range && e >= m.Start && (m.End == 0 || e <= m.End) && leads(m.AniDBSeason, e) {
			return m.AniDBSeason, e, true, true
		}
	}
	if p := r.placement(to); p != nil {
		if n, ok := s.in(p.Season); ok && leads(1, n-p.Offset) {
			return 1, n - p.Offset, true, false
		}
	}
	return 0, 0, false, false
}

// Translate says where an episode of one series is in the same series at
// another provider. from and to are TVDB or TMDB series; from may also be an
// AniDB, AniList, MAL or Kitsu entry, whose episodes count from 1. ok is false
// when the lists don't say, or say several things.
func (ix *Index) Translate(from, to metadata.ID, s Slot) (at Episode, ok bool) {
	if to.Provider != metadata.TVDB && to.Provider != metadata.TMDB {
		return Episode{}, false
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	for _, i := range ix.byKey[key{p: from.Provider, v: from.Value}] {
		r := &ix.recs[i]
		if !slices.Contains(r.ids, to) {
			continue
		}
		season, episode := s.Season, s.Number
		if !entryProvider(from.Provider) {
			var has, listed bool
			season, episode, has, listed = r.source(from.Provider, s)
			if !has || !listed && ix.later(from, r, s) {
				continue
			}
		}
		got, mapped := r.mapEpisode(to.Provider, season, episode)
		if !mapped {
			continue
		}
		if ok && (got.Season != at.Season || got.Number != at.Number || !slices.Equal(got.Also, at.Also)) {
			return Episode{}, false
		}
		at, ok = got, true
	}
	return at, ok
}

// settles reports whether not holding a slot means it isn't the entry's. The
// lists leave many specials out, and a series' absolute numbers may be missing.
func (r *record) settles(at metadata.Provider, s Slot) bool {
	p := r.placement(at)
	switch {
	case p == nil:
		return false
	case p.Season.Absolute:
		return s.Season != 0 && s.Absolute > 0
	}
	return s.Season != 0 || p.Season.Number == 0
}

// later reports whether another entry that starts later in the same season
// has the slot: the next cour. Films and extras placed there don't end one.
func (ix *Index) later(series metadata.ID, r *record, s Slot) bool {
	to := series.Provider
	from := r.placement(to)
	for _, i := range ix.byKey[key{p: to, v: series.Value}] {
		o := &ix.recs[i]
		p := o.placement(to)
		if p == nil || p.Season != from.Season || p.Offset <= from.Offset || o.typ != "" && o.typ != "TV" && o.typ != "ONA" {
			continue
		}
		if has, _ := o.holds(to, s); has {
			return true
		}
	}
	return false
}

// Override is a hand-made correction. Overrides win over both lists.
type Override struct {
	// Key is the AniDB, AniList, MAL or Kitsu ID of the entry to change.
	// When no entry has it, the override makes a new entry.
	Key metadata.ID
	// Set replaces every ID of each provider it lists (TMDB means the TV
	// series). An AniDB, AniList, MAL or Kitsu ID another entry holds is
	// taken from that entry (each entry has one per provider); TVDB and
	// TMDB series are shared by every entry of the series, so setting one
	// takes nothing from anyone.
	Set []metadata.ID
	// Unlink drops all IDs of these providers; unlinking TVDB or TMDB also
	// drops the placement, and TMDB also drops the films.
	Unlink []metadata.Provider
	// TMDBMovies, when not nil, replaces the films (empty clears them).
	TMDBMovies []metadata.ID
	// TVDB and TMDB, when not nil, replace the placement.
	TVDB, TMDB *Placement
	// Mappings, when not nil, replaces the episode mapping rows.
	Mappings []Mapping
	// Reason says why, for the user; required.
	Reason string
}

// Refused is an override Apply left out, and why.
type Refused struct {
	N      int // its position in the slice given to Apply, from 0
	Key    metadata.ID
	Reason string
}

func (r Refused) Error() string { return fmt.Sprintf("override %d (%s): %s", r.N+1, r.Key, r.Reason) }

// Apply replaces the overrides in force with ov (nil removes them all),
// applied in order on top of the lists. An invalid override is left out
// alone and returned with the reason; the others still apply.
func (ix *Index) Apply(ov []Override) []Refused {
	recs, refused := ix.apply(ov)
	ix.rebuild(recs)
	return refused
}

// Check applies ov to a copy of the lists, as Apply would, and returns
// what Apply would refuse. The index doesn't change.
func (ix *Index) Check(ov []Override) []Refused {
	_, refused := ix.apply(ov)
	return refused
}

func (ix *Index) apply(ov []Override) ([]record, []Refused) {
	ix.mu.RLock()
	recs := cloneRecords(ix.base)
	ix.mu.RUnlock()

	owner := map[metadata.ID]int{} // entry-level IDs to record index
	for i := range recs {
		for _, id := range recs[i].ids {
			if entryProvider(id.Provider) {
				owner[id] = i
			}
		}
	}
	var refused []Refused
	for n, o := range ov {
		if err := o.Check(); err != nil {
			refused = append(refused, Refused{N: n, Key: o.Key, Reason: err.Error()})
			continue
		}
		i, ok := owner[o.Key]
		if !ok {
			i = len(recs)
			recs = append(recs, record{})
			recs[i].add(o.Key.Provider, o.Key.Value)
			owner[o.Key] = i
		}
		r := &recs[i]
		for _, p := range o.Unlink {
			r.drop(p, owner)
			switch p {
			case metadata.TVDB:
				r.tvdb = nil
			case metadata.TMDB:
				r.tmdb, r.tmdbMovies = nil, nil
			}
		}
		set := map[metadata.Provider]bool{}
		for _, id := range o.Set {
			if j, taken := owner[id]; taken && j != i {
				// Overrides win: the other entry loses the ID.
				other := &recs[j]
				other.ids = slices.DeleteFunc(other.ids, func(x metadata.ID) bool { return x == id })
				other.setAniDB()
				if other.override == "" {
					other.override = fmt.Sprintf("%s moved to %s by a hand-made override (%s)", id, o.Key, o.Reason)
				}
				delete(owner, id)
			}
			if !set[id.Provider] {
				set[id.Provider] = true
				r.drop(id.Provider, owner)
			}
			r.add(id.Provider, id.Value)
			if entryProvider(id.Provider) {
				owner[id] = i
			}
			if id.Provider == metadata.TVDB {
				r.marker = ""
			}
		}
		if o.TMDBMovies != nil {
			r.tmdbMovies = slices.Clone(o.TMDBMovies)
		}
		if o.TVDB != nil {
			p := *o.TVDB
			r.tvdb = &p
		}
		if o.TMDB != nil {
			p := *o.TMDB
			r.tmdb = &p
		}
		if o.Mappings != nil {
			r.mappings = slices.Clone(o.Mappings)
		}
		r.setAniDB()
		r.override = o.Reason
	}
	return recs, refused
}

// setAniDB sets the entry's AniDB number from its IDs (0 if it has none).
func (r *record) setAniDB() {
	r.anidb = 0
	if id, ok := firstOf(r.ids, metadata.AniDB); ok {
		r.anidb, _ = strconv.Atoi(id)
	}
}

func (r *record) drop(p metadata.Provider, owner map[metadata.ID]int) {
	r.ids = slices.DeleteFunc(r.ids, func(id metadata.ID) bool {
		if id.Provider == p {
			delete(owner, id)
			return true
		}
		return false
	})
}

func firstOf(ids []metadata.ID, p metadata.Provider) (string, bool) {
	for _, id := range ids {
		if id.Provider == p {
			return id.Value, true
		}
	}
	return "", false
}

// Check says why o can't be applied, or nil. It needs nothing but o: an
// ID another entry holds is taken from it, never a reason to refuse.
func (o *Override) Check() error {
	if cleanText(o.Reason, 1024) == "" {
		return errors.New("an override needs a reason")
	}
	if !entryProvider(o.Key.Provider) {
		return fmt.Errorf("the key must be an AniDB, AniList, MAL or Kitsu ID, not %s", o.Key.Provider)
	}
	if err := checkID(o.Key); err != nil {
		return err
	}
	for _, id := range o.Set {
		if !slices.Contains(providerOrder, id.Provider) {
			return fmt.Errorf("the lists don't hold %s IDs", id.Provider)
		}
		if err := checkID(id); err != nil {
			return err
		}
	}
	for _, id := range o.TMDBMovies {
		if id.Provider != metadata.TMDB {
			return fmt.Errorf("TMDBMovies holds a %s ID", id.Provider)
		}
		if err := checkID(id); err != nil {
			return err
		}
	}
	for _, p := range o.Unlink {
		if !slices.Contains(providerOrder, p) {
			return fmt.Errorf("the lists don't hold %s IDs", p)
		}
	}
	for _, p := range []*Placement{o.TVDB, o.TMDB} {
		if p != nil && (!p.Season.Set || p.Offset < -maxOffset || p.Offset > maxOffset ||
			(!p.Season.Absolute && (p.Season.Number < 0 || p.Season.Number > maxSeason))) {
			return errors.New("a placement needs a season and an offset in range")
		}
	}
	for _, m := range o.Mappings {
		for _, em := range m.Episodes {
			if len(em.Targets) == 0 {
				return fmt.Errorf("mapping for AniDB episode %d has no target", em.AniDB)
			}
		}
	}
	return nil
}

// checkID applies the lists' own rules: IMDb IDs are tt numbers, every
// other provider's are positive numbers.
func checkID(id metadata.ID) error {
	if id.Provider == metadata.IMDb {
		if !imdbID(id.Value) {
			return fmt.Errorf("%q isn't an IMDb ID", cleanText(id.Value, 32))
		}
		return nil
	}
	if _, ok := positiveID(id.Value); !ok {
		return fmt.Errorf("%q isn't a valid %s ID", cleanText(id.Value, 32), id.Provider)
	}
	return nil
}
