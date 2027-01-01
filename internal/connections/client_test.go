package connections

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

func TestTargetedRefreshOnly(t *testing.T) {
	for _, kind := range []string{"jellyfin", "emby", "plex", "kodi", "webhook", "ntfy"} {
		t.Run(kind, func(t *testing.T) {
			const token = "private-password"
			requests := make(chan string, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(r.RequestURI, token) || strings.Contains(string(raw), token) {
					t.Error("credential in URL or body")
				}
				requests <- r.URL.Path
				switch kind {
				case "plex":
					if r.Header.Get("X-Plex-Token") != token || r.URL.Path != "/library/sections/3/refresh" || r.URL.Query().Get("path") != "/video/A Film" {
						t.Error("expected section and exact mapped folder")
					}
				case "kodi":
					if !strings.Contains(string(raw), `"directory":"/video/A Film/"`) {
						t.Error("missing directory")
					}
					io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":"OK"}`)
				case "webhook", "ntfy":
					if !strings.Contains(string(raw), "A Film") || r.Header.Get("Authorization") != "Bearer "+token {
						t.Error("bad message")
					}
				default:
					if r.Header.Get("X-Emby-Token") != token || r.URL.Path != "/Library/Media/Updated" || !strings.Contains(string(raw), `"Path":"/video/A Film"`) {
						t.Error("bad update")
					}
				}
			}))
			defer server.Close()
			d := Destination{Name: "Media", Kind: kind, Library: "movies", URL: server.URL, Credential: token, Username: "test", Local: "/media", Remote: "/video", Section: "3"}
			if kind == "ntfy" {
				d.URL += "/topic"
			}
			if err := d.send(t.Context(), Event{Change: "Imported", Name: "A Film", Path: "/media/A Film"}, false); err != nil {
				t.Fatal(err)
			}
			if d.media() {
				for _, p := range []string{"/media", "/media2/movie", "/media/../outside"} {
					if err := d.send(t.Context(), Event{Path: p}, false); err == nil {
						t.Fatal(p)
					}
				}
			}
			if len(requests) != 1 {
				t.Fatal("unexpected scan")
			}
		})
	}
}
func TestConnectionEncryptionAndDisabledJob(t *testing.T) {
	d := dbtest.Migrated(t)
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{DB: d, Keys: keys}
	ctx := t.Context()
	id, err := s.Add(ctx, Destination{Kind: "webhook", Name: "One", Library: "movies", URL: "https://example.invalid/secret-url", Credential: "secret-token", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "secret-") {
		t.Fatal("secret in response")
	}
	if err = s.Changed(ctx, library.Title{ID: uuid.New(), Path: "/movies/X", Library: "movies"}, "Imported"); err != nil {
		t.Fatal(err)
	}
	var payload, sealed []byte
	if err = d.SQL.QueryRowContext(ctx, "SELECT payload,sealed FROM jobs,media_connections WHERE jobs.kind=$1", jobKind).Scan(&payload, &sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload)+string(sealed), "secret-") {
		t.Fatal("plaintext secret persisted")
	}
	var e Event
	if err = json.Unmarshal(payload, &e); err != nil || e.Connection != id {
		t.Fatal(err)
	}
	if err = s.Update(ctx, id, false, false); err != nil {
		t.Fatal(err)
	}
	if err = s.Deliver(ctx, e, false); err != nil {
		t.Fatal(err)
	}
}
func TestRejectRedirectAndHideCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.invalid/secret", http.StatusFound)
	}))
	defer server.Close()
	d := Destination{Kind: "webhook", Name: "x", Library: "anime", URL: server.URL + "/secret"}
	if err := d.send(t.Context(), Event{}, true); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
}
func TestDisposableJellyfin(t *testing.T) {
	endpoint := os.Getenv("CURATOR_TEST_JELLYFIN")
	if endpoint == "" {
		t.Skip("requires disposable Jellyfin")
	}
	d := Destination{Kind: "jellyfin", Name: "Test", Library: "movies", URL: endpoint, Credential: os.Getenv("CURATOR_TEST_JELLYFIN_KEY"), Local: "/media", Remote: "/movies"}
	if os.Getenv("CURATOR_TEST_JELLYFIN_COLLECTION") == "1" {
		plan, err := d.membership(t.Context(), "122", "999", "/movies/Example2", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = d.membership(t.Context(), "122", "999", "/movies/Example2", &plan); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []bool{true, false} {
		if err := d.send(context.Background(), Event{Path: "/media/Example"}, test); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCollectionRequiresVerifiedIDsPathAndApproval(t *testing.T) {
	movie, box := uuid.NewString(), uuid.NewString()
	writes := make(chan string, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "private" {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		if r.Method != "GET" {
			writes <- r.Method + " " + r.RequestURI
			w.WriteHeader(204)
			return
		}
		kind := r.URL.Query().Get("IncludeItemTypes")
		id, provider := movie, "12"
		if kind == "BoxSet" {
			id, provider = box, "34"
		}
		json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 1, "Items": []any{map[string]any{"Id": id, "Type": kind, "Path": "/movies/Title/file.mkv", "ProviderIds": map[string]string{"Tmdb": provider}}}})
	}))
	defer srv.Close()
	d := Destination{URL: srv.URL, Credential: "private"}
	p, err := d.membership(t.Context(), "12", "34", "/movies/Title", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][3]string{{"12", "34", "/wrong"}, {"12", "99", "/movies/Title"}, {"45", "34", "/movies/Title"}} {
		if _, err := d.membership(t.Context(), args[0], args[1], args[2], &p); err == nil {
			t.Fatal("accepted mismatch")
		}
	}
	stale := p
	stale.Collection = uuid.NewString()
	if _, err := d.membership(t.Context(), "12", "34", "/movies/Title", &stale); err == nil || len(writes) != 0 {
		t.Fatal("stale approval")
	}
	if _, err := d.membership(t.Context(), "12", "34", "/movies/Title", &p); err != nil || len(writes) != 1 || <-writes != "POST /Collections/"+box+"/Items?ids="+movie {
		t.Fatal("unexpected collection change", err)
	}
}

func TestImportWebhookUsesExactRecordedDownload(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	s := Store{DB: d}
	for _, stmt := range []string{
		"INSERT INTO root_folders(id,library,path) VALUES(gen_random_uuid(),'tv','/tv')",
		"INSERT INTO metadata_items(id,kind) VALUES(gen_random_uuid(),'series')",
		"INSERT INTO metadata_ids(provider,kind,provider_id,item_id,source) SELECT 'tvdb','series','123',id,'manual' FROM metadata_items",
		"INSERT INTO titles(id,item_id,kind,library,source_provider,source_id,name,sort_name,path,root_folder_id,tracked,track_new) SELECT gen_random_uuid(),m.id,'series','tv','tvdb','123','Run','run','/tv/Run',r.id,true,false FROM metadata_items m,root_folders r",
		"INSERT INTO episodes(id,title_id,season,number,source_id,name,tracked) SELECT gen_random_uuid(),id,2,3,'42','Arrival',true FROM titles",
		"INSERT INTO downloads(id,title_id,title_name,library,release_name,protocol,indexer,state,item_id) SELECT gen_random_uuid(),id,name,library,'Original','usenet','local','imported','job1' FROM titles",
		"INSERT INTO media_files(id,title_id,path,size,modified_at,import_method) SELECT gen_random_uuid(),id,'/tv/Run/file.mkv',12,now(),'copy' FROM titles",
		"INSERT INTO import_files(id,download_id,source,size,modified_at,root,target,kind,method,episodes,replaces,state) SELECT gen_random_uuid(),d.id,'/downloads/private.mkv',12,now(),'/tv','Run/file.mkv','video','copy',jsonb_build_array(e.id),jsonb_build_array(gen_random_uuid()),'recorded' FROM downloads d,episodes e",
	} {
		if _, err := d.SQL.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	var title library.Title
	var download uuid.UUID
	if err := d.SQL.QueryRowContext(ctx, "SELECT title_id,id FROM downloads").Scan(&title.ID, &download); err != nil {
		t.Fatal(err)
	}
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Keys = keys
	if _, err = s.Add(ctx, Destination{Name: "Test", Kind: "webhook", URL: "https://example.invalid/post", Library: "tv", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.SQL.ExecContext(ctx, "UPDATE downloads SET state='importing' WHERE id=$1", download); err != nil {
		t.Fatal(err)
	}
	bad, err := s.Add(ctx, Destination{Name: "Broken", Kind: "webhook", URL: "https://example.invalid/never", Library: "tv", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.SQL.ExecContext(ctx, "UPDATE media_connections SET sealed=$1 WHERE id=$2", []byte("invalid"), bad); err != nil {
		t.Fatal(err)
	}
	store := search.NewStore(d, nil)
	job, err := store.Download(ctx, download)
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("rollback")
	err = store.RecordImport(ctx, job, func(ctx context.Context, tx bun.Tx, id, dl uuid.UUID) error {
		if e := s.AfterImport(ctx, tx, id, dl); e != nil {
			return e
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	check := func(done bool, want int) {
		current, err := store.Download(ctx, download)
		if err != nil || current.InLibrary != done {
			t.Fatal(current, err)
		}
		var n int
		if err = d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE kind=$1", jobKind).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	check(false, 0)
	for range 2 {
		if err := store.RecordImport(ctx, job, s.AfterImport); err != nil {
			t.Fatal(err)
		}
		check(true, 1)
	}
	var health string
	if err = d.SQL.QueryRowContext(ctx, "SELECT health FROM media_connections WHERE id=$1", bad).Scan(&health); err != nil || !strings.Contains(health, "credentials") {
		t.Fatal(health, err)
	}
	data, err := webhook(ctx, s.DB.SQL, title, download)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Release     struct{ ReleaseTitle string }
		EpisodeFile struct {
			ID           int
			RelativePath string
		}
		IsUpgrade  bool
		DownloadID string
		Series     struct{ TVDBID int }
		Episodes   []struct{ SeasonNumber, EpisodeNumber int }
	}
	if json.Unmarshal(data, &got) != nil || got.EpisodeFile.ID <= 0 || got.EpisodeFile.RelativePath != "file.mkv" || got.Release.ReleaseTitle != "Original" || !got.IsUpgrade || got.DownloadID != "job1" || got.Series.TVDBID != 123 || len(got.Episodes) != 1 || got.Episodes[0].EpisodeNumber != 3 || strings.Contains(string(data), "private") {
		t.Fatal(string(data))
	}
	if _, err = d.SQL.ExecContext(ctx, "DELETE FROM service_ids WHERE kind='titles' AND object_id=$1", title.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = webhook(ctx, s.DB.SQL, title, download); err != nil {
		t.Fatal("missing service ID suppressed notification", err)
	}
	if _, err = webhook(ctx, s.DB.SQL, title, uuid.New()); err == nil {
		t.Fatal("wrong download accepted")
	}
}

func TestCollectionRejectsDuplicateOnLaterPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Query().Get("IncludeItemTypes") != "Movie" {
			t.Error("advanced past duplicate")
		}
		json.NewEncoder(w).Encode(map[string]any{"TotalRecordCount": 2, "Items": []any{map[string]any{"Id": uuid.NewString(), "Path": "/mapped/file.mkv", "ProviderIds": map[string]string{"Tmdb": "12"}, "Type": "Movie"}}})
	}))
	defer srv.Close()
	d := Destination{URL: srv.URL}
	if _, err := d.membership(t.Context(), "12", "34", "/mapped", nil); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatal(err)
	}
}

func TestNotificationSkipsUnmappedAndMissingVideo(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{DB: d, Keys: keys}
	for _, kind := range []string{"webhook", "jellyfin"} {
		if _, err = s.Add(ctx, Destination{Name: kind, Kind: kind, URL: "https://example.invalid", Credential: "test", Local: "/tv", Remote: "/media", Library: "tv", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	err = d.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return s.changed(ctx, tx, library.Title{ID: uuid.New(), Library: "tv", Path: "/unmapped/Title"}, "Imported", uuid.New())
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.List(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	for _, row := range rows {
		if !strings.Contains(strings.ToLower(row.Health), "skipped") {
			t.Fatalf("missing reason for %s", row.Kind)
		}
	}
}

func TestRenameTargetsOldAndNewAndNotifiesOnce(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{DB: d, Keys: keys}
	for _, kind := range []string{"webhook", "jellyfin"} {
		if _, err = s.Add(ctx, Destination{Name: kind, Kind: kind, URL: "https://example.invalid", Credential: "test", Local: "/tv", Remote: "/media", Library: "tv", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	old := library.Title{ID: uuid.New(), Library: "tv", Path: "/tv/Old"}
	updated := old
	updated.Path = "/tv/New"
	if err = s.Renamed(ctx, old, updated); err != nil {
		t.Fatal(err)
	}
	var notifications int
	if err = d.SQL.QueryRowContext(ctx, `SELECT count(*) FROM jobs j JOIN media_connections c ON c.id::text=j.payload->>'Connection' WHERE j.kind=$1 AND c.kind='webhook' AND j.payload->>'OldPath'='/tv/Old' AND j.payload->>'Path'='/tv/New'`, jobKind).Scan(&notifications); err != nil || notifications != 1 {
		t.Fatal(notifications, err)
	}
	var removed, renamed, total int
	if err = d.SQL.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE payload->>'Change'='Removed' AND payload->>'Path'='/tv/Old'),count(*) FILTER(WHERE payload->>'Change'='Renamed' AND payload->>'Path'='/tv/New'),count(*) FROM jobs WHERE kind=$1`, jobKind).Scan(&removed, &renamed, &total); err != nil || removed != 1 || renamed != 2 || total != 3 {
		t.Fatal(removed, renamed, total, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"UpdateType":"Modified"`) || !strings.Contains(string(body), "/media/Old") {
			t.Error(string(body))
		}
	}))
	defer server.Close()
	dest := Destination{Name: "test", Kind: "jellyfin", Library: "tv", URL: server.URL, Credential: "test", Local: "/tv", Remote: "/media"}
	if err = dest.send(ctx, Event{Change: "Removed", Path: old.Path}, false); err != nil {
		t.Fatal(err)
	}
}

func TestDelayedRenameReconcilesOldPathWithoutDeletingReplacement(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{DB: d, Keys: keys}
	var sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"UpdateType":"Modified"`) || !strings.Contains(string(body), `"Path":"/media/`) {
			t.Error(string(body))
		}
		sent.Add(1)
	}))
	defer server.Close()
	root := t.TempDir()
	if err = os.Mkdir(root+"/Old", 0700); err != nil {
		t.Fatal(err)
	}
	id, err := s.Add(ctx, Destination{Name: "Test", Kind: "jellyfin", URL: server.URL, Credential: "test", Local: root, Remote: "/media", Library: "tv", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Deliver(ctx, Event{Connection: id, Change: "Removed", Path: root + "/Old"}, false); err != nil {
		t.Fatal(err)
	}

	if st, statErr := os.Stat(root + "/Old"); statErr != nil || !st.IsDir() {
		t.Fatal("replacement folder did not survive delayed refresh", statErr)
	}
	if sent.Load() != 1 {
		t.Fatal("existing old folder was not refreshed")
	}
	if err = s.Deliver(ctx, Event{Connection: id, Change: "Removed", Path: root + "/Absent"}, false); err != nil || sent.Load() != 2 {
		t.Fatal("missing targeted refresh", err)
	}
}

func TestRenamedTxRollsBackAndRefreshesUnchangedFolderOnce(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	keys, err := secrets.New(d.Bun, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Store{DB: d, Keys: keys}
	for _, kind := range []string{"webhook", "jellyfin"} {
		if _, err := s.Add(ctx, Destination{Name: kind, Kind: kind, URL: "https://example.invalid", Credential: "test", Local: "/tv", Remote: "/media", Library: "tv", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	before := library.Title{ID: uuid.New(), Library: "tv", Path: "/tv/Old"}
	after := before
	after.Path = "/tv/New"
	abort := errors.New("title completion failed")
	err = d.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := s.RenamedTx(ctx, tx, before, after); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	var total, destinations int
	if err := d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE kind=$1", jobKind).Scan(&total); err != nil || total != 0 {
		t.Fatalf("rolled back rename left %d jobs: %v", total, err)
	}
	err = d.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return s.RenamedTx(ctx, tx, before, before)
	})
	if err != nil {
		t.Fatal(err)
	}
	err = d.SQL.QueryRowContext(ctx, `SELECT count(*), count(DISTINCT payload->>'Connection')
		FILTER (WHERE payload->>'Change'='Renamed' AND payload->>'Path'='/tv/Old' AND payload->>'OldPath'='/tv/Old')
		FROM jobs WHERE kind=$1`, jobKind).Scan(&total, &destinations)
	if err != nil || total != 2 || destinations != 2 {
		t.Fatalf("file-only rename queued %d jobs for %d distinct destinations: %v", total, destinations, err)
	}
}

func TestQueuedRenameWebhookBuildsBodyAfterJSONRoundTrip(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var event struct {
			EventType, PreviousPath string
			Movie                   struct{ Path string }
		}
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil || event.EventType != "Rename" || event.PreviousPath != "/movies/Old" || event.Movie.Path != "/movies/New" {
			t.Errorf("rename webhook = %+v, decode error = %v", event, err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	d := Destination{Kind: "webhook", Name: "Movies", Library: "movies", URL: server.URL}
	var queued Event
	if err := json.Unmarshal([]byte(`{"Change":"Renamed","Path":"/movies/New","OldPath":"/movies/Old","Payload":null}`), &queued); err != nil {
		t.Fatal(err)
	}
	if err := d.send(t.Context(), queued, false); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d webhook requests, want one", calls.Load())
	}
}
