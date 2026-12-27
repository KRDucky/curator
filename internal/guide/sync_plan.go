package guide

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
)

type itemKey struct {
	app  customformat.App
	kind ItemKind
	id   string
}

func keyOf(i Item) itemKey       { return itemKey{i.App, i.Kind, i.ID} }
func changeKey(c Change) itemKey { return itemKey{c.App, c.Kind, c.ItemID} }

// JSONB can reorder object members. Compare the semantic document, not bytes.
func equalContent(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	decode := func(raw []byte) (any, error) {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var v any
		err := d.Decode(&v)
		return v, err
	}
	av, ae := decode(a)
	bv, be := decode(b)
	return ae == nil && be == nil && reflect.DeepEqual(av, bv)
}

func itemFrom(kind ItemKind, raw json.RawMessage) (Item, error) {
	i := Item{Kind: kind, Content: raw}
	switch kind {
	case ItemFormat:
		var x Format
		if e := json.Unmarshal(raw, &x); e != nil {
			return i, e
		}
		i.App = x.App
		i.ID = x.GuideID
	case ItemProfile:
		var x Profile
		if e := json.Unmarshal(raw, &x); e != nil {
			return i, e
		}
		i.App = x.App
		i.ID = x.GuideID
	case ItemScoreSet:
		var x ScoreSet
		if e := json.Unmarshal(raw, &x); e != nil {
			return i, e
		}
		i.App = x.App
		i.ID = x.Name
	case ItemGroup:
		var x Group
		if e := json.Unmarshal(raw, &x); e != nil {
			return i, e
		}
		i.App = x.App
		i.ID = x.GuideID
	case ItemConflict:
		var x Conflict
		if e := json.Unmarshal(raw, &x); e != nil {
			return i, e
		}
		i.App = x.App
		i.ID = x.ID()
	case ItemQualitySizes:
		var x QualitySizes
		if e := json.Unmarshal(raw, &x); e != nil {
			return i, e
		}
		i.App = x.App
		i.ID = x.GuideID
	default:
		return i, fmt.Errorf("unknown item kind %q", kind)
	}
	if !i.App.Valid() || i.ID == "" {
		return i, fmt.Errorf("invalid %s item identity", kind)
	}
	return i, nil
}

func formerIDs(i Item) ([]string, error) {
	switch i.Kind {
	case ItemFormat:
		var x Format
		e := json.Unmarshal(i.Content, &x)
		return x.RenamedFrom, e
	case ItemProfile:
		var x Profile
		e := json.Unmarshal(i.Content, &x)
		return x.RenamedFrom, e
	}
	return nil, nil
}

// plan compares the last accepted guide content (never the prior download).
// Renames use only the published lineage; ambiguous candidates are not also
// offered as removals while the user is deciding which one continues.
func plan(s Snapshot, accepted map[itemKey]Item, decided map[itemKey]Change) ([]Change, error) {
	items, err := s.Items()
	if err != nil {
		return nil, err
	}
	used := map[itemKey]bool{}
	// An unreadable item is present upstream, not removed. Keep its last
	// accepted version and suppress any pending change for it.
	for _, p := range s.Problems {
		if !p.NotApplicable && p.Kind.valid() && p.App.Valid() && p.ItemID != "" {
			used[itemKey{p.App, p.Kind, p.ItemID}] = true
			for _, old := range p.RenamedFrom {
				used[itemKey{p.App, p.Kind, old}] = true
			}
		}
	}
	var result []Change
	add := func(k itemKey, before, after json.RawMessage, blocked string) {
		if blocked == "" && equalContent(before, after) {
			return
		}
		if c, ok := decided[k]; ok && (c.State == ChangeSkipped || c.State == ChangeUndone) && equalContent(c.After, after) && (len(after) != 0 || equalContent(c.Before, before)) {
			return
		}
		result = append(result, Change{ID: db.NewID(), Guide: s.Guide, App: k.app, Kind: k.kind, ItemID: k.id, Revision: s.Revision, Before: before, After: after, Blocked: blocked, State: ChangePending})
	}
	for _, i := range items {
		k := keyOf(i)
		var matches []itemKey
		if _, ok := accepted[k]; ok {
			matches = append(matches, k)
		}
		old, err := formerIDs(i)
		if err != nil {
			return nil, err
		}
		for _, id := range old {
			p := itemKey{k.app, k.kind, id}
			if _, ok := accepted[p]; ok {
				matches = append(matches, p)
			}
		}
		for _, p := range matches {
			used[p] = true
		}
		switch len(matches) {
		case 0:
			add(k, nil, i.Content, "")
		case 1:
			add(k, accepted[matches[0]].Content, i.Content, "")
		default:
			var ids []string
			for _, p := range matches {
				ids = append(ids, p.id)
			}
			slices.Sort(ids)
			add(k, nil, i.Content, "ambiguous rename: choose which stored item continues ("+strings.Join(ids, ", ")+")")
		}
	}
	for k, i := range accepted {
		if !used[k] {
			add(k, i.Content, nil, "")
		}
	}
	slices.SortFunc(result, func(a, b Change) int {
		if n := strings.Compare(string(a.App), string(b.App)); n != 0 {
			return n
		}
		if n := strings.Compare(string(a.Kind), string(b.Kind)); n != 0 {
			return n
		}
		return strings.Compare(a.ItemID, b.ItemID)
	})
	return result, nil
}

