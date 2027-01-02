package server

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/library"
)

// folderImport lists what a root folder holds and imports what the user chose.
func (a *Application) folderImport(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if r.Method != "POST" {
		q := r.URL.Query()
		root, err := uuid.Parse(q.Get("root"))
		offset, e := strconv.Atoi(q.Get("offset"))
		if err != nil || (e != nil && q.Get("offset") != "") || offset < 0 || offset > 10000000 {
			problem(w, 400, "Choose a root folder and a valid position.")
			return nil
		}
		page, err := a.lib.Store().FolderScan(ctx, root, offset)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, page)
		return nil
	}
	var in struct {
		Action string                 `json:"action"`
		Root   uuid.UUID              `json:"root"`
		Scan   uuid.UUID              `json:"scan"`
		Rows   []library.FolderChoice `json:"rows"`
	}
	if !limitedInput(w, r, &in, 8<<20) { // room for every folder of a large library
		return nil
	}
	var result any = map[string]bool{"ok": true}
	var err error
	switch in.Action {
	case "look":
		result, err = a.lib.LookInFolder(ctx, in.Root)
	case "import":
		err = a.lib.ImportFolders(ctx, in.Scan, in.Rows)
	default:
		problem(w, 400, "Choose look or import.")
		return nil
	}
	if staged(w, err) {
		return nil
	}
	if refusal, ok := library.IsRefused(err); ok {
		problem(w, 409, refusal.Reason+".")
		return nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 202, result)
	return nil
}
