package decision

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/profile"
)

// Case is a title with the rules for its releases, read once so that a whole
// search is judged by the same. It stores nothing by itself; see Service.Save.
type Case struct{ j *judge }

// Open prepares to judge releases for a title. A *Refused says why it can't.
func (s *Service) Open(ctx context.Context, title uuid.UUID) (*Case, error) {
	j, err := s.forTitle(ctx, title)
	if err != nil {
		return nil, err
	}
	return &Case{j}, nil
}

// Title is the title with its IDs, episodes and linked films.
func (c *Case) Title() Title { return *c.j.title }

// Files are the title's files.
func (c *Case) Files() []File { return c.j.files }

// Names are the names to search for, the most common first: the title's own,
// English, romaji, native, then its other names.
func (c *Case) Names() []string {
	names := c.j.title.names()
	order := []NameKind{NameMain, NameEnglish, NameRomaji, NameNative, NameAlias}
	slices.SortStableFunc(names, func(a, b titleName) int {
		return cmp.Compare(slices.Index(order, a.kind), slices.Index(order, b.kind))
	})
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		if k := library.MatchKey(n.name); !seen[k] {
			seen[k] = true
			out = append(out, n.name)
		}
	}
	return out
}

// Judge decides on a release without storing it. want are the episodes looked
// for; none for whatever it holds.
func (c *Case) Judge(ctx context.Context, r Release, want []uuid.UUID) (Decision, error) {
	return c.j.decide(ctx, r, want)
}

// Again judges the release of an earlier decision by what is known now.
func (c *Case) Again(ctx context.Context, d Decision) (Decision, error) {
	return c.j.decide(ctx, d.Release.release(d.Identity.IDs), d.Want)
}

// Save stores decisions made with a Case, all or none.
func (s *Service) Save(ctx context.Context, ds ...Decision) ([]Record, error) {
	return s.store.Save(ctx, ds...)
}

// Store is where the decisions are kept.
func (s *Service) Store() *Store { return s.store }

// PassOver turns down a release that passes every check for a reason outside
// it, as when a better one was picked. Any other decision stays as it is.
func (d Decision) PassOver(reason string) Decision {
	if d.Verdict == Grabbed {
		d.Verdict, d.Reason = NotNeeded, reason
	}
	return d
}

// Postpone puts off a release that passes every check, as when no download
// client is up. Any other decision stays as it is.
func (d Decision) Postpone(reason string, until time.Time) Decision {
	if d.Verdict == Grabbed {
		d.Verdict, d.Reason, d.WaitUntil = Waiting, reason, &until
	}
	return d
}

// Outcome is the result of a check.
func (d Decision) Outcome(k CheckKind) CheckOutcome {
	for _, c := range d.Checks {
		if c.Kind == k {
			return c.Outcome
		}
	}
	return Skipped
}

// Compare orders two decisions of one title, the better release first: by the
// profile's order of qualities, then by score.
func Compare(a, b Decision) int {
	return cmp.Or(cmp.Compare(a.rank(), b.rank()), cmp.Compare(b.Score, a.Score))
}

func (d Decision) rank() int {
	qs := d.Profile.Settings.Qualities
	i := slices.IndexFunc(qs, func(it profile.QualityItem) bool { return slices.Contains(it.Qualities, d.Release.Quality) })
	if i < 0 {
		return len(qs)
	}
	return i
}

// Finder tells which tracked titles a release could be for, so that only those
// judge it. It knows the names that Judge accepts.
type Finder struct {
	s      *Service
	byName map[metadata.Library]map[string][]uuid.UUID
	byItem map[uuid.UUID]uuid.UUID
}

// Finder reads the names of all tracked titles that aren't staged.
func (s *Service) Finder(ctx context.Context) (*Finder, error) {
	f := &Finder{s: s, byName: map[metadata.Library]map[string][]uuid.UUID{}, byItem: map[uuid.UUID]uuid.UUID{}}
	var anime *animelists.Index
	if s.cfg.Anime != nil {
		anime, _ = s.cfg.Anime.Index()
	}
	for _, lib := range metadata.Libraries {
		titles, err := s.library.Titles(ctx, lib)
		if err != nil {
			return nil, err
		}
		for _, row := range titles {
			if !row.Tracked || row.Staged {
				continue
			}
			t := &Title{Title: row}
			item, err := s.items.Get(ctx, row.ItemID)
			if err != nil {
				return nil, err
			}
			t.IDs = item.IDs
			if _, err := s.describe(ctx, t, anime); err != nil {
				return nil, err
			}
			f.byItem[row.ItemID] = row.ID
			if f.byName[lib] == nil {
				f.byName[lib] = map[string][]uuid.UUID{}
			}
			for _, n := range t.names() {
				if k := library.MatchKey(n.name); !slices.Contains(f.byName[lib][k], row.ID) {
					f.byName[lib][k] = append(f.byName[lib][k], row.ID)
				}
			}
		}
	}
	return f, nil
}

// Titles lists the tracked titles whose name or ID the release's name has.
func (f *Finder) Titles(ctx context.Context, r Release) ([]uuid.UUID, error) {
	var out []uuid.UUID
	add := func(ids ...uuid.UUID) {
		for _, id := range ids {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	for _, lib := range metadata.Libraries {
		if len(f.byName[lib]) == 0 {
			continue
		}
		read := readName(clean(r.Name), r.Size, nil, nil, Input{Library: lib, Now: f.s.cfg.Now()})
		for _, t := range read.titles() {
			add(f.byName[lib][library.MatchKey(t.name)]...)
		}
	}
	for _, id := range library.ReleaseIDs(r.Name) {
		for _, kind := range []metadata.Kind{metadata.Series, metadata.Movie} {
			item, err := f.s.items.Find(ctx, kind, id)
			if errors.Is(err, metadata.ErrUnknownItem) || id.Check() != nil {
				continue
			}
			if err != nil {
				return nil, err
			}
			if t, ok := f.byItem[item.ID]; ok {
				add(t)
			}
		}
	}
	return out, nil
}
