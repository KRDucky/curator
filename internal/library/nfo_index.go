package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
)

// NFOSettings is per library. Reading is on by default; opt in to automatic
// writes when adopting/rescanning media. Manual export does not require
// automatic writes to be enabled.
type NFOSettings struct {
	Read      bool       `json:"read"`
	AutoWrite bool       `json:"autoWrite"`
	Detail    nfo.Detail `json:"detail"`
}

func (s *Store) NFOSettings(ctx context.Context, lib metadata.Library) (NFOSettings, error) {
	cfg := NFOSettings{Read: true, Detail: nfo.Full}
	if !validLibrary(lib) {
		return cfg, fmt.Errorf("unknown library %q", lib)
	}
	var raw string
	err := s.db.NewRaw("SELECT value::text FROM settings WHERE key = ?", "library.nfo."+string(lib)).Scan(ctx, &raw)
	if db.IsNoRows(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, err
	}
	if cfg.Detail != nfo.Full && cfg.Detail != nfo.IdentificationOnly {
		return cfg, fmt.Errorf("invalid NFO detail setting")
	}
	return cfg, nil
}

func (s *Store) SetNFOSettings(ctx context.Context, lib metadata.Library, cfg NFOSettings) error {
	if !validLibrary(lib) || (cfg.Detail != nfo.Full && cfg.Detail != nfo.IdentificationOnly) {
		return refuse("invalid library or NFO detail setting")
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings (key,value,updated_at)
		VALUES (?,?::jsonb,now()) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value,updated_at=now()`,
		"library.nfo."+string(lib), string(raw))
	return err
}

const OriginNFO = "nfo"

// nfoObservation holds one exact sidecar version and its read result. The
// relative file paths in Evidence are independent of provider identity.
type nfoObservation struct {
	Path     string
	Scope    nfo.Kind
	Document nfo.Document
	Snapshot nfo.Snapshot
	Err      error
	// Own is a sidecar Curator exported and nobody has changed since. It
	// repeats what the database said then, so it can identify a folder the
	// database doesn't know, but is never evidence against a title it does.
	Own bool
}

// nfoIndex is one scan of one title. Shared tvshow/season/movie sidecars
// are read once per scan, even if hundreds of videos refer to them.
type nfoIndex struct {
	root   *os.Root
	rf     RootFolder
	title  string
	store  *Store
	cache  map[string]nfoObservation
	stored map[string]nfo.Kind
	// exported holds the fingerprints of Curator's own last exports.
	exported map[string]nfo.Snapshot
}

func (s *Store) openNFOIndex(ctx context.Context, rf RootFolder, lib metadata.Library, title string) (*nfoIndex, error) {
	cfg, err := s.NFOSettings(ctx, lib)
	if err != nil || !cfg.Read {
		return nil, err
	}
	if !within(title, rf.Path) {
		return nil, refuse("NFO title folder is outside its configured root")
	}
	root, err := os.OpenRoot(rf.Path)
	if err != nil {
		return nil, err
	}
	var stored []struct {
		Path     string
		Scope    nfo.Kind
		Exported string
	}
	if err := s.db.NewRaw("SELECT path,scope,coalesce(exported_snapshot::text,'') AS exported FROM library_nfo_sidecars WHERE root_folder_id=? AND title_path=?", rf.ID, title).Scan(ctx, &stored); err != nil {
		root.Close()
		return nil, err
	}
	paths := make(map[string]nfo.Kind, len(stored))
	exported := map[string]nfo.Snapshot{}
	for _, row := range stored {
		paths[row.Path] = row.Scope
		if row.Exported == "" {
			continue
		}
		var snap nfo.Snapshot
		if err := json.Unmarshal([]byte(row.Exported), &snap); err != nil {
			root.Close()
			return nil, fmt.Errorf("read the export record of %s: %w", row.Path, err)
		}
		exported[row.Path] = snap
	}
	return &nfoIndex{root: root, rf: rf, title: title, store: s, cache: map[string]nfoObservation{}, stored: paths, exported: exported}, nil
}

func (i *nfoIndex) close() {
	if i != nil {
		i.root.Close()
	}
}

// read checks an explicit sidecar below the configured root, including
// missing candidates so removed sidecars can leave the index. It stores
// raw typed evidence and errors, not a metadata identity or ownership.
func (i *nfoIndex) read(ctx context.Context, p string, kind nfo.Kind) (nfoObservation, error) {
	if o, ok := i.cache[p]; ok {
		o.Scope = kind
		return o, nil
	}
	rel, err := filepath.Rel(i.rf.Path, p)
	if err != nil || !within(p, i.rf.Path) {
		return nfoObservation{}, refuse("sidecar is outside its configured root")
	}
	var prior *nfo.Snapshot
	var cached nfo.Document
	if knownScope, ok := i.stored[p]; ok && knownScope == kind {
		var row struct {
			Snapshot  string
			Document  string
			ReadError string
		}
		err := i.store.db.NewRaw(`SELECT snapshot::text AS snapshot, document::text AS document, read_error
			FROM library_nfo_sidecars WHERE root_folder_id=? AND path=?`, i.rf.ID, p).Scan(ctx, &row)
		if err != nil && !db.IsNoRows(err) {
			return nfoObservation{}, err
		}
		if err == nil && row.ReadError == "" {
			var snap nfo.Snapshot
			if json.Unmarshal([]byte(row.Snapshot), &snap) == nil &&
				json.Unmarshal([]byte(row.Document), &cached) == nil && len(cached.Records) > 0 && cached.Reader == nfo.ReaderVersion {
				prior = &snap
			}
		}
	}
	doc, snapshot, readErr := nfo.ReadSidecarCached(i.root, rel, prior, cached)
	o := nfoObservation{Path: p, Scope: kind, Document: doc, Snapshot: snapshot, Err: readErr}
	if last, ok := i.exported[p]; ok && readErr == nil && snapshot.Exists {
		o.Own = last.Equal(snapshot)
	}
	_, indexed := i.stored[p]
	if (snapshot.Exists || readErr != nil || indexed) &&
		(prior == nil || readErr != nil || !prior.Equal(snapshot)) {
		if err := i.persist(ctx, o); err != nil {
			return o, err
		}
		if !snapshot.Exists && readErr == nil {
			delete(i.stored, p)
		} else {
			i.stored[p] = kind
		}
	}
	// Only shared, folder-level sidecars need caching. Avoid retaining
	// every episode's entire metadata document in a large scan.
	if kind == nfo.Show || kind == nfo.Season || filepath.Base(p) == "movie.nfo" {
		i.cache[p] = o
	}
	return o, nil
}

func (i *nfoIndex) persist(ctx context.Context, o nfoObservation) error {
	if !o.Snapshot.Exists && o.Err == nil {
		_, err := i.store.db.ExecContext(ctx, "DELETE FROM library_nfo_sidecars WHERE root_folder_id=? AND path=?", i.rf.ID, o.Path)
		return err
	}
	var reason string
	if o.Err != nil {
		reason = o.Err.Error()
	}
	snap, err := json.Marshal(o.Snapshot)
	if err != nil {
		return err
	}
	doc, err := json.Marshal(o.Document)
	if err != nil {
		return err
	}
	_, err = i.store.db.ExecContext(ctx, `INSERT INTO library_nfo_sidecars
		(root_folder_id,path,title_path,scope,snapshot,document,read_error)
		VALUES (?,?,?,?,?::jsonb,?::jsonb,?)
		ON CONFLICT (root_folder_id,path) DO UPDATE SET
		title_path=EXCLUDED.title_path,scope=EXCLUDED.scope,snapshot=EXCLUDED.snapshot,
		document=EXCLUDED.document,read_error=EXCLUDED.read_error,updated_at=now()
		WHERE (library_nfo_sidecars.title_path,library_nfo_sidecars.scope,
		library_nfo_sidecars.snapshot,library_nfo_sidecars.document,library_nfo_sidecars.read_error)
		IS DISTINCT FROM (EXCLUDED.title_path,EXCLUDED.scope,EXCLUDED.snapshot,EXCLUDED.document,EXCLUDED.read_error)`,
		i.rf.ID, o.Path, i.title, o.Scope, string(snap), string(doc), reason)
	return err
}

func (i *nfoIndex) discover(ctx context.Context, kind nfo.Kind, dir, base string) ([]nfoObservation, error) {
	if i == nil {
		return nil, nil
	}
	names, err := nfo.Names(kind, base)
	if err != nil {
		return nil, err
	}
	var out []nfoObservation
	for _, name := range names {
		o, err := i.read(ctx, filepath.Join(dir, name), kind)
		if err != nil {
			return nil, err
		}
		if o.Snapshot.Exists || o.Err != nil {
			out = append(out, o)
		}
	}
	return out, nil
}

// titleNFO returns title-level sidecars, including movie.nfo even for a
// folder that currently has no media. A movie's basename sidecar is added
// by fileNFO.
func (i *nfoIndex) titleNFO(ctx context.Context, kind metadata.Kind) ([]nfoObservation, error) {
	if i == nil {
		return nil, nil
	}
	if kind == metadata.Series {
		return i.discover(ctx, nfo.Show, i.title, "")
	}
	return i.discover(ctx, nfo.Movie, i.title, "movie.mkv")
}

func (i *nfoIndex) fileNFO(ctx context.Context, kind metadata.Kind, f foundFile) ([]nfoObservation, error) {
	if i == nil {
		return nil, nil
	}
	if kind == metadata.Movie {
		return i.discover(ctx, nfo.Movie, filepath.Dir(f.path), filepath.Base(f.path))
	}
	out, err := i.discover(ctx, nfo.Episode, filepath.Dir(f.path), filepath.Base(f.path))
	if err != nil {
		return nil, err
	}
	season, err := i.seasonNFO(ctx, f)
	return append(out, season...), err
}

func (i *nfoIndex) seasonNFO(ctx context.Context, f foundFile) ([]nfoObservation, error) {
	if i == nil {
		return nil, nil
	}
	var out []nfoObservation
	// Only ancestors inside the title can have season metadata. No NFO
	// from the library root or from a different series is inherited.
	for dir := filepath.Dir(f.path); dir != i.title && within(dir, i.title); dir = filepath.Dir(dir) {
		season, err := i.discover(ctx, nfo.Season, dir, "")
		if err != nil {
			return nil, err
		}
		out = append(out, season...)
	}
	return out, nil
}

// nfoProblem returns actionable metadata errors. Plain scene release NFOs
// are noted but are not identification evidence or a reason to reject a video.
// So is any sidecar that can't be read when settled says the answer is certain
// without it; one that can be read and disagrees is always a problem.
func nfoProblem(obs []nfoObservation, notes *[]string, settled bool) string {
	for _, o := range obs {
		if o.Err != nil {
			reason := fmt.Sprintf("%s: %v", o.Path, o.Err)
			if settled || errors.Is(o.Err, nfo.ErrNotMetadata) {
				if !slices.Contains(*notes, reason) {
					*notes = append(*notes, reason)
				}
				continue
			}
			return reason
		}
		for _, r := range o.Document.Records {
			if r.Kind != nfo.Unknown && r.Kind != o.Scope {
				return fmt.Sprintf("%s: expected %s metadata, found %s", o.Path, o.Scope, r.Kind)
			}
			if len(r.Notes) > 0 {
				return fmt.Sprintf("%s: %s", o.Path, strings.Join(r.Notes, "; "))
			}
		}
	}
	return ""
}

// titleNFOEvidence deliberately excludes season/episode entity IDs. Anime
// season/cour IDs are accepted only for providers that identify the cour as
// a title in its own right. They still go through the ordinary reconciliation.
func titleNFOEvidence(obs []nfoObservation) []Evidence {
	var out []Evidence
	for _, o := range obs {
		if o.Err != nil {
			continue
		}
		for _, r := range o.Document.Records {
			kind, scope := metadata.Kind(""), ScopeTitle
			switch r.Kind {
			case nfo.Show:
				kind = metadata.Series
			case nfo.Movie:
				kind = metadata.Movie
			case nfo.Season:
				scope = ScopeSeason
				kind = metadata.Series
			case nfo.Episode:
				continue
			case nfo.Unknown:
				// A URL in an episode/season NFO has ambiguous entity scope.
				if o.Scope != nfo.Movie && o.Scope != nfo.Show {
					continue
				}
			}
			for _, id := range r.IDs {
				p := metadata.Provider(id.Provider)
				if r.Kind == nfo.Season && p != metadata.AniDB && p != metadata.AniList && p != metadata.MAL && p != metadata.Kitsu {
					continue
				}
				out = append(out, Evidence{ID: metadata.ID{Provider: p, Value: id.Value}, Kind: kind, Scope: scope, Origin: OriginNFO, Component: o.Path, Tag: id.Source})
			}
		}
	}
	return out
}

// nfoFolderName supplies a local metadata name for fallback lookup. It is
// only called when there are no explicit title IDs; conflicting NFO names
// do not silently choose an arbitrary search term.
func nfoFolderName(name FolderName, obs []nfoObservation) (FolderName, string) {
	var local FolderName
	for _, o := range obs {
		if o.Err != nil {
			continue
		}
		for _, r := range o.Document.Records {
			if (r.Kind != nfo.Show && r.Kind != nfo.Movie) || r.Title == "" {
				continue
			}
			if local.Title != "" && (MatchKey(local.Title) != MatchKey(r.Title) || (local.Year != 0 && r.Year != 0 && local.Year != r.Year)) {
				return name, "applicable NFOs disagree on the title or year"
			}
			if local.Title == "" {
				local.Title = r.Title
			}
			if local.Year == 0 {
				local.Year = r.Year
			}
		}
	}
	if local.Title != "" {
		return local, ""
	}
	return name, ""
}

// othersNFO leaves out Curator's own unchanged exports.
func othersNFO(obs []nfoObservation) []nfoObservation {
	return slices.DeleteFunc(slices.Clone(obs), func(o nfoObservation) bool { return o.Own })
}

func uniqueNFOObservations(obs []nfoObservation) []nfoObservation {
	seen := map[string]bool{}
	var out []nfoObservation
	for _, o := range obs {
		if !seen[o.Path] {
			out = append(out, o)
			seen[o.Path] = true
		}
	}
	return out
}

func nfoPaths(obs []nfoObservation) []string {
	var paths []string
	for _, o := range obs {
		if !slices.Contains(paths, o.Path) {
			paths = append(paths, o.Path)
		}
	}
	return paths
}

// IndexedNFO is the persisted observation and export status for a title's
// sidecar. The caller can display the raw typed document and evidence
// without rereading the media filesystem.
type IndexedNFO struct {
	Path             string          `bun:"path"`
	Scope            nfo.Kind        `bun:"scope"`
	Snapshot         json.RawMessage `bun:"snapshot,type:jsonb"`
	Document         json.RawMessage `bun:"document,type:jsonb"`
	ReadError        string          `bun:"read_error"`
	ExportedSnapshot json.RawMessage `bun:"exported_snapshot,type:jsonb"`
	ExportError      string          `bun:"export_error"`
}

func (s *Store) IndexedNFOs(ctx context.Context, t Title) ([]IndexedNFO, error) {
	var out []IndexedNFO
	err := s.db.NewRaw(`SELECT path,scope,snapshot,document,read_error,exported_snapshot,export_error
		FROM library_nfo_sidecars WHERE root_folder_id=? AND title_path=? ORDER BY path`,
		t.RootFolderID, t.Path).Scan(ctx, &out)
	return out, err
}

// Forget only previously indexed sidecars that are physically absent in
// a reachable title folder. Orphaned sidecars can still aid recovery;
// never erase observations simply because a volume is offline.
func (i *nfoIndex) pruneMissing(ctx context.Context) error {
	if i == nil {
		return nil
	}
	for p, scope := range i.stored {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !within(p, i.title) {
			continue
		}
		rel, err := filepath.Rel(i.rf.Path, p)
		if err != nil {
			return err
		}
		if _, err := i.root.Lstat(rel); errors.Is(err, os.ErrNotExist) {
			if err := i.persist(ctx, nfoObservation{Path: p, Scope: scope}); err != nil {
				return err
			}
		}
	}
	return nil
}
