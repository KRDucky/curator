package naming

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/probe"
)

// The cases come from Sonarr's and Radarr's own tests (see NOTICE). Where
// Curator differs on purpose, the comment says what they return.

func southPark() File {
	return File{
		Title:    Title{Name: "South Park"},
		Episodes: []Episode{{Season: 15, Number: 6, Absolute: 100, Name: "City Sushi"}},
		Quality:  "HDTV-720p", Version: 1, Group: "SonarrTest",
	}
}

func movie(name string) File {
	return File{Title: Title{Name: name, Movie: true}, Quality: "HDTV-720p", Version: 1, Group: "RadarrTest"}
}

// check doesn't need the format to say which episode or film it is.
func check(t *testing.T, format string, f File, o Options, want string) {
	t.Helper()
	got, err := fileName(format, f, o, false)
	if err != nil || got != want {
		t.Errorf("%s:\n got %q %v\nwant %q", format, got, err, want)
	}
}

func TestSonarrTokens(t *testing.T) {
	for format, want := range map[string]string{
		"{Series Title}": "South Park", "{Series_Title}": "South_Park", "{Series.Title}": "South.Park", "{Series-Title}": "South-Park",
		"{SERIES TITLE}": "SOUTH PARK", "{sErIES-tItLE}": "South-Park", "{series title}": "south park",
		"{Episode Title}": "City Sushi", "{ePisOde-TitLe}": "City-Sushi",
		"{season}x{episode}": "15x6", "{season:000}x{episode:00}": "015x06",
		"{Quality Title}": "HDTV-720p", "{Quality Title} {Quality Proper}": "HDTV-720p",
		"{Series Title} - S{season:00}E{episode:00} - {Episode Title} [{Quality Title}]":  "South Park - S15E06 - City Sushi [HDTV-720p]",
		"{Series.Title}.S{season:00}.E{episode:00}.{Episode.Title}":                       "South.Park.S15.E06.City.Sushi",
		"{Series Title} - S{season:00} E{episode:00} - {Episode Title}":                   "South Park - S15 E06 - City Sushi",
		"{Series.Title}.S{season:00}E{episode:00}{_Episode.Title_}{Quality.Title}":        "South.Park.S15E06_City.Sushi_HDTV-720p",
		"{Series Title} - S{season:00}E{episode:00} [{Quality Title}] {[Quality Proper]}": "South Park - S15E06 [HDTV-720p]",
		"{Series Title} - S{season:00}E{episode:00} [{Quality Full}]":                     "South Park - S15E06 [HDTV-720p]",
		"{Series.Title}.S{season:00}E{episode:00}.{absolute:00}.{Episode.Title}":          "South.Park.S15E06.City.Sushi",
		"[{Release Group}]{Series.CleanTitle}":                                            "[SonarrTest]South.Park",
		"Some Escaped {{ String S{season}E{episode}":                                      "Some Escaped { String S15E6",
		"Some Escaped {{Series Title}} String":                                            "Some Escaped {Series Title} String",
		"Some Escaped {{{Series Title}}} String":                                          "Some Escaped {South Park} String",
		"{Series Title} Season {season:0000} Episode {episode:0000}":                      "South Park Season 0015 Episode 0006",
	} {
		check(t, format, southPark(), Options{}, want)
	}
	for _, sep := range []string{" ", "-", ".", "_"} {
		f := strings.ReplaceAll("{Quality~Title}~{Quality~Proper}~{Episode~Title}", "~", sep)
		check(t, f, southPark(), Options{}, "HDTV-720p"+sep+"City"+sep+"Sushi")
	}
	f := southPark()
	f.Version = 2
	check(t, "{Quality Full} {[Quality Proper]}", f, Options{}, "HDTV-720p Proper [Proper]")
	f.Title.Anime = true
	check(t, "{Quality Proper}", f, Options{}, "v2")
	f = southPark()
	f.Real = 1
	check(t, "[{Quality Full}]", f, Options{}, "[HDTV-720p REAL]")
	f = southPark()
	f.Title.Name = "My {Quality Full} Title"
	check(t, "Some Unescaped {Series Title} String", f, Options{}, "Some Unescaped My {Quality Full} Title String")
	f = southPark()
	f.Episodes[0].Name = ""
	check(t, "{Series.Title}.S{season:00}E{episode:00}{_Episode.Title_}", f, Options{}, "South.Park.S15E06")
}

func TestAnimeTokens(t *testing.T) {
	for format, want := range map[string]string{
		"{Series.Title}.S{season:00}E{episode:00}.{absolute:00}.{Episode.Title}": "South.Park.S15E06.100.City.Sushi",
		"{Series.Title}.{absolute:00}.{Episode.Title}":                           "South.Park.100.City.Sushi",
		"{Series.Title}.{season}x{episode:00}.{absolute:0000}":                   "South.Park.15x06.0100",
	} {
		f := southPark()
		f.Title.Anime = true
		check(t, format, f, Options{}, want)
	}
	// Without the number, the file still has to say which episode it is.
	f := southPark()
	f.Title.Anime, f.Episodes[0].Absolute = true, 0
	check(t, "{Series Title} - {absolute:000} - {Episode Title}", f, Options{}, "South Park - S15E06 - City Sushi")
	check(t, "{Series Title} - S{season:00}E{episode:00} - {absolute:000} - {Episode Title}", f, Options{}, "South Park - S15E06 - City Sushi")
}

