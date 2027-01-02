package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

type fakeProvider struct {
	library.Metadata
	items *metadata.Store
}

func (p fakeProvider) Search(_ context.Context, lib metadata.Library, query string, _ int) (metadata.SearchOutcome, error) {
	return metadata.SearchOutcome{Results: []metadata.SearchResult{{Kind: lib.Kind(), Name: query, ID: metadata.ID{Provider: metadata.TMDB, Value: "123"}}}}, nil
}

func (p fakeProvider) Get(ctx context.Context, kind metadata.Kind, id metadata.ID) (metadata.Item, metadata.Title, error) {
	item, err := p.items.Resolve(ctx, kind, []metadata.ID{id}, "test")
	return item, metadata.Title{Name: "Undated Film", Kind: kind, Source: id.Provider, SourceID: id.Value, IDs: []metadata.ID{id}}, err
}

func TestManageLibrary(t *testing.T) {
	d := dbtest.Migrated(t)
	provider := fakeProvider{items: metadata.NewStore(d)}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApplication(d, lib, nil)
	app.Meta = provider
	post := func(body string, want int) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/manage", strings.NewReader(body))
		if err := app.manage(rec, req); err != nil {
			t.Fatal(err)
		}
		if rec.Code != want {
			t.Fatalf("%d: %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	var root library.RootFolder
	if err := json.Unmarshal([]byte(post(fmt.Sprintf(`{"action":"root","library":"movies","path":%q}`, t.TempDir()), 200)), &root); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(post(`{"action":"search","library":"movies","query":"Undated Film"}`, 200), "Undated Film") {
		t.Fatal("missing result")
	}
	post(fmt.Sprintf(`{"action":"scan","library":"tv","root":%q}`, root.ID.String()), 422)
	post(fmt.Sprintf(`{"action":"add","library":"movies","root":%q,"id":{"provider":"tmdb","value":"123"}}`, root.ID.String()), 200)
	rec := httptest.NewRecorder()
	if err := app.list(rec, httptest.NewRequest("GET", "/api/v1/titles?search=undated", nil)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rec.Body.String(), `"Year":0`) {
		t.Fatal(rec.Body)
	}
	// The list's filters are also those of its letters.
	for _, files := range []string{"", "empty", "present", "missing", "source"} {
		for path, h := range map[string]func(http.ResponseWriter, *http.Request) error{"titles": app.list, "letters": app.letters} {
			rec := httptest.NewRecorder()
			if err := h(rec, httptest.NewRequest("GET", "/api/v1/"+path+"?files="+files, nil)); err != nil || rec.Code != 200 {
				t.Errorf("%s with files=%s: %d, %v", path, files, rec.Code, err)
			}
		}
	}
}
