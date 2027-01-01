package importer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/decision"
	"github.com/KRDucky/curator/internal/jobs"
	"github.com/KRDucky/curator/internal/library"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/search"
	"github.com/KRDucky/curator/internal/transfer"
)

// MergeState is how far a SeasonMerge is.
type MergeState string

const (
	Merging      MergeState = "moving"
	Merged       MergeState = "done"
	MergeUndoing MergeState = "undoing"
	MergeUndone  MergeState = "undone"
	MergeStopped MergeState = "stopped" // Reason says why
)

// SeasonMerge makes duplicate folders of a season, such as "Season 1" and
// "Season 01", one. Like an import, it's written down before the disk is
// touched.
type SeasonMerge struct {
	bun.BaseModel `bun:"table:season_merges"`

	ID        uuid.UUID  `bun:"id,pk,type:uuid"`
	TitleID   uuid.UUID  `bun:"title_id,type:uuid"`
	Season    int        `bun:"season"`
	Root      string     `bun:"root"`
	Folder    string     `bun:"folder"` // where all goes, inside Root
	State     MergeState `bun:"state"`
	Reason    string     `bun:"reason"`
	Undo      bool       `bun:"undo"` // the user wants it undone
	CreatedAt time.Time  `bun:"created_at,nullzero,default:current_timestamp"`
	UpdatedAt time.Time  `bun:"updated_at,nullzero,default:current_timestamp"`

	Moves []SeasonMove `bun:"rel:has-many,join:id=merge_id"`
}

// SeasonMove is one file of a SeasonMerge.
type SeasonMove struct {
	bun.BaseModel `bun:"table:season_moves"`

	ID         uuid.UUID `bun:"id,pk,type:uuid"`
	MergeID    uuid.UUID `bun:"merge_id,type:uuid"`
	Was        string    `bun:"was"`     // inside Root
	Path       string    `bun:"path"`    // inside Root
	SameAs     string    `bun:"same_as"` // the identical file that stays, if this one went to the recycle folder
	Size       int64     `bun:"size"`
	ModifiedAt time.Time `bun:"modified_at"`
	Moved      bool      `bun:"moved"`
	Dropped    dropped   `bun:"dropped,type:jsonb,nullzero,default:'{}'" json:"-"`
}

// dropped is what undoing needs to know about an identical copy.
type dropped struct {
	library.Dropped
	Imports []uuid.UUID `json:"imports,omitempty"` // the import_files that put it there
}

type seasonsPayload struct {
	Title   uuid.UUID `json:"title"`
	Seasons []int     `json:"seasons,omitempty"`
}

// Merges are a title's merged season folders, newest first.
func (s *Service) Merges(ctx context.Context, title uuid.UUID) ([]SeasonMerge, error) {
	var out []SeasonMerge
	err := s.db.Bun.NewSelect().Model(&out).Where("title_id = ?", title).Order("id DESC").
		Relation("Moves", func(q *bun.SelectQuery) *bun.SelectQuery { return q.Order("was") }).Scan(ctx)
	return out, err
}

// queueSeasons has the seasons looked at that an import put files into.
func (s *Service) queueSeasons(ctx context.Context, d search.Download, rows []importFile) error {
	if d.TitleID == nil || d.Library.Kind() == metadata.Movie {
		return nil
	}
	eps, err := s.library.Episodes(ctx, *d.TitleID)
	if err != nil {
		return err
	}
	var seasons []int
	for _, e := range eps {
		if !slices.Contains(seasons, e.Season) && slices.ContainsFunc(rows, func(f importFile) bool { return slices.Contains(f.Episodes, e.ID) }) {
			seasons = append(seasons, e.Season)
		}
	}
	if len(seasons) == 0 {
		return nil
	}
	slices.Sort(seasons)
	return jobs.EnqueueOnce(ctx, s.db.Bun, JobSeasons, seasonsPayload{*d.TitleID, seasons})
}