func TestCleanTitles(t *testing.T) {
	for title, want := range map[string]string{
		"Florence + the Machine": "Florence + the Machine", "Beyoncé X10": "Beyonce X10",
		"Girlfriends' Guide to Divorce": "Girlfriends Guide to Divorce", "Rule #23: Never Lie to the Kids": "Rule #23 Never Lie to the Kids",
		"Anne Hathaway/Florence + The Machine": "Anne Hathaway Florence + The Machine", "Karma's a B*tch!": "Karmas a B-tch!",
		"Ke$ha: My Crazy Beautiful Life": "Ke$ha My Crazy Beautiful Life", "$#*! My Dad Says": "$#-! My Dad Says",
		"Free! - Iwatobi Swim Club": "Free! Iwatobi Swim Club", "Tamara Ecclestone: Billion $$ Girl": "Tamara Ecclestone Billion $$ Girl",
		"Marvel's Agents of S.H.I.E.L.D.": "Marvels Agents of S.H.I.E.L.D", "Castle (2009)": "Castle 2009", "Law & Order (UK)": "Law and Order UK",
		"Is this okay?": "Is this okay", "[a] title": "a title", `backslash \ backlash`: "backslash backlash", "I'm the Boss": "Im the Boss",
		"The Title's": "The Title's", "I'm after I'm": "Im after I'm", "I've Been Caught": "Ive Been Caught", "That'll Be The Day": "Thatll Be The Day",
		"I'd Rather Be Alone": "Id Rather Be Alone", "I Can't Die": "I Cant Die", "Won`t Get Fooled Again": "Wont Get Fooled Again",
		"Don’t Blink": "Dont Blink", "The ` Legend of Kings": "The Legend of Kings", "Joker: Folie à deux": "Joker Folie a deux",
	} {
		f := southPark()
		f.Title.Name = title
		check(t, "{Series CleanTitle}", f, Options{}, want)
		m := movie(title)
		check(t, "{Movie CleanTitle}", m, Options{}, want)
	}
}

func TestTitleForms(t *testing.T) {
	for _, c := range []struct {
		token, title string
		year         int
		want         string
	}{
		{"TitleThe", "The Mist", 0, "Mist, The"}, {"TitleThe", "An Adventure in Space and Time", 0, "Adventure in Space and Time, An"},
		{"TitleThe", "The Flash (2010)", 0, "Flash, The (2010)"}, {"TitleThe", "The Fixer (ZH) (2015)", 0, "Fixer, The (ZH) (2015)"},
		{"TitleThe", "The Climax: I (Almost) Got Away With It (2016)", 0, "Climax - I (Almost) Got Away With It, The (2016)"},
		{"TitleThe", "Theodore", 0, "Theodore"}, {"TitleThe", "A", 0, "A"}, {"TitleThe", "3%", 0, "3%"},
		{"CleanTitleThe", "A League Of Their Own (AU)", 0, "League Of Their Own, A AU"}, {"CleanTitleThe", "The Rat Pack (A&E)", 0, "Rat Pack, The AandE"},
		{"CleanTitleThe", "The Climax: I (Almost) Got Away With It (2016)", 0, "Climax I Almost Got Away With It, The 2016"},
		{"CleanTitleTheYear", "The Mist", 2018, "Mist, The 2018"}, {"CleanTitleTheYear", "The Rat Pack (A&E)", 1999, "Rat Pack, The AandE 1999"},
		{"CleanTitleTheYear", "The Climax: I (Almost) Got Away With It (2016)", 2016, "Climax I Almost Got Away With It, The 2016"},
		{"CleanTitleTheYear", "The Climax: I (Almost) Got Away With It", 0, "Climax I Almost Got Away With It, The"},
		{"TitleTheYear", "The Alienist", 0, "Alienist, The"}, {"TitleTheYear", "The Alienist", 2018, "Alienist, The (2018)"},
		{"TitleYear", "House", 2004, "House (2004)"}, {"TitleYear", "House (2004)", 2005, "House (2004)"}, {"CleanTitleYear", "House", 2004, "House 2004"},
		{"TitleWithoutYear", "House (2004)", 2004, "House"}, {"CleanTitleWithoutYear", "The House (2004)", 2004, "The House"},
		{"TitleTheWithoutYear", "The House (2004)", 2004, "House, The"}, {"CleanTitleTheWithoutYear", "The House: X (2004)", 2004, "House X, The"},
		{"TitleFirstCharacter", "The Mist", 0, "M"}, {"TitleFirstCharacter", "30 Rock", 0, "3"}, {"TitleFirstCharacter", "The '80s Greatest", 0, "8"},
		{"TitleFirstCharacter", "좀비버스", 0, "좀"}, {"TitleFirstCharacter", "¡Mucha Lucha!", 0, "M"}, {"TitleFirstCharacter", "Ütopya", 0, "U"},
		{"TitleFirstCharacter", "Æon Flux", 0, "A"}, {"TitleFirstCharacter", ".hack", 0, "H"}, {"TitleFirstCharacter", "!", 0, "_"},
		{"Year", "House", 2004, "2004"}, {"Year", "House", 0, ""},
	} {
		f := southPark()
		f.Title.Name, f.Title.Year = c.title, c.year
		if c.want == "" {
			check(t, "x{Series "+c.token+"}", f, Options{}, "x")
			continue
		}
		check(t, "x {Series "+c.token+"} x", f, Options{}, "x "+c.want+" x")
	}
}

func TestIllegalCharacters(t *testing.T) {
	for title, want := range map[string]string{
		"CSI: Crime Scene Investigation": "CSI - Crime Scene Investigation", "Code:Breaker": "Code-Breaker", `Back Slash\`: "Back Slash+",
		"Forward Slash/": "Forward Slash+", "Greater Than>": "Greater Than", "Less Than<": "Less Than", "Question Mark?": "Question Mark!",
		"Aster*sk": "Aster-sk", "Pipe|": "Pipe", `Quotes"`: "Quotes",
		"a/../../etc/passwd": "a+.+.+etc+passwd", "tab\there\x00\x1b[31m": "tabhere[31m", "bad\xffbyte": "badbyte",
	} {
		f := southPark()
		f.Title.Name = title
		check(t, "{Series Title}", f, Options{}, want)
	}
	for _, c := range []struct {
		title string
		o     Options
		want  string
	}{
		{"CSI: Vegas", Options{Colon: ColonDash}, "CSI- Vegas"}, {"CSI: Vegas", Options{Colon: ColonDelete}, "CSI Vegas"},
		{"CSI: Vegas", Options{Colon: ColonSpaceDash}, "CSI - Vegas"}, {"CSI: Vegas", Options{Colon: ColonSpaceDashSpace}, "CSI - Vegas"},
		{"Series:Title", Options{Colon: ColonDelete}, "SeriesTitle"}, {"Series:Title", Options{Colon: ColonSpaceDash}, "Series -Title"},
		{"Series: Title", Options{Colon: ColonCustom, CustomColon: "\ua789"}, "Series\ua789 Title"},
		{"What? Why* a/b: c", Options{Remove: true}, "What Why ab c"},
	} {
		f := southPark()
		f.Title.Name = c.title
		check(t, "{Series Title}", f, c.o, c.want)
	}
	// Windows can't have these names, whatever follows the dot.
	f := southPark()
	f.Title.Name = "Con Game"
	check(t, "{Series.Title} - S{Season:00}E{Episode:00}", f, Options{}, "Con_Game - S15E06")
	if got, err := FolderName("{Series.Title}", f.Title, Options{}); got != "Con_Game" || err != nil {
		t.Error(got, err)
	}
}

