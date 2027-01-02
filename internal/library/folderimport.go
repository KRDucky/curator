package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
)

// A folder import has two steps (DESIGN.md "Importing a folder"). Looking
// lists the folders of a root folder that no title owns, with the title each
// one is, and adds nothing. A folder whose import stopped after adding its
// title stays listed until the import is done. Importing then adopts the
// folders the user chose. Matching follows the same rules as adopting without
// a preview (adopt.go): what isn't sure is for the user to pick.

// ScanState says where a folder import is.
type ScanState string

const (
	ScanLooking   ScanState = "looking"
	ScanReady     ScanState = "ready"
	ScanImporting ScanState = "importing"
	ScanFailed    ScanState = "failed"
)

// FolderState says where one folder of a scan is.
type FolderState string

const (
	FolderFound     FolderState = "found"  // a sure match
	FolderUnsure    FolderState = "unsure" // the user picks the title
	FolderWaiting   FolderState = "waiting"
	FolderImporting FolderState = "importing"
	FolderImported  FolderState = "imported"
	FolderFailed    FolderState = "failed"
)

// FolderRows is how many folders one read of a scan gives.
const FolderRows = 500

// FolderScan is the list of what a root folder holds.
type FolderScan struct {
	bun.BaseModel `bun:"table:folder_scans"`

	ID           uuid.UUID `bun:"id,pk,type:uuid" json:"id"`
	RootFolderID uuid.UUID `bun:"root_folder_id,type:uuid" json:"root"`
	State        ScanState `bun:"state" json:"state"`
	Total        int       `bun:"total" json:"total"`       // folders no title owns
	Existing     int       `bun:"existing" json:"existing"` // folders that are titles already
	Loose        int       `bun:"loose" json:"loose"`       // videos directly in the root folder
	Message      string    `bun:"message" json:"message"`
	CreatedAt    time.Time `bun:"created_at,nullzero,default:current_timestamp" json:"createdAt"`
	UpdatedAt    time.Time `bun:"updated_at,nullzero,default:current_timestamp" json:"updatedAt"`
}

// FolderRow is one folder of a scan.
type FolderRow struct {
	bun.BaseModel `bun:"table:folder_scan_rows"`

	ID         uuid.UUID         `bun:"id,pk,type:uuid" json:"id"`
	ScanID     uuid.UUID         `bun:"scan_id,type:uuid" json:"-"`
	Path       string            `bun:"path" json:"path"`
	Files      int               `bun:"files" json:"files"` // videos that aren't extras
	Provider   metadata.Provider `bun:"provider" json:"provider"`
	ProviderID string            `bun:"provider_id" json:"providerID"`
	Name       string            `bun:"name" json:"name"`
	Year       int               `bun:"year" json:"year"`
	Picked     bool              `bun:"picked" json:"picked"`
	MatchedBy  string            `bun:"matched_by" json:"matchedBy"`
	Reason     string            `bun:"reason" json:"reason"`
	Candidates []Candidate       `bun:"candidates,type:jsonb" json:"candidates"`
	State      FolderState       `bun:"state" json:"state"`
	Track      TrackMode         `bun:"track" json:"track"`
	ProfileID  uuid.UUID         `bun:"profile_id,type:uuid,nullzero" json:"profile"`
	Message    string            `bun:"message" json:"message"`
	TitleID    uuid.UUID         `bun:"title_id,type:uuid,nullzero" json:"title"`
	// Interrupted: this folder's import added TitleID and isn't done with it,
	// so it may be there without its files and profile. Importing it again
	// finishes it. Set with the title (recordAdded).
	Interrupted bool `bun:"interrupted" json:"-"`
	// FileCheck is where the check of one of its files at AniDB is
	// (filecheck.go), and CheckNote what came of it.
	FileCheck FileCheck `bun:"file_check" json:"fileCheck"`
	CheckNote string    `bun:"check_note" json:"checkNote"`
}

func (r FolderRow) match() metadata.ID {
	return metadata.ID{Provider: r.Provider, Value: r.ProviderID}
}

