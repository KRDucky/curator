package migrate

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestQueuedImport(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "migration-token" {
			t.Error("no credential")
		}
		fmt.Fprint(w, `[{"id":1,"title":"Missing","path":"/movies/Missing","tmdbId":1},{"id":2,"title":"Unknown","path":"/movies/Unknown","tmdbId":2}]`)
	}))
	defer srv.Close()
	b, err := Prepare(ctx, Source{App: "radarr", URL: srv.URL, Library: SourceLibrary, Roots: map[string]string{"/movies": t.TempDir()}}, "migration-token")
	if err != nil {
		t.Fatal(err)
	}
	q := Queue{DB: d, Keys: keys}
	id, err := q.Start(ctx, b, "migration-token")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.Start(ctx, b, "other"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	runs, err := q.Runs(ctx, 0)
	if err != nil || len(runs) != 1 || runs[0].ID != id || runs[0].Source.Roots["/movies"] != b.Source.Roots["/movies"] || runs[0].Done {
		t.Fatal(runs, err)
	}
	p, err := q.Progress(ctx, uuid.Nil, 0)
	if err != nil || p.ID != id || p.Done || p.Total != 2 {
		t.Fatal(p, err)
	}
	if _, err = d.Bun.ExecContext(ctx, `INSERT INTO library_import_rows VALUES (?,0,'{"Problem":"first checkpoint","Status":"review"}')`, id); err != nil {
		t.Fatal(err)
	}
	if err = q.Handle(ctx, &jobs.Job{ID: id, Attempt: 2, MaxAttempts: 5}); err != nil {
		t.Fatal(err)
	}
	p, err = q.Progress(ctx, id, 0)
	if err != nil || !p.Done || p.Summary == nil || p.Summary.Review != 2 || len(p.Rows) != 2 {
		t.Fatal(p, err)
	}
	if _, _, err = keys.Get(ctx, secrets.MigrationKey(id)); !errors.Is(err, secrets.ErrNotSet) {
		t.Fatal("credential retained", err)
	}
	id, err = q.Start(ctx, b, "migration-token")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Bun.ExecContext(ctx, "UPDATE jobs SET state='failed',last_error='expired' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, _, err = keys.Get(ctx, secrets.MigrationKey(id)); !errors.Is(err, secrets.ErrNotSet) {
		t.Fatal("abandoned credential retained", err)
	}
}
