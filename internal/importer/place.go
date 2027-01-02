package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/downloadclient"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/profile"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/transfer"
)

// recycle is the folder in each root folder for files that made way for a
// better one. Folders with a leading dot aren't scanned.
const recycle = ".curator-recycle"

// importFile is a file of an import. Its row is written before the disk is
// touched, so an interrupted import can be finished.
type importFile struct {
	bun.BaseModel `bun:"table:import_files"`

	ID          uuid.UUID            `bun:"id,pk,type:uuid"`
	DownloadID  uuid.UUID            `bun:"download_id,type:uuid"`
	Source      string               `bun:"source"`
	Size        int64                `bun:"size"`
	ModifiedAt  time.Time            `bun:"modified_at"`
	Root        string               `bun:"root"`
	Target      string               `bun:"target"`
	Kind        kind                 `bun:"kind"`
	ReleaseName string               `bun:"release_name"`
	Method      library.ImportMethod `bun:"method"`
	Episodes    []uuid.UUID          `bun:"episodes,type:jsonb"`
	Parsed      json.RawMessage      `bun:"parsed,type:jsonb"`
	Replaces    []uuid.UUID          `bun:"replaces,type:jsonb"`
	State       string               `bun:"state"`
}

const (
	stPlanned  = "planned"
	stPlaced   = "placed" // it's in the library's folder
	stRecorded = "recorded"
)

func (f importFile) path() string { return filepath.Join(f.Root, f.Target) }

type recycled struct {
	bun.BaseModel `bun:"table:recycled_files"`

	ID          uuid.UUID `bun:"id,pk,type:uuid"`
	TitleID     uuid.UUID `bun:"title_id,type:uuid"`
	DownloadID  uuid.UUID `bun:"download_id,type:uuid"`
	Root        string    `bun:"root"`
	Was         string    `bun:"was"`
	Path        string    `bun:"path"`
	Size        int64     `bun:"size"`
	ReleaseName string    `bun:"release_name"`
	Moved       bool      `bun:"moved"`
}

// blocked is a reason to leave a download to the user.
type blocked string

func (b blocked) Error() string { return string(b) }

func block(format string, args ...any) error { return blocked(fmt.Sprintf(format, args...)) }

