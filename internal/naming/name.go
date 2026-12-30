package naming

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/probe"
)

// Title is the series or movie a name is for.
type Title struct {
	Movie, Anime  bool
	Name          string
	Year          int                          // 0 is unknown
	IDs           map[metadata.Provider]string // the ones it's known by
	Source        metadata.Provider            // where its metadata comes from
	Original      string                       // its name in its own language
	Translations  map[string]string            // by ISO 639-1 code
	Certification string
	Collection    string
	Network       string
}

// Episode is one of a file's episodes.
type Episode struct {
	Season, Number int
	Absolute       int // 0 is unknown
	Name           string
	Aired          string // 2006-01-02; "" is unknown
}

// File is what a file's name is made of.
type File struct {
	Title    Title
	Episodes []Episode // of a series
	Quality  string
	Version  int // 2 is a Proper
	Real     int
	Group    string
	Edition  string
	Formats  []string // matching custom formats that are to be in names
	Release  string   // what the release was called
	Current  string   // the file's present name, without its extension
	Ext      string   // ".mkv"
	Media    *probe.Info
}

// Multi is how a file with several episodes is numbered.
type Multi string

const (
	MultiPrefixedRange Multi = "prefixed-range" // S01E01-E03; the default
	MultiRange         Multi = "range"          // S01E01-03
	MultiExtend        Multi = "extend"         // S01E01-02-03
	MultiRepeat        Multi = "repeat"         // S01E01E02E03
	MultiScene         Multi = "scene"          // S01E01-E02-E03
	MultiDuplicate     Multi = "duplicate"      // S01E01.S01E02
)

// Colon is what stands for a colon, which Windows doesn't allow.
type Colon string

const (
	ColonSmart          Colon = "smart" // " - " before a space, else "-"; the default
	ColonDelete         Colon = "delete"
	ColonDash           Colon = "dash"
	ColonSpaceDash      Colon = "space-dash"
	ColonSpaceDashSpace Colon = "space-dash-space"
	ColonCustom         Colon = "custom"
)

// Options are the settings beside the formats.
type Options struct {
	Multi       Multi
	Colon       Colon
	CustomColon string
	Remove      bool // illegal characters go, instead of being replaced
}

// Validate says what's wrong with the options.
func (o Options) Validate() error {
	switch {
	case !slices.Contains([]Multi{"", MultiPrefixedRange, MultiRange, MultiExtend, MultiRepeat, MultiScene, MultiDuplicate}, o.Multi):
		return errors.New("that isn't a way to number several episodes")
	case !slices.Contains([]Colon{"", ColonSmart, ColonDelete, ColonDash, ColonSpaceDash, ColonSpaceDashSpace, ColonCustom}, o.Colon):
		return errors.New("that isn't a way to replace a colon")
	case o.Colon == ColonCustom && (len(o.CustomColon) > 20 || strings.ContainsAny(o.CustomColon, `/\:*?"<>|`) || text(o.CustomColon) != o.CustomColon):
		return errors.New("what replaces a colon has a character that can't be in a name, or is too long")
	}
	return nil
}

const maxName = 255 // bytes in a file's or folder's name, on every usual filesystem

// Inside a name being made, these stand for a token without a value and for
// "...", which would otherwise be taken for repeated dots. Values can't have
// them, because text removes control characters.
const (
	nothing  = "\x01"
	ellipsis = "\x02"
)

// text makes a value safe to work with, whoever wrote it.
func text(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) > 1000 {
		s = strings.ToValidUTF8(s[:1000], "")
	}
	return s
}

// FileName is a file's name with its extension.
func FileName(format string, f File, o Options) (string, error) { return fileName(format, f, o, true) }

func fileName(format string, f File, o Options, identify bool) (string, error) {
	parts, err := parse(format, f.Title.Movie)
	if err != nil {
		return "", err
	}
	if !f.Title.Movie && len(f.Episodes) == 0 {
		return "", errors.New("it isn't known which episode it is")
	}
	f.Episodes = slices.Clone(f.Episodes)
	slices.SortStableFunc(f.Episodes, func(a, b Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Number, b.Number))
	})
	b := builder{f: f, o: o, alone: len(parts) == 1}
	return b.build(parts, f.Ext, identify)
}

// FolderName is a title's folder.
func FolderName(format string, t Title, o Options) (string, error) {
	return folder(format, t, -1, o)
}

// SeasonFolderName is a season's folder.
func SeasonFolderName(format string, t Title, season int, o Options) (string, error) {
	return folder(format, t, season, o)
}