func TestMultipleEpisodes(t *testing.T) {
	const std, abs = "{Series Title} - S{season:00}E{episode:00} - {Episode Title}", "{Series Title} - {absolute:000} - {Episode Title}"
	f := southPark()
	f.Episodes = []Episode{{15, 8, 102, "City Sushi", ""}, {15, 6, 100, "City Sushi", ""}, {15, 7, 101, "City Sushi", ""}} // in any order
	for _, c := range []struct {
		style         Multi
		format, anime string
	}{
		{MultiPrefixedRange, "S15E06-E08", "100-102"}, {MultiExtend, "S15E06-07-08", "100-101-102"}, {MultiDuplicate, "S15E06 - S15E07 - S15E08", "100 - 101 - 102"},
		{MultiRepeat, "S15E06E07E08", "100-101-102"}, {MultiScene, "S15E06-E07-E08", "100-101-102"}, {MultiRange, "S15E06-08", "100-102"},
	} {
		f.Title.Anime = false
		check(t, std, f, Options{Multi: c.style}, "South Park - "+c.format+" - City Sushi")
		f.Title.Anime = true
		check(t, abs, f, Options{Multi: c.style}, "South Park - "+c.anime+" - City Sushi")
	}
	f.Title.Anime = false
	check(t, "{Series Title} (S{season:00}E{episode:00}) {Episode Title}", f, Options{Multi: MultiRange}, "South Park (S15E06-08) City Sushi")
	check(t, "{Series Title} - {season:0}x{episode:00} - {Episode Title}", f, Options{}, "South Park - 15x06-x08 - City Sushi")
	f.Title.Anime = true
	check(t, "{Series Title} - {season}x{episode:00} - [{absolute:000}] - {Episode Title}", f, Options{Multi: MultiDuplicate},
		"South Park - 15x06 - 15x07 - 15x08 - [100-101-102] - City Sushi")
}

func TestEpisodeTitles(t *testing.T) {
	two := func(a, b string) File {
		f := southPark()
		f.Episodes = []Episode{{15, 6, 100, a, ""}, {15, 7, 101, b, ""}}
		return f
	}
	for _, c := range [][3]string{
		{"Hey, Baby, What's Wrong (1)", "Hey, Baby, What's Wrong (2)", "Hey, Baby, What's Wrong"}, {"X Part 1", "X Part 2", "X"}, {"X Part01", "X Part02", "X"},
		{"X pt 1", "X pt 2", "X"}, {"X pt. 1", "X pt. 2", "X"}, {"X", "X: Part 2", "X"}, {"Hello", "World", "Hello + World"}, {"Part 1", "Part 2", "Part 1 + Part 2"},
	} {
		check(t, "{Episode Title}", two(c[0], c[1]), Options{}, c[2])
	}
	check(t, "{Episode CleanTitle}", two("Surrender Benson", "Imprisoned Lives"), Options{}, "Surrender Benson and Imprisoned Lives")
	for name, want := range map[string]string{"City Sushi (1)": "City Sushi (1)", "Part 1.": "Part 1", "Part 1?": "Part 1"} {
		f := southPark()
		f.Episodes[0].Name = name
		check(t, "{Episode Title}", f, Options{}, want)
	}
	f := southPark()
	f.Title.Name = "Chicago P.D.."
	check(t, "{Series.Title}.S{season:00}E{episode:00}.{Episode.Title}", f, Options{}, "Chicago.P.D.S15E06.City.Sushi")
	f = southPark()
	f.Episodes[0].Aired = "2012-12-13"
	check(t, "{Series Title} - {air-date} - {Episode Title}", f, Options{}, "South Park - 2012-12-13 - City Sushi")
	f.Episodes[0].Aired = ""
	// Sonarr writes "Unknown", which doesn't say which episode it is.
	check(t, "{Series Title} - {Air-Date} - {Episode Title}", f, Options{}, "South Park - S15E06 - City Sushi")
}

