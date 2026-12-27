package guidesync

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

// While a guide's approval runs, nothing may write a profile; and whoever
// waits for it mustn't hold the profile lock, which the approval needs next.
func TestLockOrder(t *testing.T) {
	f := newFixture(t)
	for _, g := range customformat.Guides {
		f.accept(snapshot(g, "1", map[string]int{"a": 1}, format("a", string(g))))
	}
	p := f.linked(trash)
	draft, err := f.svc.Draft(f.ctx, dict, customformat.Radarr, "p")
	f.must(err)
	writes := map[string]func(context.Context) error{
		"update": func(ctx context.Context) error {
			_, err := f.store.Update(ctx, p.ID, func(p *profile.Profile) error { p.Delay.UsenetMinutes++; return nil })
			return err
		},
		"create": func(ctx context.Context) error { _, err := f.svc.Create(ctx, draft); return err },
		"groups": func(ctx context.Context) error { _, err := f.svc.SetGroups(ctx, p.ID, nil); return err },
	}
	for _, g := range customformat.Guides {
		for name, write := range writes {
			approval, err := f.db.Bun.BeginTx(f.ctx, nil)
			f.must(err)
			_, err = f.sync.AcceptedSnapshotTx(f.ctx, approval, g)
			f.must(err)
			before := f.dump()
			done := make(chan error, 1)
			go func() { done <- write(f.ctx) }()
			f.waiting(approval, 1)
			_, err = approval.ExecContext(f.ctx, "SET LOCAL lock_timeout = '2s'")
			f.must(err)
			if _, err := profile.Lock(f.ctx, approval); err != nil {
				t.Errorf("%s holds the profile lock while it waits for %s: %v", name, g, err)
			}
			if f.dump() != before {
				t.Errorf("%s wrote during an approval of %s", name, g)
			}
			f.must(approval.Rollback())
			f.must(<-done)
		}
	}
}

// The profile lock keeps an assignment and another guide's approval apart.
func TestProfileLockIsShared(t *testing.T) {
	f := newFixture(t)
	f.accept(snapshot(trash, "1", map[string]int{"a": 1}, format("a", "a")))
	p := f.linked(trash)
	tx, err := f.db.Bun.BeginTx(f.ctx, nil)
	f.must(err)
	_, err = profile.Lock(f.ctx, tx)
	f.must(err)
	done := make(chan error, 2)
	go func() { done <- f.store.SetLibraryDefault(f.ctx, "movies", &p.ID) }()
	go func() {
		done <- f.db.Bun.RunInTx(f.ctx, nil, func(ctx context.Context, tx2 bun.Tx) error {
			return Adapter{}.GuardFormatRemoval(ctx, tx2, uuid.New())
		})
	}()
	f.waiting(tx, 2)
	f.must(tx.Commit())
	f.must(<-done)
	f.must(<-done)
}

// waiting returns once n connections wait for tx. Other tests use the same
// database, so only those count.
func (f *fixture) waiting(tx bun.Tx, n int) {
	f.Helper()
	var holder, got int
	f.must(tx.NewRaw("SELECT pg_backend_pid()").Scan(f.ctx, &holder))
	for range 500 {
		f.must(f.db.Bun.NewRaw("SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND ? = ANY(pg_blocking_pids(pid))", holder).Scan(f.ctx, &got))
		if got >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.Errorf("%d connections wait for the lock, want %d", got, n)
}

// A format on its way out goes by a temporary ID. Even a template that names
// it must not get to it.
func TestRetiringFormatIsNeverResolved(t *testing.T) {
	gone := customformat.Format{ID: uuid.New(), App: customformat.Radarr, Origin: dict, GuideID: retiring + uuid.NewString()}
	p := profile.Profile{App: customformat.Radarr, Origin: dict, GuideID: "p", Name: "HD", Scores: []profile.Score{{FormatID: gone.ID, Guide: ptr(5), User: ptr(6)}}}
	accepted := guide.Snapshot{Guide: dict, Profiles: []guide.Profile{template(map[string]int{gone.GuideID: 7})}}
	if got, err := follow(p, accepted, []customformat.Format{gone}); err == nil || !strings.Contains(err.Error(), "isn't accepted") {
		t.Errorf("%+v %v", got.Scores, err)
	}
	accepted.Profiles[0].Scores = nil
	got, err := follow(p, accepted, []customformat.Format{gone})
	if err != nil || len(got.Scores) != 1 || got.Scores[0].Guide != nil || *got.Scores[0].User != 6 {
		t.Errorf("%+v %v: only the user's score stays, for the guard to see", got.Scores, err)
	}
}
