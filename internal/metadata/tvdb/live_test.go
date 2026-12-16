package tvdb

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// TestLive calls the real TVDB API. It runs only with
// CURATOR_TEST_TVDB_API_KEY set (plus CURATOR_TEST_TVDB_PIN for a subscriber
// key), never in CI by default.
func TestLive(t *testing.T) {
	key := os.Getenv("CURATOR_TEST_TVDB_API_KEY")
	if key == "" {
		t.Skip("set CURATOR_TEST_TVDB_API_KEY to run against the real TVDB API")
	}
	k := &keys{key: key, pin: os.Getenv("CURATOR_TEST_TVDB_PIN")}
	c, err := New(Config{Keys: k, UserAgent: "Curator/live-test"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	hits, err := c.Search(ctx, "Game of Thrones", SearchOptions{Kind: metadata.Series, Year: 2011})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("search found nothing")
	}
	t.Logf("search: %s %q (%d)", hits[0].ID, hits[0].Name, hits[0].Year)

	s, err := c.Series(ctx, "121361", "en")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name == "" || len(s.Seasons) == 0 || len(s.Artwork) == 0 {
		t.Errorf("series looks empty: %q, %d seasons, %d artwork", s.Name, len(s.Seasons), len(s.Artwork))
	}
	t.Logf("series: %q IDs %v, %d seasons, %d episodes, orderings %v", s.Name, s.IDs, len(s.Seasons), s.EpisodeCount, s.Orderings)

	found, err := c.FindByRemoteID(ctx, "tt0944947")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("remote ID: %+v", found)

	if _, err := c.SeriesTranslation(ctx, "121361", "de"); err != nil {
		t.Error(err)
	}
	ids, err := c.Updated(ctx, metadata.Series, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("updates in the last hour: %d series", len(ids))

}
