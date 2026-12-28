package recommend

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/profile/guidesync"
)

// Exercise the real accepted-guide, draft, refresh, save and rerun boundary.
// Preview cannot save anything, and save must refuse a subsequently stale
// preview. Does not need either external guide checkout.
func TestRecommendationAcceptedDraftRefreshCreateReplace(t *testing.T) {
	ctx := context.Background()
	db := dbtest.Migrated(t)
	gs := guide.NewStore(db)
	sync := guide.NewSync(gs, guidesync.Adapter{})
	store := profile.NewStore(db, gs.Default)
	svc := guidesync.NewService(db, store, sync)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := args(metadata.LibraryTV, "codec", "avoid-av1", "source", "web", "resolution", "1080p")
	g := fixture(customformat.TRaSH)
	// Test a small accepted snapshot with one relevant template, and both
	// apps' formats. The pinned tests cover the whole catalogue.
	sel, err := Select(p, "", []guide.Snapshot{g}, nil)
	must(err)
	for _, tpl := range g.Profiles {
		if tpl.App == customformat.Sonarr && tpl.GuideID == sel.TemplateID {
			g.Profiles = []guide.Profile{tpl}
			break
		}
	}
	accept := func(s guide.Snapshot) {
		t.Helper()
		must(sync.Refresh(ctx, s))
		pending, err := gs.Pending(ctx, s.Guide)
		must(err)
		var ids []uuid.UUID
		for _, c := range pending {
			ids = append(ids, c.ID)
		}
		pv, err := sync.PreviewReview(ctx, s.Guide, ids, guide.ChangeApplied)
		must(err)
		must(sync.ReviewWithPreview(ctx, s.Guide, ids, guide.ChangeApplied, "test", pv.Token))
	}
	accept(g)
	read := func() Input {
		t.Helper()
		def, _, err := gs.Default(ctx)
		must(err)
		accepted, err := sync.AcceptedSnapshot(ctx, g.Guide)
		must(err)
		formats, err := store.Formats(ctx, customformat.Sonarr, g.Guide)
		must(err)
		return Input{DefaultGuide: def, Accepted: []guide.Snapshot{accepted}, Formats: formats}
	}
	in := read()
	draft, err := svc.Draft(ctx, sel.Guide, customformat.Sonarr, sel.TemplateID)
	must(err)
	in.Draft = &draft
	pv := preview(t, p, in)
	profiles, err := store.List(ctx, customformat.Sonarr)
	must(err)
	if len(profiles) != 0 {
		t.Fatal("preview saved a profile")
	}
	ready, err := svc.Refresh(ctx, pv.Profile)
	must(err)
	if !profile.SameGuideLayer(pv.Profile, ready) || !profile.SameOverlaps(pv.Profile, ready) {
		t.Fatal("preview and refresh differ")
	}
	stored, err := svc.Create(ctx, ready)
	must(err)
	if stored.ID == uuid.Nil || stored.Guide != customformat.TRaSH || stored.MixGuides {
		t.Fatalf("bad saved profile: %+v", stored)
	}
	// An accepted update after preview must not be saved as though the
	// user saw it; the M5.5 adapter preserves the previously chosen score.
	g.Revision = "test-next"
	g.Profiles[0].Scores[roles["av1"].sonarr] = 45
	accept(g)
	if _, err = svc.Create(ctx, ready); !errors.Is(err, profile.ErrStale) {
		t.Fatalf("stale draft: %v", err)
	}
	current, err := store.Get(ctx, stored.ID)
	must(err)
	var av1 uuid.UUID
	for _, f := range in.Formats {
		if f.GuideID == roles["av1"].sonarr {
			av1 = f.ID
		}
	}
	score := current.ScoreOf(av1)
	if score == nil || score.Guide == nil || *score.Guide != 45 || score.User == nil || *score.User >= 0 || score.WizardQuestion != "codec" {
		t.Fatalf("guide update erased local blocking score: %+v", score)
	}
	must(gs.SetDefault(ctx, customformat.Dictionarry))
	in = read()
	in.Current = &current
	pv = preview(t, args(metadata.LibraryTV, "upgrades", "off"), in)
	ready, err = svc.Refresh(ctx, pv.Profile)
	must(err)
	replaced, err := svc.Replace(ctx, ready)
	must(err)
	if replaced.ID != stored.ID || replaced.Guide != customformat.TRaSH || replaced.Effective().UpgradesAllowed || replaced.ScoreOf(av1).WizardQuestion != "codec" {
		t.Fatalf("rerun moved guide or forgot answer: %+v", replaced)
	}
	// An equal-value manual edit explicitly takes ownership. The marker
	// must survive both the guide's refresh and the database save boundary.
	value := replaced.ScoreOf(av1).Value()
	replaced.SetScore(av1, &value)
	ready, err = svc.Refresh(ctx, replaced)
	must(err)
	_, err = svc.Replace(ctx, ready)
	must(err)
	got, err := store.Get(ctx, stored.ID)
	must(err)
	if score := got.ScoreOf(av1); score.WizardQuestion != "" || score.Value() != value {
		t.Fatalf("equal-value manual takeover lost: %+v", score)
	}
}