// FolderPage is part of a scan.
type FolderPage struct {
	Scan *FolderScan `json:"scan"` // nil: never scanned
	// Checking is how many folders wait for a check of their files at AniDB.
	Checking int                 `json:"checking"`
	Counts   map[FolderState]int `json:"counts"`
	Rows     []FolderRow         `json:"rows"`
	More     bool                `json:"more"`
}

// FolderScan reads a root folder's scan: the folders after the first offset,
// by path.
func (s *Store) FolderScan(ctx context.Context, root uuid.UUID, offset int) (FolderPage, error) {
	page := FolderPage{Counts: map[FolderState]int{}, Rows: []FolderRow{}}
	var scan FolderScan
	err := s.db.NewSelect().Model(&scan).Where("root_folder_id = ?", root).Scan(ctx)
	if db.IsNoRows(err) {
		return page, nil
	}
	if err != nil {
		return page, fmt.Errorf("read folder scan: %w", err)
	}
	page.Scan = &scan
	var counts []struct {
		State FolderState
		N     int
	}
	if err := s.db.NewRaw("SELECT state, count(*) AS n FROM folder_scan_rows WHERE scan_id = ? GROUP BY 1", scan.ID).Scan(ctx, &counts); err != nil {
		return page, fmt.Errorf("count scanned folders: %w", err)
	}
	for _, c := range counts {
		page.Counts[c.State] = c.N
	}
	if err := s.db.NewRaw("SELECT count(*) FROM folder_scan_rows WHERE scan_id = ? AND file_check = 'waiting' AND state IN ('found', 'unsure')", scan.ID).Scan(ctx, &page.Checking); err != nil {
		return page, fmt.Errorf("count scanned folders: %w", err)
	}
	// Byte order, as the folders are looked at: what is new comes last.
	if err := s.db.NewSelect().Model(&page.Rows).Where("scan_id = ?", scan.ID).
		OrderExpr(`path COLLATE "C"`).Offset(int64(offset)).Limit(FolderRows + 1).Scan(ctx); err != nil {
		return page, fmt.Errorf("read scanned folders: %w", err)
	}
	if page.More = len(page.Rows) > FolderRows; page.More {
		page.Rows = page.Rows[:FolderRows]
	}
	return page, nil
}

type folderScanPayload struct {
	Scan uuid.UUID `json:"scan"`
}

// LookInFolder queues a new scan of a root folder, in place of its last one.
func (s *Service) LookInFolder(ctx context.Context, root uuid.UUID) (FolderScan, error) {
	scan := FolderScan{ID: db.NewID(), RootFolderID: root, State: ScanLooking}
	err := s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var rf RootFolder
		// The lock lets only one new scan begin.
		err := tx.NewSelect().Model(&rf).Where("id = ?", root).For("UPDATE").Scan(ctx)
		if db.IsNoRows(err) {
			return refuse("that root folder no longer exists")
		}
		if err != nil {
			return err
		}
		if rf.Staged {
			return &Staged{What: rf.Path}
		}
		// So does the one on the last scan: an import that's being queued from it
		// goes first, and is seen here.
		var last []FolderScan
		if err := tx.NewSelect().Model(&last).Where("root_folder_id = ?", root).For("UPDATE").Scan(ctx); err != nil {
			return err
		}
		if len(last) > 0 && (last[0].State == ScanLooking || last[0].State == ScanImporting) {
			return refuse("Curator is still busy with this folder; wait until it's done")
		}
		// A folder whose import stopped after adding its title is kept, with
		// what was chosen for it: a new look would only see a title's folder.
		var kept []FolderRow
		if len(last) > 0 {
			if err := tx.NewSelect().Model(&kept).Where("scan_id = ? AND interrupted", last[0].ID).
				Where("EXISTS (SELECT 1 FROM titles AS t WHERE t.id = ?TableAlias.title_id AND t.path = ?TableAlias.path)").Scan(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.NewDelete().Model((*FolderScan)(nil)).Where("root_folder_id = ?", root).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewInsert().Model(&scan).Returning("created_at, updated_at").Exec(ctx); err != nil {
			return err
		}
		if len(kept) > 0 {
			for i := range kept {
				kept[i].ScanID = scan.ID
			}
			if _, err := tx.NewInsert().Model(&kept).Exec(ctx); err != nil {
				return fmt.Errorf("keep unfinished folders: %w", err)
			}
		}
		_, err = jobs.Enqueue(ctx, tx, JobLookFolder, folderScanPayload{scan.ID})
		return err
	})
	return scan, err
}

