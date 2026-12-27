package customformat

import (
	"context"
	"encoding/json"
	"fmt"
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
		Reason:   `It has the faults of the BR-DISK pattern it is built on, finds "VC-1" inside "HEVC-10bit", and takes "AVC" anywhere for a disc. Encodes and remuxes such as "[Group] Title [BDRip 1080p HEVC-10bit FLAC]" would be blocked.`,
		Origin:   Dictionarry,
		GuideIDs: map[App]string{Sonarr: "Full Disc", Radarr: "Full Disc"},
		Original: dictDisc + `|(AVC|DVD5|DVD9|MPEG[-]?2|NTSC|\bPAL\b|VC[-]?1|VOB[-_. ]?IFO|COMPLETE[-_. ]?(UHD)?[-_. ]?BLU[-_. ]?RAY|BR[-]?DISK)`,
		Pattern:  reallyDisc + `(?:` + dictDisc + `)|(DVD5|DVD9|MPEG[-]?2|NTSC|\bPAL\b|\bVC[-]?1\b|VOB[-_. ]?IFO|COMPLETE[-_. ]?(UHD)?[-_. ]?BLU[-_. ]?RAY|BR[-]?DISK)`,
	},
}

// Fixes lists every Curator fix.
func Fixes() []Fix { return slices.Clone(fixes) }

func (x Fix) appliesTo(c Condition) bool {
	return c.Type == TypeReleaseTitle && c.Pattern == x.Original
}

// target is the guide's condition that x replaces: the only one that looks for
// something in the title or, of several, the one named like the format.
func (x Fix) target(d Definition) (Condition, bool) {
	var found []Condition
	for _, c := range d.Conditions {
		if c.Type == TypeReleaseTitle && !c.Negate {
			found = append(found, c)
		}
	}
	if len(found) > 1 {
		found = slices.DeleteFunc(found, func(c Condition) bool { return c.Name != x.Name })
	}
	if len(found) != 1 {
		return Condition{}, false
	}
	return found[0], true
}

// Fix returns the Curator fix in effect for f, if there is one: f is the
// guide's format it is for, the user hasn't replaced the pattern with their
// own, and the fix isn't off.
func (f Format) Fix(off FixesOff) (Fix, bool) {
	for _, x := range fixes {
		if x.Origin != f.Origin || f.GuideID == "" || x.GuideIDs[f.App] != f.GuideID || off[x.ID] {
			continue
		}
		if c, ok := x.target(f.Definition); ok {
			x.Original = c.Pattern
			if slices.ContainsFunc(f.Effective().Conditions, x.appliesTo) {
				return x, true
			}
		}
	}
	return Fix{}, false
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
