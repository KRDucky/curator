package anilist

import (
	"encoding/json"
	"strings"
	"testing"
)

// The answers are cut from AniList's own of 2027-01-01.
func TestEpisodesFromAniList(t *testing.T) {
	for _, c := range []struct{ name, media, want string }{
		{"names, no dates", `"id":1,"format":"TV","status":"FINISHED","episodes":3,"streamingEpisodes":[{"title":"Episode 1 - Asteroid Blues"},{"title":"Episode 2 - Stray Dog Strut"},{"title":"Trailer"}]`,
			"1 Asteroid Blues -|2 Stray Dog Strut -|3  -"},
		{"dates of the second half", `"id":163134,"format":"TV","status":"FINISHED","episodes":3,"airingSchedule":{"nodes":[{"episode":2,"airingAt":1739367000},{"episode":3,"airingAt":1739971800},{"episode":9,"airingAt":1739971800}]}`,
			"1  -|2  2025-02-12|3  2025-02-19"},
		{"names counted on from the season before", `"id":171018,"format":"TV","status":"FINISHED","episodes":2,"streamingEpisodes":[{"title":"Episode 1 - One"},{"title":"Episode 17 - We Can All Stay There Together!"}]`,
			"1  -|2  -"},
		{"names that start later", `"id":179062,"format":"TV","status":"FINISHED","episodes":2,"streamingEpisodes":[{"title":"Episode 2 - Unaware"}]`, "1  -|2  -"},
		{"two names for one episode", `"id":5,"format":"TV","status":"FINISHED","episodes":1,"streamingEpisodes":[{"title":"Episode 1 - One"},{"title":"Episode 1 - Uno"}]`, "1  -"},
		{"no count while it runs", `"id":21,"format":"TV","status":"RELEASING","nextAiringEpisode":{"episode":3,"airingAt":1806840000}`, "1  -|2  -|3  2027-04-04"},
		{"nothing known", `"id":6,"format":"TV","status":"NOT_YET_RELEASED"`, ""},
		{"absurd count", `"id":7,"format":"TV","status":"RELEASING","nextAiringEpisode":{"episode":99999,"airingAt":1806840000}`, ""},
		{"a film", `"id":8,"format":"MOVIE","status":"FINISHED","episodes":1`, ""},
	} {
		var m media
		if err := json.Unmarshal([]byte(`{"type":"ANIME","title":{"romaji":"X"},`+c.media+`}`), &m); err != nil {
			t.Fatal(err)
		}
		ti, ok := m.title()
		if !ok {
			t.Fatal(c.name)
		}
		var got []string
		for _, s := range ti.Seasons {
			for _, e := range s.Episodes {
				day := "-"
				if !e.Aired.IsZero() {
					day = e.Aired.Format("2006-01-02")
				}
				if e.Season != 1 || e.SourceID != EpisodeID(ti.SourceID, e.Number) {
					t.Errorf("%s: %+v", c.name, e)
				}
				got = append(got, strings.Join([]string{string(rune('0' + e.Number)), e.Name, day}, " "))
			}
		}
		if g := strings.Join(got, "|"); g != c.want {
			t.Errorf("%s: %q, want %q", c.name, g, c.want)
		}
	}
}
