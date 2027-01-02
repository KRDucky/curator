package library

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library/nfo"
)

type nfoPlacement struct {
	ids     []uuid.UUID
	pending [][2]int
	// Explicit slots are kept even for pending episodes, and can span
	// seasons in a multi-episode NFO.
	slots    [][2]int
	absolute map[[2]int]int
	season   *int
	used     bool
	problem  string
}

func (p nfoPlacement) same(other nfoPlacement) bool {
	return sameSet(p.ids, other.ids) && sameSet(p.pending, other.pending)
}

func sameSet[T comparable](a, b []T) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(x T) bool { return !slices.Contains(b, x) }) && !slices.ContainsFunc(b, func(x T) bool { return !slices.Contains(a, x) })
}

// placementForIDs returns known slots of a media-file association for
// comparison; missing IDs are left in ids and can't match a different set.
func placementForIDs(eps []Episode, ids []uuid.UUID, pending [][2]int) nfoPlacement {
	p := nfoPlacement{ids: ids, pending: pending}
	for _, e := range eps {
		if slices.Contains(ids, e.ID) {
			p.slots = append(p.slots, [2]int{e.Season, e.Number})
		}
	}
	p.slots = append(p.slots, pending...)
	return p
}

// nfoEpisodes places each episode record independently. Explicit source
// episode IDs are matched only against episodes of the current series,
// never searched in the title-ID namespace. IDs of other providers are
// retained in the sidecar index but cannot be confirmed by this store.
func nfoEpisodes(t Title, eps []Episode, obs []nfoObservation, notes *[]string) nfoPlacement {
	var out nfoPlacement
	var season *int
	for _, o := range obs {
		if o.Scope != nfo.Season || o.Err != nil {
			continue
		}
		for _, r := range o.Document.Records {
			if r.Kind == nfo.Season {
				for _, id := range r.IDs {
					switch id.Provider {
					case "anidb", "anilist", "mal", "kitsu":
						// These cour IDs are checked by the title resolver.
					default:
						note := fmt.Sprintf("%s: season %s:%s indexed but not verified as a title ID", o.Path, id.Provider, id.Value)
						if !slices.Contains(*notes, note) {
							*notes = append(*notes, note)
						}
					}
				}
			}
			if r.Kind != nfo.Season || r.Season == nil {
				continue
			}
			if season != nil && *season != *r.Season {
				out.problem = "NFO season folders disagree on the season number"
				return out
			}
			season = r.Season
		}
	}
	out.season = season
	for _, o := range obs {
		if o.Scope != nfo.Episode || o.Err != nil {
			continue
		}
		if o.Document.URLOnly {
			*notes = append(*notes, o.Path+": episode URL identity cannot be verified as a title ID")
		}
		if why := rangeIDProblem(t, eps, o.Document, season); why != "" {
			out.problem = o.Path + ": " + why
			return out
		}
		for _, r := range episodeRecords(o.Document) {
			if r.Kind != nfo.Episode {
				continue
			}
			p := episodeNFORecord(t, eps, r, season, o.Path, notes)
			if p.problem != "" {
				out.problem = p.problem
				return out
			}
			if len(p.slots) == 0 {
				if len(o.Document.Records) > 1 {
					out.problem = o.Path + ": multi-episode NFO has an unidentified episode"
					return out
				}
				continue // descriptive-only NFO; retain filename numbering
			}
			out.used = true
			for _, slot := range p.slots {
				if slices.Contains(out.slots, slot) {
					out.problem = fmt.Sprintf("%s: NFO repeats episode S%02dE%02d", o.Path, slot[0], slot[1])
					return out
				}
			}
			out.ids = append(out.ids, p.ids...)
			out.pending = append(out.pending, p.pending...)
			out.slots = append(out.slots, p.slots...)
			if r.Absolute != nil {
				if out.absolute == nil {
					out.absolute = map[[2]int]int{}
				}
				out.absolute[p.slots[0]] = *r.Absolute
			}
		}
	}
	return out
}

