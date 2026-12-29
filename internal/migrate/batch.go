package migrate

import (
	"context"
	"errors"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/google/uuid"
)

type Batch struct {
	Source  Source
	Entries []Entry
	Catalog Profiles
}

type Summary struct {
	Review  int
	History HistoryResult
}

func Prepare(ctx context.Context, source Source, apiKey string) (Batch, error) {
	var b Batch
	b.Source = source
	if source.ImportHistory && source.App == "scryer" {
		return b, errors.New("history from Scryer is unavailable")
	}
	entries, err := Inventory(ctx, source, apiKey)
	if err != nil {
		return b, err
	}
	if err := Plan(source, entries); err != nil {
		return b, err
	}
	// Plan the entire inventory first so another row claiming this folder
	// still blocks the import, even when only one title was selected.
	if source.OnlyPath != "" {
		selected := -1
		for i, e := range entries {
			if e.SourcePath != source.OnlyPath {
				continue
			}
			if selected != -1 {
				return b, errors.New("more than one title uses the selected source path")
			}
			selected = i
		}
		if selected < 0 {
			return b, errors.New("selected title no longer found, preview the full library again")
		}
		entries = []Entry{entries[selected]}
	}
	if source.ImportProfiles {
		b.Catalog, err = ReadProfiles(ctx, source, apiKey)
		if err != nil {
			return b, err
		}
		for i, e := range entries {
			if _, found := b.Catalog.Profiles[e.Profile]; !found && e.Problem == "" {
				entries[i].Problem = "missing source quality profile " + e.Profile
			}
		}
	}
	b.Entries = entries
	return b, nil
}

// Run emits a result for each title. A nil database selects a read-only preview.
func (b Batch) Run(ctx context.Context, apiKey string, database *db.DB, lib *library.Service, meta library.Metadata, emit func(Outcome) error) (Summary, error) {
	return b.resume(ctx, apiKey, database, lib, meta, nil, emit)
}

func (b Batch) resume(ctx context.Context, apiKey string, database *db.DB, lib *library.Service, meta library.Metadata, saved []Outcome, emit func(Outcome) error) (Summary, error) {
	var summary Summary
	source, entries, catalog := b.Source, b.Entries, b.Catalog
	apply := database != nil
	titles := map[int]uuid.UUID{}
	var profiles *profile.Store
	var ids map[string]uuid.UUID
	var err error
	if apply && source.ImportProfiles {
		ids, err = catalog.Save(ctx, database)
		if err != nil {
			return summary, err
		}
		profiles = profile.NewStore(database, nil)
	}

	for _, out := range saved {
		if out.Problem != "" {
			summary.Review++
		}
		if out.TitleID != uuid.Nil {
			titles[out.SourceID] = out.TitleID
		}
	}
	if len(saved) > len(entries) {
		return summary, errors.New("invalid saved position")
	}
	for _, e := range entries[len(saved):] {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		if apply && source.App == "sonarr" && e.Problem == "" {
			source.ReadMonitoring(ctx, apiKey, &e)
		}
		out := Outcome{Entry: e, Status: "ready"}
		if e.Problem != "" {
			out.Status = "review"
		} else if apply {
			out = Apply(ctx, lib, meta, e)
			if out.TitleID != uuid.Nil {
				titles[e.SourceID] = out.TitleID
			}
			if profiles != nil && out.TitleID != uuid.Nil && !out.Added {
				current, by, err := profiles.ForTitle(ctx, out.TitleID)
				if err != nil || by != profile.ByTitle || current.ID != ids[e.Profile] {
					out.Problem += " existing profile differs from source or could not be read"
				}
			}
			if profiles != nil && out.Added {
				id := ids[e.Profile]
				if err := profiles.AssignTitles(ctx, []uuid.UUID{out.TitleID}, &id); err != nil {
					out.Problem += " profile assignment failed: " + err.Error()
				}
			}
		}
		if out.Problem != "" {
			summary.Review++
		}
		if err := emit(out); err != nil {
			return summary, err
		}
	}
	if source.ImportHistory && apply {
		summary.History, err = source.History(ctx, database, apiKey, titles)
	}
	return summary, err
}
