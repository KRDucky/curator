package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/KRDucky/curator/internal/metadata"
)

// RescanResult says what rescanning a title found.
type RescanResult struct {
	Title      Title
	folderRead bool
	FileCounts
	Missing  int // recorded files now gone
	Returned int // files marked missing that are back
	Changed  int // files with a new size or modified time (probed again later)
	Notes    []string
}

// RescanTitle compares a title's recorded files with its folder: new files
// are recorded (or kept as unmatched), missing ones are marked missing, and
// a changed size or modified time is noted for ffprobe. A missing file no
// longer counts as having its episode, so the episode is wanted again (the
// "When a file disappears" default). Nothing on disk changes.
func (s *Service) RescanTitle(ctx context.Context, id uuid.UUID) (res RescanResult, err error) {
	err = s.store.HoldFiles(ctx, id, func(ctx context.Context) error {
		res, err = s.rescanTitle(ctx, id)
		return err
	})
	if err != nil || !res.folderRead || res.Title.Kind != metadata.Series || res.Title.EpisodeSource().Provider != metadata.AniList {
		return res, err
	}
	if err := s.store.filesRead(ctx, id); err != nil {
		return res, err
	}
	// An AniList series gets its episodes once its files are known.
	eps, err := s.store.Episodes(ctx, id)
	if err != nil || slices.ContainsFunc(eps, func(e Episode) bool { return !e.Pending }) {
		return res, err
	}
	_, note, err := s.syncAniListOrLater(ctx, res.Title, true)
	if r, ok := IsRefused(err); ok {
		note, err = "Its episodes weren't added: "+r.Reason, nil
	}
	if note != "" {
		res.Notes = append(res.Notes, note)
	}
	return res, err
}

func (s *Service) rescanTitle(ctx context.Context, id uuid.UUID) (RescanResult, error) {
	var res RescanResult
	t, err := s.store.Title(ctx, id)
	if err != nil {
		return res, err
	}
	res.Title = t
	var rf RootFolder
	if err := s.store.db.NewSelect().Model(&rf).Where("id = ?", t.RootFolderID).Scan(ctx); err != nil {
		return res, err
	}
	have, err := s.store.Files(ctx, t.ID)
	if err != nil {
		return res, err
	}
	now := s.now().UTC()

	var found []foundFile
	if st, err := os.Stat(t.Path); err != nil || !st.IsDir() {
		// The whole folder is gone (or the volume isn't mounted): every
		// file is missing, and nothing new can be found.
		res.Notes = append(res.Notes, fmt.Sprintf("%s isn't there; check the volume is mounted", t.Path))
	} else {
		conf, err := s.store.Confiner(ctx)
		if err != nil {
			return res, err
		}
		var skipped int
		found, skipped, err = walkTitle(ctx, conf, t.Path, &res.Notes)
		res.Skipped += skipped
		res.folderRead = err == nil
		if err != nil {
			return res, err
		}
	}
	onDisk := make(map[string]foundFile, len(found))
	for _, f := range found {
		onDisk[f.path] = f
	}

	for _, f := range have {
		d, ok := onDisk[f.Path]
		q := s.store.db.NewUpdate().Model((*MediaFile)(nil)).Where("id = ?", f.ID)
		switch {
		case !ok && f.MissingSince.IsZero():
			q = q.Set("missing_since = ?", now)
			res.Missing++
		case !ok:
			continue
		case !f.MissingSince.IsZero():
			q = q.Set("missing_since = NULL")
			res.Returned++
			if fileChanged(d, f) {
				q = q.Set("size = ?, modified_at = ?, probe_needed = true, probe_error = '', probe_after = NULL", d.size, d.mod.UTC())
				res.Changed++
			}
		case fileChanged(d, f):
			q = q.Set("size = ?, modified_at = ?, probe_needed = true, probe_error = '', probe_after = NULL", d.size, d.mod.UTC())
			res.Changed++
		default:
			continue
		}
		if _, err := q.Exec(ctx); err != nil {
			return res, fmt.Errorf("update %s: %w", f.Path, err)
		}
	}

	// Existing files keep their episode associations, but their local NFO
	// evidence is reviewed again; edits may create a Needs you entry.
	if err := s.addFiles(ctx, rf, t, found, &res.FileCounts, &res.Notes); err != nil {
		return res, err
	}

	// Unmatched files of this title that are gone are forgotten.
	var stale []Unmatched
	if err := s.store.db.NewSelect().Model(&stale).Where("title_id = ?", t.ID).Scan(ctx); err != nil {
		return res, err
	}
	for _, u := range stale {
		if _, ok := onDisk[u.Path]; !ok {
			if _, err := s.store.db.NewDelete().Model((*Unmatched)(nil)).Where("id = ?", u.ID).Exec(ctx); err != nil {
				return res, err
			}
		}
	}
	if res.Files+res.Returned+res.Changed > 0 {
		s.queueAutomaticNFO(ctx, t, &res.Notes)
	}
	if res.Missing+res.Returned+res.Changed+res.Files+res.Unmatched > 0 {
		s.log.Info("title rescanned", "title", t.Name, "new", res.Files, "missing", res.Missing,
			"returned", res.Returned, "changed", res.Changed, "unmatched", res.Unmatched)
	}
	return res, nil
}

// fileChanged compares a file on disk with its record, to the microsecond
// PostgreSQL keeps.
func fileChanged(d foundFile, f MediaFile) bool {
	return d.size != f.Size || !d.mod.Truncate(time.Microsecond).Equal(f.ModifiedAt.Truncate(time.Microsecond))
}

// RescanLibrary rescans every title in a library. A title that can't be
// rescanned is noted and the rest carry on.
func (s *Service) RescanLibrary(ctx context.Context, lib metadata.Library) ([]RescanResult, error) {
	ts, err := s.store.Titles(ctx, lib)
	if err != nil {
		return nil, err
	}
	out := make([]RescanResult, 0, len(ts))
	for _, t := range ts {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		r, err := s.RescanTitle(ctx, t.ID)
		if err != nil {
			if errors.Is(err, ErrNoTitle) {
				continue // deleted meanwhile
			}
			if _, ok := IsRefused(err); !ok {
				return out, err
			}
			r.Notes = append(r.Notes, err.Error())
		}
		out = append(out, r)
	}
	return out, nil
}
