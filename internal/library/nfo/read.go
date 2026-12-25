package nfo

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// field retains spans into the original input. Updates can preserve arbitrary
// XML, including namespace prefixes, comments, user locks and playback data,
// verbatim rather than reconstructing the document from supported fields.
type field struct {
	name  xml.Name
	attrs []xml.Attr
	raw   []byte
}

type parsedRecord struct {
	record Record
	fields []field
	close  int // offset just before the closing root tag, -1 for self-closing
}

// Parse reads bounded UTF-8 XML or a recognised standalone provider URL.
// Consecutive episodedetails roots are supported for multi-episode files.
func Parse(r io.Reader) (Document, error) {
	data, err := readBounded(r)
	if err != nil {
		return Document{}, err
	}
	doc, _, err := parseBytes(data)
	return doc, err
}

func readBounded(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxBytes {
		return nil, ErrTooLarge
	}
	return b, nil
}

// metadataRoot finds the start of a metadata record. Text without one is a
// release group's notes or some other file, whatever its encoding.
var metadataRoot = regexp.MustCompile(`<(?:movie|tvshow|season|episodedetails)(?:[\s/>]|$)`)

// webLinks returns the lines of s when every one is a web address.
func webLinks(s string) ([]string, bool) {
	var links []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "https://") && !strings.HasPrefix(line, "http://") || strings.ContainsAny(line, " \t") {
			return nil, false
		}
		links = append(links, line)
	}
	return links, len(links) > 0
}

// parseLinks reads an NFO of nothing but web addresses. Radarr writes one
// for TMDB and one for IMDb. Addresses of unknown sites are ignored.
func parseLinks(s string) (Document, bool) {
	links, ok := webLinks(s)
	if !ok {
		return Document{}, false
	}
	var r Record
	for _, link := range links {
		ref, ok := parseReference(link)
		if !ok {
			continue
		}
		if r.Kind == Unknown {
			r.Kind = ref.Records[0].Kind
		}
		r.readLink(ref.Records[0])
	}
	if len(r.IDs) == 0 {
		return Document{}, false
	}
	return Document{URLOnly: true, Records: []Record{r}, Reader: ReaderVersion}, true
}

