package library

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
)

// Reverse parsing reads what Curator, Sonarr, Radarr, Medusa, Plex, Jellyfin
// and scene or fansub releases name folders and files, without assuming any
// one scheme: ID tags first, then the folder's title and year, season
// folders and episode numbers.

// PathIDs returns every different provider ID tagged in a path's folder and
// file names, the nearest name first. PathEvidence says where each was found.
func PathIDs(p string) []metadata.ID {
	cands, err := parser.ExtractPathIDs(p, "")
	if err != nil {
		return nil
	}
	var out []metadata.ID
	for _, c := range cands {
		out = append(out, metaID(c.ProviderID))
	}
	return out
}

// FolderName is what a title folder's name says.
type FolderName struct {
	Title string // "The Office (US)"
	Year  int    // 0 when the name has none
	IDs   []metadata.ID
}

var (
	// "Title (2005)", "Title [2005]", "Title (2005) (US)": a year in
	// brackets, anywhere after the title.
	bracketYear = regexp.MustCompile(`[\[(]((?:18|19|20)\d\d)[\])]`)
	// A release-style folder: dots or underscores between words and a
	// quality, season or year token ("Show.Name.S01.1080p.WEB-DL-GRP").
	releaseLike = regexp.MustCompile(`(?i)(?:^|[._ ])(?:s\d{1,2}(?:e\d+)?|\d{3,4}p|(?:19|20)\d\d)(?:[._ -]|$)`)
	spaces      = regexp.MustCompile(`\s+`)
)

// ReadFolderName reads a title folder's name: ID tags, then "Title (Year)"
// as Curator, Sonarr, Radarr and Plex write it, then a release-style name
// through the release parser, then the name as it is.
func ReadFolderName(name string, kind metadata.Kind) FolderName {
	out := FolderName{IDs: PathIDs(name)}
	if utf8.RuneCountInString(name) > parser.MaxNameLength {
		out.Title = strings.TrimSpace(name)
		return out
	}
	rest := strings.TrimSpace(parser.StripIDs(name))

	if m := bracketYear.FindStringSubmatchIndex(rest); m != nil && m[0] > 0 {
		out.Year, _ = strconv.Atoi(rest[m[2]:m[3]])
		// Keep what follows the year when it's a bracketed note ("(US)").
		title := rest[:m[0]] + " " + rest[m[1]:]
		out.Title = tidyTitle(title)
		return out
	}
	if !strings.Contains(rest, " ") && releaseLike.MatchString(rest) {
		if kind == metadata.Movie {
			if mi, ok := parser.ParseMovie(rest); ok && mi.PrimaryMovieTitle() != "" {
				out.Title, out.Year = tidyTitle(mi.PrimaryMovieTitle()), mi.Year
				return out
			}
		} else if ei, ok := parser.ParseEpisode(rest); ok && ei.SeriesTitleInfo.TitleWithoutYear != "" {
			out.Title, out.Year = tidyTitle(ei.SeriesTitleInfo.TitleWithoutYear), ei.SeriesTitleInfo.Year
			return out
		}
	}
	out.Title = tidyTitle(rest)
	return out
}

// tidyTitle turns dots and underscores into spaces when the name has no
// spaces, and drops empty brackets left by removed tags.
func tidyTitle(s string) string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, " ") {
		s = strings.NewReplacer(".", " ", "_", " ").Replace(s)
	}
	s = strings.NewReplacer("()", " ", "[]", " ", "{}", " ").Replace(s)
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// MatchKey is the form titles are compared in: accents folded, case
// ignored, "&" read as "and", apostrophes dropped, other punctuation as
// spaces, and a leading "the", "a" or "an" dropped. "The Office (US)" and
// "office us" match; so do "Pokémon" and "Pokemon".
func MatchKey(title string) string {
	s := strings.ToLower(foldAccents(title))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString(" and ")
		case r == '\'' || r == '’' || r == '`':
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	words := strings.Fields(b.String())
	if len(words) > 1 && (words[0] == "the" || words[0] == "a" || words[0] == "an") {
		words = words[1:]
	}
	return strings.Join(words, " ")
}

// videoExtensions are the file types Curator records as media files.
var videoExtensions = map[string]bool{
	".mkv": true, ".mk3d": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true, ".qt": true,
	".wmv": true, ".asf": true, ".ts": true, ".m2ts": true, ".mts": true, ".mpg": true, ".mpeg": true,
	".m2v": true, ".vob": true, ".webm": true, ".ogm": true, ".ogv": true, ".flv": true, ".divx": true,
	".xvid": true, ".rm": true, ".rmvb": true, ".3gp": true, ".wtv": true, ".dvr-ms": true, ".iso": true,
}

