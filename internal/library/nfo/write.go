package nfo

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const generatedMarker = "<!-- Curator generated metadata -->"

// outputField is a single known field and the XML to append for it. Family
// prevents aliases (title/name, plot/review, and so on) from overwriting
// metadata written by another application through the last-tag-wins rule.
type outputField struct {
	family string
	raw    []byte
}

type uniqueIDXML struct {
	Provider string `xml:"type,attr"`
	Default  bool   `xml:"default,attr"`
	Value    string `xml:",chardata"`
}

func family(name string) string {
	switch strings.ToLower(name) {
	case "name", "localtitle":
		return "title"
	case "sortname":
		return "sorttitle"
	case "review":
		return "plot"
	case "seasonnumber":
		return "season"
	case "absoluteepisode", "absolute":
		return "absolute_number"
	default:
		return strings.ToLower(name)
	}
}

func validDocument(d Document) error {
	if d.URLOnly || len(d.Records) == 0 || len(d.Records) > MaxRecords {
		return fmt.Errorf("%w: export needs actual metadata records", ErrInvalid)
	}
	slots := map[[2]int]bool{}
	for _, r := range d.Records {
		switch r.Kind {
		case Movie, Show, Season, Episode:
		default:
			return fmt.Errorf("%w: unknown record kind %q", ErrInvalid, r.Kind)
		}
		if len(d.Records) > 1 {
			if r.Kind != Episode || r.Season == nil || r.Episode == nil {
				return fmt.Errorf("%w: multi-episode export needs each season and episode number", ErrInvalid)
			}
			slot := [2]int{*r.Season, *r.Episode}
			if slots[slot] {
				return fmt.Errorf("%w: duplicate episode slot", ErrConflict)
			}
			slots[slot] = true
		}
		for _, n := range []*int{r.Season, r.Episode, r.Absolute} {
			if n != nil && (*n < 0 || *n > 1_000_000) {
				return fmt.Errorf("%w: invalid numbering", ErrInvalid)
			}
		}
		if r.Absolute != nil && *r.Absolute == 0 {
			return fmt.Errorf("%w: absolute number must be positive", ErrInvalid)
		}
		if r.Year < 0 || r.Year > 1_000_000 || r.Runtime < 0 || r.Runtime > 1_000_000 {
			return fmt.Errorf("%w: invalid year or runtime", ErrInvalid)
		}
	}
	return nil
}

