package db

import (
	"context"
	"errors"

	"github.com/uptrace/bun"
)

const (
	maxConns = 10
	// maxHolders is how many of them may hold locks at once. The rest are for
	// the queries of those who do, who would else wait for each other.
	maxHolders = 6
)

// ErrHeld means that somebody else has the lock.
var ErrHeld = errors.New("somebody else holds this lock")

type holding struct{}

// Hold does something while nobody else holds key, in this process or another.
// Without wait it returns ErrHeld if somebody does. A lock lasts as long as
// its connection, so one is kept for it. Another Hold within do has to be
// given do's context: it shares the connection. For the same reason that
// context is only for do itself, not for something that runs beside it.
func (d *DB) Hold(ctx context.Context, key string, wait bool, do func(context.Context) error) error {
	conn, nested := ctx.Value(holding{}).(bun.Conn)
	if !nested {
		select {
		case d.holders <- struct{}{}:
			defer func() { <-d.holders }()
		case <-ctx.Done():
			return ctx.Err()
		}
		var err error
		if conn, err = d.Bun.Conn(ctx); err != nil {
			return err
		}
		defer conn.Close()
		ctx = context.WithValue(ctx, holding{}, conn)
	}
	if wait {
		if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock(hashtextextended(?, 0))", key); err != nil {
			return err
		}
	} else {
		var got bool
		if err := conn.NewRaw("SELECT pg_try_advisory_lock(hashtextextended(?, 0))", key).Scan(ctx, &got); err != nil {
			return err
		}
		if !got {
			return ErrHeld
		}
	}
	defer func() {
		// Even when ctx is over: the connection goes back to the pool.
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock(hashtextextended(?, 0))", key)
	}()
	return do(ctx)
}
