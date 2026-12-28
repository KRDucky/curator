package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/indexer"
)

func (a *Application) pairProwlarr(w http.ResponseWriter, r *http.Request) error {
	store := a.Indexers.Store()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" {
		base, err := store.ProwlarrBase(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"base": base})
		return nil
	}
	var in struct {
		Base                    string
		Revoke                  bool
		Token, APIKey, Callback string
	}
	if !input(w, r, &in) {
		return nil
	}
	if in.Callback != "" || in.Token != "" || in.APIKey != "" {
		err := store.RegisterProwlarr(r.Context(), in.Token, in.APIKey, in.Callback)
		var bad *indexer.InputError
		switch {
		case errors.Is(err, indexer.ErrPairing):
			problem(w, 422, "Create a new sync key first.")
		case errors.As(err, &bad):
			problem(w, 422, bad.Reason)
		case err != nil:
			return err
		default:
			writeJSON(w, 200, struct{}{})
		}
		return nil
	}
	if in.Revoke != (in.Base == "") {
		problem(w, 400, "Enter the Prowlarr server URL or choose Revoke.")
		return nil
	}
	token, err := store.PairProwlarr(r.Context(), in.Base)
	var bad *indexer.InputError
	if errors.As(err, &bad) {
		problem(w, 422, bad.Reason)
		return nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]string{"key": token})
	return nil
}

// Only the indexer sync subset of v3 is available to this key. A browser
// session never authorizes requests to these routes.
func (a *Application) prowlarr(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	key := r.Header.Get("X-Api-Key")
	store := a.Indexers.Store()
	ctx := r.Context()
	fail := func(err error) {
		var bad *indexer.InputError
		switch {
		case errors.Is(err, indexer.ErrPairing):
			problem(w, 401, "Check the Curator sync key.")
		case errors.Is(err, indexer.ErrNotFound):
			problem(w, 404, "Indexer not found.")
		case errors.As(err, &bad):
			writeJSON(w, 400, []map[string]string{{"propertyName": "baseUrl", "errorMessage": bad.Reason}})
		default:
			problem(w, 500, "Could not process the sync request.")
		}
	}
	if _, err := store.AuthorizeProwlarr(ctx, key); err != nil {
		fail(err)
		return
	}
	app, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/api/v3/")
	path = strings.TrimSuffix(path, "/")
	// Compatibility protocol level expected by the Prowlarr application test.
	const version = "4.0.4.0"
	w.Header().Set("X-Application-Version", version)
	if r.Method == "GET" {
		switch path {
		case "system/status":
			writeJSON(w, 200, map[string]string{"appName": "Curator", "version": version})
			return
		case "indexer/schema":
			writeJSON(w, 200, indexer.PushSchema(app))
			return
		}
	}
	id := 0
	test := path == "indexer/test"
	if path != "indexer" && !test {
		suffix, ok := strings.CutPrefix(path, "indexer/")
		n, err := strconv.ParseInt(suffix, 10, 32)
		if !ok || err != nil || n <= 0 {
			fail(indexer.ErrNotFound)
			return
		}
		id = int(n)
	}
	switch {
	case r.Method == "GET" && !test:
		rows, err := store.Pushed(ctx, app, id)
		if err != nil {
			fail(err)
			return
		}
		if id == 0 {
			writeJSON(w, 200, rows)
		} else if len(rows) > 0 {
			writeJSON(w, 200, rows[0])
		} else {
			fail(indexer.ErrNotFound)
		}
	case r.Method == "DELETE" && id != 0:
		if _, err := store.Push(ctx, key, app, id, nil, false); err != nil {
			fail(err)
			return
		}
		writeJSON(w, 200, struct{}{})
	case r.Method == "POST" && id == 0 || r.Method == "PUT" && id != 0:
		var data indexer.PushResource
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&data); err != nil {
			problem(w, 400, "Invalid indexer settings.")
			return
		}
		row, err := store.Push(ctx, key, app, id, &data, test)
		if err != nil {
			fail(err)
			return
		}
		switch {
		case test:
			writeJSON(w, 200, []string{})
		case id == 0:
			writeJSON(w, 201, row)
		default:
			writeJSON(w, 200, row)
		}
	default:
		problem(w, 405, "Unsupported sync action.")
	}
}
