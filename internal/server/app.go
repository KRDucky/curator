package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/auth"
	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/logging"
	"github.com/KRDucky/curator/internal/metadata/anidb"
	"github.com/KRDucky/curator/internal/migrate"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/rename"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
)

type Application struct {
	Indexers  *indexer.Service
	Clients   *downloadclient.Service
	Searches  *search.Service
	Importer  *importer.Service
	Renames   *rename.Service
	Meta      library.Metadata
	Keys      *secrets.Store
	LogFormat *logging.Format
	AniDB     *anidb.Service
	db        *db.DB
	auth      *auth.Store
	lib       *library.Service
	profiles  *profile.Store
	decisions *decision.Service

	TrustedProxies []netip.Prefix
}

func NewApplication(d *db.DB, lib *library.Service, decisions *decision.Service) *Application {
	return &Application{db: d, auth: auth.New(d), lib: lib, profiles: profile.NewStore(d, nil), decisions: decisions}
}

func problem(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// staged answers a request that has to wait until a staged library is applied.
func staged(w http.ResponseWriter, err error) bool {
	if !library.IsStaged(err) {
		return false
	}
	writeJSON(w, 409, map[string]any{"error": err.Error() + ".", "staged": true})
	return true
}

func input(w http.ResponseWriter, r *http.Request, v any) bool {
	return limitedInput(w, r, v, 8192)
}

func limitedInput(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		problem(w, 400, "Check the submitted fields.")
		return false
	}
	return true
}

const sessionName = "curator_session"