// scanWork reads a scan that a job works on. ok is false when there is nothing
// left to do: the scan was replaced, or is no longer in that state.
func (s *Service) scanWork(ctx context.Context, id uuid.UUID, state ScanState) (scan FolderScan, rf RootFolder, ok bool, err error) {
	err = s.store.db.NewSelect().Model(&scan).Where("id = ? AND state = ?", id, state).Scan(ctx)
	if db.IsNoRows(err) {
		return scan, rf, false, nil
	}
	if err != nil {
		return scan, rf, false, err
	}
	err = s.store.db.NewSelect().Model(&rf).Where("id = ?", scan.RootFolderID).Scan(ctx)
	return scan, rf, err == nil, err
}

// lookFolder is the job that lists a root folder. Run again after a stop, it
// goes on where it was.
func (s *Service) lookFolder(ctx context.Context, id uuid.UUID) error {
	scan, rf, ok, err := s.scanWork(ctx, id, ScanLooking)
	if !ok {
		return err
	}
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(rf.Path)
	if err != nil {
		return refuse(fmt.Sprintf("%s can't be read: %v", rf.Path, err))
	}
	known := func(table, where string, arg uuid.UUID) (map[string]bool, error) {
		var paths []string
		if err := s.store.db.NewSelect().Table(table).Column("path").Where(where, arg).Scan(ctx, &paths); err != nil {
			return nil, err
		}
		out := make(map[string]bool, len(paths))
		for _, p := range paths {
			out[p] = true
		}
		return out, nil
	}
	owned, err := known("titles", "root_folder_id = ?", rf.ID)
	if err != nil {
		return err
	}
	done, err := known("folder_scan_rows", "scan_id = ?", scan.ID)
	if err != nil {
		return err
	}
	unfinished, err := known("folder_scan_rows", "interrupted AND scan_id = ?", scan.ID) // see LookInFolder
	if err != nil {
		return err
	}
	var dirs []string
	scan.Existing, scan.Loose = 0, 0
	for _, e := range entries {
		if skipDir(e.Name()) {
			continue
		}
		p := filepath.Join(rf.Path, e.Name())
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			if st, err := os.Stat(p); err == nil {
				isDir = st.IsDir()
			}
		}
		switch {
		case !isDir && IsVideo(e.Name()):
			scan.Loose++
		case !isDir:
		case owned[p] && !unfinished[p]:
			scan.Existing++
		default:
			dirs = append(dirs, p)
		}
	}
	if _, err := s.store.db.NewRaw("UPDATE folder_scans SET total = ?, existing = ?, loose = ?, updated_at = now() WHERE id = ?",
		len(dirs), scan.Existing, scan.Loose, scan.ID).Exec(ctx); err != nil {
		return err
	}
	for _, p := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if done[p] {
			continue
		}
		row, err := s.lookAt(ctx, conf, rf, p)
		if err != nil {
			return err
		}
		row.ID, row.ScanID = db.NewID(), scan.ID
		if _, err := s.store.db.NewInsert().Model(&row).On("CONFLICT (scan_id, path) DO NOTHING").Exec(ctx); err != nil {
			return fmt.Errorf("record folder %s: %w", p, err)
		}
	}
	s.log.Info("folder looked through", "path", rf.Path, "folders", len(dirs), "existing", scan.Existing, "loose_files", scan.Loose)
	mode, err := s.fileCheckMode(ctx, rf)
	if err != nil {
		return err
	}
	// Together: a scan that is ready isn't looked through again, so a check
	// that wasn't queued by then never would be.
	return s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := setScan(ctx, tx, scan.ID, ScanReady, ""); err != nil {
			return err
		}
		return queueFileCheck(ctx, tx, mode, scan.ID)
	})
}

