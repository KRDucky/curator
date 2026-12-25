package library

import (
	"fmt"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/metadata"
)

func TestPathIDs(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/tv/The Office (US) (2005) {tvdb-73244}", "tvdb:73244"},
		{"/movies/The Matrix (1999) {tmdb-603}/The Matrix (1999) {imdb-tt0133093}.mkv", "imdb:tt0133093 tmdb:603"},
		{"/movies/Heat (1995) [tmdbid-949]", "tmdb:949"},
		{"/tv/Show [tvdbid=81189] [imdbid-tt0903747]", "tvdb:81189 imdb:tt0903747"},
		{"/anime/Frieren [anidb-17617] [anilist-154587]", "anidb:17617 anilist:154587"},
		{"/tv/Show {TVDB-0073244}", "tvdb:73244"},
		// Both are kept, the nearest first: Identify settles disagreements.
		{"/tv/Show {tvdb-1}/Season 1/Show {tvdb-2} - S01E01.mkv", "tvdb:2 tvdb:1"},
		{"/tv/Show (tvdb-73244)", "tvdb:73244"},
		{"/movies/Film {imdb-133093}", "imdb:tt0133093"},
		{"/anime/Show [malid-52991] [kitsuid-46474]", "mal:52991 kitsu:46474"},
		// Not tags: tt on another provider, zero, a provider Curator doesn't read.
		{"/movies/Film {tmdb-tt0133093}", ""},
		{"/tv/Show {tvdb-0}", ""},
		{"/tv/Show {tvmaze-123}", ""},
	}
	for _, c := range cases {
		var got []string
		for _, id := range PathIDs(c.path) {
			got = append(got, string(id.Provider)+":"+id.Value)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("PathIDs(%q) = %v; want %q", c.path, got, c.want)
		}
	}
}

func TestReadFolderName(t *testing.T) {
	cases := []struct {
		name  string
		kind  metadata.Kind
		title string
		year  int
		ids   int
	}{
		// Sonarr / Curator
		{"The Office (US) (2005) {tvdb-73244}", metadata.Series, "The Office (US)", 2005, 1},
		{"The Office (US)", metadata.Series, "The Office (US)", 0, 0},
		{"Doctor Who (2005)", metadata.Series, "Doctor Who", 2005, 0},
		{"Shōgun (2024) [imdbid-tt2788316]", metadata.Series, "Shōgun", 2024, 1},
		// Radarr / Plex / Jellyfin
		{"The Matrix (1999) {tmdb-603}", metadata.Movie, "The Matrix", 1999, 1},
		{"Blade Runner 2049 (2017)", metadata.Movie, "Blade Runner 2049", 2017, 0},
		{"2001 - A Space Odyssey (1968)", metadata.Movie, "2001 - A Space Odyssey", 1968, 0},
		{"Heat [1995]", metadata.Movie, "Heat", 1995, 0},
		{"1917 (2019)", metadata.Movie, "1917", 2019, 0},
		// Medusa: plain names
		{"Its Always Sunny in Philadelphia", metadata.Series, "Its Always Sunny in Philadelphia", 0, 0},
		// Scene and fansub folders
		{"The.Expanse.S01.1080p.BluRay.x264-ROVERS", metadata.Series, "The Expanse", 0, 0},
		{"Breaking.Bad.2008.S02.720p.WEB-DL-GRP", metadata.Series, "Breaking Bad", 2008, 0},
		{"The.Matrix.1999.1080p.BluRay.x264-GRP", metadata.Movie, "The Matrix", 1999, 0},
		{"Sousou_no_Frieren", metadata.Series, "Sousou no Frieren", 0, 0},
		{"Frieren [anidb-17617]", metadata.Series, "Frieren", 0, 1},
		// A year that's part of the title isn't taken without brackets.
		{"1923", metadata.Series, "1923", 0, 0},
		{"Shrinking", metadata.Series, "Shrinking", 0, 0},
	}
	for _, c := range cases {
		got := ReadFolderName(c.name, c.kind)
		if got.Title != c.title || got.Year != c.year || len(got.IDs) != c.ids {
			t.Errorf("ReadFolderName(%q) = %q %d %v; want %q %d with %d IDs", c.name, got.Title, got.Year, got.IDs, c.title, c.year, c.ids)
		}
	}
	long := strings.Repeat("a", 5000)
	if got := ReadFolderName(long, metadata.Series); got.Title != long {
		t.Error("a long name wasn't kept as it is")
	}
}

