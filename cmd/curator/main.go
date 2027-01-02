// Command curator runs the Curator media manager.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/config"
	"github.com/KRDucky/curator/internal/connections"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/health"
	"github.com/KRDucky/curator/internal/importer"
	"github.com/KRDucky/curator/internal/indexer"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/logging"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/anidb"
	"github.com/KRDucky/curator/internal/metadata/anilist"
	"github.com/KRDucky/curator/internal/metadata/animelists"
	"github.com/KRDucky/curator/internal/metadata/mappings"
	"github.com/KRDucky/curator/internal/metadata/tmdb"
	"github.com/KRDucky/curator/internal/metadata/tvdb"
	"github.com/KRDucky/curator/internal/preferences"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/rename"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/secrets"
	"github.com/KRDucky/curator/internal/server"
	"github.com/KRDucky/curator/web"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version = ""

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("curator", flag.ContinueOnError)
	fs.SetOutput(stderr)
	migration := fs.String("migrate-library", "", "preview a Sonarr, Radarr or Scryer library from a JSON config file")
	apply := fs.Bool("apply", false, "apply ready titles with -migrate-library")
	showVersion := fs.Bool("version", false, "print the version and exit")
	healthcheck := fs.Bool("healthcheck", false, "check the running server's /api/v1/health and exit 0 if healthy (used by the container HEALTHCHECK)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "curator", Version())
		return 0
	}

	if *migration != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := migrateLibrary(ctx, *migration, *apply, stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "migration:", err)
			return 1
		}
		return 0
	}
	if *apply {
		fmt.Fprintln(stderr, "-apply requires -migrate-library")
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "curator: invalid configuration:\n%v\n", err)
		return 1
	}
	if *healthcheck {
		return checkHealth(healthURL(cfg), stderr)
	}
	log, format := logging.New(stderr, cfg.LogFormat, cfg.LogFormatSet)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := serve(ctx, cfg, log, format, nil); err != nil {
		log.Error("curator stopped", "error", err)
		return 1
	}
	return 0
}

// serve opens and migrates the database, then runs the job runner and the
// HTTP server until ctx is cancelled. onListen, if set, is told the address
// the server listens on (tests use port 0).
//
// Shutdown order: stop accepting HTTP requests and job claims together, let
// in-flight requests and running jobs finish (each with its own timeout),
// and only then close the database both of them use.
func serve(ctx context.Context, cfg config.Config, log *slog.Logger, format *logging.Format, onListen func(net.Addr)) error {
	log.Info("starting curator", "version", Version(), "database", cfg.Database.Redacted())

	d, err := db.Open(ctx, cfg.Database)
	if err != nil {
		return err
	}
	defer func() {
		if err := d.Close(); err != nil {
			log.Warn("close database", "error", err)
		}
		log.Info("database closed")
	}()

	m, err := db.NewMigrator(d)
	if err != nil {
		return err
	}
	if err := m.Up(ctx, log); err != nil {
		return err
	}
	cur, err := m.Current(ctx)
	if err != nil {
		return err
	}
	log.Info("database ready", "schema_version", cur, "postgres", d.ServerVersion)

	if !format.Fixed() {
		saved, err := preferences.LogFormat(ctx, d)
		if err != nil {
			return err
		}
		if saved != "" {
			format.Set(saved)
		}
	}

	// The secret key is checked at startup so a broken config volume stops
	// Curator now, not the first time a provider key is needed.
	key, created, err := secrets.LoadKey(cfg.ConfigDir)
	if err != nil {
		return err
	}
	if created {
		log.Info("created a new secret key; back up the config volume with the database, or stored provider keys can't be read after a restore", "file", filepath.Join(cfg.ConfigDir, secrets.KeyFile))
	}
	keys, err := secrets.New(d.Bun, key, cfg.SecretOverrides)
	if err != nil {
		return err
	}
	if len(cfg.SecretOverrides) > 0 {
		log.Info("provider keys set by environment", "variables", cfg.SecretOverrides)
	}

	// Listen before starting any work, so a port that is already taken stops
	// startup with a clear message instead of after jobs have begun.
	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return fmt.Errorf("listen on %s: %w; another program uses this port: change CURATOR_PORT or the host side of the compose ports: mapping", cfg.Addr(), err)
	}
	if onListen != nil {
		onListen(ln.Addr())
	}

	runner := jobs.NewRunner(d, log, jobs.Config{})
	app, err := setupMetadata(ctx, d, keys, runner, log)
	if err != nil {
		return err
	}
	if err := setupGuideJobs(ctx, d, runner); err != nil {
		return err
	}
	if err := setupDecisionJobs(ctx, d, runner); err != nil {
		return err
	}
	if err := setupIndexerJobs(ctx, d, keys, runner, log); err != nil {
		return err
	}
	app.TrustedProxies = cfg.TrustedProxies
	app.LogFormat = format
	handler := server.Handler(server.Deps{App: app, Log: log, Health: health.NewChecker(d, m, Version()), UI: web.Handler()})

	// Either part failing stops the other; both are joined before the
	// deferred database close runs.
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Go(func() {
		defer cancel()
		errs[0] = runner.Run(rctx)
	})
	wg.Go(func() {
		defer cancel()
		errs[1] = server.Run(rctx, ln, handler, log)
	})

	<-rctx.Done()
	if ctx.Err() != nil {
		log.Info("shutting down")
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) {
		return c
	}
	return nil
}

