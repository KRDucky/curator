package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/rename"
)

// staging shows what an imported library will be, and applies it.
func (a *Application) staging(w http.ResponseWriter, r *http.Request) error {
	if r.Method == "POST" {
		return a.changeStaging(w, r)
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, q := r.Context(), r.URL.Query()
	at := func(name string) (int, bool) {
		if q.Get(name) == "" {
			return 0, true
		}
		n, err := strconv.Atoi(q.Get(name))
		return n, err == nil && n >= 0
	}
	root, err := uuid.Parse(q.Get("root"))
	offset, ok := at("offset")
	files, fine := at("fileOffset")
	show := q.Get("show")
	if show == "" {
		show = "all"
	}
	if err != nil || !ok || !fine || show != "all" && show != "needs" && show != "changes" {
		problem(w, 400, "Choose a root folder and a valid position.")
		return nil
	}
	const gone = "That folder or title is gone. Refresh the page."
	if q.Has("title") {
		title, err := uuid.Parse(q.Get("title"))
		if err != nil {
			problem(w, 400, "Choose a title.")
			return nil
		}
		list, more, err := a.Renames.StagedFiles(ctx, root, title, files)
		if errors.Is(err, rename.ErrNotFound) {
			problem(w, 404, gone)
			return nil
		}
		if err != nil {
			return err
		}
		writeJSON(w, 200, map[string]any{"files": list, "more": more})
		return nil
	}
	s, err := a.Renames.Staging(ctx, root, show, offset)
	if errors.Is(err, rename.ErrNotFound) {
		problem(w, 404, gone)
		return nil
	}
	if err != nil {
		return err
	}
	var out struct {
		rename.Staging
		Writable struct {
			OK      bool   `json:"ok"`
			Problem string `json:"problem"`
		} `json:"writable"`
	}
	out.Staging = s
	short, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	why, ok := probe(short, func() string { return rename.Writable(s.Path) })
	if !ok {
		why = "Curator can't tell now whether it may write to " + s.Path + "; try again"
	}
	out.Writable.OK, out.Writable.Problem = why == "", why
	writeJSON(w, 200, out)
	return nil
}

func (a *Application) changeStaging(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Action   string          `json:"action"`
		Root     uuid.UUID       `json:"root"`
		ID       uuid.UUID       `json:"id"` // what to stop or undo
		Revision string          `json:"revision"`
		Names    string          `json:"names"`
		Titles   json.RawMessage `json:"titles"` // "all", or IDs
	}
	if !limitedInput(w, r, &in, 4<<20) { // room for the IDs of a large library
		return nil
	}
	if (in.Action == "stop" || in.Action == "undo") && in.ID == uuid.Nil {
		problem(w, 400, "Say which apply to "+in.Action+".")
		return nil
	}
	ctx := r.Context()
	var id uuid.UUID
	var err error
	switch in.Action {
	case "preview":
		id, err = a.Renames.PreviewStaged(ctx, in.Root)
	case "apply":
		c := rename.Choice{Root: in.Root, Revision: in.Revision, Names: in.Names}
		if string(in.Titles) == `"all"` {
			c.All = true
		} else if json.Unmarshal(in.Titles, &c.Titles) != nil || len(c.Titles) == 0 {
			problem(w, 400, "Choose the titles to apply.")
			return nil
		}
		if in.Names != "rename" && in.Names != "keep" {
			problem(w, 400, "Choose whether to rename the files or keep their names.")
			return nil
		}
		id, err = a.Renames.ApplyStaged(ctx, c)
	case "stop":
		err = a.Renames.StopStaged(ctx, in.Root, in.ID)
	case "undo":
		id, err = a.Renames.UndoStaged(ctx, in.Root, in.ID)
	default:
		problem(w, 400, "Check the submitted fields.")
		return nil
	}
	var refused *decision.Refused
	var no *rename.NotWritable
	switch {
	case errors.As(err, &no):
		problem(w, 422, no.Problem+".")
		return nil
	case errors.As(err, &refused):
		problem(w, 409, refused.Reason+".")
		return nil
	case errors.Is(err, rename.ErrNotFound):
		problem(w, 404, "There is nothing to do that with any more. Refresh the page.")
		return nil
	case err != nil:
		return err
	}
	if in.Action == "stop" {
		writeJSON(w, 202, map[string]bool{"ok": true})
		return nil
	}
	writeJSON(w, 202, map[string]any{"id": id})
	return nil
}
