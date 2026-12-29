package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestOfferProjection(t *testing.T) {
	o := search.Offer{Page: "https://example.invalid/?apikey=secret"}
	o.Decision.Release.Name = "Example"
	o.Decision.Release.Hash = "hidden-hash"
	for _, kind := range []decision.CheckKind{decision.CheckTitle, decision.CheckEpisodes, decision.CheckQuality} {
		o.Decision.Checks = []decision.Check{{Kind: kind, Outcome: decision.Failed}}
		row := offerRow(o)
		raw, err := json.Marshal(row)
		if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "hidden-hash") || row["allowed"] != kind.Overridable() {
			t.Fatal("unsafe offer")
		}
	}
}

func TestSearchControls(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, nil, nil)
	a.Searches = search.NewService(search.NewStore(d, keys), nil, nil, nil, nil)
	call := func(body, path string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := httptest.NewRecorder()
		if err := a.searches(w, httptest.NewRequest(method, "/api/v1/searches"+path, strings.NewReader(body))); err != nil || w.Code != status {
			t.Fatal(err, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(call("", "", 200), `"automatic":false`) {
		t.Fatal("automation should start disabled")
	}
	call(`{"action":"automatic"}`, "", 400)
	call(`{"action":"automatic","enabled":true}`, "", 200)
	if !strings.Contains(call("", "", 200), `"automatic":true`) {
		t.Fatal("setting did not persist")
	}
	call(`{"action":"automatic","enabled":false}`, "", 200)
	call(`{"action":"choose"}`, "", 400)
	call("", "?id="+uuid.NewString(), 404)
	var id uuid.UUID
	err = d.Bun.NewRaw(`WITH root AS (INSERT INTO root_folders(id,library,path) VALUES(gen_random_uuid(),'movies',?) RETURNING id,path),
 item AS (INSERT INTO metadata_items(id,kind) VALUES(gen_random_uuid(),'movie') RETURNING id)
 INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new)
 SELECT gen_random_uuid(),item.id,'movie','movies','tmdb','12','Example','example',root.path||'/Example',root.id,true,false FROM item,root RETURNING id`, t.TempDir()).Scan(ctx, &id)
	if err != nil {
		t.Fatal(err)
	}
	var queued struct{ ID uuid.UUID }
	if err := json.Unmarshal([]byte(call(`{"action":"choose","title":"`+id.String()+`"}`, "", 202)), &queued); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call("", "?id="+queued.ID.String(), 200), `"Trigger":"choose"`) {
		t.Fatal("wrong search mode")
	}
	if !strings.Contains(call("", "", 200), "Example") {
		t.Fatal("missing search history")
	}
}
