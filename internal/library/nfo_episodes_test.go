package library

import (
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

// A season directory gives context but cannot, on its own, identify the
// episodes in a video. These fixtures mirror the two PostgreSQL regressions.
func TestNFOPlacementWithOpaqueFilename(t *testing.T) {
	one := Episode{ID: uuid.New(), Season: 1, Number: 1, SourceID: "901"}
	two := Episode{ID: uuid.New(), Season: 1, Number: 2, SourceID: "902"}
	three := Episode{ID: uuid.New(), Season: 2, Number: 1, Absolute: 3}
	eps := []Episode{one, two, three}
	for _, c := range []struct {
		name, folder, rel string
		anime             bool
		ids               []uuid.UUID
		slots             [][2]int
		conflict          bool
	}{
		{"multi", "Unrecognizable folder", "Season 01/picture.mkv", false, []uuid.UUID{one.ID, two.ID}, [][2]int{{1, 1}, {1, 2}}, false},
		{"cour", "Unrecognizable anime", "Season 02/video.mkv", true, []uuid.UUID{three.ID}, [][2]int{{2, 1}}, false},
		{"tagged-season", "Show", "Season 02 [anidb-200]/video.mkv", true, []uuid.UUID{three.ID}, [][2]int{{2, 1}}, false},
		{"season-conflict", "Show", "Season 02/video.mkv", false, []uuid.UUID{one.ID}, [][2]int{{1, 1}}, true},
		{"numbered", "Show", "Season 01/02.mkv", false, []uuid.UUID{two.ID}, [][2]int{{1, 2}}, false},
		{"numbered-conflict", "Show", "Season 01/02.mkv", false, []uuid.UUID{one.ID}, [][2]int{{1, 1}}, true},
		{"explicit-conflict", "Show", "Season 01/Show - S01E01.mkv", false, []uuid.UUID{two.ID}, [][2]int{{1, 2}}, true},
		{"explicit-multi", "Show", "Season 01/Show - S01E01-E02.mkv", false, []uuid.UUID{one.ID, two.ID}, [][2]int{{1, 1}, {1, 2}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			sf := ReadSeriesFile(c.folder, c.rel, c.anime)
			n := nfoPlacement{ids: c.ids, slots: c.slots, used: true}
			title := Title{Kind: metadata.Series, SourceProvider: metadata.TVDB}
			if why := (&Service{}).settleNFOPlacement(title, eps, nil, sf.Parsed, sf.Problem, n); (why != "") != c.conflict {
				t.Fatalf("want conflict=%v, got %q; parsed=%+v problem=%q", c.conflict, why, sf.Parsed, sf.Problem)
			}
		})
	}
}
