package connections

import (
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/secrets"
)

// Media servers hear of a title when it goes live, and when that is undone.
func TestStagedIsQuiet(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{DB: d, Keys: keys}
	if _, err = s.Add(ctx, Destination{Name: "j", Kind: "jellyfin", URL: "https://example.invalid", Credential: "test", Local: "/tv", Remote: "/media", Library: "tv", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	live := library.Title{ID: uuid.New(), Library: "tv", Path: "/tv/New"}
	staged := live
	staged.Path, staged.Staged = "/tv/Old", true
	other := staged
	other.Path = "/tv/Other"
	for _, x := range []struct {
		what string
		do   func() error
		want int
	}{
		{"a change", func() error { return s.Changed(ctx, staged, "Imported") }, 0},
		{"staged to staged", func() error { return s.Renamed(ctx, staged, other) }, 0},
		{"going live", func() error { return s.Renamed(ctx, staged, live) }, 2},
		{"undone", func() error { return s.Renamed(ctx, live, staged) }, 2},
	} {
		if _, err := d.SQL.ExecContext(ctx, "DELETE FROM jobs"); err != nil {
			t.Fatal(err)
		}
		if err := x.do(); err != nil {
			t.Fatal(x.what, err)
		}
		var n int
		if err := d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE kind = $1", jobKind).Scan(&n); err != nil || n != x.want {
			t.Errorf("%s: %d jobs, want %d; %v", x.what, n, x.want, err)
		}
	}
}