// setupMetadata builds the provider clients, the anime ID lists and the
// metadata service, registers their jobs and queues the recurring ones.
func setupMetadata(ctx context.Context, d *db.DB, keys *secrets.Store, runner *jobs.Runner, log *slog.Logger) (*server.Application, error) {
	svc, lib, maps, ad, err := metadataServices(ctx, d, keys, log)
	if err != nil {
		return nil, err
	}
	maps.RegisterJobs(runner)
	svc.RegisterJobs(runner)
	lib.RegisterJobs(runner)
	ad.RegisterJobs(runner)
	if err := ad.ScheduleJobs(ctx); err != nil {
		return nil, err
	}
	if err := lib.ScheduleJobs(ctx); err != nil {
		return nil, err
	}
	if err := maps.ScheduleJobs(ctx); err != nil {
		return nil, err
	}
	if err := svc.ScheduleJobs(ctx); err != nil {
		return nil, err
	}
	searches := search.NewStore(d, keys)
	decisions, err := decision.NewService(decision.ServiceConfig{DB: d, Metadata: svc, Anime: maps, Blocked: searches.Blocked})
	if err != nil {
		return nil, err
	}
	app := server.NewApplication(d, lib, decisions)
	app.Indexers = indexer.NewService(indexer.NewStore(d, keys), indexer.NewClient("Curator/"+Version()), log)
	app.Clients = downloadclient.NewService(downloadclient.NewStore(d, keys), "Curator/"+Version(), log)
	app.Searches = search.NewService(searches, decisions, app.Indexers, app.Clients, log)
	app.Searches.RegisterJobs(runner)
	if err := app.Searches.ScheduleJobs(ctx); err != nil {
		return nil, err
	}
	destinations := connections.Store{DB: d, Keys: keys}
	destinations.Register(runner)
	app.Importer = importer.NewService(importer.Config{DB: d, Downloads: searches, Clients: importer.ClientsOf(app.Clients), Decisions: decisions,
		Library: library.NewStore(d), SeasonFolder: func(ctx context.Context, t library.Title, season int) (string, error) {
			return rename.SeasonFolder(ctx, d, decisions, t, season)
		}, Imported: lib.FilesImported, Notify: destinations.AfterImport, Failed: app.Searches.AfterFailure, Log: log})
	app.Importer.RegisterJobs(runner)
	if err := app.Importer.ScheduleJobs(ctx); err != nil {
		return nil, err
	}
	app.Renames = rename.NewService(rename.Config{DB: d, Decisions: decisions, Titles: app.Importer, Renamed: destinations.RenamedTx, Log: log})
	app.Renames.RegisterJobs(runner)
	if err := app.Renames.Resume(ctx); err != nil {
		return nil, err
	}
	app.Meta = svc
	app.AniDB = ad
	app.Keys = keys
	app.RegisterImports(runner)
	return app, nil
}

