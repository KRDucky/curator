// Ported from Radarr (https://github.com/Radarr/Radarr) develop@6aaf5d3,
// src/NzbDrone.Core/Parser/Parser.cs (CleanMovieTitle, NormalizeMovieTitle,
// ReplaceGermanUmlauts, ToUrlSlug) and
// src/NzbDrone.Common/Extensions/StringExtensions.cs (RemoveAccent).
// Copyright the Radarr contributors. GPL-3.0.
// Curator changes: RemoveAccent uses a table generated from Unicode 16
// decompositions (Latin, Greek, Cyrillic, kana) instead of .NET's FormD
// normalisation, so precomposed letters of other scripts keep their marks;
// ToUrlSlug's null arguments are "".

package parser

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/KRDucky/curator/internal/parser/rx"
)

var (
	movieNormalizeRegex = newReplace(rx.I(`((?:\b|_)(?<!^|[^a-zA-Z0-9_']\w[^a-zA-Z0-9_'])([aà](?!$|[^a-zA-Z0-9_']\w[^a-zA-Z0-9_'])|an|the|and|or|of)(?!$)(?:\b|_))|\W|_`), "")

	specialEpisodeWordRegex = rx.I(`\b(part|special|edition|christmas)\b\s?`)

	slugSpaceRegex   = rx.C(`\s`)
	slugInvalidRegex = rx.C(`[^a-z0-9\s-_]`)
)

// CleanMovieTitle reduces a movie title to the key Radarr compares titles
// by: lower case, German umlauts spelled out ("ö" -> "oe"), other accents
// removed, no punctuation or spaces, and no "a", "an", "the", "and", "or",
// "of" except at the start or end or inside an acronym ("a.N.K.L.E"). A title
// that is only a number is returned unchanged.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func CleanMovieTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return title
	}

	// long.TryParse: optional surrounding white space and sign.
	if _, err := strconv.ParseInt(strings.TrimSpace(title), 10, 64); err == nil {
		return title
	}

	return RemoveAccent(ReplaceGermanUmlauts(strings.ToLower(movieNormalizeRegex.Replace(title))))
}

// NormalizeMovieTitle prepares a title for word comparison: it drops the
// words "part", "special", "edition" and "christmas", replaces punctuation
// with spaces and lower-cases.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func NormalizeMovieTitle(title string) string {
	title = specialEpisodeWordRegex.Replace(title, "")
	title = punctuationRegex.Replace(title, " ")
	title = duplicateSpaces.Replace(title, " ")

	return strings.ToLower(strings.TrimSpace(title))
}

// ReplaceGermanUmlauts spells out ä, ö, ü (either case) and ß.
func ReplaceGermanUmlauts(s string) string {
	return germanUmlauts.Replace(s)
}

var germanUmlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue", "ß", "ss")

// ToURLSlug turns a title into a URL slug the way Radarr does: lower case,
// accents removed, white space to "-", other characters outside a-z, 0-9,
// "-" and "_" removed (or turned into "-" with invalidDashReplacement), the
// trimEndChars trimmed from both ends and runs of deduplicateChars collapsed
// to one. Radarr's defaults are trimEndChars and deduplicateChars "-_"; ""
// skips the step. Both are sets of literal characters.
//
// It doesn't limit the length of its input: callers must cap untrusted
// names at MaxNameLength.
func ToURLSlug(value string, invalidDashReplacement bool, trimEndChars, deduplicateChars string) string {
	value = strings.ToLower(value)
	value = RemoveAccent(value)
	value = slugSpaceRegex.Replace(value, "-")

	replacement := ""
	if invalidDashReplacement {
		replacement = "-"
	}
	value = slugInvalidRegex.Replace(value, replacement)

	if trimEndChars != "" {
		value = strings.Trim(value, trimEndChars)
	}

	if deduplicateChars != "" {
		value = collapseRuns(value, deduplicateChars)
	}

	return value
}

