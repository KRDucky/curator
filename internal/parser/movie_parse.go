// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/Parser.cs (ParseMoviePath, ParseMovieTitle and
// their helpers). Copyright the Radarr contributors. GPL-3.0.
// Curator changes (marked "Curator:"): reversed names ("p0801.eltiT") are
// turned around the way Sonarr does (Radarr turns them into "System.Char[]"
// and fails); two fansub patterns, tried after all of Radarr's, read
// "[Group] Title [info]" names without a "(year)" or CRC; "(a.k.a. X)" and
// dotted "a.k.a." are normalised to AKA; MovieTitles also lists the parts of
// a mixed-script title ("君の名は。 Your Name") and of "Title (Alt Title)",
// after Radarr's titles; IsHashedMovieReleaseName, ParseImdbID, ParseTmdbID,
// ParseEdition, ParseHardcodedSubs are exported helpers; paths are
// split on "/" only and a bare file name has no folder to fall back to; the
// folder layout is selected by Options.Folder; errors are results, not
// exceptions, and nothing is logged. Offsets are in runes where Radarr counts
// UTF-16 units (they differ only for characters outside the BMP). Names over
// MaxNameLength are refused, provider ID tags are read by ExtractIDs (Radarr
// takes the first 8 digits of a longer IMDb ID, and only "tmdb-") and left out
// of the title, a parse stops when its time budget is spent
// (limits.go), and the fansub patterns refuse series releases (episode
// numbers, ranges, TV/全集/Vol./季/話/集, Season, Batch, Complete Series).

package parser

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/parser/rx"
)

const editionPattern = `\(?\b(?<edition>(((Recut.|Extended.|Ultimate.)?(Director.?s|Collector.?s|Theatrical|Ultimate|Extended|Despecialized|(Special|Rouge|Final|Assembly|Imperial|Diamond|Signature|Hunter|Rekall)(?=(.(Cut|Edition|Version)))|\d{2,3}(th)?.Anniversary)(?:.(Cut|Edition|Version))?(.(Extended|Uncensored|Remastered|Unrated|Uncut|Open.?Matte|IMAX|Fan.?Edit))?|((Uncensored|Remastered|Unrated|Uncut|Open?.Matte|IMAX|Fan.?Edit|Restored|Encore|Redux|((2|3|4)in1))))))\b\)?`