// lookAt finds what one folder is. Only reads.
func (s *Service) lookAt(ctx context.Context, conf *Confiner, rf RootFolder, dir string) (FolderRow, error) {
	row := FolderRow{Path: dir, State: FolderUnsure, Track: TrackAll, Candidates: []Candidate{}}
	if _, err := conf.Check(dir); err != nil {
		r, ok := IsRefused(err)
		if !ok {
			return row, err
		}
		row.Reason = r.Reason
		return row, nil
	}
	files, _, err := walkTitle(ctx, conf, dir, new([]string))
	if err == nil {
		for _, f := range files {
			if IsVideo(f.rel) && extraReason(f.rel) == "" {
				row.Files++
			}
		}
		var match Identity
		match, _, err = s.sureMatch(ctx, conf, rf, dir, rf.Library, ReadFolderName(filepath.Base(dir), rf.Library.Kind()), nil)
		if len(match.Candidates) > 0 {
			row.Candidates = match.Candidates
		}
		row.Reason, row.MatchedBy = match.Reason, match.By
		if err == nil && match.Found {
			_, m, e := s.meta.Get(ctx, rf.Library.Kind(), match.ID)
			switch {
			case ctx.Err() != nil:
				return row, ctx.Err()
			case e != nil:
				row.Reason = fmt.Sprintf("matched %s, but its details couldn't be fetched: %v", match.By, e)
			default:
				row.State, row.Reason = FolderFound, ""
				row.Provider, row.ProviderID = match.ID.Provider, match.ID.Value
				row.Name, row.Year = m.Name, m.Year
			}
		}
	}
	var unreadable *fs.PathError
	switch r, refused := IsRefused(err); {
	case err == nil || ctx.Err() != nil:
		return row, ctx.Err()
	case refused:
		row.Reason = r.Reason
	case errors.As(err, &unreadable):
		row.Reason = "it couldn't be read: " + err.Error()
	default:
		return row, err
	}
	return row, nil
}

// FolderChoice is what the user decided about a folder of a scan.
type FolderChoice struct {
	ID      uuid.UUID   `json:"id"`
	Match   metadata.ID `json:"match"` // empty: the title the scan found
	Track   TrackMode   `json:"track"`
	Profile uuid.UUID   `json:"profile"` // nil: the library's default
}

