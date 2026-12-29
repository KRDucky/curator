package library

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// HoldFiles does something while nothing else that uses it looks at, or
// moves, a title's files: a scan mustn't see a file on its way as missing.
// It must not be nested.
func (s *Store) HoldFiles(ctx context.Context, title uuid.UUID, do func(context.Context) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	key := "curator files " + title.String()
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock(hashtextextended(?, 0))", key); err != nil {
		return err
	}
	defer func() {
		// Even when ctx is over: the connection goes back to the pool.
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock(hashtextextended(?, 0))", key)
	}()
	return do(ctx)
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
	return nil
}

// FileDropped is for a file that went because an identical one, last modified
// at modified, stays. That one keeps its own record and gets the episodes of
// the other, or its record if it has none.
func FileDropped(ctx context.Context, tx bun.Tx, from, stays string, modified time.Time) error {
	for _, q := range []string{
		`INSERT INTO episode_files (file_id, episode_id, title_id)
			SELECT n.id, l.episode_id, n.title_id FROM media_files o JOIN episode_files l ON l.file_id = o.id
			JOIN media_files n ON n.path = ?1 AND n.title_id = o.title_id WHERE o.path = ?0
			ON CONFLICT DO NOTHING`,
		"DELETE FROM media_files o USING media_files n WHERE o.path = ?0 AND n.path = ?1",
		"UPDATE media_files SET path = ?1, modified_at = ?2, missing_since = NULL WHERE path = ?0",
		// It's known now, if it wasn't.
		"DELETE FROM unmatched u WHERE u.path = ?0 OR u.path = ?1 AND EXISTS (SELECT 1 FROM media_files m WHERE m.path = ?1)",
		"DELETE FROM library_nfo_sidecars WHERE path = ?0",
	} {
		if _, err := tx.ExecContext(ctx, q, from, stays, modified.UTC()); err != nil {
			return err
		}
	}
	return nil
}
