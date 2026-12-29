package db_test

import (
	"testing"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
)

// Going back from 21 must work while downloads are seeding or being imported:
// version 20 knows them as downloading, so nothing is fetched twice.
func TestImportsMigrationDownWithData(t *testing.T) {
	d := dbtest.Open(t)
	ctx := t.Context()
	m, err := db.NewMigrator(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.UpTo(ctx, 21); err != nil {
		t.Fatal(err)
	}
	add := func(state, reason string) error {
		_, err := d.Bun.ExecContext(ctx, `INSERT INTO downloads (id, title_name, library, release_name, protocol, indexer, item_id, state, reason)
			VALUES (?, 'T', 'tv', ?, 'torrent', 'I', 'x', ?, ?)`, db.NewID(), "R "+state, state, reason)
		return err
	}
	for _, s := range []string{"downloading", "seeding", "importing", "imported"} {
		if err := add(s, ""); err != nil {
			t.Fatal(s, err)
		}
	}
	if err := add("blocked", ""); err == nil {
		t.Error("blocked without a reason")
	}
	if err := add("blocked", "why"); err != nil {
		t.Fatal(err)
	}
	if err := m.DownTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.Bun.NewRaw("SELECT count(*) FROM downloads WHERE state = 'downloading'").Scan(ctx, &n); err != nil || n != 4 {
		t.Errorf("%d downloading (%v), want 4", n, err)
	}
	if err := m.UpTo(ctx, 21); err != nil {
		t.Fatal(err)
	}
}