// ImportFolders queues adopting the chosen folders of a scan. A newer scan
// makes the choices stale.
func (s *Service) ImportFolders(ctx context.Context, scan uuid.UUID, choices []FolderChoice) error {
	if len(choices) == 0 {
		return refuse("choose the folders to import")
	}
	return s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var of FolderScan
		err := tx.NewSelect().Model(&of).Where("id = ?", scan).For("UPDATE").Scan(ctx)
		if db.IsNoRows(err) {
			return refuse("this folder was scanned again; look at the new list first")
		}
		if err != nil {
			return err
		}
		if of.State != ScanReady && of.State != ScanFailed {
			return refuse("Curator is still busy with this folder; wait until it's done")
		}
		var rf RootFolder
		if err := tx.NewSelect().Model(&rf).Where("id = ?", of.RootFolderID).Scan(ctx); err != nil {
			return err
		}
		if rf.Staged {
			return &Staged{What: rf.Path}
		}
		tracks := []TrackMode{TrackAll, TrackNone}
		if rf.Library.Kind() == metadata.Series {
			tracks = append(tracks, TrackFuture, TrackFirstSeason)
		}
		var rows []FolderRow
		if err := tx.NewSelect().Model(&rows).Where("scan_id = ?", scan).Scan(ctx); err != nil {
			return err
		}
		var usable []uuid.UUID
		if err := tx.NewRaw("SELECT id FROM quality_profiles WHERE app = ?", customformat.AppFor(rf.Library)).Scan(ctx, &usable); err != nil {
			return err
		}
		// The titles that stopped imports added, by folder.
		var added []struct {
			ID   uuid.UUID
			Name string
			Year int
		}
		if err := tx.NewRaw(`SELECT r.id, t.name, t.year FROM folder_scan_rows AS r JOIN titles AS t ON t.id = r.title_id AND t.path = r.path
			WHERE r.scan_id = ? AND r.interrupted`, scan).Scan(ctx, &added); err != nil {
			return err
		}
		addedAs := make(map[uuid.UUID]string, len(added))
		for _, a := range added {
			addedAs[a.ID] = nameYear(metadata.Title{Name: a.Name, Year: a.Year})
		}
		byID := make(map[uuid.UUID]*FolderRow, len(rows))
		for i := range rows {
			byID[rows[i].ID] = &rows[i]
		}
		var chosen []FolderRow
		for _, c := range choices {
			r := byID[c.ID]
			if r == nil {
				return refuse("one of the folders isn't in this list; refresh it")
			}
			delete(byID, c.ID) // twice in one request is an error too
			name := filepath.Base(r.Path)
			if r.State != FolderFound && r.State != FolderUnsure && r.State != FolderFailed {
				return refuse(fmt.Sprintf("%s was imported already; refresh the list", name))
			}
			if c.Match != (metadata.ID{}) && c.Match != r.match() {
				if title := addedAs[r.ID]; title != "" {
					return refuse(fmt.Sprintf("%s was already added as %s by the import that stopped halfway; import it as that title", name, title))
				}
				if c.Match.Check() != nil || !slices.Contains(metadata.SearchProviders, c.Match.Provider) {
					return refuse("pick a title from the search for " + name)
				}
				r.Provider, r.ProviderID, r.Picked = c.Match.Provider, c.Match.Value, true
				r.Name, r.Year, r.MatchedBy = "", 0, "your choice"
			}
			if r.Provider == "" {
				return refuse("pick a title for " + name)
			}
			if !slices.Contains(tracks, c.Track) {
				return refuse("choose what to track for " + name)
			}
			if c.Profile != uuid.Nil && !slices.Contains(usable, c.Profile) {
				return refuse("choose a quality profile of this library for " + name)
			}
			r.State, r.Track, r.ProfileID, r.Message = FolderWaiting, c.Track, c.Profile, ""
			chosen = append(chosen, *r)
		}
		if _, err := tx.NewUpdate().Model(&chosen).Column("provider", "provider_id", "picked", "name", "year", "matched_by", "state", "track", "profile_id", "message").
			Bulk().Exec(ctx); err != nil {
			return fmt.Errorf("record the chosen folders: %w", err)
		}
		if _, err := tx.NewUpdate().Model(&of).Set("state = ?, message = '', updated_at = now()", ScanImporting).WherePK().Exec(ctx); err != nil {
			return err
		}
		_, err = jobs.Enqueue(ctx, tx, JobImportFolder, folderScanPayload{scan})
		return err
	})
}

// importFolders is the job that adopts the chosen folders, one by one. Run
// again after a stop, it goes on where it was.
func (s *Service) importFolders(ctx context.Context, id uuid.UUID) error {
	scan, rf, ok, err := s.scanWork(ctx, id, ScanImporting)
	if !ok {
		return err
	}
	var rows []FolderRow
	if err := s.store.db.NewSelect().Model(&rows).Where("scan_id = ? AND state IN (?, ?)", scan.ID, FolderWaiting, FolderImporting).
		OrderExpr(`path COLLATE "C"`).Scan(ctx); err != nil {
		return err
	}
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.State = FolderImporting
		if r.Name == "" {
			if _, m, err := s.meta.Get(ctx, rf.Library.Kind(), r.match()); err == nil {
				r.Name, r.Year = m.Name, m.Year
			}
		}
		if err := s.saveRow(ctx, r); err != nil {
			return err
		}
		if err := s.importFolder(ctx, rf, &r); err != nil {
			return err
		}
		if err := s.saveRow(ctx, r); err != nil {
			return err
		}
	}
	return setScan(ctx, s.store.db, scan.ID, ScanReady, "")
}

