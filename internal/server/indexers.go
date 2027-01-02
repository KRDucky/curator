package server

import (
	"errors"
	"github.com/KRDucky/curator/internal/secrets"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/profile"
)

// Only project fields the browser can display. A feed URL, download link,
// provider response and API key must never be serialized into the list.
type feedRow struct {
	ID              uuid.UUID
	Name            string
	Protocol        profile.Protocol
	Synced          bool
	Prowlarr        string
	Status          indexer.Status
	Reason          string
	Requests, Grabs int
	Settings        indexer.Settings
}

type managerRow struct {
	ID                 uuid.UUID
	Name, Host, Reason string
}

func (a *Application) indexers(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	service := a.Indexers
	store := service.Store()
	if r.Method == "GET" || r.Method == "HEAD" {
		sources, err := store.Sources(ctx)
		if err != nil {
			return err
		}
		var managers []managerRow
		for _, src := range sources {
			u, err := url.Parse(src.URL)
			if err != nil {
				continue
			}
			managers = append(managers, managerRow{src.ID, src.Kind.Name(), u.Host, src.CheckError})
		}
		feeds, err := store.List(ctx)
		if err != nil {
			return err
		}
		var pushed []struct {
			IndexerID uuid.UUID
			App       string
		}
		if err := a.db.Bun.NewRaw("SELECT indexer_id,app FROM prowlarr_feeds").Scan(ctx, &pushed); err != nil {
			return err
		}
		apps := map[uuid.UUID]string{}
		for _, f := range pushed {
			apps[f.IndexerID] = f.App
		}
		rows := make([]feedRow, 0, len(feeds))
		for _, f := range feeds {
			rows = append(rows, feedRow{f.ID, f.Name, f.Protocol, f.SourceID != nil, apps[f.ID], f.Status, f.Reason, f.Requests, f.Grabs, f.Settings})
		}
		writeJSON(w, 200, map[string]any{"managers": managers, "feeds": rows, "defaults": indexer.DefaultSettings()})
		return nil
	}
	var in struct {
		Action, Name, URL, Key string
		ID                     uuid.UUID
		Protocol               profile.Protocol
		Manager                indexer.SourceKind
		Settings               indexer.Settings
	}
	if !input(w, r, &in) {
		return nil
	}
	if len(in.Key) > secrets.MaxValueLength || strings.IndexFunc(in.Key, unicode.IsControl) >= 0 {
		problem(w, 422, "Enter a key without control characters, up to 4096 bytes.")
		return nil
	}
	var err error
	var msg string
	switch in.Action {
	case "create", "test":
		u, e := url.Parse(in.URL)
		if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(in.Name) == "" || (in.Protocol != profile.Usenet && in.Protocol != profile.Torrent) {
			problem(w, 422, "Enter a feed name and full endpoint without credentials or query parameters.")
			return nil
		}
		caps, e := service.Test(ctx, indexer.Feed{Name: in.Name, Protocol: in.Protocol, URL: in.URL, Key: in.Key})
		if e != nil {
			err = e
			break
		}
		msg = "Connection successful."
		if in.Action == "create" {
			_, err = store.Create(ctx, indexer.New{Name: in.Name, Protocol: in.Protocol, URL: in.URL, Key: in.Key, Settings: in.Settings, Caps: &caps})
			msg = "Indexer added."
		}
	case "manager":
		src, e := store.CreateSource(ctx, indexer.NewSource{Kind: in.Manager, URL: in.URL, Key: in.Key})
		if e != nil {
			err = e
			break
		}
		_, err = service.Sync(ctx, src.ID)
		if err != nil {
			var failure *indexer.Error
			if !errors.As(err, &failure) {
				return err
			}
			problem(w, 422, "Manager saved. "+failure.Reason)
			return nil
		}
		msg = "Manager synced."
	case "sync":
		if in.Key != "" {
			if err = store.SetSourceKey(ctx, in.ID, in.Key); err != nil {
				break
			}
		}
		_, err = service.Sync(ctx, in.ID)
		msg = "Manager synced."
	case "delete":
		err = store.Delete(ctx, in.ID)
	case "disconnect":
		err = store.DeleteSource(ctx, in.ID)
	case "pause", "resume":
		err = store.SetPaused(ctx, in.ID, in.Action == "pause")
	case "retry":
		err = store.RetryNow(ctx, in.ID)
	case "prefer":
		err = store.UseThisCopy(ctx, in.ID)
	case "update":
		c := indexer.Change{Settings: in.Settings}
		if in.Key != "" {
			c.Key = &in.Key
		}
		err = store.Update(ctx, in.ID, c)
	default:
		problem(w, 400, "Unknown indexer action.")
		return nil
	}
	if err != nil {
		var failure *indexer.Error
		var refused *indexer.InputError
		if errors.As(err, &refused) {
			problem(w, 422, refused.Reason)
		} else if errors.As(err, &failure) {
			problem(w, 422, failure.Reason)
		} else if errors.Is(err, indexer.ErrNotFound) {
			problem(w, 404, "This indexer no longer exists.")
		} else {
			return err
		}
		return nil
	}
	if msg == "" {
		msg = "Saved"
	}
	writeJSON(w, 200, map[string]string{"message": msg})
	return nil
}