// queueMerges has another look, once an hour, at merges that something was in
// the way of, and at those whose job failed or was lost.
func (s *Service) queueMerges(ctx context.Context) error {
	var all []SeasonMerge
	err := s.db.Bun.NewRaw(`UPDATE season_merges AS m SET updated_at = ? WHERE updated_at < ?
		AND (state IN ('moving', 'undoing') OR state = 'stopped' AND NOT undo
			AND NOT EXISTS (SELECT 1 FROM season_merges n WHERE n.title_id = m.title_id AND n.season = m.season AND n.id > m.id))
		RETURNING title_id, season`, s.now(), s.now().Add(-time.Hour)).Scan(ctx, &all)
	if err != nil {
		return err
	}
	var errs []error
	for _, m := range all {
		errs = append(errs, jobs.EnqueueOnce(ctx, s.db.Bun, JobSeasons, seasonsPayload{m.TitleID, []int{m.Season}}))
	}
	return errors.Join(errs...)
}

// mergeSeasons finishes what was begun for a title, and then makes the folders
// of each of the seasons one. Nothing else writes to the title's folder from
// the look at it until the last file is moved.
func (s *Service) mergeSeasons(ctx context.Context, title uuid.UUID, seasons []int) error {
	return s.exclusive(ctx, search.Download{TitleID: &title}, true, func(ctx context.Context) error {
		return s.library.HoldFiles(ctx, title, func(ctx context.Context) error {
			t, err := s.library.Title(ctx, title)
			if errors.Is(err, library.ErrNoTitle) || err == nil && t.Staged {
				return nil
			}
			if err != nil {
				return err
			}
			if open, err := s.renaming(ctx, title); err != nil {
				return err
			} else if open {
				return errors.New("its files are being renamed")
			}
			all, err := s.Merges(ctx, title)
			if err != nil {
				return err
			}
			for i := range all {
				if all[i].State == Merging || all[i].State == MergeUndoing {
					if err := s.moveSeason(ctx, t, &all[i]); err != nil {
						return err
					}
					if all[i].State == Merged && !slices.Contains(seasons, all[i].Season) {
						seasons = append(seasons, all[i].Season)
					}
				}
			}
			for _, n := range seasons {
				// Another program may add a file while the others move, so it
				// looks again, but not without end.
				for range 3 {
					m, err := s.planMerge(ctx, t, n)
					if err == nil && m != nil && m.State == Merging {
						err = s.moveSeason(ctx, t, m)
					}
					if err != nil {
						return err
					}
					if m == nil || m.State != Merged {
						break
					}
				}
			}
			return nil
		})
	})
}

// planMerge writes down what goes where, or why it can't. It returns nil if
// there's nothing to merge, or the user didn't want it.
func (s *Service) planMerge(ctx context.Context, t library.Title, season int) (*SeasonMerge, error) {
	if t.Kind == metadata.Movie {
		return nil, nil
	}
	m := &SeasonMerge{ID: db.NewID(), TitleID: t.ID, Season: season, State: Merging}
	all, err := s.Merges(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(all, func(o SeasonMerge) bool { return o.Season == season && o.Undo }) {
		return nil, nil
	}
	// The rest was done by hand, or there never was any.
	nothing := func() (*SeasonMerge, error) {
		if _, err := s.db.Bun.NewDelete().Model(m).WherePK().Exec(ctx); err != nil {
			return nil, err
		}
		_, err := s.db.Bun.ExecContext(ctx, "UPDATE season_merges SET state = 'done', reason = '', updated_at = now() WHERE title_id = ? AND season = ? AND state = 'stopped'", t.ID, season)
		return nil, err
	}
	if i := slices.IndexFunc(all, func(o SeasonMerge) bool { return o.Season == season }); i >= 0 {
		if all[i].State == MergeStopped && len(all[i].Moves) == 0 {
			m.ID = all[i].ID // the same try
		}
	}
	roots, err := s.library.RootFolders(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range roots {
		if r.ID == t.RootFolderID {
			m.Root = r.Path
		}
	}
	inside, err := filepath.Rel(m.Root, t.Path)
	if m.Root == "" || err != nil || !filepath.IsLocal(inside) || inside == "." {
		return nil, nil // nothing was imported there either
	}
	if _, err := library.NewConfiner(m.Root).Check(t.Path); err != nil {
		return nil, nil
	}
	want := s.seasonFolder(ctx, t, season)
	m.Folder = filepath.Join(inside, want)
	from := others(t.Path, season, want)
	if len(from) == 0 || len(from) == 1 && !isDir(filepath.Join(m.Root, m.Folder)) {
		return nothing()
	}
	reason, err := s.inTheWay(ctx, t, from, filepath.Base(m.Folder))
	if err != nil {
		return nil, err
	}
	if st, err := os.Lstat(filepath.Join(m.Root, m.Folder)); err == nil && !st.IsDir() {
		reason = filepath.Base(m.Folder) + " isn't a folder"
	}
	if reason == "" {
		p := merger{ctx: ctx, m: m, recycled: filepath.Join(recycle, s.now().UTC().Format(time.DateOnly)+" "+m.ID.String()), taken: map[string]bool{}}
		if p.root, err = os.OpenRoot(m.Root); err != nil {
			return nil, err
		}
		defer p.root.Close()
		for _, name := range from {
			if reason, err = p.folder(filepath.Join(inside, name)); err != nil {
				return nil, err
			}
			if reason != "" {
				break
			}
		}
	}
	if reason != "" {
		m.State, m.Reason, m.Moves = MergeStopped, reason, nil
	} else if len(m.Moves) == 0 {
		dropLeftovers(t, season, want)
		return nothing()
	}
	err = s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewInsert().Model(m).On("CONFLICT (id) DO UPDATE").Set("state = EXCLUDED.state, reason = EXCLUDED.reason, folder = EXCLUDED.folder, root = EXCLUDED.root, updated_at = now()").Exec(ctx)
		if err == nil && len(m.Moves) > 0 {
			_, err = tx.NewInsert().Model(&m.Moves).Exec(ctx)
		}
		return err
	})
	return m, err
}