// Version is the build version: the -ldflags value if set, otherwise the
// module version or VCS revision recorded by the Go toolchain.
func Version() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	var rev, dirty string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) > 12 {
				rev = s.Value[:12]
			} else {
				rev = s.Value
			}
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if rev == "" {
		return "dev"
	}
	return "dev-" + rev + dirty
}

// healthURL is where a process in the same container reaches the server's
// health endpoint: loopback when the server listens on all addresses,
// otherwise the address it is bound to.
func healthURL(cfg config.Config) string {
	host := cfg.Bind
	switch {
	case !host.IsValid() || host == netip.IPv4Unspecified():
		host = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	case host == netip.IPv6Unspecified():
		host = netip.IPv6Loopback()
	}
	return "http://" + netip.AddrPortFrom(host, uint16(cfg.Port)).String() + "/api/v1/health"
}

// checkHealth returns 0 when url answers 200 and 1 otherwise, printing why.
func checkHealth(url string, stderr io.Writer) int {
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(stderr, "curator: health check: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "curator: health check: %s: %s\n", resp.Status, body)
		return 1
	}
	return 0
}

func metadataServices(ctx context.Context, d *db.DB, keys *secrets.Store, log *slog.Logger) (*metadata.Service, *library.Service, *mappings.Mappings, *anidb.Service, error) {
	ua := "Curator/" + Version()
	tm, err := tmdb.New(tmdb.Config{Keys: keys, UserAgent: ua, Log: log})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	tv, err := tvdb.New(tvdb.Config{Keys: keys, UserAgent: ua, Log: log})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	al, err := anilist.New(anilist.Config{UserAgent: ua, Log: log})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	lists, err := animelists.New(animelists.Config{UserAgent: ua, Log: log})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	maps := mappings.New(mappings.Config{DB: d, Fetch: lists, Log: log})
	if err := maps.Load(ctx); err != nil {
		return nil, nil, nil, nil, err
	}
	metaStore := metadata.NewStore(d)
	libStore := library.NewStore(d)
	// A library title follows its metadata item when two items merge.
	metaStore.OnMerge(libStore.FollowMerge)
	svc, err := metadata.NewService(metadata.ServiceConfig{
		Store: metaStore, Keys: keys,
		TMDB: tm, TVDB: tv, AniList: al, Anime: maps, Log: log,
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var lib *library.Service // AniDB's queue only runs once it's set
	ad := anidb.New(anidb.Config{
		DB: d, Store: metaStore, Secrets: keys, Client: anidb.Client, Version: anidb.ClientVersion, UserAgent: ua, Key: library.MatchKey, Log: log,
		Links:    func(ctx context.Context) ([]anidb.Link, error) { return lib.AniDBLinks(ctx) },
		Answered: func(ctx context.Context, id metadata.ID) error { return lib.AniDBAnswered(ctx, id) },
	})
	lib, err = library.NewService(library.ServiceConfig{
		Store: libStore, Metadata: svc, Items: metaStore, Anime: maps, AniDB: ad, Files: ad, Log: log,
		FolderFormat: func(ctx context.Context, l metadata.Library) (string, error) {
			f, err := rename.ReadSettings(ctx, d, l)
			return f.Folder, err
		},
		Airings: al.Airings,
		AssignProfile: func(ctx context.Context, title, id uuid.UUID) error {
			return profile.NewStore(d, nil).AssignTitles(ctx, []uuid.UUID{title}, &id)
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return svc, lib, maps, ad, nil
}