var (
	reportEditionRegex = rx.I(`^.+?` + editionPattern)

	hardcodedSubsRegex = rx.New(`\b((?<hcsub>(\w+(?<!SOFT|MULTI|HORRIBLE)SUBS?))|(?<hc>(HC|SUBBED)))\b`, rx.IgnoreCase|rx.IgnorePatternWhitespace)

	reportMovieTitleRegexes = []*rx.Regex{
		// Anime [Subgroup] with year explicitly in parentheses, e.g. [Sub] Title 1993 (1993) [VHS]
		// This must come before the generic anime+year regex to correctly handle titles that contain a year as part of the name
		rx.I(`^(?:\[(?<subgroup>.+?)\][-_. ]?)(?<title>(?![(\[]).+?)\s*\((?<year>(1(8|9)|20)\d{2})\).*?(?<hash>\[\w{8}\])?(?:$|\.)`),

		// Anime [Subgroup] and Year
		rx.I(`^(?:\[(?<subgroup>.+?)\][-_. ]?)(?<title>(?![(\[]).+?)?(?:(?:[-_\W](?<![)\[!]))*(?<year>(1(8|9)|20)\d{2}(?!p|i|x|\d+|\]|\W\d+)))+.*?(?<hash>\[\w{8}\])?(?:$|\.)`),

		// Anime [Subgroup] no year, versioned title, hash
		rx.I(`^(?:\[(?<subgroup>.+?)\][-_. ]?)(?<title>(?![(\[]).+?)((v)(?:\d{1,2})(?:([-_. ])))(\[.*)?(?:[\[(][^])])?.*?(?<hash>\[\w{8}\])(?:$|\.)`),

		// Anime [Subgroup] no year, info in double sets of brackets, hash
		rx.I(`^(?:\[(?<subgroup>.+?)\][-_. ]?)(?<title>(?![(\[]).+?)(\[.*).*?(?<hash>\[\w{8}\])(?:$|\.)`),

		// Anime [Subgroup] no year, info in parentheses or brackets, hash
		rx.I(`^(?:\[(?<subgroup>.+?)\][-_. ]?)(?<title>(?![(\[]).+)(?:[\[(][^])]).*?(?<hash>\[\w{8}\])(?:$|\.)`),

		// Some german or french tracker formats (missing year, ...) (Only applies to german and TrueFrench releases) - see ParserFixture for examples and tests - french removed as it broke all movies w/ french titles
		rx.I(`^(?<title>(?![(\[]).+?)((\W|_))(` + editionPattern + `.{1,3})?(?:(?<!(19|20)\d{2}.*?)(?<!(?:Good|The)[_ .-])(German|TrueFrench))(.+?)(?=((19|20)\d{2}|$))(?<year>(19|20)\d{2}(?!p|i|\d+|\]|\W\d+))?(\W+|_|$)(?!\\)`),

		// Special, Despecialized, etc. Edition Movies, e.g: Mission.Impossible.3.Special.Edition.2011
		rx.I(`^(?<title>(?![(\[]).+?)?(?:(?:[-_\W](?<![)\[!]))*` + editionPattern + `.{1,3}(?<year>(1(8|9)|20)\d{2}(?!p|i|\d+|\]|\W\d+)))+(\W+|_|$)(?!\\)`),

		// Normal movie format, e.g: Mission.Impossible.3.2011
		rx.I(`^(?<title>(?![(\[]).+?)?(?:(?:[-_\W](?<![)\[!]))*(?<year>(1(8|9)|20)\d{2}(?!p|i|(1(8|9)|20)\d{2}|\]|\W+(1(8|9)|20)\d{2})))+(\W+|_|$)(?!\\)`),

		// PassThePopcorn Torrent names: Star.Wars[PassThePopcorn]
		rx.I(`^(?<title>.+?)?(?:(?:[-_\W](?<![()\[!]))*(?<year>(\[\w *\])))+(\W+|_|$)(?!\\)`),

		// That did not work? Maybe some tool uses [] for years. Who would do that?
		rx.I(`^(?<title>(?![(\[]).+?)?(?:(?:[-_\W](?<![)!]))*(?<year>(1(8|9)|20)\d{2}(?!p|i|\d+|\W\d+)))+(\W+|_|$)(?!\\)`),

		// As a last resort for movies that have ( or [ in their title.
		rx.I(`^(?<title>.+?)?(?:(?:[-_\W](?<![)\[!]))*(?<year>(1(8|9)|20)\d{2}(?!p|i|\d+|\]|\W\d+)))+(\W+|_|$)(?!\\)`),
	}

	reportMovieTitleFolderRegexes = []*rx.Regex{
		// When year comes first.
		rx.C(`^(?:(?:[-_\W](?<![)!]))*(?<year>(19|20)\d{2}(?!p|i|\d+|\W\d+)))+(\W+|_|$)(?<title>.+?)?$`),
	}

	movieRejectHashedReleasesRegexes = []*rx.Regex{
		// Generic match for md5 and mixed-case hashes.
		rx.C(`^[0-9a-zA-Z]{32}`),

		// Generic match for shorter lower-case hashes.
		rx.C(`^[a-z0-9]{24}$`),

		// Format seen on some NZBGeek releases
		// Be very strict with these coz they are very close to the valid 101 ep numbering.
		rx.C(`^[A-Z]{11}\d{3}$`),
		rx.C(`^[a-z]{12}\d{3}$`),

		// Backup filename (Unknown origins)
		rx.C(`^Backup_\d{5,}S\d{2}-\d{2}$`),

		// 123 - Started appearing December 2014
		rx.C(`^123$`),

		// abc - Started appearing January 2015
		rx.I(`^abc$`),

		// abc - Started appearing 2020
		rx.I(`^abc[-_. ]xyz`),

		// b00bs - Started appearing January 2015
		rx.I(`^b00bs$`),
	}

	// Regex to detect whether the title was reversed.
	movieReversedTitleRegex = rx.C(`(?:^|[-._ ])(p027|p0801)[-._ ]`)

	// Regex to split movie titles that contain `AKA`.
	alternativeTitleRegex = rx.I(`[ ]+(?:AKA|\/)[ ]+`)

	// Regex to unbracket alternative titles.
	bracketedAlternativeTitleRegex = rx.I(`(.*) \([ ]*AKA[ ]+(.*)\)`)

	normalizeAlternativeTitleRegex = rx.I(`[ ]+(?:A\.K\.A\.)[ ]+`)

	movieSimpleTitleRegex = rx.I(`(?:(480|540|576|720|1080|2160)[ip]|[xh][\W_]?26[456]|DD\W?5\W1|[<>?*]|848x480|1280x720|1920x1080|3840x2160|4096x2160|(8|10)b(it)?|10-bit)\s*?(?![a-b0-9])`)

	simpleReleaseTitleRegex = rx.I(`\s*(?:[<>?*|])`)

	movieMultiRegex = rx.I(`[_. ](?<multi>multi)[_. ]`)

	// Curator: fansub movie names Radarr can't parse because they have no
	// "(year)" and no CRC, or because stripping the resolution left "()".
	curatorMovieTitleRegexes = []*rx.Regex{
		// [Group]★junk★[Title][year][info]..., [Group][Native/Latin Title][1080P][BDRip]
		rx.I(`^\[(?<subgroup>[^\]]+)\](?:\s?★[^\[★]*★\s?)?\[(?<title>[^\]]*\p{L}[^\]]*)\](?:\[(?<year>(1(8|9)|20)\d{2})\])?(?!.*\[第?\d{1,4}(?:v\d{1,2})?(?:话|集|END)?\])(?:\[[^\]]*\])+$`),

		// [Group] Title [year] [info] ..., [Group] Title (1080p) [ABCD1234]
		rx.I(`^\[(?<subgroup>[^\]]+)\][-_. ]?(?<title>(?![(\[])[^\[\]]+?)\s*(?:\[(?<year>(1(8|9)|20)\d{2})\]\s*)?(?!.*\[第?\d{1,4}(?:v\d{1,2})?(?:话|集|END)?\])(?:\(\s*\)\s*)?(?:(?=\[).*?)?(?<hash>\[[0-9a-f]{8}\])?$`),
	}

	// fansubEpisodeRegex spots episode numbering in a fansub title, which a
	// curator pattern must not read as a movie: "Title - 01", "Title - 01-12",
	// "Title - 01~12", "Title - 01 END", "Title 01", "Title 01-12",
	// "Title (01-12)", "Title #01", Vol.1, S01, E01, EP01.
	fansubEpisodeRegex = rx.I(`(?:\s-\s\d{1,4}(?:v\d{1,2})?(?:\s?[-~～]\s?\d{1,4}(?:v\d{1,2})?)?(?:\s?END)?$|\s\d{2,4}(?:v\d{1,2})?(?:\s*\([^()]*\))?$|\s\d{1,4}\s?[-~～]\s?\d{1,4}$|\(\d{1,4}\s?[-~～]\s?\d{1,4}\)|#\d{1,4}\b|\bVol\.?\s?\d|\bS\d{1,2}(?:E\d{1,4})?\b|\bE\d{1,4}\b|\bEP?\s?\d{1,4}$)`)

	// fansubSeriesRegex spots a TV release anywhere in a fansub name, which a
	// curator pattern must not read as a movie either: a bracketed or
	// parenthesised episode or range ("[01-28TV全集]", "[TV 01-13+SP]",
	// "[01 END]", "(01-12)"; not a year, "[2016]"), a "[TV]" tag, 全集/合集 (complete collection),
	// 第N季/話/话/集 (season, episode), Vol.N, Season, "2nd Season", Batch and
	// "Complete Series".
	fansubSeriesRegex = rx.I(`[\[(]\s*(?!(?:1[89]|20)\d{2}[\])])(?:TV\s*)?第?\d{1,4}(?:v\d{1,2})?\s?(?:[-~～]\s?\d{1,4}|END\b|话|話|集|TV|全集|\+|\]|\))|\[TV\b|全集|合集|第[\d一二三四五六七八九十百千]+[季話话集期]|\bVol(?:ume)?\.?[ ._]?\d|\bSeasons?\b|\b\d{1,2}(?:st|nd|rd|th)[ ._-]Season\b|\bBatch\b|\bComplete[ ._-]Series\b`)
)

