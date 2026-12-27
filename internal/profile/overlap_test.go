package profile

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/parser"
)

// worth is a profile following guide g, with each format's score.
func worth(g customformat.Origin, fs []customformat.Format, scores ...int) Profile {
	p := profileWith(g, fs...)
	for i, v := range scores {
		if p.Scores[i].Guide != nil {
			p.Scores[i].Guide = ptr(v)
		} else {
			p.Scores[i].User = ptr(v)
		}
	}
	return p
}

func av1(o customformat.Origin, id string) customformat.Format { return titleFormat(o, id, "av1") }

func expect(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %d, want %d", what, got, want)
	}
}

func TestOverlapPreservesUserBlockAgainstZeroGuideScore(t *testing.T) {
	fs := []customformat.Format{av1(customformat.TRaSH, "t"), av1(customformat.User, "")}
	expect(t, "total", total(t, worth(customformat.TRaSH, fs, 0, -10000), fs...), -10000)
}

func TestOverlapPreservesUserBlockAgainstPositiveGuideScore(t *testing.T) {
	for _, g := range customformat.Guides {
		fs := []customformat.Format{av1(g, "g"), av1(customformat.User, "")}
		expect(t, g.Name(), total(t, worth(g, fs, 500, -10000), fs...), -10000)
	}
}

func TestOverlapPreservesGuideBlockAgainstPositiveUserScore(t *testing.T) {
	fs := []customformat.Format{av1(customformat.TRaSH, "t"), av1(customformat.User, "")}
	for _, prefer := range []customformat.Origin{customformat.TRaSH, customformat.User} {
		p := worth(customformat.TRaSH, fs, -10000, 500)
		p.Prefer = prefer // a general preference isn't a choice about this penalty
		expect(t, "prefer "+string(prefer), total(t, p, fs...), -10000)
	}
}

func TestOverlapHonorsExplicitPenaltySuppression(t *testing.T) {
	guide, mine := av1(customformat.TRaSH, "t"), av1(customformat.User, "")
	fs, both := []customformat.Format{guide, mine}, []uuid.UUID{guide.ID, mine.ID}
	p := worth(customformat.TRaSH, fs, 500, -10000)
	p.Choose(both, []uuid.UUID{guide.ID})
	expect(t, "the guide's over your penalty", total(t, p, fs...), 500)
	p = worth(customformat.TRaSH, fs, -10000, 500)
	p.Choose(both, []uuid.UUID{mine.ID})
	expect(t, "yours over the guide's penalty", total(t, p, fs...), 500)
}

func TestOverlapPreservesTwoTRaSHFormatsWithUserDuplicate(t *testing.T) {
	fs := []customformat.Format{av1(customformat.TRaSH, "a"), av1(customformat.TRaSH, "b"), av1(customformat.User, "")}
	p := worth(customformat.TRaSH, fs, 100, 200, 300)
	expect(t, "with yours", total(t, p, fs...), 300)
	p.SetScore(fs[2].ID, nil)
	expect(t, "without yours", total(t, p, fs[:2]...), 300)
}

func TestOverlapPreservesTwoDictionarryFormatsWithUserDuplicate(t *testing.T) {
	fs := []customformat.Format{av1(customformat.Dictionarry, "a"), av1(customformat.Dictionarry, "b"), av1(customformat.User, "")}
	expect(t, "total", total(t, worth(customformat.Dictionarry, fs, 100, 200, 700), fs...), 300)
}

func TestOverlapPreservesPreferredGuideWithTwoFormatsPerGuide(t *testing.T) {
	fs := []customformat.Format{av1(customformat.TRaSH, "a"), av1(customformat.TRaSH, "b"), av1(customformat.Dictionarry, "c"), av1(customformat.Dictionarry, "d")}
	for prefer, want := range map[customformat.Origin]int{customformat.TRaSH: 300, customformat.Dictionarry: 70} {
		p := worth(customformat.TRaSH, fs, 100, 200, 30, 40)
		p.Prefer = prefer
		expect(t, "prefer "+string(prefer), total(t, p, fs...), want)
	}
}