func token(r *http.Request) string {
	cookie, err := r.Cookie(sessionName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (a *Application) routes(mux *http.ServeMux, log *slog.Logger) {
	route := func(pattern string, public bool, fn func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var ok bool
			r, ok = a.browserRequest(r)
			if !ok {
				problem(w, 400, "Check the reverse proxy headers.")
				return
			}
			if r.Method != "GET" && r.Method != "HEAD" {
				if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != r.URL.Scheme+"://"+r.Host {
					problem(w, 403, "Open Curator at its direct address and try again.")
					return
				}
			}
			if !public {
				if _, _, err := a.user(r); err != nil {
					problem(w, 401, "Sign in again.")
					return
				}
			}
			if err := fn(w, r); err != nil {
				log.Error("request failed", "route", pattern, "error", err)
				problem(w, 500, "Request failed. Check the Curator log.")
			}
		})
	}
	route("GET /api/v1/session", true, a.session)
	route("GET /api/v1/features", false, func(w http.ResponseWriter, r *http.Request) error {
		// Only advertise complete route pairs. Older binaries have neither.
		features := map[string]bool{}
		for _, feature := range []string{"manual-import", "naming"} {
			path := "/api/v1/" + feature
			ready := true
			for _, method := range []string{"GET", "POST"} {
				check, _ := http.NewRequest(method, path, nil)
				_, pattern := mux.Handler(check)
				ready = ready && pattern == method+" "+path
			}
			features[feature] = ready
		}
		writeJSON(w, 200, features)
		return nil
	})
	for _, action := range []string{"setup", "login", "logout"} {
		route("POST /api/v1/"+action, action != "logout", func(w http.ResponseWriter, r *http.Request) error {
			peer, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil {
				return err
			}
			var value string
			if action == "logout" {
				if err := a.auth.Logout(r.Context(), token(r)); err != nil {
					return err
				}
			} else {
				var credentials struct{ Username, Password string }
				if !input(w, r, &credentials) {
					return nil
				}
				value, err = a.auth.Login(r.Context(), peer.Addr(), credentials.Username, credentials.Password, action == "setup")
				if err != nil {
					log.Warn("sign-in refused", "address", peer.Addr())
					switch {
					case errors.Is(err, auth.ErrLimited):
						problem(w, 429, "Wait a minute before trying again.")
					case errors.Is(err, auth.ErrSetup):
						problem(w, 403, "Setup is unavailable. Reload to sign in.")
					case errors.Is(err, auth.ErrInput):
						problem(w, 400, "Choose a username and a password of at least 12 characters.")
					case errors.Is(err, auth.ErrDenied):
						problem(w, 401, "Check your username and password.")
					default:
						return err
					}
					return nil
				}
			}
			cookie := &http.Cookie{Name: sessionName, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.URL.Scheme == "https", MaxAge: 7 * 86400}
			if action == "logout" {
				cookie.MaxAge = -1
			}
			http.SetCookie(w, cookie)
			writeJSON(w, 200, map[string]bool{"ok": true})
			return nil
		})
	}
	route("GET /api/v1/sign-in", false, a.signIn)
	route("POST /api/v1/sign-in", false, a.signIn)
	route("GET /api/v1/prowlarr", false, a.pairProwlarr)
	route("POST /api/v1/prowlarr", false, a.pairProwlarr)
	for _, name := range []string{"sonarr", "radarr"} {
		for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
			mux.HandleFunc(method+" /"+name+"/api/v3/", a.compatible)
		}
	}
	route("GET /api/v1/clients", false, a.clients)
	route("POST /api/v1/clients", false, a.clients)
	route("POST /api/v1/mount-check", false, a.mountCheck)
	route("POST /api/v1/browse", false, browsePaths)
	route("GET /api/v1/preferences", false, a.preferences)
	route("GET /api/v1/library-preferences", false, a.libraryPreferences)
	route("POST /api/v1/library-preferences", false, a.libraryPreferences)
	route("GET /api/v1/episode-source", false, a.episodeSource)
	route("POST /api/v1/episode-source", false, a.episodeSource)
	route("GET /api/v1/access", false, a.access)
	route("GET /api/v1/connections", false, a.connections)
	route("POST /api/v1/connections", false, a.connections)
	route("POST /api/v1/access", false, a.access)
	route("POST /api/v1/preferences", false, a.preferences)
	route("GET /api/v1/naming", false, a.naming)
	route("POST /api/v1/naming", false, a.naming)
	route("GET /api/v1/staging", false, a.staging)
	route("POST /api/v1/staging", false, a.staging)
	route("GET /api/v1/indexers", false, a.indexers)
	route("POST /api/v1/indexers", false, a.indexers)
	route("POST /api/v1/migration", false, a.migration)
	route("POST /api/v1/migration/roots", false, a.migrationRoots)
	route("GET /api/v1/migration", false, a.importProgress)
	route("GET /api/v1/providers", false, a.providers)
	route("POST /api/v1/providers", false, a.providers)
	route("GET /api/v1/anidb", false, a.anidb)
	route("POST /api/v1/anidb", false, a.anidb)
	route("GET /api/v1/unmatched", false, a.unmatched)
	route("POST /api/v1/unmatched", false, a.unmatched)
	route("GET /api/v1/profiles", false, a.qualityProfiles)
	route("POST /api/v1/profiles", false, a.qualityProfiles)
	route("GET /api/v1/manage", false, a.manage)
	route("POST /api/v1/manage", false, a.manage)
	route("GET /api/v1/folder-import", false, a.folderImport)
	route("POST /api/v1/folder-import", false, a.folderImport)
	route("GET /api/v1/titles/{id}/episodes", false, a.episodeList)
	route("GET /api/v1/titles/{id}/presentation", false, a.presentation)
	route("POST /api/v1/titles/{id}/source", false, a.sourceChoice)
	route("POST /api/v1/titles/{id}/presentation", false, a.presentation)
	route("GET /api/v1/titles/{id}/decisions", false, a.decisionLog)
	route("POST /api/v1/selection", false, a.selection)
	route("GET /api/v1/searches", false, a.searches)
	route("POST /api/v1/searches", false, a.searches)
	route("GET /api/v1/cutover", false, a.cutover)
	route("GET /api/v1/agenda", false, a.agenda)
	route("GET /api/v1/titles", false, a.list)
	route("GET /api/v1/shelf", false, a.shelf)
	route("GET /api/v1/letters", false, a.letters)
	route("GET /api/v1/titles/{id}", false, a.detail)
	route("POST /api/v1/titles/{id}", false, a.edit)
}