// others are the folders of a season besides the one that all goes into.
func others(title string, season int, into string) []string {
	want, err := os.Stat(filepath.Join(title, into))
	return slices.DeleteFunc(seasonFolders(title, season), func(name string) bool {
		if name == into {
			return true
		}
		st, serr := os.Stat(filepath.Join(title, name)) // the same one if case is ignored
		return err == nil && serr == nil && os.SameFile(want, st)
	})
}

func isDir(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir()
}

// inTheWay says why a title's folders have to stay as they are for now, and
// not go into another.
func (s *Service) inTheWay(ctx context.Context, t library.Title, names []string, into string) (string, error) {
	n, err := s.db.Bun.NewSelect().TableExpr("import_files AS f").Join("JOIN downloads AS d ON d.id = f.download_id").
		Where("d.title_id = ? AND d.state IN ('importing', 'blocked') AND f.state <> 'recorded'", t.ID).Count(ctx)
	if err != nil {
		return "", err
	}
	if n > 0 {
		return "An import for this title isn't finished", nil
	}
	following, err := s.downloads.Following(ctx)
	if err != nil {
		return "", err
	}
	for _, name := range append(slices.Clone(names), into) {
		dir := filepath.Join(t.Path, name)
		if name == "." {
			name = filepath.Base(t.Path)
		}
		for _, d := range following { // files that stay may be in use
			if name != into && d.Path != "" && (under(d.Path, dir) || under(dir, d.Path)) {
				return fmt.Sprintf("%s is still used by the download %s", name, d.ReleaseName), nil
			}
		}
		n, err := s.db.Bun.NewSelect().Table("media_files").Where("title_id <> ? AND starts_with(path, ?)", t.ID, dir+"/").Count(ctx)
		if err != nil {
			return "", err
		}
		if n > 0 {
			return name + " also has files of another title", nil
		}
	}
	return "", nil
}

// renaming reports whether a rename of a title's files isn't finished.
func (s *Service) renaming(ctx context.Context, title uuid.UUID) (bool, error) {
	return s.db.Bun.NewSelect().Table("rename_titles").Where("title_id = ? AND state IN ('moving', 'undoing')", title).Exists(ctx)
}

// HoldTitle does something with a title's folder while nobody imports into it
// or moves what is in it. A *decision.Refused says why it has to stay as it is
// for now.
func (s *Service) HoldTitle(ctx context.Context, title uuid.UUID, do func(context.Context, library.Title) error) error {
	return s.exclusive(ctx, search.Download{TitleID: &title, Title: "this title"}, false, func(ctx context.Context) error {
		return s.library.HoldFiles(ctx, title, func(ctx context.Context) error {
			t, err := s.library.Title(ctx, title)
			if err != nil {
				return err
			}
			open, err := s.db.Bun.NewSelect().Table("season_merges").Where("title_id = ? AND state IN ('moving', 'undoing')", title).Exists(ctx)
			if err != nil {
				return err
			}
			if open {
				return &decision.Refused{Reason: "Curator is still merging or restoring season folders of this title"}
			}
			why, err := s.inTheWay(ctx, t, []string{"."}, "")
			if err != nil {
				return err
			}
			if why != "" {
				return &decision.Refused{Reason: why}
			}
			return do(ctx, t)
		})
	})
}

