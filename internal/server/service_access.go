package server

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/KRDucky/curator/internal/serviceapi"
)

func (a *Application) access(w http.ResponseWriter, r *http.Request) error {
	store := serviceapi.Store{DB: a.db}
	if r.Method == "POST" {
		var in serviceapi.Change
		if !input(w, r, &in) {
			return nil
		}
		key, err := store.Change(r.Context(), in)
		if errors.Is(err, serviceapi.ErrInput) {
			problem(w, 422, err.Error())
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]string{"key": key})
		return nil
	}
	keys, events, err := store.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"keys": keys, "events": events})
	return nil
}

func (a *Application) compatible(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	key := r.Header.Get("X-Api-Key")
	// Seerr uses the apikey query parameter on every Servarr request.
	// Restrict this transport to keys explicitly issued to request managers.
	query := r.URL.Query()
	values, hasQuery := query["apikey"]
	if len(r.Header.Values("X-Api-Key")) > 1 || hasQuery && (key != "" || len(values) != 1) {
		problem(w, 400, "Use one service key.")
		return
	}
	if hasQuery && strings.HasPrefix(values[0], "cur_") {
		key = values[0]
		query.Del("apikey")
		r.URL.RawQuery = query.Encode()
		r.RequestURI = r.URL.RequestURI()
	}
	if !strings.HasPrefix(key, "cur_") {
		if a.Indexers == nil {
			problem(w, 401, "Missing or invalid service key.")
			return
		}
		a.prowlarr(w, r)
		return
	}
	app, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/api/v3/")
	store := serviceapi.Store{DB: a.db}
	ctx := r.Context()
	uid, requests, status := store.Authorize(ctx, key, app)
	if status == 200 && hasQuery && !requests {
		status = 403
	}
	var data any
	label := "unknown"
	path = strings.ToLower(strings.TrimSuffix(path, "/"))
	resource, suffix, single := strings.Cut(path, "/")
	switch resource {
	case "tag", "series", "movie", "rootfolder", "qualityprofile", "episode", "episodefile", "moviefile":
		label = resource
	}
	if path == "system/status" {
		label = path
	}
	object := resource == "series" || resource == "movie" || resource == "episode" || resource == "episodefile" || resource == "moviefile"
	titlePath := app == "sonarr" && resource == "series" || app == "radarr" && resource == "movie"
	lookup := titlePath && single && suffix == "lookup" && r.Method == "GET"
	add := titlePath && !single && r.Method == "POST"
	if status == 200 && lookup && !requests {
		status = 403
	}
	if status == 200 && (lookup || add) && requests {
		if lookup {
			label += " lookup"
			data, status = store.Lookup(ctx, app, r.URL.Query().Get("term"), a.Meta)
		} else {
			label += " request"
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024*1024))
			if err != nil {
				status = 400
			} else if a.lib == nil {
				status = 503
			} else {
				data, status = store.Add(ctx, app, body, a.lib)
			}
		}
	} else if status == 200 {
		raw := ""
		switch {
		case r.Method != "GET":
			status = 405
		case single && object:
			raw = suffix
		case resource == "episode" || resource == "episodefile":
			raw = r.URL.Query().Get("seriesId")
		case resource == "moviefile":
			raw = r.URL.Query().Get("movieId")
		}
		if single && !object && path != "system/status" {
			status = 404
		}
		var id, providerID int64
		if titlePath && !single {
			filter := "tmdbId"
			if app == "sonarr" {
				filter = "tvdbId"
			}
			if values, ok := r.URL.Query()[filter]; ok {
				n, err := strconv.ParseInt(values[0], 10, 32)
				if len(values) != 1 || err != nil || n < 1 {
					status = 400
				}
				providerID = n
			}
		}
		if status == 200 && (raw != "" || single && path != "system/status") {
			var err error
			id, err = strconv.ParseInt(raw, 10, 32)
			if err != nil || id < 1 {
				status = 400
			}
		}
		if status == 200 {
			var err error
			data, err = store.ReadFiltered(ctx, app, label, int(id), single && object, providerID)
			if errors.Is(err, serviceapi.ErrUnsupported) || errors.Is(err, serviceapi.ErrNotFound) {
				status = 404
			} else if err != nil {
				status = 500
			}
		}
	}
	if err := store.Audit(ctx, uid, app+" "+label, status); err != nil {
		slog.Error("service audit write failed", "app", app, "resource", label, "status", status, "error_type", fmt.Sprintf("%T", err))
		if status != 201 {
			status = 503
		}
	}
	if status != 200 && status != 201 {
		reason := map[int]string{400: "Check the request body, provider ID and root folder path.", 401: "Missing, revoked or invalid service key.", 403: "Service key lacks permission for this app or authentication method.", 404: "Record not found or endpoint unsupported.", 405: "This operation is unavailable with the supplied permissions.", 409: "The title or folder is already in use, or the root folder is still staged. Review the library before retrying.", 422: "Choose an existing root and compatible profile. Disable tags and immediate searches.", 500: "Could not save or load the request. Check Curator logs.", 502: "Provider metadata or episodes unavailable. Check provider access and retry.", 503: "Service temporarily unavailable. Check configuration and audit storage."}[status]
		if reason == "" {
			reason = http.StatusText(status)
		}
		if add || lookup {
			slog.Warn("service request refused", "app", app, "resource", label, "status", status)
		}
		problem(w, status, reason)
		return
	}
	writeJSON(w, status, data)
}
