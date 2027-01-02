// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/Parser.cs. Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: extra patterns, marked "Curator:" (single-digit anime
// absolute ranges, "Seasons 1-5", "(Seasons 1-6)", "第01話" numbering,
// 4-digit tilde ranges, SP01/NCED01/NCOP/Recap specials), the CRC32 hash on
// 4-digit absolute names; native titles removed by the pre-substitutions, or
// written next to the Latin title, go to AllTitles (anime_titles.go); a
// bracketed title isn't taken as the release group; quality and language parsing are left to the integrator
// (marked "integration: quality/languages"); the bracketed-quality cleanup
// and the scene check take the quality test as an Options hook; "now" for the
// future air-date limit is an option; numbers in other scripts are converted
// digit by digit without NFKC normalisation; paths are split on "/" only
// (container paths); errors are results, not exceptions, and nothing is logged.
// Untrusted input is bounded: names over MaxNameLength are refused by every
// full parse, a parse stops when its time budget is spent (limits.go), ranges
// over 1000 episodes or 100 seasons are refused, and patterns that
// backtracked badly on crafted names are rewritten with the same results
// (atomic "[SubGroup]" and separator runs, the "(?<!\d+\W+)e" lookbehind
// checked after the "e"; marked "Curator: linear"); "第N話" names that also
// carry SxxEyy, or whose only bracket is the group, are left to the other
// patterns; " - " between two numbers isn't a single-digit range and
// 19xx~20xx year ranges aren't absolute ranges.

package parser

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/parser/rx"
)

// Options carries what the episode parser needs from outside the package.
// The zero value is valid: no quality hooks and the real clock.
type Options struct {
	// QualityName reports whether a bracketed tag at the end of a name, such
	// as "[HDTV]", names a known quality (Sonarr:
	// QualityParser.ParseQualityName(tag).Quality != Unknown). Such a tag is
	// removed before matching. Nil keeps every tag.
	// integration: quality
	QualityName func(tag string) bool

	// HasQuality reports whether a full release name has a known quality
	// (Sonarr: QualityParser.ParseQuality(name).Quality != Unknown). Only
	// IsSceneTitle uses it; nil means "unknown".
	// integration: quality
	HasQuality func(name string) bool

	// Now is the current time for the "air date at most 14 days ahead"
	// check; zero means time.Now().
	Now time.Time

	// Folder marks the name as a folder name, so the movie parser also tries
	// the year-first folder layout "(1995) Movie Name" (Radarr's isDir).
	// Only ParseMovieWith reads it; the movie parser takes quality from the
	// quality package and ignores QualityName, HasQuality and Now.
	Folder bool

	// deadline ends the pattern search (parseBudget); zero means one is
	// started by the parse call. A path parse shares one across its tries.
	deadline *parseDeadline
}

// defaultOptions are used by the functions without an Options argument.
// The quality hooks follow Sonarr's QualityParser.
var defaultOptions = Options{
	QualityName: func(tag string) bool {
		return quality.ParseSeriesName(tag).Quality.Key != quality.KeyUnknown
	},
	HasQuality: func(name string) bool {
		return quality.ParseSeries(name).Quality.Key != quality.KeyUnknown
	},
}

