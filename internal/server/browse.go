package server

import (
	"errors"
	"io/fs"
	"net/http"

	"github.com/KRDucky/curator/internal/browse"
)

func browsePaths(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Path, Filter string
		Offset       int
		Files        bool
	}
	if !input(w, r, &in) {
		return nil
	}
	if in.Path == "" {
		writeJSON(w, 200, map[string]any{"Roots": browse.Roots()})
		return nil
	}
	p, err := browse.List(r.Context(), in.Path, in.Filter, in.Offset, in.Files)
	switch {
	case errors.Is(err, browse.ErrOutside):
		problem(w, 403, "Choose a container path under CURATOR_BROWSE_ROOTS.")
	case errors.Is(err, fs.ErrPermission):
		problem(w, 403, "Permission denied. Check the mount permissions for PUID and PGID.")
	case err != nil:
		problem(w, 400, "Folder unavailable. Check the container mount and path. Symbolic links cannot be opened.")
	default:
		writeJSON(w, 200, p)
	}
	return nil
}