func (a *Application) session(w http.ResponseWriter, r *http.Request) error {
	user, local, err := a.user(r)
	if err != nil && !errors.Is(err, auth.ErrDenied) {
		return err
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return err
	}
	setup, err := a.auth.CanSetup(r.Context(), peer.Addr())
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"username": user, "setup": setup, "local": local})
	return nil
}

func (a *Application) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	if !slices.Contains([]string{"", "empty", "present", "missing", "source"}, q.Get("files")) || offset < 0 || offset > 10000000 || len(q.Get("search")) > 512 || strings.ContainsAny(q.Get("search")+q.Get("library")+q.Get("tracked"), "\x00") {
		problem(w, 400, "Invalid search.")
		return nil
	}
	rows, err := library.NewStore(a.db).BrowseSorted(r.Context(), q.Get("library"), q.Get("search"), q.Get("tracked"), q.Get("files"), offset, q.Get("sort"))
	if err == library.ErrTitleSort {
		problem(w, 400, "Choose a supported title order.")
		return nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"titles": rows})
	return nil
}

func (a *Application) title(w http.ResponseWriter, r *http.Request) (library.Title, bool, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id == uuid.Nil {
		problem(w, 400, "Invalid title.")
		return library.Title{}, false, nil
	}
	t, err := a.lib.Store().Title(r.Context(), id)
	if errors.Is(err, library.ErrNoTitle) {
		problem(w, 404, "Title no longer exists.")
		return t, false, nil
	}
	return t, err == nil, err
}

func (a *Application) detail(w http.ResponseWriter, r *http.Request) error {
	t, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	ctx := r.Context()
	if raw := r.URL.Query().Get("merge"); raw != "" {
		id, e := uuid.Parse(raw)
		if e != nil || id == uuid.Nil || t.Kind != "series" {
			problem(w, 400, "Choose a season merge.")
			return nil
		}
		var state string
		e = a.db.Bun.NewSelect().Table("season_merges").Column("state").Where("id = ? AND title_id = ?", id, t.ID).Scan(ctx, &state)
		if db.IsNoRows(e) {
			problem(w, 404, "Merge no longer available.")
			return nil
		}
		if e != nil {
			return e
		}
		writeJSON(w, 200, map[string]string{"state": state})
		return nil
	}
	files, err := a.lib.Store().BrowseFiles(ctx, t.ID)
	if err != nil {
		return err
	}
	history, err := migrate.RecentHistory(ctx, a.db, t.ID)
	if err != nil {
		return err
	}
	ps, err := a.profiles.List(ctx, customformat.AppFor(t.Library))
	if err != nil {
		return err
	}
	names := map[uuid.UUID]string{}
	for _, p := range ps {
		names[p.ID] = p.EffectiveName()
	}
	current, by, err := a.profiles.ForTitle(ctx, t.ID)
	if err != nil && !errors.Is(err, profile.ErrNotFound) {
		return err
	}
	// Recovery records can contain full sidecars. Only send display fields.
	type movePath struct{ Was, Path, SameAs string }
	type mergeRow struct {
		ID             uuid.UUID
		Season         int
		Folder, Reason string
		State          importer.MergeState
		UpdatedAt      time.Time
		Moves          []movePath
	}
	merges := []mergeRow{}
	if t.Kind == "series" && a.Importer != nil {
		records, e := a.Importer.Merges(ctx, t.ID)
		if e != nil {
			return e
		}
		for _, m := range records {
			row := mergeRow{ID: m.ID, Season: m.Season, Folder: m.Folder, Reason: m.Reason, State: m.State, UpdatedAt: m.UpdatedAt}
			for _, move := range m.Moves {
				row.Moves = append(row.Moves, movePath{move.Was, move.Path, move.SameAs})
			}
			merges = append(merges, row)
		}
	}
	var replaced []struct {
		Root, Was, Path string
		Size            int64
		CreatedAt       time.Time
	}
	if err := a.db.Bun.NewSelect().Table("recycled_files").Column("root", "was", "path", "size", "created_at").Where("title_id=? AND moved", t.ID).Order("id DESC").Limit(100).Scan(ctx, &replaced); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"title": t, "files": files, "replaced": replaced, "merges": merges, "history": history, "profiles": names, "profile": current.ID, "assigned": by})
	return nil
}

