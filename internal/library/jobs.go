package library

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
)

// Job kinds. Work on folders and files runs only as jobs (CLAUDE.md).
const (
	JobAirings        = "library.anilist-airings"
	JobRetryUnmatched = "library.retry-unmatched"
	JobAdopt          = "library.adopt"          // one folder
	JobScan           = "library.scan"           // a root folder: adopt every folder no title owns
	JobLookFolder     = "library.look"           // list what a root folder holds, adding nothing
	JobImportFolder   = "library.import-folder"  // add the folders the user chose from that list
	JobCheckFiles     = "library.check-files"    // look up files of scanned folders at AniDB
	JobRescanTitle    = "library.rescan-title"   // one title's files
	JobRescanLibrary  = "library.rescan-library" // every title in a library
	JobChangeSource   = "library.change-source"  // another metadata source, with its folder rename
	JobProbe          = "library.probe"          // reads what files hold, every half minute
	JobAniDBEpisodes  = "library.anidb-episodes" // one AniList title's episodes, from AniDB or AniList
	JobAniList        = "library.anilist"        // queues the AniList series that may have new episodes
	JobEpisodeReview  = "library.episode-review" // previews one title's episodes from the library's episode source
	JobEpisodeApply   = "library.episode-apply"  // applies that preview
	JobRefresh        = "library.refresh"        // queues a refresh of every title
	JobRefreshTitle   = "library.refresh-title"  // one title's details and episodes
	JobNFOExport      = "library.nfo-export"     // write enabled or explicitly requested sidecars
)

// aniListEvery is how often AniList series are looked at again. Their details
// are kept for days, so most runs ask AniList nothing.
const aniListEvery = 6 * time.Hour

// refreshEvery is how often titles are brought up to date. The provider's
// answers are kept for days, so most of them ask it nothing.
const refreshEvery = 24 * time.Hour

type adoptPayload struct {
	Path    string           `json:"path"`
	Library metadata.Library `json:"library,omitempty"`
}

type scanPayload struct {
	RootFolder uuid.UUID `json:"rootFolder"`
}

type rescanTitlePayload struct {
	Title uuid.UUID `json:"title"`
}

type rescanLibraryPayload struct {
	Library metadata.Library `json:"library"`
}

// ScheduleJobs queues each recurring job once.
func (s *Service) ScheduleJobs(ctx context.Context) error {
	if s.airings != nil {
		if err := jobs.EnsureScheduled(ctx, s.store.db, JobAirings, time.Now()); err != nil {
			return err
		}
	}
	if err := jobs.EnsureScheduled(ctx, s.store.db, JobAniList, time.Now()); err != nil {
		return err
	}
	if err := jobs.EnsureScheduled(ctx, s.store.db, JobRefresh, time.Now().Add(30*time.Minute)); err != nil {
		return err
	}
	return jobs.EnsureScheduled(ctx, s.store.db, JobProbe, time.Now())
}