// acceptFansubMatch guards the curator fansub patterns: the title must not
// look like an episode or a quality tag, the name must not look like a TV
// episode, season or batch, and it must carry a CRC or a known quality, so
// arbitrary bracketed names and series releases don't parse as movies.
func acceptFansubMatch(m *rx.Match, releaseTitle string) bool {
	title := strings.TrimSpace(m.Group("title"))
	if title == "" || fansubEpisodeRegex.IsMatch(title) || fansubSeriesRegex.IsMatch(releaseTitle) {
		return false
	}
	if quality.ParseMovieName("["+title+"]").Quality.Key != quality.KeyUnknown {
		return false
	}
	if m.Group("hash") != "" {
		return true
	}
	return quality.ParseMovieName(releaseTitle).Quality.Key != quality.KeyUnknown
}

// ParseMovie parses a movie release name the way Radarr's ParseMovieTitle
// does: titles (with AKA alternatives), year, edition, release group, hash,
// IMDb/TMDb IDs, hardcoded subs, quality and languages. It reports false for
// junk (hashes, "password ... yEnc", names without letters or digits) and for
// names no pattern matches; a movie name needs a year unless it is a
// "[Group] Title [CRC32]" fansub name or a German/TrueFrench tracker name.
// Names over MaxNameLength characters aren't recognised either, nor names
// that keep the patterns busy past the parse time budget. It never panics.
func ParseMovie(title string) (*MovieInfo, bool) {
	return ParseMovieWith(title, defaultOptions)
}

