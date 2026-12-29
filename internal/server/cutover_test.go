package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
	dc "github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

func TestCutover(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, nil, nil)
	a.Indexers = indexer.NewService(indexer.NewStore(d, keys), indexer.NewClient("test"), nil)
	a.Clients = dc.NewService(dc.NewStore(d, keys), "test", nil)
	root := t.TempDir()
	_, err = d.Bun.ExecContext(ctx, `WITH root AS (INSERT INTO root_folders(id,library,path) VALUES(gen_random_uuid(),'movies',?) RETURNING id),
 item AS (INSERT INTO metadata_items(id,kind) VALUES(gen_random_uuid(),'movie') RETURNING id)
 INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new)
 SELECT gen_random_uuid(),item.id,'movie','movies','tmdb','12','Example','example',?,root.id,true,false FROM item,root`, root, root+"/Example")
	if err != nil {
		t.Fatal(err)
	}
	feed, err := a.Indexers.Store().Create(ctx, indexer.New{Name: "Feed", URL: "https://feed.invalid/api", Protocol: profile.Usenet, Settings: indexer.DefaultSettings(), Key: "secret-value"})
	if err != nil {
		t.Fatal(err)
	}
	mapped := dc.DefaultSettings(dc.SABnzbd)
	mapped.Mappings = []dc.Mapping{{Remote: "/downloads", Local: "/downloads"}}
	_, err = a.Clients.Store().Create(ctx, dc.New{Name: "Client", Kind: dc.SABnzbd, URL: "http://sab.invalid", Password: "secret-value", Settings: mapped})
	if err != nil {
		t.Fatal(err)
	}
	for _, paused := range []bool{false, true} {
		if err := a.Indexers.Store().SetPaused(ctx, feed.ID, paused); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if err := a.cutover(w, httptest.NewRequest("GET", "/api/v1/cutover", nil)); err != nil {
			t.Fatal(err)
		}
		var report struct {
			Libraries []libraryCheck
			Issues    map[string]string
		}
		if strings.Contains(w.Body.String(), "secret-value") || json.Unmarshal(w.Body.Bytes(), &report) != nil || len(report.Libraries) != 1 || report.Issues[root] == "" {
			t.Fatal("bad report")
		}
		row := report.Libraries[0]
		if row.WithoutProfile != 1 || row.Empty != 1 || row.Tracked != 1 || paused != (len(row.Interactive) == 0) || paused != (len(row.Automatic) == 0) {
			t.Fatal(row)
		}
	}
}

func TestRootIssuesIsolatesStuckShare(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	stuck := make(chan struct{})
	defer close(stuck)
	roots := []library.RootFolder{{Path: "stall"}, {Path: "healthy"}, {Path: "empty"}}
	issues := rootIssues(ctx, roots, func(path string) string {
		switch path {
		case "stall":
			<-stuck
		case "empty":
			return "Empty folder"
		}
		return ""
	})
	if len(issues) != 2 || issues["stall"] == "" || issues["empty"] != "Empty folder" {
		t.Fatal(issues)
	}
}