func parseBytes(data []byte) (Document, []parsedRecord, error) {
	if len(data) > MaxBytes {
		return Document{}, nil, ErrTooLarge
	}
	bom := 0
	if bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}) {
		bom = 3
	}
	raw := data[bom:]
	if bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}) {
		return Document{}, nil, fmt.Errorf("%w: expected UTF-8, found UTF-16", ErrInvalid)
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.HasPrefix(trimmed, []byte("<")) {
		if doc, ok := parseLinks(string(trimmed)); ok {
			return doc, nil, nil
		}
		return Document{}, nil, ErrNotMetadata
	}
	if !metadataRoot.Match(raw) {
		return Document{}, nil, ErrNotMetadata
	}
	if !utf8.Valid(raw) {
		return Document{}, nil, fmt.Errorf("%w: expected UTF-8", ErrInvalid)
	}
	// Kodi, Sonarr and Radarr allow web addresses after the XML. They
	// aren't XML themselves ("&" in a query), so take them off first.
	var links []string
	if end := bytes.LastIndexByte(raw, '>') + 1; end < len(raw) {
		if found, ok := webLinks(string(raw[end:])); ok {
			links, raw = found, raw[:end]
		}
	}

	dec := xml.NewDecoder(bytes.NewReader(raw))
	var parsed []parsedRecord
	var current parsedRecord
	var child field
	var childStart int
	depth := 0
	for i := 0; ; i++ {
		if i >= MaxTokens {
			return Document{}, nil, ErrTooLarge
		}
		before := int(dec.InputOffset()) + bom
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Document{}, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		after := int(dec.InputOffset()) + bom
		switch t := tok.(type) {
		case xml.Directive:
			return Document{}, nil, fmt.Errorf("%w: XML directives and DTDs are not allowed", ErrInvalid)
		case xml.ProcInst:
			if t.Target != "xml" || depth != 0 {
				return Document{}, nil, fmt.Errorf("%w: unexpected XML processing instruction", ErrInvalid)
			}
		case xml.StartElement:
			if depth == 0 {
				kind := Kind(t.Name.Local)
				if t.Name.Space != "" || (kind != Movie && kind != Show && kind != Season && kind != Episode) {
					return Document{}, nil, fmt.Errorf("%w: unsupported root %q", ErrNotMetadata, t.Name.Local)
				}
				if len(parsed) > 0 && (kind != Episode || parsed[0].record.Kind != Episode) {
					return Document{}, nil, fmt.Errorf("%w: only episode records may share an NFO", ErrInvalid)
				}
				if len(parsed) == MaxRecords {
					return Document{}, nil, ErrTooLarge
				}
				current = parsedRecord{record: Record{Kind: kind}, close: -1}
			} else if depth == 1 {
				child = field{name: t.Name, attrs: append([]xml.Attr(nil), t.Attr...)}
				childStart = before
			}
			depth++
			if depth > MaxDepth {
				return Document{}, nil, ErrTooLarge
			}
		case xml.EndElement:
			if depth == 2 {
				child.raw = data[childStart:after]
				current.fields = append(current.fields, child)
			}
			if depth == 1 {
				if bytes.HasPrefix(data[before:], []byte("</")) {
					current.close = before
				}
				for _, f := range current.fields {
					current.record.readField(f)
				}
				current.record.settleRange()
				parsed = append(parsed, current)
			}
			depth--
		case xml.CharData:
			if depth <= 1 && len(bytes.TrimSpace(t)) != 0 {
				return Document{}, nil, fmt.Errorf("%w: unexpected text outside metadata fields", ErrInvalid)
			}
		}
	}
	if depth != 0 || len(parsed) == 0 {
		return Document{}, nil, fmt.Errorf("%w: no complete metadata record", ErrInvalid)
	}
	// An address after an episode is its show's page, not the episode's.
	if r := &parsed[0].record; r.Kind == Movie || r.Kind == Show {
		for _, link := range links {
			if ref, ok := parseReference(link); ok {
				r.readLink(ref.Records[0])
			}
		}
	}
	doc := Document{Reader: ReaderVersion}
	for _, p := range parsed {
		doc.Records = append(doc.Records, p.record)
	}
	return doc, parsed, nil
}

func (r *Record) readField(f field) {
	if f.name.Space != "" {
		return // unknown namespace: keep raw, don't interpret
	}
	name := strings.ToLower(f.name.Local)
	var text struct {
		Value string `xml:",chardata"`
	}
	if err := xml.Unmarshal(f.raw, &text); err != nil {
		r.Notes = append(r.Notes, "could not read "+name)
		return
	}
	v := strings.TrimSpace(text.Value)
	// Typed IDs, and known legacy tags (not an unqualified numeric <id>).
	if name == "uniqueid" {
		var provider, def string
		for _, a := range f.attrs {
			if a.Name.Space != "" {
				continue
			}
			switch a.Name.Local {
			case "type":
				provider = a.Value
			case "default":
				def = a.Value
			}
		}
		r.readID(provider, v, name, strings.EqualFold(def, "true") || def == "1")
		return
	}
	if p, ok := strings.CutSuffix(name, "id"); ok && knownProvider(strings.TrimSuffix(p, "_")) {
		r.readID(strings.TrimSuffix(p, "_"), v, name, false)
		return
	}
	switch name {
	case "title", "name", "localtitle":
		r.Title = v
	case "originaltitle":
		r.OriginalTitle = v
	case "sorttitle", "sortname":
		r.SortTitle = v
	case "showtitle":
		r.ShowTitle = v
	case "alias":
		r.Aliases = append(r.Aliases, v)
	case "plot", "review":
		r.Plot = v
	case "tagline":
		r.Tagline = v
	case "language":
		r.Language = v
	case "status":
		r.Status = v
	case "mpaa":
		r.MPAA = v
	case "genre":
		r.Genres = append(r.Genres, v)
	case "tag":
		r.Tags = append(r.Tags, v)
	case "studio":
		r.Studios = append(r.Studios, v)
	case "country":
		r.Countries = append(r.Countries, v)
	case "premiered":
		r.Premiered = v
	case "aired":
		r.Aired = v
	case "releasedate":
		r.ReleaseDate = v
	case "enddate":
		r.EndDate = v
	case "year":
		if n := r.number(name, v, 1); n != nil {
			r.Year = *n
		}
	case "runtime":
		// Only descriptive, and written in many ways ("45 min"): a value
		// that can't be read says nothing against the rest.
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1_000_000 {
			r.Runtime = n
		}
	case "season", "seasonnumber":
		r.Season = r.recordNumber(r.Season, name, v, 0)
	case "episode":
		r.Episode = r.recordNumber(r.Episode, name, v, 0)
	case "episodenumberend":
		r.EpisodeEnd = r.recordNumber(r.EpisodeEnd, name, v, 1)
	case "absolute_number", "absoluteepisode", "absolute":
		r.Absolute = r.recordNumber(r.Absolute, name, v, 1)
	case "rating":
		r.LegacyRating = v
	case "ratings":
		var lists struct {
			Ratings []Rating `xml:"rating"`
		}
		if err := xml.Unmarshal(f.raw, &lists); err == nil {
			r.Ratings = append(r.Ratings, lists.Ratings...)
		}
	case "lockdata":
		r.Locked = r.Locked || strings.EqualFold(v, "true") || v == "1"
	case "lockedfields":
		// Some consumers use nested elements rather than plain text. Any
		// lockedfields element deserves conservative protection, even empty.
		r.Locked = true
	case "id":
		// Older Kodi movie files used a bare <id>tt...</id> for IMDb.
		if strings.HasPrefix(strings.ToLower(v), "tt") {
			r.readID("imdb", v, name, false)
		}
	}
}

