package server

import (
	"context"
	"net/http"
	"slices"
	"time"

	dc "github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
)

type libraryCheck struct {
	Library                                                  metadata.Library
	Titles, Tracked, WithoutProfile, Empty, Present, Missing int
	Unmatched                                                int
	Interactive, Automatic                                   []profile.Protocol `bun:"-"`
}

// cutover is a read-only inventory. Do not poll external services, walk
// media trees or enqueue work while someone is inspecting an installation.
func (a *Application) cutover(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var rows []libraryCheck
	err := a.db.Bun.NewRaw(`WITH counts AS (
 SELECT title_id,count(*) FILTER(WHERE missing_since IS NULL) AS present,
 count(*) FILTER(WHERE missing_since IS NOT NULL) AS missing FROM media_files GROUP BY title_id)
 SELECT t.library,count(*) AS titles,count(*) FILTER(WHERE t.tracked) AS tracked,
 count(*) FILTER(WHERE t.tracked AND tp.profile_id IS NULL AND lp.profile_id IS NULL) AS without_profile,
 count(*) FILTER(WHERE coalesce(c.present,0)=0) AS empty,
 coalesce(sum(c.present),0)::bigint AS present, coalesce(sum(c.missing),0)::bigint AS missing,
 (SELECT count(*) FROM unmatched u WHERE u.library=t.library) AS unmatched
 FROM titles t LEFT JOIN counts c ON c.title_id=t.id
 LEFT JOIN title_profiles tp ON tp.title_id=t.id LEFT JOIN library_profiles lp ON lp.library=t.library
 GROUP BY t.library ORDER BY t.library`).Scan(ctx, &rows)
	if err != nil {
		return err
	}
	clients, err := a.Clients.Store().List(ctx)
	if err != nil {
		return err
	}
	for i, row := range rows {
		for _, use := range []indexer.Use{indexer.ForAutomatic, indexer.ForInteractive} {
			feeds, err := a.Indexers.Store().For(ctx, row.Library, use)
			if err != nil {
				return err
			}
			dst := &rows[i].Interactive
			if use == indexer.ForAutomatic {
				dst = &rows[i].Automatic
			}
			for _, feed := range feeds {
				for _, client := range clients {
					if len(client.Settings.Mappings) > 0 && client.Status == dc.Healthy && client.Kind.Protocol() == feed.Protocol && client.Settings.Categories[row.Library] != "" && !slices.Contains(*dst, feed.Protocol) {
						*dst = append(*dst, feed.Protocol)
					}
				}
			}
		}
	}
	store := library.NewStore(a.db)
	total, err := store.UnmatchedCount(ctx)
	if err != nil {
		return err
	}
	roots, err := store.RootFolders(ctx)
	if err != nil {
		return err
	}
	on, err := search.NewStore(a.db, a.Keys).Automatic(ctx)
	if err != nil {
		return err
	}
	var active int
	if err := a.db.Bun.NewRaw("SELECT count(*) FROM downloads WHERE state NOT IN ('removed','failed','imported')").Scan(ctx, &active); err != nil {
		return err
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	issues := rootIssues(checkCtx, roots, rootIssue)
	writeJSON(w, 200, map[string]any{"libraries": rows, "unmatched": total, "issues": issues, "roots": len(roots), "automatic": on, "active": active})
	return nil
}

// Leave room for an interactive mount check. One stalled share should not
// use up the deadline for every other root.
func rootIssues(ctx context.Context, roots []library.RootFolder, check func(string) string) map[string]string {
	type result struct{ path, reason string }
	paths := make(chan string, len(roots))
	results := make(chan result, len(roots))
	for _, root := range roots {
		paths <- root.Path
	}
	close(paths)
	for range min(3, len(roots)) {
		go func() {
			for path := range paths {
				reason, ok := probe(ctx, func() string { return check(path) })
				if !ok {
					reason = "Folder check busy or timed out."
				}
				results <- result{path, reason}
			}
		}()
	}
	issues := map[string]string{}
	for range roots {
		r := <-results
		if r.reason != "" {
			issues[r.path] = r.reason
		}
	}
	return issues
}