func folder(format string, t Title, season int, o Options) (string, error) {
	parts, err := parse(format, t.Movie)
	if err != nil {
		return "", err
	}
	b := builder{f: File{Title: t}, o: o, folder: true}
	if season >= 0 {
		b.f.Episodes = []Episode{{Season: season}}
	}
	return b.build(parts, "", false)
}

type builder struct {
	f      File
	o      Options
	folder bool
	alone  bool // the format is a single token
}

// piece is a part of the name. shorten, if there is one, makes text again in
// at most so many bytes.
type piece struct {
	text    string
	episode bool // an episode's title, which is shortened first
	shorten func(bytes int) string
}

func (b *builder) build(parts []part, ext string, identify bool) (string, error) {
	parts, identified := b.identify(parts)
	if identify && !identified {
		if b.f.Title.Movie {
			return "", errors.New("the name wouldn't say which film it is, because Curator doesn't know what the release was called")
		}
		return "", errors.New("the name wouldn't say which episode it is, because Curator doesn't know its number, air date or what the release was called")
	}
	pieces := make([]piece, 0, len(parts))
	for _, p := range parts {
		switch {
		case p.episode != nil:
			pieces = append(pieces, piece{text: b.numbers(p.episode)})
		case p.token != nil:
			pieces = append(pieces, b.value(p.token))
		default:
			pieces = append(pieces, piece{text: p.text})
		}
	}
	for {
		name := b.finish(pieces)
		if name == "" {
			return "", errors.New("nothing is left of the name")
		}
		over := len(name) + len(ext) - maxName
		if over <= 0 {
			return name + ext, nil
		}
		// The episode's title goes first, then the longest of the rest.
		var p *piece
		for i := range pieces {
			if q := &pieces[i]; q.shorten != nil && (p == nil || q.episode && !p.episode || q.episode == p.episode && size(q.text) > size(p.text)) {
				p = q
			}
		}
		if p == nil {
			return "", fmt.Errorf("the name is longer than the %d bytes a filesystem allows", maxName)
		}
		was := size(p.text)
		if p.text = p.shorten(was - over); p.text == nothing || size(p.text) >= was {
			p.shorten = nil // it's as short as it gets
		}
	}
}

// size is how many bytes a piece takes in the name.
func size(s string) int { return len(s) + strings.Count(s, ellipsis)*2 }

// identify says whether the name will tell which episode or film the file is.
// If the format goes by a number or date that isn't known, season and episode
// take its place; Sonarr falls back to its other format there.
func (b *builder) identify(parts []part) ([]part, bool) {
	has := func(keys ...string) bool {
		return !slices.ContainsFunc(keys, func(k string) bool {
			return !slices.ContainsFunc(parts, func(p part) bool { return p.token != nil && p.token.key == k })
		})
	}
	original := has("originaltitle") && b.original() != "" || has("originalfilename") && b.alone && text(b.f.Current) != ""
	if b.f.Title.Movie {
		return parts, original || slices.ContainsFunc(parts, func(p part) bool {
			return p.token != nil && isTitle(p.token.key) && b.value(p.token).text != nothing
		})
	}
	first := -1
	for i, p := range parts {
		switch {
		case p.episode != nil && (!p.episode.absolute || b.absolute()):
			return parts, true
		case p.token != nil && p.token.key == "airdate" && b.aired() != "":
			return parts, true
		case p.episode != nil, p.token != nil && p.token.key == "airdate":
			if first < 0 {
				first = i
			}
		}
	}
	if has("season", "episode") {
		return parts, true
	}
	if first < 0 {
		return parts, original
	}
	parts = slices.Clone(parts)
	parts[first] = part{episode: &episodePart{raw: "S{season:00}E{episode:00}", mark: "E"}}
	return parts, true
}

func (b *builder) absolute() bool {
	return b.f.Title.Anime && !slices.ContainsFunc(b.f.Episodes, func(e Episode) bool { return e.Absolute <= 0 })
}

func (b *builder) aired() string {
	if len(b.f.Episodes) == 0 {
		return ""
	}
	return text(b.f.Episodes[0].Aired)
}

// original is what the release was called. The file's present name stands in
// for it only if the name is nothing else.
func (b *builder) original() string {
	if r := text(b.f.Release); r != "" || !b.alone {
		return r
	}
	return text(b.f.Current)
}

func pad(raw string, n int) string {
	if m := zeros.FindStringSubmatch(raw); m != nil {
		return fmt.Sprintf("%0*d", min(len(m[1]), 9), n)
	}
	return strconv.Itoa(n)
}