// importFolder adopts one folder and says in r what came of it. The error is
// for failures of Curator itself.
func (s *Service) importFolder(ctx context.Context, rf RootFolder, r *FolderRow) error {
	var res AdoptResult
	var err error
	// The file check's match isn't the user's choice: the folder may
	// contradict it by now. adopt takes it as given, so that's compared here.
	if !r.Picked && r.FileCheck == CheckMatched {
		res.Reason, err = s.fileMatchChanged(ctx, rf, r)
	}
	if err == nil && res.Reason == "" {
		res, err = s.adopt(ctx, r.Path, rf.Library, &adoptChoice{row: r.ID, match: r.match(), picked: r.Picked || r.FileCheck == CheckMatched, track: r.Track})
	}
	// The title is the one this folder's import added before it stopped.
	resumed := res.Existing && r.Interrupted && res.Title.ID == r.TitleID
	var note string
	if err == nil && resumed {
		// Episodes first, so that the files are linked to them.
		note, err = s.finishAdd(ctx, *res.Title, r.Track)
		if err == nil {
			var scan RescanResult
			scan, err = s.RescanTitle(ctx, res.Title.ID)
			res.FileCounts = scan.FileCounts
		}
	}
	if err != nil {
		var unreadable *fs.PathError
		ref, ok := IsRefused(err)
		switch {
		case ok:
			res.Reason = ref.Reason
		case ctx.Err() == nil && errors.As(err, &unreadable):
			// One folder that can't be read doesn't hold up the others.
			res.Reason = "it couldn't be read: " + err.Error()
		default:
			return err
		}
		res.Title = nil
	}
	if res.Title == nil {
		r.State, r.Message = FolderFailed, res.Reason
		return nil
	}
	r.State, r.TitleID, r.Name, r.Year = FolderImported, res.Title.ID, res.Title.Name, res.Title.Year
	r.Interrupted = false
	if res.Existing && !resumed {
		r.Message = fmt.Sprintf("it was already in your library as %s, so nothing was changed", nameYear(metadata.Title{Name: r.Name, Year: r.Year}))
		return nil
	}
	r.Message = note
	if r.ProfileID != uuid.Nil {
		err := errors.New("this Curator can't set one")
		if s.assign != nil {
			err = s.assign(ctx, res.Title.ID, r.ProfileID)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			r.Message = "its quality profile couldn't be set: " + err.Error()
			s.log.Warn("quality profile not set for imported folder", "path", r.Path, "error", err)
		}
	}
	if n := res.Unmatched; n > 0 && r.Message == "" {
		r.Message = fmt.Sprintf("%d files need you; see Unmatched files", n)
		if n == 1 {
			r.Message = "1 file needs you; see Unmatched files"
		}
	}
	return nil
}

// finishAdd does what Add would still have done for a title whose import
// stopped after adding it: list the episodes of a series whose provider has a
// list, tracked as the import chose. A series from AniList or AniDB gets them
// by having its files read, with the choice stored when it was added. The note
// says why the episodes couldn't be listed.
func (s *Service) finishAdd(ctx context.Context, t Title, track TrackMode) (string, error) {
	if t.Kind != metadata.Series || !listsEpisodes(t.EpisodeSource().Provider) {
		return "", nil
	}
	have, err := s.store.Episodes(ctx, t.ID)
	if err != nil || slices.ContainsFunc(have, func(e Episode) bool { return !e.Pending }) {
		return "", err
	}
	// Where the title's settings don't fit the choice, they were chosen since.
	if t.Tracked != (track != TrackNone) || t.TrackNew != (track == TrackAll || track == TrackFuture) {
		track = ""
	}
	seasons, _, err := s.meta.Episodes(ctx, t.EpisodeSource(), t.Ordering)
	if err == nil {
		err = s.store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			now := s.now()
			if _, err := syncEpisodes(ctx, tx, t, seasons, track, now); err != nil {
				return err
			}
			// A rescan since may have made episodes for the files.
			return trackFirstList(ctx, tx, t, have, seasons, track, now)
		})
	}
	if err == nil {
		_, err = s.findFilms(ctx, t, seasons)
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("episodes not fetched for resumed title", "title", t.Name, "error", err)
		return "episodes couldn't be fetched yet: " + err.Error(), nil
	}
	return "", err
}

