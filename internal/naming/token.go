// Package naming makes file and folder names out of naming formats: Sonarr's
// and Radarr's tokens, and a few of Curator's own. It touches no file.
//
// Ported from Sonarr's and Radarr's FileNameBuilder (see NOTICE). Where
// Curator differs on purpose, a comment says so.
package naming

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/rx"
)

// Field is what a format names.
type Field int

const (
	TitleFolder Field = iota
	SeasonFolder
	SpecialsFolder
	EpisodeFile
	MovieFile
)

const maxFormat = 1000 // bytes

// token is a token in a format: {[Quality Title:30|unknown]}.
type token struct {
	key            string // "qualitytitle"
	name, sep      string // "Quality Title", " "
	filter         string // "30"
	fallback       string // "unknown"; Curator's own
	prefix, suffix string // "[", "]"
	raw            string
}

// part is a piece of a format: a token, a season and episode number, or text.
type part struct {
	text    string
	token   *token
	episode *episodePart
}

// episodePart is S{season:00}E{episode:00} as a whole, or {absolute:000},
// because a file may hold several episodes.
type episodePart struct {
	raw       string
	absolute  bool
	mark      string // what comes before the episode number: "E", "x", ".E"
	separator string // what's around it, to put between two of them
}

const (
	numbers = `(?<se>s?\{season(?::0+)?\}(?<mark>[- ._]?[ex])\{episode(?::0+)?\})|(?<abs>\{absolute(?::0+)?\})|`
	body    = `(?<token>[a-z0-9]+(?:(?<sep>[- ._]+)[a-z0-9]+)?)`
	tail    = `(?:\|(?<fallback>[^{}|/\\]*?))?`
)

var (
	seriesTokens = rx.I(numbers + `(?<escaped>\{\{|\}\})|\{(?<prefix>[- ._\[(]*)` + body + `(?::(?<filter>[ ,a-z0-9+|-]+?(?<![- ])))?` + tail + `(?<suffix>[- ._)\]]*)\}`)
	// Radarr takes braces around a token for part of the name, so that
	// {{Edition Tags}} is {Uncut}. A tag is any provider's, not only IMDb's.
	movieTokens = rx.I(`(?<tag>\{[-{ ._\[(]*(?:[a-z]+-))?\{(?<prefix>[-{ ._\[(]*)` + body + `(?::(?<filter>[ ,a-z0-9+|-]+?(?<![- ])))?` + tail + `(?<suffix>[-} ._)\]]*)\}`)

	seriesTag  = regexp.MustCompile(`(?i)\{[a-z]+-\x01\}`)
	braces     = regexp.MustCompile(`\{[^{}]*\}`)
	zeros      = regexp.MustCompile(`:(0+)\}`)
	separators = regexp.MustCompile(`^[- ._]+$`)
	length     = regexp.MustCompile(`^-?[1-9][0-9]{0,3}$`)
	padding    = regexp.MustCompile(`^0{1,9}$`)
)

// key makes {Series.CleanTitle} and {series clean-title} the same.
func key(name string) string {
	return strings.ToLower(strings.NewReplacer("-", "", " ", "", ".", "", "_", "").Replace(name))
}