// bring imports a download whose files are ready, or goes on with an import
// that was interrupted. An error is worth another try.
func (s *Service) bring(ctx context.Context, id uuid.UUID) error {
	d, err := s.downloads.Download(ctx, id)
	if errors.Is(err, search.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.exclusive(ctx, d, true, func(ctx context.Context) error {
		if d, err = s.downloads.Download(ctx, id); err != nil || d.State != search.Importing {
			return err
		}
		if d.TitleID != nil {
			// With the title's folder half renamed, a new one could be made
			// beside it. The import is queued again soon.
			if open, err := s.renaming(ctx, *d.TitleID); open || err != nil {
				return err
			}
		}
		err := s.live(ctx, d)
		if library.IsStaged(err) {
			if d.InLibrary {
				return nil // it's queued again soon
			}
			err = blocked(err.Error())
		}
		if err == nil {
			err = s.advance(ctx, &d)
		}
		var b blocked
		if errors.As(err, &b) {
			d.State, d.Reason, d.Note = search.Blocked, string(b), ""
			s.log.Info("import needs a decision", "title", d.Title, "release", d.ReleaseName, "reason", d.Reason)
			_, err = s.downloads.Advance(ctx, d, search.Importing)
		}
		return err
	})
}

// live returns a *library.Staged while the files of a download's title have to
// stay as they are.
func (s *Service) live(ctx context.Context, d search.Download) error {
	if d.TitleID == nil {
		return nil
	}
	err := library.Live(ctx, s.db.Bun, *d.TitleID)
	if errors.Is(err, library.ErrNoTitle) {
		return nil // what is done with it then is for the caller
	}
	return err
}

// exclusive does something with a download while nobody else imports or
// removes one of the same title: each import decides by the files there, and
// a client mustn't delete what is being imported. Without wait it's refused if
// somebody does.
func (s *Service) exclusive(ctx context.Context, d search.Download, wait bool, do func(context.Context) error) error {
	key := "curator import " + d.ID.String()
	if d.TitleID != nil {
		key = "curator import " + d.TitleID.String()
	}
	err := s.db.Hold(ctx, key, wait, do)
	if errors.Is(err, db.ErrHeld) {
		return &decision.Refused{Reason: "Curator is importing files for " + d.Title + "; try again when it's done"}
	}
	return err
}

func (s *Service) advance(ctx context.Context, d *search.Download) error {
	rows, err := s.files(ctx, d.ID)
	if err != nil {
		return err
	}
	settings, there, err := s.settings(ctx, *d)
	if err != nil {
		return err
	}
	if !d.InLibrary {
		if len(rows) == 0 {
			p, err := s.prepare(ctx, *d)
			if err != nil {
				return err
			}
			if p.Problem != "" {
				return blocked(p.Problem)
			}
			if err := s.lay(ctx, *d, p, methodFor(*d, settings)); err != nil {
				return err
			}
			d.Note = strings.Join(p.Notes, "; ")
			if rows, err = s.files(ctx, d.ID); err != nil {
				return err
			}
		}
		if methodFor(*d, settings) == library.ImportCopy {
			// What the user is told to choose if some files can't be hardlinked.
			if _, err := s.db.Bun.ExecContext(ctx, "UPDATE import_files SET method = 'copy' WHERE download_id = ? AND state = ? AND method = 'hardlink'", d.ID, stPlanned); err != nil {
				return err
			}
			for i := range rows {
				if rows[i].State == stPlanned && rows[i].Method == library.ImportHardlink {
					rows[i].Method = library.ImportCopy
				}
			}
		}
		for i := range rows {
			err := s.place(ctx, *d, &rows[i], offLimits(rows[i].Source, settings.Mappings, there))
			if errors.Is(err, transfer.ErrHardlinkUnavailable) {
				return s.seedFirst(ctx, d, rows)
			}
			if err != nil {
				return err
			}
		}
		if err := s.queueSeasons(ctx, *d, rows); err != nil {
			return err
		}
		if err := s.downloads.RecordImport(ctx, *d, s.notify); err != nil {
			return err
		}
		d.InLibrary = true
		if s.imported != nil && d.TitleID != nil {
			s.imported(ctx, *d.TitleID)
		}

		if slices.ContainsFunc(rows, func(f importFile) bool { return f.Method == library.ImportHardlink }) {
			d.State = search.Seeding // until follow says that it's enough
			_, err := s.downloads.Advance(ctx, *d, search.Importing)
			return err
		}
	}
	if err := s.tidy(ctx, d, settings, rows); err != nil {
		return err
	}
	d.State, d.Reason, d.Left = search.Imported, "", 0
	s.log.Info("imported", "title", d.Title, "release", d.ReleaseName, "files", len(rows))
	_, err = s.downloads.Advance(ctx, *d, search.Importing)
	return err
}

func (s *Service) files(ctx context.Context, download uuid.UUID) ([]importFile, error) {
	var rows []importFile
	err := s.db.Bun.NewSelect().Model(&rows).Where("download_id = ?", download).Order("id").Scan(ctx)
	return rows, err
}

// settings are those of the download's client, or the defaults once it has
// been deleted from Curator, which there reports.
func (s *Service) settings(ctx context.Context, d search.Download) (_ downloadclient.Settings, there bool, _ error) {
	list, err := s.clients.List(ctx)
	if err != nil {
		return downloadclient.Settings{}, false, err
	}
	for _, c := range list {
		if d.ClientID != nil && c.ID == *d.ClientID {
			return c.Settings, true, nil
		}
	}
	return downloadclient.Settings{Import: downloadclient.Copy}, false, nil // nobody to tidy up
}

func methodFor(d search.Download, s downloadclient.Settings) library.ImportMethod {
	switch {
	case s.Import == downloadclient.Copy:
		return library.ImportCopy
	case s.Import == downloadclient.HardlinkNow && d.Protocol == profile.Torrent && !d.NoLink && !d.ImportNow:
		return library.ImportHardlink
	}
	return library.ImportMove
}

// lay writes down what an import will do.
func (s *Service) lay(ctx context.Context, d search.Download, p plan, method library.ImportMethod) error {
	rows := make([]importFile, len(p.Files))
	for i, f := range p.Files {
		parsed, err := json.Marshal(f.Parsed)
		if err != nil {
			return err
		}
		if f.Kind != kindVideo {
			parsed = []byte("{}")
		}
		rows[i] = importFile{ID: db.NewID(), DownloadID: d.ID, Source: f.Source, Size: f.Size, ModifiedAt: f.Modified, Root: f.Root, Target: f.Target,
			Kind: f.Kind, ReleaseName: f.ReleaseName, Method: method, Episodes: append([]uuid.UUID{}, f.Episodes...), Parsed: parsed,
			Replaces: append([]uuid.UUID{}, f.Replaces...), State: stPlanned}
	}
	_, err := s.db.Bun.NewInsert().Model(&rows).Exec(ctx)
	return err
}

// seedFirst gives up on hardlinking: the torrent moves once it has seeded.
func (s *Service) seedFirst(ctx context.Context, d *search.Download, rows []importFile) error {
	if slices.ContainsFunc(rows, func(f importFile) bool { return f.State != stPlanned }) {
		return block("Some files were hardlinked into the library, and others can't be; set the client to copy and try again")
	}
	if _, err := s.db.Bun.NewDelete().Model((*importFile)(nil)).Where("download_id = ?", d.ID).Exec(ctx); err != nil {
		return err
	}
	d.State, d.NoLink, d.Note = search.Seeding, true, noLink
	_, err := s.downloads.Advance(ctx, *d, search.Importing)
	return err
}

const noLink = "it can't be hardlinked into the library, which takes one filesystem and one mount, so it moves after seeding"

// sameTime allows for filesystems that store times coarsely.
func sameTime(a, b time.Time) bool { return a.Sub(b).Abs() <= 2*time.Second }

// place puts one file into the library and records it. It looks at what is
// there first, since an earlier try may have been stopped anywhere. off says
// why the download's own file may not be touched, if so.
func (s *Service) place(ctx context.Context, d search.Download, f *importFile, off string) error {
	if f.State == stRecorded {
		return nil
	}
	name := filepath.Base(f.Source)
	var src fs.FileInfo
	if off == "" {
		var err error
		if src, err = os.Lstat(f.Source); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	st, err := os.Lstat(f.path())
	switch {
	case err == nil && st.Mode().IsRegular() && st.Size() == f.Size && sameTime(st.ModTime(), f.ModifiedAt):
		// An earlier try got this far. The download's name for the same file
		// may still be there.
		if f.Method == library.ImportMove && src != nil && os.SameFile(src, st) {
			if err := os.Remove(f.Source); err != nil {
				return err
			}
		}
	case err == nil:
		return block("There's already a different file at %s", f.Target)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	case f.State == stPlaced:
		return block("%s was put into the library, and is gone from there", f.Target)
	case off != "":
		return blocked(off)
	case src == nil:
		return block("%s is gone from the download", name)
	case !src.Mode().IsRegular() || src.Size() != f.Size || !sameTime(src.ModTime(), f.ModifiedAt):
		return block("%s has changed since Curator looked at it", name)
	default:
		folder := filepath.Dir(f.Target)
		if _, err := transfer.Cleanup(ctx, f.Root, folder); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		res, err := transfer.Put(ctx, f.Source, f.Root, f.Target, transfer.Method(f.Method))
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, transfer.ErrHardlinkUnavailable):
			return err
		case errors.Is(err, transfer.ErrSourceLeft):
			s.log.Warn("the download's file couldn't be removed after it was imported", "file", f.Source, "error", err)
		case errors.Is(err, transfer.ErrChanged), errors.Is(err, transfer.ErrExists), errors.Is(err, transfer.ErrNotRegular):
			return block("%s couldn't be put into the library: %s", name, plain(err))
		case err != nil:
			return fmt.Errorf("put %s into the library: %w", name, err)
		}
		if res.Method == "" {
			return fmt.Errorf("put %s into the library: nothing was published", name)
		}
		if st, err = os.Lstat(f.path()); err != nil {
			return err
		}
	}
	if err := s.set(ctx, s.db.Bun, f, stPlaced); err != nil {
		return err
	}
	if f.Kind != kindVideo {
		return s.set(ctx, s.db.Bun, f, stRecorded)
	}
	if d.TitleID == nil {
		return block("%s is no longer in the library", d.Title)
	}
	for _, old := range f.Replaces {
		if err := s.discard(ctx, d, old); err != nil {
			return err
		}
	}
	replaces := slices.Clone(f.Replaces)
	all, err := s.library.Files(ctx, *d.TitleID)
	if err != nil {
		return err
	}
	for _, m := range all {
		if m.Path == f.path() {
			replaces = append(replaces, m.ID) // a rescan was quicker
		}
	}
	_, err = s.library.ImportFile(ctx, library.NewFile{TitleID: *d.TitleID, Path: f.path(), Size: st.Size(), ModifiedAt: st.ModTime(),
		ReleaseName: f.ReleaseName, Parsed: f.Parsed, Method: f.Method, Episodes: f.Episodes}, replaces,
		func(ctx context.Context, tx bun.Tx) error { return s.set(ctx, tx, f, stRecorded) })
	if r, ok := library.IsRefused(err); ok {
		return blocked(r.Reason)
	}
	return err
}

