package library

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/parser"
)

func TestPlaceRelease(t *testing.T) {
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	// Two seasons of three, counted on in absolute numbers. The last episode
	// of the second isn't out yet, and a further one has no date.
	var eps []Episode
	add := func(season, number, absolute int, aired time.Time) {
		eps = append(eps, Episode{ID: db.NewID(), Season: season, Number: number, Absolute: absolute, Aired: aired})
	}
	day := func(n int) time.Time { return now.AddDate(0, 0, n) }
	add(0, 1, 0, day(-300))
	for i := 1; i <= 3; i++ {
		add(1, i, i, day(-200+i))
	}
	add(2, 1, 4, day(-10))
	add(2, 2, 5, day(-3))
	add(2, 3, 6, day(4))
	add(2, 4, 7, time.Time{})
	// No dates at all: nothing says these aren't out.
	add(3, 1, 0, time.Time{})
	add(3, 2, 0, time.Time{})

	entries, err := animelists.ParseAnimeLists(strings.NewReader(`<anime-list>
		<anime anidbid="100" tvdbid="500" defaulttvdbseason="1"><name>Series</name></anime>
		<anime anidbid="200" tvdbid="500" defaulttvdbseason="2"><name>Series 2</name></anime></anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	ix := animelists.NewIndex(entries, nil)
	anime := Title{Kind: metadata.Series, Library: metadata.LibraryAnime, SourceProvider: metadata.TVDB}
	tv := anime
	tv.Library = metadata.LibraryTV

	codes := func(ids []uuid.UUID) string {
		var out []string
		for _, id := range ids {
			for _, e := range eps {
				if e.ID == id {
					out = append(out, e.Code())
				}
			}
		}
		return strings.Join(out, " ")
	}
	for _, tc := range []struct {
		title   Title
		name    string
		want    string
		problem string // part of it; "" for none
		other   string // unlisted, then unaired
	}{
		{tv, "Series.S01E02.1080p.WEB-DL-GRP", "S01E02", "", ""},
		{tv, "Series.S01E02E03.1080p.WEB-DL-GRP", "S01E02 S01E03", "", ""},
		{tv, "Series.S01E03E04.1080p.WEB-DL-GRP", "S01E03", "", "S01E04"},
		{tv, "Series.S01E09.1080p.WEB-DL-GRP", "", "S01E09 isn't listed at TVDB", "S01E09"},
		{tv, "Series.S01.1080p.WEB-DL-GRP", "S01E01 S01E02 S01E03", "", ""},
		{tv, "Series.S02.1080p.WEB-DL-GRP", "S02E01 S02E02", "", "S02E03 S02E04"},
		{tv, "Series.S03.1080p.WEB-DL-GRP", "S03E01 S03E02", "", ""},
		{tv, "Series.S01-S03.1080p.WEB-DL-GRP", "S01E01 S01E02 S01E03 S02E01 S02E02 S03E01 S03E02", "", "S02E03 S02E04"},
		{tv, "Series.S07.1080p.WEB-DL-GRP", "", "season 7 isn't listed at TVDB", ""},
		{tv, "Series.S01.Extras.1080p.WEB-DL-GRP", "", "extras", ""},
		{tv, "Series.2026.12.24.1080p.WEB-DL-GRP", "S02E02", "", ""},
		{tv, "Series.2020.12.24.1080p.WEB-DL-GRP", "", "no episode aired on 2020-12-24", ""},
		{anime, "[Group] Series - 05 (1080p) [ABCD1234]", "S02E02", "", ""},
		{anime, "[Group] Series - 01-03 (BD 1080p)", "S01E01 S01E02 S01E03", "", ""},
		{anime, "[Group] Series - 77 (1080p)", "", "absolute episode 77 isn't listed", ""},
		// The ID says the number counts from the second season.
		{anime, "[Group] Series {anidb-200} - 02 (1080p)", "", "S02E02 counted from anidb-200", ""},
		{anime, "[Group] Series {anidb-100} - 02 (1080p)", "S01E02", "", ""},
	} {
		kind := parser.TV
		if tc.title.Library == metadata.LibraryAnime {
			kind = parser.Anime
		}
		r, err := parser.Parse(tc.name, kind)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := PlaceRelease(tc.title, eps, r, ix, now)
		if codes(got.Episodes) != tc.want || (tc.problem == "") != (got.Problem == "") || !strings.Contains(got.Problem, tc.problem) {
			t.Errorf("%s: on %q, problem %q; want %q, %q", tc.name, codes(got.Episodes), got.Problem, tc.want, tc.problem)
		}
		if o := strings.TrimSpace(strings.Join(got.Unlisted, " ") + " " + codes(got.Unaired)); o != tc.other {
			t.Errorf("%s: left out %q, want %q", tc.name, o, tc.other)
		}
		if got.Problem == "" && got.How == "" {
			t.Errorf("%s: doesn't say how it was read", tc.name)
		}
	}
}
