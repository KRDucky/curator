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
			Episodes *[]metadata.Provider // where new series get seasons and episodes
		}
		if !input(w, r, &in) {
			return nil
		}
		switch {
		case in.Episodes != nil && in.NFO == nil && len(in.Priority) == 0:
			if l.Kind() != metadata.Series {
				problem(w, 422, "Only TV and Anime have episodes.")
				return nil
			}
			for i, p := range *in.Episodes {
				if p != metadata.TVDB && p != metadata.TMDB || slices.Index(*in.Episodes, p) != i {
					problem(w, 422, "Choose TVDB or TMDB, each once.")
					return nil
				}
			}
			if err := m.SetEpisodeProviders(ctx, l, *in.Episodes); err != nil {
				return err
			}
		case in.Episodes != nil:
			problem(w, 422, "Send the episode source in a request of its own.")
			return nil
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
	episodes := []metadata.Provider{}
	if l.Kind() == metadata.Series {
		list, err := m.EpisodeProviders(ctx, l)
		if err != nil {
			return err
		}
		episodes = append(episodes, list...)
	}
	writeJSON(w, 200, map[string]any{"episodes": episodes, "priority": order, "available": available, "notes": notes, "nfo": cfg})
	return nil
}

// episodeSource previews giving a library's series its chosen episode source,
// and applies that preview.
func (a *Application) episodeSource(w http.ResponseWriter, r *http.Request) error {
	l := metadata.Library(r.URL.Query().Get("library"))
	if !slices.Contains(metadata.Libraries, l) || l.Kind() != metadata.Series {
		problem(w, 400, "Choose TV or Anime.")
		return nil
	}
	ctx := r.Context()
	if r.Method == "POST" {
		var in struct{ Action string }
		if !input(w, r, &in) {
			return nil
		}
		var err error
		switch in.Action {
		case "preview":
			_, err = a.lib.ReviewLibraryEpisodes(ctx, l)
		case "apply":
			_, err = a.lib.ApplyLibraryEpisodes(ctx, l)
		default:
			problem(w, 400, "Choose preview or apply.")
			return nil
		}
		if refusal, ok := library.IsRefused(err); ok {
			problem(w, 422, refusal.Reason)
			return nil
		}
		if err != nil {
			return err
		}
	}
	list, err := a.lib.Store().EpisodeReviews(ctx, l)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"titles": list})
	return nil
}
