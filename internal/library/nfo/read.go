package nfo

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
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

func parseBytes(data []byte) (Document, []parsedRecord, error) {
	if len(data) > MaxBytes {
		return Document{}, nil, ErrTooLarge
	}
	bom := 0
	if bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}) {
		bom = 3
	}
	raw := data[bom:]
	if !utf8.Valid(raw) {
		return Document{}, nil, fmt.Errorf("%w: expected UTF-8", ErrInvalid)
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.HasPrefix(trimmed, []byte("<")) {
		if doc, ok := parseReference(string(trimmed)); ok {
			return doc, nil, nil
		}
		return Document{}, nil, ErrNotMetadata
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
			if t.Target != "xml" || depth != 0 || len(parsed) != 0 {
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
	doc := Document{}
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
	if p, ok := strings.CutSuffix(name, "id"); ok && knownProvider(p) {
		r.readID(p, v, name, false)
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
		if n := r.number(name, v, 1); n != nil {
			r.Runtime = *n
		}
	case "season":
		r.Season = r.recordNumber(r.Season, name, v, 0)
	case "episode":
		r.Episode = r.recordNumber(r.Episode, name, v, 0)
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
	id, ok := normalizeID(provider, value)
	if !ok {
		r.Notes = append(r.Notes, fmt.Sprintf("invalid %s ID in %s", provider, source))
		return
	}
	id.Source, id.Default = source, def
	for _, old := range r.IDs {
		if old.Provider == id.Provider && old.Value != id.Value &&
			!multipleIDs(r.Kind, id.Provider) {
			r.Notes = append(r.Notes, "conflicting "+id.Provider+" IDs")
			break
		}
	}
	r.IDs = append(r.IDs, id)
}

func (r *Record) number(field, v string, min int) *int {
	if v == "" {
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
