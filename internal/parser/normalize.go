// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/Parser.cs (CleanSeriesTitle, NormalizeEpisodeTitle,
// NormalizeTitle, NormalizeImdbId, HasMultipleLanguages) and
// src/NzbDrone.Common/Extensions/StringExtensions.cs (RemoveDiacritics).
// Copyright the Sonarr contributors. GPL-3.0.
// Curator changes: RemoveDiacritics uses a built-in folding table instead of
// the Diacritical.Net package; title helpers are app-neutral so the movie
// parser can share them.

package parser

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	normalizeRegex = newReplace(rx.I(`((?:\b|_)(?<!^)([aà](?!$)|an|the|and|or|of)(?!$)(?:\b|_))|\W|_`), "")

	percentRegex = rx.C(`(?<=\b\d+)%`)

	specialEpisodeTitleRegexes = []*rx.Regex{
		rx.I(`\.S\d+E00\.(?<episodetitle>.+?)(?:\.(?:720p|1080p|2160p|HDTV|WEB|WEBRip|WEB-DL)\.|$)`),
		rx.I(`\.S\d+\.Special\.(?<episodetitle>.+?)(?:\.(?:720p|1080p|2160p|HDTV|WEB|WEBRip|WEB-DL)\.|$)`),
	}

	partRegex          = rx.C(`\(\d+\)$`)
	punctuationRegex   = rx.C(`[^\w\s]`)
	articleWordRegex   = rx.I(`^(a|an|the)\s`)
	duplicateSpaces    = rx.C(`\s{2,}`)
	imdbRegex          = rx.C(`^(\d{1,10}|(tt)\d{1,10})$`)
	multiLanguageRegex = rx.I(`[-_. \[](?<multi>multi|multilang|multilanguage)[-_. \]]`)
)

// CleanSeriesTitle reduces a title to the key Sonarr uses to compare series
// titles: lower case, no diacritics, no punctuation or spaces, and no "a",
// "an", "the", "and", "or", "of" except at the start or end. "3%" becomes
// "3percent". A title that is only digits is returned unchanged.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func CleanSeriesTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return title
	}

	// long.TryParse: optional surrounding white space and sign.
	if _, err := strconv.ParseInt(strings.TrimSpace(title), 10, 64); err == nil {
		return title
	}

	title = percentRegex.Replace(title, "percent")

	return RemoveDiacritics(strings.ToLower(normalizeRegex.Replace(title)))
}

// NormalizeEpisodeTitle prepares an episode title for comparison: for a
// "S01E00.Title" or "S01.Special.Title" name it keeps only the title, then
// drops a trailing "(1)", replaces punctuation with spaces and lower-cases.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func NormalizeEpisodeTitle(title string) string {
	for _, re := range specialEpisodeTitleRegexes {
		if m := re.Match(title); m != nil {
			title = m.Group("episodetitle")
			break
		}
	}

	title = partRegex.Replace(title, "")
	title = punctuationRegex.Replace(title, " ")
	title = duplicateSpaces.Replace(title, " ")

	return strings.ToLower(strings.TrimSpace(title))
}

// NormalizeTitle removes punctuation and a leading article and lower-cases
// the title.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func NormalizeTitle(title string) string {
	title = punctuationRegex.Replace(title, "")
	title = articleWordRegex.Replace(title, "")
	title = duplicateSpaces.Replace(title, " ")

	return strings.ToLower(strings.TrimSpace(title))
}

// NormalizeImdbID returns an IMDb ID as "tt" plus at least seven digits, or
// "" when id isn't one.
func NormalizeImdbID(id string) string {
	if !imdbRegex.IsMatch(id) {
		return ""
	}
	if len(id) > 2 {
		digits := strings.ReplaceAll(id, "tt", "")
		for len(digits) < 7 {
			digits = "0" + digits
		}
		return "tt" + digits
	}
	return ""
}

// HasMultipleLanguages reports whether the name is tagged MULTi / MultiLang.
func HasMultipleLanguages(title string) bool {
	return multiLanguageRegex.IsMatch(title)
}

// RemoveDiacritics folds accented Latin letters to their base letters
// ("à" -> "a", "ð" -> "d", "æ" -> "ae") and drops combining marks. Other
// scripts pass through unchanged.
func RemoveDiacritics(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if f, ok := diacriticFold[r]; ok {
			b.WriteString(f)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// diacriticFold follows the Latin-1 Supplement and Latin Extended-A rows of
// Diacritical.Net, the library Sonarr uses.
var diacriticFold = buildDiacriticFold()

func buildDiacriticFold() map[rune]string {
	groups := map[string]string{
		"A":  "ÀÁÂÃÄÅĀĂĄǍǞǠǺȀȂȦȺḀẠẢẤẦẨẪẬẮẰẲẴẶ",
		"a":  "àáâãäåāăąǎǟǡǻȁȃȧḁạảấầẩẫậắằẳẵặ",
		"AE": "ÆǢǼ", "ae": "æǣǽ",
		"C": "ÇĆĈĊČ", "c": "çćĉċč",
		"D": "ÐĎĐ", "d": "ðďđ",
		"E": "ÈÉÊËĒĔĖĘĚȄȆȨẸẺẼẾỀỂỄỆ",
		"e": "èéêëēĕėęěȅȇȩẹẻẽếềểễệ",
		"G": "ĜĞĠĢǦǴ", "g": "ĝğġģǧǵ",
		"H": "ĤĦ", "h": "ĥħ",
		"I": "ÌÍÎÏĨĪĬĮİǏȈȊỈỊ", "i": "ìíîïĩīĭįıǐȉȋỉị",
		"IJ": "Ĳ", "ij": "ĳ",
		"J": "Ĵ", "j": "ĵ",
		"K": "ĶǨ", "k": "ķĸǩ",
		"L": "ĹĻĽĿŁ", "l": "ĺļľŀł",
		"N": "ÑŃŅŇŊǸ", "n": "ñńņňŉŋǹ",
		"O":  "ÒÓÔÕÖØŌŎŐƠǑǪǬǾȌȎȪȬȮȰỌỎỐỒỔỖỘỚỜỞỠỢ",
		"o":  "òóôõöøōŏőơǒǫǭǿȍȏȫȭȯȱọỏốồổỗộớờởỡợ",
		"OE": "Œ", "oe": "œ",
		"R": "ŔŖŘȐȒ", "r": "ŕŗřȑȓ",
		"S": "ŚŜŞŠȘ", "s": "śŝşšș", "ss": "ß",
		"T": "ŢŤŦȚ", "t": "ţťŧț",
		"TH": "Þ", "th": "þ",
		"U": "ÙÚÛÜŨŪŬŮŰŲƯǓǕǗǙǛȔȖỤỦỨỪỬỮỰ",
		"u": "ùúûüũūŭůűųưǔǖǘǚǜȕȗụủứừửữự",
		"W": "Ŵ", "w": "ŵ",
		"Y": "ÝŶŸȲỲỴỶỸ", "y": "ýÿŷȳỳỵỷỹ",
		"Z": "ŹŻŽ", "z": "źżž",
	}
	m := make(map[rune]string)
	for base, chars := range groups {
		for _, r := range chars {
			m[r] = base
		}
	}
	return m
}
