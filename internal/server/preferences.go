package server

import (
	"net/http"

	"github.com/KRDucky/curator/internal/browse"
	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/logging"
	"github.com/KRDucky/curator/internal/preferences"
)

func (a *Application) preferences(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	guides := guide.NewStore(a.db)
	if r.Method == "POST" {
		var in struct {
			Display *preferences.Patch
			Guide   customformat.Origin
			Log     string
		}
		if !input(w, r, &in) {
			return nil
		}
		switch {
		case in.Display != nil && in.Display.Valid() && in.Guide == "" && in.Log == "":
			if err := in.Display.Save(ctx, a.db); err != nil {
				return err
			}
		case in.Display == nil && in.Guide.IsGuide() && in.Log == "":
			if err := guides.SetDefault(ctx, in.Guide); err != nil {
				return err
			}
		case in.Display == nil && in.Guide == "" && logging.Valid(in.Log):
			if a.LogFormat.Fixed() {
				problem(w, 422, "CURATOR_LOG_FORMAT sets the log format. Remove it from the compose file to change it here.")
				return nil
			}
			if err := preferences.SetLogFormat(ctx, a.db, in.Log); err != nil {
				return err
			}
			a.LogFormat.Set(in.Log)
		default:
			problem(w, 400, "Check the time zone, date format, library, guide or log format.")
			return nil
		}
	}
	p, err := preferences.Read(ctx, a.db)
	if err != nil {
		return err
	}
	g, _, err := guides.Default(ctx)
	if err != nil {
		return err
	}
	from := "settings"
	if a.LogFormat.Fixed() {
		from = "environment"
	}
	writeJSON(w, 200, map[string]any{"display": p, "guide": g, "log": a.LogFormat.String(), "logFrom": from, "roots": browse.Roots(), "proxyCount": len(a.TrustedProxies)})
	return nil
}