func TestTruncation(t *testing.T) {
	const std = "{Series Title} - S{season:00}E{episode:00} - {Episode Title} {Quality Full}"
	const lorem = "Lorem ipsum dolor sit amet, consectetur adipiscing elit Maecenas et magna sem Morbi vitae volutpat quam, id porta arcu Orci varius natoque penatibus et magnis dis parturient montes"
	one := func(title, name string) File {
		f := southPark()
		f.Title.Name, f.Episodes = title, []Episode{{1, 1, 0, name, ""}}
		return f
	}
	check(t, std, one(lorem+" nascetur ridiculus musu Cras vestibulum", "Episode Title 1"), Options{}, lorem+" nascetur ridiculus musu Cras vestibulum - S01E01 - Episode Ti... HDTV-720p")
	check(t, std, one("Lor\u00e9"+lorem[4:]+" nascetur ridiculus musu Cras vestibulum", "Episode Title 1"), Options{}, "Lor\u00e9"+lorem[4:]+" nascetur ridiculus musu Cras vestibulum - S01E01 - Episode T... HDTV-720p")
	check(t, std, one(lorem+" nascetur ridiculus musu Cras vestibulum", "Episod\u00e9 Title"), Options{}, lorem+" nascetur ridiculus musu Cras vestibulum - S01E01 - Episod\u00e9 T... HDTV-720p")
	long := one("The Fantastic Life of Mr. Sisko", "This title has to be 197 characters in length, combined with the series title, quality and episode number it becomes 254ish and the extension puts it above the 255 limit and triggers the truncation")
	long.Quality, long.Ext = "Bluray-1080p", ".mkv"
	check(t, std, long, Options{}, "The Fantastic Life of Mr. Sisko - S01E01 - This title has to be 197 characters in length, combined with the series title, quality and episode number it becomes 254ish and the extension puts it above the 255 limit and triggers the trunc... Bluray-1080p.mkv")

	f := southPark()
	f.Title.Name = "The Fantastic Life of Mr. Sisko"
	check(t, "{Series Title:16}", f, Options{}, "The Fantastic...")
	check(t, "{Series TitleThe:17}", f, Options{}, "Fantastic Life...")
	check(t, "x {Series CleanTitle:-13}", f, Options{}, "x ...Mr. Sisko")
	// A dot in front hides a file from Linux and from media servers.
	check(t, "{Series CleanTitle:-13}", f, Options{}, "Mr. Sisko")
	check(t, "{.Series.Title}", f, Options{}, "The.Fantastic.Life.of.Mr.Sisko")
	check(t, ".{Series Title}", f, Options{}, "The Fantastic Life of Mr. Sisko")
	f.Group = "IWishIWasASixFourImpala"
	check(t, "{Quality Full}-{ReleaseGroup:12}", f, Options{}, "HDTV-720p-IWishIWas...")
	check(t, "{Quality Full}-{ReleaseGroup:-17}", f, Options{}, "HDTV-720p-...ASixFourImpala")
	f.Episodes[0].Name = "A Really Long Episode Title"
	check(t, "{Episode Title:12}", f, Options{}, "A Really...")
	check(t, "x {Episode Title:2}", f, Options{}, "x ...")

	// Every name fits, whatever the format and script.
	for _, format := range []string{std, "S{season}E{episode} {Episode Title} {Episode CleanTitle}", "{Series Title} - S{season:00}E{episode:00}", "{season}x{episode} {Custom Formats} {Release Group}"} {
		f := one(strings.Repeat("좀비버스 ", 40), strings.Repeat("é日", 150))
		f.Ext, f.Group, f.Formats = ".mkv", strings.Repeat("g", 300), []string{"X"}
		name, err := FileName(format, f, Options{})
		if err != nil {
			t.Error(format, err)
		}
		if len(name) > 255 || strings.ToValidUTF8(name, "") != name || !strings.HasSuffix(name, ".mkv") {
			t.Errorf("%s: %d bytes: %q", format, len(name), name)
		}
		if strings.Contains(format, "season") && !strings.Contains(name, "S01E01") && !strings.Contains(name, "S1E1") && !strings.Contains(name, "1x1") {
			t.Errorf("%s: lost the episode: %q", format, name)
		}
	}
}

func TestOriginalNames(t *testing.T) {
	f := southPark()
	f.Release, f.Current = "30.Rock.S01E01.xvid-LOL", "30 Rock - S01E01 - Test"
	check(t, "{Series Title} - {Original Title}", f, Options{}, "South Park - 30.Rock.S01E01.xvid-LOL")
	check(t, "{Original Filename}", f, Options{}, "30 Rock - S01E01 - Test")
	f.Release = ""
	check(t, "{Original Title}", f, Options{}, "30 Rock - S01E01 - Test")
	// Else the name would grow with every rename.
	check(t, "{Series Title} - S{season:00}E{episode:00} {[Original Title]}", f, Options{}, "South Park - S15E06")
	if got, err := FileName("{Original Title} {Quality Title}", f, Options{}); err == nil {
		t.Errorf("nothing says which episode %q is", got)
	}
	m := movie("Arrival")
	m.Current = "old"
	check(t, "{Original Title}", m, Options{}, "old")
	check(t, "{Movie Title} {Original Title}", m, Options{}, "Arrival")
}

func TestReleaseGroupAndFallback(t *testing.T) {
	f := southPark()
	f.Group = ""
	// Sonarr writes its own name here.
	check(t, "{Episode Title} {Release Group}", f, Options{}, "City Sushi")
	check(t, "{Episode Title}{-Release Group}", f, Options{}, "City Sushi")
	check(t, "{Episode Title}{-Release Group|NOGRP}", f, Options{}, "City Sushi-NOGRP")
	check(t, "{Episode Title}{ [Release Group:12|no group]}", f, Options{}, "City Sushi [no group]")
	f.Group = "2HD"
	check(t, "{Episode Title}{-Release Group|NOGRP}", f, Options{}, "City Sushi-2HD")
}

// A pair of brackets with nothing in it goes. Sonarr and Radarr leave "[]".
func TestEmptySegmentsDisappear(t *testing.T) {
	f := southPark()
	f.Quality = ""
	check(t, "{Episode Title} [{Quality Title}] ({MediaInfo VideoCodec})", f, Options{}, "City Sushi")
	check(t, "{Series Title} ({Series Year}) - {Episode Title}", f, Options{}, "South Park - City Sushi")
	check(t, "{Series Title} [{Quality Title}, {Release Group}]", f, Options{}, "South Park [, SonarrTest]")
	for _, format := range []string{"{Movie Title} ({Release Year})", "{Movie Title} {imdb-{ImdbId}}", "{Movie Title} {tmdb-{TmdbId}}", "{Movie Title} [tmdbid-{TmdbId}]",
		"{Movie Title} {{imdb-{ImdbId}}}", "{Movie Title} {edition-{Edition Tags}}", "{Movie Title} {{Edition Tags}}", "{Movie Title} {{edition-{Edition Tags}}}"} {
		if got, err := FolderName(format, Title{Name: "Arrival", Movie: true}, Options{}); got != "Arrival" || err != nil {
			t.Errorf("%s: %q %v", format, got, err)
		}
	}
	for _, format := range []string{"{Series Title} {tvdb-{TvdbId}}", "{Series Title} [tvdbid-{TvdbId}]", "{Series Title} {[AnidbId]}"} {
		if got, err := FolderName(format, Title{Name: "Lost"}, Options{}); got != "Lost" || err != nil {
			t.Errorf("%s: %q %v", format, got, err)
		}
	}
}

