package animelists

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KRDucky/curator/internal/metadata"
)

func fixtureIndex(t *testing.T) *Index {
	t.Helper()
	return NewIndex(loadAnimeLists(t), loadFribb(t))
}

func id(p metadata.Provider, v string) metadata.ID { return metadata.ID{Provider: p, Value: v} }

func anidbIDs(ms []Match) []int {
	var out []int
	for _, m := range ms {
		out = append(out, m.AniDBID)
	}
	return out
}

func TestIndexLookup(t *testing.T) {
	ix := fixtureIndex(t)
	// 31 Anime-Lists entries, plus Fribb entries Anime-Lists lacks: AniDB
	// 102, 118, 205, 391, 8357, 19827 and three without an AniDB ID.
	if ix.Len() != 40 {
		t.Errorf("Len %d, want 40", ix.Len())
	}

	ms := ix.Lookup(metadata.Series, id(metadata.AniDB, "1"))
	if len(ms) != 1 {
		t.Fatalf("AniDB 1: %d matches", len(ms))
	}
	m := ms[0]
	want := []metadata.ID{id(metadata.AniDB, "1"), id(metadata.AniList, "290"), id(metadata.MAL, "290"), id(metadata.Kitsu, "265"),
		id(metadata.TVDB, "72025"), id(metadata.TMDB, "26209"), id(metadata.IMDb, "tt0286390")}
	if !slices.Equal(m.IDs, want) || m.Name != "Seikai no Monshou" || m.Type != "TV" {
		t.Errorf("AniDB 1:\n got %v\nwant %v", m, want)
	}
	if m.TVDB == nil || *m.TVDB != (Placement{Season: Season{Number: 1, Set: true}}) {
		t.Errorf("AniDB 1 TVDB placement: %+v", m.TVDB)
	}

	cases := []struct {
		name string
		kind metadata.Kind
		id   metadata.ID
		want []int
	}{
		{"TVDB series finds every season", metadata.Series, id(metadata.TVDB, "72025"), []int{1, 4, 5}},
		{"TMDB tv", metadata.Series, id(metadata.TMDB, "62913"), []int{3}},
		{"TMDB movie", metadata.Movie, id(metadata.TMDB, "128"), []int{7}},
		{"TMDB tv with a movie's number", metadata.Series, id(metadata.TMDB, "128"), nil},
		{"TMDB one of several films", metadata.Movie, id(metadata.TMDB, "73530"), []int{7439}},
		{"IMDb from a comma list", metadata.Movie, id(metadata.IMDb, "tt2048804"), []int{7439}},
		{"IMDb filled from Fribb", metadata.Series, id(metadata.IMDb, "tt0286390"), []int{1, 4, 5}},
		{"AniList", metadata.Series, id(metadata.AniList, "21"), []int{69}},
		{"MAL", metadata.Series, id(metadata.MAL, "1"), []int{23}},
		{"Kitsu", metadata.Series, id(metadata.Kitsu, "1"), []int{23}},
		{"Fribb-only entry", metadata.Series, id(metadata.MAL, "38045"), []int{0}},
		{"unknown ID", metadata.Series, id(metadata.AniDB, "999999"), nil},
		{"provider not in the lists", metadata.Series, id(metadata.TVMaze, "1"), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := anidbIDs(ix.Lookup(c.kind, c.id)); !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}

	// Oddities reach the Match.
	m, _ = ix.AniDB(7)
	if m.TVDBMarker != "movie" || m.TVDB != nil || !slices.Equal(m.TMDBMovies, []metadata.ID{id(metadata.TMDB, "128")}) {
		t.Errorf("AniDB 7: %+v", m)
	}
	m, _ = ix.AniDB(69)
	if m.TVDB == nil || !m.TVDB.Season.Absolute || m.TMDB == nil || !m.TMDB.Season.Absolute {
		t.Errorf("AniDB 69 absolute placements: %+v %+v", m.TVDB, m.TMDB)
	}
	m, _ = ix.AniDB(159)
	if m.TVDBMarker != "hentai" || len(m.IDs) != 1 {
		t.Errorf("AniDB 159: %+v", m)
	}
	m, _ = ix.AniDB(102) // only in Fribb: TVDB ID without a season
	if m.TVDB != nil || m.TMDB == nil || m.TMDB.Season.Number != 1 || !slices.Contains(m.IDs, id(metadata.TVDB, "70668")) {
		t.Errorf("AniDB 102: %+v", m)
	}
	m, _ = ix.AniDB(4932)
	if n := len(slices.DeleteFunc(slices.Clone(m.IDs), func(i metadata.ID) bool { return i.Provider != metadata.IMDb })); n != 7 {
		t.Errorf("AniDB 4932: %d IMDb IDs, want 7", n)
	}
	m, _ = ix.AniDB(11) // OVA placed in TVDB specials, also a TMDB film
	if m.TVDB == nil || m.TVDB.Season.Number != 0 || m.TVDB.Offset != 2 || len(m.TMDBMovies) != 1 {
		t.Errorf("AniDB 11: %+v", m)
	}

	// Results are copies.
	m.IDs[0] = id(metadata.AniDB, "0")
	m.TVDB.Offset = 99
	if again, _ := ix.AniDB(11); again.IDs[0].Value != "11" || again.TVDB.Offset != 2 {
		t.Error("a Match shares memory with the index")
	}
}

func TestEpisodeToTVDB(t *testing.T) {
	ix := fixtureIndex(t)
	const A = AbsoluteSeason
	cases := []struct {
		name               string
		anidb, season, ep  int
		wantSeason, wantEp int
		ok                 bool
	}{
		{"default season", 1, 1, 5, 1, 5, true},
		{"second season", 3, 1, 2, 2, 2, true},
		{"special by pair", 5, 0, 1, 0, 4, true},
		{"special without mapping", 5, 0, 2, 0, 0, false},
		{"regular to special by pair", 12, 1, 9, 0, 1, true},
		{"range with negative offset", 12, 1, 10, 1, 9, true},
		{"second range", 12, 1, 19, 1, 17, true},
		{"outside ranges uses default", 12, 1, 5, 1, 5, true},
		{"absolute series, range", 19, 1, 13, 2, 1, true},
		{"absolute series, range without offset", 19, 1, 5, 1, 5, true},
		{"absolute series beyond ranges", 19, 1, 30, A, 30, true},
		{"special range with offset", 23, 0, 1, 0, 2, true},
		{"pair to 0 beats range", 23, 0, 4, 0, 0, false},
		{"0 in one season, mapped in another", 25, 0, 1, 1, 26, true},
		{"0 and nothing else", 25, 0, 2, 0, 0, false},
		{"default season 0 with offset", 49, 1, 1, 0, 3, true},
		{"One Piece range", 69, 1, 100, 7, 9, true},
		{"One Piece open-ended range", 69, 1, 1200, 23, 45, true},
		{"One Piece special", 69, 0, 1, 0, 27, true},
		{"One Piece special to 0", 69, 0, 6, 0, 0, false},
		{"one AniDB episode, several TVDB", 108, 0, 3, 0, 6, true},
		{"special into season 1", 108, 0, 1, 1, 21, true},
		{"regular range offset +1", 108, 1, 21, 1, 22, true},
		{"negative episodeoffset below 1", 1497, 1, 1, 0, 0, false},
		{"negative episodeoffset", 1497, 1, 2, 0, 1, true},
		{"movie has no TVDB", 7, 1, 1, 0, 0, false},
		{"offset-only specials row", 9304, 0, 1, 0, 8, true},
		{"Naruto Shippuuden TVDB range", 4880, 1, 222, 10, 26, true},
		{"Naruto Shippuuden absolute", 4880, 1, 600, A, 600, true},
		{"AniDB season 2 row", 1091, 2, 1, 0, 0, false},
		{"TMDB-only rows ignored for TVDB", 9125, 0, 301, 0, 0, false},
		{"Fribb-only placement with offset", 391, 1, 1, 1, 2, true},
		{"Fribb-only without TVDB season", 102, 1, 1, 0, 0, false},
		{"unknown AniDB", 999999, 1, 1, 0, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, e, ok := ix.EpisodeToTVDB(c.anidb, c.season, c.ep)
			if ok != c.ok || (ok && (s != c.wantSeason || e != c.wantEp)) {
				t.Errorf("AniDB %d S%dE%d: got S%dE%d %v, want S%dE%d %v", c.anidb, c.season, c.ep, s, e, ok, c.wantSeason, c.wantEp, c.ok)
			}
		})
	}

	e, ok := ix.MapEpisode(metadata.TVDB, 108, 0, 4)
	if !ok || e.Season != 0 || e.Number != 8 || !slices.Equal(e.Also, []int{9, 10, 11}) {
		t.Errorf("multi-episode: %+v %v", e, ok)
	}
	if _, ok := ix.MapEpisode(metadata.IMDb, 1, 1, 1); ok {
		t.Error("MapEpisode to IMDb should fail")
	}
}