func TestMatchKey(t *testing.T) {
	same := [][2]string{
		{"The Office (US)", "office us"},
		{"Pokémon", "POKEMON"},
		{"It's Always Sunny in Philadelphia", "Its Always Sunny in Philadelphia"},
		{"Law & Order: SVU", "law and order svu"},
		{"Marvel's Agents of S.H.I.E.L.D.", "marvels agents of s h i e l d"},
		{"Mr. Robot", "mr robot"},
		{"The", "the"},
		{"A Bug’s Life", "bugs life"},
	}
	for _, p := range same {
		if MatchKey(p[0]) != MatchKey(p[1]) {
			t.Errorf("MatchKey(%q) = %q, MatchKey(%q) = %q; want equal", p[0], MatchKey(p[0]), p[1], MatchKey(p[1]))
		}
	}
	if MatchKey("The Office") == MatchKey("The Offices") {
		t.Error("different titles match")
	}
}

func TestReadSeriesFile(t *testing.T) {
	cases := []struct {
		folder, rel string
		anime       bool
		// want is "S1 E[1 2]", "A[5]", "D2024-05-01", "skip: …" or "problem: …"
		want string
	}{
		// Sonarr / Curator
		{"The Office (US) (2005) {tvdb-73244}", "Season 01/The Office (US) - S01E01 - Pilot [WEBDL-1080p].mkv", false, "S1 E[1] q=webdl-1080p"},
		{"Show (2010)", "Season 01/Show - S01E01-E02 - Two Parter.mkv", false, "S1 E[1 2]"},
		{"Show", "Specials/Show - S00E03 - Special.mkv", false, "S0 E[3]"},
		{"Show", "Specials/03.mkv", false, "S0 E[3]"},
		{"Show", "Season 00/Show - S00E02.mkv", false, "S0 E[2]"},
		// Plex / Jellyfin with renamed short files
		{"Show", "Season 2/05.mkv", false, "S2 E[5]"},
		{"Show", "Season 1/05 - Title.mkv", false, "S1 E[5]"},
		{"Show", "Show 1x05.avi", false, "S1 E[5]"},
		// Medusa / scene, flat or in release folders
		{"Show", "Show.S01E01E02.1080p.WEB-DL-GRP.mkv", false, "S1 E[1 2] g=GRP"},
		{"Show", "Show.S02.1080p.BluRay-GRP/Show.S02E03.1080p.BluRay-GRP.mkv", false, "S2 E[3] g=GRP"},
		{"Daily", "Season 2024/Daily - 2024-05-01 - Guest.mkv", false, "D2024-05-01"},
		// Anime: fansub absolute, Sonarr anime, bare absolute numbers
		{"Frieren [anidb-17617]", "[SubsPlease] Sousou no Frieren - 05 (1080p) [ABCD1234].mkv", true, "A[5] g=SubsPlease h=ABCD1234"},
		{"One Piece", "Season 21/One Piece - S21E1071 - 1071 - Title.mkv", true, "S21 E[1071]"},
		{"One Piece", "One Piece - 1071 - Title.mkv", true, "A[1071] note"},
		{"One Piece", "One Piece - 1071 - Title.mkv", false, "S10 E[71]"},
		{"Show", "Season 01/Show - S01E05.mkv", true, "S1 E[5]"},
		// Skipped and problems
		{"Show", "Season 01/Show - S01E01.nfo", false, "skip: not a video file"},
		{"Show", "Season 01/Show - S01E01.srt", false, "skip: not a video file"},
		{"Show", "Extras/Making Of.mkv", false, "skip: an extra"},
		{"Show", "Season 01/Show - S01E01-sample.mkv", false, "skip: an extra"},
		{"Show", "Show.S01E01.1080p-GRP/Sample/sample-show.s01e01.mkv", false, "skip: an extra"},
		{"Show", "Season 01/show.s01e01.sample.mkv", false, "skip: a sample"},
		{"Show", "Behind The Scenes/Interview.mkv", false, "skip: an extra"},
		{"Show", "random video.mkv", false, "problem: the file name has no episode numbers"},
		{"Show", "Show.S01-S03.1080p.BluRay-GRP.mkv", false, "problem: the file name covers several seasons"},
		{"Show", "Show.S01.1080p.BluRay-GRP.mkv", false, "problem: the file name names a whole season"},
	}
	for _, c := range cases {
		f := ReadSeriesFile(c.folder, c.rel, c.anime)
		got := describe(f)
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("ReadSeriesFile(%q, anime %v) = %q; want %q…", c.rel, c.anime, got, c.want)
		}
	}
}

