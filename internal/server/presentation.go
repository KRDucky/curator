package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/KRDucky/curator/internal/connections"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/google/uuid"
)

func (a *Application) presentation(w http.ResponseWriter, r *http.Request) error {
	t, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	ctx := r.Context()
	p, err := metadata.NewStore(a.db).Presentation(ctx, t.ItemID, t.Source(), t.EpisodeSource(), t.Ordering, t.Library)
	if err != nil {
		return err
	}
	if r.Method == "GET" {
		// Opening a title puts it first in AniDB's queue; the page doesn't wait.
		if err := a.lib.Opened(ctx, t, false); err != nil {
			slog.Warn("AniDB details not queued", "title", t.ID, "error", err)
		}
	}
	if r.Method == "POST" {
		var in struct{ Kind, URL string }
		if !input(w, r, &in) {
			return nil
		}
		valid := in.URL == ""
		for _, src := range p.Sources {
			for _, art := range src.Artwork {
				if string(art.Type) == in.Kind && art.URL == in.URL {
					valid = true
				}
			}
		}
		if !valid || (in.Kind != "poster" && in.Kind != "background" && in.Kind != "logo") {
			problem(w, 422, "Choose artwork from a linked source.")
			return nil
		}
		if err := a.lib.Store().SelectArt(ctx, t, in.Kind, in.URL); err != nil {
			return err
		}
	}
	data, err := a.lib.Store().Display(ctx, t, p)
	if err != nil {
		return err
	}
	writeJSON(w, 200, data)
	return nil
}

// Episode order identifiers are scoped to the metadata provider.
func sourceOrdering(t library.Title, to metadata.ID) string {
	// TMDB episode groups are also specific to an individual series.
	if at := t.EpisodeSource(); at.Provider == to.Provider && (to.Provider != metadata.TMDB || at.Value == to.Value) {
		return t.Ordering
	}
	return ""
}

func (a *Application) sourceChoice(w http.ResponseWriter, r *http.Request) error {
	t, ok, err := a.title(w, r)
	if !ok {
		return err
	}
	ctx := r.Context()
	var in struct {
		Action, Token string
		To            metadata.ID
		Episodes      bool // preview, change: only where seasons and episodes come from
		Refresh       bool // check: ask AniDB again too, when its limits allow
	}
	if !input(w, r, &in) {
		return nil
	}
	ordering := sourceOrdering(t, in.To)
	var result any
	switch in.Action {
	case "recover-episodes":
		result, err = a.lib.RecoverEpisodes(ctx, t)
	case "accept-episodes":
		if err = a.lib.AcceptEpisodeList(ctx, t.ID); err == nil {
			result, err = a.lib.Store().Title(ctx, t.ID)
		}
	case "check":
		checker, ok := a.Meta.(interface {
			CheckLinked(context.Context, uuid.UUID, metadata.Library, metadata.ID) ([]string, error)
		})
		if !ok {
			problem(w, 503, "Provider checks unavailable.")
			return nil
		}
		notes, err := checker.CheckLinked(ctx, t.ItemID, t.Library, t.Source())
		if err != nil {
			return err
		}
		if in.Refresh {
			if err := a.lib.Opened(ctx, t, true); err != nil {
				return err
			}
		}
		result = map[string]any{"notes": notes}
	case "preview":
		if in.Episodes {
			result, err = a.lib.PreviewEpisodeSource(ctx, t.ID, in.To, ordering)
		} else {
			result, err = a.lib.PreviewSource(ctx, t.ID, in.To, ordering)
		}
	case "change":
		if in.Token == "" {
			problem(w, 400, "Preview the change first.")
			return nil
		}
		change := library.SourceChange{Title: t.ID, To: in.To, Episodes: in.Episodes, Ordering: ordering, Token: in.Token}
		if a.Keys != nil {
			store := connections.Store{DB: a.db, Keys: a.Keys}
			change.Renamed = store.RenamedTx
		}
		err = a.lib.ChangeSource(ctx, change)
		if err == nil {
			updated, e := a.lib.Store().Title(ctx, t.ID)
			if e != nil {
				slog.Error("source changed but reload failed", "title", t.ID, "error", e)
				writeJSON(w, 200, map[string]any{"ID": t.ID, "NotificationWarning": "Source changed. Reload the title and refresh the media server manually."})
				return nil
			}
			result = updated

		}
	default:
		problem(w, 400, "Choose a metadata action.")
		return nil
	}
	if reportSourceRecovery(w, t, err) {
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
		slog.Error("source change failed", "title", t.ID, "error", err)
		problem(w, 422, "Unable to change metadata. Check provider access, episode order and folder permissions.")
		return nil
	}
	writeJSON(w, 200, result)
	return nil
}

func reportSourceRecovery(w http.ResponseWriter, t library.Title, err error) bool {
	var recovery *library.SourceRecovery
	if !errors.As(err, &recovery) {
		return false
	}
	slog.Error("source folder needs recovery", "title", t.ID, "error", recovery.Cause)
	problem(w, 409, recovery.Guidance)
	return true
}
