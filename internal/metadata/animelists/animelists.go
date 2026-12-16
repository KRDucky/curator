package animelists

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// AbsoluteSeason stands for a season of "a" in Anime-Lists: the episodes
// use the series' absolute numbering, not one season's.
const AbsoluteSeason = -1

// Season is a TVDB or TMDB season as the lists give it.
type Season struct {
	Number   int  // season number; AbsoluteSeason when Absolute
	Absolute bool // "a": absolute episode numbering across seasons
	Set      bool // false when the list gives no season
}

// parseSeason reads "", "a" or a season number.
func parseSeason(s string) (Season, bool) {
	s = strings.TrimSpace(s)
	switch s {
	case "":
		return Season{}, true
	case "a", "A":
		return Season{Number: AbsoluteSeason, Absolute: true, Set: true}, true
	}
	v, ok := smallInt(s, maxSeason)
	if !ok || v < 0 {
		return Season{}, false
	}
	return Season{Number: v, Set: true}, true
}

// Mapping is one <mapping> row of an Anime-Lists entry: AniDB episodes of
// one AniDB season placed in a TVDB and/or TMDB season.
type Mapping struct {
	AniDBSeason int    // 1 regular episodes, 0 specials (other values are rare)
	TVDBSeason  Season // not Set for TMDB-only rows
	TMDBSeason  Season // not Set for TVDB-only rows
	// Range rows: AniDB episodes Start to End (End 0: no end) land at
	// episode+Offset. Range is false for rows that only list episodes.
	Range      bool
	Start, End int
	Offset     int
	// Episodes are the ";a-b;" pairs. They win over Range and the entry's
	// default season.
	Episodes []EpisodeMap
}

// EpisodeMap places one AniDB episode. Targets has one episode, several
// when the AniDB episode spans more ("1-1+2"), or just 0 when it has no
// equivalent.
type EpisodeMap struct {
	AniDB   int
	Targets []int
}

// SpecialBefore is one <before> pair: AniDB special Special is shown
// before regular episode Episode.
type SpecialBefore struct {
	Special, Episode int
}

// Supplemental is an entry's <supplemental-info>: extra credits the
// maintainers add to AniDB's own. Replace means they replace AniDB's.
type Supplemental struct {
	Replace   bool
	Studios   []string
	Genres    []string
	Directors []string
	Credits   []string // writers
	Fanart    []string // image URLs as given (often old http TVDB links)
}

// AniDBEntry is one <anime> entry of anime-list-master.xml.
type AniDBEntry struct {
	AniDBID int
	Name    string
	// TVDBID is the TVDB series, 0 when there is none. TVDBMarker then
	// holds the list's word for why, lower-cased: "movie", "ova",
	// "hentai", "tv special", "music video", "web", "other", "unknown";
	// both are empty when the entry isn't mapped yet.
	TVDBID     int
	TVDBMarker string
	TVDBSeason Season // defaulttvdbseason
	TVDBOffset int    // episodeoffset
	TMDBTV     int
	TMDBSeason Season
	TMDBOffset int
	TMDBMovies []int    // tmdbid, comma list
	IMDbIDs    []string // imdbid, comma list
	Mappings   []Mapping
	Before     []SpecialBefore
	Supplement *Supplemental
	// Notes say which values were dropped as malformed.
	Notes []string
}

// ParseAnimeLists reads anime-list-master.xml. It streams the file, so
// memory follows the entries kept, not the input. A file over MaxInput or
// with more than MaxEntries entries is refused; so is one whose root isn't
// <anime-list> (an HTML error page, say) or that has no entries. Unknown
// elements are skipped; malformed values are dropped with a note on the
// entry, and entries without a valid AniDB ID are dropped.
func ParseAnimeLists(r io.Reader) ([]AniDBEntry, error) {
	return parseAnimeLists(r, MaxInput, MaxEntries)
}

func parseAnimeLists(r io.Reader, maxInput int64, maxEntries int) ([]AniDBEntry, error) {
	d := xml.NewDecoder(&capped{r: r, n: maxInput})
	root, err := firstElement(d)
	if err != nil {
		return nil, err
	}
	if root.Name.Local != "anime-list" {
		return nil, fmt.Errorf("anime-lists: root element is <%s>, not <anime-list>", cleanText(root.Name.Local, 32))
	}
	var out []AniDBEntry
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, xmlErr(err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local != "anime" {
				if err := d.Skip(); err != nil {
					return nil, xmlErr(err)
				}
				continue
			}
			if len(out) >= maxEntries {
				return nil, fmt.Errorf("anime-lists: %w", ErrTooManyEntries)
			}
			e, ok, err := parseAnime(d, t)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, e)
			}
		case xml.EndElement:
			if err := expectEOF(d); err != nil {
				return nil, err
			}
			if len(out) == 0 {
				return nil, fmt.Errorf("anime-lists: %w", ErrEmpty)
			}
			return out, nil
		}
	}
}

func xmlErr(err error) error {
	if errors.Is(err, ErrTooLarge) {
		return fmt.Errorf("anime-lists: %w", ErrTooLarge)
	}
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("anime-lists: malformed XML: %w", err)
}