// parse splits a format into its parts.
func parse(format string, movie bool) ([]part, error) {
	if len(format) > maxFormat {
		return nil, fmt.Errorf("the format is too long: at most %d characters", maxFormat)
	}
	if strings.ContainsFunc(format, unicode.IsControl) || strings.ToValidUTF8(format, "") != format {
		return nil, errors.New("the format has a character that can't be in a name")
	}
	re := seriesTokens
	if movie {
		re = movieTokens
	}
	var parts []part
	var plain strings.Builder // what is no token; \x01 stands for one
	rs, at := []rune(format), 0
	literal := func(s string) {
		if s != "" {
			parts = append(parts, part{text: s})
		}
	}
	for _, m := range re.Matches(format) {
		before := string(rs[at:m.Index()])
		literal(before)
		plain.WriteString(before)
		at = m.Index() + m.Length()
		rest := string(rs[at:])
		switch {
		case m.Group("escaped") != "":
			literal(m.String()[:1])
		case m.Group("se") != "" || m.Group("abs") != "":
			p := &episodePart{raw: m.String(), absolute: m.Group("abs") != "", mark: m.Group("mark")}
			if next := strings.IndexByte(rest, '{'); next > 0 && separators.MatchString(rest[:next]) {
				p.separator = rest[:next]
			} else if len(parts) > 1 && separators.MatchString(before) {
				p.separator = before
			}
			parts = append(parts, part{episode: p})
			plain.WriteByte(1)
		default:
			t := &token{name: m.Group("token"), sep: m.Group("sep"), filter: m.Group("filter"), fallback: strings.TrimSpace(m.Group("fallback")),
				prefix: m.Group("tag") + m.Group("prefix"), suffix: m.Group("suffix"), raw: m.String()}
			t.key = key(t.name)
			if translated(t.key) && t.filter != "" && !length.MatchString(t.filter) && t.fallback != "" {
				// Languages to try in turn, not a text for when there's none.
				t.filter, t.fallback = t.filter+"|"+t.fallback, ""
			}
			parts = append(parts, part{token: t})
			plain.WriteByte(1)
		}
	}
	literal(string(rs[at:]))
	plain.WriteString(string(rs[at:]))
	left := plain.String()
	if !movie {
		left = seriesTag.ReplaceAllString(left, "")
	}
	for _, bad := range braces.FindAllString(left, -1) {
		if !strings.Contains(bad, "\x01") {
			return nil, fmt.Errorf("%s isn't a token that Curator knows", bad)
		}
	}
	if strings.ContainsAny(left, "{}") {
		return nil, errors.New("a brace is missing its other half; for a brace in the name write {{ or }}")
	}
	return parts, nil
}

func translated(key string) bool {
	return key == "movietitle" || key == "moviecleantitle" || key == "movietitlefirstcharacter"
}

// Token is a token for the user to pick.
type Token struct{ Token, Description string }

// known is every token: where it can be, and what it is. Aliases have no
// description, so that they aren't offered.
type known struct {
	show        string // as offered
	description string
	where       int
}

const (
	inSeries = 1 << iota // the title itself, so in folders too
	inMovies
	inSeason // the season's folder and the episode files
	inEpisodes
	inMovieFiles

	inTitles = inSeries | inMovies
	inFiles  = inEpisodes | inMovieFiles
)

