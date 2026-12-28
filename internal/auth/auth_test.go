package auth

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
)

func TestSingleAdmin(t *testing.T) {
	d := dbtest.Migrated(t)
	store := New(d)
	ctx := t.Context()
	local := netip.MustParseAddr("192.168.1.10")
	remote := netip.MustParseAddr("203.0.113.1")
	password := "a long passphrase"
	if _, err := store.Login(ctx, remote, "admin", password, true); !errors.Is(err, ErrSetup) {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := store.Login(ctx, local, "admin", password, true); results <- err }()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), ErrSetup) {
		t.Fatal(a, b)
	}
	token, err := store.Login(ctx, local, "ADMIN", password, false)
	if err != nil {
		t.Fatal(err)
	}
	if name, err := store.User(ctx, token); err != nil || name != "admin" {
		t.Fatal(name, err)
	}
	if err := store.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := store.User(ctx, token); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	for range 5 {
		if _, err := store.Login(ctx, remote, "admin", "wrong long password", false); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
	}
	if _, err := store.Login(ctx, remote, "admin", password, false); !errors.Is(err, ErrLimited) {
		t.Fatal(err)
	}
}
