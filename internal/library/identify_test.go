package library

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

func pid(p metadata.Provider, v string) metadata.ID { return metadata.ID{Provider: p, Value: v} }

// nsKey is an ID in its namespace: a provider numbers movies and series
// separately, so tmdb 603 is one of each.
type nsKey struct {
	kind metadata.Kind
	id   metadata.ID
}

// nsMeta is a Metadata with separate movie and series namespaces, resolving
// through a real metadata store as metadata.Service does: the provider's own
// IDs first, then what the anime lists add.
type nsMeta struct {
	f        *fixture
	ix       *animelists.Index
	titles   map[nsKey]metadata.Title // IDs holds the provider's external IDs
	episodes map[metadata.ID][]metadata.Season
	names    map[string][]metadata.SearchResult
	asked    map[string]int
	epErr    map[metadata.ID]error
	err      error             // the answer for a title that isn't in titles
	once     error             // the answer to the next Get only
	onList   func(metadata.ID) // called before a list of episodes is given
	onGet    func(metadata.ID) // called before a title is given
}

func (m *nsMeta) Get(ctx context.Context, kind metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error) {
	if m.onGet != nil {
		m.onGet(id)
	}
	if err := m.once; err != nil {
		m.once = nil
		return metadata.Item{}, metadata.Title{}, err
	}
	t, ok := m.titles[nsKey{kind, id}]
	if !ok && m.err != nil {
		return metadata.Item{}, metadata.Title{}, m.err
	}
	if !ok {
		return metadata.Item{}, metadata.Title{}, errors.New(id.Provider.Name() + " has no " + string(kind) + " " + id.Value)
	}
	t.Kind, t.Source, t.SourceID = kind, id.Provider, id.Value
	sets := []metadata.IDSet{{Source: string(id.Provider), IDs: append([]metadata.ID{id}, t.IDs...)}}
	var other []metadata.ID
	for _, mt := range m.ix.Lookup(kind, id) {
		for _, x := range mt.IDs {
			anime := x.Provider != metadata.TVDB && x.Provider != metadata.TMDB && x.Provider != metadata.IMDb
			if anime || (kind == metadata.Series && x.Provider != metadata.IMDb) {
				other = append(other, x)
			}
		}
		if kind == metadata.Movie && len(mt.TMDBMovies) == 1 {
			other = append(other, mt.TMDBMovies[0])
		}
	}
	if len(other) > 0 {
		sets = append(sets, metadata.IDSet{Source: "anime-lists", IDs: other})
	}
	item, err := m.f.meta.ResolveFrom(ctx, kind, sets...)
	return item, t, err
}

func (m *nsMeta) Search(ctx context.Context, lib metadata.Library, query string, _ int) (metadata.SearchOutcome, error) {
	m.asked[query]++
	var out metadata.SearchOutcome
	p, v, isID := strings.Cut(query, ":")
	if res := m.names[query]; !isID || res != nil {
		out.Results = res
		return out, nil
	}
	id := pid(metadata.Provider(p), v)
	if id.Provider == metadata.IMDb {
		for k, t := range m.titles {
			if k.kind == lib.Kind() && slices.Contains(t.IDs, id) {
				out.Results = append(out.Results, result(k.id.Provider, k.id.Value, t.Name, t.Year, k.kind))
			}
		}
		return out, nil
	}
	_, t, err := m.Get(ctx, lib.Kind(), id)
	if err != nil {
		out.Skipped = append(out.Skipped, metadata.Skip{Provider: id.Provider, Reason: err.Error()})
		return out, nil
	}
	out.Results = append(out.Results, t.Result())
	return out, nil
}

func (m *nsMeta) Episodes(_ context.Context, id metadata.ID, _ string) ([]metadata.Season, string, error) {
	if m.onList != nil {
		m.onList(id)
	}
	if err := m.epErr[id]; err != nil {
		return nil, "", err
	}
	if id.Provider != metadata.TVDB && id.Provider != metadata.TMDB { // as metadata.Service
		return nil, "", errors.New("episodes come from TMDB or TVDB, not " + id.Provider.Name())
	}
	return m.episodes[id], "", nil
}

