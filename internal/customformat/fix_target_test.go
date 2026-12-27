package customformat

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/parser"
)

// fixedAt lists which conditions of f a Curator fix rewrites.
func fixedAt(f Format) []int {
	var at []int
	for i, c := range NewMatcher(f, nil).conditions {
		if c.fixed {
			at = append(at, i)
		}
	}
	return at
}

func brDisk(t *testing.T) (f Format, at int) {
	t.Helper()
	f = fixedFormat(t, fixes[0], Sonarr)
	at = slices.IndexFunc(f.Definition.Conditions, func(c Condition) bool { return c.Pattern == fixes[0].Original })
	if fixes[0].ID != "br-disk" || at < 0 {
		t.Fatal("the BR-DISK fix isn't first or has lost its pattern")
	}
	return f, at
}

// A guide update after an unrelated edit, without a record of what the edit
// was made from.
func TestFixSurvivesAnUnrelatedEditAndAnUpdate(t *testing.T) {
	f, at := brDisk(t)
	f.Edits = &Edits{Conditions: append(slices.Clone(f.Definition.Conditions), with(title("extra", `extra`), "extra", false, false))}
	f.Definition.Conditions = slices.Clone(f.Definition.Conditions)
	f.Definition.Conditions[at].Pattern = `^.`
	if got := fixedAt(f); !slices.Equal(got, []int{at}) {
		t.Errorf("fixed %v, want only %d", got, at)
	}
}

func TestFixLeavesOtherConditionsAlone(t *testing.T) {
	f, at := brDisk(t)
	old := f.Definition.Conditions[at]
	for name, extra := range map[string]Condition{
		"negated":  with(title("", old.Pattern), "not old", false, true),
		"positive": title("old", old.Pattern),
	} {
		list := append(slices.Clone(f.Definition.Conditions), extra)
		list[at].Pattern = `MYDISC`
		edited := f
		edited.Edits = &Edits{Conditions: list}
		if got := fixedAt(edited); got != nil {
			t.Errorf("%s: fixed %v although the user replaced the pattern", name, got)
		}
		beside := f
		beside.Edits = &Edits{Conditions: append(slices.Clone(f.Definition.Conditions), extra)}
		if got := fixedAt(beside); !slices.Equal(got, []int{at}) {
			t.Errorf("%s: fixed %v, want only %d", name, got, at)
		}
	}
}

