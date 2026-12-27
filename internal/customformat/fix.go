package customformat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// Fix is a reviewed correction to a guide's pattern that is plainly wrong
// (DESIGN.md "Guide fixes"). It is applied when matching and never stored in
// the format, so the guide's version stays what the user sees and exports.
type Fix struct {
	ID   string // stable: the setting that turns it off is named after it
	Name string // the format's name
	// Reason says what is wrong with the original.
	Reason string
	Origin Origin
	// GuideIDs are the format's guide ID in each app that has it.
	GuideIDs map[App]string
	// Original is the guide's pattern: in Fixes, the one the fix was written
	// for; from Format.Fix, the one the format has now.
	Original string
	// Pattern replaces it, also after the guide changes its own: a fix
	// outranks the guide until it is turned off or dropped from Curator.
	Pattern string
}

// FixesOff holds the IDs of the fixes the user turned off. nil: all are on.
type FixesOff map[string]bool

// The disc patterns of TRaSH-Guides (b839273) and Dictionarry (7f8638a). The
// first part of Dictionarry's is TRaSH's with one character class reordered.
const (
	trashDisc = `^(?!.*\b((?<!HD[._ -]|HD)DVD|` + discTail
	dictDisc  = `^(?!.*\b((?<!HD[-_. ]|HD)DVD|` + discTail

	discTail = `BDRip|MKV|XviD|WMV|d3g|(BD)?REMUX|^(?=.*1080p)(?=.*HEVC)|[xh][-_. ]?26[45]|German.*[DM]L|((?<=\d{4}).*German.*([DM]L)?)(?=.*\b(AVC|HEVC|VC[-_. ]?1|MVC|MPEG[-_. ]?2)\b))\b)(((?=.*\b(Blu[-_. ]?ray|BD|HD[-_. ]?DVD)\b)(?=.*\b(AVC|HEVC|VC[-_. ]?1|MVC|MPEG[-_. ]?2|BDMV|ISO)\b))|^((?=.*\b(((?=.*\b((.*_)?COMPLETE.*|Dis[ck])\b)(?=.*(Blu[-_. ]?ray|HD[-_. ]?DVD)))|3D[-_. ]?BD|BR[-_. ]?DISK|Full[-_. ]?Blu[-_. ]?ray|^((?=.*((BD|UHD)[-_. ]?(25|50|66|100|ISO)))))))).*`

	// reallyDisc goes before a disc pattern. It asks for more than a bare
	// "BD", and lets 1080p with HEVC through wherever the name starts, since
	// no 1080p disc uses HEVC. The parser does the same for the BR-DISK
	// quality (quality/movie.go).
	reallyDisc = `^(?!(?=.*\b1080[pi]\b)(?=.*\bHEVC\b))(?=.*\b(?:Blu[-_. ]?ray|HD[-_. ]?DVD|BDMV|ISO|(?:\dx)?(?:BD|UHD)[-_. ]?(?:25|50|66|100|ISO)|BD[-_. ]?R|BR[-_. ]?DISK|3D[-_. ]?BD|COMPLETE|UNTOUCHED|Dis[ck])\b)`

	// otherDisc replaces the word list at the end of Dictionarry's pattern.
	// The list took AVC, VC-1, MPEG-2, NTSC and PAL alone for a disc, but
	// broadcasts and encodes have those too. What says disc by itself stays:
	// DVD5, DVD9, VOB IFO, COMPLETE BLURAY and BR-DISK. MPEG-2 or a region
	// needs DVD, DVD-R, ISO or VIDEO_TS beside it ("PAL DVD" is how trackers
	// name a whole DVD), and a region no 480p or the like, which is an encode. A
	// Blu-ray's codecs are for the first part of the pattern. Nothing here
	// counts in the name of an encode.
	otherDisc = `^(?!(?=.*\b1080[pi]\b)(?=.*\bHEVC\b))(?!.*\b(?:[xh][-_. ]?26[45]|AV1|XviD|DivX|MKV|(?:BD|BR|DVD)Rip|(?:BD|DVD)?REMUX)\b)(?:.*(?:DVD[59](?!\d|\.[01]\b)|VOB[-_. ]?IFO|COMPLETE[-_. ]?(?:UHD)?[-_. ]?BLU[-_. ]?RAY|BR[-]?DISK)|(?=.*MPEG[-]?2|(?!.*\b\d{3,4}p\b).*(?:NTSC|\bPAL\b)).*(?:\bDVD\b|DVD-?R\b|\bISO\b|\bVIDEO[-_. ]TS\b))`
)