func TestFolders(t *testing.T) {
	ids := map[metadata.Provider]string{metadata.TVDB: "73141", metadata.TMDB: "329865", metadata.IMDb: "tt2543164", metadata.AniDB: "69", metadata.AniList: "21"}
	show := Title{Name: "The Big Short", Year: 2015, IDs: ids}
	film := show
	film.Movie, film.Collection = true, "The Y-Women Collection"
	for _, c := range []struct {
		title        Title
		format, want string
	}{
		{show, "{Series CleanTitleWithoutYear} {(Series Year)} {tvdb-{TvdbId}}", "The Big Short (2015) {tvdb-73141}"},
		{show, "{Series CleanTitleWithoutYear} {(Series Year)} [imdb-{ImdbId}]", "The Big Short (2015) [imdb-tt2543164]"},
		{show, "{Series CleanTitleWithoutYear} {(Series Year)} [tvdbid-{TvdbId}]", "The Big Short (2015) [tvdbid-73141]"},
		{show, "{Series Title} [anidb-{AnidbId}] [anilist-{AnilistId}]", "The Big Short [anidb-69] [anilist-21]"},
		{film, "{Movie TitleThe} ({Release Year})", "Big Short, The (2015)"},
		{film, "{Movie CleanTitle} ({Release Year}) {imdb-{ImdbId}}", "The Big Short (2015) {imdb-tt2543164}"},
		{film, "{Movie CleanTitle} ({Release Year}) {tmdb-{TmdbId}}", "The Big Short (2015) {tmdb-329865}"},
		{film, "{Movie Title} {{tmdb-{TmdbId}}}", "The Big Short {{tmdb-329865}}"},
		{film, "{Movie Title} - {Movie CollectionThe}", "The Big Short - Y-Women Collection, The"},
		{film, "{Movie Title:16}", "The Big Short"},
	} {
		if got, err := FolderName(c.format, c.title, Options{}); got != c.want || err != nil {
			t.Errorf("%s: %q %v, want %q", c.format, got, err, c.want)
		}
	}
	for _, c := range []struct {
		format string
		season int
		want   string
	}{{"Season {season:00}", 1, "Season 01"}, {"Season {season}", 12, "Season 12"}, {"{Series Title} - S{season:00}", 3, "The Big Short - S03"}, {"Specials", 0, "Specials"}, {"Season {season:00}", 0, "Season 00"}} {
		if got, err := SeasonFolderName(c.format, show, c.season, Options{}); got != c.want || err != nil {
			t.Errorf("%s: %q %v", c.format, got, err)
		}
	}
}

func TestEditions(t *testing.T) {
	for _, c := range [][3]string{
		{"Uncut", "[{Edition Tags}]", "[Uncut]"}, {"Uncut", "{{Edition Tags}}", "{Uncut}"}, {"Uncut", "{edition-{Edition Tags}}", "{edition-Uncut}"}, {"Uncut", "{{edition-{Edition Tags}}}", "{{edition-Uncut}}"},
		{"1st anniversary edition", "[{Edition Tags}]", "[1st Anniversary Edition]"}, {"10TH anniversary edition", "[{edition tags}]", "[10th anniversary edition]"}, {"35MM EDITION", "[{Edition Tags}]", "[35mm Edition]"},
		{"35mm edition", "[{EDITION TAGS}]", "[35MM EDITION]"}, {"Imax", "[{Edition Tags}]", "[IMAX]"}, {"IMAX-edition", "[{Edition Tags}]", "[IMAX-Edition]"}, {"IMAX_edition", "[{Edition Tags}]", "[IMAX_Edition]"},
		{"imax ed.", "[{Edition Tags}]", "[IMAX Ed.]"}, {"3d", "[{Edition Tags}]", "[3D]"}, {"dv", "[{Edition Tags}]", "[DV]"}, {"director's cut", "[{Edition Tags}]", "[Director's Cut]"},
	} {
		f := movie("Movie Title")
		f.Edition = c[0]
		check(t, "{Movie Title} "+c[1], f, Options{}, "Movie Title "+c[2])
	}
}

func TestCustomFormats(t *testing.T) {
	f := southPark()
	f.Formats = []string{"INTERNAL", "AMZN", "NAME WITH SPACES"}
	for format, want := range map[string]string{
		"{Custom Formats}": "INTERNAL AMZN NAME WITH SPACES", "{Custom Formats:-INTERNAL}": "AMZN NAME WITH SPACES", "{Custom Formats:-NAME WITH SPACES}": "INTERNAL AMZN",
		"{Custom Formats:-INTERNAL,NAME WITH SPACES}": "AMZN", "{Custom Formats:INTERNAL,NAME WITH SPACES}": "INTERNAL NAME WITH SPACES",
		"{Custom Format:NAME WITH SPACES}": "NAME WITH SPACES", "{Custom Format:AMZN} - {Custom Format:INTERNAL}": "AMZN - INTERNAL", "x {Custom Format:NOPE}": "x",
	} {
		check(t, format, f, Options{}, want)
	}
}