// merger plans the moves of a SeasonMerge.
type merger struct {
	ctx      context.Context
	m        *SeasonMerge
	root     *os.Root
	recycled string // where identical files go
	taken    map[string]bool
	bad      error // why a name can't be used at all
}

// folder plans one of the folders, given inside the root folder.
func (p *merger) folder(dir string) (stop string, err error) {
	if _, err := transfer.Cleanup(p.ctx, p.m.Root, dir); err != nil {
		return p.failed(dir, err)
	}
	files, other, err := walk(p.ctx, filepath.Join(p.m.Root, dir))
	if err != nil {
		return p.failed(dir, err)
	}
	if other {
		return filepath.Base(dir) + " has a link or another special file in it, which Curator doesn't move", nil
	}
	for _, f := range files {
		if !utf8.ValidString(f.rel) {
			return fmt.Sprintf("The name of %q isn't valid UTF-8, so Curator can't keep track of it; rename it first", f.rel), nil
		}
	}
	// What goes with a video is named like it, and has to stay that way.
	owner := make([]int, len(files))
	for i, f := range files {
		owner[i] = -1
		for j, v := range files {
			if library.IsVideo(v.rel) && (i == j || !library.IsVideo(f.rel) && goesWith(f.rel, v.rel)) && (owner[i] < 0 || len(v.rel) > len(files[owner[i]].rel)) {
				owner[i] = j
			}
		}
		if library.IsVideo(f.rel) {
			owner[i] = i
		}
	}
	name := make([]string, len(files)) // the new one
	same := make([]string, len(files))
	// A number that a file gets mustn't make its name that of another one here.
	theirs := map[string]bool{}
	for _, f := range files {
		theirs[f.rel] = true
	}
	free := func(rel string) bool { return !theirs[rel] && p.free(rel) }
	for i, f := range files {
		if owner[i] == i {
			if same[i], err = p.identical(f); err != nil {
				return p.failed(f.path, err)
			}
			if name[i] = f.rel; same[i] != "" {
				continue
			}
			keep := p.free(f.rel)
			for j, g := range files {
				if keep && owner[j] == i && j != i && !p.free(g.rel) {
					if same[j], err = p.identical(g); err != nil {
						return p.failed(g.path, err)
					}
					keep = same[j] != ""
				}
			}
			if keep {
				continue
			}
			for n := 2; p.bad == nil; n++ {
				ok := true
				for j, g := range files {
					if owner[j] == i {
						name[j] = numbered(g.rel, stem(f.rel), n)
						ok = ok && free(name[j])
					}
				}
				if ok {
					break
				}
			}
			for j := range files {
				if owner[j] == i {
					same[j] = ""
					p.taken[filepath.Join(p.m.Folder, name[j])] = true
				}
			}
		}
	}
	for i, f := range files {
		if name[i] == "" {
			if same[i], err = p.identical(f); err != nil {
				return p.failed(f.path, err)
			}
			name[i] = f.rel
			if same[i] == "" && !p.free(f.rel) {
				for n := 2; p.bad == nil && (name[i] == f.rel || !free(name[i])); n++ {
					name[i] = numbered(f.rel, stem(f.rel), n)
				}
			}
		}
		if p.bad != nil {
			return fmt.Sprintf("%s can't get another name: %s", filepath.Base(f.rel), plain(p.bad)), nil
		}
		mv := SeasonMove{ID: db.NewID(), MergeID: p.m.ID, Was: filepath.Join(dir, f.rel), Path: filepath.Join(p.m.Folder, name[i]), SameAs: same[i], Size: f.size, ModifiedAt: f.modified}
		if mv.SameAs != "" {
			mv.Path = filepath.Join(p.recycled, dir, f.rel)
		} else if at := p.fileAbove(mv.Path); at != "" {
			return fmt.Sprintf("%s is a file, and a folder in %s", at, filepath.Base(dir)), nil
		}
		p.taken[mv.Path] = true
		p.m.Moves = append(p.m.Moves, mv)
	}
	return "", nil
}

