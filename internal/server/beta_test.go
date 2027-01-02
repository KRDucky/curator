package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KRDucky/curator/internal/db/dbtest"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/preferences"
	"github.com/KRDucky/curator/internal/serviceapi"
	"github.com/uptrace/bun"
)

func TestServiceAccessScopeRotateRevoke(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	a := NewApplication(d, nil, nil)
	s := serviceapi.Store{DB: d}
	token, err := s.Change(ctx, serviceapi.Change{Name: "Bazarr", Scope: "sonarr", Action: "create"})
	if err != nil {
		t.Fatal(err)
	}
	request := func(key, method, path string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("X-Api-Key", key)
		a.compatible(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), key) {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"system/status", "series", "episode?seriesId=1", "episodefile?seriesId=1", "rootfolder", "qualityprofile"} {
		request(token, "GET", "/sonarr/api/v3/"+path, 200)
	}
	request(token, "GET", "/radarr/api/v3/movie", 403)
	request(token, "POST", "/sonarr/api/v3/series", 405)
	request(token, "GET", "/sonarr/api/v3/indexer", 404)
	keys, events, err := s.List(ctx)
	if err != nil || len(keys) != 1 || len(events) != 10 {
		t.Fatal(keys, events, err)
	}
	request(token, "GET", "/sonarr/api/v3/tag/5", 404)
	request(token, "GET", "/sonarr/api/v3/series/lookup?term=tvdb:12", 403)
	next, err := s.Change(ctx, serviceapi.Change{Action: "rotate", ID: keys[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	request(token, "GET", "/sonarr/api/v3/series", 401)
	request(next, "GET", "/sonarr/api/v3/series", 200)
	if _, err = s.Change(ctx, serviceapi.Change{Action: "revoke", ID: keys[0].ID}); err != nil {
		t.Fatal(err)
	}
	request(next, "GET", "/sonarr/api/v3/series", 401)
	var failures int
	if err := d.SQL.QueryRowContext(ctx, "SELECT sum(attempts) FROM service_log WHERE status=401").Scan(&failures); err != nil || failures != 2 {
		t.Fatal(failures, err)
	}
	w := httptest.NewRecorder()
	if err = a.access(w, httptest.NewRequest("GET", "/", nil)); err != nil || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), next) || strings.Contains(w.Body.String(), "digest") {
		t.Fatal("access list includes private fields", err)
	}
}
func TestDisplaySettingsRoundTrip(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	for _, item := range []struct {
		body string
		want int
	}{
		{`{"display":{"zone":"America/New_York","date":"iso","library":"tv","clock24":true}}`, 200},
		{`{"display":{"zone":"../../etc/passwd"}}`, 400},
		{`{"display":{"library":"outside"}}`, 400},
		{`{"guide":"dictionarry"}`, 200},
		{`{"display":{"date":"month"}}`, 200},
	} {
		w := httptest.NewRecorder()
		if err := a.preferences(w, httptest.NewRequest("POST", "/", strings.NewReader(item.body))); err != nil || w.Code != item.want {
			t.Fatal(w.Body, err)
		}
	}
	p, err := preferences.Read(t.Context(), d)
	if err != nil || p.Zone != "America/New_York" || !p.Clock24 || p.Library != "tv" || p.Date != "month" {
		t.Fatal(p, err)
	}
}
func TestPickerAndSettingsRequireLogin(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	h := Handler(Deps{App: a})
	for _, path := range []string{"browse", "access", "preferences"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "http://localhost/api/v1/"+path, strings.NewReader("{}"))
		r.Header.Set("Origin", "http://localhost")
		h.ServeHTTP(w, r)
		if w.Code != 401 || !json.Valid(w.Body.Bytes()) {
			t.Fatal(path, w.Code, w.Body)
		}
	}
}

type requestingProvider struct{ fakeProvider }

