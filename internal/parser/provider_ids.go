package parser

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KRDucky/curator/internal/parser/rx"
)

// Provider ID tags ("{tvdb-73244}", "[tmdbid=603]", "tt0133093") in file and
// folder names. This file only reads what a name says: every ID it carries
// and where. Which kind of title an ID names (a movie, a series, one cour of
// an anime), which one wins and what to do when they disagree is decided by
// the library and metadata domains.

// IDProvider is a metadata provider whose IDs names carry. Values equal
// metadata.Provider's.
type IDProvider string

const (
	ProviderIMDb    IDProvider = "imdb"
	ProviderTMDB    IDProvider = "tmdb"
	ProviderTVDB    IDProvider = "tvdb"
	ProviderAniDB   IDProvider = "anidb"
	ProviderAniList IDProvider = "anilist"
	ProviderMAL     IDProvider = "mal"
	ProviderKitsu   IDProvider = "kitsu"
)

// ProviderID is a normalised ID: "tt" and at least seven digits for IMDb, a
// decimal number without leading zeros for the others.
type ProviderID struct {
	Provider IDProvider
	Value    string
}

// String is "tvdb:73244".
func (id ProviderID) String() string { return string(id.Provider) + ":" + id.Value }

// IDCandidate is one distinct ID a name or path carries, with every place it
// was found. Two candidates of one provider disagree; both are kept.
type IDCandidate struct {
	ProviderID
	Sources []IDSource // never empty; the nearest to the file first
}

// IDPlace is the part of a path a tag was found in. It says nothing about
// what the ID identifies: an episode file can carry its series' ID.
type IDPlace string

const (
	// PlaceName is the last name of a path (the file, or the folder when the
	// path is a folder's), or a name read on its own.
	PlaceName IDPlace = "name"
	// PlaceSeason is a season or specials folder. An anime ID here often
	// names that season or cour rather than the series.
	PlaceSeason IDPlace = "season"
	// PlaceFolder is any other folder.
	PlaceFolder IDPlace = "folder"
)

// IDSource is one place an ID was found. Input[Start:End] == Tag.
type IDSource struct {
	Input      string // the name or path exactly as given
	Component  string // the file or folder name holding the tag
	Tag        string // the tag as written, without brackets ("TVDBID-0073244")
	Start, End int    // byte offsets of Tag in Input
	Level      int    // 0 for the last name of the path, 1 for its folder, ...
	Place      IDPlace
}

// ErrOutsideRoot means a path isn't below the library root it was read for.
var ErrOutsideRoot = errors.New("path is outside the library folder")

// maxIDDigits is the most digits an ID may be written with, leading zeros
// included.
const maxIDDigits = 10

const (
	// idTagPattern is a labelled tag, or an IMDb ID by its "tt" alone. Every
	// part is delimited: a letter or digit on either side means it's part of
	// a longer word or a malformed ID. A number that goes on after a "-" or
	// "," ("123-456"), or after "." or "_" up to a closing bracket
	// ("[tvdb-12.5]"), is malformed too.
	idTagPattern = `(?<![\p{L}\p{N}])(?:` +
		`(?<provider>imdb|tmdb|tvdb|anidb|anilist|myanimelist|mal|kitsu)(?<suffix>id)?(?<sep>[-=:])` +
		`(?<value>tt[0-9]+|[0-9]+(?!-[0-9]+(?![\p{L}\p{N}])|,[0-9]|[._][0-9]+\s*[\])}】]))` +
		`|(?<value>tt[0-9]{7,10})` +
		`)(?![\p{L}\p{N}])`
)

var (
	idTagRegex = rx.I(idTagPattern)

	// idBracketRegex is a bracket that holds nothing but tags.
	idBracketRegex = rx.I(`[\[({【]\s*` + idTagPattern + `(?:[\s,;|+&/]+` + idTagPattern + `)*\s*[\])}】]`)

	specialsFolderRegex = rx.I(`^specials?$`)
	windowsPathRegex    = rx.C(`^(?:[A-Za-z]:[\\/]|\\\\)`)
)

// idTag is a valid tag in one name, in byte offsets.
type idTag struct {
	id         ProviderID
	start, end int
}

