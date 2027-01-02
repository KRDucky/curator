package server

import (
	"net/http"

	"github.com/KRDucky/curator/internal/connections"
	"github.com/google/uuid"
)

func (a *Application) connections(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if a.Keys == nil {
		problem(w, 503, "Configuration key unavailable.")
		return nil
	}
	store := connections.Store{DB: a.db, Keys: a.Keys}
	if r.Method == "POST" {
		var in struct {
			Action      string
			Title       uuid.UUID
			Approval    *connections.Membership
			ID          uuid.UUID
			Destination connections.Destination
			Enabled     bool
		}
		if !input(w, r, &in) {
			return nil
		}
		var err error
		switch in.Action {
		case "collection":
			membership, e := store.Membership(ctx, in.ID, in.Title, in.Approval)
			if e != nil {
				problem(w, 422, e.Error())
				return nil
			}
			writeJSON(w, 200, membership)
			return nil
		case "create":
			_, err = store.Add(ctx, in.Destination)
		case "test":
			err = store.Deliver(ctx, connections.Event{Connection: in.ID, Change: "Test"}, true)
		case "toggle", "remove":
			err = store.Update(ctx, in.ID, in.Action == "remove", in.Enabled)
		default:
			problem(w, 400, "Choose a connection action.")
			return nil
		}
		if err != nil {
			problem(w, 422, err.Error())
			return nil
		}
	}
	rows, err := store.List(ctx)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"connections": rows})
	return nil
}
