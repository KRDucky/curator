package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/library/nfo"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/parser"
)

// NFOExportRequest is also the durable job payload. A fill of third-party
// metadata needs the exact snapshots shown in a preview; it never implies
// Curator ownership. Regeneration uses only the saved export fingerprint.
type NFOExportRequest struct {
	Title      uuid.UUID               `json:"title"`
	Automatic  bool                    `json:"automatic,omitempty"`
	Regenerate bool                    `json:"regenerate,omitempty"`
	Fill       map[string]nfo.Snapshot `json:"fill,omitempty"`
}

type NFOExportEntry struct {
	Path     string
	Document nfo.Document
	Snapshot nfo.Snapshot
	Problem  string
}

type NFOExportPreview struct {
	Title   Title
	Detail  nfo.Detail
	Entries []NFOExportEntry
	Notes   []string
}

type NFOExportResult struct {
	Written   int
	Unchanged int
	Protected int
	Failed    int
	Notes     []string
}

func nfoDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

// titleRecord uses verified identity-store IDs, not the IDs asserted by an
// old NFO. Metadata detail comes from the provider service, which does not
// serve expired cache entries.
func titleRecord(t Title, item metadata.Item, m metadata.Title, notes *[]string) nfo.Record {
	r := nfo.Record{Kind: nfo.Show, Title: t.Name, Year: t.Year, SortTitle: t.SortName}
	if t.Kind == metadata.Movie {
		r.Kind = nfo.Movie
	}
	for _, id := range item.IDs {
		if x, ok := nfo.NormalizeID(string(id.Provider), id.Value); ok {
			x.Default = id == t.Source()
			r.IDs = append(r.IDs, x)
		} else {
			*notes = append(*notes, "not exporting invalid or unsupported ID "+id.String())
		}
	}
	r.OriginalTitle, r.Language, r.Plot = m.OriginalName, m.OriginalLanguage, m.Overview
	r.Runtime, r.Status = m.Runtime, string(m.Status)
	r.Genres, r.Studios, r.Countries = m.Genres, m.Studios, m.Countries
	r.Premiered = nfoDate(m.FirstAired)
	for _, a := range m.Aliases {
		if a.Name != "" && !slices.Contains(r.Aliases, a.Name) {
			r.Aliases = append(r.Aliases, a.Name)
		}
	}
	for _, tag := range m.Tags {
		if !tag.Spoiler {
			r.Tags = append(r.Tags, tag.Name)
		}
	}
	for _, c := range m.Certifications {
		if c.Country == "US" {
			r.MPAA = c.Rating
			break
		}
	}
	return r
}

func episodeRecord(t Title, e Episode, detail metadata.Episode) nfo.Record {
	r := nfo.Record{Kind: nfo.Episode, Title: e.Name, ShowTitle: t.Name,
		Season: &e.Season, Episode: &e.Number, Plot: detail.Overview,
		Aired: nfoDate(e.Aired), Runtime: e.Runtime}
	if e.Absolute > 0 {
		r.Absolute = &e.Absolute
	}
	if id, ok := nfo.NormalizeID(string(t.EpisodeSource().Provider), e.SourceID); ok {
		id.Default = true
		r.IDs = []nfo.ProviderID{id}
	}
	return r
}

var nfoSeasonFolder = regexp.MustCompile(`(?i)^(?:season[ ._-]*|s)([0-9]{1,4})$`)

