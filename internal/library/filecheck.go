package library

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
	anidbapi "github.com/KRDucky/curator/internal/metadata/anidb"
)

// Checking files at AniDB helps a folder import (folderimport.go) to tell which
// anime a folder is. AniDB knows released files by their hash, whatever they're
// called. One file of a folder is enough for that. It takes a full read of the
// file and a slow question, so it runs after the list is there, as its own job.
// Its answer is evidence like any other: where it contradicts the rest, the
// user decides (DESIGN.md "AniDB").

// AniDBFiles looks up files at AniDB; *anidbapi.Service satisfies it.
type AniDBFiles interface {
	// FileMode says which folders to check; why says why none can be.
	FileMode(ctx context.Context) (mode anidbapi.FileMode, why string, err error)
	// AnimeOfFile is the AniDB ID of a file's anime; 0: AniDB doesn't know it.
	// A *anidbapi.Paused means not now.
	AnimeOfFile(ctx context.Context, path string) (int, error)
	// EndFiles ends a series of files.
	EndFiles(ctx context.Context)
}

// FileCheck says where the check of a folder's file is.
type FileCheck string

const (
	CheckNone    FileCheck = ""
	CheckWaiting FileCheck = "waiting"
	CheckDone    FileCheck = "done"
	CheckMatched FileCheck = "matched" // the folder's title comes from it
)

// originFile marks evidence from a file's hash.
const originFile = "file check"

// fileCheckMode says which folders of a scan to check: none unless the user
// wants it and it can be done.
func (s *Service) fileCheckMode(ctx context.Context, rf RootFolder) (anidbapi.FileMode, error) {
	if s.files == nil || !rf.Library.Anime() {
		return anidbapi.FilesOff, nil
	}
	mode, why, err := s.files.FileMode(ctx)
	if err != nil || mode == anidbapi.FilesOff {
		return anidbapi.FilesOff, err
	}
	if why != "" {
		s.log.Warn("files aren't checked at AniDB", "reason", why)
		return anidbapi.FilesOff, nil
	}
	return mode, nil
}