// RegisterJobs registers the library's job handlers.
func (s *Service) RegisterJobs(r *jobs.Runner) {
	if s.airings != nil {
		r.Register(JobAirings, func(ctx context.Context, job *jobs.Job) error {
			if err := jobs.ScheduleNext(ctx, s.store.db, job, time.Now().Add(time.Minute)); err != nil {
				return err
			}
			return s.refreshAirings(ctx)
		})
	}
	r.Register(JobProbe, func(ctx context.Context, job *jobs.Job) error {
		// The next run comes first, so that a failing one doesn't end them.
		if err := jobs.ScheduleNext(ctx, s.store.db, job, time.Now().Add(probeEvery)); err != nil {
			return err
		}
		return s.probeFiles(ctx, probeFor)
	})
	r.Register(JobAniList, func(ctx context.Context, job *jobs.Job) error {
		if err := jobs.ScheduleNext(ctx, s.store.db, job, time.Now().Add(aniListEvery)); err != nil {
			return err
		}
		return s.queueAniList(ctx)
	})
	r.Register(JobRefresh, func(ctx context.Context, job *jobs.Job) error {
		if err := jobs.ScheduleNext(ctx, s.store.db, job, time.Now().Add(refreshEvery)); err != nil {
			return err
		}
		return s.queueRefreshes(ctx)
	})
	r.Register(JobRefreshTitle, func(ctx context.Context, job *jobs.Job) error {
		var p rescanTitlePayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		return jobError(s.refreshTitle(ctx, p.Title))
	})
	r.Register(JobRetryUnmatched, func(ctx context.Context, job *jobs.Job) error {
		var p retryPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		return jobError(s.retryUnmatched(ctx, p))
	})
	r.Register(JobAdopt, func(ctx context.Context, job *jobs.Job) error {
		var p adoptPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		_, err := s.AdoptFolder(ctx, p.Path, p.Library)
		return jobError(err)
	})
	r.Register(JobScan, func(ctx context.Context, job *jobs.Job) error {
		var p scanPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		_, err := s.ScanRootFolder(ctx, p.RootFolder)
		return jobError(err)
	})
	for kind, run := range map[string]func(context.Context, uuid.UUID) error{
		JobLookFolder: s.lookFolder, JobImportFolder: s.importFolders,
	} {
		r.RegisterWithCleanup(kind, func(ctx context.Context, job *jobs.Job) error {
			var p folderScanPayload
			if err := job.Decode(&p); err != nil {
				return jobs.Permanent(err)
			}
			err := run(ctx, p.Scan)
			_, refused := IsRefused(err)
			if err != nil && ctx.Err() == nil && (refused || job.Attempt >= job.MaxAttempts) {
				err = errors.Join(err, s.giveUpScan(ctx, p.Scan, err))
			}
			return jobError(err)
		}, interruptedFolderJob)
	}
	r.RegisterWithCleanup(JobCheckFiles, func(ctx context.Context, job *jobs.Job) error {
		var p folderScanPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		err := s.checkFiles(ctx, p.Scan)
		if err != nil && ctx.Err() == nil && job.Attempt >= job.MaxAttempts {
			err = errors.Join(err, s.endFileCheck(ctx, p.Scan, fileCheckFailed))
		}
		return jobError(err)
	}, interruptedFolderJob)
	r.Register(JobRescanTitle, func(ctx context.Context, job *jobs.Job) error {
		var p rescanTitlePayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		_, err := s.RescanTitle(ctx, p.Title)
		return jobError(err)
	})
	r.Register(JobRescanLibrary, func(ctx context.Context, job *jobs.Job) error {
		var p rescanLibraryPayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		if !validLibrary(p.Library) {
			return jobs.Permanent(fmt.Errorf("unknown library %q", p.Library))
		}
		_, err := s.RescanLibrary(ctx, p.Library)
		return jobError(err)
	})
	r.Register(JobAniDBEpisodes, func(ctx context.Context, job *jobs.Job) error {
		var p rescanTitlePayload
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		t, err := s.store.Title(ctx, p.Title)
		if errors.Is(err, ErrNoTitle) {
			return nil
		}
		if err != nil {
			return err
		}
		_, note, err := s.syncAniList(ctx, t)
		if err == nil {
			s.log.Info("episodes of an AniList series", "title", t.Name, "result", note)
		}
		return jobError(err)
	})
	for kind, run := range map[string]func(context.Context, uuid.UUID) error{
		JobEpisodeReview: s.reviewEpisodes, JobEpisodeApply: s.applyEpisodeReview,
	} {
		r.Register(kind, func(ctx context.Context, job *jobs.Job) error {
			var p rescanTitlePayload
			if err := job.Decode(&p); err != nil {
				return jobs.Permanent(err)
			}
			err := run(ctx, p.Title)
			if err != nil && ctx.Err() == nil && job.Attempt >= job.MaxAttempts {
				err = errors.Join(err, s.giveUpReview(ctx, p.Title))
			}
			return jobError(err)
		})
	}
	r.Register(JobChangeSource, func(ctx context.Context, job *jobs.Job) error {
		var p SourceChange
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		return jobError(s.ChangeSource(ctx, p))
	})
	r.Register(JobNFOExport, func(ctx context.Context, job *jobs.Job) error {
		var p NFOExportRequest
		if err := job.Decode(&p); err != nil {
			return jobs.Permanent(err)
		}
		out, err := s.ExportNFO(ctx, p)
		for _, note := range out.Notes {
			s.log.Info("NFO export", "title", p.Title, "note", note)
		}
		return jobError(err)
	})

}

const fileCheckFailed = "the check of its files failed; the log says why"

// interruptedFolderJob mirrors giveUpScan and endFileCheck in the transaction
// failing the job. The worker may have finished its work just before it died.
func interruptedFolderJob(ctx context.Context, tx bun.Tx, job *jobs.Job) error {
	var p folderScanPayload
	if err := job.Decode(&p); err != nil || p.Scan == uuid.Nil {
		return nil // no identifiable scan
	}
	var scan FolderScan
	q := tx.NewSelect().Model(&scan).Column("id").Where("id = ?", p.Scan)
	switch job.Kind {
	case JobLookFolder:
		q = q.Where("state = ?", ScanLooking)
	case JobImportFolder:
		q = q.Where("state = ?", ScanImporting)
	case JobCheckFiles: // checks can continue while other folders are imported
	default:
		return nil
	}
	if err := q.For("UPDATE").Scan(ctx); db.IsNoRows(err) {
		return nil // the scan moved on or was replaced
	} else if err != nil {
		return err
	}
	// Another import can use the same scan. A paused file check can also
	// have scheduled its successor before the worker vanished.
	active, err := tx.NewSelect().Table("jobs").Where("kind = ? AND id <> ? AND state IN ('pending', 'running')", job.Kind, job.ID).
		Where("payload->>'scan' = ?", p.Scan.String()).Exists(ctx)
	if err != nil || active {
		return err
	}
	if job.Kind == JobCheckFiles {
		_, err := tx.NewRaw(`UPDATE folder_scan_rows SET file_check = 'done', check_note = ?
			WHERE scan_id = ? AND file_check = 'waiting'`, fileCheckFailed, p.Scan).Exec(ctx)
		return err
	}
	if _, err := tx.NewRaw(`UPDATE folder_scan_rows SET state = ?, message = ? WHERE scan_id = ? AND state IN (?, ?)`,
		FolderFailed, "the import stopped before this folder was done; import it again", p.Scan, FolderWaiting, FolderImporting).Exec(ctx); err != nil {
		return err
	}
	return setScan(ctx, tx, p.Scan, ScanFailed, "it failed several times; the log says why")
}

