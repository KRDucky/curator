package library

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/probe"
)

const (
	probeEvery = 30 * time.Second
	probeFor   = 25 * time.Second // then other jobs get their turn
	probeRetry = time.Hour        // after a failure that isn't the file's fault
)

// Prober reads what a file holds. probe.Prober is one.
type Prober interface {
	File(ctx context.Context, path string) (probe.Info, error)
}

// Probed is what ffprobe found in the file as it is now, or nil.
func (f MediaFile) Probed() *probe.Info {
	var i *probe.Info
	if f.ProbeNeeded || len(f.Probe) == 0 || json.Unmarshal(f.Probe, &i) != nil {
		return nil
	}
	return i
}

// probeFiles reads files that haven't been read as they are now, the newest
// first, until there are none or the time is over. A slow file can make a run
// outlast the time to the next, which then leaves the work to it.
func (s *Service) probeFiles(ctx context.Context, most time.Duration) error {
	if !s.probing.TryLock() {
		return nil
	}
	defer s.probing.Unlock()
	conf, err := s.store.Confiner(ctx)
	if err != nil {
		return err
	}
	for end := time.Now().Add(most); time.Now().Before(end); {
		var f MediaFile
		err := s.store.db.NewSelect().Model(&f).Where("probe_needed AND missing_since IS NULL").
			Where("probe_after IS NULL OR probe_after <= ?", s.now()).Order("id DESC").Limit(1).Scan(ctx)
		if db.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.probeFile(ctx, conf, f); err != nil {
			return err
		}
	}
	return nil
}

// probeFile reads one file and stores what it found, or why it couldn't.
func (s *Service) probeFile(ctx context.Context, conf *Confiner, f MediaFile) error {
	info, st, err := s.look(ctx, conf, f.Path)
	// A rescan may have recorded another file under this path meanwhile.
	q := s.store.db.NewUpdate().Model((*MediaFile)(nil)).
		Where("id = ? AND path = ? AND size = ? AND modified_at = ?", f.ID, f.Path, f.Size, f.ModifiedAt)
	var e *probe.Error
	switch {
	case err == nil:
		raw, err := json.Marshal(info)
		if err != nil {
			return err
		}
		q = q.Set("probe = ?::jsonb, probe_error = '', probe_needed = false, probe_after = NULL", string(raw))
	case errors.As(err, &e):
		s.log.Warn("file not probed", "path", f.Path, "reason", e.Reason)
		q = q.Set("probe = NULL, probe_error = ?, probe_needed = ?, probe_after = ?", e.Reason, !e.Broken, s.now().Add(probeRetry))
	default:
		return err
	}
	if st != nil {
		// What was found belongs to the file as it was then.
		q = q.Set("size = ?, modified_at = ?", st.Size(), st.ModTime().UTC())
	}
	_, err = q.Exec(ctx)
	return err
}

// look reads a file. st is nil if the file can't be looked at, or changed
// meanwhile.
func (s *Service) look(ctx context.Context, conf *Confiner, path string) (info probe.Info, st os.FileInfo, err error) {
	real, err := conf.Check(path)
	if err != nil {
		if r, ok := IsRefused(err); ok {
			return info, nil, &probe.Error{Reason: r.Reason}
		}
		return info, nil, &probe.Error{Reason: "the file can't be looked at: " + err.Error()}
	}
	before, err := os.Stat(real)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return info, nil, &probe.Error{Reason: "the file isn't there any more; the next rescan marks it missing"}
	case err != nil:
		return info, nil, &probe.Error{Reason: "the file can't be looked at: " + err.Error()}
	case !before.Mode().IsRegular():
		return info, nil, &probe.Error{Reason: "it isn't a regular file"}
	}
	info, err = s.prober.File(ctx, real)
	var e *probe.Error
	if err != nil && !errors.As(err, &e) {
		return info, nil, err
	}
	after, serr := os.Stat(real)
	if serr != nil || !os.SameFile(before, after) || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return info, nil, &probe.Error{Reason: "the file changed while Curator read it; it's read again later"}
	}
	return info, before, err
}
