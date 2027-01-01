package connections

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/secrets"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

const jobKind = "connection.deliver"

var errCredentials = errors.New("cannot read connection credentials")

type Store struct {
	DB   *db.DB
	Keys *secrets.Store
}
type Summary struct {
	ID                          uuid.UUID
	Name, Kind, Library, Health string
	Enabled                     bool
	CheckedAt                   *time.Time
}

func (s Store) List(ctx context.Context) ([]Summary, error) {
	return list(ctx, s.DB.Bun)
}
func list(ctx context.Context, db bun.IDB) ([]Summary, error) {
	out := []Summary{}
	err := db.NewRaw("SELECT id,name,kind,library,enabled,health,checked_at FROM media_connections ORDER BY name,id").Scan(ctx, &out)
	return out, err
}
func (s Store) Add(ctx context.Context, d Destination) (uuid.UUID, error) {
	if err := d.validate(); err != nil {
		return uuid.Nil, err
	}
	id := db.NewID()
	raw, err := json.Marshal(d)
	if err != nil {
		return uuid.Nil, errors.New("invalid connection fields")
	}
	_, err = s.DB.SQL.ExecContext(ctx, "INSERT INTO media_connections(id,name,kind,library,enabled,sealed) VALUES($1,$2,$3,$4,$5,$6)", id, d.Name, d.Kind, d.Library, d.Enabled, s.Keys.Seal(id, string(raw)))
	if err != nil {
		return uuid.Nil, errors.New("could not save the connection")
	}
	return id, nil
}
func (s Store) Update(ctx context.Context, id uuid.UUID, remove, enabled bool) error {
	q := "UPDATE media_connections SET enabled=$2 WHERE id=$1"
	args := []any{id, enabled}
	if remove {
		q = "DELETE FROM media_connections WHERE id=$1"
		args = args[:1]
	}
	res, err := s.DB.SQL.ExecContext(ctx, q, args...)
	if err != nil {
		return errors.New("could not update the connection")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("connection no longer exists")
	}
	return nil
}
func (s Store) read(ctx context.Context, id uuid.UUID) (Destination, error) {
	return s.readFrom(ctx, s.DB.SQL, id)
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s Store) readFrom(ctx context.Context, q queryer, id uuid.UUID) (Destination, error) {
	var sealed []byte
	var enabled bool
	var d Destination
	err := q.QueryRowContext(ctx, "SELECT sealed,enabled FROM media_connections WHERE id=$1", id).Scan(&sealed, &enabled)
	if err != nil {
		return d, err
	}
	raw, err := s.Keys.Unseal(id, sealed)
	if err != nil || json.Unmarshal([]byte(raw), &d) != nil {
		return d, errCredentials
	}
	d.Enabled = enabled
	return d, nil
}
func (s Store) Deliver(ctx context.Context, e Event, test bool) error {
	d, err := s.read(ctx, e.Connection)
	if !test && errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return errors.New("connection unavailable. Check the configuration key")
	}
	if !test && !d.Enabled {
		return nil
	}
	// Ask the server to reconcile the current contents at either path.
	// A delayed job cannot establish that an old path is still empty.
	err = d.send(ctx, e, test)
	status := "Connected"
	if err != nil {
		status = err.Error()
	}
	if _, writeErr := s.DB.SQL.ExecContext(ctx, "UPDATE media_connections SET checked_at=now(),health=$1 WHERE id=$2", status, e.Connection); writeErr != nil && err == nil {
		if !test {
			slog.Warn("Notification delivered but health could not be saved", "connection", e.Connection)
			return nil
		}
		return errors.New("delivery completed but health could not be saved")
	}
	return err
}
func (s Store) Register(r *jobs.Runner) {
	r.Register(jobKind, func(ctx context.Context, j *jobs.Job) error {
		var e Event
		if err := j.Decode(&e); err != nil {
			return err
		}
		return s.Deliver(ctx, e, false)
	})
}

// Renamed queues targeted refreshes and one notice per messaging destination.
func (s Store) Renamed(ctx context.Context, old, updated library.Title) error {
	return s.DB.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return s.RenamedTx(ctx, tx, old, updated)
	})
}

// RenamedTx queues jobs in the transaction recording a completed rename or undo.
// A file-only rename needs one refresh of the unchanged title folder.
// Nobody hears of it while the title is staged before and after.
func (s Store) RenamedTx(ctx context.Context, tx bun.Tx, old, updated library.Title) error {
	if old.Staged && updated.Staged {
		return nil
	}
	if old.Path == updated.Path {
		return s.queueChange(ctx, tx, updated, "Renamed", uuid.Nil, old.Path)
	}
	if err := s.queueChange(ctx, tx, old, "Removed", uuid.Nil, ""); err != nil {
		return err
	}
	return s.queueChange(ctx, tx, updated, "Renamed", uuid.Nil, old.Path)
}

// Changed is called only after the corresponding library operation succeeds.
// Capture the original path even if the title is relocated before dispatch.
func (s Store) Changed(ctx context.Context, t library.Title, change string) error {
	return s.DB.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error { return s.changed(ctx, tx, t, change, uuid.Nil) })
}
func (s Store) changed(ctx context.Context, tx bun.Tx, t library.Title, change string, download uuid.UUID) error {
	if t.Staged {
		return nil
	}
	return s.queueChange(ctx, tx, t, change, download, "")
}
func (s Store) queueChange(ctx context.Context, tx bun.Tx, t library.Title, change string, download uuid.UUID, oldPath string) error {
	list, err := list(ctx, tx)
	if err != nil {
		return err
	}
	// A bad destination cannot stop an already placed download. Persist its
	// status and keep queuing other destinations in the same transaction.
	skipped := func(id uuid.UUID, reason string) error {
		_, err := tx.ExecContext(ctx, "UPDATE media_connections SET checked_at=now(),health=? WHERE id=?", reason, id)
		return err
	}
	for _, row := range list {
		if !row.Enabled || row.Library != string(t.Library) {
			continue
		}
		d, err := s.readFrom(ctx, tx.Tx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if errors.Is(err, errCredentials) {
			if err = skipped(row.ID, "Cannot read credentials. Check the configuration key or recreate this connection."); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if change == "Removed" && !d.media() {
			continue
		}
		if _, ok := d.mapped(t.Path); d.media() && !ok {
			if err = skipped(row.ID, "Skipped the last title outside this connection’s local mapping. Check the library root."); err != nil {
				return err
			}
			continue
		}
		event := Event{Connection: row.ID, Title: t.ID, Change: change, Name: t.Name, Path: t.Path, OldPath: oldPath}
		if d.Kind == "webhook" && download != uuid.Nil {
			event.Payload, err = webhook(ctx, tx.Tx, t, download)
			if errors.Is(err, sql.ErrNoRows) {
				if err = skipped(row.ID, "No recorded video for this import. Webhook skipped."); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
		}
		_, err = jobs.Enqueue(ctx, tx, jobKind, event, jobs.MaxAttempts(4))
		if err != nil {
			return err
		}
	}
	return nil
}
func (s Store) AfterImport(ctx context.Context, tx bun.Tx, id, download uuid.UUID) error {
	var title library.Title
	if err := tx.NewSelect().Model(&title).Where("id=?", id).Scan(ctx); err != nil {
		return err
	}
	return s.changed(ctx, tx, title, "Imported", download)
}
