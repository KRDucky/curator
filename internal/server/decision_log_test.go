package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func testMovie(t *testing.T, d *db.DB, sourceID string) uuid.UUID {
	t.Helper()
	ctx := t.Context()
	var id uuid.UUID
	err := d.Bun.NewRaw(`WITH root AS (INSERT INTO root_folders(id,library,path) VALUES(gen_random_uuid(),'movies',?) RETURNING id,path),
 item AS (INSERT INTO metadata_items(id,kind) VALUES(gen_random_uuid(),'movie') RETURNING id)
 INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new)
 SELECT gen_random_uuid(),item.id,'movie','movies','tmdb',?,'Example','example',root.path||'/Example',root.id,true,false FROM item,root RETURNING id`, t.TempDir(), sourceID).Scan(ctx, &id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDecisionPages(t *testing.T) {
	d := dbtest.Migrated(t)
	provider := fakeProvider{items: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApplication(d, lib, nil)
	first, second := testMovie(t, d, "1"), testMovie(t, d, "2")
	_, err = d.Bun.ExecContext(t.Context(), `INSERT INTO decisions (id,title_id,title_name,release_name,verdict,reason,score,decided_at,trace)
 SELECT gen_random_uuid(),?,'Example','Release '||i,'rejected','Too small',-10,now(),jsonb_build_object('verdict','rejected','title_id',?::uuid) FROM generate_series(1,51) i`, first, first)
	if err != nil {
		t.Fatal(err)
	}
	type page struct {
		Rows []struct{ ID string }
		More bool
	}
	get := func(id uuid.UUID, q string, status int) page {
		t.Helper()
		r := httptest.NewRequest("GET", "/decisions?"+q, nil)
		r.SetPathValue("id", id.String())
		w := httptest.NewRecorder()
		if err := app.decisionLog(w, r); err != nil {
			t.Fatal(err)
		}
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := get(first, "", 200)
	if len(p.Rows) != 50 || !p.More {
		t.Fatal("missing page boundary")
	}
	cursor := p.Rows[49].ID
	next := get(first, "before="+cursor, 200)
	if len(next.Rows) != 1 || next.More || next.Rows[0].ID >= cursor {
		t.Fatal("missing or repeated last decision")
	}
	get(first, "decision="+cursor, 200)
	get(second, "decision="+cursor, 404)
	get(first, "before=bad", 400)
}