// numbers writes the number of every episode of the file.
func (b *builder) numbers(p *episodePart) string {
	eps := b.f.Episodes
	if p.absolute && !b.absolute() || len(eps) == 0 {
		return nothing
	}
	style, separator := b.o.Multi, p.separator
	if !p.absolute && eps[0].Season != eps[len(eps)-1].Season {
		style, separator = MultiDuplicate, cmp.Or(separator, "-") // each with its own season
	}
	if len(eps) > 2 && (style == "" || style == MultiPrefixedRange || style == MultiRange) {
		eps = []Episode{eps[0], eps[len(eps)-1]}
	}
	if p.absolute {
		between := "-"
		if style == MultiDuplicate {
			between = cmp.Or(separator, "-")
		}
		all := make([]string, len(eps))
		for i, e := range eps {
			all[i] = pad(p.raw, e.Absolute)
		}
		return strings.Join(all, between)
	}
	at := strings.LastIndexByte(p.raw, '{')
	season, episode := p.raw[:at-len(p.mark)], p.raw[at:]
	open := strings.IndexByte(season, '{')
	one := func(e Episode) string {
		return season[:open] + pad(season[open:], e.Season) + p.mark + pad(episode, e.Number)
	}
	out := one(eps[0])
	for _, e := range eps[1:] {
		n := pad(episode, e.Number)
		switch style {
		case MultiDuplicate:
			out += separator + one(e)
		case MultiRepeat:
			out += p.mark + n
		case MultiExtend, MultiRange:
			out += "-" + n
		default:
			out += "-" + p.mark + n
		}
	}
	return out
}

// value is what stands in the name for a token.
func (b *builder) value(t *token) piece {
	wrap := func(s string) string {
		if s = b.write(t, s); s == "" {
			if s = b.write(t, t.fallback); s == "" {
				return nothing
			}
		}
		return t.prefix + s + t.suffix
	}
	if t.key == "episodetitle" || t.key == "episodecleantitle" {
		between := " + "
		if t.key == "episodecleantitle" {
			between = " and "
		}
		titles := episodeTitles(b.f.Episodes, t.key == "episodecleantitle")
		cut := func(bytes int) string {
			return wrap(joinTitles(titles, between, max(0, t.limit()), bytes))
		}
		around := len(t.prefix) + len(t.suffix)
		return piece{text: cut(maxName), episode: true, shorten: func(bytes int) string {
			if bytes -= around; bytes < 4 {
				return nothing
			}
			return cut(bytes)
		}}
	}
	s := b.raw(t)
	if !strings.HasPrefix(t.key, "customformat") && !isMedia(t.key) && !translated(t.key) || length.MatchString(t.filter) {
		s = shorten(s, t.limit())
	}
	p := piece{text: wrap(s)}
	if whole := b.write(t, s); len(whole) > 20 {
		p.shorten = func(bytes int) string {
			// What is left still has to say what it is.
			keep := max(20, bytes-len(t.prefix)-len(t.suffix))
			return t.prefix + cutBytes(whole, keep) + t.suffix
		}
	}
	return p
}

