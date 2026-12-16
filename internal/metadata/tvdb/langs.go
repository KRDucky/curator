package tvdb

// Code lists in this file were generated once from golang.org/x/text/language
// (ISO 639 and ISO 3166 tables) for the language codes TVDB lists at
// /languages, then fixed by hand where x/text keeps a withdrawn code
// (Hebrew "he", Yiddish "yi"). TVDB's own oddities: "pt" is Brazilian
// Portuguese, "por" Portuguese from Portugal, "zhtw" Chinese (Taiwan).

import "strings"

// tvdbToISO maps TVDB's three-letter language codes to ISO 639-1.
var tvdbToISO = map[string]string{
	"aar": "aa", "abk": "ab", "afr": "af", "aka": "ak", "amh": "am", "ara": "ar",
	"arg": "an", "asm": "as", "ava": "av", "ave": "ae", "aym": "ay", "aze": "az",
	"bak": "ba", "bam": "bm", "bel": "be", "ben": "bn", "bih": "bh", "bis": "bi",
	"bod": "bo", "bos": "bs", "bre": "br", "bul": "bg", "cat": "ca", "ces": "cs",
	"cha": "ch", "che": "ce", "chu": "cu", "chv": "cv", "cor": "kw", "cos": "co",
	"cre": "cr", "cym": "cy", "dan": "da", "deu": "de", "div": "dv", "dzo": "dz",
	"ell": "el", "eng": "en", "epo": "eo", "est": "et", "eus": "eu", "ewe": "ee",
	"fao": "fo", "fas": "fa", "fij": "fj", "fin": "fi", "fra": "fr", "fry": "fy",
	"ful": "ff", "gla": "gd", "gle": "ga", "glg": "gl", "glv": "gv", "grn": "gn",
	"guj": "gu", "hat": "ht", "hau": "ha", "heb": "he", "her": "hz", "hin": "hi",
	"hmo": "ho", "hrv": "hr", "hun": "hu", "hye": "hy", "ibo": "ig", "ido": "io",
	"iii": "ii", "iku": "iu", "ile": "ie", "ina": "ia", "ind": "id", "ipk": "ik",
	"isl": "is", "ita": "it", "jav": "jv", "jpn": "ja", "kal": "kl", "kan": "kn",
	"kas": "ks", "kat": "ka", "kau": "kr", "kaz": "kk", "khm": "km", "kik": "ki",
	"kin": "rw", "kir": "ky", "kom": "kv", "kon": "kg", "kor": "ko", "kua": "kj",
	"kur": "ku", "lao": "lo", "lat": "la", "lav": "lv", "lim": "li", "lin": "ln",
	"lit": "lt", "ltz": "lb", "lub": "lu", "lug": "lg", "mah": "mh", "mal": "ml",
	"mar": "mr", "mkd": "mk", "mlg": "mg", "mlt": "mt", "mon": "mn", "mri": "mi",
	"msa": "ms", "mya": "my", "nau": "na", "nav": "nv", "nbl": "nr", "nde": "nd",
	"ndo": "ng", "nep": "ne", "nld": "nl", "nor": "no", "nya": "ny", "oci": "oc",
	"oji": "oj", "ori": "or", "orm": "om", "oss": "os", "pan": "pa", "pli": "pi",
	"pol": "pl", "por": "pt", "pt": "pt", "pus": "ps", "que": "qu", "roh": "rm",
	"ron": "ro", "run": "rn", "rus": "ru", "sag": "sg", "san": "sa", "sin": "si",
	"slk": "sk", "slv": "sl", "sme": "se", "smo": "sm", "sna": "sn", "snd": "sd",
	"som": "so", "sot": "st", "spa": "es", "sqi": "sq", "srd": "sc", "srp": "sr",
	"ssw": "ss", "sun": "su", "swa": "sw", "swe": "sv", "tah": "ty", "tam": "ta",
	"tat": "tt", "tel": "te", "tgk": "tg", "tgl": "tl", "tha": "th", "tir": "ti",
	"ton": "to", "tsn": "tn", "tso": "ts", "tuk": "tk", "tur": "tr", "twi": "tw",
	"uig": "ug", "ukr": "uk", "urd": "ur", "uzb": "uz", "ven": "ve", "vie": "vi",
	"vol": "vo", "wln": "wa", "wol": "wo", "xho": "xh", "yid": "yi", "yor": "yo",
	"zha": "za", "zho": "zh", "zhtw": "zh", "zul": "zu",
}

// isoToTVDB is the reverse, preferring the plain code where TVDB has two
// ("por" for "pt", "zho" for "zh").
var isoToTVDB = func() map[string]string {
	m := make(map[string]string, len(tvdbToISO))
	for t, iso := range tvdbToISO {
		if t == "pt" || t == "zhtw" {
			continue
		}
		m[iso] = t
	}
	return m
}()

