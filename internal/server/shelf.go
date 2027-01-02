package server

import (
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// shelf gives what the shelf shows beside the names of one page of titles.
func (a *Application) shelf(w http.ResponseWriter, r *http.Request) error {
	const page = 60
	asked := r.URL.Query()["id"]
	if len(asked) > page {
		problem(w, 400, "Ask for up to 60 titles.")
		return nil
	}
	ids := make([]uuid.UUID, 0, len(asked))
	for _, v := range asked {
		id, err := uuid.Parse(v)
		if err != nil {
			problem(w, 400, "Invalid title.")
			return nil
		}
		ids = append(ids, id)
	}
	rows, err := a.lib.Store().Shelf(r.Context(), ids)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"titles": rows})
	return nil
}

// letters says where each first letter begins, with the filters of the list.
func (a *Application) letters(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	if !slices.Contains([]string{"", "empty", "present", "missing", "source"}, q.Get("files")) || len(q.Get("search")) > 512 ||
		strings.ContainsAny(q.Get("search")+q.Get("library")+q.Get("tracked"), "\x00") {
		problem(w, 400, "Invalid search.")
		return nil
	}
	rows, err := a.lib.Store().Letters(r.Context(), q.Get("library"), q.Get("search"), q.Get("tracked"), q.Get("files"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"letters": rows})
	return nil
}
