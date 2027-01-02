package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	cf "github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/profile/recommend"
)

type qualityRow struct {
	ID       uuid.UUID
	Name     string
	Local    bool
	Origin   cf.Origin
	Revision int64
	Settings profile.Settings
	Scores   map[uuid.UUID]int
}

func (a *Application) qualityProfiles(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	lib := metadata.Library(r.URL.Query().Get("library"))
	if !slices.Contains(metadata.Libraries, lib) {
		problem(w, 400, "Choose a library.")
		return nil
	}
	app := cf.AppFor(lib)
	var formats []cf.Format
	if err := a.db.Bun.NewSelect().Model(&formats).Where("app = ?", app).Scan(ctx); err != nil {
		return err
	}
	labels := map[uuid.UUID]string{}
	for _, f := range formats {
		labels[f.ID] = f.Effective().Name + " · " + string(f.Origin)
	}
	if r.Method != "POST" {
		ps, err := a.profiles.List(ctx, app)
		if err != nil {
			return err
		}
		rows := make([]qualityRow, 0, len(ps))
		for _, p := range ps {
			values := map[uuid.UUID]int{}
			for _, v := range p.Scores {
				values[v.FormatID] = v.Value()
			}
			rows = append(rows, qualityRow{p.ID, p.EffectiveName(), p.Origin == cf.User, p.Origin, p.Revision, p.Effective(), values})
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
		preferred, _, err := guide.NewStore(a.db).Default(ctx)
		if err != nil {
			return err
		}
		var available []cf.Origin
		if err := a.db.Bun.NewSelect().Model((*guide.Accepted)(nil)).Column("guide").Distinct().Where("app=? AND item=?", app, guide.ItemProfile).Scan(ctx, &available); err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{
			"questions": recommend.Questions(), "guide": preferred, "acceptedGuides": available,
			"languages": language.All(), "formats": labels, "profiles": rows, "default": defaults[lib], "choices": choices,
		})
		return nil
	}
	var in struct {
		Action, Name string
		Wizard       wizardRequest
		ID           *uuid.UUID
		Revision     int64
		Settings     profile.Settings
		Scores       map[uuid.UUID]*int
	}
	if !limitedInput(w, r, &in, 256<<10) {
		return nil
	}
	if in.Action == "preview-wizard" || in.Action == "save-wizard" {
		return a.profileWizard(w, r, lib, formats, in.Wizard, in.Action == "save-wizard")
	}
	for id, v := range in.Scores {
		if _, ok := labels[id]; !ok || v != nil && (*v < -2147483648 || *v > 2147483647) {
			problem(w, 422, "Choose a format in this library and enter a 32-bit integer score.")
			return nil
		}
	}
	applyScores := func(p *profile.Profile) {
		for id, v := range in.Scores {
			p.SetScore(id, v)
		}
	}
	var err error
	var saved profile.Profile
	switch in.Action {
	case "default":
		err = a.profiles.SetLibraryDefault(ctx, lib, in.ID)
	case "create":
		p := profile.Profile{App: app, Origin: cf.User, Prefer: cf.User, Name: strings.TrimSpace(in.Name), Settings: in.Settings}
		applyScores(&p)
		saved, err = a.profiles.Create(ctx, p)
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
			applyScores(p)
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