// failed makes an error a reason, unless it's just time to stop.
func (p *merger) failed(at string, err error) (string, error) {
	if p.ctx.Err() != nil {
		return "", p.ctx.Err()
	}
	return fmt.Sprintf("%s can't be read: %s", filepath.Base(at), plain(err)), nil
}

func (p *merger) free(rel string) bool {
	at := filepath.Join(p.m.Folder, rel)
	_, err := p.root.Lstat(at)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) { // the latter is fileAbove's
		p.bad = err
	}
	return err != nil && !p.taken[at]
}

// fileAbove is the file that a folder of a path would have to be, or "".
func (p *merger) fileAbove(at string) string {
	for dir := filepath.Dir(at); dir != p.m.Folder; dir = filepath.Dir(dir) {
		if st, err := p.root.Lstat(dir); err == nil && !st.IsDir() || p.taken[dir] {
			return dir
		}
	}
	return ""
}

// identical is the path of a file with the same name and content where f is to
// go, or "".
func (p *merger) identical(f source) (string, error) {
	at := filepath.Join(p.m.Folder, f.rel)
	st, err := p.root.Lstat(at)
	if err != nil || !st.Mode().IsRegular() || st.Size() != f.size {
		return "", nil
	}
	was, err := filepath.Rel(p.m.Root, f.path)
	if err != nil {
		return "", err
	}
	if ok, err := sameContent(p.ctx, p.root, was, at); !ok || err != nil {
		return "", err
	}
	return at, nil
}

// sameContent compares two files inside a root folder, byte for byte.
func sameContent(ctx context.Context, root *os.Root, one, other string) (bool, error) {
	a, err := root.Open(one)
	if err != nil {
		return false, err
	}
	defer a.Close()
	b, err := root.Open(other)
	if err != nil {
		return false, err
	}
	defer b.Close()
	x, y := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		n, err := io.ReadFull(a, x)
		k, err2 := io.ReadFull(b, y)
		if n != k || !bytes.Equal(x[:n], y[:k]) {
			return false, nil
		}
		if err != nil || err2 != nil {
			end := func(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }
			if end(err) && end(err2) {
				return true, nil
			}
			return false, errors.Join(err, err2)
		}
	}
}

func stem(rel string) string { return strings.TrimSuffix(rel, filepath.Ext(rel)) }

// goesWith reports whether a file is named after a video: "a.en.srt" and
// "a-thumb.jpg" are after "a.mkv".
func goesWith(rel, video string) bool {
	rest, ok := strings.CutPrefix(rel, stem(video))
	return ok && rest != "" && strings.ContainsAny(rest[:1], ".-_") && !strings.Contains(rest, "/")
}

func numbered(rel, stem string, n int) string {
	return fmt.Sprintf("%s (%d)%s", stem, n, strings.TrimPrefix(rel, stem))
}

// moveSeason does what a merge says, or takes it back. The title's files have
// to be held.
func (s *Service) moveSeason(ctx context.Context, t library.Title, m *SeasonMerge) error {
	err := s.moveAll(ctx, t, m)
	back := m.State == MergeUndoing
	var b blocked
	switch {
	case errors.As(err, &b):
		m.State, m.Reason = MergeStopped, string(b)
		s.log.Warn("season folders couldn't be merged", "title", t.Name, "season", m.Season, "undo", back, "reason", m.Reason)
	case err != nil:
		return err
	case back:
		m.State = MergeUndone
	default:
		m.State = Merged
	}
	if err == nil {
		if !back {
			dropLeftovers(t, m.Season, filepath.Base(m.Folder))
		}
		s.log.Info("season folders merged", "title", t.Name, "season", m.Season, "files", len(m.Moves), "undo", back)
	}
	return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if m.State == MergeStopped { // what wasn't moved can't be undone
			if _, err := tx.ExecContext(ctx, "DELETE FROM season_moves WHERE merge_id = ? AND NOT moved", m.ID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE season_merges SET state = ?, reason = ?, updated_at = now() WHERE id = ?", m.State, m.Reason, m.ID)
		return err
	})
}

