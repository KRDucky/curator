// Package dbtest gives tests a fresh, empty PostgreSQL schema on the server
// named by TEST_DATABASE_URL.
//
// Every test gets its own schema (via search_path) that is dropped afterwards,
// so tests can run in parallel against one server. Without TEST_DATABASE_URL
// database tests are skipped locally and fail in CI (when CI is set).
package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"net/url"
	"os"
	"testing"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
)

// EnvVar names the PostgreSQL server tests run against.
const EnvVar = "TEST_DATABASE_URL"

// Config returns settings for a new, empty schema and registers cleanup that
// drops it.
func Config(t testing.TB) config.Database {
	t.Helper()
	raw := os.Getenv(EnvVar)
	if raw == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s must be set in CI", EnvVar)
		}
		t.Skipf("%s is not set; database tests need PostgreSQL, e.g. %s=postgres://postgres:test@127.0.0.1:5432/curator?sslmode=disable", EnvVar, EnvVar)
	}
	if _, err := config.ParseDatabaseURL(raw); err != nil {
		t.Fatalf("%s: %v", EnvVar, err)
	}

	var b [6]byte
	_, _ = rand.Read(b[:])
	schema := "t_" + hex.EncodeToString(b[:])

	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatalf("open %s: %v", EnvVar, err)
	}
	if _, err := admin.ExecContext(context.Background(), "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close()
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema %s: %v", schema, err)
		}
		_ = admin.Close()
	})

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", EnvVar, err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return config.Database{URL: u.String()}
}

// Open returns an open, empty, unmigrated database that is closed after the test.
func Open(t testing.TB) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), Config(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// Migrated returns an open database with every migration applied.
func Migrated(t testing.TB) *db.DB {
	t.Helper()
	d := Open(t)
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Up(context.Background(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return d
}