// IsVideo reports whether a file name has a video extension.
func IsVideo(name string) bool {
	return videoExtensions[strings.ToLower(path.Ext(name))]
}

// extraFolders are Plex and Jellyfin local-extras folders, and samples.
var extraFolders = map[string]bool{
	"behind the scenes": true, "deleted scenes": true, "featurettes": true, "interviews": true,
	"scenes": true, "shorts": true, "trailers": true, "other": true, "extras": true, "extra": true,
	"sample": true, "samples": true, "bonus": true, "clips": true,
}

// extraSuffixes are Plex's extras file suffixes ("Movie-trailer.mkv").
var extraSuffixes = []string{"-trailer", "-behindthescenes", "-deleted", "-featurette", "-interview", "-scene", "-short", "-other", "-sample"}

var sampleName = regexp.MustCompile(`(?i)(?:^|[._ -])sample(?:[._ -]|$)`)

// extraReason says why a file in a title folder is an extra, not the title
// itself, or "".
func extraReason(rel string) string {
	parts := strings.Split(rel, "/")
	for _, dir := range parts[:len(parts)-1] {
		if extraFolders[strings.ToLower(strings.TrimSpace(parser.StripIDs(dir)))] {
			return fmt.Sprintf("an extra (in the %q folder); extras aren't recorded", dir)
		}
	}
	name := parser.StripIDs(parts[len(parts)-1])
	base := strings.ToLower(strings.TrimSuffix(name, path.Ext(name)))
	for _, s := range extraSuffixes {
		if strings.HasSuffix(base, s) {
			return fmt.Sprintf("an extra (named %q); extras aren't recorded", s)
		}
	}
	if sampleName.MatchString(base) {
		return "a sample, not the release"
	}
	return ""
}

// ParsedFile is what a media file's path says, as stored with the file.
type ParsedFile struct {
	Title    string    `json:"title,omitempty"`
	Year     int       `json:"year,omitempty"`
	Season   *int      `json:"season,omitempty"`
	Episodes []int     `json:"episodes,omitempty"`
	Absolute []int     `json:"absolute,omitempty"`
	Specials []float64 `json:"specials,omitempty"` // fractional absolute numbers (13.5)
	AirDate  string    `json:"airDate,omitempty"`
	Quality  string    `json:"quality,omitempty"` // Curator's quality key ("webdl-1080p")
	Version  int       `json:"version,omitempty"` // 2 for a proper or v2, …
	Group    string    `json:"group,omitempty"`
	// GroupFrom is the NFO that the group was read from, if not the name.
	GroupFrom string `json:"groupFrom,omitempty"`
	Hash      string `json:"hash,omitempty"`
	Edition   string `json:"edition,omitempty"`
	// Note says how the numbers were read when it isn't plain.
	Note string `json:"note,omitempty"`
	// Evidence is the provider IDs found in the file's name and folders.
	Evidence []Evidence `json:"evidence,omitempty"`
	// NFO paths refer to the indexed sidecar snapshots and records.
	NFOPaths []string `json:"nfoPaths,omitempty"`
	NFOSlots [][2]int `json:"nfoSlots,omitempty"`
}

// SeriesFile is a file found in a series folder.
type SeriesFile struct {
	Rel    string // path inside the title folder
	Parsed ParsedFile
	// Skip says why the file isn't recorded at all (not a video, an extra).
	Skip string
	// Problem says why the file can't be placed on episodes yet; it's
	// recorded as "Needs you".
	Problem string
}

var (
	seasonEpisode = regexp.MustCompile(`(?i)s\d{1,4}[ ._-]?e\d{1,4}|\b\d{1,2}x\d{1,4}\b`)
	specialsDir   = regexp.MustCompile(`(?i)^specials?$`)
	digitRun      = regexp.MustCompile(`\d+`)
)

