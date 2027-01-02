package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/profile/guidesync"
	"github.com/KRDucky/curator/internal/profile/recommend"
	"github.com/google/uuid"
)

func TestProfileWizardPreviewCreateAndRerun(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	app := NewApplication(d, nil, nil)
	gs := guide.NewStore(d)
	sync := guide.NewSync(gs, guidesync.Adapter{})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const key = "webdl-1080p"
	snapshot := guide.Snapshot{Guide: cf.TRaSH, Revision: "test", Profiles: []guide.Profile{{
		App: cf.Sonarr, GuideID: "72dae194fc92bf828f32cde7744e51a1", Name: "TV web",
		Settings: profile.Settings{Language: "original", Qualities: []profile.QualityItem{{Name: key, Allowed: true, Qualities: []string{key}}}, UpgradesAllowed: true, UpgradeUntil: key},
	}}}
	for _, appID := range cf.Apps {
		snapshot.Formats = append(snapshot.Formats, guide.Format{App: appID, GuideID: "test", Definition: cf.Definition{Name: "Example", Conditions: []cf.Condition{{Name: "title", Type: cf.TypeReleaseTitle, Required: true, Pattern: "example"}}}})
	}
	snapshot.Profiles[0].Scores = map[string]int{"test": 5}
	must(sync.Refresh(ctx, snapshot))
	pending, err := gs.Pending(ctx, cf.TRaSH)
	must(err)
	var ids []uuid.UUID
	for _, c := range pending {
		ids = append(ids, c.ID)
	}
	review, err := sync.PreviewReview(ctx, cf.TRaSH, ids, guide.ChangeApplied)
	must(err)
	must(sync.ReviewWithPreview(ctx, cf.TRaSH, ids, guide.ChangeApplied, "test", review.Token))
	in := wizardRequest{Guide: cf.TRaSH, Name: "My weekly shows", Answers: map[string][]string{"upgrades": {"off"}}}
	type response struct {
		ID       uuid.UUID
		Preview  string
		Changes  []recommend.Change
		Settings profile.Settings
	}
	call := func(action string, status int) response {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"action": action, "wizard": in})
		must(err)
		r := httptest.NewRequest("POST", "/api/v1/profiles?library=tv", bytes.NewReader(raw))
		w := httptest.NewRecorder()
		must(app.qualityProfiles(w, r))
		var got response
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if status == 200 {
			must(json.Unmarshal(w.Body.Bytes(), &got))
			if action == "preview-wizard" && got.Preview == "" {
				t.Fatalf("no confirmation token: %s", w.Body.String())
			}
			if action == "save-wizard" && got.ID == uuid.Nil {
				t.Fatal(w.Body.String())
			}
		}
		return got
	}
	pv := call("preview-wizard", 200)
	if pv.Settings.UpgradesAllowed {
		t.Fatal("upgrade preference ignored")
	}
	in.Preview = pv.Preview
	in.Answers["resolution"] = []string{"2160p"}
	call("save-wizard", 409) // no accepted 4K template
	delete(in.Answers, "resolution")
	in.Name = "Changed"
	call("save-wizard", 409)
	rows, err := app.profiles.List(ctx, cf.Sonarr)
	must(err)
	if len(rows) != 0 {
		t.Fatal("preview or stale submission wrote profiles")
	}
	in.Name = "My weekly shows"
	in.ID = call("save-wizard", 200).ID
	in.Answers["upgrades"] = []string{"best"}
	again := call("preview-wizard", 200)
	if len(again.Changes) == 0 || !again.Settings.UpgradesAllowed {
		t.Fatal(again)
	}
	in.Preview = again.Preview
	if call("save-wizard", 200).ID != in.ID {
		t.Fatal("rerun created a duplicate")
	}
	call("save-wizard", 409)
	p, err := app.profiles.Get(ctx, in.ID)
	must(err)
	if p.Origin != cf.TRaSH || p.EffectiveName() != in.Name || !p.Effective().UpgradesAllowed {
		t.Fatal(p)
	}
}
