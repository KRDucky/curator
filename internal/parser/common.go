// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/ParserCommon.cs, src/NzbDrone.Core/Parser/RegexReplace.cs
// and src/NzbDrone.Core/MediaFiles/FileExtensions.cs (RemoveFileExtension,
// MediaFileExtensions.Extensions). Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: pre-substitutions marked "Curator:" for spaced, fully
// bracketed fansub names, DBD-Raws slash-joined titles, leading "(1920x1080 ...)"
// metadata and Russian tracker numbering; RegexReplace is an unexported struct; the extension list is
// a map instead of a quality table (qualities by extension live in the quality
// package).

package parser

import (
	"strings"

	"github.com/KRDucky/curator/internal/parser/rx"
)

// regexReplace is Sonarr's RegexReplace: a pattern plus a .NET replacement
// string ($1, ${name}).
type regexReplace struct {
	re   *rx.Regex
	repl string
}

func newReplace(re *rx.Regex, repl string) regexReplace { return regexReplace{re: re, repl: repl} }

// Replace replaces every match.
func (r regexReplace) Replace(s string) string { return r.re.Replace(s, r.repl) }

// TryReplace replaces every match and reports whether there was one.
func (r regexReplace) TryReplace(s *string) bool {
	ok := r.re.IsMatch(*s)
	*s = r.re.Replace(*s, r.repl)
	return ok
}