var tokens = func() (all []known) {
	add := func(where int, show, description string) { all = append(all, known{show, description, where}) }
	add(inSeries, "{Series Title}", "The title")
	add(inSeries, "{Series CleanTitle}", "The title without punctuation")
	add(inSeries, "{Series TitleYear}", "The title with its year")
	add(inSeries, "{Series CleanTitleYear}", "The title with its year, without punctuation")
	add(inSeries, "{Series TitleWithoutYear}", "The title without a year")
	add(inSeries, "{Series CleanTitleWithoutYear}", "The title without a year or punctuation")
	add(inSeries, "{Series TitleThe}", "The title with The, A or An at the end")
	add(inSeries, "{Series CleanTitleThe}", "The same without punctuation")
	add(inSeries, "{Series TitleTheYear}", "The title with the article at the end, and its year")
	add(inSeries, "{Series CleanTitleTheYear}", "The same without punctuation")
	add(inSeries, "{Series TitleTheWithoutYear}", "The title with the article at the end, without a year")
	add(inSeries, "{Series CleanTitleTheWithoutYear}", "The same without punctuation")
	add(inSeries, "{Series TitleFirstCharacter}", "The title's first letter or digit")
	add(inSeries, "{Series Year}", "The year it began")
	add(inMovies, "{Movie Title}", "The title; {Movie Title:de} is the German one")
	add(inMovies, "{Movie CleanTitle}", "The title without punctuation")
	add(inMovies, "{Movie TitleThe}", "The title with The, A or An at the end")
	add(inMovies, "{Movie CleanTitleThe}", "The same without punctuation")
	add(inMovies, "{Movie TitleFirstCharacter}", "The title's first letter or digit")
	add(inMovies, "{Movie OriginalTitle}", "The title in the original language")
	add(inMovies, "{Movie CleanOriginalTitle}", "The same without punctuation")
	add(inMovies, "{Movie Certification}", "The age rating")
	add(inMovies, "{Movie Collection}", "The collection it belongs to")
	add(inMovies, "{Movie CollectionThe}", "The collection with the article at the end")
	add(inMovies, "{Movie CleanCollectionThe}", "The same without punctuation")
	add(inMovies, "{Release Year}", "The year it came out")
	add(inTitles, "{Source Id}", "The ID at the provider its metadata comes from, such as tvdbid-123456")
	add(inTitles, "{TvdbId}", "The TVDB ID")
	add(inTitles, "{TmdbId}", "The TMDB ID")
	add(inTitles, "{ImdbId}", "The IMDb ID")
	add(inTitles, "{AniDbId}", "The AniDB ID")
	add(inTitles, "{AniListId}", "The AniList ID")
	add(inTitles, "{TvMazeId}", "The TVmaze ID")
	add(inTitles, "{Network}", "The network or streaming service")
	add(inSeason, "{season:00}", "The season's number, in two digits")
	add(inEpisodes, "{episode:00}", "The episode's number, in two digits")
	add(inEpisodes, "{absolute:000}", "The number counted through all seasons; for anime")
	add(inEpisodes, "{Air-Date}", "The day it first aired")
	add(inEpisodes, "{Air Date}", "")
	add(inEpisodes, "{Episode Title}", "The episode's title; it's shortened if the name gets too long")
	add(inEpisodes, "{Episode CleanTitle}", "The same without punctuation")
	add(inFiles, "{Quality Full}", "Quality, and Proper or REAL")
	add(inFiles, "{Quality Title}", "Quality alone")
	add(inFiles, "{Quality Proper}", "Proper; for anime the version, such as v2")
	add(inFiles, "{Quality Real}", "REAL")
	add(inFiles, "{Proper}", "")
	add(inFiles, "{Release Group}", "Who made the release")
	add(inFiles, "{Custom Formats}", "The matching custom formats that are set to be in names")
	add(inFiles, "{Custom Format:NAME}", "That custom format, if it matches")
	add(inMovieFiles, "{Edition Tags}", "The edition, such as Director's Cut")
	add(inFiles, "{Original Title}", "The name of the release")
	add(inFiles, "{Original Filename}", "")
	add(inFiles, "{MediaInfo VideoCodec}", "The video's codec, read from the file")
	add(inFiles, "{MediaInfo VideoBitDepth}", "The video's bit depth")
	add(inFiles, "{MediaInfo VideoDynamicRange}", "HDR, if it is")
	add(inFiles, "{MediaInfo VideoDynamicRangeType}", "The kind of HDR, such as DV HDR10")
	add(inFiles, "{HDR Type}", "The same, shorter to write")
	add(inFiles, "{MediaInfo AudioCodec}", "The main audio track's codec")
	add(inFiles, "{MediaInfo AudioChannels}", "Its channels, such as 5.1")
	add(inFiles, "{MediaInfo AudioLanguages}", "The audio languages, unless it's only English")
	add(inFiles, "{MediaInfo AudioLanguagesAll}", "The audio languages")
	add(inFiles, "{MediaInfo SubtitleLanguages}", "The subtitle languages")
	add(inFiles, "{MediaInfo Simple}", "Video and audio codec")
	add(inFiles, "{MediaInfo Full}", "Codecs and languages")
	for _, alias := range []string{"{MediaInfo SubtitleLanguagesAll}", "{MediaInfo Video}", "{MediaInfo Audio}", "{MediaInfo 3D}", "{Video Codec}", "{Video BitDepth}",
		"{Audio Codec}", "{Audio Channels}", "{Audio Languages}", "{Subtitle Languages}"} {
		add(inFiles, alias, "")
	}
	return all
}()

var byKey = func() map[string]known {
	m := map[string]known{}
	for _, k := range tokens {
		name, _, _ := strings.Cut(strings.Trim(k.show, "{}"), ":")
		m[key(name)] = k
	}
	return m
}()

// Tokens lists the tokens for the files of series, or of movies.
func Tokens(movie bool) (out []Token) {
	where := inSeries | inSeason | inEpisodes
	if movie {
		where = inMovies | inMovieFiles
	}
	for _, k := range tokens {
		if k.description != "" && k.where&where != 0 {
			out = append(out, Token{k.show, k.description})
		}
	}
	return out
}

