package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata/anidb"
)

// anidb shows AniDB's settings and queue, and saves the settings. The password
// and UDP API key only come in; what's shown is whether they're set.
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
			Files         *anidb.FileSettings
		}
		if !input(w, r, &in) {
			return nil
		}
		var err error
		if in.Files != nil {
			if in.Enabled != nil || in.DailyCap != nil || in.Client != nil || in.ClientVersion != nil {
				problem(w, 400, "Save the file check on its own.")
				return nil
			}
			lowerClient(in.Files.Client)
			err = a.AniDB.SetFileSettingsAndResume(ctx, *in.Files, library.ResumeFileChecks)
		} else {
			lowerClient(in.Client)
			err = a.AniDB.SetSettings(ctx, anidb.Settings{Enabled: in.Enabled, DailyCap: in.DailyCap, Client: in.Client, ClientVersion: in.ClientVersion})
		}
		for refused, say := range map[error]string{
			anidb.ErrCap:      "Choose between 1 and 200 requests a day.",
			anidb.ErrClient:   "Enter the client name and version you registered at AniDB: 2 to 32 lower-case letters or digits, and a version from 1 up.",
			anidb.ErrAccount:  "To check files, enter your AniDB user name, password and UDP client first.",
			anidb.ErrFileMode: "Choose when to check files.",
			anidb.ErrPort:     "Choose a local port from 1025 to 65535.",
			anidb.ErrUsername: "Check the user name, password and key. One of them can't be AniDB's.",
		} {
			if errors.Is(err, refused) {
				if refused == anidb.ErrClient && in.Files == nil {
					say += " Leave the name empty to use Curator’s."
				}
				problem(w, 422, say)
				return nil
			}
		}
		if err != nil {
			return err
		}
	}
	st, err := a.AniDB.Status(ctx)
	if err != nil {
		return err
	}
	files, err := a.AniDB.FileStatus(ctx)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, struct {
		anidb.Status
		Files anidb.FileStatus
	}{st, files})
	return nil
}

func lowerClient(name *string) {
	if name != nil {
		*name = strings.ToLower(strings.TrimSpace(*name))
	}
}
