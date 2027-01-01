package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
)

// Library is one of the four libraries (DESIGN.md "Libraries and data
// model"). It decides the kind of title and which providers are asked.
type Library string

const (
	LibraryTV          Library = "tv"
	LibraryAnime       Library = "anime"
	LibraryMovies      Library = "movies"
	LibraryAnimeMovies Library = "anime_movies"
)

// Libraries lists every library, in the order the UI shows them.
var Libraries = []Library{LibraryTV, LibraryAnime, LibraryMovies, LibraryAnimeMovies}

func (l Library) valid() bool { return slices.Contains(Libraries, l) }

// Kind is what the library holds.
func (l Library) Kind() Kind {
	if l == LibraryMovies || l == LibraryAnimeMovies {
		return Movie
	}
	return Series
}

// Anime reports whether the library holds anime.
func (l Library) Anime() bool { return l == LibraryAnime || l == LibraryAnimeMovies }

// SearchProviders are the providers Curator fetches titles from.
var SearchProviders = []Provider{TMDB, TVDB, AniList}

// Name is the provider's display name.
func (p Provider) Name() string {
	switch p {
	case TMDB:
		return "TMDB"
	case TVDB:
		return "TVDB"
	case IMDb:
		return "IMDb"
	case AniList:
		return "AniList"
	case AniDB:
		return "AniDB"
	case MAL:
		return "MyAnimeList"
	case Kitsu:
		return "Kitsu"
	case TVMaze:
		return "TVmaze"
	case Trakt:
		return "Trakt"
	}
	return string(p)
}

// Supports reports whether Curator can search p for titles of library l.
// AniList has anime only.
func (p Provider) Supports(l Library) bool {
	switch p {
	case TMDB, TVDB:
		return l.valid()
	case AniList:
		return l.Anime()
	}
	return false
}

// Priority is the order providers are asked in, per library.
type Priority map[Library][]Provider

// DefaultPriority is used for a library with no stored order.
func DefaultPriority() Priority {
	return Priority{
		LibraryTV:          {TVDB, TMDB},
		LibraryAnime:       {AniList, TVDB, TMDB},
		LibraryMovies:      {TMDB},
		LibraryAnimeMovies: {AniList, TMDB},
	}
}

// Check refuses unknown libraries or providers, a provider listed twice, a
// provider that can't serve the library, and an empty list.
func (pr Priority) Check() error {
	var errs []error
	for l, list := range pr {
		if !l.valid() {
			errs = append(errs, fmt.Errorf("%q isn't a library (want one of %s)", l, joinLibraries()))
			continue
		}
		if len(list) == 0 {
			errs = append(errs, fmt.Errorf("%s: list at least one provider", l))
		}
		for i, p := range list {
			switch {
			case !slices.Contains(SearchProviders, p):
				errs = append(errs, fmt.Errorf("%s: %q isn't a provider Curator searches (want tmdb, tvdb or anilist)", l, p))
			case slices.Index(list, p) != i:
				errs = append(errs, fmt.Errorf("%s: %s is listed twice", l, p.Name()))
			case !p.Supports(l):
				errs = append(errs, fmt.Errorf("%s: %s has anime only", l, p.Name()))
			}
		}
	}
	return errors.Join(errs...)
}

func joinLibraries() string {
	s := make([]string, len(Libraries))
	for i, l := range Libraries {
		s[i] = string(l)
	}
	return strings.Join(s, ", ")
}

// SettingPriority is the settings key holding the stored Priority.
const SettingPriority = "metadata.priority"

// Priority returns the provider order for every library: the stored order
// where there is one, the default elsewhere. A stored value that no longer
// passes Check (a provider dropped in a newer Curator, say) is ignored for
// that library, and the reason is returned in notes.
func (s *Store) Priority(ctx context.Context) (pr Priority, notes []string, err error) {
	pr = DefaultPriority()
	var stored map[Library][]Provider
	ok, err := getSetting(ctx, s.db, SettingPriority, &stored)
	if err != nil || !ok {
		return pr, nil, err
	}
	for l, list := range stored {
		if err := (Priority{l: list}).Check(); err != nil {
			notes = append(notes, fmt.Sprintf("stored provider order ignored: %v", err))
			continue
		}
		pr[l] = list
	}
	return pr, notes, nil
}

// LibraryPriority is the provider order for one library.
func (s *Store) LibraryPriority(ctx context.Context, l Library) ([]Provider, []string, error) {
	if !l.valid() {
		return nil, nil, fmt.Errorf("%q isn't a library (want one of %s)", l, joinLibraries())
	}
	pr, notes, err := s.Priority(ctx)
	return pr[l], notes, err
}

// SetPriority stores the order for the libraries in pr, after Check.
// Libraries not in pr keep what they had.
func (s *Store) SetPriority(ctx context.Context, pr Priority) error {
	if err := pr.Check(); err != nil {
		return err
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", int64(settingsLock)); err != nil {
			return err
		}
		stored := map[Library][]Provider{}
		if _, err := getSetting(ctx, tx, SettingPriority, &stored); err != nil {
			return err
		}
		for l, list := range pr {
			stored[l] = slices.Clone(list)
		}
		return putSetting(ctx, tx, SettingPriority, stored)
	})
}

// settingEpisodes is the settings key for where series get their episodes.
const settingEpisodes = "metadata.episodes"

// EpisodeProviders are the providers a library's new series take their seasons
// and episodes from, in order. Empty: from each title's own source.
func (s *Store) EpisodeProviders(ctx context.Context, l Library) ([]Provider, error) {
	stored := map[Library][]Provider{}
	if _, err := getSetting(ctx, s.db, settingEpisodes, &stored); err != nil {
		return nil, err
	}
	if checkEpisodeProviders(l, stored[l]) != nil {
		return nil, nil
	}
	return stored[l], nil
}

// SetEpisodeProviders stores them. Titles in the library don't change.
func (s *Store) SetEpisodeProviders(ctx context.Context, l Library, list []Provider) error {
	if err := checkEpisodeProviders(l, list); err != nil {
		return err
	}
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", int64(settingsLock)); err != nil {
			return err
		}
		stored := map[Library][]Provider{}
		if _, err := getSetting(ctx, tx, settingEpisodes, &stored); err != nil {
			return err
		}
		stored[l] = list
		return putSetting(ctx, tx, settingEpisodes, stored)
	})
}

func checkEpisodeProviders(l Library, list []Provider) error {
	if !l.valid() || l.Kind() != Series {
		return fmt.Errorf("%q has no episodes", l)
	}
	for i, p := range list {
		if p != TVDB && p != TMDB {
			return fmt.Errorf("%s has no episode lists", p.Name())
		}
		if slices.Index(list, p) != i {
			return fmt.Errorf("%s is listed twice", p.Name())
		}
	}
	return nil
}

// settingsLock serialises read-modify-write of one settings row.
const settingsLock = 0x63757261746f7202 // "curator" + 2

// getSetting decodes the value of key into out; ok is false if unset.
func getSetting(ctx context.Context, idb bun.IDB, key string, out any) (ok bool, err error) {
	var raw string
	err = idb.NewRaw("SELECT value::text FROM settings WHERE key = ?", key).Scan(ctx, &raw)
	if db.IsNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read setting %s: %w", key, err)
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return false, fmt.Errorf("setting %s: %w", key, err)
	}
	return true, nil
}

// putSetting stores v as the JSON value of key.
func putSetting(ctx context.Context, idb bun.IDB, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("setting %s: %w", key, err)
	}
	_, err = idb.NewRaw(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?::jsonb, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, string(raw)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("write setting %s: %w", key, err)
	}
	return nil
}
