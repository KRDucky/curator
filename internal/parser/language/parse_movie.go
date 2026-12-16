// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/LanguageParser.cs. Copyright the Radarr contributors. GPL-3.0.
// Curator changes: the per-group if-chains are tables walked in the same
// order; no logging.

package language

import (
	"strings"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	radarrLanguageRegex = rx.New(`(?:\W|_|^)(?<english>\beng\b)|
	(?<italian>\b(?:ita|italian)\b)|
	(?<german>(?:swiss)?german\b|videomann|ger[. ]dub|\bger\b)|
	(?<flemish>flemish)|
	(?<bulgarian>bgaudio)|
	(?<romanian>rodubbed)|
	(?<brazilian>\b(dublado|pt-BR)\b)|
	(?<greek>greek)|
	(?<french>\b(?:FR|VO|VF|VFF|VFQ|VFI|VF2|TRUEFRENCH|FRENCH|FRE|FRA)\b)|
	(?<russian>\b(?:rus|ru)\b)|
	(?<hungarian>\b(?:HUNDUB|HUN)\b)|
	(?<hebrew>\b(?:HebDub|HebDubbed)\b)|
	(?<polish>\b(?:PL\W?DUB|DUB\W?PL|LEK\W?PL|PL\W?LEK)\b)|
	(?<chinese>\[(?:CH[ST]|BIG5|GB)\]|简|繁|字幕)|
	(?<ukrainian>(?:(?:\dx)?UKR))|
	(?<spanish>\b(?:español|castellano)\b)|
	(?<catalan>\b(?:catalan?|catalán|català)\b)|
	(?<latvian>\b(?:lat|lav|lv)\b)|
	(?<telugu>\btel\b)|
	(?<vietnamese>\bVIE\b)|
	(?<japanese>\bJAP\b)|
	(?<korean>\bKOR\b)|
	(?<urdu>\burdu\b)|
	(?<romansh>\b(?:romansh|rumantsch|romansch)\b)|
	(?<mongolian>\b(?:mongolian|khalkha)\b)|
	(?<georgian>\b(?:georgian|geo|ka|kat)\b)|
	(?<irish>\b(?:irish|gaeilge)\b)|
	(?<original>\b(?:orig|original)\b)`, rx.IgnoreCase|rx.IgnorePatternWhitespace)

	radarrCaseSensitiveLanguageRegex = rx.New(`(?:(?i)(?<!SUB[\W|_|^]))(?:(?<english>\bEN\b)|
	(?<lithuanian>\bLT\b)|
	(?<czech>\bCZ\b)|
	(?<polish>\bPL\b)|
	(?<bulgarian>\bBG\b)|
	(?<slovak>\bSK\b)|
	(?<german>\bDE\b)|
	(?<spanish>\b(?<!DTS[._ -])ES\b))(?:(?i)(?![\W|_|^]SUB))`, rx.IgnorePatternWhitespace)
)

var radarrWords = []wordRule{
	{[]string{"english"}, English},
	{[]string{"spanish"}, Spanish},
	{[]string{"danish"}, Danish},
	{[]string{"dutch"}, Dutch},
	{[]string{"japanese"}, Japanese},
	{[]string{"icelandic"}, Icelandic},
	{[]string{"mandarin", "cantonese", "chinese"}, Chinese},
	{[]string{"korean"}, Korean},
	{[]string{"russian"}, Russian},
	{[]string{"romanian"}, Romanian},
	{[]string{"hindi"}, Hindi},
	{[]string{"arabic"}, Arabic},
	{[]string{"thai"}, Thai},
	{[]string{"bulgarian"}, Bulgarian},
	{[]string{"polish"}, Polish},
	{[]string{"vietnamese"}, Vietnamese},
	{[]string{"swedish"}, Swedish},
	{[]string{"norwegian"}, Norwegian},
	{[]string{"finnish"}, Finnish},
	{[]string{"turkish"}, Turkish},
	{[]string{"portuguese"}, Portuguese},
	{[]string{"brazilian"}, PortugueseBrazil},
	{[]string{"hungarian"}, Hungarian},
	{[]string{"hebrew"}, Hebrew},
	{[]string{"ukrainian"}, Ukrainian},
	{[]string{"persian"}, Persian},
	{[]string{"bengali"}, Bengali},
	{[]string{"slovak"}, Slovak},
	{[]string{"latvian"}, Latvian},
	{[]string{"latino"}, SpanishLatino},
	{[]string{"tamil"}, Tamil},
	{[]string{"telugu"}, Telugu},
	{[]string{"malayalam"}, Malayalam},
	{[]string{"kannada"}, Kannada},
	{[]string{"albanian"}, Albanian},
	{[]string{"afrikaans"}, Afrikaans},
	{[]string{"marathi"}, Marathi},
	{[]string{"tagalog"}, Tagalog},
}

var radarrCaseSensitiveGroups = []groupRule{
	{"english", English},
	{"lithuanian", Lithuanian},
	{"czech", Czech},
	{"polish", Polish},
	{"bulgarian", Bulgarian},
	{"slovak", Slovak},
	{"spanish", Spanish},
	{"german", German},
}

// Upstream also checks a "dutch" group, which the regex doesn't have.
var radarrGroups = []groupRule{
	{"english", English},
	{"italian", Italian},
	{"german", German},
	{"flemish", Flemish},
	{"greek", Greek},
	{"french", French},
	{"russian", Russian},
	{"bulgarian", Bulgarian},
	{"brazilian", PortugueseBrazil},
	{"hungarian", Hungarian},
	{"hebrew", Hebrew},
	{"polish", Polish},
	{"chinese", Chinese},
	{"spanish", Spanish},
	{"catalan", Catalan},
	{"ukrainian", Ukrainian},
	{"latvian", Latvian},
	{"romanian", Romanian},
	{"telugu", Telugu},
	{"vietnamese", Vietnamese},
	{"japanese", Japanese},
	{"korean", Korean},
	{"urdu", Urdu},
	{"romansh", Romansh},
	{"mongolian", Mongolian},
	{"georgian", Georgian},
	{"irish", Irish},
	{"original", Original},
}

// ParseMovie returns the languages in a release name the way Radarr's
// LanguageParser.ParseLanguages does: never empty (Unknown when nothing is
// recognised), without duplicates, in the order upstream adds them.
//
// Radarr's full parser passes a simplified name with the movie title
// replaced by "A Movie" and the release group by "RlsGrp"; callers that have
// it should pass that, so words in the title or group aren't read as
// languages. It doesn't limit the length of title: callers must cap
// untrusted input at rx.MaxNameLength (the full movie parser does).
func ParseMovie(title string) []Language {
	lower := strings.ToLower(title)

	var langs []Language
	langs = addWords(langs, lower, radarrWords)

	for _, m := range radarrCaseSensitiveLanguageRegex.Matches(title) {
		langs = addGroups(langs, m, radarrCaseSensitiveGroups)
	}
	for _, m := range radarrLanguageRegex.Matches(title) {
		langs = addGroups(langs, m, radarrGroups)
	}

	return finish(langs, title)
}
