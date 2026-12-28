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

// isAV1 reports whether a file is known to be AV1: the video itself or one of
// its names says so.
func (f File) isAV1() bool {
	if f.Probe != nil && isAV1(f.Probe.Codec) {
		return true
	}
	for _, name := range []string{filepath.Base(f.Path), f.Release} {
		if slices.ContainsFunc(findCodecs(name), func(at []int) bool { return isAV1(name[at[0]:at[1]]) }) {
			return true
		}
	}
	return false
}

func isAV1(codec string) bool {
	return strings.EqualFold(codec, "av1") || strings.EqualFold(codec, "av01")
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

// withCodec is the release with another codec in that text. Everything else
// that was read from the name stays as it was.
func withCodec(r customformat.Release, codec string) customformat.Release {
	text, group := titleText(r), ""
	switch p := r.Parsed; {
	case p.Episode != nil:
		group = p.Episode.ReleaseGroup
	case p.Movie != nil:
		group = p.Movie.ReleaseGroup
	}
	var b strings.Builder
	from := 0
	for _, at := range findCodecs(text) {
		b.WriteString(text[from:at[0]])
		b.WriteString(codec)
		from, codec = at[1], otherCodec
	}
	if from == 0 { // it names none
		end := len(text)
		if group != "" && strings.HasSuffix(text, "-"+group) {
			end -= len(group) + 1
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
func (e *Engine) keepAV1(file customformat.Release, s, release profile.ScoreResult, codec string, v *FileTrace) (profile.ScoreResult, span, error) {
	bare, err := e.score(withCodec(file, otherCodec))
	if err != nil {
		return s, span{}, err
	}
	swapped, err := e.score(withCodec(file, codec))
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
func codecOf(r customformat.Release) string {
	text := titleText(r)
	var out []string
	for _, at := range findCodecs(text) {
		if c := text[at[0]:at[1]]; !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return otherCodec
	}
	return strings.Join(out, ".")
}
