package server

import (
	"errors"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/migrate"
	"net/http"
	"os"

	"github.com/google/uuid"

	dc "github.com/KRDucky/curator/internal/downloadclient"
)

// Passwords and API keys are write-only. Testing never submits a release.
type clientRow struct {
	ID                          uuid.UUID
	Kind                        dc.Kind
	Name, URL, Username, Reason string
	Settings                    dc.Settings
	Status                      dc.Status
}

func (a *Application) clients(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	svc := a.Clients
	store := svc.Store()
	if r.Method != "POST" {
		all, err := store.List(ctx)
		if err != nil {
			return err
		}
		rows := make([]clientRow, 0, len(all))
		for _, c := range all {
			rows = append(rows, clientRow{c.ID, c.Kind, c.Name, c.URL, c.Username, c.Reason, c.Settings, c.Status})
		}
		writeJSON(w, 200, map[string]any{"clients": rows, "defaults": map[dc.Kind]dc.Settings{dc.SABnzbd: dc.DefaultSettings(dc.SABnzbd), dc.NZBGet: dc.DefaultSettings(dc.NZBGet), dc.QBittorrent: dc.DefaultSettings(dc.QBittorrent)}})
		return nil
	}
	var in struct {
		Action string
		ID     uuid.UUID
		dc.Connection
		Settings      dc.Settings
		ClearPassword bool
		Source        migrate.Source
		Key           string
	}
	if !input(w, r, &in) {
		return nil
	}
	var err error
	var report *dc.Report
	switch in.Action {
	case "drafts":
		drafts, err := in.Source.ClientDrafts(ctx, in.Key)
		if err != nil {
			problem(w, 422, "Could not read download clients. Check the source, address and API key.")
			return nil
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"drafts": drafts})
		return nil
	case "test", "create":
		var result dc.Report
		result, err = svc.Test(ctx, in.Connection, in.Settings)
		report = &result
		if err == nil && in.Action == "create" {
			_, err = store.Create(ctx, dc.New{Kind: in.Kind, Name: in.Name, Username: in.Username, URL: in.URL, Password: in.Password, Settings: in.Settings})
		}
	case "check":
		var result dc.Report
		result, err = svc.TestSaved(ctx, in.ID)
		report = &result
	case "update":
		change := dc.Change{Name: in.Name, URL: in.URL, Username: in.Username, Settings: in.Settings}
		if in.Password != "" || in.ClearPassword {
			change.Password = &in.Password
		}
		err = store.Update(ctx, in.ID, change)
	case "pause", "resume":
		err = store.SetPaused(ctx, in.ID, in.Action == "pause")
	case "delete":
		err = store.Delete(ctx, in.ID)
	default:
		problem(w, 400, "Unknown download client action.")
		return nil
	}
	if err != nil {
		var bad *dc.InputError
		var failure *dc.Error
		switch {
		case errors.As(err, &bad):
			problem(w, 422, bad.Reason)
		case errors.As(err, &failure):
			problem(w, 422, failure.Reason)
		case errors.Is(err, dc.ErrNotFound):
			problem(w, 404, "This client no longer exists.")
		default:
			return err
		}
		return nil
	}
	var warnings []string
	if in.Action == "create" || in.Action == "test" || in.Action == "update" {
		if len(in.Settings.Mappings) == 0 {
			warnings = append(warnings, "Add a download folder mapping before sending releases, even if both paths are the same.")
		}
		for _, m := range in.Settings.Mappings {
			folder, e := library.CleanFolder(m.Local)
			if e != nil {
				warnings = append(warnings, "Check the Curator folder for "+m.Remote)
				continue
			}
			if st, e := os.Stat(folder); e != nil || !st.IsDir() {
				warnings = append(warnings, "Curator cannot see the mapped folder "+folder+". Check the container mount.")
			}
		}
	}
	writeJSON(w, 200, map[string]any{"report": report, "warnings": warnings})
	return nil
}