// raw is a token's value as Curator knows it.
func (b *builder) raw(t *token) string {
	f, title := b.f, text(b.f.Title.Name)
	if translated(t.key) {
		for code := range strings.SplitSeq(strings.ToLower(t.filter), "|") {
			if s := text(f.Title.Translations[strings.TrimSpace(code)]); s != "" {
				title = s
				break
			}
		}
	}
	proper := ""
	if f.Version > 1 {
		proper = "Proper"
		if f.Title.Anime {
			proper = "v" + strconv.Itoa(f.Version)
		}
	}
	again := ""
	if f.Real > 0 {
		again = "REAL"
	}
	year := ""
	if f.Title.Year > 0 {
		year = strconv.Itoa(f.Title.Year)
	}
	if p, ok := idTokens[t.key]; ok {
		return text(f.Title.IDs[p])
	}
	switch t.key {
	case "sourceid":
		if id := text(f.Title.IDs[f.Title.Source]); id != "" {
			return string(f.Title.Source) + "id-" + id
		}
		return ""
	case "seriestitle", "movietitle":
		return title
	case "seriescleantitle", "moviecleantitle":
		return cleanTitle(title)
	case "seriestitleyear":
		return titleYear(title, f.Title.Year)
	case "seriescleantitleyear":
		return cleanTitle(titleYear(title, f.Title.Year))
	case "seriestitlewithoutyear":
		return withoutYear(title)
	case "seriescleantitlewithoutyear":
		return cleanTitle(withoutYear(title))
	case "seriestitlethe", "movietitlethe":
		return titleThe(title)
	case "seriescleantitlethe", "moviecleantitlethe":
		return cleanTitleThe(title)
	case "seriestitletheyear":
		return titleYear(titleThe(title), f.Title.Year)
	case "seriescleantitletheyear":
		return cleanTitleTheYear(title, f.Title.Year)
	case "seriestitlethewithoutyear":
		return withoutYear(titleThe(title))
	case "seriescleantitlethewithoutyear":
		return cleanTitleThe(withoutYear(title))
	case "seriestitlefirstcharacter", "movietitlefirstcharacter":
		return firstCharacter(title)
	case "seriesyear", "releaseyear":
		return year
	case "movieoriginaltitle":
		return text(f.Title.Original)
	case "moviecleanoriginaltitle":
		return cleanTitle(text(f.Title.Original))
	case "moviecertification":
		return text(f.Title.Certification)
	case "moviecollection":
		return text(f.Title.Collection)
	case "moviecollectionthe":
		return titleThe(text(f.Title.Collection))
	case "moviecleancollectionthe":
		return cleanTitleThe(text(f.Title.Collection))
	case "network":
		return text(f.Title.Network)
	case "season", "episode":
		return b.number(t)
	case "airdate":
		return strings.ReplaceAll(b.aired(), "-", " ")
	case "qualitytitle":
		return text(f.Quality)
	case "qualityproper", "proper":
		return proper
	case "qualityreal":
		return again
	case "qualityfull":
		return strings.Join(strings.Fields(text(f.Quality)+" "+proper+" "+again), " ")
	case "releasegroup":
		return text(f.Group)
	case "editiontags":
		return edition(text(f.Edition))
	case "originaltitle":
		return b.original()
	case "originalfilename":
		if b.alone {
			return text(f.Current)
		}
	case "customformats":
		return strings.Join(b.formats(t.filter), " ")
	case "customformat":
		if slices.Contains(f.Formats, t.filter) {
			return text(t.filter)
		}
	}
	if isMedia(t.key) {
		return text(media(t.key, t.filter, f))
	}
	return ""
}

func (b *builder) number(t *token) string {
	if len(b.f.Episodes) == 0 {
		return ""
	}
	first, last := b.f.Episodes[0], b.f.Episodes[len(b.f.Episodes)-1]
	raw := "{:" + t.filter + "}"
	switch {
	case t.key == "season":
		return pad(raw, first.Season)
	case first.Number == last.Number:
		return pad(raw, first.Number)
	}
	return pad(raw, first.Number) + "-" + pad(raw, last.Number)
}

// formats are the custom formats in the name: all, only A,B or all but -A,B.
func (b *builder) formats(filter string) (out []string) {
	list, without := strings.CutPrefix(filter, "-")
	names := strings.Split(list, ",")
	for _, f := range b.f.Formats {
		if filter == "" || slices.Contains(names, f) != without {
			out = append(out, text(f))
		}
	}
	return out
}

// shorten keeps the first characters, or with a limit below 0 the last ones.
// Sonarr and Radarr count bytes when they cut, so that a Japanese title gets
// a third as much.
func shorten(s string, limit int) string {
	r := []rune(s)
	switch {
	case limit == 0 || len(r) <= max(limit, -limit):
		return s
	case limit < 0:
		return ellipsis + strings.TrimLeft(string(r[len(r)-max(0, -limit-3):]), " .")
	}
	return strings.TrimRight(string(r[:max(0, limit-3)]), " .") + ellipsis
}

// cutBytes shortens a value to so many bytes.
func cutBytes(s string, bytes int) string {
	if size(s) <= bytes {
		return s
	}
	s = strings.ReplaceAll(s, ellipsis, "")
	s = strings.ToValidUTF8(s[:min(len(s), max(0, bytes-3))], "")
	return strings.TrimRight(s, " .-_") + ellipsis
}

// joinTitles joins the titles of a file's episodes in at most so many
// characters (0 is any number) and bytes.
func joinTitles(titles []string, between string, characters, bytes int) string {
	fits := func(s string) bool {
		return size(s) <= bytes && (characters == 0 || utf8.RuneCountInString(s)+strings.Count(s, ellipsis)*2 <= characters)
	}
	if len(titles) == 0 {
		return ""
	}
	first := strings.TrimRight(titles[0], " .")
	tries := []string{strings.Join(titles, between)}
	if len(titles) > 1 {
		tries = append(tries, first+ellipsis+titles[len(titles)-1], first+ellipsis)
	}
	for _, s := range tries {
		if fits(s) {
			return s
		}
	}
	for r := []rune(first); len(r) > 0; r = r[:len(r)-1] {
		if s := strings.TrimRight(string(r), " .") + ellipsis; fits(s) {
			return s
		}
	}
	return ellipsis
}