var fixes = []Fix{
	{
		ID:       "br-disk",
		Name:     "BR-DISK",
		Reason:   `It takes a bare "BD" tag next to a codec for a disc, and its exception for 1080p HEVC encodes fails when the name starts with "[Group]". Fansub encodes such as "[Group] Title (2016) [BD 1080p HEVC FLAC]" would be blocked.`,
		Origin:   TRaSH,
		GuideIDs: map[App]string{Sonarr: "85c61753df5da1fb2aab6f2a47426b09", Radarr: "ed38b889b31be83fda192888e2286d83"},
		Original: trashDisc,
		Pattern:  reallyDisc + `(?:` + trashDisc + `)`,
	},
	{
		ID:       "full-disc",
		Name:     "Full Disc",
		Reason:   `It has the faults of the BR-DISK pattern it is built on, finds "VC-1" inside "HEVC-10bit", and takes AVC, VC-1, MPEG-2, NTSC or PAL alone for a disc. Encodes and broadcasts such as "[Group] Title [BDRip 1080p HEVC-10bit FLAC]" and "Title 1080i HDTV MPEG2" would be blocked.`,
		Origin:   Dictionarry,
		GuideIDs: map[App]string{Sonarr: "Full Disc", Radarr: "Full Disc"},
		Original: dictDisc + `|(AVC|DVD5|DVD9|MPEG[-]?2|NTSC|\bPAL\b|VC[-]?1|VOB[-_. ]?IFO|COMPLETE[-_. ]?(UHD)?[-_. ]?BLU[-_. ]?RAY|BR[-]?DISK)`,
		Pattern:  reallyDisc + `(?:` + dictDisc + `)|` + otherDisc,
	},
}

// Fixes lists every Curator fix.
func Fixes() []Fix { return slices.Clone(fixes) }

// fixFor is the fix written for f, whether or not it is in effect.
func (f Format) fixFor() (Fix, bool) {
	for _, x := range fixes {
		id := x.GuideIDs[f.App]
		if x.Origin == f.Origin && id != "" && (f.GuideID == id || slices.Contains(f.Definition.FormerIDs, id)) {
			return x, true
		}
	}
	return Fix{}, false
}

// Fix returns the Curator fix in effect for f, if there is one.
func (f Format) Fix(off FixesOff) (Fix, bool) {
	x, at, _ := f.findFix(off)
	return x, at >= 0
}

// WhyNotFixed says why the Curator fix written for f isn't in effect. "" if
// it is, or there is none.
func (f Format) WhyNotFixed(off FixesOff) string {
	_, _, why := f.findFix(off)
	return why
}

// findFix returns the fix in effect and which of the effective conditions it
// replaces the pattern of. at is -1 if there is none, with the reason when f
// is a format that has a fix.
func (f Format) findFix(off FixesOff) (x Fix, at int, why string) {
	x, ok := f.fixFor()
	if !ok {
		return Fix{}, -1, ""
	}
	if off[x.ID] {
		return Fix{}, -1, "it is turned off"
	}
	if at, why = f.fixTarget(x); at < 0 {
		return Fix{}, -1, why
	}
	x.Original = f.Effective().Conditions[at].Pattern
	return x, at, ""
}

// fixTarget finds the one effective condition that x is for, or says why
// there is none.
func (f Format) fixTarget(x Fix) (at int, why string) {
	if f.Edits == nil || len(f.Edits.Conditions) == 0 {
		return x.target(f.Definition.Conditions)
	}
	list := f.Edits.Conditions
	if p := f.Edits.FixAt; p != nil {
		switch {
		case *p >= 0 && *p < len(list) && fixable(list[*p]):
			return *p, ""
		case *p == FixUnclear:
			return -1, "Curator can't tell which of your conditions it is for"
		}
		return -1, "you replaced the condition it is for with your own"
	}
	// Not recorded, so only a condition with a name and pattern known to be
	// the guide's counts: today's, or the one the fix was written for.
	known := []Condition{{Name: x.Name, Pattern: x.Original}}
	if t, _ := x.target(f.Definition.Conditions); t >= 0 {
		known = append(known, f.Definition.Conditions[t])
	}
	for _, c := range known {
		if at, n := only(list, func(o Condition) bool { return samePattern(o, c) && o.Name == c.Name }); n == 1 {
			return at, ""
		}
	}
	return -1, "none of your conditions is known to be the guide's own"
}

// target finds the guide's condition that x is for: the only one that looks
// for something in the title; of several, the one with the pattern the fix
// was written for, or else the one with the format's name.
func (x Fix) target(list []Condition) (at int, why string) {
	for _, is := range []func(Condition) bool{
		func(Condition) bool { return true },
		func(c Condition) bool { return c.Pattern == x.Original },
		func(c Condition) bool { return c.Name == x.Name },
	} {
		at, n := only(list, func(c Condition) bool { return fixable(c) && is(c) })
		if n == 1 {
			return at, ""
		}
	}
	return -1, "Curator can't tell which of the guide's conditions it is for"
}

// follow finds where before[own] is in the list the user made of before. It
// is the condition with the same name and pattern. Under another name it only
// counts if that is all that is new in the list; otherwise it could be a rule
// of the user's, and the answer is FixUnclear.
func follow(before []Condition, own int, list []Condition) int {
	c := before[own]
	at, n := only(list, func(o Condition) bool { return samePattern(o, c) && o.Name == c.Name })
	switch {
	case n == 1:
		return at
	case n > 1:
		return FixUnclear
	case slices.ContainsFunc(list, func(o Condition) bool { return o.Name == c.Name }),
		!slices.ContainsFunc(list, func(o Condition) bool { return samePattern(o, c) }):
		return FixReplaced
	}
	at, n = only(list, func(o Condition) bool {
		o.Raw = nil
		return !slices.ContainsFunc(before, func(b Condition) bool {
			b.Raw = nil
			return reflect.DeepEqual(o, b)
		})
	})
	switch {
	case n == 0: // it was removed; what has its pattern was there before
		return FixReplaced
	case n == 1 && samePattern(list[at], c):
		return at
	}
	return FixUnclear
}