// firstElement skips the prolog and returns the root element.
func firstElement(d *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := d.Token()
		if err != nil {
			return xml.StartElement{}, xmlErr(err)
		}
		if s, ok := tok.(xml.StartElement); ok {
			return s, nil
		}
	}
}

// expectEOF allows only whitespace, comments and processing instructions
// after the root element.
func expectEOF(d *xml.Decoder) error {
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return xmlErr(err)
		}
		switch t := tok.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return errors.New("anime-lists: malformed XML: text after the root element")
			}
		case xml.StartElement:
			return errors.New("anime-lists: malformed XML: second root element")
		}
	}
}

func attr(s xml.StartElement, name string) string {
	for _, a := range s.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// readText returns an element's text, capped at max bytes, and consumes
// the element. Child elements are skipped.
func readText(d *xml.Decoder, max int) (string, error) {
	var b strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.CharData:
			if b.Len() < max {
				b.Write(t[:min(len(t), max-b.Len())])
			}
		case xml.StartElement:
			if err := d.Skip(); err != nil {
				return "", err
			}
		case xml.EndElement:
			return b.String(), nil
		}
	}
}

// parseAnime reads one <anime> element. ok is false when the entry has no
// usable AniDB ID.
func parseAnime(d *xml.Decoder, start xml.StartElement) (AniDBEntry, bool, error) {
	var e AniDBEntry
	var n notes
	id, idOK := positiveID(strings.TrimSpace(attr(start, "anidbid")))
	e.AniDBID = id

	tvdb := strings.TrimSpace(attr(start, "tvdbid"))
	if v, ok := positiveID(tvdb); ok {
		e.TVDBID = v
	} else if tvdb != "" {
		m := strings.ToLower(cleanText(tvdb, 32))
		if strings.ContainsFunc(m, func(r rune) bool { return r >= '0' && r <= '9' }) {
			n.add("tvdbid %q isn't a TVDB ID", m)
		} else {
			e.TVDBMarker = m
		}
	}
	e.TVDBSeason = season(attr(start, "defaulttvdbseason"), "defaulttvdbseason", &n)
	e.TVDBOffset = offset(attr(start, "episodeoffset"), "episodeoffset", &n)
	if s := strings.TrimSpace(attr(start, "tmdbtv")); s != "" {
		if v, ok := positiveID(s); ok {
			e.TMDBTV = v
		} else {
			n.add("tmdbtv %q isn't a TMDB ID", cleanText(s, 32))
		}
	}
	e.TMDBSeason = season(attr(start, "tmdbseason"), "tmdbseason", &n)
	e.TMDBOffset = offset(attr(start, "tmdboffset"), "tmdboffset", &n)
	for _, s := range splitList(attr(start, "tmdbid")) {
		if v, ok := positiveID(s); ok {
			if len(e.TMDBMovies) < maxListIDs {
				e.TMDBMovies = appendUnique(e.TMDBMovies, v)
			}
		} else {
			n.add("tmdbid %q isn't a TMDB ID", cleanText(s, 32))
		}
	}
	for _, s := range splitList(attr(start, "imdbid")) {
		if imdbID(s) {
			if len(e.IMDbIDs) < maxListIDs {
				e.IMDbIDs = appendUnique(e.IMDbIDs, s)
			}
		} else {
			n.add("imdbid %q isn't an IMDb ID", cleanText(s, 32))
		}
	}

	for {
		tok, err := d.Token()
		if err != nil {
			return e, false, xmlErr(err)
		}
		switch t := tok.(type) {
		case xml.EndElement:
			e.Notes = n
			return e, idOK, nil
		case xml.StartElement:
			var err error
			switch t.Name.Local {
			case "name":
				var s string
				s, err = readText(d, maxName*2)
				e.Name = cleanText(s, maxName)
			case "mapping-list":
				err = parseMappings(d, &e, &n)
			case "before":
				var s string
				s, err = readText(d, 64<<10)
				e.Before = parseBefore(s, &n)
			case "supplemental-info":
				e.Supplement, err = parseSupplemental(d, t)
			default:
				err = d.Skip()
			}
			if err != nil {
				return e, false, xmlErr(err)
			}
		}
	}
}

func season(s, field string, n *notes) Season {
	v, ok := parseSeason(s)
	if !ok {
		n.add("%s %q isn't a season", field, cleanText(s, 32))
	}
	return v
}

func offset(s, field string, n *notes) int {
	if strings.TrimSpace(s) == "" {
		return 0
	}
	v, ok := smallInt(s, maxOffset)
	if !ok {
		n.add("%s %q isn't an offset", field, cleanText(s, 32))
	}
	return v
}

// splitList splits a comma list, dropping empty items ("tt1,tt2,").
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
		if len(out) > maxListIDs*2 {
			break
		}
	}
	return out
}

