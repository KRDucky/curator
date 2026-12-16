package animelists

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
)

func loadAnimeLists(t *testing.T) []AniDBEntry {
	t.Helper()
	f, err := os.Open("testdata/anime-list-master.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	es, err := ParseAnimeLists(f)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func loadFribb(t *testing.T) []FribbEntry {
	t.Helper()
	f, err := os.Open("testdata/anime-list-full.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	es, err := ParseFribb(f)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func byAniDB(t *testing.T, es []AniDBEntry, id int) AniDBEntry {
	t.Helper()
	for _, e := range es {
		if e.AniDBID == id {
			return e
		}
	}
	t.Fatalf("no AniDB entry %d", id)
	return AniDBEntry{}
}

func TestParseAnimeListsFixture(t *testing.T) {
	es := loadAnimeLists(t)
	if len(es) != 31 {
		t.Fatalf("got %d entries, want 31", len(es))
	}
	for _, e := range es {
		if len(e.Notes) != 0 {
			t.Errorf("AniDB %d: unexpected notes %v", e.AniDBID, e.Notes)
		}
	}

	one := byAniDB(t, es, 1)
	if one.Name != "Seikai no Monshou" || one.TVDBID != 72025 || one.TVDBSeason != (Season{Number: 1, Set: true}) ||
		one.TMDBTV != 26209 || one.TMDBSeason.Number != 1 || one.Supplement == nil || !slices.Equal(one.Supplement.Studios, []string{"Sunrise"}) {
		t.Errorf("AniDB 1: %+v", one)
	}

	markers := map[int]string{7: "movie", 104: "ova", 1185: "ova", 159: "hentai", 220: "tv special", 754: "music video", 2037: "web", 2674: "other", 357: ""}
	for id, want := range markers {
		e := byAniDB(t, es, id)
		if e.TVDBID != 0 || e.TVDBMarker != want {
			t.Errorf("AniDB %d: TVDB %d marker %q, want marker %q", id, e.TVDBID, e.TVDBMarker, want)
		}
	}

	if e := byAniDB(t, es, 7); !slices.Equal(e.TMDBMovies, []int{128}) || !slices.Equal(e.IMDbIDs, []string{"tt0119698"}) || e.TVDBSeason.Set {
		t.Errorf("AniDB 7: %+v", e)
	}
	if e := byAniDB(t, es, 7439); !slices.Equal(e.TMDBMovies, []int{73529, 73530, 122662}) || len(e.IMDbIDs) != 3 {
		t.Errorf("AniDB 7439 comma lists: %+v", e)
	}
	if e := byAniDB(t, es, 4932); len(e.IMDbIDs) != 7 {
		t.Errorf("AniDB 4932 IMDb: %v", e.IMDbIDs)
	}
	abs := Season{Number: AbsoluteSeason, Absolute: true, Set: true}
	if e := byAniDB(t, es, 19); e.TVDBSeason != abs || e.TMDBSeason != abs {
		t.Errorf("AniDB 19 seasons: %+v %+v", e.TVDBSeason, e.TMDBSeason)
	}
	if e := byAniDB(t, es, 1497); e.TVDBSeason != (Season{Set: true}) || e.TVDBOffset != -1 {
		t.Errorf("AniDB 1497: season %+v offset %d", e.TVDBSeason, e.TVDBOffset)
	}
	if e := byAniDB(t, es, 49); e.TVDBOffset != 2 || e.TMDBOffset != 2 {
		t.Errorf("AniDB 49 offsets: %d %d", e.TVDBOffset, e.TMDBOffset)
	}
	if e := byAniDB(t, es, 25); !slices.Equal(e.Before, []SpecialBefore{{Special: 1, Episode: 26}}) {
		t.Errorf("AniDB 25 before: %v", e.Before)
	}
	if e := byAniDB(t, es, 62); e.Supplement == nil || !e.Supplement.Replace || e.Supplement.Studios[0] != "Hal Film Maker" {
		t.Errorf("AniDB 62 supplement: %+v", e.Supplement)
	}
	if e := byAniDB(t, es, 741); e.Supplement == nil || !e.Supplement.Replace ||
		!slices.Equal(e.Supplement.Fanart, []string{"http://www.thetvdb.com/banners/fanart/original/191221-1.jpg"}) {
		t.Errorf("AniDB 741 fanart: %+v", e.Supplement)
	}

	// Mapping rows.
	gal := byAniDB(t, es, 108)
	if len(gal.Mappings) != 3 || !slices.Equal(gal.Mappings[0].Episodes[0].Targets, []int{6, 7}) ||
		!slices.Equal(gal.Mappings[0].Episodes[1].Targets, []int{8, 9, 10, 11}) {
		t.Errorf("AniDB 108 '+' targets: %+v", gal.Mappings)
	}
	if m := byAniDB(t, es, 113).Mappings; len(m) != 1 || len(m[0].Episodes) != 2 || m[0].Episodes[0].AniDB != 1 || m[0].Episodes[1].Targets[0] != 0 {
		t.Errorf("AniDB 113 (no leading ';'): %+v", m)
	}
	if m := byAniDB(t, es, 9304).Mappings; len(m) != 1 || !m[0].Range || m[0].Start != 1 || m[0].End != 0 || m[0].Offset != 7 {
		t.Errorf("AniDB 9304 offset-only row: %+v", m)
	}
	op := byAniDB(t, es, 69)
	last := op.Mappings[len(op.Mappings)-1]
	if !last.Range || last.Start != 1156 || last.End != 0 || last.Offset != -1155 || last.TVDBSeason.Number != 23 {
		t.Errorf("AniDB 69 open-ended row: %+v", last)
	}
	if op.Mappings[1].TVDBSeason.Set || !op.Mappings[1].TMDBSeason.Set {
		t.Errorf("AniDB 69 TMDB-only row: %+v", op.Mappings[1])
	}
	if m := byAniDB(t, es, 19).Mappings[0]; !m.Range || m.Offset != 0 || m.End != 12 {
		t.Errorf("AniDB 19 range without offset: %+v", m)
	}
	if m := byAniDB(t, es, 1091).Mappings; len(m) != 1 || m[0].AniDBSeason != 2 {
		t.Errorf("AniDB 1091 anidbseason 2: %+v", m)
	}
	if m := byAniDB(t, es, 4880).Mappings[0]; !m.TVDBSeason.Set || !m.TMDBSeason.Set {
		t.Errorf("AniDB 4880 row with both seasons: %+v", m)
	}
}

func wrapList(entries string) string {
	return `<?xml version="1.0" encoding="utf-8"?>` + "\n<anime-list>" + entries + "</anime-list>\n"
}

func TestParseAnimeListsOddities(t *testing.T) {
	in := wrapList(`
  <!-- a comment -->
  <anime anidbid="10" tvdbid="12a" defaulttvdbseason="x" episodeoffset="lots" tmdbtv="-5" tmdbseason="a" tmdboffset="" tmdbid="1,abc,,1" imdbid="tt1,nm2,tt3,">
    <name>  Odd	Entry  </name>
    <unknown><deep attr="1">text</deep></unknown>
    <mapping-list>
      <mapping anidbseason="0" tvdbseason="0">;x-1;3;4-5+y;6-7;</mapping>
      <mapping anidbseason="1" tvdbseason="2" start="9" end="3" offset="1"/>
      <mapping anidbseason="1">;1-1;</mapping>
      <mapping anidbseason="z" tvdbseason="1">;1-1;</mapping>
      <surprise/>
    </mapping-list>
    <before>;1-2;bad;</before>
  </anime>
  <anime tvdbid="1"><name>No AniDB ID</name></anime>
  <anime anidbid="0"><name>Zero</name></anime>
  <something-else anidbid="11"/>
  <anime anidbid="12" tvdbid="UNKNOWN"><name>Upper marker</name></anime>
`)
	es, err := ParseAnimeLists(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 2 {
		t.Fatalf("got %d entries, want 2 (no-ID and zero-ID entries dropped): %+v", len(es), es)
	}
	e := es[0]
	if e.AniDBID != 10 || e.Name != "Odd Entry" || e.TVDBID != 0 || e.TVDBMarker != "" || e.TVDBSeason.Set || e.TVDBOffset != 0 || e.TMDBTV != 0 {
		t.Errorf("odd entry: %+v", e)
	}
	if !e.TMDBSeason.Absolute || !slices.Equal(e.TMDBMovies, []int{1}) || !slices.Equal(e.IMDbIDs, []string{"tt1", "tt3"}) {
		t.Errorf("odd entry lists: %+v", e)
	}
	if len(e.Mappings) != 1 || len(e.Mappings[0].Episodes) != 1 || e.Mappings[0].Episodes[0].AniDB != 6 {
		t.Errorf("only the valid pair of the valid row should stay: %+v", e.Mappings)
	}
	if !slices.Equal(e.Before, []SpecialBefore{{1, 2}}) {
		t.Errorf("before: %v", e.Before)
	}
	if len(e.Notes) == 0 || len(e.Notes) > maxNotes {
		t.Errorf("want 1..%d notes, got %v", maxNotes, e.Notes)
	}
	joined := strings.Join(e.Notes, "\n")
	for _, want := range []string{`tvdbid "12a"`, `defaulttvdbseason "x"`, `imdbid "nm2"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes %q lack %q", joined, want)
		}
	}
	if es[1].TVDBMarker != "unknown" {
		t.Errorf("marker not lower-cased: %q", es[1].TVDBMarker)
	}
}

func TestParseAnimeListsRefuses(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want error
		text string
	}{
		{"html page", "<!DOCTYPE html><html><body>rate limited</body></html>", nil, "not <anime-list>"},
		{"empty list", wrapList(""), ErrEmpty, ""},
		{"only invalid entries", wrapList(`<anime anidbid="x"/>`), ErrEmpty, ""},
		{"truncated", `<anime-list><anime anidbid="1"><name>A`, nil, "malformed XML"},
		{"not XML", "{}", nil, "malformed XML"},
		{"empty input", "", nil, "malformed XML"},
		{"mismatched tags", `<anime-list><anime anidbid="1"></name></anime-list>`, nil, "malformed XML"},
		{"text after root", wrapList(`<anime anidbid="1"/>`) + "junk", nil, "after the root"},
		{"second root", wrapList(`<anime anidbid="1"/>`) + "<anime-list/>", nil, "second root"},
		{"entity bomb", `<!DOCTYPE l [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]><anime-list><anime anidbid="1"><name>&b;</name></anime></anime-list>`, nil, "malformed XML"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseAnimeLists(strings.NewReader(c.in))
			if err == nil {
				t.Fatal("want an error")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if c.text != "" && !strings.Contains(err.Error(), c.text) {
				t.Errorf("got %q, want it to mention %q", err, c.text)
			}
		})
	}
}

func TestParseAnimeListsCaps(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 11; i++ {
		fmt.Fprintf(&b, `<anime anidbid="%d"><name>n</name></anime>`, i)
	}
	in := wrapList(b.String())
	if _, err := parseAnimeLists(strings.NewReader(in), MaxInput, 10); !errors.Is(err, ErrTooManyEntries) {
		t.Errorf("11 entries with cap 10: %v", err)
	}
	if es, err := parseAnimeLists(strings.NewReader(in), MaxInput, 11); err != nil || len(es) != 11 {
		t.Errorf("11 entries with cap 11: %d %v", len(es), err)
	}
	if _, err := parseAnimeLists(strings.NewReader(in), int64(len(in)-1), 100); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one byte over: %v", err)
	}
	if _, err := parseAnimeLists(strings.NewReader(in), int64(len(in)), 100); err != nil {
		t.Errorf("exactly at the cap: %v", err)
	}

	// Long fields are cut, many rows and pairs are capped.
	long := strings.Repeat("é", maxName)
	var rows strings.Builder
	for i := 0; i < maxMappings+5; i++ {
		rows.WriteString(`<mapping anidbseason="0" tvdbseason="0">;1-1;</mapping>`)
	}
	var pairs strings.Builder
	for i := 1; i <= maxEpisodeMap+5; i++ {
		fmt.Fprintf(&pairs, ";%d-%d", i, i)
	}
	in = wrapList(`<anime anidbid="1"><name>` + long + `</name><mapping-list>` + rows.String() +
		`<mapping anidbseason="1" tvdbseason="1">` + pairs.String() + `;</mapping></mapping-list></anime>`)
	es, err := ParseAnimeLists(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	e := es[0]
	if len(e.Name) > maxName || !strings.HasPrefix(long, e.Name) {
		t.Errorf("name is %d bytes, want ≤ %d and cut on a rune", len(e.Name), maxName)
	}
	if len(e.Mappings) != maxMappings || len(e.Notes) == 0 {
		t.Errorf("rows: %d, notes %v", len(e.Mappings), e.Notes)
	}
}

func TestCappedReader(t *testing.T) {
	r := &capped{r: strings.NewReader("12345"), n: 5}
	if b, err := io.ReadAll(r); err != nil || string(b) != "12345" {
		t.Errorf("at the cap: %q %v", b, err)
	}
	r = &capped{r: strings.NewReader("123456"), n: 5}
	if _, err := io.ReadAll(r); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the cap: %v", err)
	}
}

func TestParseFribbFixture(t *testing.T) {
	es := loadFribb(t)
	if len(es) != 39 {
		t.Fatalf("got %d entries, want 39", len(es))
	}
	find := func(pred func(FribbEntry) bool) FribbEntry {
		t.Helper()
		for _, e := range es {
			if pred(e) {
				return e
			}
		}
		t.Fatal("no such entry")
		return FribbEntry{}
	}
	one := find(func(e FribbEntry) bool { return e.AniDBID == 1 })
	want := FribbEntry{Type: "TV", AniDBID: 1, AniListID: 290, MALID: 290, KitsuID: 265, TVDBID: 72025, TMDBTV: 26209,
		IMDbIDs: []string{"tt0286390"}, TVDBSeason: Season{Number: 1, Set: true}, TMDBSeason: Season{Number: 1, Set: true},
		AniSearchID: "3039", AnimePlanetID: "crest-of-the-stars", LiveChartID: "4157", AnimeNewsNetwork: "14", SimklID: "36462", AnimeCountdownID: "36462"}
	if fmt.Sprintf("%+v", one) != fmt.Sprintf("%+v", want) {
		t.Errorf("AniDB 1:\n got %+v\nwant %+v", one, want)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 7439 }); !slices.Equal(e.TMDBMovies, []int{73529, 73530, 122662}) || e.TMDBTV != 0 {
		t.Errorf("films: %+v", e)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 11 }); e.TVDBSeason != (Season{Set: true}) || e.TVDBOffset != 2 || e.TMDBSeason.Set {
		t.Errorf("season/offset tvdb only: %+v", e)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 102 }); e.TVDBSeason.Set || e.TMDBSeason != (Season{Number: 1, Set: true}) {
		t.Errorf("season tmdb only: %+v", e)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 1497 }); e.TVDBOffset != -1 {
		t.Errorf("negative offset: %+v", e)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 205 }); len(e.IMDbIDs) != 0 || len(e.Notes) != 0 {
		t.Errorf(`imdb_id [""] means none: %+v`, e)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 159 }); e.Type != "" {
		t.Errorf("missing type: %+v", e)
	}
	if e := find(func(e FribbEntry) bool { return e.AniDBID == 19827 }); e.Type != "UNKNOWN" {
		t.Errorf("UNKNOWN type: %+v", e)
	}
	if e := find(func(e FribbEntry) bool { return e.MALID == 38045 }); e.AniDBID != 0 || e.AniListID != 138257 || e.KitsuID != 41893 {
		t.Errorf("entry without AniDB: %+v", e)
	}
}

func TestParseFribbOddities(t *testing.T) {
	in := `[
 {"anidb_id": "42", "tvdb_id": "unknown", "imdb_id": "tt7", "themoviedb_id": {"movie": 5, "tv": null},
  "season": {"tvdb": "a", "tmdb": 1.5}, "episode_offset": {"tvdb": 999999999}, "type": 7, "new_field": {"x": [1,2]}},
 {"anilist_id": 3, "mal_id": -4, "kitsu_id": 1e3, "anime-planet_id": "has space"},
 {"type": "TV", "anisearch_id": 5},
 {"anidb_id": null, "kitsu_id": 9, "imdb_id": ["tt1", "tt1", 5]},
 null
]`
	es, err := ParseFribb(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 {
		t.Fatalf("got %d entries, want 3 (entry without anime IDs and null dropped): %+v", len(es), es)
	}
	a := es[0]
	if a.AniDBID != 42 || a.TVDBID != 0 || !slices.Equal(a.IMDbIDs, []string{"tt7"}) || !slices.Equal(a.TMDBMovies, []int{5}) ||
		!a.TVDBSeason.Absolute || a.TMDBSeason.Set || a.TVDBOffset != 0 || a.Type != "" {
		t.Errorf("entry 1: %+v", a)
	}
	joined := strings.Join(a.Notes, "\n")
	for _, want := range []string{"tvdb_id", "season.tmdb", "episode_offset.tvdb", "type"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes %q lack %q", joined, want)
		}
	}
	if b := es[1]; b.AniListID != 3 || b.MALID != 0 || b.KitsuID != 0 || b.AnimePlanetID != "" || len(b.Notes) != 3 {
		t.Errorf("entry 2: %+v", b)
	}
	if c := es[2]; c.KitsuID != 9 || !slices.Equal(c.IMDbIDs, []string{"tt1"}) {
		t.Errorf("entry 3: %+v", c)
	}
}

func TestParseFribbRefuses(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want error
		text string
	}{
		{"object", `{"anidb_id": 1}`, nil, "isn't an array"},
		{"empty array", `[]`, ErrEmpty, ""},
		{"array of numbers", `[1, 2]`, nil, "not an object"},
		{"truncated", `[{"anidb_id": 1}`, nil, "malformed JSON"},
		{"truncated mid-object", `[{"anidb_id": 1`, nil, "malformed JSON"},
		{"trailing data", `[{"anidb_id": 1}] [`, nil, "after the list"},
		{"html", `<html>`, nil, "malformed JSON"},
		{"empty input", ``, nil, "malformed JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseFribb(strings.NewReader(c.in))
			if err == nil {
				t.Fatal("want an error")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if c.text != "" && !strings.Contains(err.Error(), c.text) {
				t.Errorf("got %q, want it to mention %q", err, c.text)
			}
		})
	}
}

func TestParseFribbCaps(t *testing.T) {
	var b strings.Builder
	b.WriteString("[")
	for i := 1; i <= 11; i++ {
		if i > 1 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"anidb_id": %d}`, i)
	}
	b.WriteString("]")
	in := b.String()
	if _, err := parseFribb(strings.NewReader(in), MaxInput, 10); !errors.Is(err, ErrTooManyEntries) {
		t.Errorf("11 entries with cap 10: %v", err)
	}
	if _, err := parseFribb(strings.NewReader(in), int64(len(in)-1), 100); !errors.Is(err, ErrTooLarge) {
		t.Errorf("one byte over: %v", err)
	}
	if es, err := parseFribb(strings.NewReader(in), int64(len(in)), 100); err != nil || len(es) != 11 {
		t.Errorf("exactly at the cap: %d %v", len(es), err)
	}
	// A huge list inside one entry is capped.
	ids := strings.Repeat(`"tt1",`, 10) + strings.TrimSuffix(strings.Repeat(`"tt2",`, 1), ",")
	var many strings.Builder
	for i := 1; i <= maxListIDs+10; i++ {
		fmt.Fprintf(&many, `,"tt%d"`, i+100)
	}
	es, err := ParseFribb(strings.NewReader(`[{"anidb_id": 1, "imdb_id": [` + ids + many.String() + `]}]`))
	if err != nil || len(es[0].IMDbIDs) != maxListIDs {
		t.Errorf("IMDb list cap: %v %d", err, len(es[0].IMDbIDs))
	}
}