// fieldsFor serialises only known, supplied metadata. Unknown, user or
// machine-local fields are never generated.
func fieldsFor(r Record, detail Detail) ([]outputField, error) {
	var fields []outputField
	var err error
	add := func(name string, v any) {
		if err != nil {
			return
		}
		var buf bytes.Buffer
		enc := xml.NewEncoder(&buf)
		err = enc.EncodeElement(v, xml.StartElement{Name: xml.Name{Local: name}})
		if err == nil {
			fields = append(fields, outputField{family: family(name), raw: buf.Bytes()})
		}
	}
	str := func(name, v string) {
		if strings.TrimSpace(v) != "" {
			add(name, v)
		}
	}
	num := func(name string, v *int) {
		if v != nil {
			add(name, strconv.Itoa(*v))
		}
	}

	// Basic title/numbering information is useful even in identification-only
	// mode; the IDs for an episode are its own, not its series' IDs.
	str("title", r.Title)
	str("originaltitle", r.OriginalTitle)
	str("sorttitle", r.SortTitle)
	str("showtitle", r.ShowTitle)
	if r.Year != 0 {
		add("year", r.Year)
	}
	num("season", r.Season)
	num("episode", r.Episode)
	num("absolute_number", r.Absolute)

	ids := map[string]map[string]bool{}
	var ordered []ProviderID
	var defaultKey string
	for _, in := range r.IDs {
		id, ok := normalizeID(in.Provider, in.Value)
		if !ok {
			return nil, fmt.Errorf("%w: invalid %s provider ID", ErrInvalid, in.Provider)
		}
		key := id.Provider + ":" + id.Value
		if in.Default {
			if defaultKey != "" && defaultKey != key {
				return nil, fmt.Errorf("%w: multiple default provider IDs", ErrConflict)
			}
			defaultKey = key
		}
		if ids[id.Provider] == nil {
			ids[id.Provider] = map[string]bool{}
		}
		if !ids[id.Provider][id.Value] {
			if len(ids[id.Provider]) != 0 && !multipleIDs(r.Kind, id.Provider) {
				return nil, fmt.Errorf("%w: multiple %s IDs for one %s record", ErrConflict, id.Provider, r.Kind)
			}
			ordered = append(ordered, id)
			ids[id.Provider][id.Value] = true
		}
	}
	for _, id := range ordered {
		add("uniqueid", uniqueIDXML{Provider: id.Provider, Default: defaultKey == id.Provider+":"+id.Value, Value: id.Value})
		// Legacy tags are single-valued; emitting one for a multi-ID
		// provider would give older consumers an arbitrary first ID.
		if len(ids[id.Provider]) == 1 {
			add(id.Provider+"id", id.Value)
		}
	}
	if detail == Full {
		for _, a := range r.Aliases {
			str("alias", a)
		}
		str("plot", r.Plot)
		str("tagline", r.Tagline)
		str("language", r.Language)
		str("premiered", r.Premiered)
		str("aired", r.Aired)
		str("releasedate", r.ReleaseDate)
		str("enddate", r.EndDate)
		str("status", r.Status)
		str("mpaa", r.MPAA)
		if r.Runtime != 0 {
			add("runtime", r.Runtime)
		}
		for _, list := range []struct {
			name   string
			values []string
		}{{"genre", r.Genres}, {"tag", r.Tags}, {"studio", r.Studios}, {"country", r.Countries}} {
			for _, v := range list.values {
				str(list.name, v)
			}
		}
		str("rating", r.LegacyRating)
		if len(r.Ratings) > 0 {
			add("ratings", struct {
				Ratings []Rating `xml:"rating"`
			}{r.Ratings})
		}
	} else if detail != IdentificationOnly {
		return nil, fmt.Errorf("%w: unknown export detail", ErrInvalid)
	}
	return fields, err
}

// Encode generates standard UTF-8 NFO XML. Multiple episode roots follow
// Kodi's multi-episode convention. All input metadata must already have
// been validated by the caller; only the explicitly supplied known fields
// are exported. No cache data or other service state is looked up here.
func Encode(w io.Writer, d Document, detail Detail) error {
	if err := validDocument(d); err != nil {
		return err
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(generatedMarker + "\n")
	for _, r := range d.Records {
		fields, err := fieldsFor(r, detail)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "<%s>\n", r.Kind)
		for _, f := range fields {
			b.WriteString("  ")
			b.Write(f.raw)
			b.WriteByte('\n')
			if b.Len() > MaxBytes {
				return ErrTooLarge
			}
		}
		fmt.Fprintf(&b, "</%s>\n", r.Kind)
	}
	if b.Len() > MaxBytes {
		return ErrTooLarge
	}
	// Also enforce our own parsing complexity limits on generated output.
	if _, _, err := parseBytes(b.Bytes()); err != nil {
		return err
	}
	_, err := w.Write(b.Bytes())
	return err
}

