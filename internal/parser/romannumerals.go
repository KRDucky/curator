// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/RomanNumerals/RomanNumeral.cs, RomanNumeralParser.cs,
// ArabicRomanNumeral.cs. Copyright the Radarr contributors. GPL-3.0.
// Curator changes: functions instead of the RomanNumeral class (its
// arithmetic operators and comparisons are not ported); the mapping is a fixed
// 1-20 table instead of a lazily grown dictionary; an out-of-range number
// returns false instead of throwing.

package parser

import (
	"strconv"
	"strings"
)

// Roman numerals cover 1 to 3999.
const (
	RomanNumeralMin = 1
	RomanNumeralMax = 3999
)

var (
	romanThousands = []string{"MMM", "MM", "M"}
	romanHundreds  = []string{"CM", "DCCC", "DCC", "DC", "D", "CD", "CCC", "CC", "C"}
	romanTens      = []string{"XC", "LXXX", "LXX", "LX", "L", "XL", "XXX", "XX", "X"}
	romanUnits     = []string{"IX", "VIII", "VII", "VI", "V", "IV", "III", "II", "I"}
)

// ParseRomanNumeral converts a Roman numeral ("XIV", case-insensitive) to its
// value. It reports false for "" and for text that isn't a well-formed
// numeral; like Radarr it accepts a numeral whose parts are in canonical
// order (thousands, hundreds, tens, units), so "IIII" is rejected.
func ParseRomanNumeral(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	text = strings.ToUpper(text)
	value := 0

	take := func(table []string, scale, top int) {
		for i, p := range table {
			if strings.HasPrefix(text, p) {
				value += scale * (top - i)
				text = text[len(p):]
				return
			}
		}
	}
	take(romanThousands, 1000, 3)
	take(romanHundreds, 100, 9)
	take(romanTens, 10, 9)
	take(romanUnits, 1, 9)

	if text != "" {
		return 0, false
	}
	return value, true
}

// ToRomanNumeral formats n (1 to 3999) as an upper-case Roman numeral. It
// reports false when n is out of range (Radarr throws).
func ToRomanNumeral(n int) (string, bool) {
	if n < RomanNumeralMin || n > RomanNumeralMax {
		return "", false
	}
	var b strings.Builder
	if t := n / 1000; t > 0 {
		b.WriteString(romanThousands[3-t])
	}
	if h := n % 1000 / 100; h > 0 {
		b.WriteString(romanHundreds[9-h])
	}
	if t := n % 100 / 10; t > 0 {
		b.WriteString(romanTens[9-t])
	}
	if u := n % 10; u > 0 {
		b.WriteString(romanUnits[9-u])
	}
	return b.String(), true
}

// ArabicRomanNumeral pairs a number with its Roman numeral, for matching
// titles that write a sequel number either way ("Rocky 2" / "Rocky II").
type ArabicRomanNumeral struct {
	Arabic       int
	ArabicString string // "2"
	Roman        string // "II"
}

// arabicRomanNumerals is Radarr's default mapping size
// (RomanNumeralParser.GetArabicRomanNumeralsMapping()).
var arabicRomanNumerals = func() []ArabicRomanNumeral {
	out := make([]ArabicRomanNumeral, 0, 20)
	for n := 1; n <= 20; n++ {
		r, _ := ToRomanNumeral(n)
		out = append(out, ArabicRomanNumeral{Arabic: n, ArabicString: strconv.Itoa(n), Roman: r})
	}
	return out
}()

// ArabicRomanNumerals returns the numbers 1 to 20 with their Roman numerals,
// in order. The slice is a copy.
func ArabicRomanNumerals() []ArabicRomanNumeral {
	return append([]ArabicRomanNumeral(nil), arabicRomanNumerals...)
}