// queueFileCheck queues the check of a scan's folders.
func queueFileCheck(ctx context.Context, tx bun.Tx, mode anidbapi.FileMode, scan uuid.UUID) error {
	if mode == anidbapi.FilesOff {
		return nil
	}
	res, err := tx.NewRaw(`UPDATE folder_scan_rows SET file_check = 'waiting'
		WHERE scan_id = ? AND file_check = '' AND files > 0 AND (state = 'unsure' OR state = 'found' AND ?)`, scan, mode == anidbapi.FilesAll).Exec(ctx)
	if err != nil {
		return fmt.Errorf("queue file check: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = jobs.Enqueue(ctx, tx, JobCheckFiles, folderScanPayload{scan})
	return err
}

// ResumeFileChecks brings forward only the jobs delayed by this login pause.
// Their scan rows stay waiting until the worker checks them.
func ResumeFileChecks(ctx context.Context, tx bun.Tx, until time.Time) error {
	_, err := tx.NewRaw(`UPDATE jobs SET run_at = now(), updated_at = now()
		WHERE kind = ? AND state = 'pending' AND run_at = ? AND run_at > now()`, JobCheckFiles, until).Exec(ctx)
	return err
}

// endFileCheck gives up on the folders that still wait.
func (s *Service) endFileCheck(ctx context.Context, scan uuid.UUID, why string) error {
	_, err := s.store.db.NewRaw("UPDATE folder_scan_rows SET file_check = 'done', check_note = ? WHERE scan_id = ? AND file_check = 'waiting'", why, scan).Exec(ctx)
	return err
}

// checkFiles is the job that checks the waiting folders of a scan. During a
// pause it comes back later. A newer scan, or the user's import, goes first.
func (s *Service) checkFiles(ctx context.Context, id uuid.UUID) error {
	if s.files == nil {
		return s.endFileCheck(ctx, id, "")
	}
	mode, why, err := s.files.FileMode(ctx)
	if err != nil {
		return err
	}
	if mode == anidbapi.FilesOff || why != "" {
		return s.endFileCheck(ctx, id, "")
	}
	var rf RootFolder
	err = s.store.db.NewSelect().Model(&rf).Where("id = (SELECT root_folder_id FROM folder_scans WHERE id = ?)", id).Scan(ctx)
	if db.IsNoRows(err) {
		return nil // replaced by a newer scan
	}
	if err != nil {
		return err
	}
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return err
	}
	defer s.files.EndFiles(ctx)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var r FolderRow
		// The ones without a title first. Folders that were imported meanwhile
		// are left alone.
		err := s.store.db.NewSelect().Model(&r).Where("scan_id = ? AND file_check = 'waiting' AND state IN ('found', 'unsure')", id).
			OrderExpr(`state = 'found', path COLLATE "C"`).Limit(1).Scan(ctx)
		if db.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		before := r.State
		err = s.checkFile(ctx, conf, rf, &r)
		var pause *anidbapi.Paused
		if errors.As(err, &pause) {
			_, err := jobs.Enqueue(ctx, s.store.db, JobCheckFiles, folderScanPayload{id}, jobs.RunAt(pause.Until))
			return err
		}
		if err != nil {
			return err
		}
		if r.FileCheck == CheckWaiting {
			r.FileCheck = CheckDone
		}
		res, err := s.store.db.NewUpdate().Model(&r).
			Column("provider", "provider_id", "name", "year", "matched_by", "reason", "candidates", "state", "file_check", "check_note").
			WherePK().Where("state = ? AND file_check = 'waiting'", before).Exec(ctx)
		if err != nil {
			return fmt.Errorf("record file check of %s: %w", r.Path, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// The folder changed during the lookup. Keep the newer choice,
			// but don't ask again if the row is still in the waiting list.
			_, err := s.store.db.NewRaw(`UPDATE folder_scan_rows SET file_check = 'done'
				WHERE id = ? AND file_check = 'waiting' AND state IN ('found', 'unsure')`, r.ID).Exec(ctx)
			if err != nil {
				return fmt.Errorf("finish file check of %s: %w", r.Path, err)
			}
		}
	}
}

// checkFile looks up one file of a folder and says in r what it changes.
func (s *Service) checkFile(ctx context.Context, conf *Confiner, rf RootFolder, r *FolderRow) error {
	files, _, err := walkTitle(ctx, conf, r.Path, new([]string))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// The smallest one: any file says which anime it is, and it's read whole.
	var pick *foundFile
	for i, f := range files {
		if IsVideo(f.rel) && extraReason(f.rel) == "" && f.size > 0 && (pick == nil || f.size < pick.size) {
			pick = &files[i]
		}
	}
	if err != nil || pick == nil {
		r.CheckNote = "no file in it could be checked at AniDB"
		return nil
	}
	name := filepath.Base(pick.path)
	// The resolved path: a link put there since the walk isn't followed.
	at, err := conf.Check(pick.path)
	if err != nil {
		r.CheckNote = fmt.Sprintf("%q couldn't be checked at AniDB: %v", name, err)
		return nil
	}
	aid, err := s.files.AnimeOfFile(ctx, at)
	var pause *anidbapi.Paused
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &pause) || errors.Is(err, anidbapi.ErrFileCheckState):
		return err
	case err != nil:
		r.CheckNote = fmt.Sprintf("%q couldn't be checked at AniDB: %v", name, err)
		return nil
	case aid == 0:
		r.CheckNote = fmt.Sprintf("AniDB doesn't know %q", name)
		return nil
	}
	is := metadata.ID{Provider: metadata.AniDB, Value: strconv.Itoa(aid)}
	folder := ReadFolderName(filepath.Base(r.Path), rf.Library.Kind())
	ev := []Evidence{{ID: is, Scope: ScopeTitle, Origin: originFile, Component: name, Tag: tagText(is)}}
	match, _, err := s.sureMatch(ctx, conf, rf, r.Path, rf.Library, folder, ev)
	if err != nil {
		return err
	}
	r.CheckNote = fmt.Sprintf("AniDB knows %q as %s", name, tagText(is))
	if !match.Found {
		// It contradicts an ID in a name or NFO, or leads nowhere.
		if match.Conflict || len(match.Candidates) > 0 {
			r.unsure(match.Reason, match.Candidates)
			return nil
		}
		r.CheckNote += ", but that leads to no title here: " + match.Reason
		return nil
	}
	item, m, err := s.meta.Get(ctx, rf.Library.Kind(), match.ID)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.CheckNote += fmt.Sprintf(", but its details couldn't be fetched: %v", err)
		return nil
	}
	if r.State == FolderFound {
		if r.match() == match.ID || item.Has(r.match()) {
			return nil // both say the same
		}
		r.unsure(fmt.Sprintf("its name says %s, but AniDB knows %q as %s; pick one",
			nameYear(metadata.Title{Name: r.Name, Year: r.Year}), name, nameYear(m)),
			[]Candidate{{ID: r.match(), Name: r.Name, Year: r.Year}, {ID: match.ID, Name: m.Name, Year: m.Year}})
		return nil
	}
	named, err := s.nameSaysOther(ctx, conf, rf, r.Path, folder, &item)
	if err != nil {
		return err
	}
	if len(named) > 0 {
		var names []string
		for _, c := range named {
			names = append(names, nameYear(metadata.Title{Name: c.Name, Year: c.Year}))
		}
		r.unsure(fmt.Sprintf("its name could be %s, but AniDB knows %q as %s; pick one", strings.Join(names, " or "), name, nameYear(m)),
			append(named, Candidate{ID: match.ID, Name: m.Name, Year: m.Year}))
		return nil
	}
	r.State, r.FileCheck, r.Reason, r.MatchedBy = FolderFound, CheckMatched, "", "file known to AniDB as "+tagText(is)
	r.Provider, r.ProviderID, r.Name, r.Year = match.ID.Provider, match.ID.Value, m.Name, m.Year
	return nil
}

// nameSaysOther gives the titles that the name of an unsure folder points at,
// when none of them is item. A name that no title has says nothing.
func (s *Service) nameSaysOther(ctx context.Context, conf *Confiner, rf RootFolder, dir string, folder FolderName, item *metadata.Item) ([]Candidate, error) {
	by, _, err := s.sureMatch(ctx, conf, rf, dir, rf.Library, folder, nil)
	if err != nil || by.unnamed {
		return nil, err
	}
	l, err := s.newLookup(ctx, rf.Library)
	if err != nil {
		return nil, err
	}
	out := by.Candidates
	if len(out) == 0 && by.ID != (metadata.ID{}) { // a later part of a series
		out = []Candidate{{ID: by.ID, Name: tagText(by.ID)}}
	}
	for i, c := range out {
		same, r, err := l.leadsTo(ctx, item, c.ID)
		if err != nil || same {
			return nil, err
		}
		if r.found && len(r.also) == 0 {
			out[i].Name, out[i].Year = r.title.Name, r.title.Year
		}
	}
	return out, nil
}

// unsure leaves the title to the user.
func (r *FolderRow) unsure(reason string, cands []Candidate) {
	if cands == nil {
		cands = []Candidate{}
	}
	r.State, r.Reason, r.Candidates = FolderUnsure, reason, cands
	r.Provider, r.ProviderID, r.Name, r.Year, r.MatchedBy = "", "", "", 0, ""
}
