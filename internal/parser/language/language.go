// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Languages/Language.cs. Copyright the Sonarr contributors. GPL-3.0.
// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Languages/Language.cs. Copyright the Radarr contributors. GPL-3.0.
// Curator changes: one list for both apps keyed by a stable string Key, with
// each app's numeric ID kept alongside (the IDs differ between the apps);
// ISO 639 codes copied onto each language from the apps' IsoLanguages tables.

// Package language holds Curator's list of languages and parses them from
// release names and subtitle file names, the way Sonarr (series) and Radarr
// (movies) do.
//
// # Keys
//
// Every language has a stable Key: the English name in lower case, words
// joined by "-", with a parenthesised variant appended after a "-"
// ("Portuguese (Brazil)" is "portuguese-brazil", "Spanish (Latino)" is
// "spanish-latino"). Three keys are not languages: "unknown" (nothing was
// recognised), "original" (the title's original language) and "any" (Radarr's
// wildcard in profiles and custom formats). Keys are stored in the database
// and corpus; never rename one.
//
// # App IDs
//
// Sonarr and Radarr number languages differently (Arabic is 26 in Sonarr and
// 31 in Radarr) and each has languages the other lacks. Custom formats in
// TRaSH JSON name languages by the app's number, so SonarrID and RadarrID
// return the exact upstream value and report false when the app has no such
// language. Note that Radarr's "Any" is -1, so -1 is not a "missing" marker.
package language

import (
	"slices"
	"strings"
)

// Language is one entry in Curator's language list. Compare languages with ==
// or by Key.
type Language struct {
	// Key is the stable identifier (see the package documentation).
	Key string
	// Name is the display name, identical to the Sonarr/Radarr name.
	Name string
	// ISO6391 is the ISO 639-1 two-letter code, "" when upstream has none.
	ISO6391 string
	// ISO6392 is the ISO 639-2/T three-letter code, "" when upstream has none.
	ISO6392 string

	sonarrID, radarrID int
	inSonarr, inRadarr bool
}

// SonarrID returns Sonarr's numeric ID for l; ok is false when Sonarr has no
// such language.
func (l Language) SonarrID() (id int, ok bool) { return l.sonarrID, l.inSonarr }

// RadarrID returns Radarr's numeric ID for l; ok is false when Radarr has no
// such language.
func (l Language) RadarrID() (id int, ok bool) { return l.radarrID, l.inRadarr }

// String returns the display name, like upstream Language.ToString.
func (l Language) String() string { return l.Name }

// IsZero reports whether l is the zero Language (not a list entry).
func (l Language) IsZero() bool { return l.Key == "" }

