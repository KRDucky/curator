package server

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/provider"
)

func (a *Application) manage(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	store := a.lib.Store()
	if r.Method == "GET" || r.Method == "HEAD" {
		roots, err := store.RootSummaries(ctx)
		if err != nil {
			return err
		}
		var recent []struct{ Kind, State, LastError string }
		err = a.db.Bun.NewRaw(`SELECT kind,state,coalesce(last_error,'') AS last_error FROM jobs WHERE kind IN ('library.scan','library.look','library.import-folder','library.check-files','library.rescan-title','library.adopt','library.retry-unmatched') ORDER BY created_at DESC LIMIT 8`).Scan(ctx, &recent)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"roots": roots, "jobs": recent})
		return nil
	}
	var in struct {
		Action, Query, Path string
		Library             metadata.Library
		Root                uuid.UUID
		ID                  metadata.ID
		Track               library.TrackMode
	}
	if !input(w, r, &in) {
		return nil
	}
	if !slices.Contains(metadata.Libraries, in.Library) {
		problem(w, 400, "Choose a library.")
		return nil
	}
	var result any
	var err error
	switch in.Action {
	case "root":
		result, err = store.AddRootFolder(ctx, in.Library, in.Path, false)
	case "search":
		query := strings.TrimSpace(in.Query)
		if e := metadata.ValidateSearchQuery(query); e != nil {
			problem(w, 400, e.Error())
			return nil
		}
		result, err = a.Meta.Search(ctx, in.Library, query, 0)
	case "add", "scan":
		roots, e := store.RootFolders(ctx, in.Library)
		if e != nil {
			return e
		}
		if !slices.ContainsFunc(roots, func(root library.RootFolder) bool { return root.ID == in.Root }) {
			problem(w, 422, "Choose a root in this library.")
			return nil
		}
		if in.Action == "scan" {
			result, err = a.lib.QueueScan(ctx, in.Root)
		} else {
			if in.ID.Check() != nil || !slices.Contains(metadata.SearchProviders, in.ID.Provider) {
				problem(w, 400, "Choose a provider result.")
				return nil
			}
			result, err = a.lib.Add(ctx, library.AddRequest{Library: in.Library, RootFolder: in.Root, ID: in.ID, Track: in.Track, Choose: true})
		}
	default:
		problem(w, 400, "Unknown library action.")
		return nil
	}
	if staged(w, err) {
		return nil
	}
	if refusal, ok := library.IsRefused(err); ok {
		problem(w, 422, refusal.Reason)
		return nil
	}
	if err != nil {
		switch {
		case errors.Is(err, metadata.ErrNeedsKey):
			problem(w, 422, err.Error())
		case errors.Is(err, provider.ErrAuth):
			problem(w, 422, "The metadata provider rejected its key. Check Provider keys.")
		case errors.Is(err, provider.ErrNotFound):
			problem(w, 404, "The metadata provider has no title with that ID. Check the library and ID.")
		case errors.Is(err, provider.ErrRateLimited):
			problem(w, 429, "The metadata provider has reached its request limit. Try again later.")
		case errors.Is(err, provider.ErrUnavailable):
			problem(w, 502, "The metadata provider is unavailable. Check connectivity and retry.")
		case errors.Is(err, provider.ErrBadResponse):
			problem(w, 502, "The metadata provider returned an unreadable response. Try again later.")
		default:
			return err
		}
		return nil

	}
	writeJSON(w, 200, result)
	return nil
}

func (a *Application) episodeList(w http.ResponseWriter, r *http.Request) error {
	title, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	episodes, err := a.lib.Store().Episodes(r.Context(), title.ID)
	if err != nil {
		return err
	}
	films, err := a.lib.Store().LinkedFilms(r.Context(), title.ID)
	if err != nil {
		return err
	}
	linked := map[uuid.UUID]bool{}
	for _, film := range films {
		linked[film.EpisodeID] = film.Linked
	}
	present, err := a.lib.Store().PresentEpisodes(r.Context(), title.ID)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"episodes": episodes, "linked": linked, "present": present})
	return nil
}

func (a *Application) unmatched(w http.ResponseWriter, r *http.Request) error {
	if r.Method != "POST" {
		q := r.URL.Query()
		lib := metadata.Library(q.Get("library"))
		search := q.Get("search")
		offset, e := strconv.Atoi(q.Get("offset"))
		if (e != nil && q.Get("offset") != "") || offset < 0 || offset > 10000000 || len(search) > 512 || strings.ContainsRune(search, 0) || (lib != "" && !slices.Contains(metadata.Libraries, lib)) {
			problem(w, 400, "Invalid review filters.")
			return nil
		}
		rows, total, err := a.lib.Store().ReviewPage(r.Context(), lib, search, offset)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"rows": rows, "total": total})
		return nil
	}
	var in struct {
		Action  string
		ID      uuid.UUID
		Updated time.Time
		Match   metadata.ID
		Tracked bool
	}
	if !input(w, r, &in) {
		return nil
	}
	if in.Action == "match" {
		added, err := a.lib.MatchReviewedFolder(r.Context(), in.ID, in.Updated, in.Match, in.Tracked)
		if staged(w, err) {
			return nil
		}
		if ref, ok := library.IsRefused(err); ok {
			problem(w, 409, ref.Reason)
			return nil
		}
		if err != nil {
			problem(w, 422, "Could not match the folder. Check the metadata provider and folder access, then retry.")
			return nil
		}
		writeJSON(w, 200, added)
		return nil
	}
	if in.Action != "retry" && in.Action != "dismiss" {
		problem(w, 400, "Choose retry or dismiss.")
		return nil
	}
	err := a.lib.ReviewUnmatched(r.Context(), in.ID, in.Updated, in.Action == "dismiss")
	if ref, ok := library.IsRefused(err); ok {
		problem(w, 409, ref.Reason)
		return nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *Application) agenda(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	view, lib := q.Get("view"), q.Get("library")
	if view == "calendar" {
		from, err1 := time.Parse(time.DateOnly, q.Get("from"))
		to, err2 := time.Parse(time.DateOnly, q.Get("to"))
		if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > 100*24*time.Hour || (lib != "" && !slices.Contains(metadata.Libraries, metadata.Library(lib))) {
			problem(w, 400, "Choose dates at most 100 days apart.")
			return nil
		}
		store := library.NewStore(a.db)
		// A day more on both sides: the browser knows the time zone.
		rows, err := store.Calendar(r.Context(), from.AddDate(0, 0, -1), to.AddDate(0, 0, 1), lib)
		if err != nil {
			return err
		}
		undated, err := store.Undated(r.Context(), lib)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"rows": rows, "more": len(rows) == library.MaxScheduled, "undated": undated})
		return nil
	}
	offset, err := strconv.Atoi(q.Get("offset"))
	if (q.Get("offset") != "" && err != nil) || offset < 0 || offset > 10000000 || !slices.Contains([]string{"upcoming", "recent", "missing"}, view) || (lib != "" && lib != "tv" && lib != "anime") {
		problem(w, 400, "Choose an episode view and library.")
		return nil
	}
	rows, err := library.NewStore(a.db).Agenda(r.Context(), time.Now(), lib, view, offset)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"rows": rows})
	return nil
}