// episodeRecords gives each episode its own record. One record can cover a
// range; its date and absolute number are the first episode's, and its ID is
// checked by rangeIDProblem.
func episodeRecords(d nfo.Document) []nfo.Record {
	if len(d.Records) != 1 || d.Records[0].EpisodeEnd == nil || d.Records[0].Episode == nil {
		return d.Records
	}
	first := d.Records[0]
	last := *first.EpisodeEnd
	first.EpisodeEnd, first.IDs = nil, nil
	out := []nfo.Record{first}
	for n := *first.Episode + 1; n <= last; n++ {
		out = append(out, nfo.Record{Kind: nfo.Episode, Season: first.Season, Episode: &n})
	}
	return out
}

// rangeIDProblem checks the ID of a record covering several episodes. Writers
// keep the ID of any one of them, so it must be in the range, not first.
func rangeIDProblem(t Title, eps []Episode, d nfo.Document, season *int) string {
	if len(d.Records) != 1 || d.Records[0].EpisodeEnd == nil || d.Records[0].Episode == nil {
		return ""
	}
	r := d.Records[0]
	if r.Season != nil {
		season = r.Season
	}
	for _, id := range r.IDs {
		if id.Provider != string(t.EpisodeSource().Provider) {
			continue
		}
		i := slices.IndexFunc(eps, func(e Episode) bool { return e.SourceID != "" && e.SourceID == id.Value })
		if i < 0 {
			return fmt.Sprintf("episode ID %s:%s isn't a listed episode of this series", id.Provider, id.Value)
		}
		if e := eps[i]; season != nil && e.Season != *season || e.Number < *r.Episode || e.Number > *r.EpisodeEnd {
			return fmt.Sprintf("episode ID %s:%s is %s, outside the NFO's episodes %d to %d", id.Provider, id.Value, e.Code(), *r.Episode, *r.EpisodeEnd)
		}
	}
	return ""
}

func episodeNFORecord(t Title, eps []Episode, r nfo.Record, inheritedSeason *int, path string, notes *[]string) nfoPlacement {
	fail := func(reason string) nfoPlacement {
		return nfoPlacement{problem: path + ": " + reason, used: true}
	}
	season := r.Season
	if inheritedSeason != nil {
		if season != nil && *season != *inheritedSeason {
			return fail("episode and season NFOs disagree on the season")
		}
		if season == nil {
			season = inheritedSeason
		}
	}
	var byID *Episode
	for _, id := range r.IDs {
		if id.Provider != string(t.EpisodeSource().Provider) {
			note := fmt.Sprintf("%s: episode %s:%s not verified against the series' %s episode IDs", path, id.Provider, id.Value, t.EpisodeSource().Provider)
			if !slices.Contains(*notes, note) {
				*notes = append(*notes, note)
			}
			continue
		}
		var matched []Episode
		for _, ep := range eps {
			if ep.SourceID != "" && ep.SourceID == id.Value {
				matched = append(matched, ep)
			}
		}
		if len(matched) != 1 {
			return fail(fmt.Sprintf("episode ID %s:%s doesn't uniquely identify a listed episode of this series", id.Provider, id.Value))
		}
		if byID != nil && byID.ID != matched[0].ID {
			return fail("episode IDs disagree")
		}
		byID = &matched[0]
	}
	var parsed ParsedFile
	if season != nil && r.Episode != nil {
		parsed.Season, parsed.Episodes = season, []int{*r.Episode}
	} else if r.Absolute != nil {
		parsed.Absolute = []int{*r.Absolute}
	} else if byID != nil {
		s := byID.Season
		parsed.Season, parsed.Episodes = &s, []int{byID.Number}
	} else if r.Aired != "" {
		parsed.AirDate = r.Aired
	} else if r.Episode == nil && r.Absolute == nil && r.Aired == "" {
		return nfoPlacement{}
	} else {
		return fail("episode NFO has no complete numbering or verified episode ID")
	}
	ids, pending, problem := placeEpisodes(eps, parsed, t.EpisodeSource().Provider)
	if problem != "" {
		return fail(problem)
	}
	p := placementForIDs(eps, ids, pending)
	if len(p.slots) != 1 {
		return fail("episode NFO does not identify exactly one episode")
	}
	slot := p.slots[0]
	if season != nil && *season != slot[0] || r.Episode != nil && *r.Episode != slot[1] {
		return fail("episode NFO numbers disagree")
	}
	if byID != nil && (byID.Season != slot[0] || byID.Number != slot[1]) {
		return fail(fmt.Sprintf("episode ID identifies %s, but the NFO's numbering says S%02dE%02d", byID.Code(), slot[0], slot[1]))
	}
	// If the explicit numbering and absolute/date forms are both present,
	// check them against the provider when that information is available.
	for _, ep := range eps {
		if ep.Season != slot[0] || ep.Number != slot[1] {
			if r.Absolute != nil && ep.Absolute == *r.Absolute {
				return fail("absolute episode number belongs to another listed episode")
			}
			continue
		}
		if r.Absolute != nil && ep.Absolute != 0 && ep.Absolute != *r.Absolute {
			return fail("absolute episode number disagrees with the listed episode")
		}
		if r.Aired != "" && !ep.Aired.IsZero() && ep.Aired.UTC().Format("2006-01-02") != r.Aired {
			// Providers often differ by a day. The number or ID has already
			// identified the episode, so the date is only worth a note.
			note := fmt.Sprintf("%s: air date %s differs from the listed %s", path, r.Aired, ep.Aired.UTC().Format("2006-01-02"))
			if !slices.Contains(*notes, note) {
				*notes = append(*notes, note)
			}
		}
	}
	return p
}

