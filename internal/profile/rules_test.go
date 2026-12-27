package profile

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
)

func titleFormat(o customformat.Origin, guideID, pattern string) customformat.Format {
	return customformat.Format{ID: db.NewID(), App: customformat.Sonarr, Origin: o, GuideID: guideID, Definition: customformat.Definition{
		Name: "F " + string(o) + guideID, Conditions: []customformat.Condition{{Name: guideID, Type: customformat.TypeReleaseTitle, Pattern: pattern}}}}
}

func byFormatID(fs ...customformat.Format) map[uuid.UUID]customformat.Format {
	m := map[uuid.UUID]customformat.Format{}
	for _, f := range fs {
		m[f.ID] = f
	}
	return m
}

// profileWith follows o; formats of its own guide have a guide score.
func profileWith(o customformat.Origin, fs ...customformat.Format) Profile {
	p := Profile{ID: db.NewID(), App: customformat.Sonarr, Origin: o, GuideID: "p", Name: "P", Settings: settings(), Prefer: o}
	if !o.IsGuide() {
		p.GuideID, p.Prefer = "", customformat.TRaSH
	}
	for i, f := range fs {
		p.MixGuides = p.MixGuides || (f.Origin.IsGuide() && f.Origin != fs[0].Origin) || (f.Origin.IsGuide() && o.IsGuide() && f.Origin != o)
		s := Score{FormatID: f.ID}
		if f.Origin == o && o.IsGuide() {
			s.Guide = ptr(100 * (i + 1))
		} else {
			s.User = ptr(100 * (i + 1))
		}
		p.Scores = append(p.Scores, s)
	}
	return p
}

func TestCheckLimits(t *testing.T) {
	f := titleFormat(customformat.TRaSH, "a", "a")
	radarr := titleFormat(customformat.TRaSH, "r", "r")
	radarr.App = customformat.Radarr
	mine := titleFormat(customformat.User, "", "m")
	fs := byFormatID(f, radarr, mine)
	if err := profileWith(customformat.TRaSH, f, mine).Check(fs); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		change func(*Profile)
		want   string
	}{
		"minimum above until":      {func(p *Profile) { p.Edits = &Edits{MinScore: ptr(10001)} }, "above the upgrade-until score (10000)"},
		"until below minimum":      {func(p *Profile) { p.Settings.MinScore = 5; p.Edits = &Edits{UpgradeUntilScore: ptr(0)} }, "above"},
		"no smallest upgrade":      {func(p *Profile) { p.Edits = &Edits{MinUpgradeScore: ptr(0)} }, "at least 1"},
		"wrong app":                {func(p *Profile) { p.SetScore(radarr.ID, ptr(1)) }, "is for Radarr, but this profile is for Sonarr"},
		"unknown format":           {func(p *Profile) { p.SetScore(db.NewID(), ptr(1)) }, "doesn't exist"},
		"guide score for your own": {func(p *Profile) { p.ScoreOf(mine.ID).Guide = ptr(1) }, "your own format"},
		"delay too long":           {func(p *Profile) { p.Delay.TorrentMinutes = maxDelay + 1 }, "a year"},
		"unknown protocol":         {func(p *Profile) { p.Delay.Prefer = "ftp" }, "delay"},
		"unknown origin preferred": {func(p *Profile) { p.Prefer = "sonarr" }, "preferred origin"},
		"score out of range":       {func(p *Profile) { p.SetScore(mine.ID, ptr(1<<40)) }, "out of range"},
		"group twice": {func(p *Profile) {
			p.Groups = []GroupUse{{Guide: "trash", GroupID: "g"}, {Guide: "trash", GroupID: "g"}}
		}, "twice"},
		"group without a guide": {func(p *Profile) { p.Groups = []GroupUse{{Guide: "user", GroupID: "g"}} }, "needs its guide"},
		"choice of one":         {func(p *Profile) { p.Choices = []Choice{{Formats: []uuid.UUID{f.ID}, Scoring: []uuid.UUID{f.ID}}} }, "at least two"},
		"choice scoring none":   {func(p *Profile) { p.Choices = []Choice{{Formats: []uuid.UUID{f.ID, mine.ID}}} }, "at least one"},
		"choice scoring another one": {func(p *Profile) {
			p.Choices = []Choice{{Formats: []uuid.UUID{f.ID, mine.ID}, Scoring: []uuid.UUID{radarr.ID}}}
		}, "isn't one of"},
		"format in two choices": {func(p *Profile) {
			c := Choice{Formats: []uuid.UUID{f.ID, mine.ID}, Scoring: []uuid.UUID{f.ID}}
			p.Choices = []Choice{c, c}
		}, "in two choices"},
	} {
		p := profileWith(customformat.TRaSH, f, mine)
		tc.change(&p)
		if err := p.Check(fs); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", name, err, tc.want)
		}
	}
	// A guide's odd limits are fine once the user's edits correct them.
	p := profileWith(customformat.TRaSH, f)
	p.Settings.MinScore = 20000
	if p.Check(fs) == nil {
		t.Error("impossible limits accepted")
	}
	p.Edits = &Edits{MinScore: ptr(0)}
	if err := p.Check(fs); err != nil {
		t.Errorf("the effective settings are fine: %v", err)
	}
}

