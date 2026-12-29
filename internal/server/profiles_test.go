package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
)

func TestQualityControls(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	call := func(lib string, body map[string]any, status int) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/v1/profiles?library="+lib, strings.NewReader(string(raw)))
		w := httptest.NewRecorder()
		if err := a.qualityProfiles(w, r); err != nil || w.Code != status {
			t.Fatal(w.Code, w.Body, err)
		}
	}
	settings := profile.Settings{Language: "original", UpgradeUntil: "webdl-1080p", Qualities: []profile.QualityItem{{Name: "webdl-1080p", Allowed: true, Qualities: []string{"webdl-1080p"}}}}
	create := map[string]any{"name": "Local", "action": "create", "settings": settings}
	call("tv", create, 200)
	all, err := a.profiles.List(t.Context(), "sonarr")
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	p := all[0]
	assign := map[string]any{"action": "default", "id": p.ID}
	call("movies", assign, 422)
	call("tv", assign, 200)
	defaults, err := a.profiles.LibraryDefaults(t.Context())
	if err != nil || defaults[metadata.LibraryTV] != p.ID {
		t.Fatal(defaults, err)
	}
	create["action"] = "update"
	create["id"] = p.ID
	create["revision"] = p.Revision
	create["name"] = "Changed"
	format := cf.Format{ID: db.NewID(), App: cf.Sonarr, Origin: cf.User, Definition: cf.Definition{Name: "Example", Conditions: []cf.Condition{{Name: "Test", Type: cf.TypeReleaseTitle, Pattern: "example"}}}}
	if _, err := d.Bun.NewInsert().Model(&format).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	create["scores"] = map[string]any{db.NewID().String(): 90}
	call("tv", create, 422)
	create["scores"] = map[string]any{format.ID.String(): -90}

	call("tv", create, 200)
	call("tv", create, 409)
	for _, value := range []any{0, nil} {
		all, err = a.profiles.List(t.Context(), "sonarr")
		if err != nil || len(all) != 1 || len(all[0].Scores) != 1 {
			t.Fatal(all, err)
		}
		score := all[0].Scores[0].Value()
		if (value != nil && score != -90) || (value == nil && score != 0) {
			t.Fatal(score)
		}
		create["revision"] = all[0].Revision
		create["scores"] = map[string]any{format.ID.String(): value}
		call("tv", create, 200)
	}
	all, err = a.profiles.List(t.Context(), "sonarr")
	if err != nil || len(all) != 1 || len(all[0].Scores) != 0 {
		t.Fatal(all, err)
	}
}
