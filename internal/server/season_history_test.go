package server

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func TestSeasonHistoryScope(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	provider := fakeProvider{items: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApplication(d, lib, nil)
	app.Importer = importer.NewService(importer.Config{DB: d})
	root := t.TempDir()
	if _, err := lib.Store().AddRootFolder(ctx, metadata.LibraryTV, root, false); err != nil {
		t.Fatal(err)
	}
	add := func(number string) library.Title {
		t.Helper()
		id := metadata.ID{Provider: metadata.TVDB, Value: number}
		item, _, err := provider.Get(ctx, metadata.Series, id)
		if err != nil {
			t.Fatal(err)
		}
		title, err := lib.Store().AddTitle(ctx, library.NewTitle{Item: item, Library: metadata.LibraryTV, Source: id, Name: "Show " + number, Path: filepath.Join(root, number)})
		if err != nil {
			t.Fatal(err)
		}
		return title
	}
	one, two := add("111"), add("222")
	merge := db.NewID()
	if _, err := d.Bun.ExecContext(ctx, `INSERT INTO season_merges (id,title_id,season,root,folder,state) VALUES (?,?,1,?,'111/Season 01','done')`, merge, one.ID, root); err != nil {
		t.Fatal(err)
	}
	for _, title := range []library.Title{one, two} {
		status := httptest.NewRequest("GET", "/?merge="+merge.String(), nil)
		status.SetPathValue("id", title.ID.String())
		result := httptest.NewRecorder()
		want := 404
		if title.ID == one.ID {
			want = 200
		}
		if err := app.detail(result, status); err != nil || result.Code != want || strings.Contains(result.Body.String(), "done") != (want == 200) {
			t.Fatal(err, result.Code, result.Body)
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("id", title.ID.String())
		w := httptest.NewRecorder()
		if err := app.detail(w, req); err != nil || w.Code != 200 || strings.Contains(w.Body.String(), merge.String()) != (title.ID == one.ID) {
			t.Fatal(err, w.Code, w.Body)
		}
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"action":"undoMerge","merge":"`+merge.String()+`"}`))
	req.SetPathValue("id", two.ID.String())
	w := httptest.NewRecorder()
	if err := app.edit(w, req); err != nil || w.Code != 409 {
		t.Fatal(err, w.Code, w.Body)
	}
}