func TestOverlapPreservesScoresAcrossThreeOrigins(t *testing.T) {
	fs := []customformat.Format{av1(customformat.TRaSH, "a"), av1(customformat.TRaSH, "b"), av1(customformat.Dictionarry, "c"), av1(customformat.Dictionarry, "d"), av1(customformat.User, "")}
	for prefer, want := range map[customformat.Origin]int{customformat.TRaSH: 300, customformat.Dictionarry: 70, customformat.User: 5} {
		p := worth(customformat.TRaSH, fs, 100, 200, 30, 40, 5)
		p.Prefer = prefer
		expect(t, "prefer "+string(prefer), total(t, p, fs...), want)
		p.Scores[4].User = ptr(-10000)
		expect(t, "your block, prefer "+string(prefer), total(t, p, fs...), -10000)
	}
}

func TestOverlapPreservesExplicitCountBothChoice(t *testing.T) {
	a, b, mine := av1(customformat.TRaSH, "a"), av1(customformat.TRaSH, "b"), av1(customformat.User, "")
	fs, ids := []customformat.Format{a, b, mine}, []uuid.UUID{a.ID, b.ID, mine.ID}
	p := worth(customformat.TRaSH, fs, 100, 200, 300)
	p.Choose(ids, ids)
	expect(t, "all", total(t, p, fs...), 600)
	p.Scores[0].Guide, p.Scores[1].Guide = ptr(-50), ptr(7) // a guide update
	expect(t, "after a guide update", total(t, p, fs...), 257)
}

// realPairs are the definitions of all reviewed pairs in TRaSH-Guides
// b839273 and Dictionarry 7f8638a.
func realPairs(t *testing.T) (out [][2]customformat.Format) {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/profile/reviewed-pairs.json")
	if err != nil {
		t.Fatal(err)
	}
	type side struct {
		GuideID    string                   `json:"guide_id"`
		Name       string                   `json:"name"`
		Conditions []customformat.Condition `json:"conditions"`
	}
	var pairs []struct {
		App         customformat.App `json:"app"`
		TRaSH       side             `json:"trash"`
		Dictionarry side             `json:"dictionarry"`
	}
	if err := json.Unmarshal(raw, &pairs); err != nil {
		t.Fatal(err)
	}
	for _, p := range pairs {
		made := func(o customformat.Origin, s side) customformat.Format {
			f := titleFormat(o, s.GuideID, "")
			f.App, f.Definition = p.App, customformat.Definition{Name: s.Name, Conditions: s.Conditions}
			return f
		}
		out = append(out, [2]customformat.Format{made(customformat.TRaSH, p.TRaSH), made(customformat.Dictionarry, p.Dictionarry)})
	}
	return out
}

// mismatch checks a release that only one of a real pair matches. It must
// count, whichever origin the user prefers.
func mismatch(t *testing.T, trashName, dictName, release string, trashMet, dictMet customformat.Outcome) {
	t.Helper()
	pairs := realPairs(t)
	i := slices.IndexFunc(pairs, func(p [2]customformat.Format) bool {
		return p[0].App == customformat.Radarr && p[0].Definition.Name == trashName && p[1].Definition.Name == dictName
	})
	if i < 0 {
		t.Fatalf("no pair %s and %s", trashName, dictName)
	}
	a, b := pairs[i][0], pairs[i][1]
	parsed, err := parser.Parse(release, parser.Movies)
	if err != nil {
		t.Fatal(err)
	}
	r := customformat.NewRelease(parsed)
	x, y := customformat.NewMatcher(a, nil).Evaluate(r), customformat.NewMatcher(b, nil).Evaluate(r)
	if x.Outcome != trashMet || y.Outcome != dictMet {
		t.Errorf("%s: TRaSH %s, want %s; Dictionarry %s, want %s", release, x.Outcome, trashMet, y.Outcome, dictMet)
	}
	want := 100
	if dictMet == customformat.Met {
		want = 30
	}
	for _, prefer := range customformat.Guides {
		p := worth(customformat.TRaSH, []customformat.Format{a, b}, 100, 30)
		p.App, p.Prefer = customformat.Radarr, prefer
		p.Overlaps = DetectOverlaps(p, byFormatID(a, b))
		got, err := p.Score([]customformat.MatchResult{x, y})
		if err != nil {
			t.Fatal(err)
		}
		expect(t, "prefer "+string(prefer), got.Total, want)
	}
}

func TestDVBoostAndDolbyVisionHyphenatedMismatch(t *testing.T) {
	mismatch(t, "DV Boost", "Dolby Vision", "Example.2026.2160p.WEB-DL.Dolby-Vision.HEVC-GROUP", customformat.NotMet, customformat.Met)
}