func (p requestingProvider) PreviewLinked(_ context.Context, k metadata.Kind, id metadata.ID) (metadata.Title, error) {
	return metadata.Title{Kind: k, Source: id.Provider, SourceID: id.Value, Name: "Undated Film"}, nil
}
func (p requestingProvider) Episodes(context.Context, metadata.ID, string) ([]metadata.Season, string, error) {
	return []metadata.Season{{Number: 1, Episodes: []metadata.Episode{{Season: 1, Number: 1, Name: "Pilot", SourceID: "44"}}}}, "", nil
}
func TestRequestManagerOnlyAddsByVerifiedID(t *testing.T) {
	ctx := t.Context()
	d := dbtest.Migrated(t)
	provider := requestingProvider{fakeProvider{items: metadata.NewStore(d)}}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, lib, nil)
	a.Meta = provider
	store := serviceapi.Store{DB: d}
	token, err := store.Change(ctx, serviceapi.Change{Name: "Request manager", Scope: "both", Action: "create", Requests: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		app, kind, provider string
		lib                 metadata.Library
	}{{"sonarr", "series", "tvdb", "tv"}, {"radarr", "movie", "tmdb", "movies"}} {
		root, err := lib.Store().AddRootFolder(ctx, tc.lib, t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		path := "/" + tc.app + "/api/v3/" + tc.kind
		send := func(method, route, body string, status int) string {
			t.Helper()
			w := httptest.NewRecorder()
			r := httptest.NewRequest(method, route, strings.NewReader(body))
			r.Header.Set("X-Api-Key", token)
			a.compatible(w, r)
			if w.Code != status {
				t.Fatalf("%s %s: %d %s", method, route, w.Code, w.Body)
			}
			return w.Body.String()
		}
		lookup := path + "/lookup?term=" + tc.provider + ":12"
		send("GET", lookup, "", 200)
		payload := fmt.Sprintf(`{"%sId":12,"rootFolderPath":%q,"path":"/not/a/root","title":"Do not use","monitored":true,"seasons":[{"seasonNumber":1,"monitored":true}]}`, tc.provider, root.Path)
		send("POST", path, strings.Replace(payload, root.Path, "/unknown", 1), 422)
		send("POST", path, strings.Replace(payload, `"monitored":true`, `"addOptions":{"searchForMovie":true}`, 1), 422)
		got := send("POST", path, payload, 201)
		if !strings.Contains(got, root.Path) || !strings.Contains(got, "Undated Film") || strings.Contains(got, "Do not use") {
			t.Fatal(got)
		}
		send("POST", path, payload, 409)
		var titleID string
		if err := d.SQL.QueryRowContext(ctx, "SELECT id FROM titles WHERE library=$1", tc.lib).Scan(&titleID); err != nil {
			t.Fatal(err)
		}
		for body, status := range map[string]int{`{"action":"change"}`: 400, `{"action":"change","token":"stale","to":{"provider":"tmdb","value":"88888"}}`: 422} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/source", strings.NewReader(body))
			r.SetPathValue("id", titleID)
			if err := a.sourceChoice(w, r); err != nil || w.Code != status {
				t.Fatal(err, w.Code, w.Body.String())
			}
		}
		filter := path + "?" + tc.provider + "Id="
		send("GET", filter+"bad", "", 400)
		if strings.TrimSpace(send("GET", filter+"13", "", 200)) != "[]" || !strings.Contains(send("GET", filter+"12", "", 200), root.Path) {
			t.Fatal("provider filter failed")
		}
		if !strings.Contains(send("GET", lookup, "", 200), root.Path) {
			t.Fatal("existing lookup failed")
		}
	}
}

func TestQueryKeyRestrictedAndRemovedBeforeAudit(t *testing.T) {
	d := dbtest.Migrated(t)
	a := NewApplication(d, nil, nil)
	s := serviceapi.Store{DB: d}
	for _, allow := range []bool{false, true} {
		token, err := s.Change(t.Context(), serviceapi.Change{Action: "create", Name: "Requester", Scope: "sonarr", Requests: allow})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/sonarr/api/v3/series?apikey="+token+"&tvdbId=1", nil)
		a.compatible(w, r)
		if (allow && w.Code != 200) || (!allow && w.Code != 403) || strings.Contains(r.RequestURI+r.URL.String()+w.Body.String(), token) {
			t.Fatalf("unexpected query key handling, status %d", w.Code)
		}
		keys, events, err := s.List(t.Context())
		if err != nil || strings.Contains(fmt.Sprint(keys, events), token) {
			t.Fatal("unsafe key list or audit")
		}
	}
}

