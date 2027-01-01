package server

import (
	"errors"
	"net/http"

	"github.com/KRDucky/curator/internal/metadata/anidb"
)

// anidb shows AniDB's settings and queue, and saves the settings.
func (a *Application) anidb(w http.ResponseWriter, r *http.Request) error {
	if a.AniDB == nil {
		problem(w, 503, "AniDB isn't available.")
		return nil
	}
	ctx := r.Context()
	if r.Method == "POST" {
		var in struct {
			Enabled  *bool
			DailyCap *int
		}
		if !input(w, r, &in) {
			return nil
		}
		err := a.AniDB.SetSettings(ctx, in.Enabled, in.DailyCap)
		if errors.Is(err, anidb.ErrCap) {
			problem(w, 422, "Choose between 1 and 200 requests a day.")
			return nil
		}
		if err != nil {
			return err
		}
	}
	st, err := a.AniDB.Status(ctx)
	if err != nil {
		return err
	}
	writeJSON(w, 200, st)
	return nil
}