// Show Two has two AniDB entries (season 1 and 2) under one TVDB series;
// entry 300 is a film.
const identifyLists = `<?xml version="1.0" encoding="utf-8"?>
<anime-list>
  <anime anidbid="100" tvdbid="5000" defaulttvdbseason="1" episodeoffset="" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="" imdbid=""><name>Show Two</name></anime>
  <anime anidbid="200" tvdbid="5000" defaulttvdbseason="2" episodeoffset="" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="" imdbid=""><name>Show Two 2</name></anime>
  <anime anidbid="300" tvdbid="movie" defaulttvdbseason="" episodeoffset="" tmdbtv="" tmdbseason="" tmdboffset="" tmdbid="9300" imdbid=""><name>Show Two: The Movie</name></anime>
</anime-list>`

type identifyFixture struct {
	*fixture
	svc   *Service
	meta  *nsMeta
	anime string
}

func newIdentifyFixture(t *testing.T) *identifyFixture {
	t.Helper()
	f := newFixture(t)
	entries, err := animelists.ParseAnimeLists(strings.NewReader(identifyLists))
	if err != nil {
		t.Fatal(err)
	}
	fribb, err := animelists.ParseFribb(strings.NewReader(`[
	  {"type":"TV","anidb_id":100,"anilist_id":1100,"mal_id":2100,"kitsu_id":3100,"tvdb_id":5000},
	  {"type":"TV","anidb_id":200,"anilist_id":1200,"mal_id":2200,"kitsu_id":3200,"tvdb_id":5000}]`))
	if err != nil {
		t.Fatal(err)
	}
	ix := animelists.NewIndex(entries, fribb)
	abs := func(s, n, a int) metadata.Episode {
		e := ep(s, n, "e"+string(rune('a'+a)), now)
		e.Absolute = a
		return e
	}
	series, movie := metadata.Series, metadata.Movie
	m := &nsMeta{f: f, ix: ix, asked: map[string]int{},
		titles: map[nsKey]metadata.Title{
			{series, tvdb("73244")}: {Name: "The Office (US)", Year: 2005, IDs: []metadata.ID{tmdb("2316"), pid(metadata.IMDb, "tt0386676")}},
			{series, tmdb("2316")}:  {Name: "The Office", Year: 2005, IDs: []metadata.ID{tvdb("73244"), pid(metadata.IMDb, "tt0386676")}},
			{series, tvdb("81189")}: {Name: "Breaking Bad", Year: 2008, IDs: []metadata.ID{pid(metadata.IMDb, "tt0903747")}},
			{series, tvdb("5000")}:  {Name: "Show Two", Year: 2015},
			{movie, tmdb("603")}:    {Name: "The Matrix", Year: 1999, IDs: []metadata.ID{pid(metadata.IMDb, "tt0133093")}},
			{series, tmdb("603")}:   {Name: "Some Quiz", Year: 1988},
			{movie, tmdb("949")}:    {Name: "Heat", Year: 1995, IDs: []metadata.ID{pid(metadata.IMDb, "tt0113277")}},
			{movie, tmdb("9300")}:   {Name: "Show Two: The Movie", Year: 2017},
			{movie, tmdb("77")}:     {Name: "Only A Film", Year: 2001},
			// Claims Heat's IMDb ID, so the metadata store refuses it.
			{movie, tmdb("78")}: {Name: "Heat Again", Year: 1996, IDs: []metadata.ID{pid(metadata.IMDb, "tt0113277")}},
		},
		episodes: map[metadata.ID][]metadata.Season{
			tvdb("73244"): seasons(ep(1, 1, "901", now), ep(1, 2, "902", now)),
			tvdb("81189"): seasons(ep(1, 1, "801", now)),
			tvdb("5000"):  seasons(abs(1, 1, 1), abs(1, 2, 2), abs(2, 1, 3), abs(2, 2, 4)),
		},
		names: map[string][]metadata.SearchResult{
			"The Matrix":     {result(metadata.TMDB, "603", "The Matrix", 1999, movie)},
			"The Office":     {result(metadata.TVDB, "73244", "The Office", 2005, series)},
			"imdb:tt0888888": {result(metadata.TMDB, "949", "Heat", 1995, movie), result(metadata.TMDB, "78", "Heat Again", 1996, movie)},
			// Two providers give one IMDb ID to different films.
			"imdb:tt0999999": {result(metadata.TMDB, "949", "Heat", 1995, movie), result(metadata.TMDB, "77", "Only A Film", 2001, movie)},
		},
	}
	anime := filepath.Join(filepath.Dir(f.tv), "anime")
	if _, err := f.lib.AddRootFolder(f.ctx, metadata.LibraryAnime, anime, true); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(ServiceConfig{Store: f.lib, Metadata: m, Items: f.meta, Anime: fakeLists{ix: ix}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return &identifyFixture{fixture: f, svc: svc, meta: m, anime: anime}
}

// adopt makes files under root/folder and adopts the folder.
func (f *identifyFixture) adopt(t *testing.T, root, folder string, files ...string) AdoptResult {
	t.Helper()
	dir := filepath.Join(root, folder)
	touch(t, dir, files...)
	r, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *identifyFixture) unmatched(t *testing.T, lib metadata.Library) map[string]Unmatched {
	t.Helper()
	us, err := f.lib.UnmatchedIn(f.ctx, lib)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Unmatched{}
	for _, u := range us {
		out[filepath.Base(u.Path)] = u
	}
	return out
}

func TestIdentifyFolder(t *testing.T) {
	cases := []struct {
		name   string
		lib    string // tv, anime or movies
		folder string
		files  []string
		source metadata.ID // zero: not adopted
		reason []string    // parts of the reason
		cands  int
		note   string
	}{
		{name: "corroborating tags", lib: "tv", folder: "The Office {tvdb-73244} [tmdbid-2316] tt0386676", source: tvdb("73244")},
		{name: "one tag, any delimiter", lib: "tv", folder: "The Office (TVDBID=73244)", source: tvdb("73244")},
		{name: "legacy IMDb number", lib: "movies", folder: "The Matrix {imdb-133093}", source: tmdb("603")},
		{name: "two IDs from one provider", lib: "tv", folder: "The Office {tvdb-73244} {tvdb-81189}",
			reason: []string{"tvdb-73244 is The Office (US) (2005)", "tvdb-81189 is Breaking Bad (2008)"}, cands: 2},
		{name: "IDs from two providers disagree", lib: "tv", folder: "The Office {tvdb-73244} {imdb-tt0903747}",
			reason: []string{"The Office (US) (2005)", "imdb-tt0903747 is Breaking Bad (2008)"}, cands: 2},
		{name: "a second ID nobody has", lib: "tv", folder: "The Office {tvdb-73244} {tmdb-99999}",
			reason: []string{"tmdb-99999", "TMDB has no series 99999"}, cands: 1},
		{name: "an ID nothing can check is only noted", lib: "tv", folder: "The Office {tvdb-73244} {mal-987654}", source: tvdb("73244"), note: "mal-987654"},
		{name: "only an unknown ID", lib: "tv", folder: "The Office {tvdb-4040404}", reason: []string{"tvdb-4040404", "doesn't lead to a series"}},

		{name: "same number, movie library", lib: "movies", folder: "The Matrix (1999) {tmdb-603}", source: tmdb("603")},
		{name: "same number, wrong library", lib: "tv", folder: "The Matrix (1999) {tmdb-603}",
			reason: []string{"tmdb-603", "movie The Matrix (1999)", "series Some Quiz (1988)"}, cands: 1},
		{name: "same number, right library, name differs", lib: "tv", folder: "Quiz Night {tmdb-603}", source: tmdb("603")},
		{name: "a movie's ID in a series library", lib: "tv", folder: "Only A Film {tmdb-77}", reason: []string{"tmdb-77", "movie Only A Film (2001)"}},

		{name: "anime IDs of one entry", lib: "anime", folder: "Show Two [anidb-100] [malid-2100] [kitsuid-3100]", source: tvdb("5000")},
		{name: "two seasons' IDs on one series", lib: "anime", folder: "Show Two [anidb-100] [malid-2200]", source: tvdb("5000")},
		{name: "a film's anime ID in a series library", lib: "anime", folder: "Show Two [anidb-300]", reason: []string{"anidb-300", "a movie"}},
		{name: "anime IDs of other titles", lib: "anime", folder: "Show Two [anidb-100] {tvdb-81189}", reason: []string{"Show Two (2015)", "Breaking Bad (2008)"}, cands: 2},

		{name: "file tags identify an untagged folder", lib: "movies", folder: "matrix", files: []string{"m {tmdb-603}.mkv", "m {imdb-tt0133093} 4k.mkv"}, source: tmdb("603")},
		{name: "file tags disagree", lib: "movies", folder: "films", files: []string{"a {tmdb-603}.mkv", "b {tmdb-949}.mkv"},
			reason: []string{"The Matrix (1999)", "Heat (1995)"}, cands: 2},
		{name: "season folder tags identify an untagged folder", lib: "anime", folder: "untitled",
			files: []string{"Season 01 [anidb-100]/01.mkv", "Season 02 [anidb-200]/01.mkv"}, source: tvdb("5000")},
		{name: "a tag on an extra says nothing", lib: "movies", folder: "The Matrix (1999)", files: []string{"m.mkv", "Trailers/x {tmdb-949}.mkv"}, source: tmdb("603")},
		{name: "an ambiguous ID", lib: "movies", folder: "Heat {imdb-tt0999999}", reason: []string{"imdb-tt0999999", "Heat (1995)", "Only A Film (2001)"}, cands: 2},
		{name: "an ambiguous ID beside a sure one", lib: "movies", folder: "Heat {tmdb-949} {imdb-tt0999999}", reason: []string{"imdb-tt0999999", "Only A Film (2001)"}, cands: 2},
		{name: "a title whose own IDs conflict", lib: "movies", folder: "Heat {tmdb-949} {tmdb-78}", reason: []string{"tmdb-78", "movie IDs disagree"}, cands: 1},
		{name: "an ambiguous ID with a conflicting title", lib: "movies", folder: "Heat {imdb-tt0888888}", reason: []string{"Heat (1995) or Heat Again (1996)"}, cands: 2},
		{name: "one file's tag doesn't name a series folder", lib: "tv", folder: "The Office", files: []string{"Season 1/x - S01E01 {tvdb-81189}.mkv"}, source: tvdb("73244")},
		{name: "an ID inside the folder that leads nowhere is noted", lib: "movies", folder: "matrix", files: []string{"m {tmdb-603} {imdb-tt7654321}.mkv"}, source: tmdb("603"), note: "imdb-tt7654321"},
		{name: "file tags that lead nowhere fall back to the name", lib: "tv", folder: "The Office", files: []string{"Season 1/Office - S01E01 tt7654321.mkv"}, source: tvdb("73244")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newIdentifyFixture(t)
			root := map[string]string{"tv": f.tv, "anime": f.anime, "movies": f.mov}[c.lib]
			r := f.adopt(t, root, c.folder, append([]string{"readme.txt"}, c.files...)...)
			if c.source != (metadata.ID{}) {
				if r.Title == nil || r.Title.Source() != c.source {
					t.Fatalf("adopted %+v (reason %q); want %s", r.Title, r.Reason, c.source)
				}
				if c.note != "" && !strings.Contains(strings.Join(r.Notes, "\n"), c.note) {
					t.Errorf("notes %q don't mention %q", r.Notes, c.note)
				}
				return
			}
			if r.Title != nil {
				t.Fatalf("adopted as %s; want unmatched", r.Title.Name)
			}
			for _, want := range c.reason {
				if !strings.Contains(r.Reason, want) {
					t.Errorf("reason %q doesn't say %q", r.Reason, want)
				}
			}
			u, ok := f.unmatched(t, r.library(f))[c.folder]
			if !ok || u.Kind != UnmatchedFolder || u.Reason != r.Reason {
				t.Fatalf("unmatched entry = %+v", u)
			}
			if len(u.Candidates) != c.cands {
				t.Errorf("candidates = %+v; want %d", u.Candidates, c.cands)
			}
			var parsed struct{ Evidence []Evidence }
			if err := json.Unmarshal(u.Parsed, &parsed); err != nil || len(parsed.Evidence) == 0 {
				t.Errorf("evidence not kept: %s (%v)", u.Parsed, err)
			}
		})
	}
}

func (r AdoptResult) library(f *identifyFixture) metadata.Library {
	switch filepath.Dir(r.Path) {
	case f.tv:
		return metadata.LibraryTV
	case f.mov:
		return metadata.LibraryMovies
	}
	return metadata.LibraryAnime
}

// Tags on files are checked against the title they sit in.
func TestIdentifyFiles(t *testing.T) {
	f := newIdentifyFixture(t)
	r := f.adopt(t, f.tv, "The Office {tvdb-73244}",
		"Season 01 {tmdb-2316}/The Office - S01E01 {tvdb-73244}.mkv", // the title's own IDs
		"Season 01/The Office - S01E02 {tvdb-902}.mkv",               // this episode's own ID
		"Season 01/The Office - S01E02 copy {tvdb-901}.mkv",          // another episode's ID
		"Season 01/Breaking Bad - S01E01 {tvdb-81189}.mkv",           // another title
		"Season 01/Office - S01E01 {imdb-tt7654321}.mkv",             // nobody knows it
		"Season 09/Breaking Bad - S09E09 {tvdb-81189}.mkv",
		"Season 01/Office - S01E01 [malid-987654].mkv", // can't be checked
	)
	if r.Title == nil || r.Files != 3 || r.Unmatched != 4 || r.Pending != 0 {
		t.Fatalf("adopt = %+v (reason %q)", r, r.Reason)
	}
	if !strings.Contains(strings.Join(r.Notes, "\n"), "mal-987654") {
		t.Errorf("the unchecked tag isn't noted: %q", r.Notes)
	}
	um := f.unmatched(t, metadata.LibraryTV)
	for file, want := range map[string]string{
		"The Office - S01E02 copy {tvdb-901}.mkv": "S01E01",
		"Breaking Bad - S01E01 {tvdb-81189}.mkv":  "tvdb-81189 is Breaking Bad (2008), not The Office (US)",
		"Breaking Bad - S09E09 {tvdb-81189}.mkv":  "tvdb-81189 is Breaking Bad (2008), not The Office (US)",
		"Office - S01E01 {imdb-tt7654321}.mkv":    "imdb-tt7654321",
	} {
		u, ok := um[file]
		if !ok || !strings.Contains(u.Reason, want) || u.TitleID != r.Title.ID {
			t.Errorf("%s = %+v; want reason with %q", file, u, want)
		}
	}
	if c := um["Breaking Bad - S01E01 {tvdb-81189}.mkv"].Candidates; len(c) != 1 || c[0].ID != tvdb("81189") {
		t.Errorf("candidates = %+v; want Breaking Bad", c)
	}
	// One lookup per ID, however many files carry it.
	if n := f.meta.asked["tvdb:81189"]; n != 1 {
		t.Errorf("tvdb:81189 was looked up %d times", n)
	}

	files, _ := f.lib.Files(f.ctx, r.Title.ID)
	var parsed ParsedFile
	for _, fl := range files {
		if strings.Contains(fl.Path, "S01E01 {tvdb-73244}") {
			if err := json.Unmarshal(fl.Parsed, &parsed); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := []Evidence{
		{ID: tvdb("73244"), Scope: ScopeFile, Origin: OriginPath, Component: "The Office - S01E01 {tvdb-73244}.mkv", Tag: "tvdb-73244"},
		{ID: tvdb("73244"), Scope: ScopeTitle, Origin: OriginPath, Component: "The Office {tvdb-73244}", Tag: "tvdb-73244"},
		{ID: tmdb("2316"), Scope: ScopeSeason, Origin: OriginPath, Component: "Season 01 {tmdb-2316}", Tag: "tmdb-2316"},
	}
	if !slices.Equal(parsed.Evidence, want) {
		t.Errorf("evidence = %+v", parsed.Evidence)
	}
}

func TestIdentifyMovieFiles(t *testing.T) {
	f := newIdentifyFixture(t)
	r := f.adopt(t, f.mov, "The Matrix (1999) {tmdb-603}", "The Matrix {imdb-tt0133093}.mkv", "Heat {tmdb-949}.mkv")
	if r.Title == nil || r.Files != 1 || r.Unmatched != 1 {
		t.Fatalf("adopt = %+v", r)
	}
	if u := f.unmatched(t, metadata.LibraryMovies)["Heat {tmdb-949}.mkv"]; !strings.Contains(u.Reason, "tmdb-949 is Heat (1995), not The Matrix") {
		t.Errorf("Heat = %+v", u)
	}
}

// An absolute number under a season's own anime ID may count from that
// season. When the two readings are different episodes, neither is taken.
func TestIdentifyCourNumbers(t *testing.T) {
	f := newIdentifyFixture(t)
	r := f.adopt(t, f.anime, "Show Two [tvdbid-5000]",
		"Season 01 [anidb-100]/[Grp] Show Two - 01 [1080p].mkv", // both readings are S01E01
		"Season 02 [anidb-200]/[Grp] Show Two - 02 [1080p].mkv", // S02E02, or absolute 2 = S01E02
		"Season 02 [anidb-200]/[Grp] Show Two - 04 [1080p].mkv", // absolute 4; the season has no 4th episode
		"Part 2 [malid-2200]/[Grp] Show Two - S02E01 [1080p].mkv",
		"[Grp] Show Two - 03 [1080p].mkv",
	)
	if r.Title == nil || r.Files != 4 || r.Unmatched != 1 {
		t.Fatalf("adopt = %+v (reason %q) %+v", r, r.Reason, f.unmatched(t, metadata.LibraryAnime))
	}
	u := f.unmatched(t, metadata.LibraryAnime)["[Grp] Show Two - 02 [1080p].mkv"]
	for _, want := range []string{"anidb-200", "S02E02", "S01E02"} {
		if !strings.Contains(u.Reason, want) {
			t.Errorf("reason %q doesn't say %q", u.Reason, want)
		}
	}
}

// The same when the title folder itself carries one season's ID.
func TestIdentifyCourFolder(t *testing.T) {
	for _, c := range []struct {
		folder         string
		files, unmatch int
	}{
		{"Show Two 2 [anidb-200]", 1, 1},           // 02: S02E02 or S01E02; 04: only absolute
		{"Show Two [anidb-100]", 2, 0},             // season 1's ID on the whole series
		{"Show Two [anidb-100] [anidb-200]", 2, 0}, // both seasons: absolute numbers
	} {
		f := newIdentifyFixture(t)
		r := f.adopt(t, f.anime, c.folder, "[Grp] Show Two - 02 [1080p].mkv", "[Grp] Show Two - 04 [1080p].mkv")
		if r.Title == nil || r.Files != c.files || r.Unmatched != c.unmatch {
			t.Errorf("%s: %+v (reason %q) %+v", c.folder, r, r.Reason, f.unmatched(t, metadata.LibraryAnime))
		}
	}
}

// What's already recorded stays; only new files are checked.
func TestIdentifyKeepsVerifiedAssociations(t *testing.T) {
	f := newIdentifyFixture(t)
	r := f.adopt(t, f.tv, "The Office {tvdb-73244}", "Season 01/The Office - S01E01.mkv")
	if r.Title == nil {
		t.Fatal(r.Reason)
	}
	dir := r.Title.Path
	odd := filepath.Join(dir, "Season 01", "x - S01E02 {tvdb-81189}.mkv")
	touch(t, dir, "Season 01/x - S01E02 {tvdb-81189}.mkv")
	eps, _ := f.lib.Episodes(f.ctx, r.Title.ID)
	st, _ := os.Stat(odd)
	if _, err := f.lib.AddFile(f.ctx, NewFile{TitleID: r.Title.ID, Path: odd, Size: st.Size(), ModifiedAt: st.ModTime(),
		Method: ImportAdopted, Episodes: []uuid.UUID{eps[1].ID}}); err != nil {
		t.Fatal(err)
	}
	touch(t, dir, "Season 01/y - S01E02 {tvdb-81189}.mkv")
	res, err := f.svc.RescanTitle(f.ctx, r.Title.ID)
	if err != nil || res.Unmatched != 1 || res.Files != 0 {
		t.Fatalf("rescan = %+v, %v", res, err)
	}
	files, _ := f.lib.Files(f.ctx, r.Title.ID)
	if len(files) != 2 || len(files[1].EpisodeIDs) != 1 || files[1].EpisodeIDs[0] != eps[1].ID {
		t.Errorf("recorded files changed: %+v", files)
	}
	again, err := f.svc.AdoptFolder(f.ctx, dir, "")
	if err != nil || !again.Existing {
		t.Errorf("adopting again = %+v, %v", again, err)
	}
}

// A link the user removed isn't made again by a tag.
func TestIdentifyRejectedLinks(t *testing.T) {
	f := newIdentifyFixture(t)
	f.item(t, metadata.Series, tvdb("73244"), tmdb("2316"))
	if err := f.fixture.meta.Unlink(f.ctx, metadata.Series, tmdb("2316"), "wrong show"); err != nil {
		t.Fatal(err)
	}
	r := f.adopt(t, f.tv, "The Office {tvdb-73244} {tmdb-2316}", "x.txt")
	if r.Title != nil || !strings.Contains(r.Reason, "tmdb-2316 was removed from The Office (US)") || !strings.Contains(r.Reason, "wrong show") {
		t.Errorf("folder = %+v", r)
	}
	r = f.adopt(t, f.tv, "The Office {tvdb-73244}", "Season 1/The Office - S01E01 {tmdb-2316}.mkv")
	u := f.unmatched(t, metadata.LibraryTV)["The Office - S01E01 {tmdb-2316}.mkv"]
	if r.Title == nil || r.Files != 0 || !strings.Contains(u.Reason, "tmdb-2316 was removed from The Office (US) (wrong show)") {
		t.Errorf("file = %+v; unmatched %+v", r, u)
	}
	// An anime ID leads to the title it was removed from only through the lists.
	f.item(t, metadata.Series, tvdb("5000"), pid(metadata.AniDB, "100"))
	if err := f.fixture.meta.Unlink(f.ctx, metadata.Series, pid(metadata.AniDB, "100"), ""); err != nil {
		t.Fatal(err)
	}
	r = f.adopt(t, f.anime, "Show Two [anidb-100]", "x.txt")
	if r.Title != nil || !strings.Contains(r.Reason, "anidb-100 was removed from Show Two") {
		t.Errorf("anime folder = %+v", r)
	}
}

// Evidence needn't come from a path: this is what an NFO reader would pass.
func TestIdentifyOtherOrigins(t *testing.T) {
	f := newIdentifyFixture(t)
	nfo := func(id metadata.ID, k metadata.Kind) Evidence {
		return Evidence{ID: id, Kind: k, Scope: ScopeTitle, Origin: "nfo", Component: "tvshow.nfo", Tag: id.Value}
	}
	for _, c := range []struct {
		ev     []Evidence
		source metadata.ID
		reason string
	}{
		{[]Evidence{nfo(tvdb("73244"), metadata.Series)}, tvdb("73244"), ""},
		{append(PathEvidence("/tv/x {tmdb-2316}", "/tv", "/tv/x {tmdb-2316}"), nfo(tvdb("73244"), "")), tvdb("73244"), ""},
		{append(PathEvidence("/tv/x {tvdb-81189}", "/tv", "/tv/x {tvdb-81189}"), nfo(tvdb("73244"), "")), metadata.ID{}, "tvshow.nfo"},
		{[]Evidence{nfo(tmdb("603"), metadata.Movie)}, metadata.ID{}, "a movie"},
	} {
		id, err := f.svc.Identify(f.ctx, metadata.LibraryTV, FolderName{Title: "x"}, c.ev)
		if err != nil {
			t.Fatal(err)
		}
		if c.reason == "" && (id.Reason != "" || !id.Item.Has(c.source)) || c.reason != "" && !strings.Contains(id.Reason, c.reason) {
			t.Errorf("%v = %+v; want %s %q", c.ev, id, c.source, c.reason)
		}
	}
}

func TestPathEvidenceScopes(t *testing.T) {
	title := "/tv/Drama {tmdb-1}/Show {tvdb-2}"
	got := PathEvidence(title+"/Season 02 [anidb-3]/Disc 1 [malid-4]/S02E01 {imdb-tt0000005}.mkv", "/tv", title)
	var s []string
	for _, e := range got {
		s = append(s, string(e.Scope)+" "+e.ID.String())
	}
	if want := "file imdb:tt0000005|folder mal:4|season anidb:3|title tvdb:2|title tmdb:1"; strings.Join(s, "|") != want {
		t.Errorf("scopes = %s; want %s", strings.Join(s, "|"), want)
	}
}