func appendUnique[T comparable](s []T, v T) []T {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

func parseMappings(d *xml.Decoder, e *AniDBEntry, n *notes) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if t.Name.Local != "mapping" {
				if err := d.Skip(); err != nil {
					return err
				}
				continue
			}
			text, err := readText(d, 64<<10)
			if err != nil {
				return err
			}
			if len(e.Mappings) >= maxMappings {
				n.add("more than %d mapping rows; the rest are ignored", maxMappings)
				continue
			}
			if m, ok := parseMapping(t, text, n); ok {
				e.Mappings = append(e.Mappings, m)
			}
		}
	}
}

func parseMapping(t xml.StartElement, text string, n *notes) (Mapping, bool) {
	var m Mapping
	as, ok := smallInt(attr(t, "anidbseason"), maxSeason)
	if !ok || as < 0 {
		n.add("mapping anidbseason %q isn't a season", cleanText(attr(t, "anidbseason"), 32))
		return m, false
	}
	m.AniDBSeason = as
	var okT, okM bool
	m.TVDBSeason, okT = parseSeason(attr(t, "tvdbseason"))
	m.TMDBSeason, okM = parseSeason(attr(t, "tmdbseason"))
	if !okT || !okM || (!m.TVDBSeason.Set && !m.TMDBSeason.Set) {
		n.add("mapping row for AniDB season %d has no valid target season", as)
		return m, false
	}
	start, end, off := attr(t, "start"), attr(t, "end"), attr(t, "offset")
	if start != "" || end != "" || off != "" {
		m.Range = true
		m.Start, m.End = 1, 0
		var ok1, ok2, ok3 = true, true, true
		if start != "" {
			m.Start, ok1 = smallInt(start, maxEpisode)
		}
		if end != "" {
			m.End, ok2 = smallInt(end, maxEpisode)
		}
		if off != "" {
			m.Offset, ok3 = smallInt(off, maxOffset)
		}
		if !ok1 || !ok2 || !ok3 || m.Start < 0 || m.End < 0 || (m.End != 0 && m.End < m.Start) {
			n.add("mapping range %q-%q offset %q is malformed", cleanText(start, 16), cleanText(end, 16), cleanText(off, 16))
			m.Range, m.Start, m.End, m.Offset = false, 0, 0, 0
		}
	}
	m.Episodes = parsePairs(text, "mapping", n)
	if !m.Range && len(m.Episodes) == 0 {
		return m, false
	}
	return m, true
}

// parsePairs reads ";1-5;2-6+7;" (leading and trailing semicolons optional).
func parsePairs(text, what string, n *notes) []EpisodeMap {
	var out []EpisodeMap
	for _, seg := range strings.Split(text, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if len(out) >= maxEpisodeMap {
			n.add("%s has more than %d pairs; the rest are ignored", what, maxEpisodeMap)
			break
		}
		from, to, ok := strings.Cut(seg, "-")
		a, okA := smallInt(from, maxEpisode)
		if !ok || !okA || a < 0 {
			n.add("%s pair %q is malformed", what, cleanText(seg, 32))
			continue
		}
		em := EpisodeMap{AniDB: a}
		for _, p := range strings.Split(to, "+") {
			v, ok := smallInt(p, maxEpisode)
			if !ok || v < 0 || len(em.Targets) >= maxTargets {
				em.Targets = nil
				break
			}
			em.Targets = append(em.Targets, v)
		}
		if len(em.Targets) == 0 {
			n.add("%s pair %q is malformed", what, cleanText(seg, 32))
			continue
		}
		out = append(out, em)
	}
	return out
}

func parseBefore(text string, n *notes) []SpecialBefore {
	var out []SpecialBefore
	for _, p := range parsePairs(text, "before", n) {
		out = append(out, SpecialBefore{Special: p.AniDB, Episode: p.Targets[0]})
	}
	return out
}

func parseSupplemental(d *xml.Decoder, start xml.StartElement) (*Supplemental, error) {
	s := &Supplemental{Replace: strings.EqualFold(strings.TrimSpace(attr(start, "replace")), "true")}
	add := func(list *[]string, v string) {
		if v = cleanText(v, maxName); v != "" && len(*list) < maxSupplement {
			*list = append(*list, v)
		}
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return s, nil
		case xml.StartElement:
			if t.Name.Local == "fanart" {
				if err := parseFanart(d, s); err != nil {
					return nil, err
				}
				continue
			}
			text, err := readText(d, maxName*2)
			if err != nil {
				return nil, err
			}
			switch t.Name.Local {
			case "studio":
				add(&s.Studios, text)
			case "genre":
				add(&s.Genres, text)
			case "director":
				add(&s.Directors, text)
			case "credits":
				add(&s.Credits, text)
			}
		}
	}
}

func parseFanart(d *xml.Decoder, s *Supplemental) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			text, err := readText(d, 2048)
			if err != nil {
				return err
			}
			u := strings.TrimSpace(text)
			if t.Name.Local == "thumb" && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) &&
				len(u) <= 1024 && !strings.ContainsAny(u, " \t\r\n") && len(s.Fanart) < maxSupplement {
				s.Fanart = append(s.Fanart, u)
			}
		}
	}
}