func namedSeason(dir string) (int, bool) {
	name := strings.TrimSpace(parser.StripIDs(filepath.Base(dir)))
	if strings.EqualFold(name, "specials") || strings.EqualFold(name, "special") {
		return 0, true
	}
	m := nfoSeasonFolder.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// PreviewNFO builds export candidates without touching the filesystem.
// A caller may show these paths and snapshots before requesting a fill.
func (s *Service) PreviewNFO(ctx context.Context, id uuid.UUID) (NFOExportPreview, error) {
	var out NFOExportPreview
	t, err := s.store.Title(ctx, id)
	if err != nil {
		return out, err
	}
	out.Title = t
	cfg, err := s.store.NFOSettings(ctx, t.Library)
	if err != nil {
		return out, err
	}
	out.Detail = cfg.Detail
	var rf RootFolder
	if err := s.store.db.NewSelect().Model(&rf).Where("id = ?", t.RootFolderID).Scan(ctx); err != nil {
		return out, err
	}
	root, err := os.OpenRoot(rf.Path)
	if err != nil {
		return out, err
	}
	defer root.Close()
	if !within(t.Path, rf.Path) {
		return out, refuse("NFO title folder is outside its configured root")
	}
	relTitle, _ := filepath.Rel(rf.Path, t.Path)
	if st, err := root.Stat(relTitle); err != nil || !st.IsDir() {
		return out, refuse("the title folder isn't present in its configured root")
	}
	var reviews []Unmatched
	if err := s.store.db.NewSelect().Model(&reviews).Column("path", "reason").Where("title_id = ?", id).Scan(ctx); err != nil {
		return out, err
	}
	bad := map[string]bool{}
	for _, u := range reviews {
		if isNFOReview(u.Reason) {
			return out, refuse("review the title's conflicting NFO evidence before exporting")
		}
		bad[u.Path] = true
	}
	var item metadata.Item
	var details metadata.Title
	if cfg.Detail == nfo.IdentificationOnly && s.items != nil {
		item, err = s.items.Get(ctx, t.ItemID)
	} else {
		item, details, err = s.meta.Get(ctx, t.Kind, t.Source())
	}
	if err != nil {
		return out, fmt.Errorf("metadata for NFO export: %w", err)
	}
	if item.Kind != t.Kind {
		return out, refuse("metadata returned a different title kind for NFO export")
	}
	if s.items != nil {
		known, err := s.items.Get(ctx, t.ItemID)
		if err != nil {
			return out, err
		}
		if known.ID != item.ID {
			return out, refuse("metadata identity changed while preparing NFO export")
		}
	}
	record := titleRecord(t, item, details, &out.Notes)
	if len(record.IDs) == 0 {
		return out, refuse("the title has no exportable provider IDs")
	}
	titleDoc := nfo.Document{Records: []nfo.Record{record}}
	files, err := s.store.Files(ctx, t.ID)
	if err != nil {
		return out, err
	}

	// The file helper reads only relative paths below this open root.
	read := func(p string) (nfo.Snapshot, error) {
		if !within(p, rf.Path) {
			return nfo.Snapshot{}, refuse("sidecar is outside its configured root")
		}
		rel, _ := filepath.Rel(rf.Path, p)
		_, snap, err := nfo.ReadSidecar(root, rel)
		return snap, err
	}
	planned := map[string]int{}
	add := func(p string, doc nfo.Document) {
		if index, exists := planned[p]; exists {
			if len(out.Entries[index].Document.Records) > 0 &&
				out.Entries[index].Document.Records[0].Kind != doc.Records[0].Kind {
				out.Entries[index].Problem = "sidecar name collides with a different metadata scope"
			}
			return
		}
		snap, err := read(p)
		entry := NFOExportEntry{Path: p, Document: doc, Snapshot: snap}
		// Malformed and third-party files are protected; allow the writer
		// to report the policy rather than treating them as absent.
		if err != nil && !snap.Exists {
			entry.Problem = err.Error()
		}
		planned[p] = len(out.Entries)
		out.Entries = append(out.Entries, entry)
	}
	if t.Kind == metadata.Series {
		add(filepath.Join(t.Path, "tvshow.nfo"), titleDoc)
	}
	var eps []Episode
	byID := map[uuid.UUID]Episode{}
	epDetails := map[[2]int]metadata.Episode{}
	seasons := map[int]metadata.Season{}
	if t.Kind == metadata.Series {
		eps, err = s.store.Episodes(ctx, t.ID)
		if err != nil {
			return out, err
		}
		for _, e := range eps {
			byID[e.ID] = e
		}
		if cfg.Detail == nfo.Full {
			known, stale, err := s.meta.Episodes(ctx, t.EpisodeSource(), t.Ordering)
			if err != nil {
				out.Notes = append(out.Notes, "episode details unavailable: "+err.Error())
			} else {
				if stale != "" {
					out.Notes = append(out.Notes, stale)
				}
				for _, season := range known {
					seasons[season.Number] = season
					for _, e := range season.Episodes {
						epDetails[[2]int{e.Season, e.Number}] = e
					}
				}
			}
		}
	}

	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !f.MissingSince.IsZero() || bad[f.Path] || !within(f.Path, t.Path) {
			continue
		}
		rel, _ := filepath.Rel(rf.Path, f.Path)
		if st, err := root.Stat(rel); err != nil || !st.Mode().IsRegular() {
			continue
		}
		dir := filepath.Dir(f.Path)
		base := strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path)) + ".nfo"
		p := filepath.Join(dir, base)
		if t.Kind == metadata.Movie {
			// Prefer an existing movie.nfo over creating a competing
			// basename sidecar. Two existing conventions are ambiguous.
			paths := []string{p, filepath.Join(dir, "movie.nfo"), filepath.Join(t.Path, "movie.nfo")}
			var present []string
			for _, candidate := range dedupe(paths) {
				snap, err := read(candidate)
				if snap.Exists || err != nil {
					present = append(present, candidate)
				}
			}
			if len(present) > 1 {
				out.Notes = append(out.Notes, f.Path+": competing movie sidecars; none written")
				continue
			}
			if len(present) == 1 {
				p = present[0]
			}
			add(p, titleDoc)
			continue
		}
		var records []nfo.Record
		for _, epID := range f.EpisodeIDs {
			e, ok := byID[epID]
			if !ok {
				return out, fmt.Errorf("file %s refers to an unavailable episode", f.Path)
			}
			detail := epDetails[[2]int{e.Season, e.Number}]
			if detail.SourceID != "" && e.SourceID != detail.SourceID {
				detail = metadata.Episode{} // don't export another episode's plot
			}
			records = append(records, episodeRecord(t, e, detail))
		}
		if len(records) == 0 {
			continue
		}
		add(p, nfo.Document{Records: records})
		// Write a season NFO only in a recognizable season folder whose
		// number agrees with every linked episode, never at the title root.
		for folder := dir; folder != t.Path && within(folder, t.Path); folder = filepath.Dir(folder) {
			number, ok := namedSeason(folder)
			if !ok || slices.ContainsFunc(records, func(r nfo.Record) bool { return *r.Season != number }) {
				continue
			}
			m := seasons[number]
			r := nfo.Record{Kind: nfo.Season, Season: &number, Title: m.Name, ShowTitle: t.Name, Plot: m.Overview, Aired: nfoDate(m.Aired)}
			add(filepath.Join(folder, "season.nfo"), nfo.Document{Records: []nfo.Record{r}})
			break
		}
	}
	return out, nil
}

