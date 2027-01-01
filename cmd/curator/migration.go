package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/logging"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/migrate"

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
	apiKey := os.Getenv("CURATOR_MIGRATION_KEY")
	batch, err := migrate.Prepare(ctx, source, apiKey)
	if err != nil {
		return err
	}
	if source.ImportProfiles {
		fmt.Fprintf(stderr, "%d quality profiles, %d custom formats.\n", len(batch.Catalog.Profiles), len(batch.Catalog.Formats))
	}
	var database *db.DB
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
		log, _ := logging.New(stderr, cfg.LogFormat, true)
		meta, lib, _, _, err = metadataServices(ctx, d, keys, log)
		if err != nil {
			return err
		}
	}
	enc := json.NewEncoder(w)
	summary, err := batch.Run(ctx, apiKey, database, lib, meta, func(out migrate.Outcome) error { return enc.Encode(out) })
	if err != nil {
		return err
	}
	review := summary.Review
	fmt.Fprintf(stderr, "%d titles, %d need review.\n", len(batch.Entries), review)
	if source.ImportHistory && apply {
		stats := summary.History
		fmt.Fprintf(stderr, "History: %d read, %d added, %d skipped without a matching title.\n", stats.Read, stats.Added, stats.Skipped)
	}
	if apply && review > 0 {
		return errors.New("some titles or files need review, see the report")
	}
	return nil
}
