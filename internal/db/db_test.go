package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3/lock"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
)

var quiet = slog.New(slog.DiscardHandler)

func TestOpenAndPing(t *testing.T) {
	d := dbtest.Open(t)
	if err := d.Ping(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if d.ServerVersion/10000 < db.MinServerVersion {
		t.Errorf("server version %d is below the minimum %d", d.ServerVersion, db.MinServerVersion)
	}
}

func TestOpenUnreachableHidesPassword(t *testing.T) {
	d := config.Database{URL: "postgres://curator:hunter2@127.0.0.1:1/curator?connect_timeout=2"}
	_, err := db.Open(context.Background(), d)
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestNewIDIsSortableV7(t *testing.T) {
	a, b := db.NewID(), db.NewID()
	if a.Version() != 7 || b.Version() != 7 {
		t.Fatalf("versions %d, %d; want 7", a.Version(), b.Version())
	}
	if a.String() >= b.String() {
		t.Errorf("IDs do not sort by creation: %s then %s", a, b)
	}
}

// uuid, jsonb, timestamptz and boolean values survive a bun round trip, and
// ON CONFLICT upserts work.
func TestTypesRoundTrip(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	if _, err := d.SQL.ExecContext(ctx, `CREATE TABLE type_probe (
		id uuid PRIMARY KEY, flag boolean NOT NULL, at timestamptz NOT NULL, doc jsonb NOT NULL, note text)`); err != nil {
		t.Fatal(err)
	}
	type probe struct {
		bun.BaseModel `bun:"table:type_probe"`
		ID            uuid.UUID       `bun:"id,pk,type:uuid"`
		Flag          bool            `bun:"flag,notnull"`
		At            time.Time       `bun:"at,notnull"`
		Doc           json.RawMessage `bun:"doc,type:jsonb,notnull"`
		Note          *string         `bun:"note"`
	}
	at := time.Date(2026, 12, 15, 10, 30, 45, 123456000, time.UTC)
	idA, idB := db.NewID(), db.NewID()
	in := []probe{
		{ID: idA, Flag: true, At: at, Doc: json.RawMessage(`{"tvdb": 81189}`)},
		{ID: idB, Flag: false, At: at.Add(time.Second), Doc: json.RawMessage(`[]`)},
	}
	if _, err := d.Bun.NewInsert().Model(&in).Exec(ctx); err != nil {
		t.Fatalf("insert: %v", err)
	}

	note := "updated"
	up := probe{ID: idA, Flag: false, At: at, Doc: json.RawMessage(`{"tvdb": 81189}`), Note: &note}
	if _, err := d.Bun.NewInsert().Model(&up).On("CONFLICT (id) DO UPDATE").Set("flag = EXCLUDED.flag, note = EXCLUDED.note").Exec(ctx); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	var later []probe
	if err := d.Bun.NewSelect().Model(&later).Where("at > ?", at).Scan(ctx); err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(later) != 1 || later[0].ID != idB {
		t.Fatalf("time comparison in SQL gave %+v", later)
	}
	var a probe
	if err := d.Bun.NewSelect().Model(&a).Where("doc->>'tvdb' = ?", "81189").Scan(ctx); err != nil {
		t.Fatalf("jsonb query: %v", err)
	}
	if a.ID != idA || a.Flag || a.Note == nil || *a.Note != "updated" || !a.At.Equal(at) {
		t.Errorf("round trip gave %+v (at %s), want id=%s flag=false note=updated at=%s", a, a.At, idA, at)
	}
	if err := d.Bun.NewSelect().Model(&a).Where("id = ?", db.NewID()).Scan(ctx); !db.IsNoRows(err) {
		t.Errorf("missing row: got %v, want no rows", err)
	}
}

func TestMigrationsEachFileUpAndDown(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	versions := m.Versions()
	if len(versions) == 0 {
		t.Fatal("no migrations embedded")
	}
	// Each file goes up, down and up again on top of the ones before it, so
	// every Down is proven to undo its Up.
	prev := int64(0)
	for _, v := range versions {
		if err := m.UpTo(ctx, v); err != nil {
			t.Fatalf("up to %d: %v", v, err)
		}
		if err := m.DownTo(ctx, prev); err != nil {
			t.Fatalf("down from %d to %d: %v", v, prev, err)
		}
		if err := m.UpTo(ctx, v); err != nil {
			t.Fatalf("up to %d again: %v", v, err)
		}
		if cur, _ := m.Current(ctx); cur != v {
			t.Fatalf("after %d the database is at %d", v, cur)
		}
		prev = v
	}

	if err := m.Up(ctx, quiet); err != nil {
		t.Fatalf("second Up should be a no-op: %v", err)
	}
	if cur, _ := m.Current(ctx); cur != m.Latest() {
		t.Fatalf("current %d, latest %d", cur, m.Latest())
	}

	if err := m.DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var tables int
	if err := d.SQL.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_name <> 'goose_db_version'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Errorf("%d tables left after migrating down to 0", tables)
	}
}

// Two Curator processes starting at once must not both apply a migration.
func TestConcurrentMigrateIsSafe(t *testing.T) {
	cfg := dbtest.Config(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			d, err := db.Open(ctx, cfg)
			if err != nil {
				errs <- err
				return
			}
			defer d.Close()
			m, err := db.NewMigrator(d)
			if err == nil {
				err = m.Up(ctx, quiet)
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Up: %v", err)
		}
	}
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	future := m.Latest() + 1000
	if _, err := d.Bun.ExecContext(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, TRUE)`, future); err != nil {
		t.Fatalf("simulate newer schema: %v", err)
	}
	err = m.Up(ctx, quiet)
	if !errors.Is(err, db.ErrSchemaTooNew) {
		t.Fatalf("Up on a newer schema: got %v, want ErrSchemaTooNew", err)
	}
	if !strings.Contains(err.Error(), "restore a backup") {
		t.Errorf("error does not say what to do: %v", err)
	}
}

func TestJobConstraints(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := context.Background()
	now := time.Now()
	insert := func(state string, lease *time.Time, lastErr *string) error {
		_, err := d.Bun.ExecContext(ctx, `INSERT INTO jobs (id, kind, state, lease_until, last_error)
			VALUES (?, 'probe', ?, ?, ?)`, db.NewID(), state, lease, lastErr)
		return err
	}
	reason := "boom"
	for name, err := range map[string]error{
		"pending":            insert("pending", nil, nil),
		"running with lease": insert("running", &now, nil),
		"failed with reason": insert("failed", nil, &reason),
	} {
		if err != nil {
			t.Errorf("valid %s job rejected: %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"unknown state":           insert("sleeping", nil, nil),
		"running without lease":   insert("running", nil, nil),
		"pending with lease":      insert("pending", &now, nil),
		"failed without a reason": insert("failed", nil, nil),
	} {
		if err == nil {
			t.Errorf("%s: accepted, want a constraint error", name)
		}
	}
}

func TestIsUniqueViolation(t *testing.T) {
	if !db.IsUniqueViolation(fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505"})) {
		t.Error("a wrapped 23505 wasn't recognised")
	}
	if db.IsUniqueViolation(&pgconn.PgError{Code: "23503"}) || db.IsUniqueViolation(errors.New("23505")) || db.IsUniqueViolation(nil) {
		t.Error("something else was taken for a unique violation")
	}
}

// Going back from 11 must work with templates and profiles stored.
func TestProfilesMigrationDownWithData(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.UpTo(ctx, 11); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Bun.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	accepted := "INSERT INTO guide_accepted (guide, app, item, item_id, revision, content) VALUES ('trash', 'radarr', ?, ?, '1', ?::jsonb)"
	exec(accepted, "profile", "p", `{"guide_id":"p"}`)
	exec(accepted, "group", "for p", `{"profiles":["p"]}`)
	exec(accepted, "group", "for any", `{"profiles":[]}`)
	exec(accepted, "group", "none", `{"profiles":null}`)
	exec(accepted, "score_set", "default", `{}`)
	format, profile := db.NewID(), db.NewID()
	exec("INSERT INTO custom_formats (id, app, origin, definition) VALUES (?, 'radarr', 'user', ?::jsonb)", format, `{"name":"F"}`)
	exec("INSERT INTO quality_profiles (id, app, origin, name, settings, prefer) VALUES (?, 'radarr', 'user', 'P', '{}', 'trash')", profile)
	exec("INSERT INTO quality_profile_scores (profile_id, format_id, app, user_score) VALUES (?, ?, 'radarr', 1)", profile, format)
	exec("INSERT INTO library_profiles (library, app, profile_id) VALUES ('movies', 'radarr', ?)", profile)
	if err := m.DownTo(ctx, 10); err != nil {
		t.Fatal(err)
	}
	var left []string
	if err := d.Bun.NewRaw("SELECT item_id FROM guide_accepted ORDER BY item_id").Scan(ctx, &left); err != nil {
		t.Fatal(err)
	}
	if want := []string{"default", "for any", "none"}; !slices.Equal(left, want) {
		t.Errorf("accepted content left: %q, want %q", left, want)
	}
	if _, err := d.Bun.ExecContext(ctx, accepted, "profile", "p", `{}`); err == nil {
		t.Error("version 10 accepts a template")
	}
	var formats int
	if err := d.Bun.NewRaw("SELECT count(*) FROM custom_formats").Scan(ctx, &formats); err != nil || formats != 1 {
		t.Errorf("%d formats left (%v): they aren't this migration's to remove", formats, err)
	}
	if err := m.UpTo(ctx, 11); err != nil {
		t.Fatal(err)
	}
	exec(accepted, "profile", "p", `{}`)
}

// While another Curator migrates, the health check must still get an answer.
func TestCurrentNeedsNoLock(t *testing.T) {
	d := dbtest.Migrated(t)
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	conn, err := d.SQL.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", lock.DefaultLockID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lock.DefaultLockID)
	}()
	short, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if v, err := m.Current(short); err != nil || v != m.Latest() {
		t.Fatal(v, err)
	}
}
