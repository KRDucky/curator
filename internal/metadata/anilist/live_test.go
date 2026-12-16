package anilist

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

// TestLive calls the real AniList API. It runs only with CURATOR_TEST_LIVE=1
// and makes four requests at the client's normal rate.
func TestLive(t *testing.T) {
	if os.Getenv("CURATOR_TEST_LIVE") != "1" {
		t.Skip("set CURATOR_TEST_LIVE=1 to call the real AniList API")
	}
	c, err := New(Config{UserAgent: "Curator-dev-tests"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	res, err := c.Search(ctx, "Frieren", SearchOptions{PerPage: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 || res[0].ID.Value != "154587" {
		t.Errorf("search results = %+v", res)
	}

	ti, err := c.Title(ctx, "21519")
	if err != nil {
		t.Fatal(err)
	}
	if ti.Kind != metadata.Movie || ti.Name == "" || len(ti.Aliases) == 0 {
		t.Errorf("Kimi no Na wa = %+v", ti)
	}

	if _, err := c.Title(ctx, "999999999"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("unknown ID: err = %v, want not found", err)
	}

	batch, err := c.Titles(ctx, []string{"154587", "21519"})
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 2 {
		t.Errorf("batch returned %d titles", len(batch))
	}
}