// write puts a value the way its token asks: in its capitals, with its
// separator for spaces, and without what a filesystem refuses.
func (b *builder) write(t *token, s string) string {
	s = strings.TrimSpace(s)
	switch t.name {
	case strings.ToLower(t.name):
		s = strings.ToLower(s)
	case strings.ToUpper(t.name):
		s = strings.ToUpper(s)
	}
	if strings.TrimSpace(t.sep) != "" {
		s = strings.ReplaceAll(s, " ", t.sep)
	}
	return b.clean(s)
}

var (
	replaced = strings.NewReplacer(`\`, "+", "/", "+", "<", "", ">", "", "?", "!", "*", "-", "|", "", `"`, "")
	removed  = strings.NewReplacer(`\`, "", "/", "", "<", "", ">", "", "?", "", "*", "", "|", "", `"`, "", ":", "")
)

func (b *builder) clean(s string) string {
	if b.o.Remove {
		s = removed.Replace(s)
	} else {
		switch b.o.Colon {
		case ColonDelete:
			s = strings.ReplaceAll(s, ":", "")
		case ColonDash:
			s = strings.ReplaceAll(s, ":", "-")
		case ColonSpaceDash:
			s = strings.ReplaceAll(s, ":", " -")
		case ColonSpaceDashSpace:
			s = strings.ReplaceAll(s, ":", " - ")
		case ColonCustom:
			s = strings.ReplaceAll(s, ":", b.o.CustomColon)
		default:
			s = strings.ReplaceAll(strings.ReplaceAll(s, ": ", " - "), ":", "-")
		}
		s = replaced.Replace(s)
	}
	return strings.TrimRight(strings.TrimLeft(s, " ."), " ")
}

var (
	emptyBrackets = regexp.MustCompile(`(?i)[\[({](?:[a-z0-9]+[-=])?[- ._]*\x01[- ._\x01]*[\])}]`)
	aroundNothing = regexp.MustCompile(`[- ._]*\x01[- ._\x01]*`)
	device        = regexp.MustCompile(`(?i)^(aux|com[1-9]|con|lpt[1-9]|nul|prn)(\.|$)`)
)

// finish joins the pieces and tidies up: what surrounds a token without a
// value goes with it, and repeated separators become one.
func (b *builder) finish(pieces []piece) string {
	var all strings.Builder
	for _, p := range pieces {
		all.WriteString(p.text)
	}
	s := all.String()
	for {
		// Sonarr and Radarr leave [] and {imdb-} there.
		next := emptyBrackets.ReplaceAllString(s, nothing)
		if next == s {
			break
		}
		s = next
	}
	var out strings.Builder
	at := 0
	for _, m := range aroundNothing.FindAllStringIndex(s, -1) {
		out.WriteString(s[at:m[0]])
		at = m[1]
		if m[0] == 0 || m[1] == len(s) || strings.ContainsRune("[({", rune(s[m[0]-1])) || strings.ContainsRune("])}", rune(s[m[1]])) {
			continue
		}
		longest := ""
		for sep := range strings.SplitSeq(s[m[0]:m[1]], nothing) {
			if len(sep) > len(longest) {
				longest = sep
			}
		}
		if strings.HasSuffix(s[m[0]:m[1]], nothing+"-") {
			longest = "-" // it belongs to what follows, as in -Group
		}
		out.WriteString(longest)
	}
	out.WriteString(s[at:])
	s = strings.TrimSpace(single(out.String()))
	if b.folder {
		s = strings.Trim(s, " .")
	} else {
		s = strings.TrimRight(s, "- ._")
	}
	// Sonarr and Radarr let a name begin with a dot, which hides the file.
	s = strings.TrimLeft(strings.ReplaceAll(s, ellipsis, "..."), " .")
	// Windows takes these for devices, whatever follows the dot.
	return device.ReplaceAllStringFunc(s, func(m string) string { return strings.TrimSuffix(m, ".") + "_" })
}

// single makes one separator of the same one several times.
func single(s string) string {
	var out strings.Builder
	var last rune
	for _, r := range s {
		if r != last || !strings.ContainsRune("- ._", r) {
			out.WriteRune(r)
		}
		last = r
	}
	return out.String()
}