func (s *Service) moveAll(ctx context.Context, t library.Title, m *SeasonMerge) error {
	if !m.in(t) {
		return block("The folder of %s has changed since", t.Name)
	}
	// In the order they were planned, and undone in reverse: two copies of one
	// file each add to what is known about it.
	slices.SortFunc(m.Moves, func(a, b SeasonMove) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	if m.State == MergeUndoing {
		slices.Reverse(m.Moves)
	}
	for i := range m.Moves {
		if err := s.moveOne(ctx, m, &m.Moves[i]); err != nil {
			return err
		}
	}
	return nil
}

// in reports whether a merge is of the folder that the title has now.
func (m *SeasonMerge) in(t library.Title) bool {
	return filepath.Join(m.Root, filepath.Dir(m.Folder)) == t.Path
}

// moveOne moves one file, unless it is there already, and then its records.
func (s *Service) moveOne(ctx context.Context, m *SeasonMerge, f *SeasonMove) error {
	back := m.State == MergeUndoing
	from, to := f.Was, f.Path
	if back {
		from, to = to, from
	}
	if f.Moved != back {
		return nil
	}
	// Without the title's folder, no file in it was deleted.
	if _, err := os.ReadDir(filepath.Join(m.Root, filepath.Dir(m.Folder))); err != nil {
		return err
	}
	old, err := os.Lstat(filepath.Join(m.Root, from))
	if err != nil && !gone(err) {
		return err
	}
	now, err := os.Lstat(filepath.Join(m.Root, to))
	if err != nil && !gone(err) {
		return err
	}
	switch {
	case old == nil && now == nil: // the user deleted it
		_, err := s.db.Bun.NewDelete().Model(f).WherePK().Exec(ctx)
		return err
	case old != nil && now != nil:
		return block("There's a file at %s now", to)
	case old != nil && !f.is(old), now != nil && !f.is(now):
		return block("%s has changed since Curator looked at it", filepath.Base(from))
	}
	var stays fs.FileInfo
	if f.SameAs != "" && !back {
		here := from
		if old == nil {
			here = to
		}
		if stays, err = s.copyOf(ctx, m.Root, here, f.SameAs); err != nil {
			return err
		}
		if stays == nil {
			return block("%s has changed since Curator looked at it", f.SameAs)
		}
	}
	if old != nil {
		switch err := transfer.Rename(ctx, m.Root, from, to); {
		case err == nil:
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, transfer.ErrExists), errors.Is(err, transfer.ErrNotRegular), errors.Is(err, transfer.ErrCrossDevice),
			errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ENAMETOOLONG),
			// This filesystem can't rename without the risk of replacing a file.
			errors.Is(err, errors.ErrUnsupported), errors.Is(err, syscall.EINVAL), errors.Is(err, fs.ErrInvalid):
			dropEmptyDirs(m.Root, filepath.Dir(to), filepath.Dir(m.Folder)) // it may have made them
			return block("%s can't be moved to %s: %s", from, filepath.Dir(to), plain(err))
		default:
			return fmt.Errorf("move %s: %w", from, err)
		}
	}
	at := func(rel string) string { return filepath.Join(m.Root, rel) }
	err = s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// A torrent that still seeds is looked for at its import's target when
		// it's done.
		switch {
		case stays != nil:
			d, err := library.FileDropped(ctx, tx, at(from), at(f.SameAs), stays.ModTime())
			if err != nil {
				return err
			}
			f.Dropped = dropped{Dropped: d}
			if err := tx.NewRaw("UPDATE import_files SET target = ? WHERE root = ? AND target = ? RETURNING id", f.SameAs, m.Root, from).Scan(ctx, &f.Dropped.Imports); err != nil {
				return err
			}
		case f.SameAs != "":
			if err := library.FileReturned(ctx, tx, f.Dropped.Dropped, at(to)); err != nil {
				return err
			}
			for _, id := range f.Dropped.Imports {
				if _, err := tx.ExecContext(ctx, "UPDATE import_files SET target = ? WHERE id = ?", to, id); err != nil {
					return err
				}
			}
		default:
			if err := library.FileMoved(ctx, tx, at(from), at(to)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE import_files SET target = ? WHERE root = ? AND target = ?", to, m.Root, from); err != nil {
				return err
			}
		}
		f.Moved = !back
		_, err := tx.NewUpdate().Model(f).Column("moved", "dropped").WherePK().Exec(ctx)
		return err
	})
	if err != nil {
		return err
	}
	if back {
		dropEmptyDirs(m.Root, filepath.Dir(from), filepath.Dir(m.Folder))
	}
	return nil
}