func TestEpisodeToTMDB(t *testing.T) {
	ix := fixtureIndex(t)
	cases := []struct {
		anidb, season, ep  int
		wantSeason, wantEp int
		ok                 bool
	}{
		{1, 1, 3, 1, 3, true},
		{69, 1, 100, 4, 9, true}, // TVDB says S7E9
		{69, 1, 1200, AbsoluteSeason, 1200, true},
		{4880, 1, 222, 11, 1, true}, // TVDB says S10E26
		{4880, 0, 1, 0, 0, false},
		{9125, 1, 1, 1, 2, true},   // movie entry with a TMDB tv placement, tmdboffset 1
		{9125, 0, 301, 1, 1, true}, // TMDB-only pair
		{49, 1, 1, 0, 3, true},
		{102, 1, 4, 1, 4, true}, // Fribb-only TMDB season
		{7, 1, 1, 0, 0, false},
	}
	for _, c := range cases {
		s, e, ok := ix.EpisodeToTMDB(c.anidb, c.season, c.ep)
		if ok != c.ok || (ok && (s != c.wantSeason || e != c.wantEp)) {
			t.Errorf("AniDB %d S%dE%d: got S%dE%d %v, want S%dE%d %v", c.anidb, c.season, c.ep, s, e, ok, c.wantSeason, c.wantEp, c.ok)
		}
	}
}

