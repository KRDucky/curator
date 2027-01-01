package server

import (
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/parser/language"
	"github.com/KRDucky/curator/internal/parser/quality"
	"github.com/KRDucky/curator/internal/search"
	"github.com/google/uuid"
)

// List only fields used by the browser. Indexer links and GUIDs can carry
// credentials, including in the URL of an indexer's release page.
func offerRow(o search.Offer) map[string]any {
	d := o.Decision
	allowed := true
	for _, c := range d.Checks {
		if (c.Outcome == decision.Failed || c.Outcome == decision.Undecided) && !c.Kind.Overridable() {
			allowed = false
		}
	}
	return map[string]any{"id": o.ID, "name": d.Release.Name, "quality": qualityName(d.Release.Quality), "protocol": d.Release.Protocol,
		"indexer": d.Release.Indexer, "size": d.Release.Size, "seeders": o.Seeders, "published": d.Release.Published,
		"allowed": allowed, "match": d.Identity.Name, "verified": d.Identity.Verified,
		"result": map[string]any{"verdict": d.Verdict, "score": d.Score, "reason": d.Reason, "checks": d.Checks},
		"low":    d.ScoreLow, "high": d.ScoreHigh, "formats": formatRows(d.Formats),
		"numbers": d.Release.Numbers, "group": d.Release.Group, "edition": d.Release.Edition, "version": d.Release.Version,
		"languages": languageNames(d.Release.Languages), "pack": d.Coverage != nil && d.Coverage.Pack,
		"profile": map[string]any{"name": d.Profile.Name, "min": d.Profile.Settings.MinScore}, "files": fileRows(d.Files), "notes": d.Notes,
		"decision": d.ID, "title": d.TitleID}
}

// formatRows are the formats that matched, or may have, with their points.
func formatRows(formats []decision.FormatScore) []map[string]any {
	out := []map[string]any{}
	for _, f := range formats {
		if f.Outcome == customformat.NotMet {
			continue
		}
		why := f.NotCountedReason
		if why == "" {
			why = f.Reason
		}
		out = append(out, map[string]any{"name": f.Name, "score": f.Score, "counted": f.Counted, "undecided": f.Outcome == customformat.Undecided, "why": why})
	}
	return out
}

// fileRows are the files a release was compared with, by name only.
func fileRows(files []decision.FileTrace) []map[string]any {
	out := []map[string]any{}
	for _, f := range files {
		out = append(out, map[string]any{"id": f.ID, "name": path.Base(f.Path), "quality": qualityName(f.Quality), "size": f.Size,
			"score": f.Score, "ignored": f.Ignored, "notes": f.Notes, "formats": formatRows(f.Formats)})
	}
	return out
}

func qualityName(key string) string {
	if q, ok := quality.ByKey(key); ok {
		return q.Name()
	}
	return key
}

func languageNames(keys []string) []string {
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = key
		if l, ok := language.ByKey(key); ok {
			out[i] = l.Name
		}
	}
	return out
}

type downloadRow struct {
	CanRetry, InLibrary                                          bool
	CanRemove                                                    bool
	TitleID                                                      *uuid.UUID
	ClientState, Note                                            string
	Remaining                                                    int64
	ImportNow                                                    bool
	ID                                                           uuid.UUID
	Title, ReleaseName, Protocol, Indexer, Client, State, Reason string
	Size                                                         int64
	UpdatedAt                                                    time.Time
}