// changeContent updates a prospective accepted catalog, rejecting stale
// reviews even if a caller retained the old change ID across a refresh.
func changeContent(m map[itemKey]Item, c Change, undo bool) error {
	from, to := c.Before, c.After
	if undo {
		from, to = to, from
	}
	var old, next Item
	var err error
	if len(from) > 0 {
		old, err = itemFrom(c.Kind, from)
		if err != nil {
			return err
		}
		if old.App != c.App {
			return fmt.Errorf("cross-app change")
		}
		if !equalContent(m[keyOf(old)].Content, from) {
			return fmt.Errorf("%s %s accepted content changed; refresh review", c.Kind, c.ItemID)
		}
	}
	if len(to) > 0 {
		next, err = itemFrom(c.Kind, to)
		if err != nil {
			return err
		}
		if next.App != c.App {
			return fmt.Errorf("cross-app change")
		}
		if existing := m[keyOf(next)]; len(existing.Content) > 0 && (len(from) == 0 || keyOf(old) != keyOf(next)) {
			return fmt.Errorf("%s %s already accepted", c.Kind, next.ID)
		}
	}
	if len(from) > 0 {
		delete(m, keyOf(old))
	}
	if len(to) > 0 {
		m[keyOf(next)] = next
	}
	return nil
}

