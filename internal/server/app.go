package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/auth"
	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

type Application struct {
	Indexers  *indexer.Service
	Meta      library.Metadata
	Keys      *secrets.Store
	db        *db.DB
	auth      *auth.Store
	lib       *library.Service
	profiles  *profile.Store
	decisions *decision.Service
}

func NewApplication(d *db.DB, lib *library.Service, decisions *decision.Service) *Application {
	return &Application{db: d, auth: auth.New(d), lib: lib, profiles: profile.NewStore(d, nil), decisions: decisions}
}

func problem(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func input(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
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
			if r.Method != "GET" && r.Method != "HEAD" {
				scheme := "http"
				if r.TLS != nil {
					scheme = "https"
				}
				if r.Header.Get("Origin") != scheme+"://"+r.Host {
					problem(w, 403, "Open Curator at its direct address and try again.")
					return
				}
			}
			if !public {
				if _, err := a.auth.User(r.Context(), token(r)); err != nil {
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
			cookie := &http.Cookie{Name: sessionName, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil, MaxAge: 7 * 86400}
			if action == "logout" {
				cookie.MaxAge = -1
			}
			http.SetCookie(w, cookie)
			writeJSON(w, 200, map[string]bool{"ok": true})
			return nil
		})
	}
	route("GET /api/v1/indexers", false, a.indexers)
	route("POST /api/v1/indexers", false, a.indexers)
	route("POST /api/v1/migration", false, a.migration)
	route("GET /api/v1/providers", false, a.providers)
	route("POST /api/v1/providers", false, a.providers)
	route("GET /api/v1/manage", false, a.manage)
	route("POST /api/v1/manage", false, a.manage)
	route("GET /api/v1/titles/{id}/episodes", false, a.episodeList)
	route("GET /api/v1/titles", false, a.list)
	route("GET /api/v1/titles/{id}", false, a.detail)
	route("POST /api/v1/titles/{id}", false, a.edit)
}

func (a *Application) session(w http.ResponseWriter, r *http.Request) error {
	user, err := a.auth.User(r.Context(), token(r))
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
	writeJSON(w, 200, map[string]any{"username": user, "setup": setup})
	return nil
}

func (a *Application) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 || offset > 10000000 || len(q.Get("search")) > 512 {
		problem(w, 400, "Invalid search.")
		return nil
	}
	var rows []struct {
		ID                   uuid.UUID
		Name, Library        string
		Year, Files, Missing int
		Tracked              bool
		Total                int
	}
	err := a.db.Bun.NewRaw(`SELECT t.id,t.name,COALESCE(t.year,0) AS year,t.library,t.tracked,
 count(*) OVER () AS total,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NULL) AS files,
 (SELECT count(*) FROM media_files f WHERE f.title_id=t.id AND f.missing_since IS NOT NULL) AS missing
 FROM titles t WHERE (?='' OR t.library=?) AND strpos(lower(t.name),lower(?))>0
 AND (?='' OR t.tracked::text=?)
 ORDER BY t.sort_name,t.id LIMIT 60 OFFSET ?`, q.Get("library"), q.Get("library"), q.Get("search"), q.Get("tracked"), q.Get("tracked"), offset).Scan(r.Context(), &rows)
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
	var files []struct {
		Path    string
		Size    int64
		Missing bool
	}
	if err := a.db.Bun.NewRaw("SELECT path,size,missing_since IS NOT NULL AS missing FROM media_files WHERE title_id=? ORDER BY path", t.ID).Scan(ctx, &files); err != nil {
		return err
	}
	var history []struct {
		App, ReleaseName, EventType string
		OccurredAt                  time.Time
	}
	if err := a.db.Bun.NewRaw("SELECT app,release_name,event_type,occurred_at FROM imported_history WHERE title_id=? ORDER BY occurred_at DESC LIMIT 50", t.ID).Scan(ctx, &history); err != nil {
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
	writeJSON(w, 200, map[string]any{"title": t, "files": files, "history": history, "profiles": names, "profile": current.ID, "assigned": by})
	return nil
}

func (a *Application) edit(w http.ResponseWriter, r *http.Request) error {
	t, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	var in struct {
		Action   string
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
	case in.Action == "rescan":
		_, err = a.lib.QueueRescanTitle(ctx, t.ID)
	case in.Action == "episodes" && in.Tracked != nil && len(in.Episodes) > 0:
		err = a.lib.Store().SetEpisodesTracked(ctx, t.ID, in.Episodes, *in.Tracked)
	case in.Action == "episodes":
		problem(w, 400, "Choose at least one episode and its tracking state.")
		return nil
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