// The language list. Order: Unknown, then Sonarr's languages by Sonarr ID,
// then the languages only Radarr has by Radarr ID, then Any and Original.
var (
	Unknown          = Language{Key: "unknown", Name: "Unknown", ISO6391: "", ISO6392: "", sonarrID: 0, radarrID: 0, inSonarr: true, inRadarr: true}
	English          = Language{Key: "english", Name: "English", ISO6391: "en", ISO6392: "eng", sonarrID: 1, radarrID: 1, inSonarr: true, inRadarr: true}
	French           = Language{Key: "french", Name: "French", ISO6391: "fr", ISO6392: "fra", sonarrID: 2, radarrID: 2, inSonarr: true, inRadarr: true}
	Spanish          = Language{Key: "spanish", Name: "Spanish", ISO6391: "es", ISO6392: "spa", sonarrID: 3, radarrID: 3, inSonarr: true, inRadarr: true}
	German           = Language{Key: "german", Name: "German", ISO6391: "de", ISO6392: "deu", sonarrID: 4, radarrID: 4, inSonarr: true, inRadarr: true}
	Italian          = Language{Key: "italian", Name: "Italian", ISO6391: "it", ISO6392: "ita", sonarrID: 5, radarrID: 5, inSonarr: true, inRadarr: true}
	Danish           = Language{Key: "danish", Name: "Danish", ISO6391: "da", ISO6392: "dan", sonarrID: 6, radarrID: 6, inSonarr: true, inRadarr: true}
	Dutch            = Language{Key: "dutch", Name: "Dutch", ISO6391: "nl", ISO6392: "nld", sonarrID: 7, radarrID: 7, inSonarr: true, inRadarr: true}
	Japanese         = Language{Key: "japanese", Name: "Japanese", ISO6391: "ja", ISO6392: "jpn", sonarrID: 8, radarrID: 8, inSonarr: true, inRadarr: true}
	Icelandic        = Language{Key: "icelandic", Name: "Icelandic", ISO6391: "is", ISO6392: "isl", sonarrID: 9, radarrID: 9, inSonarr: true, inRadarr: true}
	Chinese          = Language{Key: "chinese", Name: "Chinese", ISO6391: "zh", ISO6392: "zho", sonarrID: 10, radarrID: 10, inSonarr: true, inRadarr: true}
	Russian          = Language{Key: "russian", Name: "Russian", ISO6391: "ru", ISO6392: "rus", sonarrID: 11, radarrID: 11, inSonarr: true, inRadarr: true}
	Polish           = Language{Key: "polish", Name: "Polish", ISO6391: "pl", ISO6392: "pol", sonarrID: 12, radarrID: 12, inSonarr: true, inRadarr: true}
	Vietnamese       = Language{Key: "vietnamese", Name: "Vietnamese", ISO6391: "vi", ISO6392: "vie", sonarrID: 13, radarrID: 13, inSonarr: true, inRadarr: true}
	Swedish          = Language{Key: "swedish", Name: "Swedish", ISO6391: "sv", ISO6392: "swe", sonarrID: 14, radarrID: 14, inSonarr: true, inRadarr: true}
	Norwegian        = Language{Key: "norwegian", Name: "Norwegian", ISO6391: "no", ISO6392: "nor", sonarrID: 15, radarrID: 15, inSonarr: true, inRadarr: true}
	Finnish          = Language{Key: "finnish", Name: "Finnish", ISO6391: "fi", ISO6392: "fin", sonarrID: 16, radarrID: 16, inSonarr: true, inRadarr: true}
	Turkish          = Language{Key: "turkish", Name: "Turkish", ISO6391: "tr", ISO6392: "tur", sonarrID: 17, radarrID: 17, inSonarr: true, inRadarr: true}
	Portuguese       = Language{Key: "portuguese", Name: "Portuguese", ISO6391: "pt", ISO6392: "por", sonarrID: 18, radarrID: 18, inSonarr: true, inRadarr: true}
	Flemish          = Language{Key: "flemish", Name: "Flemish", ISO6391: "nl", ISO6392: "nld", sonarrID: 19, radarrID: 19, inSonarr: true, inRadarr: true}
	Greek            = Language{Key: "greek", Name: "Greek", ISO6391: "el", ISO6392: "ell", sonarrID: 20, radarrID: 20, inSonarr: true, inRadarr: true}
	Korean           = Language{Key: "korean", Name: "Korean", ISO6391: "ko", ISO6392: "kor", sonarrID: 21, radarrID: 21, inSonarr: true, inRadarr: true}
	Hungarian        = Language{Key: "hungarian", Name: "Hungarian", ISO6391: "hu", ISO6392: "hun", sonarrID: 22, radarrID: 22, inSonarr: true, inRadarr: true}
	Hebrew           = Language{Key: "hebrew", Name: "Hebrew", ISO6391: "he", ISO6392: "heb", sonarrID: 23, radarrID: 23, inSonarr: true, inRadarr: true}
	Lithuanian       = Language{Key: "lithuanian", Name: "Lithuanian", ISO6391: "lt", ISO6392: "lit", sonarrID: 24, radarrID: 24, inSonarr: true, inRadarr: true}
	Czech            = Language{Key: "czech", Name: "Czech", ISO6391: "cs", ISO6392: "ces", sonarrID: 25, radarrID: 25, inSonarr: true, inRadarr: true}
	Arabic           = Language{Key: "arabic", Name: "Arabic", ISO6391: "ar", ISO6392: "ara", sonarrID: 26, radarrID: 31, inSonarr: true, inRadarr: true}
	Hindi            = Language{Key: "hindi", Name: "Hindi", ISO6391: "hi", ISO6392: "hin", sonarrID: 27, radarrID: 26, inSonarr: true, inRadarr: true}
	Bulgarian        = Language{Key: "bulgarian", Name: "Bulgarian", ISO6391: "bg", ISO6392: "bul", sonarrID: 28, radarrID: 29, inSonarr: true, inRadarr: true}
	Malayalam        = Language{Key: "malayalam", Name: "Malayalam", ISO6391: "ml", ISO6392: "mal", sonarrID: 29, radarrID: 48, inSonarr: true, inRadarr: true}
	Ukrainian        = Language{Key: "ukrainian", Name: "Ukrainian", ISO6391: "uk", ISO6392: "ukr", sonarrID: 30, radarrID: 32, inSonarr: true, inRadarr: true}
	Slovak           = Language{Key: "slovak", Name: "Slovak", ISO6391: "sk", ISO6392: "slk", sonarrID: 31, radarrID: 35, inSonarr: true, inRadarr: true}
	Thai             = Language{Key: "thai", Name: "Thai", ISO6391: "th", ISO6392: "tha", sonarrID: 32, radarrID: 28, inSonarr: true, inRadarr: true}
	PortugueseBrazil = Language{Key: "portuguese-brazil", Name: "Portuguese (Brazil)", ISO6391: "pt", ISO6392: "por", sonarrID: 33, radarrID: 30, inSonarr: true, inRadarr: true}
	SpanishLatino    = Language{Key: "spanish-latino", Name: "Spanish (Latino)", ISO6391: "es", ISO6392: "spa", sonarrID: 34, radarrID: 37, inSonarr: true, inRadarr: true}
	Romanian         = Language{Key: "romanian", Name: "Romanian", ISO6391: "ro", ISO6392: "ron", sonarrID: 35, radarrID: 27, inSonarr: true, inRadarr: true}
	Latvian          = Language{Key: "latvian", Name: "Latvian", ISO6391: "lv", ISO6392: "lav", sonarrID: 36, radarrID: 36, inSonarr: true, inRadarr: true}
	Persian          = Language{Key: "persian", Name: "Persian", ISO6391: "fa", ISO6392: "fas", sonarrID: 37, radarrID: 33, inSonarr: true, inRadarr: true}
	Catalan          = Language{Key: "catalan", Name: "Catalan", ISO6391: "ca", ISO6392: "cat", sonarrID: 38, radarrID: 38, inSonarr: true, inRadarr: true}
	Croatian         = Language{Key: "croatian", Name: "Croatian", ISO6391: "hr", ISO6392: "hrv", sonarrID: 39, radarrID: 39, inSonarr: true, inRadarr: true}
	Serbian          = Language{Key: "serbian", Name: "Serbian", ISO6391: "sr", ISO6392: "srp", sonarrID: 40, radarrID: 40, inSonarr: true, inRadarr: true}
	Bosnian          = Language{Key: "bosnian", Name: "Bosnian", ISO6391: "bs", ISO6392: "bos", sonarrID: 41, radarrID: 41, inSonarr: true, inRadarr: true}
	Estonian         = Language{Key: "estonian", Name: "Estonian", ISO6391: "et", ISO6392: "est", sonarrID: 42, radarrID: 42, inSonarr: true, inRadarr: true}
	Tamil            = Language{Key: "tamil", Name: "Tamil", ISO6391: "ta", ISO6392: "tam", sonarrID: 43, radarrID: 43, inSonarr: true, inRadarr: true}
	Indonesian       = Language{Key: "indonesian", Name: "Indonesian", ISO6391: "id", ISO6392: "ind", sonarrID: 44, radarrID: 44, inSonarr: true, inRadarr: true}
	Macedonian       = Language{Key: "macedonian", Name: "Macedonian", ISO6391: "mk", ISO6392: "mkd", sonarrID: 45, radarrID: 46, inSonarr: true, inRadarr: true}
	Slovenian        = Language{Key: "slovenian", Name: "Slovenian", ISO6391: "sl", ISO6392: "slv", sonarrID: 46, radarrID: 47, inSonarr: true, inRadarr: true}
	Azerbaijani      = Language{Key: "azerbaijani", Name: "Azerbaijani", ISO6391: "az", ISO6392: "aze", sonarrID: 47, radarrID: 0, inSonarr: true, inRadarr: false}
	Uzbek            = Language{Key: "uzbek", Name: "Uzbek", ISO6391: "uz", ISO6392: "uzb", sonarrID: 48, radarrID: 0, inSonarr: true, inRadarr: false}
	Malay            = Language{Key: "malay", Name: "Malay", ISO6391: "ms", ISO6392: "msa", sonarrID: 49, radarrID: 0, inSonarr: true, inRadarr: false}
	Urdu             = Language{Key: "urdu", Name: "Urdu", ISO6391: "ur", ISO6392: "urd", sonarrID: 50, radarrID: 54, inSonarr: true, inRadarr: true}
	Romansh          = Language{Key: "romansh", Name: "Romansh", ISO6391: "rm", ISO6392: "roh", sonarrID: 51, radarrID: 55, inSonarr: true, inRadarr: true}
	Georgian         = Language{Key: "georgian", Name: "Georgian", ISO6391: "ka", ISO6392: "kat", sonarrID: 52, radarrID: 57, inSonarr: true, inRadarr: true}
	Irish            = Language{Key: "irish", Name: "Irish", ISO6391: "ga", ISO6392: "gle", sonarrID: 53, radarrID: 58, inSonarr: true, inRadarr: true}
	Bengali          = Language{Key: "bengali", Name: "Bengali", ISO6391: "bn", ISO6392: "ben", sonarrID: 0, radarrID: 34, inSonarr: false, inRadarr: true}
	Telugu           = Language{Key: "telugu", Name: "Telugu", ISO6391: "te", ISO6392: "tel", sonarrID: 0, radarrID: 45, inSonarr: false, inRadarr: true}
	Kannada          = Language{Key: "kannada", Name: "Kannada", ISO6391: "kn", ISO6392: "kan", sonarrID: 0, radarrID: 49, inSonarr: false, inRadarr: true}
	Albanian         = Language{Key: "albanian", Name: "Albanian", ISO6391: "sq", ISO6392: "sqi", sonarrID: 0, radarrID: 50, inSonarr: false, inRadarr: true}
	Afrikaans        = Language{Key: "afrikaans", Name: "Afrikaans", ISO6391: "af", ISO6392: "afr", sonarrID: 0, radarrID: 51, inSonarr: false, inRadarr: true}
	Marathi          = Language{Key: "marathi", Name: "Marathi", ISO6391: "mr", ISO6392: "mar", sonarrID: 0, radarrID: 52, inSonarr: false, inRadarr: true}
	Tagalog          = Language{Key: "tagalog", Name: "Tagalog", ISO6391: "tl", ISO6392: "tgl", sonarrID: 0, radarrID: 53, inSonarr: false, inRadarr: true}
	Mongolian        = Language{Key: "mongolian", Name: "Mongolian", ISO6391: "mn", ISO6392: "mon", sonarrID: 0, radarrID: 56, inSonarr: false, inRadarr: true}
	Any              = Language{Key: "any", Name: "Any", ISO6391: "", ISO6392: "", sonarrID: 0, radarrID: -1, inSonarr: false, inRadarr: true}
	Original         = Language{Key: "original", Name: "Original", ISO6391: "", ISO6392: "", sonarrID: -2, radarrID: -2, inSonarr: true, inRadarr: true}
)

