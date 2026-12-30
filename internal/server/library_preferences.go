package server

import (
	"net/http"
	"slices"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
)

func (a *Application) libraryPreferences(w http.ResponseWriter, r *http.Request) error {
	l := metadata.Library(r.URL.Query().Get("library"))
	if !slices.Contains(metadata.Libraries, l) {
		problem(w, 400, "Choose a library.")
		return nil
	}
	ctx := r.Context()
	m := metadata.NewStore(a.db)
	if r.Method == "POST" {
		var in struct {
			Priority []metadata.Provider
			NFO      *library.NFOSettings
		}
		if !input(w, r, &in) {
			return nil
		}
		switch {
		case in.NFO != nil && len(in.Priority) == 0:
			if err := a.lib.Store().SetNFOSettings(ctx, l, *in.NFO); err != nil {
				if _, ok := library.IsRefused(err); ok {
					problem(w, 422, "Choose an NFO detail level.")
					return nil
				}
				return err
			}
		case in.NFO == nil && len(in.Priority) > 0:
			pr := metadata.Priority{l: in.Priority}
			if pr.Check() != nil {
				problem(w, 422, "Choose supported providers without duplicates.")
				return nil
			}
			if err := m.SetPriority(ctx, pr); err != nil {
				return err
			}
		case in.NFO == nil:
			problem(w, 422, "Choose a provider priority or NFO settings.")
			return nil
		default:
			problem(w, 422, "Send either provider priority or NFO settings in one request, never both.")
			return nil
		}
	}
	cfg, err := a.lib.Store().NFOSettings(ctx, l)
	if err != nil {
		return err
	}
	order, notes, err := m.LibraryPriority(ctx, l)
	if err != nil {
		return err
	}
	available := []metadata.Provider{}
	for _, p := range metadata.SearchProviders {
		if p.Supports(l) {
			available = append(available, p)
		}
	}
	writeJSON(w, 200, map[string]any{"priority": order, "available": available, "notes": notes, "nfo": cfg})
	return nil
}