// Validate says what's wrong with a format, for the user who typed it.
func Validate(field Field, movie bool, format string) error {
	if strings.TrimSpace(format) == "" {
		return errors.New("the format is empty")
	}
	if strings.ContainsAny(format, `/\`) {
		return errors.New(`the format is for one folder or file, so it can't have / or \ in it`)
	}
	parts, err := parse(format, movie)
	if err != nil {
		return err
	}
	where, titled, numbered, original, alone := inSeries, false, false, false, len(parts) == 1
	switch field {
	case SeasonFolder, SpecialsFolder:
		where |= inSeason
	case EpisodeFile:
		where |= inSeason | inEpisodes
	case MovieFile:
		where = inMovieFiles
	case TitleFolder:
	}
	if movie {
		where |= inMovies
		where &^= inSeries
	}
	season, episode, dated := false, false, false
	for _, p := range parts {
		switch {
		case p.episode != nil:
			if where&inEpisodes == 0 {
				return fmt.Errorf("%s can't be in this name", p.episode.raw)
			}
			numbered = true
		case p.token == nil:
			if i := strings.IndexAny(p.text, `:*?"<>|`); i >= 0 {
				return fmt.Errorf("%c can't be in a name, because Windows and network shares refuse it", p.text[i])
			}
		default:
			t := p.token
			k, ok := byKey[t.key]
			switch {
			case !ok:
				return fmt.Errorf("%s isn't a token that Curator knows", t.raw)
			case k.where&where == 0:
				return fmt.Errorf("%s can't be in this name", t.raw)
			case strings.ContainsAny(t.fallback, `:*?"<>|`):
				return fmt.Errorf("the text after | in %s has a character that can't be in a name", t.raw)
			}
			if err := t.checkFilter(); err != nil {
				return err
			}
			switch t.key {
			case "season":
				season = true
			case "episode":
				episode = true
			case "airdate":
				dated = true
			case "originaltitle":
				original = true
			case "originalfilename":
				if !alone {
					return errors.New("{Original Filename} can only stand alone: with anything beside it the name would grow with every rename")
				}
				original = true
			default:
				titled = titled || isTitle(t.key)
			}
		}
	}
	switch {
	case field == TitleFolder && !titled:
		return errors.New("the folder needs the title, such as {Series Title} or {Movie Title}")
	case field == SeasonFolder && !season:
		return errors.New("the folder needs the season number: {season:00}")
	case field == EpisodeFile && !numbered && !dated && !original && !(season && episode):
		return errors.New("the name has to say which episode it is: add S{season:00}E{episode:00}, {absolute:000}, {Air-Date} or {Original Title}")
	case field == MovieFile && !titled && !original:
		return errors.New("the name needs the title: add {Movie Title} or {Original Title}")
	}
	return nil
}

// isTitle reports whether a token is a whole title of the series or movie.
func isTitle(key string) bool {
	return (strings.HasPrefix(key, "series") || strings.HasPrefix(key, "movie")) && strings.Contains(key, "title") && !strings.HasSuffix(key, "firstcharacter")
}

func (t *token) checkFilter() error {
	wrong := func(want string) error {
		return fmt.Errorf("what follows the colon in %s should be %s", t.raw, want)
	}
	switch {
	case t.filter == "":
		if t.key == "customformat" {
			return wrong("a custom format's name")
		}
	case t.key == "season", t.key == "episode", t.key == "absolute":
		if !padding.MatchString(t.filter) {
			return wrong("zeros, such as {season:00}")
		}
	case strings.HasPrefix(t.key, "customformat"), strings.Contains(t.key, "languages"), t.key == "mediainfofull":
	case translated(t.key) && !strings.ContainsAny(t.filter, "0123456789"):
	case !length.MatchString(t.filter):
		return wrong("the longest it may be, such as 30")
	}
	return nil
}

// limit is the filter as a number of characters; below 0 the end is kept.
func (t *token) limit() int {
	n, _ := strconv.Atoi(t.filter)
	return n
}

// NeedsMedia says whether a format uses what's in the file itself.
func NeedsMedia(format string, movie bool) bool {
	parts, _ := parse(format, movie)
	return slices.ContainsFunc(parts, func(p part) bool {
		return p.token != nil && p.token.key != "mediainfo3d" && isMedia(p.token.key)
	})
}

func isMedia(key string) bool {
	return strings.HasPrefix(key, "mediainfo") || key == "hdrtype" || strings.HasPrefix(key, "video") || strings.HasPrefix(key, "audio") || strings.HasPrefix(key, "subtitle")
}

var idTokens = map[string]metadata.Provider{
	"tvdbid": metadata.TVDB, "tmdbid": metadata.TMDB, "imdbid": metadata.IMDb, "anidbid": metadata.AniDB, "anilistid": metadata.AniList, "tvmazeid": metadata.TVMaze,
}
