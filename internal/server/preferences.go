package server

import (
	"net/http"
	"os"

	"github.com/KRDucky/curator/internal/browse"
	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/guide"
	"github.com/KRDucky/curator/internal/preferences"
)

func (a *Application) preferences(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	guides := guide.NewStore(a.db)
	if r.Method == "POST" {
		var in struct {
			Display *preferences.Patch
			Guide   customformat.Origin
		}
		if !input(w, r, &in) {
			return nil
		}
		switch {
		case in.Display != nil && in.Display.Valid() && in.Guide == "":
			if err := in.Display.Save(ctx, a.db); err != nil {
				return err
			}
		case in.Display == nil && in.Guide.IsGuide():
			if err := guides.SetDefault(ctx, in.Guide); err != nil {
				return err
			}
		default:
			problem(w, 400, "Check the time zone, date format, library or guide.")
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
	format := os.Getenv("CURATOR_LOG_FORMAT")
	if format != "json" {
		format = "text"
	}
	writeJSON(w, 200, map[string]any{"display": p, "guide": g, "log": format, "roots": browse.Roots(), "proxyCount": len(a.TrustedProxies)})
	return nil
}
