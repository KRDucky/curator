// Ported from Sonarr (https://github.com/Sonarr/Sonarr) develop@5c6c271,
// src/NzbDrone.Core/Parser/IsoLanguages.cs, IsoLanguage.cs and the
// Iso639BTMap in src/NzbDrone.Core/Organizer/FileNameBuilder.cs.
// Copyright the Sonarr contributors. GPL-3.0.
// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/IsoLanguages.cs, IsoLanguage.cs and the
// Iso639BTMap in src/NzbDrone.Core/Organizer/FileNameBuilder.cs.
// Copyright the Radarr contributors. GPL-3.0.
// Curator changes: lookups return a Language and ok instead of an
// IsoLanguage or null; the two apps' tables are kept separate because they
// differ (entries, country codes, alternate codes and lookup order).

package language

import "strings"

// isoEntry is upstream's IsoLanguage. englishName is Radarr-only.
type isoEntry struct {
	two, country, three, englishName string
	lang                             Language
}

// isoTable is one app's IsoLanguages.
type isoTable struct {
	entries []isoEntry
	// alternate is AlternateIsoCodeMappings, keyed by the code as given.
	alternate map[string]Language
	// alternateFirst: Radarr checks alternate codes before two-letter
	// codes, Sonarr after.
	alternateFirst bool
	// bt maps ISO 639-2/B codes to 639-2/T (FileNameBuilder.Iso639BTMap).
	bt map[string]string
	// byEnglishName: Radarr's FindByName matches the entry's English name
	// against the trimmed input, Sonarr's the language's Name.
	byEnglishName bool
}

var iso639BTSonarr = map[string]string{
	"alb": "sqi", "arm": "hye", "baq": "eus", "bur": "mya", "chi": "zho",
	"cze": "ces", "dut": "nld", "fre": "fra", "geo": "kat", "ger": "deu",
	"gre": "ell", "gsw": "deu", "ice": "isl", "mac": "mkd", "mao": "mri",
	"may": "msa", "per": "fas", "rum": "ron", "slo": "slk", "tib": "bod",
	"wel": "cym",
}

var iso639BTRadarr = map[string]string{
	"alb": "sqi", "arm": "hye", "baq": "eus", "bur": "mya", "chi": "zho",
	"cze": "ces", "dut": "nld", "fre": "fra", "geo": "kat", "ger": "deu",
	"gre": "ell", "gsw": "deu", "ice": "isl", "mac": "mkd", "mao": "mri",
	"may": "msa", "per": "fas", "rum": "ron", "slo": "slk", "tib": "bod",
	"wel": "cym", "khk": "mon", "mvf": "mon", "mol": "ron",
}

var isoSonarr = isoTable{
	entries: []isoEntry{
		{"en", "", "eng", "", English},
		{"fr", "fr", "fra", "", French},
		{"es", "", "spa", "", Spanish},
		{"de", "de", "deu", "", German},
		{"it", "", "ita", "", Italian},
		{"da", "", "dan", "", Danish},
		{"nl", "", "nld", "", Dutch},
		{"ja", "", "jpn", "", Japanese},
		{"is", "", "isl", "", Icelandic},
		{"zh", "cn", "zho", "", Chinese},
		{"ru", "", "rus", "", Russian},
		{"pl", "", "pol", "", Polish},
		{"vi", "", "vie", "", Vietnamese},
		{"sv", "", "swe", "", Swedish},
		{"no", "", "nor", "", Norwegian},
		{"nb", "", "nob", "", Norwegian},
		{"fi", "", "fin", "", Finnish},
		{"tr", "", "tur", "", Turkish},
		{"pt", "pt", "por", "", Portuguese},
		{"nl", "", "nld", "", Flemish},
		{"el", "", "ell", "", Greek},
		{"ko", "", "kor", "", Korean},
		{"hu", "", "hun", "", Hungarian},
		{"he", "", "heb", "", Hebrew},
		{"lt", "", "lit", "", Lithuanian},
		{"cs", "", "ces", "", Czech},
		{"ar", "", "ara", "", Arabic},
		{"hi", "", "hin", "", Hindi},
		{"bg", "", "bul", "", Bulgarian},
		{"ml", "", "mal", "", Malayalam},
		{"uk", "", "ukr", "", Ukrainian},
		{"sk", "", "slk", "", Slovak},
		{"th", "th", "tha", "", Thai},
		{"pt", "br", "por", "", PortugueseBrazil},
		{"es", "mx", "spa", "", SpanishLatino},
		{"ro", "", "ron", "", Romanian},
		{"lv", "", "lav", "", Latvian},
		{"fa", "", "fas", "", Persian},
		{"ca", "", "cat", "", Catalan},
		{"hr", "", "hrv", "", Croatian},
		{"sr", "", "srp", "", Serbian},
		{"bs", "", "bos", "", Bosnian},
		{"et", "", "est", "", Estonian},
		{"ta", "", "tam", "", Tamil},
		{"id", "", "ind", "", Indonesian},
		{"mk", "", "mkd", "", Macedonian},
		{"sl", "", "slv", "", Slovenian},
		{"az", "", "aze", "", Azerbaijani},
		{"uz", "", "uzb", "", Uzbek},
		{"ms", "", "msa", "", Malay},
		{"ur", "", "urd", "", Urdu},
		{"rm", "", "roh", "", Romansh},
		{"ka", "", "kat", "", Georgian},
		{"ga", "", "gle", "", Irish},
	},
	alternate: map[string]Language{
		"cze": Czech, "dut": Dutch, "mac": Macedonian, "rum": Romanian,
		"yue": Chinese, "zhtw": Chinese,
	},
	bt: iso639BTSonarr,
}