type unavailableEpisodes struct{ requestingProvider }

func (unavailableEpisodes) Episodes(context.Context, metadata.ID, string) ([]metadata.Season, string, error) {
	return nil, "", errors.New("offline")
}

func TestRequestAtomicAndTracksSelectedSeasonOnRefresh(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	p := requestingProvider{fakeProvider{items: metadata.NewStore(d)}}
	makeService := func(m library.Metadata) *library.Service {
		lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: m, Items: p.items})
		if err != nil {
			t.Fatal(err)
		}
		return lib
	}
	lib := makeService(p)
	root, err := lib.Store().AddRootFolder(ctx, "tv", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	id := metadata.ID{Provider: metadata.TVDB, Value: "999"}
	selected := map[int]bool{1: true, 2: false}
	stop := errors.New("profile changed")
	fail := func(context.Context, bun.Tx, library.Title) error { return stop }
	if _, err := makeService(unavailableEpisodes{p}).AddRequested(ctx, root, id, true, selected, fail); !errors.Is(err, library.ErrRequestEpisodes) {
		t.Fatal(err)
	}
	if _, err := lib.AddRequested(ctx, root, id, true, selected, fail); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	success := func(context.Context, bun.Tx, library.Title) error { return nil }
	show, err := lib.AddRequested(ctx, root, id, true, selected, success)
	if err != nil || !show.TrackNew {
		t.Fatal(show, err)
	}
	episodes, _, _ := p.Episodes(ctx, id, "")
	episodes[0].Episodes = append(episodes[0].Episodes, metadata.Episode{Season: 1, Number: 2, SourceID: "45"})
	episodes = append(episodes, metadata.Season{Number: 2, Episodes: []metadata.Episode{{Season: 2, Number: 1, SourceID: "46"}}})
	if _, err = lib.Store().SyncEpisodes(ctx, show, episodes, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := lib.Store().Episodes(ctx, show.ID)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	for _, ep := range got {
		if ep.Tracked != (ep.Season == 1) {
			t.Fatal(ep)
		}
	}
}

func TestLibraryPreferencesSeparateNFOAndPriority(t *testing.T) {
	d := dbtest.Migrated(t)
	provider := requestingProvider{fakeProvider{items: metadata.NewStore(d)}}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, lib, nil)
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"priority":["tmdb","tvdb"]}`, 200},
		{`{"priority":[],"nfo":{"read":true,"detail":0}}`, 200},
		{`{"priority":["tmdb"],"nfo":{"read":true,"detail":0}}`, 422},
		{`{"episodes":["tvdb","tmdb"]}`, 200},
		{`{"episodes":["anilist"]}`, 422},
		{`{"episodes":["tvdb","tvdb"]}`, 422},
		{`{"episodes":["tvdb"],"priority":["tmdb"]}`, 422},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/library-preferences?library=tv", strings.NewReader(tc.body))
		if err := a.libraryPreferences(w, r); err != nil || w.Code != tc.status {
			t.Fatal(tc.body, err, w.Code, w.Body.String())
		}
	}
}

func TestEpisodeSourceEndpoint(t *testing.T) {
	d := dbtest.Migrated(t)
	provider := requestingProvider{fakeProvider{items: metadata.NewStore(d)}}
	lib, err := library.NewService(library.ServiceConfig{Store: library.NewStore(d), Metadata: provider, Items: provider.items})
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplication(d, lib, nil)
	call := func(h func(http.ResponseWriter, *http.Request) error, method, library, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		if err := h(w, httptest.NewRequest(method, "/x?library="+library, strings.NewReader(body))); err != nil {
			t.Fatal(err)
		}
		return w
	}
	if w := call(a.episodeSource, "GET", "movies", ""); w.Code != 400 {
		t.Error("films have no episodes", w.Code)
	}
	if w := call(a.episodeSource, "POST", "tv", `{"action":"preview"}`); w.Code != 422 {
		t.Error("nothing is chosen yet", w.Code, w.Body)
	}
	if w := call(a.libraryPreferences, "POST", "movies", `{"episodes":["tvdb"]}`); w.Code != 422 {
		t.Error("films have no episodes", w.Code)
	}
	if w := call(a.libraryPreferences, "POST", "tv", `{"episodes":["tvdb"]}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"episodes":["tvdb"]`) {
		t.Error(w.Code, w.Body)
	}
	if w := call(a.episodeSource, "POST", "tv", `{"action":"preview"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"titles":[]`) {
		t.Error(w.Code, w.Body)
	}
	if w := call(a.episodeSource, "POST", "tv", `{"action":"apply"}`); w.Code != 422 {
		t.Error("there is nothing to apply", w.Code)
	}
}

func TestSourceOrderingIsProviderScoped(t *testing.T) {
	tmdbSeries := library.Title{SourceProvider: metadata.TMDB, SourceID: "12", Ordering: "group"}
	if got := sourceOrdering(tmdbSeries, tmdbSeries.Source()); got != "group" {
		t.Fatal(got)
	}
	if got := sourceOrdering(tmdbSeries, metadata.ID{Provider: metadata.TMDB, Value: "13"}); got != "" {
		t.Fatal(got)
	}
	// The order belongs to the provider that numbers the episodes.
	split := library.Title{SourceProvider: metadata.AniList, SourceID: "5", EpisodeProvider: metadata.TVDB, EpisodeID: "12", Ordering: "dvd"}
	if got := sourceOrdering(split, split.EpisodeSource()); got != "dvd" {
		t.Fatal(got)
	}
	title := library.Title{SourceProvider: metadata.TVDB, SourceID: "12", Ordering: "dvd"}
	if got := sourceOrdering(title, metadata.ID{Provider: metadata.TVDB, Value: "99"}); got != "dvd" {
		t.Fatal(got)
	}
	if got := sourceOrdering(title, metadata.ID{Provider: metadata.TMDB, Value: "99"}); got != "" {
		t.Fatal(got)
	}
}

// TestAnonymousAuditCountsEveryAttempt verifies that a burst of invalid keys
// does not discard attempts or mix them with authenticated denials.
func TestAnonymousAuditCountsEveryAttempt(t *testing.T) {
	d := dbtest.Migrated(t)
	ctx := t.Context()
	store := serviceapi.Store{DB: d}
	token, err := store.Change(ctx, serviceapi.Change{Action: "create", Scope: "sonarr", Name: "Read TV"})
	if err != nil {
		t.Fatal(err)
	}
	id, _, status := store.Authorize(ctx, token, "radarr")
	if status != 403 {
		t.Fatal(status)
	}
	if err = store.Audit(ctx, id, "radarr movie", status); err != nil {
		t.Fatal(err)
	}
	unknown, _, status := store.Authorize(ctx, "cur_invalid", "radarr")
	if status != 401 {
		t.Fatal(status)
	}
	const count = 12
	done := make(chan error, count)
	for range count {
		go func() { done <- store.Audit(ctx, unknown, "radarr movie", 401) }()
	}
	for range count {
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
	_, events, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var anonymous, denied int64
	for _, event := range events {
		if event.Event != "radarr movie" {
			continue
		}
		if event.Name == "Unknown key" && event.Status == 401 {
			anonymous += event.Attempts
		}
		if event.Name == "Read TV" && event.Status == 403 {
			denied += event.Attempts
		}
	}
	if anonymous != count || denied != 1 {
		t.Fatalf("got %d anonymous attempts and %d authenticated denials", anonymous, denied)
	}
}

func TestSourceRecoverySeparatesCauseFromGuidance(t *testing.T) {
	w := httptest.NewRecorder()
	failure := &library.SourceRecovery{Cause: errors.New("internal storage failure"), Guidance: "Inspect /movies/old and /movies/new."}
	if !reportSourceRecovery(w, library.Title{}, failure) || w.Code != 409 || !strings.Contains(w.Body.String(), failure.Guidance) || strings.Contains(w.Body.String(), failure.Cause.Error()) {
		t.Fatal(w.Code, w.Body.String())
	}
}
