package naming

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	scenify    = rx.I(`(?<=\s)(,|<|>|\/|\\|;|:|'|"|\||` + "`" + `|’|~|!|\?|@|$|%|^|\*|-|_|=){1}(?=\s)|('|` + "`" + `|’|:|\?|,)(?=(?:(?:s|m|t|ve|ll|d|re)\s)|\s|$)|(\(|\)|\[|\]|\{|\})`)
	article    = regexp.MustCompile(`(?i)^(The|An|A) (.*?)((?: *\([^)]+\))*)$`)
	yearAtEnd  = regexp.MustCompile(`\(\d{4}\)$`)
	partAtEnd  = regexp.MustCompile(`(?i)(?::?\s?(?:\(\d+\)|(?:Part|Pt\.?)\s?\d+))$`)
	ordinal    = rx.I(`((?:\b|_)\d{1,3}(?:st|th|rd|nd|mm)(?:\b|_))`)
	inCapitals = rx.I(`((?:\b|_)(?:IMAX|3D|SDR|HDR|DV)(?:\b|_))`)
)

func cleanTitle(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "&", "and"), "/", " ")
	return parser.RemoveDiacritics(scenify.Replace(s, ""))
}

func titleThe(s string) string { return article.ReplaceAllString(s, "$2, $1$3") }

func cleanTitleThe(s string) string {
	if m := article.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(cleanTitle(m[2])) + ", " + m[1] + cleanTitle(m[3])
	}
	return cleanTitle(s)
}

// titleYear adds the year, unless the title has one, even another one.
func titleYear(s string, year int) string {
	if year == 0 || yearAtEnd.MatchString(s) {
		return s
	}
	return fmt.Sprintf("%s (%d)", s, year)
}

func cleanTitleTheYear(s string, year int) string {
	if y := yearAtEnd.FindString(s); y != "" {
		return cleanTitleThe(strings.TrimSpace(withoutYear(s))) + " " + y[1:5]
	}
	if year == 0 {
		return cleanTitleThe(s)
	}
	return fmt.Sprintf("%s %d", cleanTitleThe(s), year)
}

func withoutYear(s string) string { return strings.TrimSpace(yearAtEnd.ReplaceAllString(s, "")) }

// firstCharacter is the first or second character, or _ if neither is a
// letter or digit.
func firstCharacter(s string) string {
	for i, r := range []rune(titleThe(s)) {
		if i < 2 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return string([]rune(parser.RemoveDiacritics(strings.ToUpper(string(r))))[:1])
		}
	}
	return "_"
}

func edition(s string) string {
	before := ' '
	s = strings.Map(func(r rune) rune {
		start := !unicode.IsLetter(before) && before != '\'' && before != '’'
		before = r
		if start {
			return unicode.ToTitle(r)
		}
		return r
	}, strings.ToLower(s))
	s = ordinal.ReplaceFunc(s, func(m *rx.Match) string { return strings.ToLower(m.String()) })
	return inCapitals.ReplaceFunc(s, func(m *rx.Match) string { return strings.ToUpper(m.String()) })
}

// episodeTitles are the titles of a file's episodes, once each: the parts of
// a story in parts share one.
func episodeTitles(episodes []Episode, clean bool) (out []string) {
	add := func(cleanup func(string) string) {
		for _, e := range episodes {
			t := cleanup(strings.TrimRight(text(e.Name), " .?"))
			if clean {
				t = cleanTitle(t)
			}
			seen := t == ""
			for _, o := range out {
				seen = seen || o == t
			}
			if !seen {
				out = append(out, t)
			}
		}
	}
	if len(episodes) > 1 {
		add(func(s string) string { return strings.TrimSpace(partAtEnd.ReplaceAllString(s, "")) })
	}
	if len(out) == 0 {
		add(func(s string) string { return s })
	}
	return out
}