func snapshotFromItems(origin customformat.Origin, rev string, items map[itemKey]Item) (Snapshot, error) {
	s := Snapshot{Guide: origin, Revision: rev}
	// Accumulate first, then sort by key to guarantee stable output.
	var ordered []Item
	for _, i := range items {
		ordered = append(ordered, i)
	}
	slices.SortFunc(ordered, func(a, b Item) int {
		if n := strings.Compare(string(a.App), string(b.App)); n != 0 {
			return n
		}
		if n := strings.Compare(string(a.Kind), string(b.Kind)); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, i := range ordered {
		switch i.Kind {
		case ItemFormat:
			var x Format
			if e := json.Unmarshal(i.Content, &x); e != nil {
				return s, e
			}
			s.Formats = append(s.Formats, x)
		case ItemProfile:
			var x Profile
			if e := json.Unmarshal(i.Content, &x); e != nil {
				return s, e
			}
			s.Profiles = append(s.Profiles, x)
		case ItemScoreSet:
			var x ScoreSet
			if e := json.Unmarshal(i.Content, &x); e != nil {
				return s, e
			}
			s.ScoreSets = append(s.ScoreSets, x)
		case ItemGroup:
			var x Group
			if e := json.Unmarshal(i.Content, &x); e != nil {
				return s, e
			}
			s.Groups = append(s.Groups, x)
		case ItemConflict:
			var x Conflict
			if e := json.Unmarshal(i.Content, &x); e != nil {
				return s, e
			}
			s.Conflicts = append(s.Conflicts, x)
		case ItemQualitySizes:
			var x QualitySizes
			if e := json.Unmarshal(i.Content, &x); e != nil {
				return s, e
			}
			s.QualitySizes = append(s.QualitySizes, x)
		default:
			return s, fmt.Errorf("unknown kind %s", i.Kind)
		}
	}
	// Score-set rows retain the entire accepted upstream map; a score only
	// becomes usable after its format is accepted. Profiles, groups and
	// conflicts still require every referenced object to be accepted.
	for i := range s.ScoreSets {
		for id := range s.ScoreSets[i].Scores {
			if _, ok := items[itemKey{s.ScoreSets[i].App, ItemFormat, id}]; !ok {
				delete(s.ScoreSets[i].Scores, id)
			}
		}
	}
	return s, s.Validate()
}

// ShrinkCount identifies one app and item kind that shrank suspiciously.
type ShrinkCount struct {
	App      customformat.App `json:"app"`
	Kind     ItemKind         `json:"kind"`
	Previous int              `json:"previous"`
	Current  int              `json:"current"`
}

// ShrinkError lists every affected count for the exact candidate revision.
// Structural, parsing, reference and pattern errors cannot be overridden.
type ShrinkError struct {
	Revision string        `json:"revision"`
	Counts   []ShrinkCount `json:"counts"`
}

func (e *ShrinkError) Error() string {
	parts := make([]string, 0, len(e.Counts))
	for _, c := range e.Counts {
		parts = append(parts, fmt.Sprintf("%s %s count: %d (previously %d)", c.App, c.Kind, c.Current, c.Previous))
	}
	return fmt.Sprintf("suspicious guide shrink, revision %s: %s", e.Revision, strings.Join(parts, "; "))
}

// Check an entire download before it can replace the last good copy.
func validateDownload(s Snapshot, previous *Snapshot) error {
	if err := s.Validate(); err != nil {
		return err
	}
	for _, f := range s.Formats {
		if err := f.Definition.CheckPatterns(); err != nil {
			return fmt.Errorf("%s %s: %w", f.App, f.GuideID, err)
		}
	}
	count := func(s Snapshot, app customformat.App, kind ItemKind) int {
		n := 0
		switch kind {
		case ItemFormat:
			for _, f := range s.Formats {
				if f.App == app {
					n++
				}
			}
		case ItemProfile:
			for _, p := range s.Profiles {
				if p.App == app {
					n++
				}
			}
		case ItemGroup:
			for _, g := range s.Groups {
				if g.App == app {
					n++
				}
			}
		case ItemQualitySizes:
			for _, q := range s.QualitySizes {
				if q.App == app {
					n++
				}
			}
		case ItemScoreSet:
			for _, x := range s.ScoreSets {
				if x.App == app {
					n++
				}
			}
		case ItemConflict:
			for _, c := range s.Conflicts {
				if c.App == app {
					n++
				}
			}
		}
		for _, p := range s.Problems {
			if !p.NotApplicable && p.App == app && p.Kind == kind && p.ItemID != "" {
				n++
			}
		}
		return n
	}
	shrink := &ShrinkError{Revision: s.Revision}
	for _, app := range customformat.Apps {
		if previous == nil && !slices.ContainsFunc(s.Formats, func(f Format) bool { return f.App == app }) {
			return fmt.Errorf("initial download has no usable %s formats", app)
		}
		for _, kind := range []ItemKind{ItemFormat, ItemProfile, ItemGroup, ItemQualitySizes, ItemScoreSet, ItemConflict} {
			n := count(s, app, kind)
			if previous != nil {
				old := count(*previous, app, kind)
				if old > 0 && (n == 0 || old >= 10 && n*2 < old) {
					shrink.Counts = append(shrink.Counts, ShrinkCount{App: app, Kind: kind, Previous: old, Current: n})
				}
			}
		}
	}
	if len(shrink.Counts) > 0 {
		return shrink
	}
	return nil
}