func (a *Application) edit(w http.ResponseWriter, r *http.Request) error {
	t, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	var in struct {
		Action   string
		Merge    uuid.UUID
		Episodes []uuid.UUID
		Tracked  *bool
		Profile  *uuid.UUID
		Release  string
	}
	if !input(w, r, &in) {
		return nil
	}
	ctx := r.Context()
	switch {
	case in.Action == "undoMerge" && in.Merge != uuid.Nil && t.Kind == "series" && a.Importer != nil:
		merges, e := a.Importer.Merges(ctx, t.ID)
		if e != nil {
			return e
		}
		if !slices.ContainsFunc(merges, func(m importer.SeasonMerge) bool {
			return m.ID == in.Merge && len(m.Moves) > 0 && (m.State == importer.Merged || m.State == importer.MergeStopped)
		}) {
			problem(w, 409, "This merge is no longer available. Reopen the series to check its status.")
			return nil
		}
		err = a.Importer.UndoMerge(ctx, in.Merge)
		if staged(w, err) {
			return nil
		}
		var refused *decision.Refused
		if errors.As(err, &refused) {
			problem(w, 422, refused.Error())
			return nil
		}
		if errors.Is(err, search.ErrNotFound) {
			problem(w, 409, "The merge changed. Reopen the series to check its status.")
			return nil
		}
	case in.Action == "rescan":
		_, err = a.lib.QueueRescanTitle(ctx, t.ID)
	case in.Action == "episodes" && in.Tracked != nil && len(in.Episodes) > 0:
		err = a.lib.Store().SetEpisodesTracked(ctx, t.ID, in.Episodes, *in.Tracked)
	case in.Action == "episodes":
		problem(w, 400, "Choose at least one episode and its tracking state.")
		return nil
	case in.Action == "trackNew" && in.Tracked != nil && t.Kind == "series":
		err = a.lib.Store().SetTrackNew(ctx, t.ID, *in.Tracked)
	case in.Action == "track" && in.Tracked != nil:
		err = a.lib.Store().SetTracked(ctx, t.ID, *in.Tracked)
	case in.Action == "profile":
		err = a.profiles.AssignTitles(ctx, []uuid.UUID{t.ID}, in.Profile)
		var refused *profile.Refused
		if errors.As(err, &refused) || errors.Is(err, profile.ErrNotFound) {
			problem(w, 422, err.Error())
			return nil
		}
	case in.Action == "test" && strings.TrimSpace(in.Release) != "":
		result, e := a.decisions.Test(ctx, decision.TestRequest{TitleID: t.ID, Release: decision.Release{Name: in.Release}})
		if e != nil {
			var refused *decision.Refused
			if errors.As(e, &refused) {
				problem(w, 422, refused.Error())
				return nil
			}
			return e
		}
		writeJSON(w, 200, result)
		return nil
	default:
		problem(w, 400, "Unknown title action.")
		return nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
	return nil
}

func (a *Application) selection(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		IDs     []uuid.UUID
		Action  string
		Profile *uuid.UUID
	}
	if !input(w, r, &in) {
		return nil
	}
	if len(in.IDs) == 0 || len(in.IDs) > 60 {
		problem(w, 400, "Choose 1 to 60 titles.")
		return nil
	}
	var err error
	switch in.Action {
	case "track", "stop":
		err = library.NewStore(a.db).TrackSelection(r.Context(), in.IDs, in.Action == "track")
	case "assign":
		if in.Profile == nil {
			problem(w, 400, "Select a profile.")
			return nil
		}
		err = a.profiles.AssignTitles(r.Context(), in.IDs, in.Profile)
	case "default":
		err = a.profiles.AssignTitles(r.Context(), in.IDs, nil)
	default:
		problem(w, 400, "Choose an action.")
		return nil
	}
	var bad *profile.Refused
	switch {
	case errors.As(err, &bad):
		problem(w, 422, bad.Reason)
	case errors.Is(err, library.ErrNoTitle):
		problem(w, 409, "The title selection changed. Refresh the library.")
	case err != nil:
		return err
	default:
		writeJSON(w, 200, struct{}{})
	}
	return nil
}
