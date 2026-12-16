// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/LanguageParser.cs. Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: the per-group if-chains are tables walked in the same
// order; no logging; ParseSeries refuses titles over rx.MaxNameLength.

package language

import (
	"strings"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/rx"
)

const sonarrLanguagesOnly = `(?<english>\b(?:ing|eng)\b)|(?<italian>\b(?:ita|italian)\b)|(?<german>(?:swiss)?german\b|videomann|ger[. ]dub|\bger\b)|(?<flemish>flemish)|(?<greek>greek)|(?<french>(?:_|\b)(?:FR|VF|VF2|VFF|VFI|VFQ|TRUEFRENCH|FRENCH|FRE|FRA)(?:_|\b))|(?<russian>\b(?:rus|ru)\b)|(?<hungarian>\b(?:HUNDUB|HUN)\b)|(?<hebrew>\bHebDub\b)|(?<polish>\b(?:PL\W?DUB|DUB\W?PL|LEK\W?PL|PL\W?LEK)\b)|(?<chinese>\[(?:CH[ST]|BIG5|GB)\]|简|繁|字幕|国语音轨[.+])|(?<bulgarian>\bbgaudio\b)|(?<spanish>\b(?:español|castellano|esp|spa(?!\(Latino\)))\b)|(?<ukrainian>\b(?:\dx?)?(?:ukr))|(?<thai>\b(?:THAI)\b)|(?<romanian>\b(?:RoDubbed|ROMANIAN)\b)|(?<catalan>[-,. ]cat[. ](?:DD|subs)|\b(?:catalan|catalán)\b)|(?<latvian>\b(?:lat|lav|lv)\b)|(?<turkish>\b(?:tur)\b)|(?<urdu>\burdu\b)|(?<romansh>\b(?:romansh|rumantsch|romansch)\b)|(?<georgian>\b(?:geo|ka|kat|georgian)\b)|(?<irish>\b(?:irish|gaeilge)\b)|(?<japanese>\(JA\)|JAP|JPN)|(?<portuguese>[_. ]por[_. ])|(?<original>\b(?:orig|original)\b)`

var (
	sonarrCleanSeriesTitle = rx.I(`.*?[_. ](S\d{2}(?:E\d{2,4})*[_. ].*)`)

	sonarrLanguageRegex = rx.I(`(?:` + sonarrLanguagesOnly + `)(?!(?:[-_. ](?:` + sonarrLanguagesOnly + `))*[-_. ]subs?)`)

	sonarrCaseSensitiveLanguageRegex = rx.C(`(?:(?i)(?<!SUB[\W|_|^]))(?:(?<lithuanian>\bLT\b)|(?<czech>\bCZ\b)|(?<polish>\bPL\b)|(?<bulgarian>\bBG\b)|(?<slovak>\bSK\b)|(?<german>\bDE\b))(?:(?i)(?![\W|_|^]SUB))`)

	germanDualLanguageRegex  = rx.I(`(?<!WEB[-_. ]?)\bDL\b`)
	germanMultiLanguageRegex = rx.I(`\bML\b`)
)

// wordRule adds lang when the lower-cased title contains any of words.
type wordRule struct {
	words []string
	lang  Language
}

// groupRule adds lang when the named regex group took part in a match.
type groupRule struct {
	group string
	lang  Language
}

var sonarrWords = []wordRule{
	{[]string{"spanish"}, Spanish},
	{[]string{"danish"}, Danish},
	{[]string{"dutch"}, Dutch},
	{[]string{"japanese"}, Japanese},
	{[]string{"icelandic"}, Icelandic},
	{[]string{"mandarin", "cantonese", "chinese"}, Chinese},
	{[]string{"korean"}, Korean},
	{[]string{"russian"}, Russian},
	{[]string{"polish"}, Polish},
	{[]string{"vietnamese"}, Vietnamese},
	{[]string{"swedish"}, Swedish},
	{[]string{"norwegian"}, Norwegian},
	{[]string{"finnish"}, Finnish},
	{[]string{"turkish"}, Turkish},
	{[]string{"portuguese"}, Portuguese},
	{[]string{"hungarian"}, Hungarian},
	{[]string{"hebrew"}, Hebrew},
	{[]string{"arabic"}, Arabic},
	{[]string{"hindi"}, Hindi},
	{[]string{"malayalam"}, Malayalam},
	{[]string{"ukrainian"}, Ukrainian},
	{[]string{"bulgarian"}, Bulgarian},
	{[]string{"slovak"}, Slovak},
	{[]string{"brazilian", "dublado"}, PortugueseBrazil},
	{[]string{"latino"}, SpanishLatino},
	{[]string{"latvian"}, Latvian},
	{[]string{"azerbaijani", "azerbaijan"}, Azerbaijani},
	{[]string{"uzbek", "uzbekistan"}, Uzbek},
}

