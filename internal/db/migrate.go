package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the embedded migration set.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err) // the embed pattern above guarantees the directory exists
	}
	return sub
}

// ErrSchemaTooNew means the database was migrated by a newer Curator.
var ErrSchemaTooNew = errors.New("database schema is newer than this version of Curator")

// Migrator applies the embedded migrations to one database.
type Migrator struct {
	p *goose.Provider
}

// NewMigrator prepares migrations for d.
func NewMigrator(d *DB) (*Migrator, error) {
	// The session lock (a Postgres advisory lock) stops two Curator processes
	// starting at once from applying the same migration twice. A waiting
	// process retries every second for up to five minutes.
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
	if err != nil {
		return nil, fmt.Errorf("migration lock: %w", err)
	}
	p, err := goose.NewProvider(database.DialectPostgres, d.SQL, Migrations(), goose.WithSessionLocker(locker))
	if err != nil {
		return nil, fmt.Errorf("load migrations: %w", err)
	}
	return &Migrator{p: p}, nil
}

// Latest is the highest migration version this binary knows.
func (m *Migrator) Latest() int64 {
	var v int64
	for _, s := range m.p.ListSources() {
		v = max(v, s.Version)
	}
	return v
}

// Versions lists every migration version this binary knows, in order.
func (m *Migrator) Versions() []int64 {
	var vs []int64
	for _, s := range m.p.ListSources() {
		vs = append(vs, s.Version)
	}
	return vs
}

// UpTo applies pending migrations up to and including version.
func (m *Migrator) UpTo(ctx context.Context, version int64) error {
	if _, err := m.p.UpTo(ctx, version); err != nil {
		return fmt.Errorf("apply migrations up to %d: %w", version, err)
	}
	return nil
}

// Current is the version the database is at; 0 for an empty database. It
// doesn't wait for a migration that is running elsewhere.
func (m *Migrator) Current(ctx context.Context) (int64, error) {
	v, _, err := m.p.GetVersions(ctx)
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return v, nil
}

// Up applies every pending migration. It refuses a database that a newer
// Curator has already migrated, because this binary would not understand its
// tables, and says what to do about it.
func (m *Migrator) Up(ctx context.Context, log *slog.Logger) error {
	cur, err := m.Current(ctx)
	if err != nil {
		return err
	}
	if latest := m.Latest(); cur > latest {
		return fmt.Errorf("%w: the database is at version %d but this binary knows up to %d; run the newer Curator again or restore a backup taken before the upgrade", ErrSchemaTooNew, cur, latest)
	}
	results, err := m.p.Up(ctx)
	for _, r := range results {
		log.Info("migration applied", "version", r.Source.Version, "file", r.Source.Path, "duration", r.Duration)
	}
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// DownTo rolls back to version (0 removes everything). Used by tests and
// by hand; startup never migrates down.
func (m *Migrator) DownTo(ctx context.Context, version int64) error {
	if _, err := m.p.DownTo(ctx, version); err != nil {
		return fmt.Errorf("roll back migrations: %w", err)
	}
	return nil
}