// gone reports that there's no file, or that its folder is a file now.
func gone(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) }

// copyOf looks at a file and returns nil if it isn't, or no longer is, an
// identical copy of another. Until that's certain, neither may go.
func (s *Service) copyOf(ctx context.Context, root, file, other string) (fs.FileInfo, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	st, err := r.Lstat(other)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !st.Mode().IsRegular() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if same, err := sameContent(ctx, r, file, other); !same || err != nil {
		return nil, err
	}
	return st, nil
}

func (f SeasonMove) is(st fs.FileInfo) bool {
	return st.Mode().IsRegular() && st.Size() == f.Size && sameTime(st.ModTime(), f.ModifiedAt)
}

// dropEmptyDirs removes a folder and those around it, as long as they are
// empty, up to a title's folder or the recycle folder.
func dropEmptyDirs(root, dir, title string) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer r.Close()
	for ; dir != title && dir != recycle && dir != "."; dir = filepath.Dir(dir) {
		if st, err := r.Lstat(dir); err != nil || !st.IsDir() || r.Remove(dir) != nil {
			return
		}
	}
}

// dropLeftovers removes the emptied folders of a season. What still has a file
// in it stays.
func dropLeftovers(t library.Title, season int, into string) {
	r, err := os.OpenRoot(t.Path)
	if err != nil {
		return
	}
	defer r.Close()
	for _, name := range others(t.Path, season, into) {
		var dirs []string
		_ = fs.WalkDir(r.FS(), name, func(p string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() {
				dirs = append(dirs, p)
			}
			return nil
		})
		for _, d := range slices.Backward(dirs) {
			_ = r.Remove(d) // fails unless it's empty
		}
	}
}

// UndoMerge puts the files of a merge back where they were; that season's
// folders are then left alone. A *decision.Refused says why it can't.
func (s *Service) UndoMerge(ctx context.Context, id uuid.UUID) error {
	var m SeasonMerge
	err := s.db.Bun.NewSelect().Model(&m).Where("id = ?", id).Scan(ctx)
	if db.IsNoRows(err) {
		return search.ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.exclusive(ctx, search.Download{TitleID: &m.TitleID, Title: "this title"}, false, func(ctx context.Context) error {
		err := s.db.Bun.NewSelect().Model(&m).Relation("Moves").WherePK().Scan(ctx)
		if err != nil {
			return err
		}
		if m.State != Merged && m.State != MergeStopped || len(m.Moves) == 0 {
			return search.ErrNotFound
		}
		t, err := s.library.Title(ctx, m.TitleID)
		if err != nil {
			return err
		}
		if err := t.Live(); err != nil {
			return err
		}
		if !m.in(t) {
			return &decision.Refused{Reason: "The folder of " + t.Name + " has changed since"}
		}
		for _, f := range m.Moves {
			name := filepath.Base(f.Path)
			st, err := os.Lstat(filepath.Join(m.Root, f.Path))
			switch {
			case gone(err):
				return &decision.Refused{Reason: name + " isn't there any more"}
			case err != nil:
				return err
			case !f.is(st):
				return &decision.Refused{Reason: name + " has changed since"}
			}
			if _, err := os.Lstat(filepath.Join(m.Root, f.Was)); err == nil {
				return &decision.Refused{Reason: "There's another file at " + f.Was + " now"}
			} else if errors.Is(err, syscall.ENOTDIR) {
				return &decision.Refused{Reason: "There's a file now where the folder " + filepath.Dir(f.Was) + " was"}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return s.db.Bun.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			if _, err := tx.ExecContext(ctx, "UPDATE season_merges SET state = 'undoing', reason = '', undo = true, updated_at = now() WHERE id = ?", m.ID); err != nil {
				return err
			}
			return jobs.EnqueueOnce(ctx, tx, JobSeasons, seasonsPayload{Title: m.TitleID})
		})
	})
}