func (a *Application) searches(w http.ResponseWriter, r *http.Request) error {
	svc := a.Searches
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	store := svc.Store()
	fail := func(err error) error {
		var refused *decision.Refused
		var clientErr *downloadclient.Error
		if staged(w, err) {
			return nil
		}
		switch {
		case errors.As(err, &clientErr):
			problem(w, 422, clientErr.Reason)
		case errors.As(err, &refused):
			problem(w, 422, refused.Reason)
		case errors.Is(err, search.ErrNotFound), errors.Is(err, decision.ErrNotFound), errors.Is(err, library.ErrNoTitle):
			problem(w, 404, "No longer available. Refresh the title or search again.")
		default:
			return err
		}
		return nil
	}
	if r.Method != "POST" {
		if raw := r.URL.Query().Get("id"); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil || id == uuid.Nil {
				problem(w, 400, "Choose a search.")
				return nil
			}
			run, err := store.Get(ctx, id)
			if err != nil {
				return fail(err)
			}
			var offers []map[string]any
			if run.State == search.Done && run.Trigger == search.Choose {
				rows, err := store.Offers(ctx, id)
				if err != nil {
					return fail(err)
				}
				for _, o := range rows {
					offers = append(offers, offerRow(o))
				}
			}
			writeJSON(w, 200, map[string]any{"search": run, "offers": offers})
			return nil
		}
		var recent []struct {
			ID, TitleID       uuid.UUID
			Name, Kind, State string
			CreatedAt         time.Time
			Season            *int
			Want              []uuid.UUID `bun:"want,type:jsonb"`
		}
		err := a.db.Bun.NewRaw(`SELECT s.id,s.title_id,t.name,t.kind,s.state,s.created_at,s.season,s.want FROM searches s JOIN titles t ON t.id=s.title_id ORDER BY s.id DESC LIMIT 40`).Scan(ctx, &recent)
		if err != nil {
			return err
		}
		on, err := store.Automatic(ctx)
		if err != nil {
			return err
		}
		var rows []downloadRow
		params := r.URL.Query()
		q := a.db.Bun.NewSelect().Table("downloads").ColumnExpr("id, title_id, (client_id IS NOT NULL AND item_id <> '') AS can_remove, (path <> '' AND client_state <> 'blocked') AS can_retry, in_library, client_state, remaining, note, import_now, title_name AS title, release_name, protocol, indexer, client, state, reason, size, updated_at").Order("id DESC").Limit(51)
		if raw := params.Get("before"); raw != "" {
			cursor, err := uuid.Parse(raw)
			if err != nil {
				problem(w, 400, "Invalid download position.")
				return nil
			}
			q = q.Where("id < ?", cursor)
		}
		switch params.Get("group") {
		case "active":
			q = q.Where("state NOT IN ('failed','removed','imported')")
		case "attention":
			q = q.Where("state IN ('failed','unclear','blocked')")
		case "finished":
			q = q.Where("state IN ('removed','imported')")
		case "":
		default:
			problem(w, 400, "Choose a download status.")
			return nil
		}
		if term := strings.TrimSpace(params.Get("filter")); term != "" {
			if len(term) > 1024 {
				problem(w, 400, "Use a shorter filter.")
				return nil
			}
			q = q.Where("strpos(lower(concat_ws(' ',title_name,release_name,client,state,indexer)),lower(?)) > 0", term)
		}
		if err := q.Scan(ctx, &rows); err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"recent": recent, "downloads": rows[:min(len(rows), 50)], "more": len(rows) > 50, "automatic": on})
		return nil
	}
	var in struct {
		Files, NeverAgain            bool
		Action, Reason, ConfirmTitle string
		Title, Offer, Download       uuid.UUID
		Episodes                     []uuid.UUID
		Season                       *int
		Enabled                      *bool
	}
	if !input(w, r, &in) {
		return nil
	}
	var err error
	switch {
	case in.Action == "choose" || in.Action == "download":
		if in.Title == uuid.Nil || len(in.Episodes) > 100 || in.Season != nil && (*in.Season < 0 || *in.Season > 10000 || len(in.Episodes) > 0) {
			problem(w, 400, "Choose a title, season or episode.")
			return nil
		}
		id, err := svc.Start(ctx, search.Ask{Title: in.Title, Season: in.Season, Episodes: in.Episodes, Choose: in.Action == "choose"})
		if err != nil {
			return fail(err)
		}
		writeJSON(w, 202, map[string]any{"id": id})
		return nil
	case in.Action == "take" && in.Offer != uuid.Nil && len(in.Reason) <= 1024:
		d, err := svc.Take(ctx, in.Offer, strings.TrimSpace(in.Reason))
		if err != nil {
			return fail(err)
		}
		writeJSON(w, 200, map[string]string{"message": string(d.State) + " · " + d.Client + " " + d.Reason})
		return nil
	case in.Action == "remove" && in.Download != uuid.Nil && a.Importer != nil:
		if in.Files {
			d, err := store.Download(ctx, in.Download)
			if err != nil {
				return fail(err)
			}
			if in.ConfirmTitle == "" || in.ConfirmTitle != d.Title {
				problem(w, 400, "Type the title to confirm file deletion.")
				return nil
			}
		}
		err = a.Importer.Remove(ctx, in.Download, importer.RemoveOptions{Files: in.Files, NeverAgain: in.NeverAgain})
	case in.Action == "retry" && in.Download != uuid.Nil && a.Importer != nil:
		err = a.Importer.Retry(ctx, in.Download)
	case in.Action == "importNow" && in.Download != uuid.Nil && a.Importer != nil:
		err = a.Importer.ImportNow(ctx, in.Download)
	case in.Action == "forget" && in.Download != uuid.Nil:
		err = store.Forget(ctx, in.Download)
	case in.Action == "automatic" && in.Enabled != nil:
		err = store.SetAutomatic(ctx, *in.Enabled)
	default:
		problem(w, 400, "Check the requested action and its settings.")
		return nil
	}
	if err != nil {
		return fail(err)
	}
	writeJSON(w, 200, struct{}{})
	return nil
}
