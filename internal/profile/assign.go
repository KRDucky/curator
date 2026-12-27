package profile

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/customformat"
	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
)

var libraryNames = map[metadata.Library]string{
	metadata.LibraryTV: "TV", metadata.LibraryAnime: "Anime", metadata.LibraryMovies: "Movies", metadata.LibraryAnimeMovies: "Anime Movies",
}

// AssignedBy says why a profile applies to a title.
type AssignedBy string

const (
	ByTitle   AssignedBy = "title"   // the title has its own
	ByLibrary AssignedBy = "library" // it uses its library's default
)

// SetLibraryDefault sets the profile for a library's titles that have none
// of their own. nil leaves the library without a default.
func (s *Store) SetLibraryDefault(ctx context.Context, lib metadata.Library, profile *uuid.UUID) error {
	name, ok := libraryNames[lib]
	if !ok {
		return fmt.Errorf("unknown library %q", lib)
	}
	return s.assign(ctx, func(ctx context.Context, t *Tx) error {
		if profile == nil {
			_, err := t.db.ExecContext(ctx, "DELETE FROM library_profiles WHERE library = ?", lib)
			return err
		}
		app := customformat.AppFor(lib)
		if err := t.usable(ctx, *profile, app, name); err != nil {
			return err
		}
		_, err := t.db.ExecContext(ctx, `INSERT INTO library_profiles (library, app, profile_id) VALUES (?, ?, ?)
			ON CONFLICT (library) DO UPDATE SET profile_id = EXCLUDED.profile_id, updated_at = now()`, lib, app, *profile)
		return err
	})
}

// LibraryDefaults returns the default profile of each library that has one.
func (s *Store) LibraryDefaults(ctx context.Context) (map[metadata.Library]uuid.UUID, error) {
	var rows []struct {
		Library   metadata.Library
		ProfileID uuid.UUID
	}
	if err := s.db.NewRaw("SELECT library, profile_id FROM library_profiles").Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := map[metadata.Library]uuid.UUID{}
	for _, r := range rows {
		out[r.Library] = r.ProfileID
	}
	return out, nil
}

// AssignTitles gives titles a profile of their own, all or none of them. nil
// returns them to their library's default.
func (s *Store) AssignTitles(ctx context.Context, titles []uuid.UUID, profile *uuid.UUID) error {
	titles = slices.Clone(titles)
	slices.SortFunc(titles, compareIDs)
	titles = slices.Compact(titles)
	if len(titles) == 0 {
		return errors.New("no titles to assign a profile to")
	}
	return s.assign(ctx, func(ctx context.Context, t *Tx) error {
		if profile == nil {
			_, err := t.db.NewDelete().Table("title_profiles").Where("title_id IN (?)", bun.List(titles)).Exec(ctx)
			return err
		}
		for _, id := range titles {
			var row struct {
				Kind    metadata.Kind
				Library metadata.Library
				Name    string
			}
			err := t.db.NewRaw("SELECT kind, library, name FROM titles WHERE id = ?", id).Scan(ctx, &row)
			if db.IsNoRows(err) {
				return refuse("title %s isn't in your libraries any more", id)
			}
			if err != nil {
				return err
			}
			app := customformat.AppFor(row.Library)
			if err := t.usable(ctx, *profile, app, fmt.Sprintf("%q", row.Name)); err != nil {
				return err
			}
			if _, err := t.db.ExecContext(ctx, `INSERT INTO title_profiles (title_id, title_kind, app, profile_id) VALUES (?, ?, ?, ?)
				ON CONFLICT (title_id) DO UPDATE SET profile_id = EXCLUDED.profile_id, updated_at = now()`, id, row.Kind, app, *profile); err != nil {
				return fmt.Errorf("assign a profile to %q: %w", row.Name, err)
			}
		}
		return nil
	})
}

// ForTitle returns the profile that applies to a title, and why. ErrNotFound
// if neither the title nor its library has one.
func (s *Store) ForTitle(ctx context.Context, title uuid.UUID) (p Profile, by AssignedBy, err error) {
	err = s.read(ctx, func(ctx context.Context, tx bun.Tx) error {
		var row struct {
			Library metadata.Library
			Own     *uuid.UUID
			Default *uuid.UUID
		}
		err := tx.NewRaw(`SELECT t.library, tp.profile_id AS own, lp.profile_id AS "default" FROM titles t
			LEFT JOIN title_profiles tp ON tp.title_id = t.id
			LEFT JOIN library_profiles lp ON lp.library = t.library WHERE t.id = ?`, title).Scan(ctx, &row)
		switch {
		case db.IsNoRows(err):
			return fmt.Errorf("%w: there is no title %s", ErrNotFound, title)
		case err != nil:
			return err
		case row.Own != nil:
			by = ByTitle
			p, err = one(load(ctx, tx, false, byID(*row.Own)))
		case row.Default != nil:
			by = ByLibrary
			p, err = one(load(ctx, tx, false, byID(*row.Default)))
		default:
			return fmt.Errorf("%w: the title has none of its own and %s has no default", ErrNotFound, libraryNames[row.Library])
		}
		return err
	})
	if err != nil {
		return Profile{}, "", err
	}
	return p, by, nil
}

// assign needs no guide source: it doesn't touch what profiles refer to.
func (s *Store) assign(ctx context.Context, fn func(context.Context, *Tx) error) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		t, err := Lock(ctx, tx)
		if err != nil {
			return err
		}
		return fn(ctx, t)
	})
}

// usable checks that a profile exists and is for app.
func (t *Tx) usable(ctx context.Context, profile uuid.UUID, app customformat.App, forWhat string) error {
	p, err := t.Get(ctx, profile)
	if err != nil {
		return err
	}
	if p.App != app {
		return refuse("quality profile %q is for %s, but %s needs one for %s", p.EffectiveName(), libraryKinds(p.App), forWhat, libraryKinds(app))
	}
	return nil
}

func libraryKinds(app customformat.App) string {
	if app == customformat.Radarr {
		return "movies"
	}
	return "series"
}