// fileMatchChanged says why the file check's match of r no longer holds: the
// folder's name or an NFO in it identifies another title now. It compares as
// checkFile did, without asking AniDB about the file again. Empty means adopt
// can go on, also where there's nothing to compare: a title is at the path
// already, or the folder can't be read.
func (s *Service) fileMatchChanged(ctx context.Context, rf RootFolder, r *FolderRow) (string, error) {
	if _, err := s.store.TitleByPath(ctx, r.Path); !errors.Is(err, ErrNoTitle) {
		return "", err
	}
	if st, err := os.Stat(r.Path); err != nil || !st.IsDir() {
		return "", nil
	}
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return "", err
	}
	if _, err := conf.Check(r.Path); err != nil {
		return "", err
	}
	was := r.match()
	item, _, err := s.meta.Get(ctx, rf.Library.Kind(), was)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return fmt.Sprintf("matched %s, but its details couldn't be fetched: %v", r.MatchedBy, err), nil
	}
	name := ReadFolderName(filepath.Base(r.Path), rf.Library.Kind())
	// First what the name and NFOs say on their own, then whether their IDs
	// agree with the match.
	others, err := s.nameSaysOther(ctx, conf, rf, r.Path, name, &item)
	if err != nil {
		return "", err
	}
	if len(others) == 0 {
		ev := []Evidence{{ID: was, Scope: ScopeTitle, Origin: originFile, Tag: tagText(was)}}
		match, _, err := s.sureMatch(ctx, conf, rf, r.Path, rf.Library, name, ev)
		if err != nil || match.Found {
			return "", err
		}
		others = slices.DeleteFunc(match.Candidates, func(c Candidate) bool { return c.ID == was })
		if len(others) == 0 {
			return match.Reason, nil
		}
	}
	return fmt.Sprintf("it matches %s now, not %s as you saw; scan the folder again", tagText(others[0].ID), tagText(was)), nil
}

// recordAdded notes on a folder, together with the title, that its import
// added it: an import that stops afterwards finishes that title and no other.
func recordAdded(row uuid.UUID) func(context.Context, bun.Tx, Title) error {
	return func(ctx context.Context, tx bun.Tx, t Title) error {
		_, err := tx.NewRaw("UPDATE folder_scan_rows SET title_id = ?, interrupted = true WHERE id = ?", t.ID, row).Exec(ctx)
		return err
	}
}

func (s *Service) saveRow(ctx context.Context, r FolderRow) error {
	columns := []string{"state", "message", "name", "year"}
	if r.State == FolderImported {
		// Until then the row keeps what recordAdded wrote.
		columns = append(columns, "title_id", "interrupted")
	}
	_, err := s.store.db.NewUpdate().Model(&r).Column(columns...).WherePK().Exec(ctx)
	if err != nil {
		return fmt.Errorf("record folder %s: %w", r.Path, err)
	}
	return nil
}

func setScan(ctx context.Context, idb bun.IDB, id uuid.UUID, state ScanState, message string) error {
	_, err := idb.NewRaw("UPDATE folder_scans SET state = ?, message = ?, updated_at = now() WHERE id = ?", state, message, id).Exec(ctx)
	return err
}

// giveUpScan records that a scan's job failed for good, so that the page
// doesn't wait for it forever.
func (s *Service) giveUpScan(ctx context.Context, id uuid.UUID, cause error) error {
	why := "it failed several times; the log says why"
	if r, ok := IsRefused(cause); ok {
		why = r.Reason
	}
	_, err := s.store.db.NewRaw("UPDATE folder_scan_rows SET state = ?, message = ? WHERE scan_id = ? AND state IN (?, ?)",
		FolderFailed, "the import stopped before this folder was done; import it again", id, FolderWaiting, FolderImporting).Exec(ctx)
	return errors.Join(err, setScan(ctx, s.store.db, id, ScanFailed, why))
}
