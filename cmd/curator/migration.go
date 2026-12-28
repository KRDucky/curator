package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/migrate"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/secrets"
)

func migrateLibrary(ctx context.Context, path string, apply bool, w, stderr io.Writer) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	var source migrate.Source
	if err := dec.Decode(&source); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("expected one source configuration")
	}
	if source.ImportHistory && source.App == "scryer" {
		return errors.New("history from Scryer is unavailable")
	}
	apiKey := os.Getenv("CURATOR_MIGRATION_KEY")
	entries, err := migrate.Inventory(ctx, source, apiKey)
	if err != nil {
		return err
	}
	if err := migrate.Plan(source, entries); err != nil {
		return err
	}
	var catalog migrate.Profiles
	var database *db.DB
	titles := map[int]uuid.UUID{}
	var profiles *profile.Store
	var ids map[string]uuid.UUID
	if source.ImportProfiles {
		catalog, err = migrate.ReadProfiles(ctx, source, os.Getenv("CURATOR_MIGRATION_KEY"))
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "%d quality profiles, %d custom formats.\n", len(catalog.Profiles), len(catalog.Formats))
		for i, e := range entries {
			if _, found := catalog.Profiles[e.Profile]; !found && e.Problem == "" {
				entries[i].Problem = "missing source quality profile " + e.Profile
			}
		}
	}
	var lib *library.Service
	var meta *metadata.Service
	if apply {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		d, err := db.Open(ctx, cfg.Database)
		if err != nil {
			return err
		}
		defer d.Close()
		database = d
		key, _, err := secrets.LoadKey(cfg.ConfigDir)
		if err != nil {
			return err
		}
		keys, err := secrets.New(d.Bun, key, cfg.SecretOverrides)
		if err != nil {
			return err
		}
		meta, lib, _, err = metadataServices(ctx, d, keys, newLogger(cfg.LogFormat, stderr))
		if err != nil {
			return err
		}
		if source.ImportProfiles {
			ids, err = catalog.Save(ctx, d)
			if err != nil {
				return err
			}
			profiles = profile.NewStore(d, nil)
		}
	}
	enc := json.NewEncoder(w)
	review := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if apply && source.App == "sonarr" && e.Problem == "" {
			e.Episodes, err = source.Episodes(ctx, apiKey, e.SourceID)
			if err != nil {
				e.Problem = err.Error()
			}
		}
		out := migrate.Outcome{Entry: e, Status: "ready"}
		if e.Problem != "" {
			out.Status = "review"
		} else if apply {
			out = migrate.Apply(ctx, lib, meta, e)
			if out.TitleID != uuid.Nil {
				titles[e.SourceID] = out.TitleID
			}
			if profiles != nil && out.TitleID != uuid.Nil && !out.Added {
				current, _, err := profiles.ForTitle(ctx, out.TitleID)
				if err != nil || current.ID != ids[e.Profile] {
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
			review++
		}
		if err := enc.Encode(out); err != nil {
			return err
		}
	}
	fmt.Fprintf(stderr, "%d titles, %d need review.\n", len(entries), review)
	if source.ImportHistory && apply {
		stats, err := source.History(ctx, database, apiKey, titles)
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "History: %d read, %d added, %d skipped without a matching title.\n", stats.Read, stats.Added, stats.Skipped)
	}
	if apply && review > 0 {
		return errors.New("some titles or files need review, see the report")
	}
	return nil
}
