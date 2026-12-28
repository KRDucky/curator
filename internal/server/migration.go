package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/migrate"
	"github.com/KRDucky/curator/internal/secrets"
)

// Source credentials exist only for the current request. A preview revision
// prevents applying a changed inventory after the user reviewed it.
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
	raw, err := json.Marshal([]any{req.Source, batch.Entries, batch.Catalog.Revision})
	if err != nil {
		return err
	}
	revision := fmt.Sprintf("%x", sha256.Sum256(raw))
	ctx := r.Context()
	var target *db.DB
	if req.Revision != "" {
		if req.Revision != revision {
			problem(w, 409, "The inventory changed. Preview again before importing.")
			return nil
		}
		if !a.importing.CompareAndSwap(false, true) {
			problem(w, 409, "An import is already running. Wait for it to finish before trying again.")
			return nil
		}
		defer a.importing.Store(false)
		ctx = context.WithoutCancel(ctx)
		target = a.db
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	enc := json.NewEncoder(w)
	detached := false
	send := func(v any) error {
		if detached || (target != nil && r.Context().Err() != nil) {
			return nil
		}
		if err := enc.Encode(v); err != nil {
			if target != nil {
				detached = true
				return nil
			}
			return err
		}
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return nil
	}
	if err := send(map[string]any{"total": len(batch.Entries), "profiles": len(batch.Catalog.Profiles), "formats": len(batch.Catalog.Formats)}); err != nil {
		return nil
	}
	processed := 0
	summary, err := batch.Run(ctx, req.Key, target, a.lib, a.Meta, func(out migrate.Outcome) error {
		processed++
		return send(map[string]any{"row": out})
	})
	if err != nil {
		if r.Context().Err() == nil {
			message := "Could not save profiles. Check the profile settings and preview again."
			var conflict *migrate.Conflict
			if errors.As(err, &conflict) {
				message = conflict.Reason
			} else if processed == len(batch.Entries) && req.Source.ImportHistory {
				message = "Title processing finished. History import stopped. Retry during a quiet period to finish history."
			}
			_ = send(map[string]string{"error": message})
		}
		return nil
	}
	_ = send(map[string]any{"summary": summary, "revision": revision})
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
