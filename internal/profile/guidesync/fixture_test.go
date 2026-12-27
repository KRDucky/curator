package guidesync

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
)

const (
	trash = customformat.TRaSH
	dict  = customformat.Dictionarry
)

type fixture struct {
	*testing.T
	ctx    context.Context
	db     *db.DB
	guides *guide.Store
	sync   *guide.Sync
	store  *profile.Store
	svc    *Service
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{T: t, ctx: context.Background(), db: dbtest.Migrated(t)}
	f.guides = guide.NewStore(f.db)
	f.sync = guide.NewSync(f.guides, Adapter{})
	f.store = profile.NewStore(f.db, f.guides.Default)
	f.svc = NewService(f.db, f.store, f.sync)
	return f
}

func (f *fixture) must(err error) {
	f.Helper()
	if err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) refused(err error, want string) {
	f.Helper()
	var r *profile.Refused
	if !errors.As(err, &r) || !strings.Contains(err.Error(), want) {
		f.Errorf("got %v, want a refusal mentioning %q", err, want)
	}
}

func ptr[T any](v T) *T { return &v }

// format matches names with pattern; formats of two guides with one pattern
// overlap.
func format(id, pattern string, from ...string) guide.Format {
	return guide.Format{App: customformat.Radarr, GuideID: id, RenamedFrom: from, Definition: customformat.Definition{Name: "F " + id,
		Conditions: []customformat.Condition{{Name: "c", Type: customformat.TypeReleaseTitle, Pattern: pattern, Required: true}}}}
}

func template(scores map[string]int) guide.Profile {
	return guide.Profile{App: customformat.Radarr, GuideID: "p", Name: "HD", Scores: scores, Settings: profile.Settings{
		Qualities: []profile.QualityItem{
			{Name: "bluray-1080p", Qualities: []string{"bluray-1080p"}, Allowed: true},
			{Name: "webdl-1080p", Qualities: []string{"webdl-1080p"}, Allowed: true},
		},
		UpgradesAllowed: true, UpgradeUntil: "bluray-1080p", UpgradeUntilScore: 1000, MinUpgradeScore: 1, Language: "original"}}
}

func snapshot(g customformat.Origin, rev string, scores map[string]int, formats ...guide.Format) guide.Snapshot {
	other := format("other", "other") // a download needs both apps
	other.App = customformat.Sonarr
	s := guide.Snapshot{Guide: g, Revision: rev, Formats: append(slices.Clone(formats), other)}
	if scores != nil {
		s.Profiles = []guide.Profile{template(scores)}
	}
	return s
}

func (f *fixture) refresh(s guide.Snapshot) {
	f.Helper()
	f.must(f.sync.Refresh(f.ctx, s))
}

func (f *fixture) pending(g customformat.Origin) []guide.Change {
	f.Helper()
	cs, err := f.guides.Pending(f.ctx, g)
	f.must(err)
	return cs
}

func ids(cs []guide.Change) []uuid.UUID {
	var out []uuid.UUID
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

// decide previews and then reviews, as the UI will.
func (f *fixture) decide(g customformat.Origin, cs []uuid.UUID, d guide.ChangeState) ([]guide.ProfileEffect, error) {
	f.Helper()
	before := f.dump()
	pv, err := f.sync.PreviewReview(f.ctx, g, cs, d)
	if after := f.dump(); after != before {
		f.Errorf("a preview changed the profiles:\n%s\n%s", before, after)
	}
	if err != nil {
		return nil, err
	}
	for _, e := range pv.Effects {
		if strings.Contains(string(encode(e)), retiring) {
			f.Errorf("a temporary ID is shown: %s", encode(e))
		}
	}
	return pv.Effects, f.sync.ReviewWithPreview(f.ctx, g, cs, d, "ok", pv.Token)
}

// accept applies everything a guide offers.
func (f *fixture) accept(s guide.Snapshot) []guide.ProfileEffect {
	f.Helper()
	f.refresh(s)
	e, err := f.decide(s.Guide, ids(f.pending(s.Guide)), guide.ChangeApplied)
	f.must(err)
	return e
}

// dump is all profiles as stored.
func (f *fixture) dump() string {
	f.Helper()
	ps, err := f.store.List(f.ctx, customformat.Radarr)
	f.must(err)
	return string(encode(ps))
}

func (f *fixture) format(g customformat.Origin, id string) customformat.Format {
	f.Helper()
	var x customformat.Format
	if err := f.db.Bun.NewSelect().Model(&x).Where("origin = ? AND app = 'radarr' AND guide_id = ?", g, id).Scan(f.ctx); err != nil {
		f.Fatalf("format %s/%s: %v", g, id, err)
	}
	return x
}

func (f *fixture) get(id uuid.UUID) profile.Profile {
	f.Helper()
	p, err := f.store.Get(f.ctx, id)
	f.must(err)
	return p
}

// linked creates a profile from the template "p".
func (f *fixture) linked(g customformat.Origin) profile.Profile {
	f.Helper()
	d, err := f.svc.Draft(f.ctx, g, customformat.Radarr, "p")
	f.must(err)
	p, err := f.svc.Create(f.ctx, d)
	f.must(err)
	return p
}

func (f *fixture) update(id uuid.UUID, change func(*profile.Profile)) profile.Profile {
	f.Helper()
	p, err := f.store.Update(f.ctx, id, func(p *profile.Profile) error { change(p); return nil })
	f.must(err)
	return p
}

// scores are a stored profile's scores in use, by guide ID.
func (f *fixture) scores(id uuid.UUID) map[string]int {
	f.Helper()
	m := map[string]int{}
	for _, s := range f.get(id).Scores {
		var x customformat.Format
		f.must(f.db.Bun.NewSelect().Model(&x).Where("id = ?", s.FormatID).Scan(f.ctx))
		m[x.GuideID] = s.Value()
	}
	return m
}

func (f *fixture) manual(scores map[uuid.UUID]int) profile.Profile { return f.byHand(scores, false) }

func (f *fixture) mixed(scores map[uuid.UUID]int) profile.Profile { return f.byHand(scores, true) }

func (f *fixture) byHand(scores map[uuid.UUID]int, mix bool) profile.Profile {
	f.Helper()
	p := profile.Profile{MixGuides: mix, App: customformat.Radarr, Origin: customformat.User, Name: "Mine", Settings: template(nil).Settings}
	for id, v := range scores {
		p.SetScore(id, &v)
	}
	p, err := f.svc.Refresh(f.ctx, p)
	f.must(err)
	p, err = f.svc.Create(f.ctx, p)
	f.must(err)
	return p
}

func effect(es []guide.ProfileEffect, kind, item string) string {
	i := slices.IndexFunc(es, func(e guide.ProfileEffect) bool { return e.Kind == kind && e.Item == item })
	if i < 0 {
		return "none"
	}
	return string(es[i].Before) + " -> " + string(es[i].After)
}
