package anidb

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// Named is an anime the title list knows by some name.
type Named struct {
	ID   metadata.ID
	Name string // its main title
}

// names is the title list by comparable name, rebuilt when the stored list
// changes.
type names struct {
	at    time.Time
	main  map[int]string
	byKey map[string][]int
}

// readTitles parses the title list. Short titles are left out: they're
// abbreviations that many anime share.
func readTitles(body []byte, key func(string) string) (*names, error) {
	n := &names{main: map[int]string{}, byKey: map[string][]int{}}
	dec := xml.NewDecoder(bytes.NewReader(body))
	root := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if el.Name.Local == "animetitles" {
			root = true
			continue
		}
		if !root || el.Name.Local != "anime" {
			return nil, fmt.Errorf("unexpected <%s>", el.Name.Local)
		}
		var a struct {
			ID     int       `xml:"aid,attr"`
			Titles []xmlName `xml:"title"`
		}
		if err := dec.DecodeElement(&a, &el); err != nil {
			return nil, err
		}
		if a.ID < 1 {
			continue
		}
		for _, t := range a.Titles {
			name := strings.TrimSpace(t.Text)
			if name == "" || t.Type == "short" {
				continue
			}
			if t.Type == "main" || n.main[a.ID] == "" { // the first name until there's a main one
				n.main[a.ID] = name
			}
			if k := key(name); k != "" && !slices.Contains(n.byKey[k], a.ID) {
				n.byKey[k] = append(n.byKey[k], a.ID)
			}
		}
	}
	if len(n.main) == 0 {
		return nil, errors.New("it has no titles")
	}
	return n, nil
}

// storeTitles replaces the title list. One that doesn't parse, or has under
// half the anime of the stored one, is refused and the old copy stays.
func (s *Service) storeTitles(ctx context.Context, body []byte) error {
	n, err := readTitles(body, s.key)
	if err != nil {
		return fmt.Errorf("the title list is broken, so the earlier copy is kept: %w", err)
	}
	var had int
	if err := s.db.NewRaw("SELECT entries FROM anidb_titles").Scan(ctx, &had); err != nil && !db.IsNoRows(err) {
		return err
	}
	if len(n.main)*2 < had {
		return fmt.Errorf("the title list has only %d anime where the earlier one has %d, so the earlier copy is kept", len(n.main), had)
	}
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	if _, err := z.Write(body); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	_, err = s.db.NewRaw(`INSERT INTO anidb_titles (body, entries, fetched_at) VALUES (?, ?, ?)
		ON CONFLICT (single) DO UPDATE SET body = EXCLUDED.body, entries = EXCLUDED.entries, fetched_at = EXCLUDED.fetched_at`,
		packed.Bytes(), len(n.main), s.now()).Exec(ctx)
	return err
}

// Named finds the anime that have a name in any language, synonyms included.
// A match is evidence, not proof. ok is false while there's no title list or
// AniDB is switched off.
func (s *Service) Named(ctx context.Context, name string) (found []Named, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var at time.Time
	err = s.db.NewRaw("SELECT t.fetched_at FROM anidb_titles t, anidb_state st WHERE st.enabled").Scan(ctx, &at)
	if db.IsNoRows(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if s.names == nil || !s.names.at.Equal(at) {
		var packed []byte
		if err := s.db.NewRaw("SELECT body, fetched_at FROM anidb_titles").Scan(ctx, &packed, &at); err != nil {
			return nil, false, err
		}
		body, err := unpack(bytes.NewReader(packed), maxTitles)
		if err != nil {
			return nil, false, fmt.Errorf("stored AniDB title list: %w", err)
		}
		n, err := readTitles(body, s.key)
		if err != nil {
			return nil, false, fmt.Errorf("stored AniDB title list: %w", err)
		}
		n.at = at
		s.names = n
	}
	k := s.key(name)
	if k == "" {
		return nil, true, nil
	}
	for _, aid := range s.names.byKey[k] {
		found = append(found, Named{ID: anidbID(aid), Name: s.names.main[aid]})
	}
	return found, true, nil
}
