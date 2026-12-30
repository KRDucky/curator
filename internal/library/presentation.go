package library

import (
	"context"
	"encoding/json"

	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
)

type TitleDisplay struct {
	metadata.Presentation
	Local    []nfo.Record
	Selected map[string]string
}

// Do not attach a sidecar's information to the title just because the
// folder matches. Require at least one linked ID and no conflicting IDs.
func (s *Store) Display(ctx context.Context, t Title, p metadata.Presentation) (TitleDisplay, error) {
	out := TitleDisplay{Presentation: p, Selected: map[string]string{}}
	var docs []string
	err := s.db.NewRaw(`SELECT document::text FROM library_nfo_sidecars WHERE root_folder_id=? AND title_path=? AND scope IN ('movie','tvshow') AND read_error='' ORDER BY path LIMIT 10`, t.RootFolderID, t.Path).Scan(ctx, &docs)
	if err != nil {
		return out, err
	}
	for _, raw := range docs {
		var doc nfo.Document
		if json.Unmarshal([]byte(raw), &doc) != nil {
			continue
		}
		for _, r := range doc.Records {
			if (t.Kind == metadata.Movie && r.Kind != nfo.Movie) || (t.Kind == metadata.Series && r.Kind != nfo.Show) {
				continue
			}
			if matchesLocal(r.IDs, p.IDs) {
				out.Local = append(out.Local, r)
			}
		}
	}
	var rows []struct{ Key, Value string }
	err = s.db.NewRaw("SELECT key,value#>>'{}' AS value FROM settings WHERE key IN (?, ?, ?)", artKey(t, "poster"), artKey(t, "background"), artKey(t, "logo")).Scan(ctx, &rows)
	for _, r := range rows {
		for _, k := range []string{"poster", "background", "logo"} {
			if r.Key == artKey(t, k) {
				out.Selected[k] = r.Value
			}
		}
	}
	return out, err
}
func artKey(t Title, kind string) string { return "art." + t.ID.String() + "." + kind }
func (s *Store) SelectArt(ctx context.Context, t Title, kind, url string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES (?,to_jsonb(?::text)) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=now()", artKey(t, kind), url)
	return err
}

func matchesLocal(ids []nfo.ProviderID, knownIDs []metadata.ID) bool {
	// Require a verified match. Unknown providers add no evidence,
	// but a disagreement with a linked provider vetoes the record.
	valid := false
	for _, id := range ids {
		linked, matched := false, false
		for _, known := range knownIDs {
			if string(known.Provider) == id.Provider {
				linked = true
				matched = matched || known.Value == id.Value
			}
		}
		if linked && !matched {
			valid = false
			break
		}
		valid = valid || matched
	}
	return valid
}