// ExtractIDs returns every provider ID tagged in a release, file or folder
// name, in the order written: in brackets or between separators as
// "provider-ID", "providerid-ID", with "=" or ":" for "-", in any case, or an
// IMDb ID by itself. Unbracketed "mal-5" and "kitsu-5" aren't tags, because
// "Mal" and "Kitsu" are also words in titles ("Kitsu-01.mkv").
//
// Numbers without a label (years, episodes, resolutions, hashes) are never
// IDs, and neither is any part of a malformed one. The error is ErrTooLong
// for names over MaxNameLength and ErrNotRecognised for names with a NUL.
func ExtractIDs(name string) ([]IDCandidate, error) {
	if tooLong(name) {
		return nil, ErrTooLong
	}
	if strings.ContainsRune(name, 0) {
		return nil, ErrNotRecognised
	}
	var c idCollector
	c.add(name, pathPart{end: len(name)}, 0)
	return c.out, nil
}

// ExtractPathIDs returns every provider ID tagged in a path's names, the
// nearest to the file first. With a root, only names below it are read, so a
// tag in the library folder's own path doesn't mark every title in it; a
// path that isn't below root is ErrOutsideRoot. An empty root reads the
// whole path.
//
// Paths are Linux paths, or Windows ones when they start with a drive or
// "\\", or have "\" and no "/"; Windows roots compare without case. "." and
// ".." are resolved by name only: nothing is looked up on disk, so symlinks
// are the caller's to resolve. Limits are ParsePath's.
func ExtractPathIDs(path, root string) ([]IDCandidate, error) {
	if len(path) > MaxPathLength || len(root) > MaxPathLength {
		return nil, ErrTooLong
	}
	if strings.ContainsRune(path, 0) || strings.ContainsRune(root, 0) {
		return nil, ErrNotRecognised
	}
	parts, windows, rooted := splitNames(path)
	if root != "" {
		rootParts, rootWindows, rootRooted := splitNames(root)
		if rooted != rootRooted || windows != rootWindows || len(parts) < len(rootParts) {
			return nil, ErrOutsideRoot
		}
		for i, rp := range rootParts {
			a, b := path[parts[i].start:parts[i].end], root[rp.start:rp.end]
			if a != b && !(windows && strings.EqualFold(a, b)) {
				return nil, ErrOutsideRoot
			}
		}
		parts = parts[len(rootParts):]
	}
	for _, p := range parts {
		if tooLong(path[p.start:p.end]) {
			return nil, ErrTooLong
		}
	}
	var c idCollector
	for level := range parts {
		c.add(path, parts[len(parts)-1-level], level)
	}
	return c.out, nil
}

// StripIDs returns a name without its provider ID tags, as a working title
// to parse: the brackets around them and the separator they leave behind go
// too. A name without tags, or over MaxNameLength, is returned unchanged.
func StripIDs(name string) string {
	if tooLong(name) {
		return name
	}
	tags := findIDTags(name)
	if len(tags) == 0 {
		return name
	}
	cuts := make([][2]int, len(tags))
	for i, t := range tags {
		cuts[i] = [2]int{t.start, t.end}
	}
	// A bracket goes with its tags, unless one of them isn't valid.
	for _, b := range idBrackets(name) {
		inside := func(c [2]int) bool { return b.start <= c[0] && c[1] <= b.end }
		if n := len(idTagRegex.Matches(name[b.start:b.end])); countFunc(cuts, inside) == n {
			i := slices.IndexFunc(cuts, inside)
			cuts = slices.Replace(cuts, i, i+n, [2]int{b.start, b.end})
		}
	}
	for _, c := range slices.Backward(cuts) {
		name = joinAround(name[:c[0]], name[c[1]:])
	}
	return name
}

func countFunc(cuts [][2]int, f func([2]int) bool) int {
	n := 0
	for _, c := range cuts {
		if f(c) {
			n++
		}
	}
	return n
}

// joinAround joins what is left of a name around a removed tag: it keeps one
// of two separators, none next to a bracket the tag shared, and keeps words
// apart.
func joinAround(before, after string) string {
	const seps = " ._-"
	if before == "" {
		// Keep the dot of a name that is only an extension now.
		if RemoveMovieFileExtension(after) == "" {
			return after
		}
		return strings.TrimLeft(after, seps)
	}
	last, size := utf8.DecodeLastRuneInString(before)
	next, _ := utf8.DecodeRuneInString(after)
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	switch {
	case strings.ContainsRune("[({【", last):
		after = strings.TrimLeft(after, seps)
	case strings.ContainsRune(seps, last) && (after == "" || strings.ContainsRune(seps+"])}】", next)):
		before = before[:len(before)-size]
	case word(last) && word(next):
		before += " "
	}
	return before + after
}