var isoRadarr = isoTable{
	entries: []isoEntry{
		{"en", "", "eng", "English", English},
		{"fr", "fr", "fra", "French", French},
		{"es", "", "spa", "Spanish", Spanish},
		{"de", "de", "deu", "German", German},
		{"it", "", "ita", "Italian", Italian},
		{"da", "", "dan", "Danish", Danish},
		{"nl", "", "nld", "Dutch", Dutch},
		{"ja", "", "jpn", "Japanese", Japanese},
		{"is", "", "isl", "Icelandic", Icelandic},
		{"zh", "cn", "zho", "Chinese", Chinese},
		{"ru", "", "rus", "Russian", Russian},
		{"pl", "", "pol", "Polish", Polish},
		{"vi", "", "vie", "Vietnamese", Vietnamese},
		{"sv", "", "swe", "Swedish", Swedish},
		{"no", "", "nor", "Norwegian", Norwegian},
		{"nb", "", "nob", "Norwegian Bokmal", Norwegian},
		{"nn", "", "nno", "Norwegian Nynorsk", Norwegian},
		{"fi", "", "fin", "Finnish", Finnish},
		{"tr", "", "tur", "Turkish", Turkish},
		{"pt", "pt", "por", "Portuguese", Portuguese},
		{"el", "", "ell", "Greek", Greek},
		{"ko", "", "kor", "Korean", Korean},
		{"hu", "", "hun", "Hungarian", Hungarian},
		{"he", "", "heb", "Hebrew", Hebrew},
		{"cs", "", "ces", "Czech", Czech},
		{"hi", "", "hin", "Hindi", Hindi},
		{"th", "", "tha", "Thai", Thai},
		{"bg", "", "bul", "Bulgarian", Bulgarian},
		{"ro", "", "ron", "Romanian", Romanian},
		{"pt", "br", "", "Portuguese (Brazil)", PortugueseBrazil},
		{"ar", "", "ara", "Arabic", Arabic},
		{"uk", "", "ukr", "Ukrainian", Ukrainian},
		{"fa", "", "fas", "Persian", Persian},
		{"bn", "", "ben", "Bengali", Bengali},
		{"lt", "", "lit", "Lithuanian", Lithuanian},
		{"sk", "", "slk", "Slovak", Slovak},
		{"lv", "", "lav", "Latvian", Latvian},
		{"es", "mx", "spa", "Spanish (Latino)", SpanishLatino},
		{"ca", "", "cat", "Catalan", Catalan},
		{"hr", "", "hrv", "Croatian", Croatian},
		{"sr", "", "srp", "Serbian", Serbian},
		{"bs", "", "bos", "Bosnian", Bosnian},
		{"et", "", "est", "Estonian", Estonian},
		{"ta", "", "tam", "Tamil", Tamil},
		{"id", "", "ind", "Indonesian", Indonesian},
		{"te", "", "tel", "Telugu", Telugu},
		{"mk", "", "mkd", "Macedonian", Macedonian},
		{"sl", "", "slv", "Slovenian", Slovenian},
		{"ml", "", "mal", "Malayalam", Malayalam},
		{"kn", "", "kan", "Kannada", Kannada},
		{"sq", "", "sqi", "Albanian", Albanian},
		{"af", "", "afr", "Afrikaans", Afrikaans},
		{"mr", "", "mar", "Marathi", Marathi},
		{"tl", "", "tgl", "Tagalog", Tagalog},
		{"ur", "", "urd", "Urdu", Urdu},
		{"rm", "", "roh", "Romansh", Romansh},
		{"mn", "", "mon", "Mongolian", Mongolian},
		{"ka", "", "kat", "Georgian", Georgian},
		{"ga", "", "gle", "Irish", Irish},
	},
	alternate: map[string]Language{
		"cn": Chinese, "mo": Romanian,
	},
	alternateFirst: true,
	bt:             iso639BTRadarr,
	byEnglishName:  true,
}