func TestOverrides(t *testing.T) {
	ix := fixtureIndex(t)
	refused := ix.Apply([]Override{
		{ // move Rizelmine to another TVDB series, numbered from season 3 on
			Key: id(metadata.AniDB, "19"), Set: []metadata.ID{id(metadata.TVDB, "111")},
			TVDB: &Placement{Season: Season{Number: 3, Set: true}, Offset: 1}, Mappings: []Mapping{},
			Reason: "TVDB merged the series",
		},
		{ // link a film the lists call "movie" to a series' specials
			Key: id(metadata.AniList, "164"), Set: []metadata.ID{id(metadata.TVDB, "222")},
			TVDB:   &Placement{Season: Season{Number: 0, Set: true}},
			Reason: "film shown as a special",
		},
		{ // drop a wrong IMDb ID
			Key: id(metadata.AniDB, "1"), Unlink: []metadata.Provider{metadata.IMDb},
			Reason: "IMDb ID belongs to the franchise",
		},
		{ // an entry neither list has yet
			Key: id(metadata.AniDB, "30000"), Set: []metadata.ID{id(metadata.AniList, "500000"), id(metadata.TVDB, "333")},
			TVDB:   &Placement{Season: Season{Number: 2, Set: true}},
			Reason: "new show",
		},
	})
	if refused != nil {
		t.Fatal(refused)
	}
	m, _ := ix.AniDB(19)
	if m.Override != "TVDB merged the series" || !slices.Contains(m.IDs, id(metadata.TVDB, "111")) || slices.Contains(m.IDs, id(metadata.TVDB, "83692")) {
		t.Errorf("AniDB 19: %+v", m)
	}
	if s, e, ok := ix.EpisodeToTVDB(19, 1, 13); !ok || s != 3 || e != 14 {
		t.Errorf("override placement and cleared mappings: S%dE%d %v", s, e, ok)
	}
	if got := anidbIDs(ix.Lookup(metadata.Series, id(metadata.TVDB, "83692"))); got != nil {
		t.Errorf("old TVDB ID still finds %v", got)
	}
	m, _ = ix.AniDB(7)
	if m.TVDBMarker != "" || m.TVDB == nil || m.TVDB.Season.Number != 0 {
		t.Errorf("AniDB 7 via AniList key: %+v", m)
	}
	if s, e, ok := ix.EpisodeToTVDB(7, 1, 1); !ok || s != 0 || e != 1 {
		t.Errorf("AniDB 7 after override: S%dE%d %v", s, e, ok)
	}
	if got := anidbIDs(ix.Lookup(metadata.Series, id(metadata.IMDb, "tt0286390"))); !slices.Equal(got, []int{4, 5}) {
		t.Errorf("unlinked IMDb still finds %v", got)
	}
	if got := anidbIDs(ix.Lookup(metadata.Series, id(metadata.AniList, "500000"))); !slices.Equal(got, []int{30000}) {
		t.Errorf("new entry: %v", got)
	}
	if s, e, ok := ix.EpisodeToTVDB(30000, 1, 4); !ok || s != 2 || e != 4 {
		t.Errorf("new entry episode: S%dE%d %v", s, e, ok)
	}

	// Apply replaces the overrides in force; nil restores the lists.
	if refused := ix.Apply(nil); refused != nil {
		t.Fatal(refused)
	}
	if m, _ := ix.AniDB(19); m.Override != "" || !slices.Contains(m.IDs, id(metadata.TVDB, "83692")) {
		t.Errorf("after Apply(nil): %+v", m)
	}
	if _, ok := ix.AniDB(30000); ok {
		t.Error("override entry survived Apply(nil)")
	}
}