// ParseMovieWith is ParseMovie with explicit options. Only opts.Folder is
// read: it marks title as a folder name, which may put the year first.
func ParseMovieWith(title string, opts Options) (*MovieInfo, bool) {
	info := parseMovieTitle(title, opts.Folder, opts.deadline)
	return info, info != nil
}

// ParseMoviePath parses a movie file path ("/movies/Title (2010)/file.mkv").
// It tries the file name (as a folder-style name), then the folder and file
// name together, then the folder name with the file's extension, so a renamed
// or obfuscated file still parses from its folder. Paths use "/". A file
// or folder name over MaxNameLength characters reports false.
func ParseMoviePath(path string) (*MovieInfo, bool) {
	dirName, fileName := splitPath(path)
	if tooLong(fileName) || tooLong(dirName) {
		return nil, false
	}
	deadline := newDeadline()

	result := parseMovieTitle(fileName, true, deadline)

	// Curator: the folder and file joined can be twice MaxNameLength;
	// parseMovieTitle refuses that rather than searching a name that long.
	if result == nil && dirName != "" {
		result = parseMovieTitle(dirName+" "+fileName, false, deadline)
	}

	if result == nil && dirName != "" {
		result = parseMovieTitle(dirName+dotnetExtension(fileName), false, deadline)
	}

	return result, result != nil
}

// dotnetExtension is .NET's Path.GetExtension for a file name: from the last
// "." to the end, or "" when there is none or it is the last character.
func dotnetExtension(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 || i == len(name)-1 {
		return ""
	}
	return name[i:]
}

// IsHashedMovieReleaseName is IsHashedReleaseName with Radarr's shorter list
// of junk names (it lacks Sonarr's "170424_26" and mixed-case patterns).
func IsHashedMovieReleaseName(name string) bool {
	for _, re := range movieRejectHashedReleasesRegexes {
		if re.IsMatch(name) {
			return true
		}
	}
	return false
}

func validateMovieBeforeParsing(title string) bool {
	lower := strings.ToLower(title)
	if strings.Contains(lower, "password") && strings.Contains(lower, "yenc") {
		return false
	}

	if !strings.ContainsFunc(title, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return false
	}

	return !IsHashedMovieReleaseName(RemoveMovieFileExtension(title))
}

// unreverseMovie turns a reversed name ("p0801.eltiT.eivoM") around, keeping
// the file extension in place.
func unreverseMovie(title string) string {
	if !movieReversedTitleRegex.IsMatch(title) {
		return title
	}
	// Curator: Radarr formats the reversed char[] with string interpolation,
	// which yields "System.Char[]", so reversed names never parse there.
	without := []rune(RemoveMovieFileExtension(title))
	all := []rune(title)
	for i, j := 0, len(without)-1; i < j; i, j = i+1, j-1 {
		without[i], without[j] = without[j], without[i]
	}
	return string(without) + string(all[len(without):])
}

// cleanMovieReleaseTitle drops the file extension and the "-" and "_" around
// a name and turns 【】 into [].
func cleanMovieReleaseTitle(title string) string {
	title = strings.Trim(RemoveMovieFileExtension(title), "-_")
	return strings.NewReplacer("【", "[", "】", "]").Replace(title)
}

