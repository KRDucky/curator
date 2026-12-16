package tmdb

import (
	"os"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// TestLive calls the real TMDB API. It runs only when
// CURATOR_TEST_TMDB_API_KEY holds a v3 key or v4 read access token, so CI
// never runs it by default.
func TestLive(t *testing.T) {
	key := os.Getenv("CURATOR_TEST_TMDB_API_KEY")
	if key == "" {
		t.Skip("set CURATOR_TEST_TMDB_API_KEY to run the live TMDB test")
	}
	c, err := New(Config{Keys: fakeKeys{v: key}, UserAgent: "Curator-test"})
	if err != nil {
		t.Fatal(err)
	}
	cx := ctx(t)

	p, err := c.SearchTV(cx, "Breaking Bad", SearchOptions{Year: 2008})
	if err != nil || len(p.Results) == 0 || p.Results[0].ID.Value != "1396" {
		t.Fatalf("search tv: %+v, %v", p, err)
	}
	if p, err := c.SearchMovie(cx, "Star Wars", SearchOptions{Year: 1977}); err != nil || len(p.Results) == 0 {
		t.Fatalf("search movie: %+v, %v", p, err)
	}
	d, err := c.Series(cx, "1399")
	if err != nil || d.Title.Name == "" || len(d.Title.Seasons) == 0 || len(d.Title.IDs) < 2 {
		t.Fatalf("series: %+v, %v", d, err)
	}
	if s, err := c.Season(cx, "1399", 1); err != nil || len(s.Episodes) != 10 {
		t.Fatalf("season: %+v, %v", s, err)
	}
	if len(d.Title.Orderings) > 0 {
		if _, seasons, err := c.EpisodeGroup(cx, d.Title.Orderings[0].ID); err != nil || len(seasons) == 0 {
			t.Fatalf("episode group: %v, %v", seasons, err)
		}
	}
	m, err := c.Movie(cx, "11")
	if err != nil || m.Title.Collection == nil || m.Title.Collection.ID != "10" {
		t.Fatalf("movie: %+v, %v", m, err)
	}
	if col, err := c.Collection(cx, "10"); err != nil || len(col.Parts) == 0 {
		t.Fatalf("collection: %+v, %v", col, err)
	}
	if r, err := c.Find(cx, FromIMDb, "tt0944947"); err != nil || len(r) == 0 || r[0].ID.Value != "1399" {
		t.Fatalf("find: %+v, %v", r, err)
	}
	end := time.Now()
	if _, err := c.Changes(cx, metadata.Movie, end.AddDate(0, 0, -1), end); err != nil {
		t.Fatalf("changes: %v", err)
	}
}