func TestSetScoreAndChoose(t *testing.T) {
	a, b, c := titleFormat(customformat.TRaSH, "a", "a"), titleFormat(customformat.User, "", "b"), titleFormat(customformat.User, "", "c")
	p := profileWith(customformat.TRaSH, a)
	p.SetScore(a.ID, ptr(0))
	if s := p.ScoreOf(a.ID); s.Value() != 0 || !s.Edited() || *s.Guide != 100 {
		t.Errorf("an explicit zero: %+v", s)
	}
	p.SetScore(a.ID, nil)
	if s := p.ScoreOf(a.ID); s.Value() != 100 || s.Edited() {
		t.Errorf("following again: %+v", s)
	}
	p.SetScore(b.ID, ptr(7))
	p.SetScore(b.ID, nil)
	p.SetScore(c.ID, nil)
	if len(p.Scores) != 1 {
		t.Errorf("left over: %+v", p.Scores)
	}
	p.Choose([]uuid.UUID{a.ID, b.ID}, []uuid.UUID{a.ID})
	p.Choose([]uuid.UUID{b.ID, c.ID}, []uuid.UUID{c.ID})
	if len(p.Choices) != 1 || p.Choices[0].Scoring[0] != c.ID {
		t.Errorf("a new choice replaces those it touches: %+v", p.Choices)
	}
	p.Choose([]uuid.UUID{b.ID, c.ID}, nil)
	if len(p.Choices) != 0 {
		t.Errorf("not cleared: %+v", p.Choices)
	}
}

func TestDetectOverlaps(t *testing.T) {
	trash, dict := titleFormat(customformat.TRaSH, "t", "av1"), titleFormat(customformat.Dictionarry, "d", "av1")
	other := titleFormat(customformat.Dictionarry, "o", "vp9")
	twin := titleFormat(customformat.Dictionarry, "z", "av1")
	mine := titleFormat(customformat.User, "", "av1")
	fs := byFormatID(trash, dict, other, twin, mine)
	scoring := func(p Profile) []uuid.UUID {
		t.Helper()
		o := DetectOverlaps(p, fs)
		if len(o) != 1 {
			t.Fatalf("got %d overlaps, want 1: %+v", len(o), o)
		}
		p.Overlaps = o
		if err := p.Check(fs); err != nil {
			t.Fatal(err)
		}
		return o[0].Scoring
	}
	for _, tc := range []struct {
		name string
		p    Profile
		want uuid.UUID
	}{
		{"the profile's own guide", profileWith(customformat.TRaSH, dict, trash, other), trash.ID},
		{"the other way round", profileWith(customformat.Dictionarry, trash, dict, other), dict.ID},
		{"by hand: the default guide then", profileWith(customformat.User, dict, trash, mine), trash.ID},
		{"a guide before your own", profileWith(customformat.TRaSH, mine, dict), dict.ID},
	} {
		if got := scoring(tc.p); !slices.Equal(got, []uuid.UUID{tc.want}) {
			t.Errorf("%s: scoring %v, want %v", tc.name, got, tc.want)
		}
	}
	for want, id := range map[customformat.Origin]uuid.UUID{customformat.TRaSH: trash.ID, customformat.Dictionarry: dict.ID, customformat.User: mine.ID} {
		p := profileWith(customformat.TRaSH, trash, dict, mine)
		p.Prefer = want
		if got := scoring(p); !slices.Equal(got, []uuid.UUID{id}) {
			t.Errorf("you prefer %s: scoring %v, want %v", want, got, id)
		}
	}
	// A guide's own look-alikes are both meant to count.
	if o := DetectOverlaps(profileWith(customformat.Dictionarry, dict, twin, other), fs); len(o) != 0 {
		t.Errorf("grouped formats of one guide: %+v", o)
	}

	p := profileWith(customformat.TRaSH, trash, dict)
	p.Choose([]uuid.UUID{trash.ID, dict.ID}, []uuid.UUID{dict.ID})
	if got := scoring(p); !slices.Equal(got, []uuid.UUID{dict.ID}) {
		t.Errorf("your pick: %v", got)
	}
	// A format that joins the overlap doesn't undo the pick, nor count.
	p.SetScore(mine.ID, ptr(5))
	if o := DetectOverlaps(p, fs)[0]; !slices.Equal(o.Scoring, []uuid.UUID{dict.ID}) || !o.ByUser || len(o.Formats) != 3 {
		t.Errorf("after another format joined: %+v", o)
	}
	p.Choose([]uuid.UUID{trash.ID, dict.ID}, []uuid.UUID{trash.ID, dict.ID})
	if o := DetectOverlaps(p, fs)[0]; len(o.Scoring) != 2 || !o.ByUser {
		t.Errorf("count both: %+v", o)
	}
	// The choice waits while there is no overlap, and applies again after.
	was := *p.ScoreOf(dict.ID)
	p.SetScore(dict.ID, nil)
	p.SetScore(mine.ID, nil)
	if o := DetectOverlaps(p, fs); len(o) != 0 {
		t.Errorf("one format can't overlap: %+v", o)
	}
	p.SetScore(dict.ID, was.User)
	if o := DetectOverlaps(p, fs)[0]; len(o.Scoring) != 2 {
		t.Errorf("the choice is lost: %+v", o)
	}

	// The user's edit of the conditions decides what a format matches.
	edited := dict
	edited.Edits = &customformat.Edits{Conditions: other.Definition.Conditions}
	if o := DetectOverlaps(profileWith(customformat.TRaSH, trash, edited), byFormatID(trash, edited)); len(o) != 0 {
		t.Errorf("an edited format still overlaps: %+v", o)
	}
}