// parseMovieTitle parses one name. A zero deadline starts a new parse
// budget.
func parseMovieTitle(title string, isDir bool, deadline time.Time) *MovieInfo {
	originalTitle := title

	if tooLong(title) || !validateMovieBeforeParsing(title) {
		return nil
	}
	if deadline.IsZero() {
		deadline = newDeadline()
	}

	title = unreverseMovie(title)

	// Curator: provider ID tags are read first, then left out of everything
	// but ReleaseTitle, so "{tmdb-2012}" isn't read as part of the title or
	// as a year.
	taggedTitle := cleanMovieReleaseTitle(title)
	imdbID, tmdbID := ParseImdbID(title), ParseTmdbID(title)
	if bare := StripIDs(title); bare != title {
		if !validateMovieBeforeParsing(bare) {
			return nil
		}
		title = bare
	}

	releaseTitle := cleanMovieReleaseTitle(title)

	simpleTitle := movieSimpleTitleRegex.Replace(releaseTitle, "")

	// TODO: Quick fix stripping [url] - prefixes.
	simpleTitle = websitePrefix.Replace(simpleTitle)
	simpleTitle = websitePostfix.Replace(simpleTitle)

	simpleTitle = cleanTorrentSuffix.Replace(simpleTitle)

	simpleTitle = cleanQualityBracketsRegex.ReplaceFunc(simpleTitle, func(m *rx.Match) string {
		if quality.ParseMovieName(m.String()).Quality.Key != quality.KeyUnknown {
			return ""
		}
		return m.String()
	})

	regexes := append([]*rx.Regex(nil), reportMovieTitleRegexes...)
	if isDir {
		regexes = append(regexes, reportMovieTitleFolderRegexes...)
	}
	// Curator: fansub names without a year in parentheses, tried only when
	// every Radarr pattern has failed.
	curatorFrom := len(regexes)
	regexes = append(regexes, curatorMovieTitleRegexes...)

	for i, re := range regexes {
		if expired(deadline) {
			return nil
		}
		matches := re.Matches(simpleTitle)
		if len(matches) == 0 {
			continue
		}

		if i >= curatorFrom && !acceptFansubMatch(matches[0], releaseTitle) {
			continue
		}

		result := parseMovieMatchCollection(matches)
		if result == nil {
			continue
		}

		m0 := matches[0]
		simpleReleaseTitle := simpleReleaseTitleRegex.Replace(releaseTitle, "")

		// The title group always took part here (parseMovieMatchCollection
		// returns nil otherwise). Its offsets are in simpleTitle but are
		// applied to simpleReleaseTitle, as Radarr does; when they don't fit
		// Radarr throws and the whole parse fails.
		replace := m0.Group("title")
		if strings.TrimSpace(replace) != "" {
			span, _ := m0.GroupSpan("title")
			runes := []rune(simpleReleaseTitle)
			if span.End() > len(runes) {
				return nil
			}
			placeholder := "A Movie"
			if strings.Contains(replace, ".") {
				placeholder = "A.Movie"
			}
			simpleReleaseTitle = string(runes[:span.Index]) + placeholder + string(runes[span.End():])
		}

		result.ReleaseGroup = parseMovieReleaseGroup(simpleReleaseTitle)

		if sub := m0.Group("subgroup"); m0.Has("subgroup") && strings.TrimSpace(sub) != "" {
			result.ReleaseGroup = sub
		}

		result.HardcodedSubs = ParseHardcodedSubs(title)

		languageTitle := simpleReleaseTitle
		if strings.TrimSpace(result.ReleaseGroup) != "" {
			languageTitle = strings.ReplaceAll(simpleReleaseTitle, result.ReleaseGroup, "RlsGrp")
		}
		result.Languages = language.ParseMovie(languageTitle)

		result.Quality = quality.ParseMovie(title)

		if strings.TrimSpace(result.Edition) == "" {
			result.Edition = ParseEdition(simpleReleaseTitle)
		}

		result.ReleaseHash = movieReleaseHash(m0)

		result.OriginalTitle = originalTitle
		result.ReleaseTitle = taggedTitle
		result.SimpleReleaseTitle = simpleReleaseTitle

		result.ImdbID = imdbID
		result.TmdbID = tmdbID

		return result
	}

	return nil
}

// ParseImdbID returns the first IMDb ID tagged in a name ("tt" plus at least
// seven digits), or "". ExtractIDs returns all of them.
func ParseImdbID(title string) string { return firstID(title, ProviderIMDb) }