func (s *Service) set(ctx context.Context, idb bun.IDB, f *importFile, state string) error {
	if _, err := idb.ExecContext(ctx, "UPDATE import_files SET state = ? WHERE id = ?", state, f.ID); err != nil {
		return err
	}
	f.State = state
	return nil
}

// discard moves a file that is replaced to the recycle folder.
func (s *Service) discard(ctx context.Context, d search.Download, id uuid.UUID) error {
	all, err := s.library.Files(ctx, *d.TitleID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(f library.MediaFile) bool { return f.ID == id })
	if i < 0 {
		return nil
	}
	old := all[i]
	roots, err := s.library.RootFolders(ctx)
	if err != nil {
		return err
	}
	var r recycled
	for _, root := range roots {
		if rel, err := filepath.Rel(root.Path, old.Path); err == nil && filepath.IsLocal(rel) {
			r.Root, r.Was = root.Path, rel
		}
	}
	if r.Root == "" {
		return block("%s, which this replaces, isn't in a root folder", old.Path)
	}
	st, err := os.Lstat(old.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	had := s.db.Bun.NewSelect().Model(&r).Where("download_id = ? AND root = ? AND was = ?", d.ID, r.Root, r.Was).Limit(1).Scan(ctx)
	switch {
	case had != nil && !db.IsNoRows(had):
		return had
	case had != nil && st == nil:
		return nil // the user removed it
	case had != nil:
		r.ID, r.TitleID, r.DownloadID, r.Size, r.ReleaseName = db.NewID(), *d.TitleID, d.ID, st.Size(), old.ReleaseName
		r.Path = filepath.Join(recycle, s.now().UTC().Format(time.DateOnly)+" "+r.ID.String(), filepath.Base(r.Was))
		if _, err := s.db.Bun.NewInsert().Model(&r).Exec(ctx); err != nil {
			return err
		}
	}
	if st != nil {
		err := transfer.Rename(ctx, r.Root, r.Was, r.Path)
		if errors.Is(err, transfer.ErrNotRegular) || errors.Is(err, transfer.ErrCrossDevice) || errors.Is(err, transfer.ErrExists) {
			return block("The file that this replaces, %s, can't be moved to the recycle folder: %s", r.Was, plain(err))
		}
		if err != nil {
			return fmt.Errorf("move %s to the recycle folder: %w", r.Was, err)
		}
	}
	_, err = s.db.Bun.ExecContext(ctx, "UPDATE recycled_files SET moved = true WHERE id = ?", r.ID)
	return err
}

// tidy drops an imported download from its client, with what is left of its
// files only if nothing of value can be among them.
func (s *Service) tidy(ctx context.Context, d *search.Download, settings downloadclient.Settings, rows []importFile) error {
	copied := slices.ContainsFunc(rows, func(f importFile) bool { return f.Method == library.ImportCopy })
	if copied || settings.Import == downloadclient.Copy { // or no client any more
		return nil
	}
	keep, shared, err := s.keep(ctx, *d, rows)
	if err != nil {
		return err
	}
	if keep == "" {
		// The path was checked before the import, which may be days ago.
		var own string
		if own, keep, err = s.deletable(ctx, *d, settings); err != nil {
			return s.later(ctx, d, err)
		}
		if own != "" {
			if keep, err = unimported(ctx, *d, rows, own); err != nil {
				return err
			}
		}
		if own != "" && keep == "" {
			if err := deleteJob(own, d.ReleaseName); err != nil {
				return s.later(ctx, d, err)
			}
		} else if own == "" && keep == "" && d.Protocol == profile.Usenet {
			dropEmpty(d.Path, d.ReleaseName) // all of it was moved
		}
	}
	if keep != "" {
		note := "the files in " + d.Client + " were left: " + keep
		if !strings.Contains(d.Note, note) {
			d.Note = strings.TrimPrefix(d.Note+"; "+note, "; ")
		}
		// A torrent without its files is of no use. The rest stays listed.
		if shared || d.Protocol != profile.Torrent || !moved(rows) {
			return nil
		}
	}
	if err := s.clients.Remove(ctx, *d.ClientID, d.ItemID, keep == ""); err != nil {
		return s.later(ctx, d, err)
	}
	return nil
}

// later notes why the client still has an imported download.
func (s *Service) later(ctx context.Context, d *search.Download, why error) error {
	d.Note = "it's in the library; " + d.Client + " still has it: " + why.Error()
	_, err := s.downloads.Advance(ctx, *d, search.Importing)
	return errors.Join(why, err)
}

// deletable asks the client where a download is, right before it deletes the
// files, and says why it mustn't, or "".
func (s *Service) deletable(ctx context.Context, d search.Download, settings downloadclient.Settings) (own, why string, err error) {
	items, err := s.clients.Items(ctx, *d.ClientID, []string{d.ItemID})
	if err != nil {
		return "", "", err
	}
	it, ok := items[d.ItemID]
	if !ok {
		return "", "", nil // it has nothing to delete
	}
	if it.Path == "" {
		unfinished := []downloadclient.State{downloadclient.Queued, downloadclient.Downloading, downloadclient.Paused, downloadclient.Processing, downloadclient.Blocked}
		if d.Protocol == profile.Usenet && slices.Contains(unfinished, it.State) {
			return "", "", nil // still in the client's own folder for unfinished ones
		}
		return "", d.Client + " doesn't say where they are", nil
	}
	if it.Shared {
		return "", "another download in " + d.Client + " has files in the same folder", nil
	}
	local, err := settings.Local(it.Path)
	if err != nil {
		return "", err.Error(), nil
	}
	if d.InLibrary {
		// What was moved is no longer there; it must be the folder it was in.
		if filepath.Clean(local) != filepath.Clean(d.Path) {
			return "", "they are in " + local + " now", nil
		}
	}
	if why := unmapped(local, settings.Mappings); why != "" {
		return "", why, nil
	}
	if d.Protocol == profile.Usenet {
		if own, why = ownFiles(local, it.Name, d.ReleaseName); why != "" {
			return "", why, nil
		}
	}
	if _, err := os.Lstat(local); errors.Is(err, fs.ErrNotExist) {
		// Only if the folder around it can be seen is it really gone.
		_, err := os.Lstat(filepath.Dir(local))
		if d.InLibrary || d.Protocol == profile.Usenet && err == nil {
			return "", "", nil
		}
	}
	roots, err := s.library.RootFolders(ctx)
	if err != nil {
		return "", "", err
	}
	_, why = locate(local, settings.Mappings, roots)
	if why != "" {
		own = ""
	}
	return own, why, nil
}

// ownFiles is what may be deleted of a finished job of a Usenet client: just
// what the client reports, if that is one file or a folder with the job's
// name. Any other folder may hold other downloads as well, and so may one
// further up, whatever its name. Nothing is left to delete if it's gone.
func ownFiles(p string, names ...string) (own, why string) {
	st, err := os.Lstat(p)
	if err != nil || st.Mode().IsRegular() || isJob(filepath.Base(p), names...) {
		return filepath.Clean(p), ""
	}
	return "", p + " isn't named after the download, so other downloads may be in there too"
}

// isJob reports whether a folder has a job's name. SABnzbd adds a number if
// there was one already, as in "Job.1"; Weaver's is "Job.#10009".
func isJob(base string, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		rest, ok := strings.CutPrefix(base, name)
		if !ok || name == "" || rest == "" {
			return ok && name != ""
		}
		n, err := strconv.Atoi(strings.TrimPrefix(rest[1:], "#"))
		return rest[0] == '.' && err == nil && n > 0
	})
}

