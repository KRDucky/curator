// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/LanguageParser.cs (subtitle methods) and
// src/NzbDrone.Core/Parser/Model/SubtitleTitleInfo.cs.
// Copyright the Sonarr contributors. GPL-3.0.
// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// the same files. Copyright the Radarr contributors. GPL-3.0.
// Curator changes: the subtitle regexes are identical in both apps and
// shared; only the ISO table and language list differ, hence the Series
// and Movie variants. Null strings become "". No logging. File names over
// rx.MaxNameLength characters aren't read (Unknown, no tags).

package language

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	subtitleLanguageRegex      = rx.I(`.+?([-_. ](?<tags>forced|foreign|default|cc|psdh|sdh))*[-_. ](?<iso_code>[a-z]{2,3})([-_. ](?<tags>forced|foreign|default|cc|psdh|sdh))*$`)
	subtitleLanguageTitleRegex = rx.I(`.+?(\.((?<tags1>forced|foreign|default|cc|psdh|sdh)|(?<iso_code>[a-z]{2,3})))*[-_. ](?<title>[^.]*)(\.((?<tags2>forced|foreign|default|cc|psdh|sdh)|(?<iso_code>[a-z]{2,3})))*$`)
	subtitleTitleRegex         = rx.C(`^((?<title>.+) - )?(?<copy>(?<!\d+)\d{1,3}(?!\d+))$`)
)

// SubtitleInfo is upstream's SubtitleTitleInfo: what a subtitle file name
// says about its language, tags and track title.
type SubtitleInfo struct {
	// Language is the subtitle language, Unknown when none is recognised.
	Language Language
	// Tags are the lower-cased flags (forced, foreign, default, cc, psdh,
	// sdh), in file-name order. Never nil.
	Tags []string
	// RawTitle is the track title as written, "" when the name has none.
	RawTitle string
	// Title is RawTitle without a trailing " - N" copy number.
	Title string
	// Copy is that copy number, 0 when absent.
	Copy int
	// TitleFirst is true when no tag comes before the title.
	TitleFirst bool
}

type app struct {
	iso  *isoTable
	list []Language
}

var (
	sonarr = app{iso: &isoSonarr, list: sonarrAll}
	radarr = app{iso: &isoRadarr, list: radarrAll}
)

// SubtitleLanguageSeries is Sonarr's LanguageParser.ParseSubtitleLanguage:
// the language of a subtitle file ("Show.S01E01.en.forced.srt" is English).
func SubtitleLanguageSeries(fileName string) Language { return sonarr.subtitleLanguage(fileName) }

// SubtitleLanguageMovie is Radarr's LanguageParser.ParseSubtitleLanguage.
func SubtitleLanguageMovie(fileName string) Language { return radarr.subtitleLanguage(fileName) }

// SubtitleInfoSeries is Sonarr's ParseSubtitleLanguageInformation: language,
// tags and track title ("Show.S01E01.Commentary.en.srt").
func SubtitleInfoSeries(fileName string) SubtitleInfo { return sonarr.subtitleInfo(fileName) }

// SubtitleInfoMovie is Radarr's ParseSubtitleLanguageInformation.
func SubtitleInfoMovie(fileName string) SubtitleInfo { return radarr.subtitleInfo(fileName) }

// SubtitleTags is ParseLanguageTags (the same in both apps): the lower-cased
// flags next to the language code, such as "forced" and "sdh". Never nil.
func SubtitleTags(fileName string) []string {
	tags := []string{}
	if tooLong(fileName) {
		return tags
	}
	m := subtitleLanguageRegex.Match(fileNameWithoutExtension(fileName))
	if m == nil {
		return tags
	}
	for _, t := range m.Captures("tags") {
		if t != "" {
			tags = append(tags, strings.ToLower(t))
		}
	}
	return tags
}

func (a app) subtitleLanguage(fileName string) Language {
	if tooLong(fileName) {
		return Unknown
	}
	simple := fileNameWithoutExtension(fileName)
	if m := subtitleLanguageRegex.Match(simple); m != nil {
		if l, ok := a.iso.find(strings.ToLower(m.Group("iso_code"))); ok {
			return l
		}
		return Unknown
	}
	for _, l := range a.list {
		if hasSuffixFold(simple, l.Name) {
			return l
		}
	}
	return Unknown
}

func (a app) subtitleInfo(fileName string) SubtitleInfo {
	if tooLong(fileName) {
		return SubtitleInfo{Language: Unknown, Tags: []string{}}
	}
	m := subtitleLanguageTitleRegex.Match(fileNameWithoutExtension(fileName))
	if m == nil || !m.Has("title") || len(m.Captures("iso_code")) != 1 {
		return SubtitleInfo{
			Language: a.subtitleLanguage(fileName),
			Tags:     SubtitleTags(fileName),
		}
	}

	lang, ok := a.iso.find(strings.ToLower(m.Group("iso_code")))
	if !ok {
		lang = Unknown
	}

	tags1 := m.Captures("tags1")
	tags := []string{}
	for _, t := range append(tags1, m.Captures("tags2")...) {
		if t != "" {
			tags = append(tags, strings.ToLower(t))
		}
	}

	info := SubtitleInfo{
		Language:   lang,
		Tags:       tags,
		RawTitle:   m.Group("title"),
		TitleFirst: len(tags1) == 0,
	}
	info.Title, info.Copy = splitCopy(info.RawTitle)
	return info
}

// splitCopy is UpdateTitleAndCopyFromTitle: "Commentary - 2" is title
// "Commentary", copy 2; a bare "2" is copy 2 with no title.
func splitCopy(raw string) (title string, cp int) {
	m := subtitleTitleRegex.Match(raw)
	if m == nil {
		return raw, 0
	}
	n, err := strconv.Atoi(m.Group("copy"))
	if err != nil {
		return raw, 0
	}
	return m.Group("title"), n
}

// fileNameWithoutExtension is .NET's Path.GetFileNameWithoutExtension on
// Linux: the part after the last "/", minus everything from its last ".".
func fileNameWithoutExtension(path string) string {
	name := path[strings.LastIndexByte(path, '/')+1:]
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[:i]
	}
	return name
}

// hasSuffixFold is EndsWith with StringComparison.OrdinalIgnoreCase.
func hasSuffixFold(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

// tooLong reports whether a file name is over rx.MaxNameLength characters;
// the subtitle patterns slow down on long crafted names.
func tooLong(name string) bool { return utf8.RuneCountInString(name) > rx.MaxNameLength }