// FindISOSeries looks up an ISO 639 code ("en", "eng", "en-US", "pt-BR")
// the way Sonarr's IsoLanguages.Find does.
func FindISOSeries(code string) (Language, bool) { return isoSonarr.find(code) }

// FindISOMovie looks up an ISO 639 code the way Radarr's IsoLanguages.Find
// does. Radarr's table has more languages and different alternate codes.
func FindISOMovie(code string) (Language, bool) { return isoRadarr.find(code) }

// FindISOByNameSeries is Sonarr's IsoLanguages.FindByName: the first
// language with an ISO entry whose Name equals name, ignoring case.
func FindISOByNameSeries(name string) (Language, bool) { return isoSonarr.findByName(name) }

// FindISOByNameMovie is Radarr's IsoLanguages.FindByName: matches the ISO
// entry's English name ("Norwegian Bokmal" included) against the trimmed name.
func FindISOByNameMovie(name string) (Language, bool) { return isoRadarr.findByName(name) }

func (t *isoTable) find(isoCode string) (Language, bool) {
	parts := strings.Split(isoCode, "-")
	langCode := strings.ToLower(parts[0])

	if t.alternateFirst {
		if l, ok := t.alternate[isoCode]; ok {
			return t.get(l)
		}
	}

	if len(langCode) == 2 {
		var matches []isoEntry
		for _, e := range t.entries {
			if e.two == langCode {
				matches = append(matches, e)
			}
		}
		if len(parts) > 1 {
			country := strings.ToLower(parts[1])
			byCountry := filter(matches, func(e isoEntry) bool { return e.country == country })
			if len(byCountry) > 0 {
				matches = byCountry
			} else {
				matches = filter(matches, func(e isoEntry) bool { return e.country == "" })
			}
		}
		if len(matches) == 0 {
			return Language{}, false
		}
		return matches[0].lang, true
	}

	if !t.alternateFirst {
		if l, ok := t.alternate[isoCode]; ok {
			return t.get(l)
		}
	}

	if len(langCode) == 3 {
		if mapped, ok := t.bt[langCode]; ok {
			langCode = mapped
		}
		for _, e := range t.entries {
			if e.three == langCode {
				return e.lang, true
			}
		}
	}

	return Language{}, false
}

// get is IsoLanguages.Get: the language, if the table has an entry for it.
func (t *isoTable) get(l Language) (Language, bool) {
	for _, e := range t.entries {
		if e.lang == l {
			return l, true
		}
	}
	return Language{}, false
}

func (t *isoTable) findByName(name string) (Language, bool) {
	for _, e := range t.entries {
		var ok bool
		if t.byEnglishName {
			ok = strings.EqualFold(e.englishName, strings.TrimSpace(name))
		} else {
			ok = strings.EqualFold(e.lang.Name, name)
		}
		if ok {
			return e.lang, true
		}
	}
	return Language{}, false
}

func filter(es []isoEntry, keep func(isoEntry) bool) []isoEntry {
	var out []isoEntry
	for _, e := range es {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}