// ParseTmdbID returns the first TMDb ID tagged in a name, or 0.
func ParseTmdbID(title string) int {
	id, _ := strconv.Atoi(firstID(title, ProviderTMDB))
	return id
}

func firstID(title string, p IDProvider) string {
	ids, _ := ExtractIDs(title)
	for _, id := range ids {
		if id.Provider == p {
			return id.Value
		}
	}
	return ""
}

// ParseEdition returns the edition named after the start of a name
// ("Directors Cut", "Extended", "50th Anniversary Edition") with dots turned
// into spaces, or "". Radarr passes the simplified release title so the
// movie title itself isn't read as an edition.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func ParseEdition(title string) string {
	if m := reportEditionRegex.Match(title); m != nil {
		if e := m.Group("edition"); strings.TrimSpace(e) != "" {
			return strings.ReplaceAll(e, ".", " ")
		}
	}
	return ""
}

// ParseHardcodedSubs returns the last hardcoded-subtitles tag in a name: the
// tag itself for "KORSUB", "NLSUBS" and the like, "Generic Hardcoded Subs" for
// a bare HC or SUBBED, or "". SOFTSUBS, MULTISUBS and HORRIBLESUBS don't
// count.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func ParseHardcodedSubs(title string) string {
	ms := hardcodedSubsRegex.Matches(title)
	if len(ms) == 0 {
		return ""
	}
	m := ms[len(ms)-1]
	switch {
	case m.Has("hcsub"):
		return m.Group("hcsub")
	case m.Has("hc"):
		return "Generic Hardcoded Subs"
	}
	return ""
}

// HasMultipleMovieLanguages reports whether a movie name is tagged MULTi
// (Radarr's narrower test: "multi" between "_", "." or " ").
func HasMultipleMovieLanguages(title string) bool {
	return movieMultiRegex.IsMatch(title)
}

// SimplifyMovieReleaseTitle removes "<>?*|" (and spaces before them) from a
// name, which is what Radarr's custom formats match when it has no parse.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func SimplifyMovieReleaseTitle(title string) string {
	return simpleReleaseTitleRegex.Replace(title, "")
}

func movieReleaseHash(m *rx.Match) string {
	if !m.Has("hash") {
		return ""
	}
	h := strings.Trim(m.Group("hash"), "[]")
	if h == "1280x720" {
		return ""
	}
	return h
}

func parseMovieMatchCollection(matches []*rx.Match) *MovieInfo {
	m0 := matches[0]
	if !m0.Has("title") || m0.Group("title") == "(" {
		return nil
	}

	movieName := strings.ReplaceAll(m0.Group("title"), "_", " ")
	movieName = normalizeAlternativeTitleRegex.Replace(movieName, " AKA ")
	movieName = strings.Trim(requestInfoRegex.Replace(movieName, ""), " ")

	parts := strings.Split(movieName, ".")
	var b strings.Builder
	previousAcronym := false
	for n, part := range parts {
		nextPart := ""
		if len(parts) >= n+2 {
			nextPart = parts[n+1]
		}
		lower := strings.ToLower(part)
		switch {
		case utf8.RuneCountInString(part) == 1 && lower != "a" && !isDigitString(part) &&
			(previousAcronym || n < len(parts)-1) &&
			(previousAcronym || utf8.RuneCountInString(nextPart) != 1 || !isDigitString(nextPart)):
			b.WriteString(part + ".")
			previousAcronym = true
		case lower == "a" && (previousAcronym || utf8.RuneCountInString(nextPart) == 1):
			b.WriteString(part + ".")
			previousAcronym = true
		case lower == "dr":
			b.WriteString(part + ".")
			previousAcronym = true
		default:
			if previousAcronym {
				b.WriteString(" ")
				previousAcronym = false
			}
			b.WriteString(part + " ")
		}
	}
	movieName = strings.Trim(b.String(), " ")

	// Curator: "Title (a.k.a. Other)" and dotted "Title.a.k.a.Other" become
	// "Title (AKA Other)" / "Title AKA Other" so the alternative is split off.
	movieName = curatorAkaRegex.Replace(movieName, "${open}AKA ")

	year, err := strconv.ParseInt(strings.TrimSpace(m0.Group("year")), 10, 32)
	if err != nil {
		year = 0
	}

	result := &MovieInfo{Year: int(year)}

	if m0.Has("edition") {
		result.Edition = strings.ReplaceAll(m0.Group("edition"), ".", " ")
	}

	titles := []string{movieName}

	// Delete parentheses of the form (aka ...).
	unbracketed := bracketedAlternativeTitleRegex.Replace(movieName, "$1 AKA $2")

	// Split by AKA and filter out empty and duplicate names.
	for _, alt := range alternativeTitleRegex.Split(unbracketed) {
		if strings.TrimSpace(alt) != "" && alt != movieName {
			titles = append(titles, alt)
		}
	}
	// Curator: also list each part of a mixed-script title ("君の名は。 Your
	// Name") and a trailing parenthesised alternative ("Title (Alt Title)"),
	// so the title lookup can match the Latin or the native name.
	result.MovieTitles = addSplitTitles(titles)

	return result
}