func TestOverridesRefused(t *testing.T) {
	ix := fixtureIndex(t)
	good := Override{Key: id(metadata.AniDB, "1"), Unlink: []metadata.Provider{metadata.IMDb}, Reason: "ok"}
	cases := []struct {
		name string
		o    Override
		text string
	}{
		{"no reason", Override{Key: id(metadata.AniDB, "1")}, "reason"},
		{"TVDB key", Override{Key: id(metadata.TVDB, "1"), Reason: "r"}, "key must be"},
		{"bad key value", Override{Key: id(metadata.AniDB, "abc"), Reason: "r"}, "isn't a valid anidb ID"},
		{"bad IMDb", Override{Key: id(metadata.AniDB, "1"), Set: []metadata.ID{id(metadata.IMDb, "nm1")}, Reason: "r"}, "IMDb"},
		{"provider not in lists", Override{Key: id(metadata.AniDB, "1"), Set: []metadata.ID{id(metadata.TVMaze, "1")}, Reason: "r"}, "don't hold"},
		{"film with TVDB ID", Override{Key: id(metadata.AniDB, "1"), TMDBMovies: []metadata.ID{id(metadata.TVDB, "1")}, Reason: "r"}, "TMDBMovies"},
		{"placement without season", Override{Key: id(metadata.AniDB, "1"), TVDB: &Placement{}, Reason: "r"}, "placement"},
		{"mapping without target", Override{Key: id(metadata.AniDB, "1"), Mappings: []Mapping{{Episodes: []EpisodeMap{{AniDB: 1}}}}, Reason: "r"}, "no target"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			later := Override{Key: id(metadata.AniDB, "4"), Unlink: []metadata.Provider{metadata.IMDb}, Reason: "later"}
			refused := ix.Apply([]Override{good, c.o, later})
			if len(refused) != 1 || refused[0].N != 1 || !strings.Contains(refused[0].Error(), c.text) || !strings.Contains(refused[0].Error(), "override 2") {
				t.Fatalf("got %v, want override 2 refused for %q", refused, c.text)
			}
			if err := c.o.Check(); err == nil {
				t.Error("Check accepted it")
			}
			// The valid overrides before and after it still apply.
			if m, _ := ix.AniDB(1); slices.Contains(m.IDs, id(metadata.IMDb, "tt0286390")) || m.Override != "ok" {
				t.Errorf("first override not applied: %+v", m)
			}
			if m, _ := ix.AniDB(4); m.Override != "later" {
				t.Errorf("third override not applied: %+v", m)
			}
		})
	}
}

// An override setting an ID another entry holds takes it from that entry.
func TestOverrideTakesID(t *testing.T) {
	ix := fixtureIndex(t)
	o := Override{Key: id(metadata.AniDB, "1"), Set: []metadata.ID{id(metadata.AniList, "21")}, Reason: "AniList 21 is this one"}
	if refused := ix.Check([]Override{o}); refused != nil {
		t.Fatalf("Check = %v", refused)
	}
	if m, _ := ix.AniDB(1); slices.Contains(m.IDs, id(metadata.AniList, "21")) {
		t.Fatal("Check changed the index")
	}
	if refused := ix.Apply([]Override{o}); refused != nil {
		t.Fatalf("Apply = %v", refused)
	}
	if got := anidbIDs(ix.Lookup(metadata.Series, id(metadata.AniList, "21"))); !slices.Equal(got, []int{1}) {
		t.Errorf("AniList 21 finds %v, want [1]", got)
	}
	m, _ := ix.AniDB(69)
	if slices.ContainsFunc(m.IDs, func(x metadata.ID) bool { return x.Provider == metadata.AniList }) || !strings.Contains(m.Override, "anilist:21 moved to anidb:1") {
		t.Errorf("previous holder: %+v", m)
	}
}

