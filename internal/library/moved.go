package library

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// HoldFiles does something while nothing else that uses it looks at, or
// moves, a title's files: a scan mustn't see a file on its way as missing.
// It must not be nested.
func (s *Store) HoldFiles(ctx context.Context, title uuid.UUID, do func(context.Context) error) error {
	return s.pool.Hold(ctx, "curator files "+title.String(), true, do)
}

// FolderIdentity says which folder a title's is, for MoveFolder. It has to be
// written down first, so that a move that was cut short can be finished.
func (s *Store) FolderIdentity(ctx context.Context, t Title) (string, error) {
	files, err := s.Files(ctx, t.ID)
	if err != nil {
		return "", err
	}
	id, _, err := folderIdentity(t.Path, t.Path, files)
	return id, err
}

// MoveFolder renames a title's folder, and everything recorded in it follows.
// was is its FolderIdentity. After an error that isn't a refusal, doing it
// again finishes it.
func (s *Store) MoveFolder(ctx context.Context, t Title, to, was string) error {
	files, err := s.Files(ctx, t.ID)
	if err != nil {
		return err
	}
	conf, err := s.Confiner(ctx)
	if err != nil {
		return err
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var now Title
		if err := tx.NewSelect().Model(&now).Where("id = ?", t.ID).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if now.Path != t.Path {
			return refuse("the folder of " + t.Name + " has changed since")
		}
		other, err := tx.NewSelect().Model((*Title)(nil)).Where("path = ? AND id <> ?", to, t.ID).Exists(ctx)
		if err != nil {
			return err
		}
		if other {
			return refuse(to + " is another title's folder")
		}
		if err := recordMove(ctx, tx, t.Path, to); err != nil {
			return err
		}
		// The disk comes last: whatever fails before leaves it alone.
		_, err = moveFolder(conf, t.Path, to, files, was)
		return err
	})
}

