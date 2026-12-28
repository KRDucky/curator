package decision

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/parser"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

// Codec preferences are about what to download. An AV1 file that's already
// here is kept as it is: many were encoded to AV1 on purpose, and nothing in a
// file says so. So a format that turns on the codec alone is no reason to
// replace one, neither as a penalty the file gets nor as a bonus only the
// release gets. Sonarr and Radarr make no such difference.
//
// Which formats those are isn't told from their names or patterns. They are
// matched again on the file's name with another codec in it: a format whose
// outcome changes turns on the codec, whatever else it asks for.

// codecs finds video codecs in a name.
var codecs = regexp.MustCompile(`(?i)[xh][ ._-]?26[2-6]|HEVC|AVC|VVC|AV0?1|VP[89]|VC-?1|MPEG-?[24]|XviD|DivX`)

// otherCodec stands in for a codec no format knows.
const otherCodec = "OtherCodec"

// findCodecs gives the places of whole codec words in a name.
func findCodecs(name string) [][]int {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	return slices.DeleteFunc(codecs.FindAllStringIndex(name, -1), func(at []int) bool {
		before, _ := utf8.DecodeLastRuneInString(name[:at[0]])
		after, _ := utf8.DecodeRuneInString(name[at[1]:])
		return word(before) || word(after)
	})
}

// spellings are the codecs by ffprobe's names for them: the words that names
// have for each, and how one is written into a name. H.264 and HEVC get two
// spellings, as formats look for either.
var spellings = []struct{ codec, written, words string }{
	{"h264", "H.264.AVC", "h264 x264 avc"},
	{"hevc", "H.265.HEVC", "h265 x265 hevc"},
	{"av1", "AV1", "av1 av01"},
	{"vvc", "H.266.VVC", "h266 x266 vvc"},
	{"vp9", "VP9", "vp9"},
	{"vp8", "VP8", "vp8"},
	{"vc1", "VC-1", "vc1"},
	{"mpeg2video", "MPEG2", "mpeg2 h262 x262"},
	{"mpeg4", "XviD", "mpeg4 xvid divx"},
	{"h263", "H.263", "h263 x263"},
}

// codecNamed is the codec a word in a name stands for, as ffprobe calls it.
func codecNamed(word string) string {
	word = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, word)
	for _, s := range spellings {
		if s.codec == word || slices.Contains(strings.Fields(s.words), word) {
			return s.codec
		}
	}
	return word
}

// codecWords gives the places of the words that say which codec a release has,
// in its titleText. Words like it in the title or for the group aren't that:
// the group of "WEB-DL.AV1-AVC" is AVC.
func codecWords(r customformat.Release, t *Title) [][]int {
	text := titleText(r)
	all := findCodecs(text)
	at := func(w []int) string { return text[w[0]:w[1]] }
	if e := r.Parsed.Episode; e != nil && t != nil { // a movie's title is taken out of the text
		read := e.SeriesTitleInfo.Title
		for _, w := range findCodecs(read) {
			word := read[w[0]:w[1]]
			// The parser may take a codec in front of the numbers for part of
			// the title, so the title has to have it too.
			if !slices.ContainsFunc(t.names(), func(n titleName) bool {
				return slices.ContainsFunc(findCodecs(n.name), func(k []int) bool { return strings.EqualFold(n.name[k[0]:k[1]], word) })
			}) {
				continue
			}
			if i := slices.IndexFunc(all, func(w []int) bool { return strings.EqualFold(at(w), word) }); i >= 0 {
				all = slices.Delete(all, i, i+1)
			}
		}
	}
	from, to := groupAt(r)
	var out, inGroup [][]int
	for _, w := range all {
		switch {
		case w[0] < from || w[1] > to:
			out = append(out, w)
		case w[1] < to || isAV1(at(w)):
			// "1080p-AV1-GRP" is read as the group AV1-GRP. A name that ends
			// in "-AV1" and has no other codec most likely means the codec.
			inGroup = append(inGroup, w)
		}
	}
	if len(out) == 0 {
		return inGroup
	}
	return out
}

