// Package db opens the PostgreSQL database named by DATABASE_URL and runs
// migrations.
//
// Domain packages keep their own queries; this package owns the connection
// pool and the schema only.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" driver
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/KRDucky/curator/internal/config"
)

// MinServerVersion is the oldest PostgreSQL major version Curator supports.
// 15 is the oldest release still maintained upstream at the time of writing.
const MinServerVersion = 15

// DB is an open database. Bun is the query layer; SQL is the same pool.
type DB struct {
	Bun *bun.DB
	SQL *sql.DB
	// ServerVersion is the PostgreSQL server_version_num, e.g. 180001.
	ServerVersion int

	holders chan struct{} // see Hold
}

// Open connects to PostgreSQL, checks that it answers and that the server is
// new enough.
func Open(ctx context.Context, d config.Database) (*DB, error) {
	sqldb, err := sql.Open("pgx", d.URL)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", d.Redacted(), err)
	}
	sqldb.SetMaxOpenConns(maxConns)
	sqldb.SetMaxIdleConns(5)
	sqldb.SetConnMaxIdleTime(5 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var num int
	if err := sqldb.QueryRowContext(pingCtx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("connect to database %s: %w", d.Redacted(), err)
	}
	if num/10000 < MinServerVersion {
		_ = sqldb.Close()
		return nil, fmt.Errorf("database %s runs PostgreSQL %d; Curator needs %d or newer", d.Redacted(), num/10000, MinServerVersion)
	}
	return &DB{Bun: bun.NewDB(sqldb, pgdialect.New()), SQL: sqldb, ServerVersion: num, holders: make(chan struct{}, maxHolders)}, nil
}

// Close closes the pool.
func (d *DB) Close() error { return d.SQL.Close() }

// Ping reports whether the database answers.
func (d *DB) Ping(ctx context.Context) error { return d.SQL.PingContext(ctx) }

// IsNoRows reports whether err means a query found nothing.
func IsNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// IsUniqueViolation reports whether err is PostgreSQL refusing a duplicate
// (SQLSTATE 23505), as when two jobs insert the same row at once.
func IsUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