var sonarrCaseSensitiveGroups = []groupRule{
	{"lithuanian", Lithuanian},
	{"czech", Czech},
	{"polish", Polish},
	{"bulgarian", Bulgarian},
	{"slovak", Slovak},
	{"german", German},
}

// Upstream also checks a "dutch" group, which the regex doesn't have.
var sonarrGroups = []groupRule{
	{"english", English},
	{"italian", Italian},
	{"german", German},
	{"flemish", Flemish},
	{"greek", Greek},
	{"french", French},
	{"russian", Russian},
	{"hungarian", Hungarian},
	{"hebrew", Hebrew},
	{"polish", Polish},
	{"chinese", Chinese},
	{"bulgarian", Bulgarian},
	{"ukrainian", Ukrainian},
	{"spanish", Spanish},
	{"thai", Thai},
	{"romanian", Romanian},
	{"catalan", Catalan},
	{"latvian", Latvian},
	{"turkish", Turkish},
	{"urdu", Urdu},
	{"romansh", Romansh},
	{"georgian", Georgian},
	{"irish", Irish},
	{"japanese", Japanese},
	{"portuguese", Portuguese},
	{"original", Original},
}

// ParseSeries returns the languages in a release name the way Sonarr's
// LanguageParser.ParseLanguages does: never empty (Unknown when nothing is
// recognised), without duplicates, in the order upstream adds them.
//
// Sonarr's full parser passes only the part of the name after the episode
// numbers (ReleaseTokens); callers that have it should pass that.
//
// Curator: a title over rx.MaxNameLength characters returns [Unknown]
// without being read; one pattern here slows down sharply on long input.
func ParseSeries(title string) []Language {
	if utf8.RuneCountInString(title) > rx.MaxNameLength {
		return []Language{Unknown}
	}
	if sonarrCleanSeriesTitle.IsMatch(title) {
		title = sonarrCleanSeriesTitle.Replace(title, "$1")
	}
	lower := strings.ToLower(title)

	var langs []Language
	langs = addWords(langs, lower, sonarrWords)

	if m := sonarrCaseSensitiveLanguageRegex.Match(title); m != nil {
		langs = addGroups(langs, m, sonarrCaseSensitiveGroups)
	}
	for _, m := range sonarrLanguageRegex.Matches(title) {
		langs = addGroups(langs, m, sonarrGroups)
	}

	if strings.Contains(lower, "english") {
		langs = append(langs, English)
	}

	return finish(langs, title)
}

func addWords(langs []Language, lower string, rules []wordRule) []Language {
	for _, r := range rules {
		for _, w := range r.words {
			if strings.Contains(lower, w) {
				langs = append(langs, r.lang)
				break
			}
		}
	}
	return langs
}

func addGroups(langs []Language, m *rx.Match, rules []groupRule) []Language {
	for _, r := range rules {
		if m.Has(r.group) {
			langs = append(langs, r.lang)
		}
	}
	return langs
}

// finish is the shared tail of both apps' ParseLanguages: Unknown when
// empty, the German DL/ML rule, then duplicates removed keeping the first.
func finish(langs []Language, title string) []Language {
	if len(langs) == 0 {
		langs = append(langs, Unknown)
	}

	if len(langs) == 1 && langs[0] == German {
		if germanDualLanguageRegex.IsMatch(title) {
			langs = append(langs, Original)
		} else if germanMultiLanguageRegex.IsMatch(title) {
			langs = append(langs, Original, English)
		}
	}

	out := make([]Language, 0, len(langs))
	for _, l := range langs {
		dup := false
		for _, o := range out {
			if o == l {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, l)
		}
	}
	return out
}