// Curator: linear. Many patterns start "\[(?<subgroup>.+?)\]" and continue with
// an unrestricted "(?<title>.+?)". When the first "]" fails, a later "]" can't
// succeed either (the title would have matched the same text), so the
// subgroup is atomic: "(?>\[(?<subgroup>.+?)\])". Where a "\s" separator may
// follow, a later "]" directly before a line break is still tried, which is
// the one case the atomic group would lose. This turns cubic searches on
// names like "[a] ]]]]..." into quadratic ones without changing any result.
var reportTitleRegexes = []*rx.Regex{
	// Anime - Absolute Episode Number + Title + Season+Episode (disabled upstream:
	// "This currently breaks series that start with numbers")

	// Daily episode with year in series title and air time after date (Plex DVR format)
	rx.I(`^^(?<title>.+?\((?<titleyear>\d{4})\))[-_. ]+(?<airyear>19[4-9]\d|20\d\d)(?<sep>[-_]?)(?<airmonth>0\d|1[0-2])\k<sep>(?<airday>[0-2]\d|3[01])[-_. ]\d{2}[-_. ]\d{2}[-_. ]\d{2}`),
	// Daily episodes without title (2018-10-12, 20181012) (Strict pattern to avoid false matches)
	rx.I(`^(?<airyear>19[6-9]\d|20\d\d)(?<sep>[-_]?)(?<airmonth>0\d|1[0-2])\k<sep>(?<airday>[0-2]\d|3[01])(?!\d)`),
	// Multi-Part episodes without a title (S01E05.S01E06)
	rx.I(`^(?:\W*S(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:e{1,2}(?<episode>\d{1,3}(?!\d+)))+){2,}`),
	// Multi-Part episodes without a title (1x05.1x06)
	rx.I(`^(?:\W*(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:x{1,2}(?<episode>\d{1,3}(?!\d+)))+){2,}`),
	// Episodes without a title, Multi (S01E04E05, 1x04x05, etc)
	rx.I(`^(?:S?(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:(?:[-_]|[ex]){1,2}(?<episode>\d{2,3}(?!\d+))){2,})`),
	// Split episodes (S01E05a, S01E05b, etc)
	rx.I(`^(?<title>.+?)(?:S?(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:(?:[-_ ]?[ex])(?<episode>\d{2,3}(?!\d+))(?<splitepisode>[a-d])(?:[ _.])))`),
	// Episodes without a title, Single (S01E05, 1x05)
	rx.I(`^(?:S?(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:(?:[-_ ]?[ex])(?<episode>\d{2,3}(?!\d+))))`),
	// Curator: Anime - [SubGroup] Title - single-digit absolute range ([Group] Title - 1-12,
	// 1~13, 1 ~ 13). Upstream reads "Title - 1" and episode 12. " - " between the numbers
	// ("Title - 2 - 05") is a title ending in a number, not a range.
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?) - (?<absoluteepisode>(?<!\d)[1-9])(?:-|\s?~\s?)(?<absoluteepisode>\d{1,3}(?![\d.]|-\d))(?:[-_. ]|$)`),
	// Curator: Japanese/Chinese episode numbers "第01話" left after the pre-substitutions
	// ("[Group] 薬屋のひとりごと 第13話 (...)", "【推しの子】 第11話", "[Group][名侦探柯南][第1132集 ...]").
	// Upstream reads a season pack titled "Title 第13話", or nothing. Names that also carry
	// SxxEyy are left to the standard patterns; parseTitle skips a match whose title is a
	// leading [Group] (curatorNativeEpisodeRegex).
	curatorNativeEpisodeRegex,
	// Curator: 4-digit absolute range with a tilde ("[Group] Title - 1100~1150"). Upstream reads 1100 only.
	// A year range ("2019~2020", "(2019~2020)") isn't one.
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)(?<title>.+?)[-_. ]+?\(?(?!(?:19|20)\d{2}\s?~\s?(?:19|20)\d{2}(?!\d))(?<absoluteepisode>\d{3,4}(?!\d+))\s?~\s?(?<absoluteepisode>\d{4}(?!\d+))\)?`),
	// Curator: multi-season pack in brackets, "[Group] Title (Seasons 1-6)", "(Season 01-04 + Movies)".
	// Upstream reads "Title (Seasons" with season 1 episode 6, or absolute episodes 1-4.
	rx.I(`^(?:\[(?<subgroup>[^\]]+)\][-_. ]?)?(?<title>.+?)[-_. ]+\(Seasons?[-_. ](?<season>(?<!\d+)\d{1,2}(?!\d+))(?:-|[-_. ]to[-_. ])(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:[-_. ]\+[^)]*)?\)`),

	// Anime - [SubGroup] Title Absolute (Season+Episode)
	rx.I(`^(?:(?:(?>\[(?<subgroup>.+?)\])|\[(?<subgroup>.+?)\](?=\n))(?:_|-|\s|\.)?)(?<title>.+?)[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+))(?:[-_. ])+\((?:S(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:[ex]|\W[ex]){1,2}(?<episode>\d{2}(?!\d+))))(?:v\d+)?(?:\)(?!\d+)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - [SubGroup] Title Absolute - Season+Episode
	rx.I(`^(?:(?:(?>\[(?<subgroup>.+?)\])|\[(?<subgroup>.+?)\](?=\n))(?:_|-|\s|\.)?)(?<title>.+?)[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+))(?:[-_. ](?<![()\[!]))+(?:S(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:[ex]|\W[ex]){1,2}(?<episode>\d{2}(?!\d+))))(?:v\d+)?(?:[_. ](?!\d+)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])$`),
	// Anime - [SubGroup] Title Season+Episode
	rx.I(`^(?:(?:(?>\[(?<subgroup>.+?)\])|\[(?<subgroup>.+?)\](?=\n))(?:_|-|\s|\.)?)(?<title>.+?)(?:[-_\W](?<![()\[!]))+(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:[ex]|\W[ex]){1,2}(?<episode>\d{2}(?!\d+)))+)(?:v\d+)?(?:[_. ](?!\d+)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - [SubGroup] Title Episode Absolute Episode Number ([SubGroup] Series Title Episode 01)
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)(?<title>.+?)[-_. ]+?(?:Episode)(?:[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+)))+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - [SubGroup] Title Absolute Episode Number + Season+Episode
	rx.I(`^(?:(?:(?>\[(?<subgroup>.+?)\])|\[(?<subgroup>.+?)\](?=\n))(?:_|-|\s|\.)?)(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+(?<absoluteepisode>\d{2,3}(\.\d{1,2})?))+(?:_|-|\s|\.)+(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:\-|[ex]|\W[ex]){1,2}(?<episode>\d{2}(?!\d+)))+).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.)`),
	// Anime - [SubGroup] Title Multi-episode + optional Absolute Episode Number
	rx.I(`^(?:(?:(?>\[(?<subgroup>.+?)\])|\[(?<subgroup>.+?)\](?=\n))(?:_|-|\s|\.)?)(?<title>.+?)(?:[-_\W](?<![()\[!]))+(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:\-|[ex]|\W[ex]){1,2}(?<episode>\d{2}(?!\d+))){2,})(?:(?:_|-|\s|\.)+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+|\-[a-z])))*.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - [SubGroup] Title Single episode + Absolute Episode Number
	rx.I(`^(?:(?:(?>\[(?<subgroup>.+?)\])|\[(?<subgroup>.+?)\](?=\n))(?:_|-|\s|\.)?)(?<title>.+?)(?:[-_\W](?<![()\[!]))+(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:\-|[ex]|\W[ex]){1,2}(?<episode>\d{2}(?!\d+))))(?:(?:_|-|\s|\.)+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+|\-[a-z])))+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - [SubGroup] Title with trailing number Absolute Episode Number - Batch separated with tilde
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?[^-]+?)(?:(?<![-_. ]|\b[0]\d+) - )[-_. ]?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+))\s?~\s?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+))(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title with season number in brackets Absolute Episode Number
	rx.I(`^\[(?<subgroup>.+?)\][-_. ]?(?<title>[^-]+?)[_. ]+?\(Season[_. ](?<season>\d+)\)[-_. ]+?(?:[-_. ]?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+)))+(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title with trailing 3-digit number and sub title - Absolute Episode Number
	rx.I(`^\[(?<subgroup>[^\]]+?)\][-_. ]?(?<title>[^]]+?)(?:[-_. ]{3}?(?<absoluteepisode>\d{2}(\.\d{1,2})?(?!-?\d+|-[a-z]+)))+(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Multi-season pack
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)[-_. ]+S(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:(?:-S?|[-_. ]{1,3}S)(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))){1,}`),
	// Anime - [SubGroup] Partial season pack
	// Curator: linear, as the mini-series pattern (atomic \W runs, e(?<!\d\W+e)).
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)(?:(?>\W+)S(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?>\W+)(?:(?:(?:Part|Vol)\W?|e(?<!\d\W+e)|p)(?<seasonpart>\d{1,2}(?!\d+)))+)`),
	// Anime - [SubGroup] Title with trailing number Absolute Episode Number
	rx.I(`^\[(?<subgroup>.+?)\][-_. ]?(?<title>[^-]+?)(?:(?<![-_. ]|\b[0]\d+) - )(?:[-_. ]?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+)))+(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title with trailing number S## (Full season)
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)[-_. ]+(?:S(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?![ex]?\d+))).+?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title with trailing number Absolute Episode Number
	rx.I(`^\[(?<subgroup>.+?)\][-_. ]?(?<title>[^-]+?)(?:(?<![-_. ]|\b[0]\d+)[_ ]+)(?:[-_. ]?(?<absoluteepisode>\d{3}(\.\d{1,2})?(?!\d+|-[a-z]+)))+(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title - Absolute Episode Number
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)(?:(?<!\b[0]\d+))(?:[. ]-[. ](?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+|[-])))+(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title Absolute Episode Number - Absolute Episode Number (batches without full separator between title and absolute episode numbers)
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)(?:(?<!\b[0]\d+))(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+|[-]))[. ]-[. ](?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+|[-]))(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Anime - [SubGroup] Title (Season only)
	rx.I(`^(?:\[(?<subgroup>.+?)\][-_. ])?(?<title>.+?)[-_. ]+?[\[(](?:S|Season|Saison|Series|Stagione|Sezon)[-_. ]?(?<season>\d{1,2}(?![-_. ]?\d+))(?:[-_. )\]]|$)+(?<extras>EXTRAS|SUBPACK)?(?!\\)`),
	// Anime - [SubGroup] Title Absolute Episode Number
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)[-_. ]+\(?(?:[-_. ]?#?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+|-[a-z]+)))+\)?(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Multi-episode Repeated (S01E05 - S01E06)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:(?:e|[-_. ]e){1,2}(?<episode>\d{1,3}(?!\d+)))+){2,}`),
	// Multi-episode Repeated (1x05 - 1x06)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:x{1,2}(?<episode>\d{1,3}(?!\d+)))+){2,}`),
	// Single episodes with a title (S01E05, 1x05, etc) followed by ".5 [SP]"
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+|(?:[ex]|\W[ex]|_|-){1,2}\d+))(?<special>\.5[ .]\[SP\]))`),
	// Single episodes with a title (S01E05, 1x05, etc) and trailing info in slashes
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+|(?:[ex]|\W[ex]|_|-){1,2}\d+))).+?(?:\[.+?\])(?!\\)`),
	// Anime - Title Season EpisodeNumber + Absolute Episode Number [SubGroup]
	rx.I(`^(?<title>.+?)(?:[-_\W](?<![()\[!]))+(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:[ex]|\W[ex]|-){1,2}(?<episode>(?<!\d+)\d{2}(?!\d+)))+)[-_. (]+?(?:[-_. ]?(?<absoluteepisode>(?<!\d+)\d{3}(\.\d{1,2})?(?!\d+|[pi])))+.+?\[(?<subgroup>.+?)\](?:$|\.mkv)`),
	// Multi-Episode with a title (S01E05E06, S01E05-06, S01E05 E06, etc) and trailing info in slashes
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+)))+).+?(?:\[.+?\])(?!\\)`),
	// Anime - Title Absolute Episode Number [SubGroup] [Hash]? (Series Title Episode 99-100 [RlsGroup] [ABCD1234])
	rx.I(`^(?<title>.+?)[-_. ]Episode(?:[-_. ]+(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+)))+(?:.+?)\[(?<subgroup>.+?)\].*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title Absolute Episode Number [SubGroup] [Hash]
	rx.I(`^(?<title>.+?)(?:(?:_|-|\s|\.)+(?<absoluteepisode>\d{3}(\.\d{1,2})(?!\d+)))+(?:.+?)\[(?<subgroup>.+?)\].*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title Absolute Episode Number (Year) [SubGroup]
	rx.I(`^(?<title>.+?)[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2}(?!\d+))[-_. ](\(\d{4}\))[-_. ]\[(?<subgroup>.+?)\]`),
	// Anime - Title with trailing number, Absolute Episode Number and hash
	rx.I(`^(?<title>[^-]+?)(?:(?<![-_. ]|\b[0]\d+) - )(?:[-_. ]?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+)))+(?:[-_. ]+(?<special>special|ova|ovd))?.*?(?<hash>[(\[][0-9A-F]{8}[)\]])(?:$|\.mkv)`),
	// Anime - Title Absolute Episode Number [Hash]
	rx.I(`^(?<title>.+?)(?:(?:_|-|\s|\.)+(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+)))+(?:[-_. ]+(?<special>special|ova|ovd))?[-_. ]+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])$`),
	// Episodes with airdate AND season/episode number, capture season/episode only
	rx.I(`^(?<title>.+?)?\W*(?<airdate>\d{4}\W+[0-1][0-9]\W+[0-3][0-9])(?!\W+[0-3][0-9])[-_. ](?:s?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+)))(?:[ex](?<episode>(?<!\d+)(?:\d{1,3})(?!\d+)))`),
	// Episodes with airdate AND season/episode number
	rx.I(`^(?<title>.+?)?\W*(?<airyear>\d{4})\W+(?<airmonth>[0-1][0-9])\W+(?<airday>[0-3][0-9])(?!\W+[0-3][0-9]).+?(?:s?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+)))(?:[ex](?<episode>(?<!\d+)(?:\d{1,3})(?!\d+)))`),
	// Episodes with absolute episode number AND airdate (TJET Wrestling)
	rx.I(`^(?<title>.+?)?[-_. ](?:e\d{2,3}(?!\d+))[-_. ](?<airyear>\d{4})\W+(?<airmonth>[0-1][0-9])\W+(?<airday>[0-3][0-9])(?!\W+[0-3][0-9]).+?(?:\[[a-z]+\])`),
	// Single or multi episode releases with multiple titles, then season and episode numbers after the last title. (Title1 / Title2 / ... / S1E1-2 of 6)
	rx.I(`^((?<title>.*?)[ ._]\/[ ._])+\(?S(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:\W|_)?E?[ ._]?(?<episode>(?<!\d+)\d{1,2}(?!\d+))(?:-(?<episode>(?<!\d+)\d{1,2}(?!\d+)))?(?:[ ._]of[ ._](?<episodecount>\d{1,2}))?\)?[ ._][\(\[]`),
	// Multi-episode with title (S01E99-100, S01E05-06)
	rx.I(`^(?<title>.+?)(?:[-_\W](?<![()\[!]))+S(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))E(?<episode>\d{2,3}(?!\d+))(?:-(?<episode>\d{2,3}(?!\d+)))+(?:[-_. ]|$)`),
	// Multi-episode with title (S01E05-06, S01E05-6)
	rx.I(`^(?<title>.+?)(?:[-_\W](?<![()\[!]))+S(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))E(?<episode>\d{1,2}(?!\d+))(?:-(?<episode>\d{1,2}(?!\d+)))+(?:[-_. ]|$)`),
	// Episodes with a Chinese title and English title, Single episodes (S01E05, 1x05, etc) & Multi-episode (S01E05E06, S01E05-06, S01E05 E06, etc)
	rx.I(`^(?<title>[\u4E00-\u9FCC]+)[_. ](?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:[ex]|\W[ex]){1,2}(?<episode>\d{2,3}(?!\d+))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+)))*)(?:[-_. ]|$)`),
	// Episodes with a title, Single episodes (S01E05, 1x05, etc) & Multi-episode (S01E05E06, S01E05-06, S01E05 E06, etc)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:[ex]|\W[ex]){1,2}(?<episode>\d{2,3}(?!\d+))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+)))*)(?:[-_. ]|$)`),
	// Episodes with a title, 4 digit season number, Single episodes (S2016E05, etc) & Multi-episode (S2016E05E06, S2016E05-06, S2016E05 E06, etc)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S(?<season>(?<!\d+)(?:\d{4})(?!\d+))(?:e|\We|_){1,2}(?<episode>\d{2,4}(?!\d+))(?:(?:\-|e|\We|_){1,2}(?<episode>\d{2,3}(?!\d+)))*)\W?(?!\\)`),
	// Episodes with a title, 4 digit season number, Single episodes (2016x05, etc) & Multi-episode (2016x05x06, 2016x05-06, 2016x05 x06, etc)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+(?<season>(?<!\d+)(?:\d{4})(?!\d+))(?:x|\Wx){1,2}(?<episode>\d{2,4}(?!\d+))(?:(?:\-|x|\Wx|_){1,2}(?<episode>\d{2,3}(?!\d+)))*)\W?(?!\\)`),
	// Episodes with a title, Single episodes (s01.05)
	rx.I(`^(?<title>.+?)(?:[-_\W](?<![()\[!]))+S(?<season>(?<!\d+)(?:\d{2})(?!\d+))(?:\.)(?<episode>\d{2,3}(?!\d+))(?:[-_. ]|$)`),
	// Curator: Multi-season pack written "Seasons 1-5" / "Seasons 1 to 5".
	// Upstream reads "Seasons.1-5" as S01E05 with "Seasons" in the title.
	rx.I(`^(?<title>.+?)[-_. ]+Seasons[-_. ](?<season>(?<!\d+)\d{1,2}(?!\d+))(?:-|[-_. ]to[-_. ])(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:[-_. ]|$)`),

	// Multi-season pack
	rx.I(`^(?<title>.+?)(Complete Series)?[-_. ]+(?:S|(?:Season|Saison|Series|Stagione)[_. ])(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:(?:[-_. ]{1}|[-_. ]{3})(?:S|(?:Season|Saison|Series|Stagione)[_. ])?(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))){1,}`),
	// Partial season pack
	// Curator: linear, as the mini-series pattern below (atomic \W runs, e(?<!\d\W+e)).
	rx.I(`^(?<title>.+?)(?:(?>\W+)S(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?>\W+)(?:(?:(?:Part|Vol)\W?|e(?<!\d\W+e)|p)(?<seasonpart>\d{1,2}(?!\d+)))+)`),
	// Anime - 4 digit absolute episode number in batch (1017-1088) or 1017-1088
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)(?<title>.+?)[-_. ]+?\(?(?<absoluteepisode>\d{4}(\.\d{1,2})?(?!\d+))[-](?<absoluteepisode>\d{4}(\.\d{1,2})?(?!\d+))\)?`),
	// Anime - 4 digit absolute episode number
	// Curator: also reads the CRC32 hash ("[Group] One Piece - 1100 (1080p) [07B0A9D4]"); upstream drops it.
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)(?<title>.+?)[-_. ]+?(?<absoluteepisode>\d{4}(\.\d{1,2})?(?!\d+)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Mini-Series, treated as season 1, multi episodes are labelled as E1-E2
	rx.I(`^(?<title>.+?)(?:[-._ ][e])(?<episode>\d{2,3}(?!\d+))(?:(?:\-?[e])(?<episode>\d{2,3}(?!\d+)))+`),
	// 5 digit episode number with a title
	rx.I(`^(?:(?<title>.+?)(?:_|-|\s|\.)+)(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+)))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>(?<!\d+)\d{5}(?!\d+)))`),
	// 5 digit multi-episode with a title
	rx.I(`^(?:(?<title>.+?)(?:_|-|\s|\.)+)(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+)))(?:(?:[-_. ]{1,3}ep){1,2}(?<episode>(?<!\d+)\d{5}(?!\d+)))+`),
	// Episodes with airdate and part (2018.04.28.Part.2)
	rx.I(`^(?<title>.+?)?\W*(?<airyear>\d{4})[-_. ]+(?<airmonth>[0-1][0-9])[-_. ]+(?<airday>[0-3][0-9])(?![-_. ]+[0-3][0-9])[-_. ]+Part[-_. ]?(?<part>[1-9])`),
	// Episodes with airdate (2018.04.28)
	rx.I(`^(?<title>.+?)?\W*(?<airyear>\d{4})[-_. ]+(?<airmonth>[0-1][0-9])[-_. ]+(?<airday>[0-3][0-9])(?![-_. ]+[0-3][0-9])`),
	// Anime - Title 4-digit Absolute Episode Number [SubGroup]
	rx.I(`^(?<title>.+?)[-_. ]+(?<absoluteepisode>(?<!\d+)\d{4}(?!\d+))[-_. ]\[(?<subgroup>.+?)\]`),
	// Mini-Series with year in title, treated as season 1, episodes are labelled as Part01, Part 01, Part.1
	rx.I(`^(?<title>.+?\d{4})(?:\W+(?:(?:Part\W?|e)(?<episode>\d{1,2}(?!\d+)))+)`),
	// 3-digit season number
	// Single episode: Title.S001E01
	// Multi episode: Title.S001E01-E02
	rx.I(`^(?<title>.+?)[-_. ]+S(?<season>(?<!\d+)\d{3}(?!\d+))E(?<episode>(?<!\d+)\d{2}(?!\d+))(?:-[ex](?<episode>(?<!\d+)\d{2}(?!\d+)))?([_. ]|$)(?!\\)`),
	// Mini-Series, treated as season 1, episodes are labelled as XofY
	rx.I(`^(?<title>.+?)(?:\W+(?:(?<episode>(?<!\d+)\d{1,2}(?!\d+))of\d+)+)`),
	// Curator: a greedy prefix before a quote already tries every quote
	// on the line. Start it only at the search position (\G, including
	// after a previous match) or after a newline. Retrying at every
	// character is quadratic. A prefix before ^ alone must be empty.

	// Supports Season 01 Episode 03
	rx.I(`(?:\G|(?<=\n))(?:.*(?:\"|^))(?<title>.*?)(?:[-_\W](?<![()\[]))+(?:\W?Season\W?)(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:\W|_)+(?:Episode\W)(?:[-_. ]?(?<episode>(?<!\d+)\d{1,2}(?!\d+)))+`),
	// Multi-episode with episodes in square brackets (Series Title [S01E11E12] or Series Title [S01E11-12])
	rx.I(`^(?<title>.*?)[-._ ]+\[S(?<season>(?<!\d+)\d{2}(?!\d+))(?:[E-]{1,2}(?<episode>(?<!\d+)\d{2}(?!\d+)))+\]`),
	// Multi-episode with episodes in brackets (Series Title (S01E11E12) or Series Title (S01E11-12) or Series Title (S01E1-3 of 12))
	rx.I(`^(?<title>.*?)[-._ ]+\(S(?<season>(?<!\d+)\d{2}(?!\d+))(?:[E-]{1,2}(?<episode>(?<!\d+)\d{1,2}(?!\d+)))+([._ ]+of[._ ]+[\dx]+)?\)`),
	// Multi-episode release with no space between series title and season (S01E11E12)
	rx.I(`^(?<title>.*?)S(?<season>(?<!\d+)\d{2}(?!\d+))(?:E(?<episode>(?<!\d+)\d{2}(?!\d+)))+`),
	// Multi-episode with single episode numbers (S6.E1-E2, S6.E1E2, S6E1E2, etc)
	rx.I(`^(?<title>.+?)[-_. ]S(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:[-_. ]?[ex]?(?<episode>(?<!\d+)\d{1,2}(?!\d+)))+`),
	// Single or multi episode releases with multiple titles, each followed by season and episode numbers in brackets
	rx.I(`^(?<title>.*?)[ ._]\(S(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:\W|_)?E?[ ._]?(?<episode>(?<!\d+)\d{1,2}(?!\d+))(?:-(?<episode>(?<!\d+)\d{1,2}(?!\d+)))?\)(?:[ ._]\/[ ._])(?<title>.*?)[ ._]\(`),
	// Multi-episode with episodes in brackets (Series Title (S01E11E12) or Series Title (S1E11-12) or Series Title (S1E1-3 of 12))
	rx.I(`^(?<title>.*?)[-._ ]+\(S(?<season>(?<!\d+)\d{1}(?!\d+))(?:[E-]{1,2}(?<episode>(?<!\d+)\d{1,2}(?!\d+)))+([._ ]+of[._ ]+[\dx]+)?\)`),
	// Single episode season or episode S1E1 or S1-E1 or S1.Ep1 or S01.Ep.01
	rx.I(`(?:\G|(?<=\n))(?:.*(?:\"|^))(?<title>.*?)(?:\W?|_)S(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:\W|_)?Ep?[ ._]?(?<episode>(?<!\d+)\d{1,2}(?!\d+))`),
	// 3 digit season S010E05
	rx.I(`(?:\G|(?<=\n))(?:.*(?:\"|^))(?<title>.*?)(?:\W?|_)S(?<season>(?<!\d+)\d{3}(?!\d+))(?:\W|_)?E(?<episode>(?<!\d+)\d{1,2}(?!\d+))`),
	// Separated season and episode numbers S01 - E01
	rx.I(`^(?<title>.+?)(?:_|-|\s|\.)+S(?<season>\d{2}(?!\d+))(\W-\W)E(?<episode>(?<!\d+)\d{2}(?!\d+))(?!\\)`),
	// Season and episode numbers in square brackets (single and multi-episode)
	// Series Title - [02x01] - Episode 1
	// Series Title - [02x01x02] - Episode 1
	rx.I(`^(?<title>.+?)?(?:[-_\W](?<![()\[!]))+\[(?:s)?(?<season>(?<!\d+)\d{1,2})(?:(?:[ex])(?<episode>\d{2}))(?:(?:[-ex]){1,2}(?<episode>\d{2}))*\].+?(?:\.|$)`),
	// Anime - Title with season number - Absolute Episode Number (Title S01 - EP14)
	rx.I(`^(?<title>.+?S\d{1,2})[-_. ]{3,}(?:EP)?(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+|[-]))`),
	// Anime - French titles with single episode numbers, with or without leading sub group ([RlsGroup] Title - Episode 1)
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)[-_. ]+?(?:Episode[-_. ]+?)(?<absoluteepisode>\d{1}(\.\d{1,2})?(?!\d+))`),
	// Anime - Absolute episode number in square brackets
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)(?<title>.+?)[-_. ]+?\[(?<absoluteepisode>\d{2,3}(\.\d{1,2})?(?!\d+))\]`),
	// Japanese variety shows with leading date
	rx.I(`^(?<airyear>\d{2})(?<airmonth>[0-1][0-9])(?<airday>[0-3][0-9])(?![-_. ]+[0-3][0-9])[-_. ](?<title>.+?)[-_. ](?:Season[-_. ]?(?<season>\d{1,2})[-_. ])?(?:ep|#)(?<episode>\d{2,3})`),
	// Season only releases followed by year
	rx.I(`^(?<title>.+?)[-_. ]+?(?:S|Season|Saison|Series|Stagione)[-_. ]?(?<season>\d{1,2}(?=[-_. ]\d{4}[-_. ]+))(?<extras>EXTRAS|SUBPACK)?(?!\\)`),
	// Season only releases
	rx.I(`^(?<title>.+?)[-_. ]+?(?:S|Season|Saison|Series|Stagione)[-_. ]?(?<season>\d{1,2}(?![-_. ]?\d+))(?:[-_. ]|$)+(?<extras>EXTRAS|SUBPACK)?(?!\\)`),
	// 4 digit season only releases
	rx.I(`^(?<title>.+?)[-_. ]+?(?:S|Season|Saison|Series|Stagione)[-_. ]?(?<season>\d{4}(?![-_. ]?\d+))(\W+|_|$)(?<extras>EXTRAS|SUBPACK)?(?!\\)`),
	// Spanish tracker releases
	rx.I(`^(?<title>.+?)(?:(?:[-_. ]+?Temporada.+?|\[.+?\])\[Cap)(?:[-_. ]+(?<season>(?<!\d+)\d{1,2})(?<episode>(?<!e|x)(?:[1-9][0-9]|[0][1-9])))+(?:\])`),
	// Supports 103/113 naming
	rx.I(`^(?<title>.+?)?(?:(?:[_.-](?<![()\[!]))+(?<season>(?<!\d+)[1-9])(?<episode>[1-9][0-9]|[0][1-9])(?![a-z]|\d+))+(?:[_.]|$)`),
	// 4 digit episode number
	// Episodes without a title, Single (S01E05, 1x05) AND Multi (S01E04E05, 1x04x05, etc)
	rx.I(`^(?:S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>\d{4}(?!\d+|i|p)))+)(\W+|_|$)(?!\\)`),
	// 4 digit episode number
	// Episodes with a title, Single episodes (S01E05, 1x05, etc) & Multi-episode (S01E05E06, S01E05-06, S01E05 E06, etc)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]|\d{1,2}-))+S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>\d{4}(?!\d+|i|p)))+)\W?(?!\\)`),
	// Turkish tracker releases (01 BLM, 3. Blm, 04.Bolum, etc)
	rx.I(`^(?<title>.+?)[_. ](?<absoluteepisode>\d{1,4})(?:[_. ]+)(?:BLM|B[oö]l[uü]m)`),
	// Episodes with airdate (04.28.2018)
	rx.I(`^(?<title>.+?)?\W*(?<ambiguousairmonth>[0-1][0-9])[-_. ]+(?<ambiguousairday>[0-3][0-9])[-_. ]+(?<airyear>\d{4})(?!\d+)`),
	// Episodes with airdate (28.04.2018)
	rx.I(`^(?<title>.+?)?\W*(?<ambiguousairday>[0-3][0-9])[-_. ]+(?<ambiguousairmonth>[0-1][0-9])[-_. ]+(?<airyear>\d{4})(?!\d+)`),
	// Episodes with airdate (20180428)
	rx.I(`^(?<title>.+?)?\W*(?<!\d+)(?<airyear>\d{4})(?<airmonth>[0-1][0-9])(?<airday>[0-3][0-9])(?!\d+)`),
	// Anime - Title Absolute Episode Number (E195 or E1206)
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)(?:(?:_|-|\s|\.)+(?:e|ep)(?<absoluteepisode>(\d{3}|\d{4})(\.\d{1,2})?))+[-_. ].*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Daily episodes that use short month format instead of number
	rx.I(`^(?<title>.+?)[-_. ]+(?<airday>[1-2]\d|3[01]|[1-9])(?:th|st|rd)[-_. ](?<shortairmonth>jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[-_. ](?<airyear>19[4-9]\d|20\d\d)`),
	// Supports 1103/1113 naming
	rx.I(`^(?<title>.+?)?(?:(?:[-_. ](?<![()\[!]))*(?<!\d{1,2}-)(?<season>(?<!\d+|\(|\[|e|x)\d{2})(?<episode>(?<!e|x)(?:[1-9][0-9]|[0][1-9])(?!p|i|\d+|\)|\]|\W\d+|\W(?:e|ep|x)\d+)))+([-_. ]+|$)(?!\\)`),
	// Dutch/Flemish release titles
	rx.I(`^(?<title>.+?)[-_. ](?:Se\.(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:(?:[-_ ]?afl\.)(?<episode>\d{1,3}(?!\d+))(?:(?:[-]|[-_ ]en[-_ ])(?<episode>\d{1,3}(?!\d+)))*))`),
	// Episodes with single digit episode number (S01E1, S01E5E6, etc)
	rx.I(`^(?<title>.*?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)\d{1,2}(?!\d+))(?:(?:\-|[ex]){1,2}(?<episode>\d{1}))+)+(\W+|_|$)(?!\\)`),
	// iTunes Season 1\05 Title (Quality).ext
	rx.I(`^(?:Season(?:_|-|\s|\.)(?<season>(?<!\d+)\d{1,2}(?!\d+)))(?:_|-|\s|\.)(?<episode>(?<!\d+)\d{1,2}(?!\d+))`),
	// iTunes 1-05 Title (Quality).ext
	rx.I(`^(?:(?<season>(?<!\d+)(?:\d{1,2})(?!\d+))(?:-(?<episode>\d{2,3}(?!\d+))))`),
	// Mini-Series, treated as season 1, episodes are labelled as Part01, Part 01, Part.1
	// Curator: linear. Upstream: (?:\W+(?:(?:(?<!\()Part\W?|(?<!\d+\W+)e)...; the run
	// of \W is atomic (Part and e are word characters) and the lookbehind runs only
	// after an "e" (e(?<!\d\W+e) is the same test), which was cubic on "a ------...".
	rx.I(`^(?<title>.+?)(?:(?>\W+)(?:(?:(?<!\()Part\W?|e(?<!\d\W+e))(?<episode>\d{1,2}(?!\d+|\))))+)`),
	// Mini-Series, treated as season 1, episodes are labelled as Part One/Two/Three/...Nine, Part.One, Part_One
	rx.I(`^(?<title>.+?)(?:\W+(?:Part[-._ ](?<episode>One|Two|Three|Four|Five|Six|Seven|Eight|Nine)(?>[-._ ])))`),
	// Anime Range - Title Absolute Episode Number (ep01-12)
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)(?:_|\s|\.)+(?:e|ep)(?<absoluteepisode>\d{2,3}(\.\d{1,2})?)-(?<absoluteepisode>(?<!\d+)\d{1,2}(\.\d{1,2})?(?!\d+|-)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title Absolute Episode Number (e66)
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)(?:(?:_|-|\s|\.)+(?:e|ep)(?<absoluteepisode>\d{2,4}(\.\d{1,2})?))+[-_. ].*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title Episode Absolute Episode Number (Series Title Episode 01)
	rx.I(`^(?<title>.+?)[-_. ](?:Episode)(?:[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+)))+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime Range - Title Absolute Episode Number (1 or 2 digit absolute episode numbers in a range, 1-10)
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)[_. ]+(?<absoluteepisode>(?<!\d+)\d{1,2}(\.\d{1,2})?(?!\d+))-(?<absoluteepisode>(?<!\d+)\d{1,2}(\.\d{1,2})?(?!\d+|-)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title Episode/Episodio Absolute Episode Number
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)[-_. ]+(?:Episode|Episodio)(?:[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2,4}(\.\d{1,2})?(?!\d+|[ip])))+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title [Absolute Episode Number] from AniLibriaTV
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)(?:[-_. ]\[)(?:(?:-?)(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+|[ip])))+(?:\][-_. ]).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Simple season releases in the format 'Series (year) - Temporada season'
	rx.I(`^(?<title>.+?)[_. ]-[_. ](?:Temporada)[-_. ]?(?<season>\d{1,2}(?![_. ]?\d+))(?:[_. ]|$)+(?<extras>EXTRAS|SUBPACK)?(?!\\)`),
	// Anime - Title Absolute Episode Number
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)(?:[-_. ]+(?<absoluteepisode>(?<!\d+)\d{2,4}(\.\d{1,2})?(?!\d+|[ip])))+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Anime - Title {Absolute Episode Number}
	rx.I(`^(?:(?>\[(?<subgroup>.+?)\])[-_. ]?)?(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+(?<absoluteepisode>(?<!\d+)\d{2,3}(\.\d{1,2})?(?!\d+|[ip])))+.*?(?<hash>[(\[][0-9A-F]{8}[)\]])?$`),
	// Extant, terrible multi-episode naming (extant.10708.hdtv-lol.mp4)
	rx.I(`^(?<title>.+?)[-_. ](?<season>[0]?\d?)(?:(?<episode>\d{2}){2}(?!\d+))[-_. ]`),
	// Episodes without a title, Single episode numbers (S1E1, 1x1)
	rx.I(`^(?:S?(?<season>(?<!\d+)(?:\d{1,2}|\d{4})(?!\d+))(?:(?:[-_ ]?[ex])(?<episode>\d{1}(?!\d+))))`),
	// Curator: numbered or bracketed anime specials ("Title - SP01", "Title [NCED01]",
	// "[Group][Title][NCOP]", "Title - Recap"). Upstream reads them as season packs.
	rx.I(`^\[(?<subgroup>[^\]]+)\][-_. ]?\[?(?<title>[^\[\]]+?)\]?(?:[-_. ]+\[?|\[)(?<special>SP|OVA|OAD|NCOP|NCED|Recap)(?:\d{1,2})?(?:v\d)?(?:[-_. \]]|$)`),
	// Anime OVA special
	rx.I(`^(?>\[(?<subgroup>.+?)\])[-_. ]?(?<title>.+?)(?:[-_. ]+(?<special>special|ova|ovd|ncop|nced)).*?(?<hash>[(\[][0-9A-F]{8}[)\]])?(?:$|\.mkv)`),
	// Episodes with a title, 3 digit season number, Single episodes (S001E05, 1x05, etc) & Multi-episode (S001E05E06, S001E05-06, S001E05 E06, etc)
	rx.I(`^(?<title>.+?)(?:(?:[-_\W](?<![()\[!]))+S?(?<season>(?<!\d+)(?:\d{3})(?!\d+))(?:[ex]|\W[ex]){1,2}(?<episode>\d{2,3}(?!\d+))(?:(?:\-|[ex]|\W[ex]|_){1,2}(?<episode>\d{2,3}(?!\d+)))*)(?:[-_. ]|$)`),
	// Bilingual season-only release with attached parentheses. Both markers
	// must agree; otherwise do not infer a season from these two titles.
	rx.I(`^(?<title>[^()/\[\]]+?)\(Сезон[_. ](?<season>\d{1,2})\)[_. ]+/[_. ]+(?<title>[^()/\[\]]+?)\(Season[_. ]\k<season>\)(?:[_. ]|$)`),
	// ?? private static readonly Regex[]
}

// curatorNativeEpisodeRegex reads "第01話" numbering; see reportTitleRegexes.
var curatorNativeEpisodeRegex = rx.I(`^(?!.*?\bS\d{1,4}E\d{1,4}(?!\d))(?:\[(?<subgroup>[^\]]+)\][-_. ]?)?\[?(?<title>[^\[\]\s][^\[\]]*?)\]?[-_. ]*\[?第(?<absoluteepisode>\d{1,4})(?:話|话|集)`)

var (
	rejectHashedReleasesRegexes = []*rx.Regex{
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

		// 170424_26 - Started appearing August 2018
		rx.C(`^\d{6}_\d{2}$`),

		// additional Generic match for mixed-case hashes. - Started appearing Dec 2020
		rx.C(`^[0-9a-zA-Z]{30}`),

		// additional Generic match for mixed-case hashes. - Started appearing Jan 2021
		rx.C(`^[0-9a-zA-Z]{26}`),

		// additional Generic match for mixed-case hashes. - Started appearing Jan 2021
		rx.C(`^[0-9a-zA-Z]{39}`),

		// additional Generic match for mixed-case hashes. - Started appearing Jan 2021
		rx.C(`^[0-9a-zA-Z]{24}`),
	}

	seasonFolderRejectRegexes = []*rx.Regex{
		rx.C(`^(Season[ ._-]*\d+|Specials)$`),
	}

	// Regex to detect whether the title was reversed.
	reversedTitleRegex = rx.C(`(?:^|[-._ ])(p027|p0801|\d{2,3}E-?\d{2}S)[-._ ]`)

	animeSeasonReleaseMetadataRegex = rx.C(`\[[^\[\]]+\]|\([^()]+\)|\{[^{}]+\}`)

	animeSpecialMarkerRegex = rx.I(`\b(special|ova|ovd|ncop|nced)\b`)

	simpleTitleRegex = newReplace(rx.I(`(?:(480|540|576|720|1080|1440|2160)[ip]|(?<![a-z0-9])[248]k(?![a-z0-9])|[xh][\W_]?26[456]|DD\W?5\W1|[<>?*]|848x480|1280x720|1920x1080|3840x2160|4096x2160|(?<![a-f0-9])(8|10)[ -]?(b(?![a-z0-9])|bit))\s*?`), "")

	sixDigitAirDateRegex = rx.I(`(?<=[_.-])(?<airdate>(?<!\d)(?<airyear>[1-9]\d{1})(?<airmonth>[0-1][0-9])(?<airday>[0-3][0-9]))(?=[_.-])`)

	cleanQualityBracketsRegex = rx.I(`\[[a-z0-9 ._-]+\]$`)

	yearInTitleRegex = rx.I(`^(?<title>.+?)[-_. ]+[\(\[]?(?<year>\d{4})(?!\d)[\]\)]?(?!.*[-_. ][\(\[]?\d{4}(?!\d))`)

	titleComponentsRegex = rx.I(`^(?:(?<title>.+?) \((?<title>.+?)\)|(?<title>.+?) \| (?<title>.+?)|(?<title>.+?) AKA (?<title>.+?)|(?<title>.+?) / (?<title>.+?))$`)

	seasonFolderRegex = rx.I(`^(?:S|Season|Saison|Series|Stagione|Sezon)[-_. ]*(?<season>(?<!\d+)\d{1,4}(?!\d+))(?:[_. ]+(?!\d+)|$)`)

	// A plain season directory supplies no episode number. Unlike a
	// release-named directory, it must not be parsed as an episode.
	plainSeasonFolderRegex = rx.I(`^(?:S|Season|Saison|Series|Stagione|Sezon)[-_. ]*[0-9]{1,4}$`)

	simpleEpisodeNumberRegex = rx.I(`^[ex]?(?<episode>(?<!\d+)\d{1,3}(?!\d+))(?:[ex-](?<episode>(?<!\d+)\d{1,3}(?!\d+)))?(?:[_. ](?!\d+)(?<remaining>.+)|$)`)

	requestInfoRegex = rx.C(`^(?:\[.+?\])+`)
)

var numberWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"}

var shortMonths = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

// ParseEpisode parses a TV release name (or file name) with the default
// options. It returns false when the name isn't recognised: obfuscated
// hashes, bare season folders, names no pattern matches, and air dates that
// are invalid, ambiguous (01.02.2020), before 1970 or more than 14 days
// ahead. Names over MaxNameLength characters aren't recognised either, nor
// names that keep the patterns busy past the parse time budget. It never
// panics.
func ParseEpisode(title string) (*EpisodeInfo, bool) {
	return ParseEpisodeWith(title, defaultOptions)
}

// ParseEpisodeWith is ParseEpisode with explicit options.
func ParseEpisodeWith(title string, opts Options) (*EpisodeInfo, bool) {
	info := parseTitle(title, opts)
	return info, info != nil
}

// ParseEpisodePath parses a file path, using the season folder and the
// release folder when the file name alone isn't enough (renamed "05.mkv",
// obfuscated names, "Season 1/05 Title.mkv"). Paths use "/".
func ParseEpisodePath(path string) (*EpisodeInfo, bool) {
	return ParseEpisodePathWith(path, defaultOptions)
}

// ParseEpisodePathWith is ParseEpisodePath with explicit options.
func ParseEpisodePathWith(path string, opts Options) (*EpisodeInfo, bool) {
	info := parsePath(path, opts)
	return info, info != nil
}

// ParseSeriesName returns the series title of a release name, or the
// cleaned name (CleanSeriesTitle) when the name doesn't parse, or "" when
// the name is over MaxNameLength characters.
func ParseSeriesName(title string) string {
	if tooLong(title) {
		return ""
	}
	if info := parseTitle(title, defaultOptions); info != nil {
		return info.SeriesTitle
	}
	return CleanSeriesTitle(title)
}

// ParseSeasonFolder returns the season number of a folder name such as
// "Season 3", "S03" or a full-season release name. Names over
// MaxNameLength characters report false.
func ParseSeasonFolder(folderName string) (int, bool) {
	if tooLong(folderName) {
		return 0, false
	}
	if m := seasonFolderRegex.Match(StripIDs(folderName)); m != nil && m.Has("season") {
		n, err := parseNumber(m.Group("season"))
		return n, err == nil
	}
	info := parseTitle(folderName, defaultOptions)
	if info != nil && info.FullSeason && len(info.SeasonNumbers) == 1 {
		return info.SeasonNumbers[0], true
	}
	return 0, false
}

// SimplifyTitle undoes reversed names and strips website prefixes and
// suffixes and torrent-site tags, without parsing.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func SimplifyTitle(title string) string {
	if !validateBeforeParsing(title) {
		return title
	}
	title = unreverse(title)
	title = websitePrefix.Replace(title)
	title = websitePostfix.Replace(title)
	return cleanTorrentSuffix.Replace(title)
}

// IsHashedReleaseName reports whether a name (without extension) is an
// obfuscated hash or one of the junk names indexers and posters produce
// ("abc", "123", 32-character hex, ...). Shared with the movie parser.
func IsHashedReleaseName(name string) bool {
	for _, re := range rejectHashedReleasesRegexes {
		if re.IsMatch(name) {
			return true
		}
	}
	return false
}

// ParseSeasonTitle handles anime season packs named only by the season's
// own title, with no season or episode numbers ("[Group] Title Curse (BD
// 1080p)"). It returns the bare title with FullSeason and IsSeasonTitle set;
// the series lookup decides the season. Specials (OVA, NCOP, ...) and names
// whose metadata can't be stripped cleanly return false, as do names over
// MaxNameLength characters.
func ParseSeasonTitle(title string) (*EpisodeInfo, bool) {
	if tooLong(title) {
		return nil, false
	}
	fullTitle := RemoveFileExtension(title)
	// Curator: ID tags aren't part of the title.
	title = StripIDs(title)
	releaseTitle := RemoveFileExtension(title)

	if animeSpecialMarkerRegex.IsMatch(releaseTitle) {
		return nil, false
	}

	seriesTitle := animeSeasonReleaseMetadataRegex.Replace(releaseTitle, " ")
	seriesTitle = duplicateSpaces.Replace(seriesTitle, " ")
	seriesTitle = strings.TrimSpace(seriesTitle)

	// If any brackets remain we were unable to extract the season title correctly.
	if seriesTitle == "" || strings.ContainsAny(seriesTitle, "[](){}") {
		return nil, false
	}

	info := &EpisodeInfo{
		ReleaseTitle: fullTitle,
		SeriesTitle:  seriesTitle,
		SeriesTitleInfo: SeriesTitleInfo{
			Title:            seriesTitle,
			TitleWithoutYear: seriesTitle,
		},
		SeasonNumbers:                 []int{},
		EpisodeNumbers:                []int{},
		AbsoluteEpisodeNumbers:        []int{},
		SpecialAbsoluteEpisodeNumbers: []float64{},
		FullSeason:                    true,
		IsSeasonTitle:                 true,
		Languages:                     language.ParseSeries(releaseTitle),
		Quality:                       quality.ParseSeries(title),
		ReleaseGroup:                  ParseReleaseGroup(releaseTitle),
	}
	return info, true
}

func parsePath(path string, opts Options) *EpisodeInfo {
	dirName, fileName := splitPath(path)
	if tooLong(fileName) || tooLong(dirName) {
		return nil
	}
	if opts.deadline == nil {
		opts.deadline = newDeadline()
	}

	for _, r := range pathPreSubstitutions {
		r.TryReplace(&fileName)
	}

	result := parseTitle(fileName, opts)

	// Curator: "05 [anidb-1].mkv" in "Season 1 [anidb-1]" is a numbered file
	// in a season folder. The names themselves keep their tags: parseTitle
	// leaves them out and reports them in ReleaseTitle.
	bareDir, bareFile := StripIDs(dirName), StripIDs(fileName)

	// Parse using the folder and file separately, but combine if they both parse correctly.
	if m := simpleEpisodeNumberRegex.Match(bareFile); m != nil && dirName != "" &&
		(result == nil || result.IsMiniSeries || len(result.AbsoluteEpisodeNumbers) > 0) {
		if sm := seasonFolderRegex.Match(bareDir); sm != nil && sm.Has("season") {
			eps := m.Captures("episode")
			first, err1 := parseNumber(eps[0])
			last, err2 := parseNumber(eps[len(eps)-1])
			if err1 != nil || err2 != nil {
				return nil
			}
			pathTitle := "S" + sm.Group("season") + "E" + pad(first, 2)
			if first != last {
				pathTitle += "-E" + pad(last, 2)
			}
			if m.Has("remaining") {
				pathTitle += " " + m.Group("remaining")
			}
			return parseTitle(pathTitle, opts)
		}
	}

	// The numbered-file case above has already used the season folder.
	// If the basename did not parse, joining it to a plain season name
	// can turn "Season 02/video.mkv" into absolute episode 2. The folder
	// number is only season context, so leave episode identity unknown.
	if result == nil && plainSeasonFolderRegex.IsMatch(strings.TrimSpace(bareDir)) {
		return nil
	}

	if result == nil {
		base := bareFile
		if i := strings.LastIndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if number, err := strconv.Atoi(strings.TrimSpace(base)); err == nil && isInt32(number) {
			result = parseTitle(dirName, opts)
			switch {
			case result != nil && slices.Contains(result.AbsoluteEpisodeNumbers, number):
				result.AbsoluteEpisodeNumbers = []int{number}
			case result != nil && slices.Contains(result.EpisodeNumbers, number):
				result.EpisodeNumbers = []int{number}
			default:
				result = nil
			}
		}
	}

	// Curator: the folder and file joined can be twice MaxNameLength;
	// parseTitle refuses that rather than searching a name that long.
	if result == nil {
		result = parseTitle(dirName+" "+fileName, opts)
	}

	if result == nil {
		result = parseTitle(dirName+fileExtension(fileName), opts)
	}

	return result
}

// splitPath returns the name of the containing folder and the file name.
func splitPath(path string) (dir, file string) {
	i := strings.LastIndexByte(path, '/')
	if i < 0 {
		return "", path
	}
	file = path[i+1:]
	parent := path[:i]
	if j := strings.LastIndexByte(parent, '/'); j >= 0 {
		parent = parent[j+1:]
	}
	return parent, file
}

// fileExtension is .NET's FileInfo.Extension: the last "." and what follows.
func fileExtension(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

func validateBeforeParsing(title string) bool {
	lower := strings.ToLower(title)
	if strings.Contains(lower, "password") && strings.Contains(lower, "yenc") {
		return false
	}

	if !strings.ContainsFunc(title, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return false
	}

	withoutExtension := RemoveFileExtension(title)

	if IsHashedReleaseName(withoutExtension) {
		return false
	}

	for _, re := range seasonFolderRejectRegexes {
		if re.IsMatch(withoutExtension) {
			return false
		}
	}

	return true
}

// unreverse turns a reversed name ("10E10S.eltiT") around, keeping the
// file extension in place.
func unreverse(title string) string {
	if !reversedTitleRegex.IsMatch(title) {
		return title
	}
	without := []rune(RemoveFileExtension(title))
	all := []rune(title)
	slices.Reverse(without)
	return string(without) + string(all[len(without):])
}

func parseTitle(title string, opts Options) *EpisodeInfo {
	if tooLong(title) || !validateBeforeParsing(title) {
		return nil
	}
	if opts.deadline == nil {
		opts.deadline = newDeadline()
	}

	title = unreverse(title)

	// Curator: provider ID tags are left out of everything but ReleaseTitle,
	// so "{tvdb-73244}" isn't read as part of the title, a release group or
	// a number.
	taggedTitle := ""
	if bare := StripIDs(title); bare != title {
		if !validateBeforeParsing(bare) {
			return nil
		}
		taggedTitle = RemoveFileExtension(title)
		title = bare
	}

	releaseTitle := RemoveFileExtension(title)
	releaseTitle = strings.ReplaceAll(releaseTitle, "【", "[")
	releaseTitle = strings.ReplaceAll(releaseTitle, "】", "]")

	// Curator: keep the native titles the pre-substitutions remove, for AllTitles.
	var removedTitles []string
	for _, r := range preSubstitutions {
		if m := r.re.Match(releaseTitle); m != nil {
			removedTitles = append(removedTitles, m.Captures("chinesetitle")...)
			releaseTitle = r.re.Replace(releaseTitle, r.repl)
		}
	}

	simpleTitle := simpleTitleRegex.Replace(releaseTitle)

	// TODO upstream: Quick fix stripping [url] - prefixes and postfixes.
	simpleTitle = websitePrefix.Replace(simpleTitle)
	simpleTitle = websitePostfix.Replace(simpleTitle)
	simpleTitle = cleanTorrentSuffix.Replace(simpleTitle)

	simpleTitle = cleanQualityBracketsRegex.ReplaceFunc(simpleTitle, func(m *rx.Match) string {
		if opts.QualityName != nil && opts.QualityName(m.String()) {
			return ""
		}
		return m.String()
	})

	if m := sixDigitAirDateRegex.Match(simpleTitle); m != nil {
		airYear, airMonth, airDay := m.Group("airyear"), m.Group("airmonth"), m.Group("airday")
		if airMonth != "00" || airDay != "00" {
			fixedDate := "20" + airYear + "." + airMonth + "." + airDay
			simpleTitle = strings.ReplaceAll(simpleTitle, m.Group("airdate"), fixedDate)
		}
	}

	for _, re := range reportTitleRegexes {
		if expired(opts.deadline) {
			return nil
		}
		matches := re.Matches(simpleTitle)
		if len(matches) == 0 {
			continue
		}
		// Curator: in "[Group] 第13話" the only bracket is the release group, not
		// the title. A title in lenticular brackets ("【推しの子】 第11話") is kept.
		if re == curatorNativeEpisodeRegex && matches[0].Group("subgroup") == "" && strings.HasPrefix(title, "[") {
			continue
		}

		result, err := parseMatchCollection(matches, releaseTitle, opts)
		if err != nil {
			// Upstream: an invalid date stops the search, and any other
			// exception (a number that won't parse) fails the whole parse.
			return nil
		}
		if result == nil {
			continue
		}

		if result.FullSeason && strings.Contains(strings.ToLower(result.ReleaseTokens), "special") {
			result.FullSeason = false
			result.Special = true
		}

		result.Languages = language.ParseSeries(result.ReleaseTokens)
		result.Quality = quality.ParseSeries(title)

		result.ReleaseGroup = ParseReleaseGroup(releaseTitle)
		// Curator: a subgroup that runs over several brackets is a list of media
		// details ("[WEBDL-1080p][EAC3 5.1][h265]"), not a group.
		if sub := matches[0].Group("subgroup"); strings.TrimSpace(sub) != "" && !strings.Contains(sub, "][") {
			result.ReleaseGroup = sub
		} else if result.ReleaseGroup != "" && result.ReleaseGroup == strings.Trim(result.SeriesTitle, "[]") {
			// Curator: a bracketed title ("【推しの子】 第11話") isn't a release group.
			result.ReleaseGroup = ""
		}

		result.ReleaseHash = releaseHash(matches[0])

		// Curator: every title the name carries, native script and Latin.
		addNativeTitles(result, removedTitles, matches[0])

		if taggedTitle != "" {
			result.ReleaseTitle = taggedTitle
		}

		return result
	}

	return nil
}

func releaseHash(m *rx.Match) string {
	if !m.Has("hash") {
		return ""
	}
	h := strings.Trim(m.Group("hash"), "[]()")
	if h == "1280x720" {
		return ""
	}
	return h
}

// parseError is any reason ParseTitle upstream gives up on the name
// entirely (InvalidDateException, FormatException).
type parseError string

func (e parseError) Error() string { return string(e) }

func endOf(m *rx.Match, group string) int {
	if s, ok := m.GroupSpan(group); ok {
		return s.End()
	}
	return 0
}

func parseMatchCollection(matches []*rx.Match, releaseTitle string, opts Options) (*EpisodeInfo, error) {
	m0 := matches[0]
	seriesName := strings.NewReplacer(".", " ", "_", " ").Replace(m0.Group("title"))
	seriesName = strings.Trim(requestInfoRegex.Replace(seriesName, ""), " ")

	airYear, err := strconv.Atoi(strings.TrimSpace(m0.Group("airyear")))
	if err != nil {
		airYear = 0
	}

	lastIndex := endOf(m0, "title")

	var result *EpisodeInfo

	if airYear < 1900 {
		result = &EpisodeInfo{
			ReleaseTitle:                  releaseTitle,
			SeasonNumbers:                 []int{0},
			EpisodeNumbers:                []int{},
			AbsoluteEpisodeNumbers:        []int{},
			SpecialAbsoluteEpisodeNumbers: []float64{},
		}

		for _, m := range matches {
			episodes := m.CaptureSpans("episode")
			episodeValues := m.Captures("episode")
			absolutes := m.CaptureSpans("absoluteepisode")
			absoluteValues := m.Captures("absoluteepisode")

			// Allows use to return a list of 0 episodes (We can handle that as a full season release)
			if len(episodes) > 0 {
				first, err1 := parseNumber(episodeValues[0])
				last, err2 := parseNumber(episodeValues[len(episodeValues)-1])
				if err1 != nil || err2 != nil {
					return nil, parseError("episode number isn't a number")
				}
				if first > last {
					return nil, nil
				}
				if last-first >= maxEpisodeSpan {
					return nil, parseError("too many episodes")
				}
				result.EpisodeNumbers = intRange(first, last)
				lastIndex = max(lastIndex, episodes[len(episodes)-1].End())

				if m.Has("special") {
					result.Special = true
				}
				if m.Has("splitepisode") {
					result.IsSplitEpisode = true
				}
			}

			if len(absolutes) > 0 {
				first, err1 := parseDecimal(absoluteValues[0])
				last, err2 := parseDecimal(absoluteValues[len(absoluteValues)-1])
				if err1 != nil || err2 != nil {
					return nil, parseError("absolute episode number isn't a number")
				}
				if first > last {
					return nil, nil
				}

				if math.Mod(first, 1) != 0 || math.Mod(last, 1) != 0 {
					if len(absolutes) != 1 {
						return nil, nil // Multiple matches not allowed for specials
					}
					result.SpecialAbsoluteEpisodeNumbers = []float64{first}
					result.Special = true
					lastIndex = max(lastIndex, absolutes[0].End())
				} else {
					if last-first >= maxEpisodeSpan {
						return nil, parseError("too many absolute episodes")
					}
					result.AbsoluteEpisodeNumbers = intRange(int(first), int(last))
					if m.Has("special") {
						result.Special = true
					}
					lastIndex = max(lastIndex, absolutes[len(absolutes)-1].End())
				}
			}

			if len(episodes) == 0 && len(absolutes) == 0 {
				// "Extras" or "SUBPACK" releases are flagged so they can be filtered out.
				if strings.TrimSpace(m0.Group("extras")) != "" {
					result.IsSeasonExtra = true
				}

				// Partial season packs have a seasonpart group.
				if part := m0.Group("seasonpart"); strings.TrimSpace(part) != "" {
					n, err := strconv.Atoi(part)
					if err != nil {
						return nil, parseError("season part isn't a number")
					}
					result.SeasonPart = n
					result.IsPartialSeason = true
				} else if m0.Has("special") {
					result.Special = true
				} else {
					result.FullSeason = true
				}
			}

			if len(episodeValues) == 2 && m0.Has("episodecount") && episodeValues[1] == m0.Group("episodecount") {
				result.EpisodeNumbers = []int{}
				result.FullSeason = true
			}
		}

		var seasons []int
		seasonValues := m0.Captures("season")
		for i, s := range m0.CaptureSpans("season") {
			if n, err := strconv.Atoi(strings.TrimSpace(seasonValues[i])); err == nil && isInt32(n) {
				seasons = append(seasons, n)
				lastIndex = max(lastIndex, s.End())
			}
		}

		slices.Sort(seasons)
		seasons = slices.Compact(seasons)

		switch {
		case len(seasons) > maxSeasonSpan:
			return nil, parseError("too many seasons")
		case len(seasons) == 1 || len(seasons) > 2:
			result.SeasonNumbers = seasons
		case len(seasons) == 2:
			if seasons[1]-seasons[0] >= maxSeasonSpan {
				return nil, parseError("too many seasons")
			}
			result.SeasonNumbers = intRange(seasons[0], seasons[1])
		case len(result.AbsoluteEpisodeNumbers) == 0 && len(result.EpisodeNumbers) > 0:
			// No season and not absolute-only: a mini series, season 1.
			result.SeasonNumbers = []int{1}
			result.IsMiniSeries = true
		}
	} else {
		// Try to parse as a daily show.
		var airMonth, airDay int

		switch {
		case m0.Has("ambiguousairmonth") && m0.Has("ambiguousairday"):
			month, _ := strconv.Atoi(m0.Group("ambiguousairmonth"))
			day, _ := strconv.Atoi(m0.Group("ambiguousairday"))
			if day <= 12 && month <= 12 {
				return nil, parseError("ambiguous date")
			}
			airMonth, airDay = month, day
		case m0.Has("shortairmonth"):
			month, ok := shortMonths[strings.ToLower(m0.Group("shortairmonth"))]
			if !ok {
				return nil, parseError("unknown month")
			}
			airMonth = month
			airDay, _ = strconv.Atoi(m0.Group("airday"))
		default:
			airMonth, _ = strconv.Atoi(m0.Group("airmonth"))
			airDay, _ = strconv.Atoi(m0.Group("airday"))
		}

		// Swap day and month if month is bigger than 12 (scene fail)
		if airMonth > 12 {
			airDay, airMonth = airMonth, airDay
		}

		airDate, ok := validDate(airYear, airMonth, airDay)
		if !ok {
			return nil, parseError("invalid date")
		}

		now := opts.Now
		if now.IsZero() {
			now = time.Now()
		}
		limit := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 14)

		// Allow early releases, but reject dates too far in the future (most likely a parse error)
		if airDate.After(limit) {
			return nil, parseError("air date too far ahead")
		}

		// Before 1970 is only allowed for the Plex DVR format, which has a title year.
		if airDate.Before(time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)) && strings.TrimSpace(m0.Group("titleyear")) == "" {
			return nil, parseError("air date before 1970")
		}

		lastIndex = max(lastIndex, endOf(m0, "airyear"), endOf(m0, "airmonth"), endOf(m0, "airday"))

		result = &EpisodeInfo{
			ReleaseTitle:                  releaseTitle,
			SeasonNumbers:                 []int{0},
			EpisodeNumbers:                []int{},
			AbsoluteEpisodeNumbers:        []int{},
			SpecialAbsoluteEpisodeNumbers: []float64{},
			AirDate:                       airDate.Format("2006-01-02"),
		}

		if m0.Has("part") {
			part, err := strconv.Atoi(m0.Group("part"))
			if err != nil {
				return nil, parseError("part isn't a number")
			}
			result.DailyPart = part
		}
	}

	if rs := []rune(releaseTitle); lastIndex < len(rs) {
		result.ReleaseTokens = string(rs[lastIndex:])
	} else {
		result.ReleaseTokens = releaseTitle
	}

	result.SeriesTitle = seriesName
	result.SeriesTitleInfo = seriesTitleInfo(seriesName, m0)

	return result, nil
}

func seriesTitleInfo(title string, m0 *rx.Match) SeriesTitleInfo {
	info := SeriesTitleInfo{Title: title, TitleWithoutYear: title}

	if m := yearInTitleRegex.Match(title); m != nil {
		info.TitleWithoutYear = m.Group("title")
		info.Year, _ = strconv.Atoi(m.Group("year"))
	}

	if m := titleComponentsRegex.Match(info.TitleWithoutYear); m != nil {
		info.AllTitles = m.Captures("title")
	} else if titles := m0.Captures("title"); len(titles) > 1 {
		r := strings.NewReplacer(".", " ", "_", " ")
		for _, t := range titles {
			info.AllTitles = append(info.AllTitles, r.Replace(t))
		}
	}

	return info
}

// validDate is .NET's new DateTime(y, m, d): it fails instead of
// normalising out-of-range values.
func validDate(year, month, day int) (time.Time, bool) {
	if year < 1 || year > 9999 || month < 1 || month > 12 || day < 1 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if t.Day() != day {
		return time.Time{}, false
	}
	return t, true
}

func intRange(first, last int) []int {
	out := make([]int, 0, last-first+1)
	for i := first; i <= last; i++ {
		out = append(out, i)
	}
	return out
}

func isInt32(n int) bool { return n >= math.MinInt32 && n <= math.MaxInt32 }

func pad(n, width int) string {
	s := strconv.Itoa(n)
	for len(s) < width {
		s = "0" + s
	}
	return s
}

// parseNumber is Sonarr's ParseNumber: digits in any script, or an English
// number word ("one").
func parseNumber(value string) (int, error) {
	if n, err := strconv.Atoi(strings.TrimSpace(convertToNumerals(value))); err == nil && isInt32(n) {
		return n, nil
	}
	if i := slices.Index(numberWords, strings.ToLower(value)); i >= 0 {
		return i, nil
	}
	return 0, parseError(value + " isn't a number")
}

// parseDecimal is Sonarr's ParseDecimal (invariant culture, "13.5").
func parseDecimal(value string) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(convertToNumerals(value)), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, parseError(value + " isn't a number")
	}
	return f, nil
}

// convertToNumerals replaces decimal digits of any script ("１５８", "٢٠٢٤")
// with ASCII digits. Unicode lays each script's digits out as a run of ten
// starting at zero, so a digit's value is its distance from the run start.
func convertToNumerals(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r > unicode.MaxASCII && unicode.IsDigit(r) }) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if r > unicode.MaxASCII && unicode.IsDigit(r) {
			start := r
			for unicode.IsDigit(start - 1) {
				start--
			}
			b.WriteByte(byte('0' + (r-start)%10))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