// deleteJob deletes the files of a finished job, which SABnzbd and NZBGet
// don't: they only delete those of jobs that aren't finished.
func deleteJob(p string, names ...string) error {
	root, err := os.OpenRoot(filepath.Dir(p)) // so that no link can lead out of it
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(filepath.Base(p)); err != nil {
		return fmt.Errorf("delete %s: %w", p, err)
	}
	dropEmpty(p, names...)
	return nil
}

// dropEmpty removes the folders around a job's files that have its name, as
// long as they are empty.
func dropEmpty(p string, names ...string) {
	for dir := filepath.Dir(p); isJob(filepath.Base(dir), names...); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			return
		}
	}
}

func moved(rows []importFile) bool {
	return slices.ContainsFunc(rows, func(f importFile) bool { return f.Method == library.ImportMove })
}

// keep says why a download's files must not be deleted, or "". shared means
// that another download needs it to stay in the client.
func (s *Service) keep(ctx context.Context, d search.Download, rows []importFile) (why string, shared bool, err error) {
	if why, err = s.sharedWith(ctx, d); why != "" || err != nil {
		return why, true, err
	}
	for _, f := range rows {
		if f.Kind != kindVideo {
			continue
		}
		st, err := os.Lstat(f.path())
		if err == nil && st.Mode().IsRegular() && st.Size() == f.Size && f.State == stRecorded {
			continue
		}
		// A better file may have taken its place since.
		var old []recycled
		if err := s.db.Bun.NewSelect().Model(&old).Where("root = ? AND was = ? AND moved AND size = ?", f.Root, f.Target, f.Size).Scan(ctx); err != nil {
			return "", false, err
		}
		if !slices.ContainsFunc(old, func(r recycled) bool {
			st, err := os.Lstat(filepath.Join(r.Root, r.Path))
			return err == nil && st.Mode().IsRegular() && st.Size() == f.Size
		}) {
			return filepath.Base(f.Target) + " isn't in the library any more", false, nil
		}
	}
	why, err = unimported(ctx, d, rows, d.Path)
	return why, false, err
}