func TestDVBoostAndDolbyVisionAbbreviatedMismatch(t *testing.T) {
	mismatch(t, "DV Boost", "Dolby Vision", "Example.2026.2160p.WEB-DL.Dolby.V.HEVC-GROUP", customformat.Met, customformat.NotMet)
}

func TestRepackProperAndRepack1RealProperMismatch(t *testing.T) {
	mismatch(t, "Repack/Proper", "Repack1", "Example.2026.1080p.WEB-DL.REAL.PROPER.H264-GROUP", customformat.NotMet, customformat.Met)
}

// None of the real pairs is equal, so none may overlap by itself.
func TestNoReviewedPairOverlaps(t *testing.T) {
	pairs := realPairs(t)
	if len(pairs) != len(reviewedPairs) {
		t.Fatalf("%d definitions for %d pairs", len(pairs), len(reviewedPairs))
	}
	for i, x := range pairs {
		if !reviewed(x[0], x[1]) || x[0].GuideID != reviewedPairs[i].trash {
			t.Errorf("%s isn't reviewed pair %d", x[0].Definition.Name, i)
		}
		p := profileWith(customformat.TRaSH, x[0], x[1])
		p.App = x[0].App
		if o := DetectOverlaps(p, byFormatID(x[0], x[1])); len(o) != 0 {
			t.Errorf("%s and %s: %+v", x[0].Definition.Name, x[1].Definition.Name, o)
		}
	}
}

// changed checks a pair on the reviewed list that has the same conditions
// until change: both count from then on, also if the user had picked one.
func changed(t *testing.T, change func(trash, dict *customformat.Format)) {
	t.Helper()
	a, b := av1(customformat.TRaSH, reviewedPairs[0].trash), av1(customformat.Dictionarry, reviewedPairs[0].dictionarry)
	ids := []uuid.UUID{a.ID, b.ID}
	for _, picked := range []bool{false, true} {
		x, y := a, b
		p := worth(customformat.TRaSH, []customformat.Format{x, y}, 100, 30)
		if picked {
			p.Choose(ids, ids[:1])
		}
		expect(t, "while equal", total(t, p, x, y), 100)
		change(&x, &y)
		expect(t, "after the change", total(t, p, x, y), 130)
	}
}

func hevc() []customformat.Condition {
	return titleFormat(customformat.User, "", "hevc").Definition.Conditions
}

func TestReviewedOverlapInvalidatedWhenTRaSHConditionsChange(t *testing.T) {
	changed(t, func(a, _ *customformat.Format) { a.Definition.Conditions = hevc() })
}

func TestReviewedOverlapInvalidatedWhenDictionarryConditionsChange(t *testing.T) {
	changed(t, func(_, b *customformat.Format) { b.Definition.Conditions = hevc() })
}

func TestReviewedOverlapInvalidatedByUserConditionEdit(t *testing.T) {
	changed(t, func(a, _ *customformat.Format) { a.Edits = &customformat.Edits{Conditions: hevc()} })
	changed(t, func(_, b *customformat.Format) { b.Edits = &customformat.Edits{Conditions: hevc()} })
}

func TestNearEquivalentFormatsProduceWarningOnly(t *testing.T) {
	a, b := titleFormat(customformat.TRaSH, "a", `[xh][ ._-]?265`), titleFormat(customformat.Dictionarry, "b", `\b[xh][ ._-]?265\b`)
	p := worth(customformat.TRaSH, []customformat.Format{a, b}, 100, 30)
	expect(t, "both count", total(t, p, a, b), 130)
	if w := similarFormats(p, byFormatID(a, b), nil); len(w) != 1 || w[0].Kind != WarnSimilar {
		t.Errorf("warnings: %+v", w)
	}
}

// total is what the profile gives a release that every format matches.
func total(t *testing.T, p Profile, fs ...customformat.Format) int {
	t.Helper()
	p.Overlaps = DetectOverlaps(p, byFormatID(fs...))
	if err := p.Check(byFormatID(fs...)); err != nil {
		t.Fatal(err)
	}
	var rs []customformat.MatchResult
	for _, f := range fs {
		rs = append(rs, result(f, customformat.Met))
	}
	r, err := p.Score(rs)
	if err != nil {
		t.Fatal(err)
	}
	return r.Total
}

