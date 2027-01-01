package server

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/naming"
	"github.com/KRDucky/curator/internal/rename"
)

// formatFields are a library's formats in the order they're shown. Their IDs
// are the keys of rename.Settings.Check.
var formatFields = []struct {
	id, label string
	series    bool // movies don't have it
	in        func(*rename.Settings) *string
}{
	{"folder", "Title folder", false, func(s *rename.Settings) *string { return &s.Folder }},
	{"season", "Season folder", true, func(s *rename.Settings) *string { return &s.Season }},
	{"specials", "Specials folder", true, func(s *rename.Settings) *string { return &s.Specials }},
	{"file", "File name", false, func(s *rename.Settings) *string { return &s.File }},
}

func namingFields(l metadata.Library, s rename.Settings, each func(id, label, value string)) {
	for _, f := range formatFields {
		if !f.series || l.Kind() == metadata.Series {
			each(f.id, f.label, *f.in(&s))
		}
	}
}

func (a *Application) naming(w http.ResponseWriter, r *http.Request) error {
	l := metadata.Library(r.URL.Query().Get("library"))
	if !slices.Contains(metadata.Libraries, l) {
		problem(w, 400, "Choose a library.")
		return nil
	}
	if r.Method == "POST" {
		return a.changeNaming(w, r, l)
	}
	ctx := r.Context()
	if q := r.URL.Query(); q.Get("id") != "" {
		id, err := uuid.Parse(q.Get("id"))
		offset := 0
		if at := q.Get("offset"); at != "" && err == nil {
			offset, err = strconv.Atoi(at)
		}
		if err != nil || offset < 0 {
			problem(w, 400, "Invalid report position.")
			return nil
		}
		report, err := a.Renames.Report(ctx, l, id, offset)
		if errors.Is(err, rename.ErrNotFound) {
			problem(w, 404, "That preview is gone. Preview the existing files again.")
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, 200, report)
		return nil
	}
	now, err := rename.ReadSettings(ctx, a.db, l)
	if err != nil {
		return err
	}
	type field struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Value string `json:"value"`
	}
	type preset struct {
		Name    string            `json:"name"`
		Formats map[string]string `json:"formats"`
	}
	type token struct {
		Token       string `json:"token"`
		Description string `json:"description"`
	}
	var out struct {
		Fields  []field  `json:"fields"`
		Presets []preset `json:"presets"`
		Tokens  []token  `json:"tokens"`
	}
	namingFields(l, now, func(id, label, value string) { out.Fields = append(out.Fields, field{id, label, value}) })
	for _, p := range naming.Presets(l) {
		formats := map[string]string{}
		namingFields(l, rename.Settings{Folder: p.Folder, Season: p.Season, Specials: p.Specials, File: p.File}, func(id, _, value string) { formats[id] = value })
		out.Presets = append(out.Presets, preset{p.Name, formats})
	}
	for _, t := range naming.Tokens(l.Kind() == metadata.Movie) {
		out.Tokens = append(out.Tokens, token{t.Token, t.Description})
	}
	writeJSON(w, 200, out)
	return nil
}

// changeNaming checks and saves formats, and has existing files renamed. Only
// "rename" and "undo" ever touch the disk.
func (a *Application) changeNaming(w http.ResponseWriter, r *http.Request, l metadata.Library) error {
	var in struct {
		Action   string            `json:"action"`
		Formats  map[string]string `json:"formats"`
		Revision string            `json:"revision"`
		Titles   string            `json:"titles"`
		ID       uuid.UUID         `json:"id"`
	}
	if !limitedInput(w, r, &in, 32<<10) {
		return nil
	}
	ctx := r.Context()
	var id uuid.UUID
	var err error
	if in.Action == "undo" {
		id, err = in.ID, a.Renames.Undo(ctx, l, in.ID)
	} else {
		var set rename.Settings
		for _, f := range formatFields {
			*f.in(&set) = in.Formats[f.id]
			delete(in.Formats, f.id)
		}
		if len(in.Formats) > 0 {
			problem(w, 400, "Check the submitted fields.")
			return nil
		}
		if errs := set.Check(l); len(errs) > 0 {
			writeJSON(w, 200, map[string]any{"errors": errs})
			return nil
		}
		switch in.Action {
		case "preview", "save":
			sample, err := set.Sample(l)
			if err != nil {
				writeJSON(w, 200, map[string]any{"errors": []string{err.Error()}})
				return nil
			}
			if in.Action == "save" {
				if err := rename.SaveSettings(ctx, a.db, l, set); err != nil {
					return err
				}
			}
			writeJSON(w, 200, map[string]any{"preview": sample})
			return nil
		case "impact":
			id, err = a.Renames.Preview(ctx, l, set)
		case "rename":
			if in.Titles != "all" {
				problem(w, 400, "Curator renames all titles of a preview.")
				return nil
			}
			id, err = a.Renames.Apply(ctx, l, set, in.Revision)
		default:
			problem(w, 400, "Check the submitted fields.")
			return nil
		}
	}
	var refused *decision.Refused
	switch {
	case errors.As(err, &refused):
		problem(w, 409, refused.Reason+".")
		return nil
	case errors.Is(err, rename.ErrNotFound):
		problem(w, 404, "That rename can't be undone any more.")
		return nil
	case err != nil:
		return err
	}
	writeJSON(w, 202, map[string]any{"id": id})
	return nil
}