// unimported says why what is left of a download in p isn't to be deleted.
func unimported(ctx context.Context, d search.Download, rows []importFile, p string) (string, error) {
	taken := map[string]bool{}
	for _, f := range rows {
		taken[f.Source] = true
	}
	left, links, err := remains(ctx, p)
	if err != nil {
		return fmt.Sprintf("Curator can't look into %s: %s", p, plain(err)), ctx.Err()
	}
	if links {
		return "there's a link among them", nil
	}
	for _, f := range left {
		if library.IsVideo(f.rel) && !taken[f.path] && !extra(library.Title{Kind: d.Library.Kind(), Library: d.Library}, f.rel) {
			return filepath.Base(f.rel) + " wasn't imported", nil
		}
	}
	return "", nil
}

// remains lists what is left of a download; nothing if it's gone.
func remains(ctx context.Context, p string) ([]source, bool, error) {
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return walk(ctx, p)
}

// sharedWith says which other download that isn't over has the same item at
// the client, or files in the same folder.
func (s *Service) sharedWith(ctx context.Context, d search.Download) (string, error) {
	others, err := s.downloads.Following(ctx)
	if err != nil {
		return "", err
	}
	for _, o := range others {
		if o.ID == d.ID {
			continue
		}
		item := o.ClientID != nil && d.ClientID != nil && *o.ClientID == *d.ClientID && o.ItemID == d.ItemID && d.ItemID != ""
		if item || o.Path != "" && d.Path != "" && (under(o.Path, d.Path) || under(d.Path, o.Path)) {
			return o.ReleaseName + " has files there too", nil
		}
	}
	return "", nil
}

