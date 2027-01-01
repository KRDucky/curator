package library

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

// RootFolder is a container folder a library keeps titles in.
type RootFolder struct {
	bun.BaseModel `bun:"table:root_folders"`

	ID      uuid.UUID        `bun:"id,pk,type:uuid"`
	Library metadata.Library `bun:"library"`
	Path    string           `bun:"path"`
	// Staged: some of its titles, or all, are still staged.
	Staged    bool      `bun:"staged"`
	CreatedAt time.Time `bun:"created_at,nullzero,default:current_timestamp"`
}

// AddRootFolder adds path to lib's root folders. The folder must exist,
// unless create is set, in which case it is made (with its parents). It may
// not be inside another root folder or contain one, also after resolving
// symlinks, so every path belongs to exactly one root folder.
func (s *Store) AddRootFolder(ctx context.Context, lib metadata.Library, path string, create bool) (RootFolder, error) {
	return s.addRootFolder(ctx, lib, path, create, false)
}

func (s *Store) addRootFolder(ctx context.Context, lib metadata.Library, path string, create, staged bool) (RootFolder, error) {
	if !validLibrary(lib) {
		return RootFolder{}, fmt.Errorf("unknown library %q", lib)
	}
	p, err := CleanFolder(path)
	if err != nil {
		return RootFolder{}, err
	}
	exists, dir, err := statDir(p)
	if err != nil {
		return RootFolder{}, fmt.Errorf("check %s: %w", p, err)
	}
	switch {
	case exists && !dir:
		return RootFolder{}, refuse(fmt.Sprintf("%s is a file, not a folder", p))
	case !exists && !create:
		return RootFolder{}, refuse(fmt.Sprintf("%s doesn't exist in the container. Create it, or mount the folder in your compose file first", p))
	case !exists:
		if err := os.MkdirAll(p, 0o755); err != nil {
			return RootFolder{}, refuse(fmt.Sprintf("couldn't create %s: %v. Check that its parent folder is mounted and writable", p, err))
		}
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return RootFolder{}, fmt.Errorf("resolve %s: %w", p, err)
	}

	rf := RootFolder{ID: db.NewID(), Library: lib, Path: p, Staged: staged}
	err = s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		// One add at a time, so two overlapping folders can't both pass the check.
		if _, err := tx.ExecContext(ctx, "LOCK TABLE root_folders IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		var existing []RootFolder
		if err := tx.NewSelect().Model(&existing).Scan(ctx); err != nil {
			return err
		}
		for _, e := range existing {
			if e.Path == p {
				return refuse(fmt.Sprintf("%s is already a root folder of %s", p, libraryName(e.Library)))
			}
			if err := overlap(p, resolved, e); err != nil {
				return err
			}
		}
		_, err := tx.NewInsert().Model(&rf).Returning("created_at").Exec(ctx)
		return err
	})
	if err != nil {
		return RootFolder{}, err
	}
	return rf, nil
}

func overlap(p, resolved string, e RootFolder) error {
	eres, err := filepath.EvalSymlinks(e.Path)
	if err != nil {
		eres = e.Path // missing now; compare as written
	}
	switch {
	case within(p, e.Path) || within(resolved, eres):
		return refuse(fmt.Sprintf("%s is inside %s, already a root folder of %s; a folder can only belong to one root folder", p, e.Path, libraryName(e.Library)))
	case within(e.Path, p) || within(eres, resolved):
		return refuse(fmt.Sprintf("%s contains %s, already a root folder of %s; a folder can only belong to one root folder", p, e.Path, libraryName(e.Library)))
	}
	return nil
}

// RootFolders lists the root folders, by library then path. With libs
// given, only those libraries' folders.
func (s *Store) RootFolders(ctx context.Context, libs ...metadata.Library) ([]RootFolder, error) {
	var out []RootFolder
	q := s.db.NewSelect().Model(&out).OrderExpr("array_position(ARRAY[?]::text[], library), path", bun.List(libraryOrder()))
	if len(libs) > 0 {
		q = q.Where("library IN (?)", bun.List(libs))
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list root folders: %w", err)
	}
	return out, nil
}

// RemoveRootFolder stops using a root folder. Nothing on disk changes. It
// refuses while titles still live in it, since Curator could no longer
// touch their files.
func (s *Store) RemoveRootFolder(ctx context.Context, id uuid.UUID) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		var rf RootFolder
		if err := tx.NewSelect().Model(&rf).Where("id = ?", id).For("UPDATE").Scan(ctx); err != nil {
			if db.IsNoRows(err) {
				return refuse("that root folder no longer exists")
			}
			return fmt.Errorf("remove root folder: %w", err)
		}
		n, err := tx.NewSelect().Table("titles").Where("root_folder_id = ?", id).Count(ctx)
		if err != nil {
			return fmt.Errorf("remove root folder: %w", err)
		}
		if n > 0 {
			return refuse(fmt.Sprintf("%d %s in %s; move them to another root folder or delete them first", n, plural(int(n), "title is", "titles are"), rf.Path))
		}
		_, err = tx.NewDelete().Model((*RootFolder)(nil)).Where("id = ?", id).Exec(ctx)
		return err
	})
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Confiner returns a Confiner for every root folder, plus extra folders
// (such as download client paths) Curator may also touch.
func (s *Store) Confiner(ctx context.Context, extra ...string) (*Confiner, error) {
	rfs, err := s.RootFolders(ctx)
	if err != nil {
		return nil, err
	}
	folders := make([]string, 0, len(rfs)+len(extra))
	for _, rf := range rfs {
		folders = append(folders, rf.Path)
	}
	return NewConfiner(append(folders, extra...)...), nil
}

func libraryOrder() []string {
	out := make([]string, len(metadata.Libraries))
	for i, l := range metadata.Libraries {
		out[i] = string(l)
	}
	return out
}

// libraryName is the library's name as the UI shows it.
func libraryName(l metadata.Library) string {
	switch l {
	case metadata.LibraryTV:
		return "TV"
	case metadata.LibraryAnime:
		return "Anime"
	case metadata.LibraryMovies:
		return "Movies"
	case metadata.LibraryAnimeMovies:
		return "Anime Movies"
	}
	return string(l)
}
