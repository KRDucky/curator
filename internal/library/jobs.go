package library

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/metadata"
)

// Job kinds. Work on folders and files runs only as jobs (CLAUDE.md).
const (
	JobAdopt         = "library.adopt"          // one folder
	JobScan          = "library.scan"           // a root folder: adopt every folder no title owns
	JobRescanTitle   = "library.rescan-title"   // one title's files
	JobRescanLibrary = "library.rescan-library" // every title in a library
)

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

// RegisterJobs registers the library's job handlers.
func (s *Service) RegisterJobs(r *jobs.Runner) {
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