func TestMediaInfo(t *testing.T) {
	f := southPark()
	f.Media = &probe.Info{
		Video:     &probe.Video{Codec: "h264", BitDepth: 10, HDR: probe.DVwithHDR10Plus},
		Audio:     []probe.Audio{{Codec: "dts", Channels: "5.1", Language: "eng"}, {Codec: "aac", Language: "spa"}, {Codec: "aac", Language: "spa"}},
		Subtitles: []probe.Subtitle{{Language: "eng"}, {Language: "spa"}, {Language: "ita"}, {Language: ""}, {Language: "und"}},
	}
	for format, want := range map[string]string{
		"{Series.Title}.{MEDIAINFO.FULL}": "South.Park.H264.DTS[EN+ES].[EN+ES+IT]", "{MediaInfo Simple}": "h264 DTS",
		"{[MediaInfo VideoDynamicRangeType]}{[MediaInfo VideoDynamicRange]}": "[DV HDR10Plus][HDR]", "{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}": "[DTS 5.1]",
		"[{Mediainfo VideoCodec }{MediaInfo VideoBitDepth}bit]": "[h264 10bit]", "{MediaInfo SubtitleLanguages:EN+IT}": "[EN+IT]", "{MediaInfo SubtitleLanguages:-EN}": "[ES+IT]",
		"{MediaInfo SubtitleLanguages:EN+DE+}": "[EN+-]", "[{HDR Type}] [{Video Codec}] [{Audio Codec} {Audio Channels}] {Audio Languages}": "[DV HDR10Plus] [h264] [DTS 5.1] [EN+ES]",
	} {
		check(t, format, f, Options{}, want)
	}
	for lang, code := range map[string]string{"nob": "NB", "swe": "SV", "zho": "ZH", "chi": "ZH", "fre": "FR", "rum": "RO", "per": "FA", "ger": "DE", "gsw": "DE", "cze": "CS", "ice": "IS", "dut": "NL", "nor": "NO", "geo": "KA", "gle": "GA", "jpn": "JA", "en": "EN", "fil": "FIL"} {
		f.Media = &probe.Info{Subtitles: []probe.Subtitle{{Language: lang}}}
		check(t, "{MediaInfo SubtitleLanguages}", f, Options{}, "["+code+"]")
	}
	f.Media = &probe.Info{Audio: []probe.Audio{{Codec: "aac", Language: "eng"}}}
	check(t, "x{MediaInfo AudioLanguages}", f, Options{}, "x") // English alone says nothing
	check(t, "x{MediaInfo AudioLanguagesAll}", f, Options{}, "x[EN]")

	for _, c := range [][3]string{
		{"truehd", "Dolby TrueHD + Dolby Atmos", "TrueHD Atmos"}, {"truehd", "", "TrueHD"}, {"eac3", "Dolby Digital Plus + Dolby Atmos", "EAC3 Atmos"}, {"eac3", "", "EAC3"}, {"ac3", "", "AC3"},
		{"dts", "DTS-HD MA + DTS:X", "DTS-X"}, {"dts", "DTS-HD MA", "DTS-HD MA"}, {"dts", "DTS-HD HRA", "DTS-HD HRA"}, {"dts", "DTS-ES", "DTS-ES"}, {"flac", "", "FLAC"}, {"opus", "", "Opus"},
		{"aac", "HE-AAC", "HE-AAC"}, {"aac", "LC", "AAC"}, {"mp3", "", "MP3"}, {"pcm_s16le", "", "PCM"}, {"vorbis", "", "Vorbis"}, {"wmapro", "", "WMA"}, {"new", "", "new"},
	} {
		f.Media = &probe.Info{Audio: []probe.Audio{{Codec: c[0], Profile: c[1]}}}
		check(t, "{MediaInfo AudioCodec}", f, Options{}, c[2])
	}
	for _, c := range [][3]string{
		{"h264", "Show.x264-G", "x264"}, {"h264", "Show.AVC-G", "AVC"}, {"hevc", "Show.HEVC.x265", "HEVC"}, {"hevc", "Show", "h265"}, {"av1", "Show", "AV1"}, {"vp9", "", "VP9"},
		{"mpeg2video", "", "MPEG2"}, {"vc1", "", "VC1"}, {"vvc", "", "h266"}, {"wmv3", "", "WMV"},
	} {
		f.Media, f.Release = &probe.Info{Video: &probe.Video{Codec: c[0]}}, c[1]
		check(t, "{MediaInfo VideoCodec}", f, Options{}, c[2])
	}
}

func TestGuidePresets(t *testing.T) {
	f := File{
		Title:    Title{Name: "Frieren: Beyond Journey's End (2023)", Year: 2023, Anime: true},
		Episodes: []Episode{{1, 3, 3, "Killing Magic", "2023-09-29"}},
		Quality:  "Bluray-1080p", Version: 2, Group: "Group", Formats: []string{"Dual Audio"},
		Media: &probe.Info{Video: &probe.Video{Codec: "av1", BitDepth: 10}, Audio: []probe.Audio{{Codec: "opus", Channels: "2.0", Language: "jpn"}, {Codec: "opus", Language: "eng"}}},
		Ext:   ".mkv",
	}
	check(t, "{Series CleanTitleWithoutYear} {(Series Year)} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle:90} {[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{MediaInfo AudioLanguages}{[MediaInfo VideoDynamicRangeType]}[{Mediainfo VideoCodec }{MediaInfo VideoBitDepth}bit]{-Release Group}",
		f, Options{}, "Frieren Beyond Journeys End (2023) - S01E03 - 003 - Killing Magic [Dual Audio][Bluray-1080p v2][Opus 2.0][JA+EN][AV1 10bit]-Group.mkv")
	m := movie("Dune: Part Two")
	m.Title.Year, m.Title.IDs, m.Edition, m.Media, m.Ext = 2024, map[metadata.Provider]string{metadata.TMDB: "693134"}, "imax", f.Media, ".mkv"
	check(t, "{Movie CleanTitle} {(Release Year)} {tmdb-{TmdbId}} - {edition-{Edition Tags}} {[MediaInfo 3D]}{[Custom Formats]}{[Quality Full]}{[Mediainfo AudioCodec}{ Mediainfo AudioChannels]}{[MediaInfo VideoDynamicRangeType]}{[Mediainfo VideoCodec]}{-Release Group}",
		m, Options{}, "Dune Part Two (2024) {tmdb-693134} - {edition-IMAX} [HDTV-720p][Opus 2.0][AV1]-RadarrTest.mkv")
	m.Edition = ""
	check(t, "{Movie CleanTitle} {(Release Year)} - {{Edition Tags}} {[Quality Full]}", m, Options{}, "Dune Part Two (2024) - [HDTV-720p].mkv")
}