// A penalty is never left out for a milder score unless the user says so.
func TestOverlapKeepsPenalties(t *testing.T) {
	guide, mine := titleFormat(customformat.TRaSH, "t", "av1"), titleFormat(customformat.User, "", "av1")
	both := []uuid.UUID{guide.ID, mine.ID}
	for _, tc := range []struct{ guide, mine, want int }{
		{0, -10000, -10000},
		{500, -10000, -10000},
		{500, -1, -1},
		{-35, -10000, -10000},
		{-10000, -35, -10000},
		{-10000, 0, -10000},
		{-10000, 500, -10000},
		{-10000, -10000, -10000},
		{0, 0, 0},
		{500, 300, 500}, // no penalty: the preferred origin
	} {
		for _, prefer := range []customformat.Origin{customformat.TRaSH, customformat.User} {
			p := profileWith(customformat.TRaSH, guide, mine)
			p.Scores[0].Guide, p.Scores[1].User, p.Prefer = ptr(tc.guide), ptr(tc.mine), prefer
			want := tc.want
			if prefer == customformat.User && tc.guide >= 0 && tc.mine >= 0 {
				want = tc.mine
			}
			if got := total(t, p, guide, mine); got != want {
				t.Errorf("guide %d, yours %d, prefer %s: %d, want %d", tc.guide, tc.mine, prefer, got, want)
			}
			// Said out loud, the user's pick stands, whatever it drops.
			for id, want := range map[uuid.UUID]int{guide.ID: tc.guide, mine.ID: tc.mine} {
				q := p.Clone()
				q.Choose(both, []uuid.UUID{id})
				if got := total(t, q, guide, mine); got != want {
					t.Errorf("guide %d, yours %d, chose %d: %d", tc.guide, tc.mine, want, got)
				}
			}
			p.Choose(both, both)
			if got := total(t, p, guide, mine); got != tc.guide+tc.mine {
				t.Errorf("guide %d, yours %d, both: %d", tc.guide, tc.mine, got)
			}
		}
	}
	p := profileWith(customformat.TRaSH, guide, mine)
	p.Scores[1].User = ptr(-10000)
	if o := DetectOverlaps(p, byFormatID(guide, mine)); len(o) != 1 || o[0].ByUser || !strings.Contains(o[0].Reason, "lowers the score") {
		t.Errorf("the reason must say why the preferred origin doesn't score: %+v", o)
	}

	// A pick made before a penalty joined the overlap doesn't cover it.
	dict := titleFormat(customformat.Dictionarry, "d", "av1")
	p = profileWith(customformat.TRaSH, guide, dict) // 100, 200
	p.Choose([]uuid.UUID{guide.ID, dict.ID}, []uuid.UUID{dict.ID})
	p.SetScore(mine.ID, ptr(-10000))
	if got := total(t, p, guide, dict, mine); got != -10000 {
		t.Errorf("an old pick hid a new penalty: %d", got)
	}
	p.Choose([]uuid.UUID{guide.ID, dict.ID, mine.ID}, []uuid.UUID{dict.ID})
	if got := total(t, p, guide, dict, mine); got != 200 {
		t.Errorf("a pick that names the penalty: %d", got)
	}
}