// groupAt is where the release group is in a release's titleText; from == to
// without one.
func groupAt(r customformat.Release) (from, to int) {
	text, group := titleText(r), ""
	switch p := r.Parsed; {
	case p.Episode != nil:
		group = p.Episode.ReleaseGroup
	case p.Movie != nil:
		group = p.Movie.ReleaseGroup
	}
	if group == "" {
		// The parser reads no group from "Title [1080p] - GRP".
		if i := strings.LastIndex(text, " - "); i > 0 && strings.ContainsRune("])", rune(text[i-1])) && !strings.ContainsAny(text[i+3:], " []()") {
			return i + 3, len(text)
		}
		return 0, 0
	}
	for _, f := range []struct{ before, after string }{{"-", ""}, {"[", "]"}, {"", ""}} {
		if i := strings.LastIndex(text, f.before+group+f.after); i >= 0 {
			return i + len(f.before), i + len(f.before) + len(group)
		}
	}
	return 0, 0
}

// isAV1 reports whether a file is known to be AV1. The video itself says so if
// it was probed; only without that do its names.
func (f File) isAV1(in Input) bool {
	if f.Probe != nil && f.Probe.Codec != "" {
		return isAV1(f.Probe.Codec)
	}
	for _, name := range []string{strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path)), f.Release} {
		if name == "" {
			continue
		}
		r := readName(name, 0, nil, nil, in).release
		text := titleText(r)
		if slices.ContainsFunc(codecWords(r, in.Title), func(at []int) bool { return isAV1(text[at[0]:at[1]]) }) {
			return true
		}
	}
	return false
}

func isAV1(codec string) bool { return codecNamed(codec) == "av1" }

// seen is a file as a release with what is known about the file itself in
// place of what its name says: its quality, and the codec of its video.
func seen(r customformat.Release, t *Title, q quality.Quality, codec string) (out customformat.Release, renamed bool) {
	if q.Key != quality.KeyUnknown {
		switch p := r.Parsed; {
		case p.Episode != nil:
			e := *p.Episode
			e.Quality.Quality, r.Parsed.Episode = q, &e
		case p.Movie != nil:
			m := *p.Movie
			m.Quality.Quality, r.Parsed.Movie = q, &m
		case p.Kind.IsMovie():
			r.Parsed.Movie = &parser.MovieInfo{SimpleReleaseTitle: parser.SimplifyMovieReleaseTitle(p.Name), Quality: quality.Model{Quality: q}}
		default:
			r.Parsed.Episode = &parser.EpisodeInfo{ReleaseTitle: p.Name, Quality: quality.Model{Quality: q}}
		}
	}
	if codec == "" {
		return r, false
	}
	text, words, right := titleText(r), codecWords(r, t), []string{}
	for _, at := range words {
		if w := text[at[0]:at[1]]; codecNamed(w) == codecNamed(codec) {
			right = append(right, w)
		}
	}
	if len(words) > 0 && len(right) == len(words) {
		return r, false
	}
	written := codec
	for _, s := range spellings {
		if s.codec == codecNamed(codec) {
			written = s.written
		}
	}
	if len(right) > 0 {
		written = strings.Join(right, ".")
	}
	return withCodec(r, t, written), len(words) > 0
}

// titleText is the text that release title conditions look at.
func titleText(r customformat.Release) string {
	switch p := r.Parsed; {
	case p.Episode != nil:
		return p.Episode.ReleaseTitle
	case p.Movie != nil:
		return p.Movie.SimpleReleaseTitle
	}
	return r.Parsed.Name
}