func TestValidate(t *testing.T) {
	for _, c := range []struct {
		field  Field
		movie  bool
		format string
		want   string // part of the reason; "" is fine
	}{
		{TitleFolder, false, "{Series Title}", ""}, {TitleFolder, false, "{Series CleanTitleWithoutYear} {(Series Year)}", ""}, {TitleFolder, true, "{Movie CleanTitle:40} ({Release Year})", ""},
		{TitleFolder, true, "{Release Year}", "title"}, {TitleFolder, false, "Shows", "title"}, {TitleFolder, false, "", "empty"},
		{TitleFolder, false, "{Series TitleFirstCharacter}/{Series Title}", "one folder"}, {TitleFolder, false, `a\{Series Title}`, "one folder"},
		{TitleFolder, false, "{Series Title} {Episode Title}", "{Episode Title}"}, {TitleFolder, false, "{Series Title} {Quality Full}", "{Quality Full}"},
		{SeasonFolder, false, "Season {season:00}", ""}, {SeasonFolder, false, "Season", "season number"}, {SpecialsFolder, false, "Specials", ""}, {SpecialsFolder, false, "Season {season:00}", ""},
		{EpisodeFile, false, "{Series Title} - S{season:00}E{episode:00}", ""}, {EpisodeFile, false, "{Series Title} {season}x{episode}", ""}, {EpisodeFile, false, "{absolute:000}", ""},
		{EpisodeFile, false, "{Air-Date} {Episode Title}", ""}, {EpisodeFile, false, "{Original Title}", ""}, {EpisodeFile, false, "{Series Title}", "which episode"},
		{EpisodeFile, false, "a/{Original Title}", "one folder"}, {EpisodeFile, false, "{Original Title} {Seires Title}", "{Seires Title}"}, {EpisodeFile, false, "{Original Title} {Movie Title}", "{Movie Title}"},
		{EpisodeFile, false, "{Original Title} {oops", "brace"}, {EpisodeFile, false, "{Original Title} x}", "brace"}, {EpisodeFile, false, "{Original Title} {Custom Formats:-}", "{Custom Formats:-}"},
		{EpisodeFile, false, "{Original Title}?", "?"}, {EpisodeFile, false, "{Original Title}:x", ":"}, {EpisodeFile, false, "{Original Title}\n", "character"},
		{MovieFile, true, "{Movie Title} ({Release Year})", ""}, {MovieFile, true, "{Original Filename}", ""}, {MovieFile, true, "{Movie Title} {Original Filename}", "alone"}, {MovieFile, true, "{Quality Full}", "title"},
		{MovieFile, true, "{Movie Title} {edition-{Edition Tags}} {{Edition Tags}} {imdb-{ImdbId}}", ""}, {MovieFile, true, "{Movie Title} {season}", "{season}"},
		{EpisodeFile, false, "{Original Title}" + strings.Repeat("x", 2000), "long"},
	} {
		err := Validate(c.field, c.movie, c.format)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v %q: %v, want %q", c.field, c.format, err, c.want)
		}
	}
	// What is listed for the user works.
	for _, kind := range []bool{false, true} {
		for _, tok := range Tokens(kind) {
			field, rest := EpisodeFile, "{Original Title} "
			if kind {
				field = MovieFile
			}
			if err := Validate(field, kind, rest+tok.Token); err != nil || tok.Description == "" {
				t.Error(tok, err)
			}
		}
	}
}

func TestEmptyNameIsRefused(t *testing.T) {
	f := southPark()
	f.Title.Name = "..."
	if got, err := FileName("{Series Title}", f, Options{}); err == nil {
		t.Errorf("%q", got)
	}
	if got, err := FolderName("{Series Title}", f.Title, Options{}); err == nil {
		t.Errorf("%q", got)
	}
	f.Episodes = nil
	if got, err := FileName("{Series Title}", f, Options{}); err == nil {
		t.Errorf("%q", got)
	}
}

func TestNeedsMedia(t *testing.T) {
	for format, want := range map[string]bool{"{Series Title}": false, "{[MediaInfo VideoCodec]}": true, "{HDR Type}": true, "{MEDIAINFO.FULL}": true, "{{MediaInfo Full}}": false} {
		if got := NeedsMedia(format, false); got != want {
			t.Error(format, got)
		}
	}
}

func FuzzFileName(f *testing.F) {
	f.Add("{Series Title} - S{season:00}E{episode:00}{-Release Group|x}", "A: b/c", "G", false)
	f.Add("{{edition-{Edition Tags}}} {Movie Title}", "..", "", true)
	f.Fuzz(func(t *testing.T, format, title, group string, film bool) {
		if len(format) > 300 || len(title) > 2000 || len(group) > 2000 {
			t.Skip()
		}
		v := southPark()
		v.Title.Name, v.Title.Movie, v.Group, v.Ext = title, film, group, ".mkv"
		field := EpisodeFile
		if film {
			field = MovieFile
		}
		if Validate(field, film, format) != nil {
			t.Skip()
		}
		name, err := FileName(format, v, Options{})
		if err != nil {
			return
		}
		if again, err := FileName(format, v, Options{}); err != nil || again != name {
			t.Errorf("not the same twice: %q %q %v", name, again, err)
		}
		if len(name) > 255 || strings.ContainsAny(name, "/\\:*?\"<>|\x00\n") || name == ".mkv" || strings.HasPrefix(name, ".") {
			t.Errorf("%s", fmt.Sprintf("%q from %q", name, format))
		}
	})
}

// What can't be shortened any further is an error, not a wait without end.
func TestNameThatCannotFit(t *testing.T) {
	f := southPark()
	f.Title.Name = strings.Repeat("Long Title ", 20)
	done := make(chan error, 1)
	go func() {
		_, err := FileName(strings.Repeat("x", 230)+" {Series Title} S{season:00}E{episode:00}", f, Options{})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "longer") {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still shortening")
	}
}

// Sonarr writes the first season's number for both.
func TestEpisodesOfTwoSeasons(t *testing.T) {
	f := southPark()
	f.Episodes = []Episode{{2, 1, 0, "B", ""}, {1, 13, 0, "A", ""}}
	for _, style := range []Multi{"", MultiRange, MultiExtend, MultiRepeat, MultiScene, MultiDuplicate} {
		check(t, "{Series Title} - S{season:00}E{episode:00} - {Episode Title}", f, Options{Multi: style}, "South Park - S01E13 - S02E01 - A + B")
	}
	check(t, "{Series Title} (S{season:00}E{episode:00})", f, Options{}, "South Park (S01E13-S02E01)")
}