// Retry looks again at a download that needed the user.
func (s *Service) Retry(ctx context.Context, id uuid.UUID) error {
	d, err := s.downloads.Download(ctx, id)
	if err != nil {
		return err
	}
	return s.exclusive(ctx, d, false, func(ctx context.Context) error {
		if d, err = s.downloads.Download(ctx, id); err != nil {
			return err
		}
		if d.State != search.Blocked || d.Path == "" || d.ClientState == downloadclient.Blocked {
			return search.ErrNotFound
		}
		if err := s.live(ctx, d); err != nil {
			return err
		}
		rows, err := s.files(ctx, id)
		if err != nil {
			return err
		}
		// Unless some files are in the library already, it's planned anew.
		if !slices.ContainsFunc(rows, func(f importFile) bool { return f.State != stPlanned }) {
			if _, err := s.db.Bun.NewDelete().Model((*importFile)(nil)).Where("download_id = ?", id).Exec(ctx); err != nil {
				return err
			}
		}
		d.State, d.Reason, d.Note = search.Importing, "", ""
		return s.start(ctx, d, search.Blocked)
	})
}

// ImportNow doesn't wait any longer for a torrent to seed. It ends the
// seeding, unless its client is set to copy.
func (s *Service) ImportNow(ctx context.Context, id uuid.UUID) error {
	d, err := s.downloads.Download(ctx, id)
	if err != nil {
		return err
	}
	if d.State != search.Seeding || d.Path == "" {
		return search.ErrNotFound
	}
	if err := s.live(ctx, d); err != nil {
		return err
	}
	d.State, d.ImportNow, d.Note = search.Importing, true, ""
	return s.start(ctx, d, search.Seeding)
}