var all = []Language{
	Unknown, English, French, Spanish, German, Italian, Danish, Dutch, Japanese, Icelandic,
	Chinese, Russian, Polish, Vietnamese, Swedish, Norwegian, Finnish, Turkish, Portuguese, Flemish,
	Greek, Korean, Hungarian, Hebrew, Lithuanian, Czech, Arabic, Hindi, Bulgarian, Malayalam,
	Ukrainian, Slovak, Thai, PortugueseBrazil, SpanishLatino, Romanian, Latvian, Persian, Catalan, Croatian,
	Serbian, Bosnian, Estonian, Tamil, Indonesian, Macedonian, Slovenian, Azerbaijani, Uzbek, Malay,
	Urdu, Romansh, Georgian, Irish, Bengali, Telugu, Kannada, Albanian, Afrikaans, Marathi,
	Tagalog, Mongolian, Any, Original,
}

// sonarrAll and radarrAll are each app's Language.All, in the app's order
// (ascending ID, with Any and Original last). Subtitle name matching walks
// them in this order, as upstream does.
var (
	sonarrAll = appList(func(l Language) (int, bool) { return l.SonarrID() })
	radarrAll = appList(func(l Language) (int, bool) { return l.RadarrID() })
)

var (
	byKey    = index(all, func(l Language) (string, bool) { return l.Key, true })
	bySonarr = indexID(func(l Language) (int, bool) { return l.SonarrID() })
	byRadarr = indexID(func(l Language) (int, bool) { return l.RadarrID() })
)