func TestDetailsOfNumbersAndFilters(t *testing.T) {
	f := southPark()
	f.Episodes = append(f.Episodes, Episode{Season: 15, Number: 7, Absolute: 101, Name: "Crack Baby"})
	check(t, "{Series Title} Part {episode:00}", f, Options{}, "South Park Part 06-07")
	check(t, "{Series Title} Part {episode:00}", southPark(), Options{}, "South Park Part 06")
	// A fallback after a modifier.
	f = southPark()
	f.Group = ""
	check(t, "{Series Title} {Release Group:4|None}", f, Options{}, "South Park None")
	// The first of the numbers says it when no other can.
	check(t, "{Series Title} {absolute:000} x {Air-Date}", southPark(), Options{}, "South Park S15E06 x")
	// Windows drops dots at the end of a folder's name.
	if got, err := FolderName("{Series Title}", Title{Name: "Mrs. Q."}, Options{}); err != nil || got != "Mrs. Q" {
		t.Error(got, err)
	}
	if got := firstCharacter("...A"); got != "_" {
		t.Error(got)
	}
	// An episode title that has no room for a letter and an ellipsis goes
	// altogether.
	f.Group = "Group"
	for n, want := range map[int]string{230: " S15E06 City Sushi-Group", 235: " S15E06 Cit...-Group", 237: " S15E06 C...-Group", 238: " S15E06-Group"} {
		f.Title.Name = strings.Repeat("a", n)
		got, err := FileName("{Series Title} S{season:00}E{episode:00} {Episode Title}{-Release Group}", f, Options{})
		if err != nil || got != f.Title.Name+want {
			t.Errorf("%d: %q %v", n, strings.TrimLeft(got, "a"), err)
		}
	}
	f = southPark()
	f.Group = ""
	untitled := southPark()
	untitled.Episodes[0].Name = ""
	check(t, "{Series Title} - S{season:00}E{episode:00} - {Episode Title}{-Release Group}", untitled, Options{}, "South Park - S15E06-SonarrTest")
	check(t, "{Series Title} S{season:00}E{episode:00} {Episode Title}{-Release Group}", untitled, Options{}, "South Park S15E06-SonarrTest")
	// Nothing at the start leaves nothing.
	check(t, "{Release Group} - {Series Title}", f, Options{}, "South Park")
	// A hostile value is cut long before it is handled.
	f.Title.Name = strings.Repeat("a", 5000)
	if got := text(f.Title.Name); len(got) != 1000 {
		t.Error(len(got))
	}
}

func TestTokensInTheWrongName(t *testing.T) {
	for _, c := range []struct {
		field  Field
		format string
		want   string
	}{
		{TitleFolder, "{Series Title} S{season:00}E{episode:00}", "can't be in this name"},
		{SeasonFolder, "Season {season} S{season:00}E{episode:00}", "can't be in this name"},
		{EpisodeFile, "{Series Title} S{season:00}E{episode:00} {Release Group|a?b}", "after |"},
	} {
		if err := Validate(c.field, false, c.format); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.format, err)
		}
	}
	if err := Validate(MovieFile, true, "{Movie Titel}"); err == nil || !strings.Contains(err.Error(), "isn't a token") {
		t.Error(err)
	}
	if err := Validate(EpisodeFile, false, "{Series Title} S{season:00}E{episode:00} {Release Group:4|a|b}"); err == nil {
		t.Error("two fallbacks were taken")
	}
	// The numbers may stand apart.
	if err := Validate(EpisodeFile, false, "{season:00} {Series Title} {episode:00}"); err != nil {
		t.Error(err)
	}
	// Curator has no 3D mark, so a file needn't be read for it.
	if NeedsMedia("{Movie Title} {MediaInfo 3D}", true) {
		t.Error("3D needs the file")
	}
}

func TestMainSoundAndDepth(t *testing.T) {
	f := southPark()
	f.Media = &probe.Info{Video: &probe.Video{Codec: "h264"}, Audio: []probe.Audio{
		{Codec: "aac", Channels: "2.0", Language: "eng", Comment: true, Default: true},
		{Codec: "ac3", Channels: "5.1", Language: "ger"},
		{Codec: "flac", Channels: "7.1", Language: "jpn", Default: true},
	}}
	check(t, "{MediaInfo AudioCodec} {MediaInfo AudioChannels} {MediaInfo VideoBitDepth}", f, Options{}, "FLAC 7.1 8")
	check(t, "{MediaInfo AudioLanguages}", f, Options{}, "[DE+JA]")
	check(t, "{MediaInfo AudioLanguages:DE+}", f, Options{}, "[DE+-]") // as Sonarr has it
	check(t, "{MediaInfo AudioLanguages:DE+JA+}", f, Options{}, "[DE+JA]")
	f.Media.Audio = f.Media.Audio[:1] // nothing but a commentary
	check(t, "{MediaInfo AudioCodec}", f, Options{}, "AAC")
}

// Radarr tries the languages in turn.
func TestTitleInTheFirstLanguageThereIs(t *testing.T) {
	f := File{Title: Title{Name: "Name", Year: 2020, Movie: true, Translations: map[string]string{"en": "English", "fr": "French"}}}
	for format, want := range map[string]string{
		"{Movie Title:de|en}": "English", "{Movie Title:DE|FR|EN}": "French", "{Movie CleanTitle:de|es}": "Name", "{Movie Title:fr}": "French", "{Movie Title:30|x}": "Name",
	} {
		if got, err := FileName(format, f, Options{}); err != nil || got != want {
			t.Errorf("%s: %q (%v); want %q", format, got, err, want)
		}
	}
}

// The message names the token, wherever it stands.
func TestUnknownTokenIsNamed(t *testing.T) {
	err := Validate(EpisodeFile, false, "{Series Title} {Bogus {Series Title}} S{season:00}E{episode:00} {what is this?}")
	if err == nil || err.Error() != "{what is this?} isn't a token that Curator knows" {
		t.Error(err)
	}
}
