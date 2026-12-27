package rx

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// PatternTimeout bounds one match of a Pattern (times RaceSlowdown). It is
// longer than Timeout because running out of time here has a consequence: the
// caller has to report that it couldn't decide.
const PatternTimeout = 100 * time.Millisecond

// maxPatternLength is the longest Pattern in characters. The longest in
// TRaSH-Guides and Dictionarry has about 1,100.
const maxPatternLength = 10_000

// ErrTimeout means a Pattern ran out of time, so whether it matches is
// unknown.
var ErrTimeout = errors.New("the pattern took too long")

// Pattern is a regular expression that isn't Curator's own: from a guide,
// pasted JSON or the user. Unlike Regex it can fail to compile, and it reports
// a timeout instead of calling it no match.
//
// It ignores case and matches as .NET does, down to counting characters
// outside the BMP (emoji) as two. It is safe for concurrent use.
type Pattern struct {
	source string
	re     *regexp2.Regexp
}

// Compile compiles a pattern. It refuses what .NET refuses, and the few
// constructs that the engine can't run as .NET would, so that a pattern that
// compiles means the same in Sonarr and Radarr.
func Compile(pattern string) (*Pattern, error) {
	switch {
	case !utf8.ValidString(pattern):
		return nil, errors.New("the pattern isn't valid UTF-8")
	case strings.ContainsRune(pattern, 0):
		return nil, errors.New("the pattern contains a NUL character")
	case strings.TrimSpace(pattern) == "":
		return nil, errors.New("the pattern is empty")
	case utf8.RuneCountInString(pattern) > maxPatternLength:
		return nil, fmt.Errorf("the pattern is too long (over %d characters)", maxPatternLength)
	}
	if err := checkDotNet(pattern); err != nil {
		return nil, err
	}
	re, err := regexp2.Compile(escapeAstral(pattern), IgnoreCase)
	if err != nil {
		return nil, fmt.Errorf("the pattern can't be read: %s", strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	re.MatchTimeout = PatternTimeout * RaceSlowdown
	return &Pattern{source: pattern, re: re}, nil
}

// String returns the pattern as given to Compile.
func (p *Pattern) String() string { return p.source }

// Find looks for the first match in s and returns the matched text. A
// non-nil error means the outcome is unknown.
func (p *Pattern) Find(s string) (text string, ok bool, err error) {
	m, err := p.re.FindRunesMatch(utf16Runes(s))
	if err != nil {
		// Running out of time is the only error regexp2 has here.
		return "", false, ErrTimeout
	}
	if m == nil {
		return "", false, nil
	}
	return fromUTF16Runes(m.Runes()), true, nil
}

// utf16Runes gives s as UTF-16 code units, one per rune, which is how .NET
// sees a string.
func utf16Runes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if hi, lo := utf16.EncodeRune(r); hi != utf8.RuneError {
			out = append(out, hi, lo)
		} else {
			out = append(out, r)
		}
	}
	return out
}

func fromUTF16Runes(units []rune) string {
	u := make([]uint16, len(units))
	for i, r := range units {
		u[i] = uint16(r)
	}
	return string(utf16.Decode(u))
}

// escapeAstral writes characters outside the BMP as their two UTF-16 units.
func escapeAstral(pattern string) string {
	var b strings.Builder
	escaped := false
	for _, r := range pattern {
		hi, lo := utf16.EncodeRune(r)
		if hi == utf8.RuneError {
			b.WriteRune(r)
			escaped = r == '\\' && !escaped
			continue
		}
		if !escaped {
			b.WriteByte('\\')
		}
		fmt.Fprintf(&b, `u%04X\u%04X`, hi, lo)
		escaped = false
	}
	return b.String()
}

// generalCategories are the names .NET knows in \p{...}, apart from blocks.
var generalCategories = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range strings.Fields("L Lu Ll Lt Lm Lo M Mn Mc Me N Nd Nl No P Pc Pd Ps Pe Pi Pf Po S Sm Sc Sk So Z Zs Zl Zp C Cc Cf Cs Co Cn") {
		m[c] = true
	}
	return m
}()

// checkDotNet refuses constructs on which regexp2 and .NET differ. regexp2
// adds syntax from other engines, and lacks .NET's named Unicode blocks.
func checkDotNet(pattern string) error {
	inClass := 0
	for i := 0; i < len(pattern); i++ {
		switch rest := pattern[i:]; {
		case rest[0] == '\\' && len(rest) > 1:
			i++
			switch rest[1] {
			case 'x':
				if strings.HasPrefix(rest[2:], "{") {
					return errors.New(`the pattern uses \x{...}, which .NET doesn't have; write \xHH or \uHHHH`)
				}
			case 'p', 'P':
				if err := checkCategory(rest); err != nil {
					return err
				}
			}
		case rest[0] == '[' && (inClass == 0 || pattern[i-1] == '-'):
			// Inside a class only "-[" opens another one (a subtraction).
			inClass++
			if strings.HasPrefix(rest[1:], "^") {
				i++
			}
			if strings.HasPrefix(pattern[i+1:], "]") {
				i++ // a leading ] is an ordinary character
			}
		case rest[0] == ']' && inClass > 0:
			inClass--
		case inClass == 0 && strings.HasPrefix(rest, "(?"):
			options := rest[2:]
			end := strings.IndexFunc(options, func(r rune) bool { return r != '-' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') })
			if end >= 0 && (options[end] == ')' || options[end] == ':') && strings.Trim(strings.ToLower(options[:end]), "imnsx-") != "" {
				return fmt.Errorf("the pattern uses (?%s), and .NET only has the options i, m, n, s and x", options[:end])
			}
		}
	}
	return nil
}

// checkCategory checks a \p or \P at the start of rest.
func checkCategory(rest string) error {
	name, _, closed := strings.Cut(strings.TrimPrefix(rest[2:], "{"), "}")
	switch {
	case !strings.HasPrefix(rest[2:], "{") || !closed:
		return fmt.Errorf(`the pattern has a %s without {name}`, rest[:2])
	case strings.HasPrefix(name, "Is"):
		return fmt.Errorf(`the pattern uses the Unicode block %q, which Curator can't match; write a range such as [\u0370-\u03FF]`, name)
	case !generalCategories[name]:
		return fmt.Errorf("%q isn't a Unicode category in .NET", name)
	}
	return nil
}