// All formats of the origin that scores count, as that origin intends.
func TestOverlapKeepsAnOriginWhole(t *testing.T) {
	a, b := titleFormat(customformat.TRaSH, "a", "av1"), titleFormat(customformat.TRaSH, "b", "av1")
	c, d := titleFormat(customformat.Dictionarry, "c", "av1"), titleFormat(customformat.Dictionarry, "d", "av1")
	mine := titleFormat(customformat.User, "", "av1")
	for _, tc := range []struct {
		name   string
		fs     []customformat.Format // worth 100, 200, 300 ...
		prefer customformat.Origin
		want   int
	}{
		{"2+1", []customformat.Format{a, b, mine}, customformat.TRaSH, 300},
		{"2+1, yours", []customformat.Format{a, b, mine}, customformat.User, 300},
		{"2+2", []customformat.Format{a, b, c, d}, customformat.TRaSH, 300},
		{"2+2, the other", []customformat.Format{a, b, c, d}, customformat.Dictionarry, 700},
		{"three origins", []customformat.Format{a, b, c, d, mine}, customformat.Dictionarry, 700},
		{"three origins, yours", []customformat.Format{a, b, c, d, mine}, customformat.User, 500},
	} {
		p := profileWith(customformat.TRaSH, tc.fs...)
		p.Prefer = tc.prefer
		if got := total(t, p, tc.fs...); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	p := profileWith(customformat.TRaSH, a, b, mine) // 100, 200, 300
	for _, tc := range []struct {
		name           string
		among, scoring []uuid.UUID
		want           int
	}{
		{"one of the guide's over yours keeps its twin", []uuid.UUID{a.ID, mine.ID}, []uuid.UUID{a.ID}, 300},
		{"yours over one of the guide's", []uuid.UUID{a.ID, mine.ID}, []uuid.UUID{mine.ID}, 300},
		{"one of all", []uuid.UUID{a.ID, b.ID, mine.ID}, []uuid.UUID{a.ID}, 100},
		{"two of all", []uuid.UUID{a.ID, b.ID, mine.ID}, []uuid.UUID{a.ID, mine.ID}, 400},
		{"all", []uuid.UUID{a.ID, b.ID, mine.ID}, []uuid.UUID{a.ID, b.ID, mine.ID}, 600},
	} {
		q := p.Clone()
		q.Choose(tc.among, tc.scoring)
		if got := total(t, q, a, b, mine); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}

	// Without the user's say, formats of two origins never score together.
	fs := byFormatID(a, b, mine)
	p.Overlaps = DetectOverlaps(p, fs)
	p.Overlaps[0].Scoring = append(p.Overlaps[0].Scoring, mine.ID)
	if err := p.Check(fs); err == nil || !strings.Contains(err.Error(), "one origin") {
		t.Errorf("%v", err)
	}
}

// A Curator fix changes what a format matches, so equal conditions don't
// mean equal matches.
func TestOverlapRespectsCuratorFixLayer(t *testing.T) {
	for _, x := range customformat.Fixes() {
		guide := titleFormat(x.Origin, x.GuideIDs[customformat.Sonarr], x.Original)
		copied := titleFormat(customformat.User, "", x.Original)
		if _, ok := guide.Fix(nil); !ok {
			t.Fatalf("%s: the fix isn't in effect", x.ID)
		}
		if o := DetectOverlaps(profileWith(x.Origin, guide, copied), byFormatID(guide, copied)); len(o) != 0 {
			t.Errorf("%s: %+v", x.ID, o)
		}
	}
}

// Related formats differ in what they match, so both always count. The user
// is told, and can give one of them 0.
func TestReviewedPairsOnlyWarn(t *testing.T) {
	pair := reviewedPairs[0]
	a, b := titleFormat(customformat.TRaSH, pair.trash, "av1"), titleFormat(customformat.Dictionarry, pair.dictionarry, "hevc")
	fs := byFormatID(a, b)
	for _, prefer := range []customformat.Origin{customformat.TRaSH, customformat.Dictionarry} {
		p := profileWith(customformat.TRaSH, a, b) // 100, 200
		p.Prefer = prefer
		p.Overlaps = DetectOverlaps(p, fs)
		if len(p.Overlaps) != 0 {
			t.Fatalf("%+v", p.Overlaps)
		}
		for _, tc := range []struct {
			a, b customformat.Outcome
			want int
		}{{customformat.Met, customformat.NotMet, 100}, {customformat.NotMet, customformat.Met, 200}, {customformat.Met, customformat.Met, 300}} {
			if r, err := p.Score([]customformat.MatchResult{result(a, tc.a), result(b, tc.b)}); err != nil || r.Total != tc.want {
				t.Errorf("prefer %s, %s and %s: %d %v, want %d", prefer, tc.a, tc.b, r.Total, err, tc.want)
			}
		}
		w := similarFormats(p, fs, nil)
		if len(w) != 1 || w[0].Kind != WarnSimilar || !strings.Contains(w[0].Reason, "made for the same purpose") {
			t.Errorf("%+v", w)
		}
		p.SetScore(b.ID, ptr(0))
		if w := similarFormats(p, fs, nil); len(w) != 0 {
			t.Errorf("still warned about a format that scores nothing: %+v", w)
		}
	}
}

// A guide may set a bonus beside a penalty on the same releases. Neither the
// sum nor the user's general preference may hide that penalty.
func TestOverlapPenaltyBesideABonus(t *testing.T) {
	fs := []customformat.Format{av1(customformat.TRaSH, "a"), av1(customformat.TRaSH, "b"), av1(customformat.User, "")}
	for _, tc := range []struct{ mine, want int }{{5000, 500}, {300, 300}, {-35, -35}} {
		for _, prefer := range []customformat.Origin{customformat.TRaSH, customformat.User} {
			p := worth(customformat.TRaSH, fs, -10000, 10500, tc.mine)
			p.Prefer = prefer
			expect(t, "prefer "+string(prefer), total(t, p, fs...), tc.want)
		}
	}
}