// collapseRuns replaces each run of two or more characters from set with
// the run's last character (Radarr: Regex.Replace(value, "([set]){2,}", "$1")).
// The set is taken literally, not as a regex character class.
func collapseRuns(value, set string) string {
	rs := []rune(value)
	var b strings.Builder
	for i := 0; i < len(rs); {
		j := i
		for j < len(rs) && strings.ContainsRune(set, rs[j]) {
			j++
		}
		switch {
		case j-i >= 2:
			b.WriteRune(rs[j-1])
			i = j
		case j > i:
			b.WriteRune(rs[i])
			i = j
		default:
			b.WriteRune(rs[i])
			i++
		}
	}
	return b.String()
}

// RemoveAccent strips combining marks the way .NET's FormD decomposition
// does: "à" -> "a", "й" -> "и", "が" -> "か". Letters with no decomposition
// ("ß", "ø", "æ", "ł") are kept, unlike RemoveDiacritics.
func RemoveAccent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if base, ok := accentBase[r]; ok {
			b.WriteRune(base)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

var accentBase = func() map[rune]rune {
	rs := []rune(accentPairs)
	m := make(map[rune]rune, len(rs)/2)
	for i := 0; i+1 < len(rs); i += 2 {
		m[rs[i]] = rs[i+1]
	}
	return m
}()

// accentPairs holds (precomposed letter, base letter) pairs: every letter in
// U+00C0-024F, U+0370-04FF, U+1E00-1FFF and U+3040-30FF whose canonical
// decomposition without non-spacing marks is a single other character.
// Generated from Python's unicodedata (Unicode 16.0).
const accentPairs = "" +
	"ÀAÁAÂAÃAÄAÅAÇCÈEÉEÊEËEÌIÍIÎIÏIÑNÒOÓOÔOÕOÖOÙUÚUÛUÜUÝYàaáaâaãaäaåa" +
	"çcèeéeêeëeìiíiîiïiñnòoóoôoõoöoùuúuûuüuýyÿyĀAāaĂAăaĄAąaĆCćcĈCĉcĊC" +
	"ċcČCčcĎDďdĒEēeĔEĕeĖEėeĘEęeĚEěeĜGĝgĞGğgĠGġgĢGģgĤHĥhĨIĩiĪIīiĬIĭiĮI" +
	"įiİIĴJĵjĶKķkĹLĺlĻLļlĽLľlŃNńnŅNņnŇNňnŌOōoŎOŏoŐOőoŔRŕrŖRŗrŘRřrŚSśs" +
	"ŜSŝsŞSşsŠSšsŢTţtŤTťtŨUũuŪUūuŬUŭuŮUůuŰUűuŲUųuŴWŵwŶYŷyŸYŹZźzŻZżzŽZ" +
	"žzƠOơoƯUưuǍAǎaǏIǐiǑOǒoǓUǔuǕUǖuǗUǘuǙUǚuǛUǜuǞAǟaǠAǡaǢÆǣæǦGǧgǨKǩkǪO" +
	"ǫoǬOǭoǮƷǯʒǰjǴGǵgǸNǹnǺAǻaǼÆǽæǾØǿøȀAȁaȂAȃaȄEȅeȆEȇeȈIȉiȊIȋiȌOȍoȎOȏo" +
	"ȐRȑrȒRȓrȔUȕuȖUȗuȘSșsȚTțtȞHȟhȦAȧaȨEȩeȪOȫoȬOȭoȮOȯoȰOȱoȲYȳyʹʹ;;΅¨ΆΑ" +
	"··ΈΕΉΗΊΙΌΟΎΥΏΩΐιΪΙΫΥάαέεήηίιΰυϊιϋυόούυώωϓϒϔϒЀЕЁЕЃГЇІЌКЍИЎУЙИйиѐе" +
	"ёеѓгїіќкѝиўуѶѴѷѵӁЖӂжӐАӑаӒАӓаӖЕӗеӚӘӛәӜЖӝжӞЗӟзӢИӣиӤИӥиӦОӧоӪӨӫөӬЭӭэ" +
	"ӮУӯуӰУӱуӲУӳуӴЧӵчӸЫӹыḀAḁaḂBḃbḄBḅbḆBḇbḈCḉcḊDḋdḌDḍdḎDḏdḐDḑdḒDḓdḔEḕe" +
	"ḖEḗeḘEḙeḚEḛeḜEḝeḞFḟfḠGḡgḢHḣhḤHḥhḦHḧhḨHḩhḪHḫhḬIḭiḮIḯiḰKḱkḲKḳkḴKḵk" +
	"ḶLḷlḸLḹlḺLḻlḼLḽlḾMḿmṀMṁmṂMṃmṄNṅnṆNṇnṈNṉnṊNṋnṌOṍoṎOṏoṐOṑoṒOṓoṔPṕp" +
	"ṖPṗpṘRṙrṚRṛrṜRṝrṞRṟrṠSṡsṢSṣsṤSṥsṦSṧsṨSṩsṪTṫtṬTṭtṮTṯtṰTṱtṲUṳuṴUṵu" +
	"ṶUṷuṸUṹuṺUṻuṼVṽvṾVṿvẀWẁwẂWẃwẄWẅwẆWẇwẈWẉwẊXẋxẌXẍxẎYẏyẐZẑzẒZẓzẔZẕz" +
	"ẖhẗtẘwẙyẛſẠAạaẢAảaẤAấaẦAầaẨAẩaẪAẫaẬAậaẮAắaẰAằaẲAẳaẴAẵaẶAặaẸEẹeẺE" +
	"ẻeẼEẽeẾEếeỀEềeỂEểeỄEễeỆEệeỈIỉiỊIịiỌOọoỎOỏoỐOốoỒOồoỔOổoỖOỗoỘOộoỚO" +
	"ớoỜOờoỞOởoỠOỡoỢOợoỤUụuỦUủuỨUứuỪUừuỬUửuỮUữuỰUựuỲYỳyỴYỵyỶYỷyỸYỹyἀα" +
	"ἁαἂαἃαἄαἅαἆαἇαἈΑἉΑἊΑἋΑἌΑἍΑἎΑἏΑἐεἑεἒεἓεἔεἕεἘΕἙΕἚΕἛΕἜΕἝΕἠηἡηἢηἣηἤη" +
	"ἥηἦηἧηἨΗἩΗἪΗἫΗἬΗἭΗἮΗἯΗἰιἱιἲιἳιἴιἵιἶιἷιἸΙἹΙἺΙἻΙἼΙἽΙἾΙἿΙὀοὁοὂοὃοὄο" +
	"ὅοὈΟὉΟὊΟὋΟὌΟὍΟὐυὑυὒυὓυὔυὕυὖυὗυὙΥὛΥὝΥὟΥὠωὡωὢωὣωὤωὥωὦωὧωὨΩὩΩὪΩὫΩὬΩ" +
	"ὭΩὮΩὯΩὰαάαὲεέεὴηήηὶιίιὸοόοὺυύυὼωώωᾀαᾁαᾂαᾃαᾄαᾅαᾆαᾇαᾈΑᾉΑᾊΑᾋΑᾌΑᾍΑᾎΑ" +
	"ᾏΑᾐηᾑηᾒηᾓηᾔηᾕηᾖηᾗηᾘΗᾙΗᾚΗᾛΗᾜΗᾝΗᾞΗᾟΗᾠωᾡωᾢωᾣωᾤωᾥωᾦωᾧωᾨΩᾩΩᾪΩᾫΩᾬΩᾭΩᾮΩ" +
	"ᾯΩᾰαᾱαᾲαᾳαᾴαᾶαᾷαᾸΑᾹΑᾺΑΆΑᾼΑιι῁¨ῂηῃηῄηῆηῇηῈΕΈΕῊΗΉΗῌΗ῍᾿῎᾿῏᾿ῐιῑιῒιΐι" +
	"ῖιῗιῘΙῙΙῚΙΊΙ῝῾῞῾῟῾ῠυῡυῢυΰυῤρῥρῦυῧυῨΥῩΥῪΥΎΥῬΡ῭¨΅¨``ῲωῳωῴωῶωῷωῸΟΌΟ" +
	"ῺΩΏΩῼΩ´´がかぎきぐくげけごこざさじしずすぜせぞそだたぢちづつでてどとばはぱはびひぴひぶふぷふべへぺへぼほぽほゔうゞゝガカ" +
	"ギキグクゲケゴコザサジシズスゼセゾソダタヂチヅツデテドトバハパハビヒピヒブフプフベヘペヘボホポホヴウヷワヸヰヹヱヺヲヾヽ"