// jobError makes refusals permanent: retrying won't change the answer.
func jobError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := IsRefused(err); ok || errors.Is(err, ErrNoTitle) {
		return jobs.Permanent(err)
	}
	return err
}

// QueueAdopt queues adopting one folder into lib ("" for the library of
// the root folder it's in).
func (s *Service) QueueAdopt(ctx context.Context, path string, lib metadata.Library) (uuid.UUID, error) {
	p, err := CleanFolder(path)
	if err != nil {
		return uuid.Nil, err
	}
	if lib != "" && !validLibrary(lib) {
		return uuid.Nil, fmt.Errorf("unknown library %q", lib)
	}
	return jobs.Enqueue(ctx, s.store.db, JobAdopt, adoptPayload{Path: p, Library: lib})
}

// QueueScan queues scanning a root folder.
func (s *Service) QueueScan(ctx context.Context, rootFolder uuid.UUID) (uuid.UUID, error) {
	return jobs.Enqueue(ctx, s.store.db, JobScan, scanPayload{RootFolder: rootFolder})
}

// QueueRescanTitle queues rescanning one title's files.
func (s *Service) QueueRescanTitle(ctx context.Context, title uuid.UUID) (uuid.UUID, error) {
	return jobs.Enqueue(ctx, s.store.db, JobRescanTitle, rescanTitlePayload{Title: title})
}

// QueueRescanLibrary queues rescanning every title in a library.
func (s *Service) QueueRescanLibrary(ctx context.Context, lib metadata.Library) (uuid.UUID, error) {
	if !validLibrary(lib) {
		return uuid.Nil, fmt.Errorf("unknown library %q", lib)
	}
	return jobs.Enqueue(ctx, s.store.db, JobRescanLibrary, rescanLibraryPayload{Library: lib})
}

// QueueChangeSource queues applying a previewed change of source. The job is
// run again if Curator stops in the middle of it.
func (s *Service) QueueChangeSource(ctx context.Context, c SourceChange) (uuid.UUID, error) {
	return jobs.Enqueue(ctx, s.store.db, JobChangeSource, c)
}

// QueueNFOExport queues a protected manual export or approved regeneration.
func (s *Service) QueueNFOExport(ctx context.Context, req NFOExportRequest) (uuid.UUID, error) {
	if req.Title == uuid.Nil {
		return uuid.Nil, refuse("choose a title for NFO export")
	}
	if err := Live(ctx, s.store.db, req.Title); err != nil {
		return uuid.Nil, err
	}
	return jobs.Enqueue(ctx, s.store.db, JobNFOExport, req)
}

// queueAutomaticNFO is deliberately separate from the media transaction.
// Failure to queue a sidecar never rolls back a successful media operation.
func (s *Service) queueAutomaticNFO(ctx context.Context, t Title, notes *[]string) {
	if t.Staged {
		return
	}
	cfg, err := s.store.NFOSettings(ctx, t.Library)
	if err == nil && !cfg.AutoWrite {
		return
	}
	if err == nil {
		_, err = s.QueueNFOExport(ctx, NFOExportRequest{Title: t.ID, Regenerate: true, Automatic: true})
	}
	if err != nil {
		*notes = append(*notes, "NFO export could not be queued: "+err.Error())
		s.log.Warn("NFO export could not be queued", "title", t.ID, "error", err)
	}
}

// QueueNFOExportLibrary queues one independently retryable job per title.
func (s *Service) QueueNFOExportLibrary(ctx context.Context, lib metadata.Library, regenerate bool) ([]uuid.UUID, error) {
	if !validLibrary(lib) {
		return nil, fmt.Errorf("unknown library %q", lib)
	}
	titles, err := s.store.Titles(ctx, lib)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, title := range titles {
		if title.Staged {
			continue
		}
		id, err := s.QueueNFOExport(ctx, NFOExportRequest{Title: title.ID, Regenerate: regenerate})
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// FilesImported follows up on files that an import recorded for a title.
func (s *Service) FilesImported(ctx context.Context, title uuid.UUID) {
	t, err := s.store.Title(ctx, title)
	if err != nil {
		s.log.Warn("NFO export could not be queued", "title", title, "error", err)
		return
	}
	var notes []string
	s.queueAutomaticNFO(ctx, t, &notes)
}