func TestMalformedConditionStaysRequired(t *testing.T) {
	const ok = `{"name":"1080p","implementation":"ReleaseTitleSpecification","negate":false,"required":false,"fields":{"value":"1080p"}}`
	r := parsed(t, parser.TV, "Show.S01E01.1080p.WEB-DL.x264-GRP")
	for name, tc := range map[string]struct {
		condition string
		want      Outcome
	}{
		"unreadable name, required":     {`{"name":123,"implementation":"ReleaseTitleSpecification","required":true,"fields":{"value":"2160p"}}`, Undecided},
		"unreadable negate, required":   {`{"name":"x","implementation":"ReleaseTitleSpecification","negate":"no","required":true,"fields":{"value":"2160p"}}`, Undecided},
		"unreadable required":           {`{"name":"x","implementation":"ReleaseTitleSpecification","required":"yes","fields":{"value":"2160p"}}`, Undecided},
		"unreadable name and required":  {`{"name":123,"implementation":"ReleaseTitleSpecification","required":1,"fields":{"value":"2160p"}}`, Undecided},
		"unreadable value, required":    {`{"name":"x","implementation":"ReleaseTitleSpecification","required":true,"fields":{"value":5}}`, Undecided},
		"unreadable name, optional":     {`{"name":123,"implementation":"ReleaseTitleSpecification","required":false,"fields":{"value":"2160p"}}`, Met},
		"unreadable negate, optional":   {`{"name":"x","implementation":"ReleaseTitleSpecification","negate":"no","fields":{"value":"2160p"}}`, Met},
		"unreadable value, optional":    {`{"name":"x","implementation":"ReleaseTitleSpecification","fields":{"value":5}}`, Met},
		"null flags count as not given": {`{"name":123,"implementation":"ReleaseTitleSpecification","required":null,"fields":{"value":"2160p"}}`, Met},
	} {
		in := []byte(spec(ok + "," + tc.condition))
		d, err := ParseArr(Sonarr, in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := d.Validate(Sonarr); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := Evaluate(Format{App: Sonarr, Origin: User, Definition: d}, r); got.Outcome != tc.want {
			t.Errorf("%s: %s (%s), want %s", name, got.Outcome, got.Reason, tc.want)
		}
		out, err := d.ArrJSON(Sonarr)
		if err != nil {
			t.Fatal(err)
		}
		sameJSON(t, out, in)
	}
	// The flags are kept even when something read before them is broken.
	d, err := ParseArr(Sonarr, []byte(spec(`{"name":123,"implementation":"ReleaseTitleSpecification","negate":true,"required":true,"fields":{"value":"x"}}`)))
	if err != nil || !d.Conditions[0].Negate || !d.Conditions[0].Required {
		t.Errorf("lost a flag: %+v, %v", d.Conditions, err)
	}
}

// Everything a format goes through: edits and guide updates in any order,
// stored and read back in between.
func TestFixThroughEditsAndUpdates(t *testing.T) {
	const updated = `^.`
	extra := title("extra", `extra`)
	type steps struct {
		*testing.T
		f  Format
		at int
	}
	store := func(s *steps) {
		b, err := json.Marshal(s.f.Edits)
		if err != nil {
			s.Fatal(err)
		}
		s.f.Edits = nil
		if err := json.Unmarshal(b, &s.f.Edits); err != nil {
			s.Fatal(err)
		}
	}
	update := func(pattern string) func(*steps) {
		return func(s *steps) {
			s.f.Definition.Conditions = slices.Clone(s.f.Definition.Conditions)
			s.f.Definition.Conditions[s.at].Pattern = pattern
		}
	}
	// change edits the list the user sees: a copy of the effective one.
	change := func(edit func(list []Condition, at int) []Condition) func(*steps) {
		return func(s *steps) {
			guides := slices.Clone(s.f.Definition.Conditions)
			s.f.EditConditions(edit(slices.Clone(s.f.Effective().Conditions), s.at))
			store(s)
			if fixedAt(s.f); !reflect.DeepEqual(s.f.Definition.Conditions, guides) {
				s.Error("the guide's version was changed")
			}
		}
	}
	add := change(func(l []Condition, _ int) []Condition { return append(l, extra) })
	addFirst := change(func(l []Condition, _ int) []Condition { return append([]Condition{extra}, l...) })
	addCopy := change(func(l []Condition, at int) []Condition {
		return append(l, with(l[at], "copy", false, true), with(l[at], "copy 2", false, false))
	})
	rename := change(func(l []Condition, at int) []Condition { l[at].Name = "My discs"; return l })
	optional := change(func(l []Condition, at int) []Condition { l[at].Required = !l[at].Required; return l })
	replace := change(func(l []Condition, at int) []Condition { l[at].Pattern = `MYDISC`; return l })
	replaceAndKeepOld := change(func(l []Condition, at int) []Condition {
		l = append(l, title("old", l[at].Pattern))
		l[at].Pattern = `MYDISC`
		return l
	})
	negate := change(func(l []Condition, at int) []Condition { l[at].Negate = true; return l })
	remove := change(func(l []Condition, at int) []Condition { return append(slices.Delete(l, at, at+1), extra) })
	twice := change(func(l []Condition, at int) []Condition { return append(l, l[at]) })
	replaceRenameKeepOld := change(func(l []Condition, at int) []Condition {
		l = append(l, title("My other rule", l[at].Pattern))
		l[at].Name, l[at].Pattern = "My disc rule", `MYDISC`
		return l
	})
	renameAndAdd := change(func(l []Condition, at int) []Condition { l[at].Name = "My discs"; return append(l, extra) })
	justRemove := change(func(l []Condition, at int) []Condition { return slices.Delete(l, at, at+1) })
	attach := func(at int) func(*steps) {
		return func(s *steps) {
			if at >= 0 {
				at += s.at
			}
			if err := s.f.AttachFix(at); err != nil {
				s.Fatal(err)
			}
			store(s)
		}
	}
	reset := func(s *steps) { s.f.EditConditions(nil) }

	for name, tc := range map[string]struct {
		steps []func(*steps)
		want  int // which condition is fixed, counted from the guide's; -1: none
		says  string
	}{
		"nothing":                            {nil, 0, ""},
		"update":                             {[]func(*steps){update(updated)}, 0, ""},
		"unrelated edit":                     {[]func(*steps){add}, 0, ""},
		"unrelated edit, update":             {[]func(*steps){add, update(updated)}, 0, ""},
		"update, unrelated edit, update":     {[]func(*steps){update(`v2`), add, update(updated)}, 0, ""},
		"update, edit, update, edit, update": {[]func(*steps){update(`v2`), add, update(`v3`), rename, update(updated)}, 0, ""},
		"moved down, update":                 {[]func(*steps){update(`v2`), addFirst, update(updated)}, 1, ""},
		"renamed, update":                    {[]func(*steps){update(`v2`), rename, update(updated)}, 0, ""},
		"made optional, update":              {[]func(*steps){update(`v2`), optional, update(updated)}, 0, ""},
		"copies beside it, update":           {[]func(*steps){update(`v2`), addCopy, update(updated)}, 0, ""},
		"replaced":                           {[]func(*steps){replace}, -1, "you replaced"},
		"replaced, update":                   {[]func(*steps){replace, update(updated)}, -1, "you replaced"},
		"replaced, guide adopts the same":    {[]func(*steps){replace, update(`MYDISC`)}, -1, "you replaced"},
		"replaced, guide adopts the same, unrelated edit": {[]func(*steps){replace, update(`MYDISC`), add}, -1, "you replaced"},
		"replaced and renamed, old pattern in a new one":  {[]func(*steps){replaceRenameKeepOld}, -1, "can't tell"},
		"replaced, old pattern kept":                      {[]func(*steps){replaceAndKeepOld, update(updated)}, -1, "you replaced"},
		"replaced after an update and an edit":            {[]func(*steps){update(`v2`), add, update(`v3`), replace}, -1, "you replaced"},
		"replaced, then an unrelated edit":                {[]func(*steps){replace, add, update(updated)}, -1, "you replaced"},
		"negated":                                         {[]func(*steps){negate, update(updated)}, -1, "you replaced"},
		"removed":                                         {[]func(*steps){remove, update(updated)}, -1, "you replaced"},
		"two identical ones":                              {[]func(*steps){twice}, -1, "can't tell"},
		"two identical ones, then an update":              {[]func(*steps){twice, update(updated)}, -1, "can't tell"},
		"replaced, then following the guide":              {[]func(*steps){replace, update(updated), reset}, 0, ""},
		"replaced, then the guide's own chosen":           {[]func(*steps){replace, change(func(l []Condition, at int) []Condition { l[at].Pattern = fixes[0].Original; return l }), update(updated)}, -1, "you replaced"},

		"replaced, guide adopts the same, followed again":  {[]func(*steps){replace, update(`MYDISC`), reset, add, update(updated)}, 0, ""},
		"replaced, guide adopts the same, attached again":  {[]func(*steps){replace, update(`MYDISC`), attach(0), add, update(updated)}, 0, ""},
		"replaced and renamed, then an unrelated edit":     {[]func(*steps){replaceRenameKeepOld, add, update(updated)}, -1, "can't tell"},
		"replaced and renamed, then attached to the other": {[]func(*steps){replaceRenameKeepOld, attach(1), addFirst, update(updated)}, 2, ""},
		"replaced and renamed, then attached to none":      {[]func(*steps){replaceRenameKeepOld, attach(FixReplaced), add}, -1, "you replaced"},
		"renamed beside another new one":                   {[]func(*steps){renameAndAdd}, -1, "can't tell"},
		"renamed beside another new one, attached":         {[]func(*steps){renameAndAdd, attach(0), update(updated)}, 0, ""},
		"renamed with a copy that was there":               {[]func(*steps){addCopy, rename, update(updated)}, 0, ""},
		"removed with a copy that was there":               {[]func(*steps){addCopy, justRemove, update(updated)}, -1, "you replaced"},
		"detached":                                         {[]func(*steps){add, attach(FixReplaced), add, update(updated)}, -1, "you replaced"},
	} {
		t.Run(name, func(t *testing.T) {
			f, at := brDisk(t)
			s := &steps{T: t, f: f, at: at}
			for _, step := range tc.steps {
				step(s)
			}
			if err := s.f.Validate(); err != nil {
				t.Fatal(err)
			}
			var want []int
			if tc.want >= 0 {
				want = []int{at + tc.want}
			}
			if got := fixedAt(s.f); !slices.Equal(got, want) {
				t.Errorf("fixed %v, want %v", got, want)
			}
			if _, ok := s.f.Fix(nil); ok != (tc.want >= 0) {
				t.Errorf("Fix says %v", ok)
			}
			why := s.f.WhyNotFixed(nil)
			res := Evaluate(s.f, parsed(t, parser.TV, "Show.S01E01.1080p.WEB-DL.x264-GRP"))
			if (why == "") != (tc.says == "") || !strings.Contains(why, tc.says) || !strings.Contains(res.Reason, why) {
				t.Errorf("why %q, result %q; want %q", why, res.Reason, tc.says)
			}
		})
	}
}

// Dictionarry's ID is the name, so a rename changes it.
func TestFixFollowsAGuideRename(t *testing.T) {
	i := slices.IndexFunc(fixes, func(x Fix) bool { return x.ID == "full-disc" })
	for _, app := range Apps {
		f := fixedFormat(t, fixes[i], app)
		want := fixedAt(f)
		f.GuideID, f.Definition.Name = "Complete Disc", "Complete Disc"
		if got := fixedAt(f); got != nil || len(want) != 1 {
			t.Errorf("%s: fixed %v on the new name alone", app, got)
		}
		f.Definition.FormerIDs = []string{"Discs", "Full Disc"}
		if got := fixedAt(f); !slices.Equal(got, want) {
			t.Errorf("%s: fixed %v, want %v after the rename", app, got, want)
		}
		if _, ok := f.Fix(FixesOff{"full-disc": true}); ok || f.WhyNotFixed(FixesOff{"full-disc": true}) == "" {
			t.Errorf("%s: the switch doesn't work after the rename", app)
		}
		f.Origin = TRaSH
		if got := fixedAt(f); got != nil {
			t.Errorf("%s: fixed another guide's format", app)
		}
	}
}

func TestFixTargetIsNotGuessed(t *testing.T) {
	f, at := brDisk(t)
	// The guide splits the pattern in two, neither named like the format.
	f.Definition.Conditions = append(slices.Clone(f.Definition.Conditions), title("b", `b`))
	f.Definition.Conditions[at].Name, f.Definition.Conditions[at].Pattern = "a", `a`
	if got := fixedAt(f); got != nil || !strings.Contains(f.WhyNotFixed(nil), "can't tell") {
		t.Errorf("fixed %v, why %q", got, f.WhyNotFixed(nil))
	}
	// An edit made meanwhile stays unclear when the guide is clear again.
	g := f
	g.EditConditions(append(slices.Clone(f.Definition.Conditions), title(fixes[0].Name, fixes[0].Original)))
	first, _ := brDisk(t)
	g.Definition = first.Definition
	if got := fixedAt(g); got != nil || *g.Edits.FixAt != FixUnclear {
		t.Errorf("fixed %v, recorded %d", got, *g.Edits.FixAt)
	}
	// With its pattern unchanged it is still known, whatever it is called.
	f.Definition.Conditions[at].Pattern = fixes[0].Original
	if got := fixedAt(f); !slices.Equal(got, []int{at}) {
		t.Errorf("fixed %v, want only %d", got, at)
	}
	// An older edit without a record, and a guide that has moved on.
	f, at = brDisk(t)
	f.Edits = &Edits{Conditions: []Condition{title("x", `v2`)}}
	f.Definition.Conditions = slices.Clone(f.Definition.Conditions)
	f.Definition.Conditions[at].Pattern = `v3`
	if got := fixedAt(f); got != nil || !strings.Contains(f.WhyNotFixed(nil), "known to be the guide's") {
		t.Errorf("fixed %v, why %q", got, f.WhyNotFixed(nil))
	}
	f.EditConditions(append(slices.Clone(f.Edits.Conditions), title("y", `y`)))
	if f.Edits.FixAt != nil {
		t.Errorf("recorded %d although it isn't known", *f.Edits.FixAt)
	}
}

func TestEditConditions(t *testing.T) {
	f, at := brDisk(t)
	f.Edits = &Edits{Name: ptr("Mine")}
	list := append(slices.Clone(f.Definition.Conditions), title("extra", `extra`))
	f.EditConditions(list)
	list[at].Pattern = "changed later"
	if f.Edits.Conditions[at].Pattern == "changed later" || *f.Edits.Name != "Mine" || *f.Edits.FixAt != at {
		t.Errorf("edits are %+v", f.Edits)
	}
	for _, bad := range []int{-3, at + 1 + len(list), len(list) - 1} {
		g := f
		e := *f.Edits
		e.Conditions = append(slices.Clone(e.Conditions[:len(e.Conditions)-1]), with(title("", `n`), "n", false, true))
		e.FixAt = &bad
		g.Edits = &e
		if g.Validate() == nil {
			t.Errorf("a fix on condition %d was accepted", bad)
		}
		if got := fixedAt(g); got != nil {
			t.Errorf("fix_at %d: fixed %v", bad, got)
		}
	}
	saved := *f.Edits.FixAt
	for _, bad := range []int{FixUnclear, len(list)} {
		if f.AttachFix(bad) == nil || *f.Edits.FixAt != saved {
			t.Errorf("attached the fix to condition %d", bad)
		}
	}
	f.EditConditions(nil)
	if f.AttachFix(at) == nil || f.AttachFix(FixReplaced) == nil {
		t.Error("attached the fix to conditions that follow the guide")
	}
	if f.Edits == nil || f.Edits.Conditions != nil || f.Edits.FixAt != nil || *f.Edits.Name != "Mine" {
		t.Errorf("following the guide again left %+v", f.Edits)
	}
	f.Edits = nil
	f.EditConditions(nil)
	if f.Edits != nil {
		t.Errorf("no edits left %+v", f.Edits)
	}
	// A format without a fix records nothing.
	other := guideFormat()
	other.EditConditions([]Condition{title("a", `a`)})
	if other.Edits.FixAt != nil {
		t.Error("recorded a fix for a format that has none")
	}
	if other.AttachFix(0) == nil {
		t.Error("attached a fix to a format that has none")
	}
}