// findIDTags returns the valid tags of one name in order. The caller caps
// its length.
func findIDTags(name string) []idTag {
	matches := idTagRegex.Matches(name)
	if len(matches) == 0 {
		return nil
	}
	offsets := byteOffsets(name)
	brackets := idBrackets(name)
	var out []idTag
	for _, m := range matches {
		id, ok := normalizeID(m.Group("provider"), m.Group("value"))
		if !ok {
			continue
		}
		t := idTag{id: id, start: offsets[m.Index()], end: offsets[m.Index()+m.Length()]}
		if (id.Provider == ProviderMAL || id.Provider == ProviderKitsu) && !m.Has("suffix") && m.Group("sep") == "-" &&
			!slices.ContainsFunc(brackets, func(b pathPart) bool { return b.start <= t.start && t.end <= b.end }) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// idBrackets locates the brackets of a name that hold only tags.
func idBrackets(name string) []pathPart {
	matches := idBracketRegex.Matches(name)
	if len(matches) == 0 {
		return nil
	}
	offsets := byteOffsets(name)
	out := make([]pathPart, len(matches))
	for i, m := range matches {
		out[i] = pathPart{offsets[m.Index()], offsets[m.Index()+m.Length()]}
	}
	return out
}

// byteOffsets maps rune offsets, which matches use, to byte offsets. An
// invalid byte counts as one rune, as in []rune(s).
func byteOffsets(s string) []int {
	out := make([]int, 0, len(s)+1)
	for i := range s {
		out = append(out, i)
	}
	return append(out, len(s))
}

// normalizeID checks a tag's value and puts it in canonical form. provider
// is "" for an IMDb ID without a label.
func normalizeID(provider, value string) (ProviderID, bool) {
	p := IDProvider(strings.ToLower(provider))
	switch p {
	case "":
		p = ProviderIMDb
	case "myanimelist":
		p = ProviderMAL
	}
	digits := value
	hasTT := len(value) > 2 && strings.EqualFold(value[:2], "tt")
	if hasTT {
		digits = value[2:]
	}
	if len(digits) > maxIDDigits || (hasTT && (p != ProviderIMDb || len(digits) < 7)) {
		return ProviderID{}, false
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return ProviderID{}, false
	}
	if p == ProviderIMDb {
		return ProviderID{p, NormalizeImdbID("tt" + digits)}, true
	}
	// The providers' own IDs are 32-bit integers.
	if _, err := strconv.ParseInt(digits, 10, 32); err != nil {
		return ProviderID{}, false
	}
	return ProviderID{p, digits}, true
}

// idCollector groups tags by ID, in the order IDs are first seen.
type idCollector struct {
	out   []IDCandidate
	index map[ProviderID]int
}

func (c *idCollector) add(input string, part pathPart, level int) {
	name := input[part.start:part.end]
	tags := findIDTags(name)
	if len(tags) == 0 {
		return
	}
	place := PlaceName
	if level > 0 {
		place = PlaceFolder
		if bare := strings.TrimSpace(StripIDs(name)); seasonFolderRegex.IsMatch(bare) || specialsFolderRegex.IsMatch(bare) {
			place = PlaceSeason
		}
	}
	for _, t := range tags {
		i, ok := c.index[t.id]
		if !ok {
			if c.index == nil {
				c.index = map[ProviderID]int{}
			}
			i = len(c.out)
			c.index[t.id] = i
			c.out = append(c.out, IDCandidate{ProviderID: t.id})
		}
		c.out[i].Sources = append(c.out[i].Sources, IDSource{
			Input: input, Component: name, Tag: name[t.start:t.end],
			Start: part.start + t.start, End: part.start + t.end,
			Level: level, Place: place,
		})
	}
}

// pathPart is a byte range.
type pathPart struct{ start, end int }

// splitNames splits a path into its names, resolving "." and "..". A ".."
// that climbs past the start is kept, so it never matches a root.
func splitNames(path string) (parts []pathPart, windows, rooted bool) {
	windows = windowsPathRegex.IsMatch(path) || (strings.Contains(path, `\`) && !strings.Contains(path, "/"))
	isSep := func(b byte) bool { return b == '/' || (windows && b == '\\') }
	rooted = path != "" && isSep(path[0])
	start := 0
	for i := 0; i <= len(path); i++ {
		if i < len(path) && !isSep(path[i]) {
			continue
		}
		switch name := path[start:i]; {
		case name == "" || name == ".":
		case name == ".." && len(parts) > 0 && path[parts[len(parts)-1].start:parts[len(parts)-1].end] != "..":
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, pathPart{start, i})
		}
		start = i + 1
	}
	return parts, windows, rooted
}
