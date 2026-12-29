package db_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
)

// Holding a lock takes a connection, and so does each query meanwhile. More
// holders than the pool has connections must not keep each other waiting.
func TestHoldLeavesConnections(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			err := d.Hold(ctx, db.NewID().String(), i%2 == 0, func(ctx context.Context) error {
				return d.Hold(ctx, db.NewID().String(), true, func(ctx context.Context) error {
					time.Sleep(5 * time.Millisecond) // long enough for the others to begin
					_, err := d.Bun.ExecContext(ctx, "SELECT 1")
					return err
				})
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestHold(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	none := func(context.Context) error { return nil }
	fail := errors.New("fail")
	err := d.Hold(ctx, "a", true, func(in context.Context) error {
		if err := d.Hold(ctx, "a", false, none); !errors.Is(err, db.ErrHeld) {
			t.Errorf("held twice: %v", err)
		}
		if err := d.Hold(ctx, "b", false, none); err != nil {
			t.Errorf("another key: %v", err)
		}
		if err := d.Hold(in, "b", true, none); err != nil {
			t.Errorf("nested: %v", err)
		}
		if err := d.Hold(ctx, "b", false, none); err != nil {
			t.Errorf("not let go after nesting: %v", err)
		}
		if err := d.Hold(ctx, "a", false, none); !errors.Is(err, db.ErrHeld) {
			t.Errorf("nesting let go of the outer lock: %v", err)
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Error(err)
	}
	if err := d.Hold(ctx, "a", false, none); err != nil {
		t.Errorf("not let go: %v", err)
	}
	// Given up while it waits, it doesn't keep the lock.
	_ = d.Hold(ctx, "a", true, func(context.Context) error {
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		if err := d.Hold(short, "a", true, none); err == nil {
			t.Error("got a lock that's held")
		}
		return nil
	})
	for range 12 { // waiting: PostgreSQL may take a moment to notice
		if err := d.Hold(ctx, "a", true, none); err != nil {
			t.Fatal(err)
		}
	}
}