// MergeMissing conservatively augments existing XML with missing metadata
// fields. Existing XML bytes (including unknown elements, comments,
// playback state and user-authored values) remain untouched. It refuses
// conflicting provider IDs, locked metadata, differing record scopes or
// episode slots, and URL-only references. A caller may preview the output
// and explicitly approve the write. No existing value is overwritten.
func MergeMissing(existing []byte, desired Document, detail Detail) ([]byte, error) {
	if err := validDocument(desired); err != nil {
		return nil, err
	}
	doc, parsed, err := parseBytes(existing)
	if err != nil {
		return nil, err
	}
	if doc.URLOnly || len(parsed) != len(desired.Records) {
		return nil, fmt.Errorf("%w: sidecar has different record scope", ErrConflict)
	}
	var out bytes.Buffer
	offset := 0
	for i, p := range parsed {
		before, want := p.record, desired.Records[i]
		if before.Locked {
			return nil, fmt.Errorf("%w: metadata is locked", ErrProtected)
		}
		if before.Kind != want.Kind ||
			!compatibleNumber(before.Season, want.Season) ||
			!compatibleNumber(before.Episode, want.Episode) ||
			!compatibleNumber(before.Absolute, want.Absolute) ||
			(len(parsed) > 1 && (before.Season == nil || before.Episode == nil)) {
			return nil, fmt.Errorf("%w: different record scope or numbering", ErrConflict)
		}
		if before.EpisodeEnd != nil {
			return nil, fmt.Errorf("%w: one record covers several episodes", ErrConflict)
		}
		if len(before.Notes) != 0 {
			return nil, fmt.Errorf("%w: existing sidecar contains invalid metadata", ErrProtected)
		}
		if p.close < 0 {
			return nil, fmt.Errorf("%w: cannot safely extend a self-closing root", ErrProtected)
		}
		// Only new providers may be added. A different ID for a provider
		// already present is identification evidence needing review.
		haveIDs := map[string]map[string]bool{}
		hasDefault := false
		for _, id := range before.IDs {
			hasDefault = hasDefault || id.Default
			if haveIDs[id.Provider] == nil {
				haveIDs[id.Provider] = map[string]bool{}
			}
			haveIDs[id.Provider][id.Value] = true
		}
		// Preserve an unknown provider's default designation too.
		for _, f := range p.fields {
			if f.name.Space == "" && strings.EqualFold(f.name.Local, "uniqueid") {
				for _, a := range f.attrs {
					if a.Name.Space == "" && a.Name.Local == "default" &&
						(strings.EqualFold(a.Value, "true") || a.Value == "1") {
						hasDefault = true
					}
				}
			}
		}
		// A title-only sidecar can be a user's unrelated metadata. Don't
		// attach new identity IDs to visibly different titles without a
		// corroborating existing ID. A caller must resolve that conflict.
		differentTitle := before.Title != "" && want.Title != "" &&
			!strings.EqualFold(strings.TrimSpace(before.Title), strings.TrimSpace(want.Title))
		differentYear := before.Year != 0 && want.Year != 0 && before.Year != want.Year
		if differentTitle || differentYear {
			common := false
			for _, in := range want.IDs {
				if id, ok := normalizeID(in.Provider, in.Value); ok && haveIDs[id.Provider][id.Value] {
					common = true
				}
			}
			if !common && (before.Kind == Movie || before.Kind == Show) {
				return nil, fmt.Errorf("%w: different title or year without a corroborating provider ID", ErrConflict)
			}
		}
		var added []ProviderID
		for _, in := range want.IDs {
			id, ok := normalizeID(in.Provider, in.Value)
			if !ok {
				return nil, fmt.Errorf("%w: invalid %s provider ID", ErrInvalid, in.Provider)
			}
			if have, ok := haveIDs[id.Provider]; ok {
				if !have[id.Value] {
					return nil, fmt.Errorf("%w: conflicting %s ID", ErrConflict, id.Provider)
				}
				continue
			}
			id.Default = in.Default && !hasDefault
			added = append(added, id)
		}
		want.IDs = added
		fields, err := fieldsFor(want, detail)
		if err != nil {
			return nil, err
		}
		have := map[string]bool{}
		for _, f := range p.fields {
			if f.name.Space == "" && !strings.EqualFold(f.name.Local, "uniqueid") {
				have[family(f.name.Local)] = true
			}
		}
		out.Write(existing[offset:p.close])
		for _, f := range fields {
			if !have[f.family] {
				out.Write(f.raw)
				out.WriteByte('\n')
			}
		}
		offset = p.close
	}
	out.Write(existing[offset:])
	if out.Len() > MaxBytes {
		return nil, ErrTooLarge
	}
	if _, _, err := parseBytes(out.Bytes()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func compatibleNumber(a, b *int) bool {
	return a == nil || b == nil || *a == *b
}
