package server

import (
	"errors"
	"net/http"
	"strings"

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
			Enabled       *bool
			DailyCap      *int
			Client        *string
			ClientVersion *int
		}
		if !input(w, r, &in) {
			return nil
		}
		if in.Client != nil {
			*in.Client = strings.ToLower(strings.TrimSpace(*in.Client))
		}
		err := a.AniDB.SetSettings(ctx, anidb.Settings(in))
		if errors.Is(err, anidb.ErrCap) {
			problem(w, 422, "Choose between 1 and 200 requests a day.")
			return nil
		}
		if errors.Is(err, anidb.ErrClient) {
			problem(w, 422, "Enter the client name and version you registered at AniDB: 2 to 32 lower-case letters or digits, and a version from 1 up. Leave the name empty to use Curator’s.")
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