func (r *Record) readID(provider, value, source string, def bool) {
	if !knownProvider(strings.TrimSpace(provider)) {
		return // unknown IDs remain untouched in existing XML
	}
	// Writers leave an ID they don't have empty, zero or -1.
	bare := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "tt")
	if strings.Trim(bare, "0") == "" || bare == "-1" {
		return
	}
	id, ok := normalizeID(provider, value)
	if !ok {
		r.Notes = append(r.Notes, fmt.Sprintf("invalid %s ID in %s", provider, source))
		return
	}
	id.Source, id.Default = source, def
	r.addID(id)
}

// readLink adds the ID of a provider's page, which must be for this kind.
func (r *Record) readLink(ref Record) {
	if ref.Kind != Unknown && r.Kind != Unknown && ref.Kind != r.Kind {
		r.Notes = append(r.Notes, fmt.Sprintf("its %s link is for a %s", ref.IDs[0].Provider, ref.Kind))
		return
	}
	r.addID(ref.IDs[0])
}

func (r *Record) addID(id ProviderID) {
	for _, old := range r.IDs {
		if old.Provider == id.Provider && old.Value != id.Value &&
			!multipleIDs(r.Kind, id.Provider) {
			r.Notes = append(r.Notes, "conflicting "+id.Provider+" IDs")
			break
		}
	}
	r.IDs = append(r.IDs, id)
}

// settleRange checks an episode range once both ends are known.
func (r *Record) settleRange() {
	if r.EpisodeEnd == nil {
		return
	}
	switch {
	case r.Episode == nil || *r.EpisodeEnd == *r.Episode:
		r.EpisodeEnd = nil
	case *r.EpisodeEnd < *r.Episode || *r.EpisodeEnd-*r.Episode >= MaxRecords:
		r.Notes = append(r.Notes, "invalid episodenumberend number")
		r.EpisodeEnd = nil
	}
}

// number reads a number of at least min. Writers use -1, and 0 where that
// isn't a possible value, for a number they don't know.
func (r *Record) number(field, v string, min int) *int {
	if v == "" || v == "-1" || min > 0 && strings.Trim(v, "0") == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > 1_000_000 {
		r.Notes = append(r.Notes, "invalid "+field+" number")
		return nil
	}
	return &n
}

func (r *Record) recordNumber(prior *int, field, v string, min int) *int {
	n := r.number(field, v, min)
	if n == nil {
		return prior
	}
	if prior != nil && *prior != *n {
		r.Notes = append(r.Notes, "conflicting "+field+" numbers")
		return prior
	}
	return n
}