// settleNFOPlacement uses NFO numbering when there is no readable file
// numbering. If the name independently identifies episodes, it must agree;
// in anime a precise NFO can disambiguate a valid cour-relative reading.
func (s *Service) settleNFOPlacement(t Title, eps []Episode, ev []Evidence, parsed ParsedFile, filenameProblem string, n nfoPlacement) string {
	if n.problem != "" || !n.used {
		return n.problem
	}
	if len(parsed.Episodes) == 0 && len(parsed.Absolute) == 0 && parsed.AirDate == "" {
		// Opaque files may inherit a season from a parent folder, without
		// spelling an episode number. A precise sidecar can complete it.
		if len(parsed.Specials) > 0 || strings.Contains(filenameProblem, "several seasons") {
			return "NFO episode numbering disagrees with the filename: " + filenameProblem
		}
		if parsed.Season != nil && slices.ContainsFunc(n.slots, func(slot [2]int) bool { return slot[0] != *parsed.Season }) {
			return "NFO episode numbering disagrees with the filename's season"
		}
		return ""
	}
	ids, pending, problem := placeEpisodes(eps, parsed, t.EpisodeSource().Provider)
	if problem == "" && n.same(placementForIDs(eps, ids, pending)) {
		return ""
	}
	if parsed.Season == nil && len(parsed.Absolute) > 0 {
		for _, r := range s.courReadings(t, eps, ev, parsed.Absolute) {
			if r.ids != nil && n.same(placementForIDs(eps, r.ids, nil)) {
				return ""
			}
		}
	}
	return "NFO episode numbering disagrees with the filename; pick the episode"
}

// keepNFOPlacement records a same-season placement in the historic parsed
// fields; for cross-season files NFOSlots preserves all explicit slots.
func keepNFOPlacement(p *ParsedFile, n nfoPlacement) {
	p.NFOSlots = n.slots
	p.Note = "episode numbering confirmed by local NFO"
	if len(n.slots) == 0 {
		return
	}
	season := n.slots[0][0]
	if slices.ContainsFunc(n.slots, func(slot [2]int) bool { return slot[0] != season }) {
		return
	}
	p.Season = &season
	p.Episodes = nil
	for _, slot := range n.slots {
		p.Episodes = append(p.Episodes, slot[1])
	}
}

func seasonNFOProblem(n nfoPlacement, eps []Episode, ids []uuid.UUID, pending [][2]int) string {
	if n.season == nil {
		return ""
	}
	p := placementForIDs(eps, ids, pending)
	if slices.ContainsFunc(p.slots, func(slot [2]int) bool { return slot[0] != *n.season }) {
		return "season NFO disagrees with the file's episode associations"
	}
	return ""
}