// FileMoved has the records of a file follow it to another path. Its ID, its
// episodes and whether Curator wrote it stay. What a scan recorded at the new
// path meanwhile is the same file, and goes.
func FileMoved(ctx context.Context, tx bun.Tx, from, to string) error {
	for _, table := range []string{"media_files", "unmatched", "library_nfo_sidecars"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ?0 AS n USING ?0 AS o WHERE n.path = ?1 AND o.path = ?2`, bun.Ident(table), to, from); err != nil {
			return err
		}
	}
	for _, q := range []string{
		"UPDATE media_files SET path = ?, missing_since = NULL WHERE path = ?",
		"UPDATE unmatched SET path = ? WHERE path = ?",
		"UPDATE library_nfo_sidecars SET path = ? WHERE path = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, to, from); err != nil {
			return err
		}
	}
	return known(ctx, tx, to)
}

// known drops what a scan says about a file that it found before its record
// followed.
func known(ctx context.Context, tx bun.Tx, path string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM unmatched u WHERE u.path = ?0 AND EXISTS (SELECT 1 FROM media_files m WHERE m.path = ?0)", path)
	return err
}

// Dropped is what was known about an identical copy that went, and what that
// changed for the file that stays, for FileReturned.
type Dropped struct {
	File      json.RawMessage   `json:"file,omitempty"` // its row in media_files
	Episodes  []uuid.UUID       `json:"episodes,omitempty"`
	Unmatched []json.RawMessage `json:"unmatched,omitempty"` // of either
	Sidecar   json.RawMessage   `json:"sidecar,omitempty"`
	// The file that stays, if it had a record, and its episodes before and
	// after it got those of the copy.
	Stays  *uuid.UUID  `json:"stays,omitempty"`
	Before []uuid.UUID `json:"before,omitempty"`
	After  []uuid.UUID `json:"after,omitempty"`
}

// FileDropped is for a file that went because an identical one, last modified
// at modified, stays. That one keeps its own record and gets the episodes of
// the other, or its record if it has none.
func FileDropped(ctx context.Context, tx bun.Tx, from, stays string, modified time.Time) (Dropped, error) {
	var d Dropped
	var raw []byte
	err := tx.NewRaw(`SELECT jsonb_strip_nulls(jsonb_build_object(
		'file', (SELECT to_jsonb(m)::text FROM media_files m WHERE m.path = ?0),
		'sidecar', (SELECT to_jsonb(n)::text FROM library_nfo_sidecars n WHERE n.path = ?0),
		'unmatched', (SELECT jsonb_agg(to_jsonb(u)::text) FROM unmatched u WHERE u.path IN (?0, ?1)),
		'stays', (SELECT m.id FROM media_files m WHERE m.path = ?1)))`, from, stays).Scan(ctx, &raw)
	if err != nil {
		return d, err
	}
	// The rows are kept as text, with their nulls.
	var rows struct {
		File, Sidecar string
		Unmatched     []string
		Stays         *uuid.UUID
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return d, err
	}
	d.File, d.Sidecar, d.Stays = json.RawMessage(rows.File), json.RawMessage(rows.Sidecar), rows.Stays
	for _, u := range rows.Unmatched {
		d.Unmatched = append(d.Unmatched, json.RawMessage(u))
	}
	if d.Episodes, err = episodesAt(ctx, tx, from); err != nil {
		return d, err
	}
	if d.Before, err = episodesAt(ctx, tx, stays); err != nil {
		return d, err
	}
	for _, q := range []string{
		`INSERT INTO episode_files (file_id, episode_id, title_id)
			SELECT n.id, l.episode_id, n.title_id FROM media_files o JOIN episode_files l ON l.file_id = o.id
			JOIN media_files n ON n.path = ?1 AND n.title_id = o.title_id WHERE o.path = ?0
			ON CONFLICT DO NOTHING`,
		"DELETE FROM media_files o USING media_files n WHERE o.path = ?0 AND n.path = ?1",
		"UPDATE media_files SET path = ?1, modified_at = ?2, missing_since = NULL WHERE path = ?0",
		// Keep the survivor's old timestamp so a rescan can detect changed
		// content and schedule a new probe even when the size is unchanged.
		"UPDATE media_files SET missing_since = NULL WHERE path = ?1",
		// It's known now, if it wasn't.
		"DELETE FROM unmatched u WHERE u.path = ?0 OR u.path = ?1 AND EXISTS (SELECT 1 FROM media_files m WHERE m.path = ?1)",
		"DELETE FROM library_nfo_sidecars WHERE path = ?0",
	} {
		if _, err := tx.ExecContext(ctx, q, from, stays, modified.UTC()); err != nil {
			return d, err
		}
	}
	d.After, err = episodesAt(ctx, tx, stays)
	return d, err
}

func episodesAt(ctx context.Context, tx bun.Tx, path string) (out []uuid.UUID, err error) {
	err = tx.NewRaw("SELECT l.episode_id FROM episode_files l JOIN media_files m ON m.id = l.file_id WHERE m.path = ? ORDER BY 1", path).Scan(ctx, &out)
	return out, err
}

// FileReturned undoes FileDropped, now that the copy is back at from. What
// was changed since stays: the episodes of the file that stayed are put back
// only if they are still those it got then. That file is found by its record,
// since it may have moved.
func FileReturned(ctx context.Context, tx bun.Tx, d Dropped, from string) error {
	do := func(q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}
	if len(d.File) > 0 {
		row := string(d.File)
		// A scan may have found it already.
		if err := do("DELETE FROM media_files WHERE path = ?", from); err != nil {
			return err
		}
		// If the file that stayed got its record, that comes back as it is now,
		// unless it's for other content by then.
		res, err := tx.ExecContext(ctx, `UPDATE media_files m SET path = o.path, modified_at = o.modified_at, missing_since = NULL
			FROM jsonb_populate_record(NULL::media_files, ?::jsonb) o WHERE m.id = o.id AND m.size = o.size`, row)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			var id uuid.UUID
			err := tx.NewRaw(`INSERT INTO media_files SELECT o.* FROM jsonb_populate_record(NULL::media_files, ?0::jsonb
					|| CASE WHEN EXISTS (SELECT 1 FROM media_files WHERE id = (?0::jsonb->>'id')::uuid) THEN jsonb_build_object('id', ?1::text) ELSE '{}' END) o
				RETURNING id`, row, db.NewID().String()).Scan(ctx, &id)
			if err != nil {
				return err
			}
			for _, e := range d.Episodes {
				if err := do(`INSERT INTO episode_files (file_id, episode_id, title_id)
					SELECT m.id, e.id, m.title_id FROM media_files m JOIN episodes e ON e.title_id = m.title_id AND e.id = ? WHERE m.id = ?`, e, id); err != nil {
					return err
				}
			}
		}
	}
	if d.Stays != nil {
		var now []uuid.UUID
		if err := tx.NewRaw("SELECT episode_id FROM episode_files WHERE file_id = ? ORDER BY 1", *d.Stays).Scan(ctx, &now); err != nil {
			return err
		}
		if slices.Equal(now, d.After) {
			for _, e := range d.After {
				if !slices.Contains(d.Before, e) {
					if err := do("DELETE FROM episode_files WHERE file_id = ? AND episode_id = ?", *d.Stays, e); err != nil {
						return err
					}
				}
			}
		}
	}
	if err := known(ctx, tx, from); err != nil {
		return err
	}
	for _, u := range d.Unmatched {
		if err := do(`INSERT INTO unmatched SELECT u.* FROM jsonb_populate_record(NULL::unmatched, ?::jsonb) u
			WHERE NOT EXISTS (SELECT 1 FROM media_files m WHERE m.path = u.path) ON CONFLICT DO NOTHING`, string(u)); err != nil {
			return err
		}
	}
	if len(d.Sidecar) > 0 {
		// Whether Curator wrote it matters more than what a scan read since.
		if err := do("DELETE FROM library_nfo_sidecars WHERE path = ?", from); err != nil {
			return err
		}
		return do("INSERT INTO library_nfo_sidecars SELECT n.* FROM jsonb_populate_record(NULL::library_nfo_sidecars, ?::jsonb) n", string(d.Sidecar))
	}
	return nil
}
