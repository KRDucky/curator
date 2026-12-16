// Curator's own code (not ported): every title a release name carries, in
// native script and Latin, for matching a release by any of a title's names
// (docs/DESIGN.md "Only matching releases are offered").
//
// Sonarr's Chinese pre-substitutions drop the native title, and names that
// put a native title next to a Latin one without " / " ("葬送的芙莉莲 Sousou
// no Frieren", "Dandadan - 膽大黨", "葬送的芙莉莲/Sousou no Frieren") come out
// as one mixed series title. Here the native titles are kept and split off:
// SeriesTitle is the Latin title (as Sonarr's pre-substitutions leave it) and
// SeriesTitleInfo.AllTitles lists every title.

package parser

import (
	"slices"
	"strings"
	"unicode"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	// nativeTitleJunkRegex matches bracket tags Chinese groups put among the
	// titles: airing season ("10月新番"), "国漫", recruiting notes.
	nativeTitleJunkRegex = rx.C(`新番|国漫|番剧|字幕|招募|合集|^\d{1,2}月$`)

	// mediaTypeTagRegex is a trailing "(ONA)" style tag: the kind of release,
	// not another title.
	mediaTypeTagRegex = rx.I(`\s+\((?:ONA|OVA|OAD|TV)\)$`)

	// titlePartSeparatorRegex splits a title at " / ", "/", " | " and "|".
	titlePartSeparatorRegex = rx.C(`\s*[/|]\s*`)
)

// script classes of a word in a title.
const (
	scriptNeutral = iota // no letters: digits, punctuation, "-"
	scriptLatin
	scriptNative // has a letter of another script (Han, Kana, Hangul, Cyrillic, ...)
)

func wordScript(w string) int {
	class := scriptNeutral
	for _, r := range w {
		if !unicode.IsLetter(r) {
			continue
		}
		if !unicode.Is(unicode.Latin, r) {
			return scriptNative
		}
		class = scriptLatin
	}
	return class
}

// isCJK reports whether s has Han, Kana or Hangul letters, the scripts whose
// titles groups write right next to the Latin title with only a space.
func isCJK(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	})
}

// hasScript reports whether s has a letter of the class (scriptLatin or
// scriptNative).
func hasScript(s string, class int) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) && unicode.Is(unicode.Latin, r) == (class == scriptLatin)
	})
}

// isSeparatorWord is a word that only separates two titles.
func isSeparatorWord(w string) bool {
	return strings.Trim(w, "-–—_·:~") == ""
}

// splitScriptRuns splits one title part into a Latin and a native title when
// it holds exactly one of each ("Dandadan - 膽大黨", "海贼王 One Piece").
// Without a separator word between them only a CJK title followed by a Latin
// title of two or more words is split, so "Магическая битва TV-2" and
// "ABC123 17研究所！" stay whole.
func splitScriptRuns(part string) []string {
	words := strings.Fields(part)
	type run struct {
		class int
		words []string
	}
	var runs []run
	separated := false
	for _, w := range words {
		c := wordScript(w)
		if c == scriptNative && latinLetters(w) > 0 {
			return []string{part} // "巴哈姆特之怒Anime": no clear boundary
		}
		if len(runs) == 0 && c != scriptNeutral {
			runs = append(runs, run{class: c, words: []string{w}})
			continue
		}
		if c == scriptNeutral {
			if len(runs) == 0 {
				runs = append(runs, run{class: scriptNeutral})
			}
			runs[len(runs)-1].words = append(runs[len(runs)-1].words, w)
			continue
		}
		if len(runs) > 0 && (runs[len(runs)-1].class == c || runs[len(runs)-1].class == scriptNeutral) {
			runs[len(runs)-1].class = c
			runs[len(runs)-1].words = append(runs[len(runs)-1].words, w)
			continue
		}
		if prev := runs[len(runs)-1].words; len(prev) > 0 && isSeparatorWord(prev[len(prev)-1]) {
			separated = true
		}
		runs = append(runs, run{class: c, words: []string{w}})
	}
	if len(runs) != 2 {
		return []string{part}
	}
	out := make([]string, 0, 2)
	for _, r := range runs {
		// Separator words belong to neither title.
		ws := r.words
		for len(ws) > 0 && isSeparatorWord(ws[len(ws)-1]) {
			ws = ws[:len(ws)-1]
		}
		t := strings.TrimSpace(strings.Join(ws, " "))
		if t == "" {
			return []string{part}
		}
		out = append(out, t)
	}
	if !separated && (!isCJK(part) || runs[0].class != scriptNative || len(strings.Fields(out[1])) < 2) {
		return []string{part}
	}
	return out
}

func latinLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) && unicode.Is(unicode.Latin, r) {
			n++
		}
	}
	return n
}

// splitNativeTitles splits a series title that mixes native-script and
// Latin titles into its Latin titles and its native ones. It returns nil, nil
// when the title isn't such a mix; then Sonarr's own handling stands.
func splitNativeTitles(title string) (latin, native []string) {
	if !hasScript(title, scriptNative) || !hasScript(title, scriptLatin) {
		return nil, nil
	}
	for _, part := range titlePartSeparatorRegex.Split(title) {
		for _, t := range splitScriptRuns(strings.TrimSpace(part)) {
			switch {
			case t == "":
			case hasScript(t, scriptNative) && hasScript(t, scriptLatin):
				return nil, nil // still mixed: leave the title alone
			case hasScript(t, scriptNative):
				native = append(native, t)
			case hasScript(t, scriptLatin):
				latin = append(latin, t)
			default:
				return nil, nil // a part with no letters isn't a title
			}
		}
	}
	if len(latin) == 0 || len(native) == 0 {
		return nil, nil
	}
	return latin, native
}

// cleanNativeTitles trims the native titles a pre-substitution removed and
// drops tags that aren't titles.
func cleanNativeTitles(titles []string) []string {
	var out []string
	for _, t := range titles {
		t = strings.TrimSpace(strings.Trim(strings.TrimSpace(t), "★☆[]【】"))
		if t == "" || nativeTitleJunkRegex.IsMatch(t) || !hasScript(t, scriptNative) {
			continue
		}
		for _, p := range titlePartSeparatorRegex.Split(t) {
			if p = strings.TrimSpace(p); p != "" && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// addNativeTitles applies the title fixes to a parse: a mixed series title is
// split, and native titles a pre-substitution removed are added back.
// It also drops a trailing "(ONA)" tag, which upstream keeps in the series
// title and lists as a second title.
func addNativeTitles(info *EpisodeInfo, removed []string, m0 *rx.Match) {
	if t := mediaTypeTagRegex.Replace(info.SeriesTitle, ""); t != info.SeriesTitle && t != "" {
		info.SeriesTitle = t
		info.SeriesTitleInfo = seriesTitleInfo(t, m0)
	}
	native := cleanNativeTitles(removed)
	if latin, split := splitNativeTitles(info.SeriesTitle); latin != nil {
		info.SeriesTitle = strings.Join(latin, " / ")
		info.SeriesTitleInfo = seriesTitleInfo(info.SeriesTitle, m0)
		native = append(split, native...)
	}
	if len(native) == 0 {
		return
	}
	all := info.SeriesTitleInfo.AllTitles
	if len(all) == 0 {
		all = []string{info.SeriesTitleInfo.TitleWithoutYear}
	}
	for _, t := range native {
		if !slices.Contains(all, t) {
			all = append(all, t)
		}
	}
	info.SeriesTitleInfo.AllTitles = all
}