// ReadSeriesFile reads a file of a series folder: folder is the title
// folder's name, rel the path inside it. anime reads bare three- and
// four-digit numbers as absolute episode numbers ("One Piece - 1071"),
// which the release rules read as season and episode.
func ReadSeriesFile(folder, rel string, anime bool) SeriesFile {
	f := SeriesFile{Rel: rel}
	name := path.Base(rel)
	if !IsVideo(name) {
		f.Skip = "not a video file"
		return f
	}
	if why := extraReason(rel); why != "" {
		f.Skip = why
		return f
	}
	// A "Specials" folder is season 0, as Plex and Kodi read it.
	parts := strings.Split(rel, "/")
	for i, p := range parts[:len(parts)-1] {
		if specialsDir.MatchString(strings.TrimSpace(parser.StripIDs(p))) {
			parts[i] = "Season 00"
		}
	}
	r, err := parser.ParsePath(folder+"/"+strings.Join(parts, "/"), parserKind(anime))
	if err != nil || r.Episode == nil {
		// An opaque filename may still sit in a numbered season folder.
		// Keep that as context, not as an invented episode number, so an
		// applicable NFO can identify the episode and check its season.
		if len(parts) > 1 {
			if season, ok := parser.ParseSeasonFolder(parts[len(parts)-2]); ok {
				f.Parsed.Season = &season
			}
		}
		f.Problem = "the file name has no episode numbers Curator can read"
		if err == parser.ErrTooLong {
			f.Problem = "the path is too long to read"
		}
		return f
	}
	e := r.Episode
	f.Parsed = readNumbers(e, name, anime)
	switch {
	case len(e.SeasonNumbers) > 1:
		f.Problem = "the file name covers several seasons"
	case e.FullSeason || e.IsSeasonExtra:
		f.Problem = "the file name names a whole season, not episodes"
	case len(f.Parsed.Episodes) == 0 && len(f.Parsed.Absolute) == 0 && f.Parsed.AirDate == "":
		if len(f.Parsed.Specials) > 0 {
			f.Problem = fmt.Sprintf("episode %v is a recap or special between episodes; pick its episode", f.Parsed.Specials)
		} else {
			f.Problem = "the file name has no episode numbers Curator can read"
		}
	}
	return f
}

// readNumbers is what a parsed series name says, with the numbers as Curator
// uses them. name is the file or release name itself.
func readNumbers(e *parser.EpisodeInfo, name string, anime bool) ParsedFile {
	p := ParsedFile{
		Title: e.SeriesTitleInfo.TitleWithoutYear, Year: e.SeriesTitleInfo.Year,
		Episodes: e.EpisodeNumbers, Absolute: e.AbsoluteEpisodeNumbers, Specials: e.SpecialAbsoluteEpisodeNumbers,
		AirDate: e.AirDate, Quality: e.Quality.Quality.Key, Version: e.Quality.Revision.Version,
		Group: e.ReleaseGroup, Hash: e.ReleaseHash,
	}
	// The parser leaves season 0 on absolute and daily names; only
	// season-and-episode names have a season.
	if len(e.SeasonNumbers) == 1 && (len(e.EpisodeNumbers) > 0 || e.FullSeason) {
		s := e.SeasonNumbers[0]
		p.Season = &s
	}
	if anime {
		absoluteFromSeason(&p, parser.StripIDs(name))
	}
	return p
}

// absoluteFromSeason fixes "Title - 1071" read as S10E71: in an anime file
// with no SxxEyy or 1x02 in its name, a single season and episode that
// together spell a bare number in the name are that absolute number.
func absoluteFromSeason(p *ParsedFile, name string) {
	if len(p.Absolute) > 0 || p.Season == nil || len(p.Episodes) != 1 || seasonEpisode.MatchString(name) {
		return
	}
	abs, _ := strconv.Atoi(fmt.Sprintf("%d%02d", *p.Season, p.Episodes[0]))
	found := false
	for _, run := range digitRun.FindAllString(strings.TrimSuffix(name, path.Ext(name)), -1) {
		if n, err := strconv.Atoi(run); err == nil && n == abs && len(run) >= 3 {
			found = true
		}
	}
	if !found {
		return
	}
	p.Absolute, p.Episodes, p.Season = []int{abs}, nil, nil
	p.Note = "a bare number in an anime file name, read as the absolute episode"
}

func parserKind(anime bool) parser.Kind {
	if anime {
		return parser.Anime
	}
	return parser.TV
}

// MovieFile is a file found in a movie folder.
type MovieFile struct {
	Rel    string
	Parsed ParsedFile
	Skip   string
}

// ReadMovieFile reads a file of a movie folder. A movie file needs no
// numbers, so the only problems are files to skip.
func ReadMovieFile(folder, rel string, anime bool) MovieFile {
	f := MovieFile{Rel: rel}
	if !IsVideo(path.Base(rel)) {
		f.Skip = "not a video file"
		return f
	}
	if why := extraReason(rel); why != "" {
		f.Skip = why
		return f
	}
	kind := parser.Movies
	if anime {
		kind = parser.AnimeMovies
	}
	if r, err := parser.ParsePath(folder+"/"+rel, kind); err == nil && r.Movie != nil {
		m := r.Movie
		f.Parsed = ParsedFile{Title: m.PrimaryMovieTitle(), Year: m.Year,
			Quality: m.Quality.Quality.Key, Version: m.Quality.Revision.Version,
			Group: m.ReleaseGroup, Hash: m.ReleaseHash, Edition: m.Edition}
	}
	return f
}