func (s *Store) lastNFOExport(ctx context.Context, rf uuid.UUID, path string) (*nfo.Snapshot, error) {
	var raw string
	err := s.db.NewRaw(`SELECT exported_snapshot::text FROM library_nfo_sidecars
		WHERE root_folder_id=? AND path=? AND exported_snapshot IS NOT NULL`, rf, path).Scan(ctx, &raw)
	if db.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snap nfo.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// rememberNFOExport records status and, only for a file Curator created or
// safely regenerated, its ownership fingerprint. A fresh read or fill is
// not a grant of ownership.
func (s *Store) rememberNFOExport(ctx context.Context, t Title, e NFOExportEntry, snap nfo.Snapshot, doc nfo.Document, owner bool, reason string) error {
	snapshot, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO library_nfo_sidecars
		(root_folder_id,path,title_path,scope,snapshot,document,exported_snapshot,export_error)
		VALUES (?,?,?,?,?::jsonb,?::jsonb,CASE WHEN ? THEN ?::jsonb ELSE NULL END,?)
		ON CONFLICT (root_folder_id,path) DO UPDATE SET
		exported_snapshot=CASE WHEN ? THEN EXCLUDED.exported_snapshot ELSE library_nfo_sidecars.exported_snapshot END,
		export_error=EXCLUDED.export_error,updated_at=now()
		WHERE library_nfo_sidecars.export_error IS DISTINCT FROM EXCLUDED.export_error
		OR (? AND library_nfo_sidecars.exported_snapshot IS DISTINCT FROM EXCLUDED.exported_snapshot)`,
		t.RootFolderID, e.Path, t.Path, e.Document.Records[0].Kind, string(snapshot), string(encoded),
		owner, string(snapshot), reason, owner, owner)
	return err
}

// ExportNFO writes the currently planned sidecars. It runs as a job; no
// media ownership or metadata link changes if an export fails.
func (s *Service) ExportNFO(ctx context.Context, req NFOExportRequest) (out NFOExportResult, err error) {
	err = s.store.HoldFiles(ctx, req.Title, func(ctx context.Context) error {
		if err := Live(ctx, s.store.db, req.Title); err != nil {
			return err
		}
		out, err = s.exportNFO(ctx, req)
		return err
	})
	return out, err
}

func (s *Service) exportNFO(ctx context.Context, req NFOExportRequest) (NFOExportResult, error) {
	var out NFOExportResult
	if req.Automatic {
		t, err := s.store.Title(ctx, req.Title)
		if err != nil {
			return out, err
		}
		cfg, err := s.store.NFOSettings(ctx, t.Library)
		if err != nil || !cfg.AutoWrite {
			return out, err
		}
		// Queued automatic work never modifies third-party XML.
		req.Fill = nil
	}
	plan, err := s.PreviewNFO(ctx, req.Title)
	if err != nil {
		return out, err
	}
	out.Notes = append(out.Notes, plan.Notes...)
	var rf RootFolder
	if err := s.store.db.NewSelect().Model(&rf).Where("id=?", plan.Title.RootFolderID).Scan(ctx); err != nil {
		return out, err
	}
	root, err := os.OpenRoot(rf.Path)
	if err != nil {
		return out, err
	}
	defer root.Close()

	var failures []error
	for _, e := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		rel, _ := filepath.Rel(rf.Path, e.Path)
		opts := nfo.WriteOptions{Detail: plan.Detail, Expected: &e.Snapshot}
		previous, err := s.store.lastNFOExport(ctx, rf.ID, e.Path)
		if err != nil {
			return out, err
		}
		if snap, ok := req.Fill[e.Path]; ok {
			opts.Policy, opts.Expected = nfo.FillMissing, &snap
		} else if req.Regenerate && previous != nil && e.Snapshot.Exists {
			opts.Policy, opts.Expected = nfo.ReplaceGenerated, previous
		}
		var written nfo.Snapshot
		if e.Problem != "" {
			err = errors.New(e.Problem)
		} else {
			written, err = nfo.WriteSidecar(root, rel, e.Document, opts)
		}
		var reason string
		owner := false
		switch {
		case err == nil:
			if written.SHA256 == e.Snapshot.SHA256 && e.Snapshot.Exists {
				out.Unchanged++
			} else {
				out.Written++
			}
			owner = !e.Snapshot.Exists || opts.Policy == nfo.ReplaceGenerated
		case errors.Is(err, nfo.ErrProtected), errors.Is(err, nfo.ErrChanged), errors.Is(err, nfo.ErrConflict):
			out.Protected++
			reason = err.Error()
		default:
			out.Failed++
			reason = err.Error()
			failures = append(failures, fmt.Errorf("%s: %w", e.Path, err))
		}
		if reason != "" {
			out.Notes = append(out.Notes, e.Path+": "+reason)
		}
		// A successful, confirmed write records its actual fingerprint.
		// A failed publish does not grant ownership, even when the file
		// might have been created just before a directory-sync failure.
		doc, current, readErr := nfo.ReadSidecar(root, rel)
		if readErr != nil || !current.Equal(written) || !current.Exists {
			owner = false
		}
		idx := nfoIndex{store: s.store, rf: rf, title: plan.Title.Path}
		if current.Exists || readErr != nil {
			if err := idx.persist(ctx, nfoObservation{Path: e.Path, Scope: e.Document.Records[0].Kind, Document: doc, Snapshot: current, Err: readErr}); err != nil {
				return out, err
			}
		}
		if err := s.store.rememberNFOExport(ctx, plan.Title, e, current, doc, owner, reason); err != nil {
			return out, err
		}
	}
	return out, errors.Join(failures...)
}