func samePattern(o, c Condition) bool { return fixable(o) && o.Pattern == c.Pattern }

func ptrTo(n int) *int { return &n }

func only(list []Condition, is func(Condition) bool) (at, n int) {
	at = -1
	for i, c := range list {
		if is(c) {
			at = i
			n++
		}
	}
	return at, n
}

// fixable reports whether c is the kind of condition fixes are for: one that
// looks for something in the title.
func fixable(c Condition) bool { return c.Type == TypeReleaseTitle && !c.Negate }

// EditConditions replaces a guide format's conditions with the user's list,
// and records which one, if any, is still the guide's own for a Curator fix.
// So the fix survives later guide updates, and never touches a condition the
// user wrote. Once the user has replaced it, or it can't be told apart, that
// stays so, even if a pattern equals the guide's again: only AttachFix, or an
// empty list, which follows the guide again, brings the fix back.
func (f *Format) EditConditions(list []Condition) {
	var fixAt *int
	if x, ok := f.fixFor(); ok && len(list) > 0 {
		edited := f.Edits != nil && len(f.Edits.Conditions) > 0
		if at, _ := f.fixTarget(x); at >= 0 {
			fixAt = ptrTo(follow(f.Effective().Conditions, at, list))
		} else if edited {
			fixAt = f.Edits.FixAt
		} else {
			fixAt = ptrTo(FixUnclear)
		}
	}
	var e Edits
	if f.Edits != nil {
		e = *f.Edits
	}
	e.Conditions, e.FixAt = slices.Clone(list), fixAt
	f.Edits = &e
	if !f.Edited() {
		f.Edits = nil
	}
}

// AttachFix is the user's explicit choice of which of their edited conditions
// the Curator fix for f replaces the pattern of. FixReplaced: none.
func (f *Format) AttachFix(at int) error {
	if _, ok := f.fixFor(); !ok {
		return errors.New("there is no Curator fix for this format")
	}
	if f.Edits == nil || len(f.Edits.Conditions) == 0 {
		return errors.New("the conditions follow the guide, so the fix finds its own")
	}
	if at != FixReplaced && (at < 0 || at >= len(f.Edits.Conditions) || !fixable(f.Edits.Conditions[at])) {
		return fmt.Errorf("a Curator fix can't be put on condition %d: it must look for something in the release title", at+1)
	}
	e := *f.Edits
	e.FixAt = &at
	f.Edits = &e
	return nil
}

// Store reads and writes the custom format settings.
type Store struct {
	db *bun.DB
}

// NewStore returns a store on d.
func NewStore(d *db.DB) *Store { return &Store{db: d.Bun} }

// settingFix is the settings key prefix of a fix's switch: true is on. No row
// is on too.
const settingFix = "customformat.fix."

// FixesOff reads which fixes the user turned off. A fix whose stored switch
// can't be read stays on, and note says so.
func (s *Store) FixesOff(ctx context.Context) (off FixesOff, note string, err error) {
	keys := make([]string, len(fixes))
	for i, x := range fixes {
		keys[i] = settingFix + x.ID
	}
	var rows []struct {
		Key   string
		Value string
	}
	if err := s.db.NewRaw("SELECT key, value::text AS value FROM settings WHERE key IN (?) ORDER BY key", bun.List(keys)).Scan(ctx, &rows); err != nil {
		return nil, "", fmt.Errorf("read the Curator fix settings: %w", err)
	}
	var bad []string
	for _, r := range rows {
		id := strings.TrimPrefix(r.Key, settingFix)
		var on *bool
		if json.Unmarshal([]byte(r.Value), &on) != nil || on == nil {
			bad = append(bad, id)
			continue
		}
		if !*on {
			if off == nil {
				off = FixesOff{}
			}
			off[id] = true
		}
	}
	if len(bad) > 0 {
		note = "the stored switch isn't true or false, so these Curator fixes stay on: " + strings.Join(bad, ", ")
	}
	return off, note, nil
}

// SetFix turns a fix on or off.
func (s *Store) SetFix(ctx context.Context, id string, on bool) error {
	if !slices.ContainsFunc(fixes, func(x Fix) bool { return x.ID == id }) {
		return fmt.Errorf("there is no Curator fix %q", id)
	}
	_, err := s.db.NewRaw(`INSERT INTO settings (key, value, updated_at) VALUES (?, to_jsonb(?::boolean), now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, settingFix+id, on).Exec(ctx)
	if err != nil {
		return fmt.Errorf("write setting %s: %w", settingFix+id, err)
	}
	return nil
}