func describe(f SeriesFile) string {
	switch {
	case f.Skip != "":
		return "skip: " + f.Skip
	case f.Problem != "":
		return "problem: " + f.Problem
	}
	p := f.Parsed
	var parts []string
	if p.Season != nil {
		parts = append(parts, fmt.Sprintf("S%d E%v", *p.Season, p.Episodes))
	}
	if len(p.Absolute) > 0 {
		parts = append(parts, fmt.Sprintf("A%v", p.Absolute))
	}
	if p.AirDate != "" {
		parts = append(parts, "D"+p.AirDate)
	}
	if p.Note != "" {
		parts = append(parts, "note")
	}
	if p.Quality != "" && strings.Contains(f.Rel, "WEBDL") {
		parts = append(parts, "q="+p.Quality)
	}
	if p.Group != "" {
		parts = append(parts, "g="+p.Group)
	}
	if p.Hash != "" {
		parts = append(parts, "h="+p.Hash)
	}
	return strings.Join(parts, " ")
}

func TestReadMovieFile(t *testing.T) {
	f := ReadMovieFile("The Matrix (1999) {tmdb-603}", "The Matrix (1999) [Bluray-1080p].mkv", false)
	if f.Skip != "" || f.Parsed.Title != "The Matrix" || f.Parsed.Year != 1999 || f.Parsed.Quality != "bluray-1080p" || f.Parsed.Version != 1 {
		t.Errorf("movie file = %+v", f)
	}
	f = ReadMovieFile("Heat (1995)", "Heat (1995) {edition-Directors Cut} [Remux-1080p].mkv", false)
	if f.Skip != "" {
		t.Errorf("edition file skipped: %+v", f)
	}
	for _, rel := range []string{"Trailers/Heat.mkv", "Heat-trailer.mkv", "Heat.nfo", "Featurettes/Heist.mkv"} {
		if f := ReadMovieFile("Heat (1995)", rel, false); f.Skip == "" {
			t.Errorf("%s not skipped", rel)
		}
	}
	// Renamed or obfuscated movie files are still the movie.
	if f := ReadMovieFile("Heat (1995)", "movie.mkv", false); f.Skip != "" {
		t.Errorf("movie.mkv skipped: %q", f.Skip)
	}
}

func TestIsVideo(t *testing.T) {
	for _, n := range []string{"a.mkv", "A.MP4", "x.m2ts", "y.iso", "z.webm"} {
		if !IsVideo(n) {
			t.Errorf("IsVideo(%q) = false", n)
		}
	}
	for _, n := range []string{"a.srt", "a.nfo", "a.jpg", "a", "a.mkv.part", "a.!qB"} {
		if IsVideo(n) {
			t.Errorf("IsVideo(%q) = true", n)
		}
	}
}