// countryToISO maps ISO 3166-1 alpha-3 codes, as TVDB writes them
// ("usa", "jpn"), to alpha-2 ("US", "JP").
var countryToISO = map[string]string{
	"abw": "AW", "afg": "AF", "ago": "AO", "aia": "AI", "ala": "AX", "alb": "AL", "and": "AD", "are": "AE",
	"arg": "AR", "arm": "AM", "asm": "AS", "ata": "AQ", "atf": "TF", "atg": "AG", "aus": "AU", "aut": "AT",
	"aze": "AZ", "bdi": "BI", "bel": "BE", "ben": "BJ", "bes": "BQ", "bfa": "BF", "bgd": "BD", "bgr": "BG",
	"bhr": "BH", "bhs": "BS", "bih": "BA", "blm": "BL", "blr": "BY", "blz": "BZ", "bmu": "BM", "bol": "BO",
	"bra": "BR", "brb": "BB", "brn": "BN", "btn": "BT", "bvt": "BV", "bwa": "BW", "caf": "CF", "can": "CA",
	"cck": "CC", "che": "CH", "chl": "CL", "chn": "CN", "civ": "CI", "cmr": "CM", "cod": "CD", "cog": "CG",
	"cok": "CK", "col": "CO", "com": "KM", "cpv": "CV", "cri": "CR", "cub": "CU", "cuw": "CW", "cxr": "CX",
	"cym": "KY", "cyp": "CY", "cze": "CZ", "deu": "DE", "dji": "DJ", "dma": "DM", "dnk": "DK", "dom": "DO",
	"dza": "DZ", "ecu": "EC", "egy": "EG", "eri": "ER", "esh": "EH", "esp": "ES", "est": "EE", "eth": "ET",
	"fin": "FI", "fji": "FJ", "flk": "FK", "fra": "FR", "fro": "FO", "fsm": "FM", "gab": "GA", "gbr": "GB",
	"geo": "GE", "ggy": "GG", "gha": "GH", "gib": "GI", "gin": "GN", "glp": "GP", "gmb": "GM", "gnb": "GW",
	"gnq": "GQ", "grc": "GR", "grd": "GD", "grl": "GL", "gtm": "GT", "guf": "GF", "gum": "GU", "guy": "GY",
	"hkg": "HK", "hmd": "HM", "hnd": "HN", "hrv": "HR", "hti": "HT", "hun": "HU", "idn": "ID", "imn": "IM",
	"ind": "IN", "iot": "IO", "irl": "IE", "irn": "IR", "irq": "IQ", "isl": "IS", "isr": "IL", "ita": "IT",
	"jam": "JM", "jey": "JE", "jor": "JO", "jpn": "JP", "kaz": "KZ", "ken": "KE", "kgz": "KG", "khm": "KH",
	"kir": "KI", "kna": "KN", "kor": "KR", "kwt": "KW", "lao": "LA", "lbn": "LB", "lbr": "LR", "lby": "LY",
	"lca": "LC", "lie": "LI", "lka": "LK", "lso": "LS", "ltu": "LT", "lux": "LU", "lva": "LV", "mac": "MO",
	"maf": "MF", "mar": "MA", "mco": "MC", "mda": "MD", "mdg": "MG", "mdv": "MV", "mex": "MX", "mhl": "MH",
	"mkd": "MK", "mli": "ML", "mlt": "MT", "mmr": "MM", "mne": "ME", "mng": "MN", "mnp": "MP", "moz": "MZ",
	"mrt": "MR", "msr": "MS", "mtq": "MQ", "mus": "MU", "mwi": "MW", "mys": "MY", "myt": "YT", "nam": "NA",
	"ncl": "NC", "ner": "NE", "nfk": "NF", "nga": "NG", "nic": "NI", "niu": "NU", "nld": "NL", "nor": "NO",
	"npl": "NP", "nru": "NR", "nzl": "NZ", "omn": "OM", "pak": "PK", "pan": "PA", "pcn": "PN", "per": "PE",
	"phl": "PH", "plw": "PW", "png": "PG", "pol": "PL", "pri": "PR", "prk": "KP", "prt": "PT", "pry": "PY",
	"pse": "PS", "pyf": "PF", "qat": "QA", "reu": "RE", "rou": "RO", "rus": "RU", "rwa": "RW", "sau": "SA",
	"sdn": "SD", "sen": "SN", "sgp": "SG", "sgs": "GS", "shn": "SH", "sjm": "SJ", "slb": "SB", "sle": "SL",
	"slv": "SV", "smr": "SM", "som": "SO", "spm": "PM", "srb": "RS", "ssd": "SS", "stp": "ST", "sur": "SR",
	"svk": "SK", "svn": "SI", "swe": "SE", "swz": "SZ", "sxm": "SX", "syc": "SC", "syr": "SY", "tca": "TC",
	"tcd": "TD", "tgo": "TG", "tha": "TH", "tjk": "TJ", "tkl": "TK", "tkm": "TM", "tls": "TL", "ton": "TO",
	"tto": "TT", "tun": "TN", "tur": "TR", "tuv": "TV", "twn": "TW", "tza": "TZ", "uga": "UG", "ukr": "UA",
	"umi": "UM", "ury": "UY", "usa": "US", "uzb": "UZ", "vat": "VA", "vct": "VC", "ven": "VE", "vgb": "VG",
	"vir": "VI", "vnm": "VN", "vut": "VU", "wlf": "WF", "wsm": "WS", "xkk": "XK", "yem": "YE", "zaf": "ZA",
	"zmb": "ZM", "zwe": "ZW",
}

// isoLanguage converts a TVDB language code to ISO 639-1, "" if unknown.
func isoLanguage(code string) string {
	return tvdbToISO[strings.ToLower(strings.TrimSpace(code))]
}

// isoCountry converts a TVDB country code to ISO 3166-1 alpha-2, "" if unknown.
func isoCountry(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if v, ok := countryToISO[c]; ok {
		return v
	}
	return ""
}

// LanguageCode returns TVDB's language code for lang, which may be ISO
// 639-1 ("de") or already a TVDB code ("deu"). ok is false if TVDB has no
// such language.
func LanguageCode(lang string) (code string, ok bool) {
	l := strings.ToLower(strings.TrimSpace(lang))
	if _, known := tvdbToISO[l]; known {
		return l, true
	}
	code, ok = isoToTVDB[l]
	return code, ok
}