// withCodec is the release with another codec in that text. Everything else in
// the name, its title and group included, stays as it was.
func withCodec(r customformat.Release, t *Title, codec string) customformat.Release {
	text := titleText(r)
	var b strings.Builder
	from := 0
	for _, at := range codecWords(r, t) {
		b.WriteString(text[from:at[0]])
		b.WriteString(codec)
		from, codec = at[1], otherCodec
	}
	if from == 0 { // it names none
		end := len(text)
		if at, to := groupAt(r); to == end && at > 0 {
			end = len(strings.TrimRight(text[:at], " -"))
		}
		b.WriteString(text[:end] + "." + codec)
		from = end
	}
	b.WriteString(text[from:])
	switch p := r.Parsed; {
	case p.Episode != nil:
		e := *p.Episode
		e.ReleaseTitle, r.Parsed.Episode = b.String(), &e
	case p.Movie != nil:
		m := *p.Movie
		m.SimpleReleaseTitle, r.Parsed.Movie = b.String(), &m
	default:
		r.Parsed = parser.Release{Name: b.String(), Kind: r.Parsed.Kind}
	}
	return r
}

// span is a score with the least and the most it can be, whichever way the
// formats Curator can't decide on would go.
type span struct{ low, score, high int }

func (s span) plus(o span) span { return span{s.low + o.low, s.score + o.score, s.high + o.high} }

func (s span) max(o span) span {
	return span{max(s.low, o.low), max(s.score, o.score), max(s.high, o.high)}
}

func (s span) min(o span) span {
	return span{min(s.low, o.low), min(s.score, o.score), min(s.high, o.high)}
}

// part is what one format adds to a score.
func part(s profile.ScoreResult, f profile.FormatScore) span {
	switch {
	case f.Counted:
		return span{f.Score, f.Score, f.Score}
	case slices.Contains(s.Undecided, f.FormatID):
		return span{min(f.Score, 0), 0, max(f.Score, 0)}
	}
	return span{}
}

// keepAV1 values an AV1 file against one release, by the rules above. s is how
// its name scores as a release, and is changed to what counts for the file.
func (e *Engine) keepAV1(file customformat.Release, t *Title, s, release profile.ScoreResult, codec string, v *FileTrace) (profile.ScoreResult, span, error) {
	bare, err := e.score(withCodec(file, t, otherCodec))
	if err != nil {
		return s, span{}, err
	}
	swapped, err := e.score(withCodec(file, t, codec))
	if err != nil {
		return s, span{}, err
	}
	// Every result has the same formats in the same order.
	var total, own, lent span
	var given []string
	for i := range s.Formats {
		x, w := &s.Formats[i], swapped.Formats[i]
		mine := part(s, *x)
		switch {
		case x.Outcome == bare.Formats[i].Outcome && x.Outcome == w.Outcome:
			total = total.plus(mine)
		case x.Score < 0 && mine != span{}:
			v.Notes = append(v.Notes, fmt.Sprintf("%q (%d) is only about the codec, so it keeps new releases out and isn't held against this AV1 file", x.Name, x.Score))
			x.Counted = false
			if x.Outcome == customformat.Met {
				x.NotCountedReason = "it's only about the codec, which isn't held against an AV1 file that's already here"
			}
			s.Undecided = slices.DeleteFunc(s.Undecided, func(id uuid.UUID) bool { return id == x.FormatID })
		case x.Score > 0:
			own = own.plus(mine)
			if give := part(swapped, w).min(part(release, release.Formats[i])); give != (span{}) {
				lent = lent.plus(give)
				if mine == (span{}) {
					given = append(given, fmt.Sprintf("%q (%d)", x.Name, x.Score))
				}
			}
		}
	}
	credit := own.max(lent)
	v.CodecCredit = credit.score - own.score
	if len(given) > 0 && credit != own {
		v.Notes = append(v.Notes, fmt.Sprintf("The release has %s only for its codec, so this AV1 file isn't valued lower for lacking it: that adds %d", strings.Join(given, ", "), v.CodecCredit))
	}
	total = total.plus(credit)
	if total.score != v.AcquisitionScore {
		v.Notes = append(v.Notes, fmt.Sprintf("As a new release this would score %d. As an AV1 file that's already here it counts as %d", v.AcquisitionScore, total.score))
	}
	return s, total, nil
}

// codecOf is the codec a release names, all its words for it together.
func codecOf(r customformat.Release, t *Title) string {
	text := titleText(r)
	var out []string
	for _, at := range codecWords(r, t) {
		if c := text[at[0]:at[1]]; !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return otherCodec
	}
	return strings.Join(out, ".")
}