// preSubstitutions rewrite unusual release layouts (mostly Chinese fansub
// names and Korean broadcast rips) into shapes the title patterns know.
var preSubstitutions = []regexReplace{
	// Korean series without season number, replace with S01Exxx and remove airdate
	newReplace(rx.C(`\.E(\d{2,4})\.\d{6}\.(.*-(F1RST|NEXT))$`), ".S01E$1.$2"),

	// Curator: DBD-Raws style, every title in one bracket joined by bare slashes and the episodes
	// as "01-28TV全集": "[Group][原题/Romaji/English][01-28TV全集+OVA][...]". Upstream reads the
	// series title "[01", or cuts the title at its first space.
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\]\[(?<title>[^\[\]]*?[^\s\[\]]/[^\s\[\]][^\[\]]*)\]\[(?<episode>\d{1,4}(?:-\d{1,4})?)(?:TV全集)?(?:\+[^\]]*)?\]`), "[${subgroup}] ${title} - ${episode} "),

	// Some Chinese anime releases contain both English and Chinese titles, remove the Chinese title and replace with normal anime pattern
	newReplace(rx.C(`^\[(?:(?<subgroup>[^\]]+?)(?:[一-鿌]+)?)\]\[(?<title>[^\]]+?)(?:\s(?<chinesetitle>[一-鿌][^\]]*?))\]\[(?:(?:[一-鿌]+?)?(?<episode>\d{1,4})(?:[一-鿌]+?)?)\]`), "[${subgroup}] ${title} - ${episode} - "),

	// Chinese LoliHouse/ZERO/Lilith-Raws/Skymoon-Raws/orion origin releases don't use the expected brackets, normalize using brackets
	newReplace(rx.C(`^\[(?<subgroup>[^\]]*?(?:LoliHouse|ZERO|Lilith-Raws|Skymoon-Raws|orion origin)[^\]]*?)\](?<title>[^\[\]]+?)(?: - (?<episode>[0-9-]+)\s*|\[第?(?<episode>[0-9]+(?:-[0-9]+)?)话?(?:END|完)?\])\[`), "[${subgroup}][${title}][${episode}]["),

	// Most Chinese anime releases contain additional brackets/separators for chinese and non-chinese titles, remove junk first and if it has S0x as season number, convert it to Sx
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s?★[^\[ -]+\s?)?\[?(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\]\[|\s*[_/·]\s*)){0,2}(?<title>[^\[\]]+?)(?:\s(?:S?(?<!\d+)((0)(?<season>\d)|(?<season>[1-9]\d))(?!\d+)))\]?(?:\[\d{4}\])?\[第?(?<episode>[0-9]+(?:-[0-9]+)?)(?:话|集)?(?: ?END|完| ?Fin)?\]`), "[${subgroup}] ${title} S${season} - ${episode} "),

	// Some Chinese releases don't include a separation between Chinese and English titles within the same bracketed group
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\]\[(?<chinesetitle>(?<![^a-zA-Z0-9])[^a-zA-Z0-9]+)(?<title>[^\]]+?)\](?:\[\d{4}\])?\[第?(?<episode>[0-9]+(?:-[0-9]+)?)(?:话|集)?(?: ?END|完| ?Fin)?\]`), "[${subgroup}] ${title} - ${episode} "),

	// Chinese season packs, that may not actually have the full season so treated as multi-episode
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s?★[^\[ -]+\s?)?\[?(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\]\[|\s*[_/·]\s*)){0,2}(?<title>[^\]]+?)\]?(?:\[\d{4}\])?\[(?:第|全)?(?<episode>[0-9]{1,4}-[0-9]{1,4})(?:话|集)?\](?:\[(?<language>.+?)\+.+?\])[_. ](?<title>.+?)S(?<season>[0-9]{1,2})(?<rest>.+?)$`), "${title}S${season}E${episode}.${language}${rest}"),

	// Chinese season packs, that actually have the full season so treated as multi-episode
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s?★[^\[ -]+\s?)?\[?(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\]\[|\s*[_/·]\s*)){0,2}(?<title>[^\]]+?)\]?(?:\[\d{4}\])?\[(?:全)?(?<episode>[0-9]{1,4})(?:话|集)?\](?:\[(?<language>.+?)\+.+?\])[_. ](?<title>.+?)S(?<season>[0-9]{1,2})(?<rest>.+?)$`), "${title}S${season}.${language}${rest}"),

	// Most Chinese anime releases contain additional brackets/separators for chinese and non-chinese titles, remove junk and replace with normal anime pattern
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s?★[^\[ -]+\s?)?\[?(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\]\[|\s*[_/·]\s*)){0,2}(?<title>[^\]]+?)\]?(?:\[\d{4}\])?\[第?(?<episode>[0-9]{1,4}(?:-[0-9]{1,4})?)(?:话|集)?(?: ?END|完| ?Fin)?\]`), "[${subgroup}] ${title} - ${episode} "),

	// Some Chinese anime releases contain both Chinese and English titles, remove the Chinese title first and if it has S0x as season number, convert it to Sx
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s)(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\s/\s))(?<title>[^\[\]]+?)(?:\s(?:S?(?<!\d+)((0)(?<season>\d)|(?<season>[1-9]\d))(?!\d+)))(?:[- ]+)(?<episode>[0-9]+(?:-[0-9]+)?)话?(?:END|完)?`), "[${subgroup}] ${title} S${season} - ${episode} "),

	// Some Chinese anime releases contain both English and Chinese titles, remove the Chinese title and replace with normal anime pattern
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s)(?:(?<title>[^\]]+?)(?:\s/\s))(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:[- ]+)(?<episode>[0-9]+(?:-[0-9]+)?(?![a-z]))话?(?:END|完)?`), "[${subgroup}] ${title} - ${episode} "),

	// Some Chinese anime releases contain both Chinese and English titles, remove the Chinese title and replace with normal anime pattern
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s)(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\s/\s))(?<title>[^\]]+?)(?:[- ]+)(?<episode>[0-9]+(?:-[0-9]+)?(?![a-z]))话?(?:END|完)?`), "[${subgroup}] ${title} - ${episode} "),

	// GM-Team releases with lots of square brackets
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:(?<chinesubgroup>\[(?=[^\]]*?[一-鿌])[^\]]*\])+)\[(?<title>[^\]]+?)\](?<junk>\[[^\]]+\])*\[(?<episode>[0-9]+(?:-[0-9]+)?)( END| Fin)?\]`), "[${subgroup}] ${title} - ${episode} "),

	// Some Chinese anime releases contain both Chinese and English titles separated by | instead of /, remove the Chinese title and replace with normal anime pattern
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\](?:\s)(?:(?<chinesetitle>(?=[^\]]*?[一-鿌])[^\]]*?)(?:\s\|\s))(?<title>[^\]]+?)(?:[- ]+)(?<episode>[0-9]+(?:-[0-9]+)?(?![a-z]))话?(?:END|完)?`), "[${subgroup}] ${title} - ${episode} "),

	// Spanish releases with information in brackets
	newReplace(rx.C(`^(?<title>.+?(?=[ ._-]\()).+?\((?<year>\d{4})\/(?<info>S[^\/]+)`), "${title} (${year}) - ${info} "),

	// Curator: fansub names with every part bracketed and spaced, "[Group] [Title] [05] [1080p]",
	// or the episode inside the title bracket, "[Group][Title - 05][1080p]". Upstream reads
	// an empty or "[Title" series title.
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\] \[(?<title>[^\[\]]+?)\] \[(?<episode>\d{2,3}(?:v\d)?)\]`), "[${subgroup}] ${title} - ${episode} "),
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\]\s?\[(?<title>[^\[\]]+?) - (?<episode>\d{2,3}(?:v\d)?)\]`), "[${subgroup}] ${title} - ${episode} "),

	// Curator: video metadata in brackets before the title, "[Group] (1920x1080 HEVC AAC) Title - 01".
	// Upstream reads the series title "( HEVC AAC) Title".
	newReplace(rx.C(`^\[(?<subgroup>[^\]]+)\] \((?<meta>[^()]*\d{3,4}x\d{3,4}[^()]*)\) (?<rest>.+)$`), "[${subgroup}] ${rest} (${meta})"),

	// Curator: Russian tracker numbering, "Title / Title [TV-2] [01-23 из 23]", "[TV] [1100]",
	// "[Group] Title [01 из 12]" ("из" is "of"; TV-2 is the second season). Upstream reads
	// the series title "Title [TV] [01" or a season pack.
	newReplace(rx.C(`^(?<subgroup>\[[^\]]+\] ?)?(?<title>[^\[\]]+?) ?\[TV-(?<season>\d{1,2})\] ?\[(?<episode>\d{1,4}(?:-\d{1,4})?)(?: из \d{1,4})?\]`), "${subgroup}${title} S${season}E${episode} "),
	newReplace(rx.C(`^(?<subgroup>\[[^\]]+\] ?)?(?<title>[^\[\]]+?) ?(?:\[TV\] ?\[(?<episode>\d{1,4}(?:-\d{1,4})?)(?: из \d{1,4})?\]|\[(?<episode>\d{1,4}(?:-\d{1,4})?) из \d{1,4}\])`), "${subgroup}${title} ${episode} "),
}

// pathPreSubstitutions apply to a file name before it is parsed as part of a path.
var pathPreSubstitutions = []regexReplace{
	// Season and episode number separated by a space (S02 01)
	newReplace(rx.I(`(?<separator>^|[-_. ])S(?<season>(?<!\d+)\d{1,2}(?!\d+)) (?<episode>(?<!\d+)\d{1,2}(?!\d+))(?!\d+)`), "${separator}S${season}E${episode}"),
}

var (
	websitePrefix = newReplace(rx.I(`^(?:(?:\[|\()\s*)?(?:www\.)?[-a-z0-9-]{1,256}\.(?<!Naruto-Kun\.)(?:[a-z]{2,6}\.[a-z]{2,6}|xn--[a-z0-9-]{4,}|[a-z]{2,})\b(?:\s*(?:\]|\))|[ -]{2,})[ -]*`), "")

	websitePostfix = newReplace(rx.I(`(?:\[\s*)?(?:www\.)?[-a-z0-9-]{1,256}\.(?:xn--[a-z0-9-]{4,}|[a-z]{2,6})\b(?:\s*\])$`), "")

	cleanTorrentSuffix = newReplace(rx.I(`\[(?:ettv|rartv|rarbg|cttv|publichd)\]$`), "")
)

var fileExtensionRegex = rx.I(`\.[a-z0-9]{2,4}$`)

// removableExtensions are the media (MediaFileExtensions) and Usenet
// extensions Sonarr strips from a release name. Others (".nfo", ".srt", ...)
// stay, so they still reach the patterns.
var removableExtensions = map[string]bool{
	".webm": true, ".m4v": true, ".3gp": true, ".nsv": true, ".ty": true, ".strm": true,
	".rm": true, ".rmvb": true, ".m3u": true, ".ifo": true, ".mov": true, ".qt": true,
	".divx": true, ".xvid": true, ".bivx": true, ".nrg": true, ".pva": true, ".wmv": true,
	".asf": true, ".asx": true, ".ogm": true, ".ogv": true, ".m2v": true, ".avi": true,
	".bin": true, ".dat": true, ".dvr-ms": true, ".mpg": true, ".mpeg": true, ".mp4": true,
	".avc": true, ".vp3": true, ".svq3": true, ".nuv": true, ".viv": true, ".dv": true,
	".fli": true, ".flv": true, ".wpl": true, ".img": true, ".iso": true, ".vob": true,
	".mkv": true, ".ts": true, ".wtv": true, ".m2ts": true,
	".par2": true, ".nzb": true,
}

// RemoveFileExtension strips a trailing video or Usenet file extension
// (".mkv", ".nzb", ...) and leaves any other suffix alone.
func RemoveFileExtension(title string) string {
	return fileExtensionRegex.ReplaceFunc(title, func(m *rx.Match) string {
		if removableExtensions[strings.ToLower(m.String())] {
			return ""
		}
		return m.String()
	})
}