var (
	// The alternative needs a lower-case or non-Latin letter, so codes such
	// as "(ZH)" or "(US)" aren't read as titles.
	trailingAltTitleRegex = rx.C(`^(?<main>.*\p{L}.*?)\s+\(\s*(?<alt>[^()]*\p{L}[^()]*?)\s*\)$`)
	akaPrefixRegex        = rx.I(`^aka\s`)
	curatorAkaRegex       = rx.I(`(?<open>\(|(?<=\S) )\s*a[. ]k[. ]a\.?\s+`)
)

// addSplitTitles appends, after Radarr's titles, the parts of each title
// that mixes scripts and the parts of a title ending in "(Alt Title)",
// skipping any already listed.
func addSplitTitles(titles []string) []string {
	out := titles
	add := func(t string) {
		t = strings.Trim(t, " -/|:")
		if strings.TrimSpace(t) != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, t := range titles {
		if alternativeTitleRegex.IsMatch(t) {
			continue // already split by Radarr's AKA / " / " rule
		}
		if native, latin, ok := splitScripts(t); ok {
			add(native)
			add(latin)
		}
		if m := trailingAltTitleRegex.Match(t); m != nil && isAltTitle(m.Group("alt")) {
			add(m.Group("main"))
			add(m.Group("alt"))
		}
	}
	return out
}

// isAltTitle reports whether a trailing "(...)" reads as a title: not
// "aka ..." (Radarr splits that itself) and with a lower-case or non-Latin
// letter, so codes such as "(ZH)" or "(US)" are not titles.
func isAltTitle(alt string) bool {
	if akaPrefixRegex.IsMatch(alt) {
		return false
	}
	return strings.ContainsFunc(alt, func(r rune) bool {
		return unicode.IsLower(r) || (unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r))
	})
}

// scriptClass classifies a word: 0 no letters, 1 Latin letters only,
// 2 contains a letter of another script (CJK, Hangul, Cyrillic, ...).
func scriptClass(word string) int {
	class := 0
	for _, r := range word {
		switch {
		case !unicode.IsLetter(r):
		case unicode.Is(unicode.Latin, r):
			if class == 0 {
				class = 1
			}
		default:
			return 2
		}
	}
	return class
}

// splitScripts splits a title made of one run of non-Latin words and one run
// of Latin words, in either order ("君の名は。 Your Name", "기생충/Parasite",
// "鈴芽之旅 - Suzume no Tojimari"), into the two runs. Words are separated
// by spaces and "/". Titles in one script, or switching more than once, are
// not split.
func splitScripts(title string) (native, latin string, ok bool) {
	rs := []rune(title)
	type word struct{ start, end, class int }
	var words []word
	for i := 0; i < len(rs); {
		if rs[i] == ' ' || rs[i] == '/' {
			i++
			continue
		}
		j := i
		for j < len(rs) && rs[j] != ' ' && rs[j] != '/' {
			j++
		}
		words = append(words, word{i, j, scriptClass(string(rs[i:j]))})
		i = j
	}
	boundary, prev := -1, 0
	for k, w := range words {
		if w.class == 0 {
			continue
		}
		if prev != 0 && w.class != prev {
			if boundary >= 0 {
				return "", "", false
			}
			boundary = k
		}
		prev = w.class
	}
	if boundary < 0 {
		return "", "", false
	}
	first := string(rs[:words[boundary].start])
	second := string(rs[words[boundary].start:])
	if prev == 1 {
		return first, second, true
	}
	return second, first, true
}

// isDigitString reports whether s is a single ASCII digit, the only
// one-character string .NET's int.TryParse accepts.
func isDigitString(s string) bool {
	return len(s) == 1 && s[0] >= '0' && s[0] <= '9'
}
