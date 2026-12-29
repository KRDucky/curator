package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/KRDucky/curator/internal/library"
	"github.com/google/uuid"
)

// Network filesystems can block past a request deadline. Bound the number
// of filesystem probes still waiting inside a system call.
var probeSlots = make(chan struct{}, 4)

func probe[T any](ctx context.Context, fn func() T) (T, bool) {
	var zero T
	if ctx.Err() != nil {
		return zero, false
	}
	select {
	case probeSlots <- struct{}{}:
	case <-ctx.Done():
		return zero, false
	default:
		return zero, false
	}
	result := make(chan T, 1)
	go func() {
		value := fn()
		<-probeSlots
		result <- value
	}()
	select {
	case <-ctx.Done():
		return zero, false
	case r := <-result:
		return r, true
	}
}

func rootIssue(path string) string {
	st, err := os.Stat(path)
	if err != nil || !st.IsDir() {
		return "Cannot open folder"
	}
	f, err := os.Open(path)
	if err != nil {
		return "Cannot open folder"
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	switch err {
	case io.EOF:
		return "Empty folder. Check the mount."
	case nil:
		return ""
	default:
		return "Cannot list folder"
	}
}

type mountReport struct {
	Download, Media library.FolderCheck
	Hardlinks       bool
	Reason          string
}

func checkMounts(from, to string) mountReport {
	report := mountReport{Download: library.CheckFolder(from), Media: library.CheckFolder(to)}
	if report.Download.Writable && report.Media.Writable {
		report.Hardlinks, report.Reason = library.HardlinksWork(report.Download.Resolved, report.Media.Resolved)
	} else {
		report.Reason = "Both folders need to be writable for the hardlink test."
	}
	return report
}

// Only probe the saved local mapping and root explicitly selected by an
// administrator. Never accept a directory suggested by an external client.
func (a *Application) mountCheck(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Client, Root uuid.UUID
		Local        string
	}
	if !input(w, r, &in) {
		return nil
	}
	clients, err := a.Clients.Store().List(r.Context())
	if err != nil {
		return err
	}
	roots, err := library.NewStore(a.db).RootFolders(r.Context())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(roots, func(root library.RootFolder) bool { return root.ID == in.Root })
	var found bool
	for _, c := range clients {
		if c.ID == in.Client {
			for _, m := range c.Settings.Mappings {
				if m.Local == in.Local {
					found = true
					break
				}
			}
		}
	}
	if i < 0 || !found || in.Local == "" {
		problem(w, 422, "Choose a saved path mapping and a library root.")
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	report, ok := probe(ctx, func() mountReport { return checkMounts(in.Local, roots[i].Path) })
	if !ok {
		problem(w, 503, fmt.Sprintf("Mount check busy or timed out. Check %s and %s before trying again.", in.Local, roots[i].Path))
		return nil
	}
	writeJSON(w, 200, report)
	return nil
}