func (s *Service) start(ctx context.Context, d search.Download, was search.DownloadState) error {
	ok, err := s.downloads.Advance(ctx, d, was)
	if err != nil {
		return err
	}
	if !ok {
		return search.ErrNotFound
	}
	return s.queue(ctx, d.ID)
}

// RemoveOptions say what else goes with a download.
type RemoveOptions struct {
	Files      bool // delete what the client has downloaded
	NeverAgain bool // don't take this release again
}

// Remove takes a download off its client and stops following it. A
// *decision.Refused says why it can't, a *downloadclient.Error what the client
// answered; nothing has changed then.
func (s *Service) Remove(ctx context.Context, id uuid.UUID, o RemoveOptions) error {
	d, err := s.downloads.Download(ctx, id)
	if err != nil {
		return err
	}
	return s.exclusive(ctx, d, false, func(ctx context.Context) error {
		if d, err = s.downloads.Download(ctx, id); err != nil {
			return err
		}
		if !slices.Contains([]search.DownloadState{search.Downloading, search.Unclear, search.Seeding, search.Blocked}, d.State) {
			return search.ErrNotFound
		}
		if o.Files {
			if err := s.live(ctx, d); err != nil {
				return err
			}
		}
		if err := s.drop(ctx, d, o.Files); err != nil {
			return err
		}
		// The client may have been asked about it meanwhile, which can change
		// its state, but no import began.
		for {
			was := d.State
			if was == search.Imported || was == search.Removed || was == search.DownloadFailed {
				return nil
			}
			d.State, d.Reason, d.Note, d.NeverAgain = search.Removed, "You removed it", "", d.NeverAgain || o.NeverAgain
			if d.InLibrary {
				d.State, d.Reason = search.Imported, ""
			}
			if ok, err := s.downloads.Advance(ctx, d, was); err != nil || ok {
				return err
			}
			if d, err = s.downloads.Download(ctx, id); err != nil {
				return err
			}
		}
	})
}

// drop has the client remove a download, if it has it.
func (s *Service) drop(ctx context.Context, d search.Download, files bool) error {
	if d.ClientID == nil || d.ItemID == "" {
		return nil
	}
	own := ""
	if files {
		why, err := s.sharedWith(ctx, d)
		if err != nil {
			return err
		}
		if why == "" {
			settings, _, err := s.settings(ctx, d)
			if err != nil {
				return err
			}
			if own, why, err = s.deletable(ctx, d, settings); err != nil {
				return err
			}
		}
		if why != "" {
			return &decision.Refused{Reason: "Curator won't have the files deleted: " + why}
		}
		if own != "" {
			if err := deleteJob(own, d.ReleaseName); err != nil {
				return &decision.Refused{Reason: "Curator couldn't delete the files: " + plain(err)}
			}
		}
	}
	return s.clients.Remove(ctx, *d.ClientID, d.ItemID, files)
}