func TestIndexConcurrentUse(t *testing.T) {
	ix := fixtureIndex(t)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 50 {
				ix.Lookup(metadata.Series, id(metadata.TVDB, "72025"))
				ix.EpisodeToTVDB(69, 1, 100+j)
				if i == 0 {
					_ = ix.Apply([]Override{{Key: id(metadata.AniDB, fmt.Sprint(40000+j)), Reason: "r"}})
				}
			}
		})
	}
	wg.Wait()
}

func TestNewIndexEmptyAndDuplicates(t *testing.T) {
	ix := NewIndex(nil, nil)
	if ix.Len() != 0 || ix.Lookup(metadata.Series, id(metadata.AniDB, "1")) != nil {
		t.Error("empty index found something")
	}
	if _, _, ok := ix.EpisodeToTVDB(1, 1, 1); ok {
		t.Error("empty index mapped an episode")
	}
	ix = NewIndex([]AniDBEntry{{AniDBID: 1, Name: "first"}, {AniDBID: 1, Name: "second"}, {AniDBID: 0}}, nil)
	if m, _ := ix.AniDB(1); ix.Len() != 1 || m.Name != "first" {
		t.Errorf("duplicates: len %d, %+v", ix.Len(), m)
	}
}

func TestIndexHolds(t *testing.T) {
	entries, err := ParseAnimeLists(strings.NewReader(`<anime-list>
		<anime anidbid="1" tvdbid="50" defaulttvdbseason="1"><name>First cour</name><mapping-list><mapping anidbseason="0" tvdbseason="0">;1-3;</mapping></mapping-list></anime>
		<anime anidbid="2" tvdbid="50" defaulttvdbseason="1" episodeoffset="12"><name>Second cour</name></anime>
		<anime anidbid="3" tvdbid="50" defaulttvdbseason="0" episodeoffset="4"><name>OVA</name></anime>
		<anime anidbid="4" tvdbid="50" defaulttvdbseason="1" episodeoffset="5"><name>Film</name></anime>
		<anime anidbid="5" tvdbid="50"><name>Not placed</name></anime>
		<anime anidbid="6" tvdbid="60" defaulttvdbseason="a"><name>Absolute</name></anime>
		<anime anidbid="7" tvdbid="70" defaulttvdbseason="1"><name>Over two seasons</name><mapping-list><mapping anidbseason="1" tvdbseason="2" start="11" end="20" offset="-10"/><mapping anidbseason="1" tvdbseason="3">;21-1+2;</mapping></mapping-list></anime>
		<anime anidbid="8" tvdbid="80" defaulttvdbseason="1"><name>First season</name></anime>
		<anime anidbid="9" tvdbid="80" defaulttvdbseason="2" episodeoffset="1"><name>Second, with a special among the first</name><mapping-list><mapping anidbseason="0" tvdbseason="1">;1-3;</mapping></mapping-list></anime>
		</anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	ix := NewIndex(entries, []FribbEntry{{AniDBID: 4, Type: "MOVIE", MALID: 44}, {AniDBID: 1, AniListID: 11}, {AniDBID: 1, KitsuID: 12}, {AniDBID: 6, KitsuID: 12}})
	for _, c := range []struct {
		entry        metadata.ID
		series       string
		slot         Slot
		holds, known bool
	}{
		{id(metadata.AniDB, "1"), "50", Slot{1, 1, 0}, true, true},
		{id(metadata.AniList, "11"), "50", Slot{1, 12, 0}, true, true}, // the film at 6 ends nothing
		{id(metadata.AniDB, "1"), "50", Slot{1, 13, 0}, false, true},
		{id(metadata.AniDB, "1"), "50", Slot{2, 1, 0}, false, true},
		{id(metadata.AniDB, "2"), "50", Slot{1, 13, 0}, true, true},
		{id(metadata.AniDB, "2"), "50", Slot{1, 12, 0}, false, true},
		{id(metadata.AniDB, "1"), "50", Slot{0, 3, 0}, true, true},
		{id(metadata.AniDB, "2"), "50", Slot{0, 3, 0}, false, true},  // it's the first's
		{id(metadata.AniDB, "2"), "50", Slot{0, 1, 0}, false, false}, // nobody's
		{id(metadata.AniDB, "3"), "50", Slot{0, 5, 0}, true, true},
		{id(metadata.AniDB, "3"), "50", Slot{0, 4, 0}, false, true},
		{id(metadata.AniDB, "3"), "50", Slot{1, 5, 0}, false, true},
		{id(metadata.MAL, "44"), "50", Slot{1, 6, 0}, true, true},
		{id(metadata.AniDB, "5"), "50", Slot{1, 1, 0}, false, false},
		{id(metadata.AniDB, "1"), "60", Slot{1, 1, 0}, false, false}, // another series
		{id(metadata.AniDB, "6"), "60", Slot{21, 1, 892}, true, true},
		{id(metadata.AniDB, "6"), "60", Slot{21, 1, 0}, false, false},
		{id(metadata.AniDB, "7"), "70", Slot{1, 10, 0}, true, true},
		{id(metadata.AniDB, "7"), "70", Slot{2, 10, 0}, true, true},
		{id(metadata.AniDB, "7"), "70", Slot{2, 11, 0}, false, true},
		{id(metadata.AniDB, "7"), "70", Slot{3, 2, 0}, true, true},
		{id(metadata.AniDB, "7"), "70", Slot{3, 3, 0}, false, true},
		{id(metadata.AniDB, "8"), "80", Slot{1, 3, 0}, true, true}, // another season's entry ends nothing
		{id(metadata.Kitsu, "12"), "50", Slot{1, 1, 0}, true, true},
		{id(metadata.Kitsu, "12"), "50", Slot{2, 1, 0}, false, false}, // it's in another series as well
		{id(metadata.AniDB, "99"), "50", Slot{1, 1, 0}, false, false},
		{id(metadata.IMDb, "tt0000001"), "50", Slot{1, 1, 0}, false, false},
	} {
		if holds, known := ix.Holds(c.entry, id(metadata.TVDB, c.series), c.slot); holds != c.holds || known != c.known {
			t.Errorf("%s in %s, %+v: %v, %v; want %v, %v", c.entry, c.series, c.slot, holds, known, c.holds, c.known)
		}
	}
}

func TestIndexTranslate(t *testing.T) {
	entries, err := ParseAnimeLists(strings.NewReader(`<anime-list>
		<anime anidbid="1" tvdbid="50" defaulttvdbseason="1" tmdbtv="51" tmdbseason="1"><name>First cour</name></anime>
		<anime anidbid="2" tvdbid="50" defaulttvdbseason="1" episodeoffset="12" tmdbtv="51" tmdbseason="2"><name>Second cour</name></anime>
		<anime anidbid="3" tvdbid="60" defaulttvdbseason="1"><name>Not at TMDB</name></anime>
		<anime anidbid="4" tvdbid="70" defaulttvdbseason="a" tmdbtv="71" tmdbseason="1"><name>Absolute</name></anime>
		</anime-list>`))
	if err != nil {
		t.Fatal(err)
	}
	ix := NewIndex(entries, nil)
	tvdb, tmdb := func(v string) metadata.ID { return id(metadata.TVDB, v) }, func(v string) metadata.ID { return id(metadata.TMDB, v) }
	for _, c := range []struct {
		from, to metadata.ID
		slot     Slot
		season   int
		number   int
		ok       bool
	}{
		{tvdb("50"), tmdb("51"), Slot{1, 3, 0}, 1, 3, true},
		{tvdb("50"), tmdb("51"), Slot{1, 14, 0}, 2, 2, true},
		{tmdb("51"), tvdb("50"), Slot{2, 2, 0}, 1, 14, true},
		{id(metadata.AniDB, "2"), tvdb("50"), Slot{1, 1, 0}, 1, 13, true},
		{tvdb("70"), tmdb("71"), Slot{2, 5, 30}, 1, 30, true},
		{tmdb("71"), tvdb("70"), Slot{1, 30, 0}, AbsoluteSeason, 30, true},
		{tvdb("50"), tmdb("51"), Slot{3, 1, 0}, 0, 0, false}, // no such season
		{tvdb("50"), tmdb("71"), Slot{1, 1, 0}, 0, 0, false}, // another series
		{tvdb("60"), tmdb("61"), Slot{1, 1, 0}, 0, 0, false},
		{tvdb("50"), id(metadata.AniList, "9"), Slot{1, 1, 0}, 0, 0, false},
	} {
		at, ok := ix.Translate(c.from, c.to, c.slot)
		if ok != c.ok || ok && (at.Season != c.season || at.Number != c.number) {
			t.Errorf("Translate(%s, %s, %+v) = %+v, %v; want S%dE%d, %v", c.from, c.to, c.slot, at, ok, c.season, c.number, c.ok)
		}
	}
}
