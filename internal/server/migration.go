package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"net/http"
	"strings"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/migrate"
	"github.com/KRDucky/curator/internal/secrets"
	"github.com/google/uuid"
)

func (a *Application) imports() migrate.Queue {
	return migrate.Queue{DB: a.db, Keys: a.Keys, Library: a.lib, Meta: a.Meta}
}

func (a *Application) RegisterImports(r *jobs.Runner) {
	r.Register(migrate.ImportJob, a.imports().Handle)
}

func (a *Application) importProgress(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var id uuid.UUID
	var err error
	if q.Get("id") != "" {
		id, err = uuid.Parse(q.Get("id"))
	}
	offset, e := strconv.Atoi(q.Get("offset"))
	if err != nil || offset < 0 || (e != nil && q.Get("offset") != "") {
		problem(w, 400, "Invalid report position.")
		return nil
	}
	if q.Get("active") == "true" {
		// Check the last durable position without transferring file paths or the
		// previous report every time someone opens the shelf.
		var row struct {
			App              string
			Total, Completed int
		}
		err := a.db.Bun.NewRaw(`SELECT source->>'App' AS app,total,
 coalesce((SELECT position+1 FROM library_import_rows WHERE run_id=i.id ORDER BY position DESC LIMIT 1),0) AS completed
 FROM library_imports i WHERE finished_at IS NULL LIMIT 1`).Scan(r.Context(), &row)
		if err != nil && !db.IsNoRows(err) {
			return err
		}
		writeJSON(w, 200, row)
		return nil
	}
	if q.Get("runs") == "true" {
		rows, err := a.imports().Runs(r.Context(), offset)
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"runs": rows})
		return nil
	}
	p, err := a.imports().Progress(r.Context(), id, offset)
	if err != nil {
		return err
	}
	if p.ID == uuid.Nil {
		writeJSON(w, 200, map[string]any{})
		return nil
	}
	writeJSON(w, 200, p)
	return nil
}

func (a *Application) migration(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Source        migrate.Source
		Key, Revision string
	}
	if !input(w, r, &req) {
		return nil
	}
	if strings.TrimSpace(req.Key) == "" {
		problem(w, 400, "Enter a source API key.")
		return nil
	}
	batch, err := migrate.Prepare(r.Context(), req.Source, req.Key)
	if err != nil {
		problem(w, 422, strings.ReplaceAll(err.Error(), req.Key, "[redacted]"))
		return nil
	}
	if req.Revision != "" {
		changed, err := a.imports().Changed(r.Context(), req.Revision, batch)
		if err != nil {
			return err
		}
		if changed != "" {
			problem(w, 409, strings.ReplaceAll(changed, req.Key, "[redacted]"))
			return nil
		}
		id, err := a.imports().Start(r.Context(), batch, req.Key)
		if errors.Is(err, migrate.ErrBusy) {
			problem(w, 409, "An import is already running. Reopen Migrate to check progress.")
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, 202, map[string]any{"id": id})
		return nil
	}
	revision, err := a.imports().SavePreview(r.Context(), batch)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	if err := enc.Encode(map[string]any{"total": len(batch.Entries), "profiles": len(batch.Catalog.Profiles), "formats": len(batch.Catalog.Formats)}); err != nil {
		return nil
	}
	summary, err := batch.Run(r.Context(), req.Key, nil, a.lib, a.Meta, func(out migrate.Outcome) error { return enc.Encode(map[string]any{"row": out}) })
	if err == nil {
		_ = enc.Encode(map[string]any{"summary": summary, "revision": revision})
	}
	return nil
}

func (a *Application) providers(w http.ResponseWriter, r *http.Request) error {
	names := []secrets.Name{secrets.TMDBAPIKey, secrets.TVDBAPIKey, secrets.TVDBPIN}
	if r.Method == "POST" {
		var values map[secrets.Name]string
		if !input(w, r, &values) {
			return nil
		}
		var failed secrets.Name
		err := a.db.Bun.RunInTx(r.Context(), nil, func(ctx context.Context, tx bun.Tx) error {
			keys := a.Keys.With(tx)
			for _, name := range names {
				if value := strings.TrimSpace(values[name]); value != "" {
					if err := keys.Set(ctx, name, value); err != nil {
						failed = name
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			if failed == "" {
				return err
			}
			problem(w, 422, "Provider keys were not updated. Check the supplied values for "+string(failed)+".")
			return nil
		}
	}
	statuses := map[secrets.Name]secrets.Source{}
	for _, name := range names {
		status, err := a.Keys.Status(r.Context(), name)
		if err != nil {
			return err
		}
		statuses[name] = status
	}
	writeJSON(w, 200, statuses)
	return nil
}

func (a *Application) migrationRoots(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Source migrate.Source
		Key    string
	}
	if !input(w, r, &req) {
		return nil
	}
	roots, err := req.Source.DiscoverRoots(r.Context(), req.Key)
	if err != nil {
		problem(w, 422, "Could not list source folders. "+err.Error()+". Check the source or enter paths manually.")
		return nil
	}
	configured, err := a.lib.Store().RootFolders(r.Context())
	if err != nil {
		return err
	}
	mounted := []string{}
	for _, root := range configured {
		mounted = append(mounted, root.Path)
	}
	writeJSON(w, 200, map[string]any{"roots": roots, "mounted": mounted})
	return nil
}
