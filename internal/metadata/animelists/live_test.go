package animelists

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
)

// TestLive downloads both real lists. It runs only with CURATOR_TEST_LIVE=1
// and never in CI by default.
func TestLive(t *testing.T) {
	if os.Getenv("CURATOR_TEST_LIVE") != "1" {
		t.Skip("set CURATOR_TEST_LIVE=1 to download the real lists")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c, err := New(Config{UserAgent: "Curator/test"})
	if err != nil {
		t.Fatal(err)
	}

	xmlDL, err := c.Fetch(ctx, AnimeListsPath, "")
	if err != nil {
		t.Fatal(err)
	}
	anidb, err := ParseAnimeLists(bytes.NewReader(xmlDL.Body))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("anime-list-master.xml: %d bytes, %d entries, etag %s, sha256 %s", len(xmlDL.Body), len(anidb), xmlDL.ETag, xmlDL.SHA256)
	if len(anidb) < 10_000 {
		t.Errorf("only %d Anime-Lists entries", len(anidb))
	}
	if xmlDL.ETag != "" {
		again, err := c.Fetch(ctx, AnimeListsPath, xmlDL.ETag)
		if err != nil || !again.NotModified {
			t.Errorf("conditional download: not modified %v, err %v", again.NotModified, err)
		}
	}

	jsonDL, err := c.Fetch(ctx, FribbPath, "")
	if err != nil {
		t.Fatal(err)
	}
	fribb, err := ParseFribb(bytes.NewReader(jsonDL.Body))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("anime-list-full.json: %d bytes, %d entries, etag %s, sha256 %s", len(jsonDL.Body), len(fribb), jsonDL.ETag, jsonDL.SHA256)
	if len(fribb) < 10_000 {
		t.Errorf("only %d Fribb entries", len(fribb))
	}

	ix := NewIndex(anidb, fribb)
	// Cowboy Bebop is a stable anchor in both lists.
	ms := ix.Lookup(metadata.Series, metadata.ID{Provider: metadata.AniList, Value: "1"})
	if len(ms) != 1 || ms[0].AniDBID != 23 {
		t.Errorf("AniList 1: %+v", ms)
	}
	if s, e, ok := ix.EpisodeToTVDB(23, 1, 5); !ok || s != 1 || e != 5 {
		t.Errorf("Cowboy Bebop episode 5: S%dE%d %v", s, e, ok)
	}
	notes := 0
	for _, e := range anidb {
		notes += len(e.Notes)
	}
	for _, e := range fribb {
		notes += len(e.Notes)
	}
	t.Logf("index: %d entries; %d dropped values noted", ix.Len(), notes)
}
