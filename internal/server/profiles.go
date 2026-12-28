package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
)

type qualityRow struct {
	ID       uuid.UUID
	Name     string
	Local    bool
	Revision int64
	Settings profile.Settings
	Scores   int
}

func (a *Application) qualityProfiles(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	lib := metadata.Library(r.URL.Query().Get("library"))
	if !slices.Contains(metadata.Libraries, lib) {
		problem(w, 400, "Choose a library.")
		return nil
	}
	app := cf.AppFor(lib)
	if r.Method != "POST" {
		ps, err := a.profiles.List(ctx, app)
		if err != nil {
			return err
		}
		rows := make([]qualityRow, 0, len(ps))
		for _, p := range ps {
			rows = append(rows, qualityRow{p.ID, p.EffectiveName(), p.Origin == cf.User, p.Revision, p.Effective(), len(p.Scores)})
		}
		defaults, err := a.profiles.LibraryDefaults(ctx)
		if err != nil {
			return err
		}
		var choices []string
		for _, q := range quality.All() {
			if q.Key == quality.Unknown().Key || (app == cf.Sonarr && q.SonarrID < 0) || (app == cf.Radarr && q.RadarrID < 0) {
				continue
			}
			choices = append(choices, q.Key)
		}
		writeJSON(w, 200, map[string]any{"profiles": rows, "default": defaults[lib], "choices": choices})
		return nil
	}
	var in struct {
		Action, Name string
		ID           *uuid.UUID
		Revision     int64
		Settings     profile.Settings
	}
	if !input(w, r, &in) {
		return nil
	}
	var err error
	var saved profile.Profile
	switch in.Action {
	case "default":
		err = a.profiles.SetLibraryDefault(ctx, lib, in.ID)
	case "create":
		saved, err = a.profiles.Create(ctx, profile.Profile{App: app, Origin: cf.User, Prefer: cf.User, Name: strings.TrimSpace(in.Name), Settings: in.Settings})
	case "update":
		if in.ID == nil {
			problem(w, 400, "Choose a profile.")
			return nil
		}
		saved, err = a.profiles.Update(ctx, *in.ID, func(p *profile.Profile) error {
			if p.App != app || p.Origin != cf.User || p.Revision != in.Revision {
				return profile.ErrStale
			}
			p.Name = strings.TrimSpace(in.Name)
			p.Settings = in.Settings
			return nil
		})
	default:
		problem(w, 400, "Unknown profile action.")
		return nil
	}
	var refusal *profile.Refused
	switch {
	case err == nil:
		writeJSON(w, 200, map[string]any{"id": saved.ID})
	case errors.As(err, &refusal):
		problem(w, 422, refusal.Reason)
	case errors.Is(err, profile.ErrNotFound), errors.Is(err, profile.ErrStale):
		problem(w, 409, "The profile changed or cannot be edited here. Reopen Quality profiles.")
	default:
		return err
	}
	return nil
}