func TestReviewedPairs(t *testing.T) {
	for i, p := range reviewedPairs {
		if slices.Index(reviewedPairs, p) != i || p.trash == "" || p.dictionarry == "" || !p.app.Valid() {
			t.Errorf("bad or repeated pair %+v", p)
		}
		a := titleFormat(customformat.TRaSH, p.trash, "a")
		b := titleFormat(customformat.Dictionarry, p.dictionarry, "b")
		a.App, b.App = p.app, p.app
		if !reviewed(a, b) || !reviewed(b, a) {
			t.Errorf("%+v isn't found", p)
		}
	}
	a := titleFormat(customformat.TRaSH, reviewedPairs[0].trash, "a")
	b := titleFormat(customformat.Dictionarry, "DoVi", "b")
	if reviewed(a, b) {
		t.Error("an unrelated format is paired")
	}
	b.Definition.FormerIDs = []string{reviewedPairs[0].dictionarry}
	if !reviewed(a, b) {
		t.Error("the pair is lost when Dictionarry renames the format")
	}
	o := DetectOverlaps(profileWith(customformat.TRaSH, a, b), byFormatID(a, b))
	if len(o) != 1 || o[0].Basis != BasisReviewed {
		t.Errorf("%+v", o)
	}
	b.Edits = &customformat.Edits{Conditions: b.Definition.Conditions}
	if reviewed(a, b) {
		t.Error("a format the user rewrote is still paired")
	}

	// With the real guides at hand, every pair must exist in them. Each file
	// is a guide.Snapshot as JSON.
	for origin, env := range map[customformat.Origin]string{customformat.TRaSH: "CURATOR_TRASH_SNAPSHOT", customformat.Dictionarry: "CURATOR_DICTIONARRY_SNAPSHOT"} {
		path := os.Getenv(env)
		if path == "" {
			t.Logf("set %s to check the pairs against the real guide", env)
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Formats []struct {
				App     customformat.App `json:"app"`
				GuideID string           `json:"guide_id"`
			} `json:"formats"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		for _, p := range reviewedPairs {
			id := p.trash
			if origin == customformat.Dictionarry {
				id = p.dictionarry
			}
			if !slices.ContainsFunc(s.Formats, func(f struct {
				App     customformat.App `json:"app"`
				GuideID string           `json:"guide_id"`
			}) bool {
				return f.App == p.app && f.GuideID == id
			}) {
				t.Errorf("%s has no %s format %q", origin, p.app, id)
			}
		}
	}
}

func result(f customformat.Format, o customformat.Outcome) customformat.MatchResult {
	return customformat.MatchResult{FormatID: f.ID, Name: f.Definition.Name, Outcome: o, Reason: "test"}
}

func TestScore(t *testing.T) {
	trash, dict := titleFormat(customformat.TRaSH, "t", "av1"), titleFormat(customformat.Dictionarry, "d", "av1")
	plain, stray := titleFormat(customformat.TRaSH, "p", "web"), titleFormat(customformat.TRaSH, "s", "x")
	fs := byFormatID(trash, dict, plain, stray)
	p := profileWith(customformat.TRaSH, trash, dict, plain) // 100, 200, 300
	p.Overlaps = DetectOverlaps(p, fs)
	const met, not, unknown = customformat.Met, customformat.NotMet, customformat.Undecided
	run := func(p Profile, a, b, c customformat.Outcome) ScoreResult {
		t.Helper()
		rs := []customformat.MatchResult{result(trash, a), result(dict, b), result(plain, c), result(stray, met)}
		got, err := p.Score(rs)
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, f := range got.Formats {
			if f.Counted {
				total += f.Score
			}
			if f.Counted && f.Outcome != met || !f.Counted && f.Outcome == met && f.NotCountedReason == "" {
				t.Errorf("unexplained: %+v", f)
			}
		}
		if total != got.Total {
			t.Errorf("total %d, counted %d", got.Total, total)
		}
		for range 5 {
			rand.Shuffle(len(rs), func(i, j int) { rs[i], rs[j] = rs[j], rs[i] })
			if again, err := p.Score(rs); err != nil || !same(got, again) {
				t.Fatalf("the order of the results matters: %v", err)
			}
		}
		return got
	}
	of := func(r ScoreResult, f customformat.Format) FormatScore {
		return r.Formats[slices.IndexFunc(r.Formats, func(x FormatScore) bool { return x.FormatID == f.ID })]
	}
	r := run(p, met, met, met)
	if d := of(r, dict); r.Total != 400 || d.Counted || d.Score != 200 || !slices.Equal(d.SuppressedBy, []uuid.UUID{trash.ID}) || !strings.Contains(d.NotCountedReason, "same conditions") {
		t.Errorf("the overlap scores once: %d %+v", r.Total, d)
	}
	if s := of(r, stray); s.Counted || !strings.Contains(s.NotCountedReason, "no score") {
		t.Errorf("a format outside the profile: %+v", s)
	}
	if r = run(p, not, met, not); r.Total != 0 || !strings.Contains(of(r, dict).NotCountedReason, "didn't match this release") {
		t.Errorf("only the suppressed one matched: %+v", r)
	}
	if r = run(p, met, unknown, not); len(r.Undecided) != 0 {
		t.Errorf("a suppressed format can't change the total: %+v", r.Undecided)
	}
	if r = run(p, unknown, met, not); !slices.Equal(r.Undecided, []uuid.UUID{trash.ID}) {
		t.Errorf("undecided: %+v", r.Undecided)
	}
	p.Choose([]uuid.UUID{trash.ID, dict.ID}, []uuid.UUID{trash.ID, dict.ID})
	p.Overlaps = DetectOverlaps(p, fs)
	if r = run(p, met, met, met); r.Total != 600 {
		t.Errorf("count both: %d", r.Total)
	}
	if _, err := p.Score([]customformat.MatchResult{result(trash, met)}); err == nil {
		t.Error("a missing match result was guessed")
	}
	if _, err := p.Score([]customformat.MatchResult{result(trash, met), result(trash, met)}); err == nil {
		t.Error("a repeated match result was accepted")
	}
}

func TestQualitiesOfTheOtherApp(t *testing.T) {
	s := settings()
	s.Qualities = append(s.Qualities, QualityItem{Name: "cam", Qualities: []string{"cam"}})
	if err := s.ValidateLimits(customformat.Radarr); err != nil {
		t.Errorf("Radarr has it: %v", err)
	}
	if err := s.ValidateLimits(customformat.Sonarr); err == nil || !strings.Contains(err.Error(), "doesn't exist in Sonarr") {
		t.Errorf("Sonarr hasn't: %v", err)
	}
}

func TestCloneSharesNothing(t *testing.T) {
	f := titleFormat(customformat.TRaSH, "a", "a")
	p := profileWith(customformat.TRaSH, f)
	p.Edits = &Edits{MinScore: ptr(1)}
	c := p.Clone()
	*c.Edits.MinScore, *c.Scores[0].Guide, c.Settings.Qualities[0].Allowed = 9, 9, false
	if *p.Edits.MinScore != 1 || *p.Scores[0].Guide != 100 || !p.Settings.Qualities[0].Allowed {
		t.Error("the copy shares data")
	}
}