func appList(id func(Language) (int, bool)) []Language {
	var out []Language
	for _, l := range all {
		if _, ok := id(l); ok {
			out = append(out, l)
		}
	}
	// Ascending ID, negative IDs (Any -1, Original -2) after the rest,
	// -1 before -2.
	rank := func(l Language) int {
		n, _ := id(l)
		if n < 0 {
			return 1<<20 - n
		}
		return n
	}
	slices.SortStableFunc(out, func(a, b Language) int { return rank(a) - rank(b) })
	return out
}

func index[K comparable](ls []Language, key func(Language) (K, bool)) map[K]Language {
	m := make(map[K]Language, len(ls))
	for _, l := range ls {
		if k, ok := key(l); ok {
			m[k] = l
		}
	}
	return m
}

func indexID(id func(Language) (int, bool)) map[int]Language {
	return index(all, id)
}

// All returns Curator's whole language list, including Unknown, Any and
// Original. The slice is a copy.
func All() []Language { return append([]Language(nil), all...) }

// AllSeries returns Sonarr's Language.All: the languages Sonarr has, in
// Sonarr's order.
func AllSeries() []Language { return append([]Language(nil), sonarrAll...) }

// AllMovie returns Radarr's Language.All: the languages Radarr has, in
// Radarr's order.
func AllMovie() []Language { return append([]Language(nil), radarrAll...) }

// ByKey returns the language with the given Key.
func ByKey(key string) (Language, bool) {
	l, ok := byKey[key]
	return l, ok
}

// BySonarrID returns the language Sonarr numbers id.
func BySonarrID(id int) (Language, bool) {
	l, ok := bySonarr[id]
	return l, ok
}

// ByRadarrID returns the language Radarr numbers id.
func ByRadarrID(id int) (Language, bool) {
	l, ok := byRadarr[id]
	return l, ok
}

// ByName returns the language whose display Name equals name, ignoring case
// (upstream's explicit (Language)string conversion).
func ByName(name string) (Language, bool) {
	for _, l := range all {
		if strings.EqualFold(l.Name, name) {
			return l, true
		}
	}
	return Language{}, false
}
