package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"

	"github.com/KRDucky/curator/internal/db"
	"github.com/KRDucky/curator/internal/metadata"
	"github.com/KRDucky/curator/internal/metadata/animelists"
)

// FilmSource says who linked a special to a film.
type FilmSource string

const (
	FilmAnimeLists FilmSource = "anime-lists" // the lists map the AniDB film to the special
	FilmTVDB       FilmSource = "tvdb"        // TVDB's episode names the film
	FilmManual     FilmSource = "manual"      // the user linked or unlinked it
)

// LinkedFilm is a special of a series that is a film. The film belongs to
// the movie library FilmLibrary names.
type LinkedFilm struct {
	bun.BaseModel `bun:"table:linked_films"`

	EpisodeID    uuid.UUID         `bun:"episode_id,pk,type:uuid"`
	TitleID      uuid.UUID         `bun:"title_id,type:uuid"`
	MovieItemID  uuid.UUID         `bun:"movie_item_id,type:uuid"`
	FilmProvider metadata.Provider `bun:"film_provider"`
	FilmID       string            `bun:"film_id"`
	Source       FilmSource        `bun:"source"`
	// Linked is false when the user unlinked the special; the row stays so
	// the automatic sources don't link it again.
	Linked    bool      `bun:"linked"`
	CreatedAt time.Time `bun:"created_at,nullzero,default:current_timestamp"`
	UpdatedAt time.Time `bun:"updated_at,nullzero,default:current_timestamp"`
}

// Film is the provider ID the link was made from.
func (l LinkedFilm) Film() metadata.ID {
	return metadata.ID{Provider: l.FilmProvider, Value: l.FilmID}
}

// FilmLibrary is the movie library a series' linked films belong to:
// Movies for TV, Anime Movies for Anime.
func FilmLibrary(series metadata.Library) metadata.Library {
	if series == metadata.LibraryAnime {
		return metadata.LibraryAnimeMovies
	}
	return metadata.LibraryMovies
}

// LinkedFilms lists a title's linked (and unlinked) films.
func (s *Store) LinkedFilms(ctx context.Context, title uuid.UUID) ([]LinkedFilm, error) {
	var out []LinkedFilm
	err := s.db.NewSelect().Model(&out).
		Join("JOIN episodes AS e ON e.id = linked_film.episode_id").
		Where("linked_film.title_id = ?", title).Order("e.season", "e.number").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("list linked films: %w", err)
	}
	return out, nil
}

// filmLink is one link to store.
type filmLink struct {
	episode uuid.UUID
	movie   uuid.UUID // metadata item
	film    metadata.ID
	source  FilmSource
}

// LinkFilm links a special to a film by hand. movie is the film's metadata
// item and film the ID the user picked it by. It replaces any automatic
// link, and the special stops being tracked on the series.
func (s *Store) LinkFilm(ctx context.Context, title, episode uuid.UUID, movie metadata.Item, film metadata.ID) error {
	if movie.Kind != metadata.Movie {
		return refuse("pick a movie to link the special to")
	}
	if film.Provider == "" || film.Value == "" {
		return errors.New("link film: no film ID")
	}
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		e, err := lockEpisode(ctx, tx, title, episode)
		if err != nil {
			return err
		}
		if e.Season != 0 {
			return refuse(fmt.Sprintf("%s isn't a special; only specials (season 0) can be linked films", e.Code()))
		}
		return putFilm(ctx, tx, title, filmLink{episode, movie.ID, film, FilmManual})
	})
}

// UnlinkFilm makes a linked special an episode of the series again. It's
// tracked again if the series is, and the automatic sources won't link
// it again.
func (s *Store) UnlinkFilm(ctx context.Context, title, episode uuid.UUID) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		if _, err := lockEpisode(ctx, tx, title, episode); err != nil {
			return err
		}
		res, err := tx.NewUpdate().Model((*LinkedFilm)(nil)).
			Set("linked = false, source = ?, updated_at = now()", FilmManual).
			Where("episode_id = ? AND linked", episode).Exec(ctx)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return refuse("that special isn't a linked film")
		}
		_, err = tx.ExecContext(ctx,
			"UPDATE episodes AS e SET tracked = t.tracked, updated_at = now() FROM titles AS t WHERE e.id = ? AND t.id = e.title_id",
			episode)
		return err
	})
}

func lockEpisode(ctx context.Context, tx bun.Tx, title, episode uuid.UUID) (Episode, error) {
	var e Episode
	err := tx.NewSelect().Model(&e).Where("id = ? AND title_id = ?", episode, title).For("UPDATE").Scan(ctx)
	if db.IsNoRows(err) {
		return e, refuse("that episode is no longer in the series")
	}
	return e, err
}

// putFilm stores a link and stops tracking the special. An automatic
// source never replaces a manual row.
func putFilm(ctx context.Context, tx bun.Tx, title uuid.UUID, l filmLink) error {
	row := LinkedFilm{EpisodeID: l.episode, TitleID: title, MovieItemID: l.movie,
		FilmProvider: l.film.Provider, FilmID: l.film.Value, Source: l.source, Linked: true}
	q := tx.NewInsert().Model(&row).
		On("CONFLICT (episode_id) DO UPDATE").
		Set("movie_item_id = EXCLUDED.movie_item_id, film_provider = EXCLUDED.film_provider, film_id = EXCLUDED.film_id").
		Set("source = EXCLUDED.source, linked = true, updated_at = now()")
	if l.source != FilmManual {
		q = q.Where("linked_film.source <> ?", FilmManual)
	}
	res, err := q.Exec(ctx)
	if err != nil {
		return fmt.Errorf("link film: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // a manual row stands
	}
	_, err = tx.NewUpdate().Model((*Episode)(nil)).Set("tracked = false, updated_at = now()").
		Where("id = ? AND tracked", l.episode).Exec(ctx)
	return err
}

// syncFilms replaces the links one automatic source made for a title with
// found. Links the source no longer makes are removed; manual rows stay.
func (s *Store) syncFilms(ctx context.Context, title uuid.UUID, source FilmSource, found []filmLink) error {
	return s.db.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		keep := make([]uuid.UUID, 0, len(found))
		for _, l := range found {
			keep = append(keep, l.episode)
		}
		q := tx.NewDelete().Model((*LinkedFilm)(nil)).Where("title_id = ? AND source = ?", title, source)
		if len(keep) > 0 {
			q = q.Where("episode_id NOT IN (?)", bun.List(keep))
		}
		if _, err := q.Exec(ctx); err != nil {
			return err
		}
		for _, l := range found {
			// Another source may hold the row; it keeps it.
			var have LinkedFilm
			err := tx.NewSelect().Model(&have).Where("episode_id = ?", l.episode).Scan(ctx)
			switch {
			case err == nil && have.Source != source:
				continue
			case err != nil && !db.IsNoRows(err):
				return err
			}
			if err := putFilm(ctx, tx, title, l); err != nil {
				return err
			}
		}
		return nil
	})
}

// AnimeLists gives the anime mapping lists; *mappings.Mappings has it.
type AnimeLists interface {
	// Index returns the lists, or nil and why there are none.
	Index() (*animelists.Index, string)
}

// Items resolves provider IDs to Curator's metadata items without fetching
// anything, reads them back, and gives each library's provider order;
// *metadata.Store has it.
type Items interface {
	Resolve(ctx context.Context, kind metadata.Kind, ids []metadata.ID, source string) (metadata.Item, error)
	// Get follows merges: an item merged into another returns that one.
	Get(ctx context.Context, id uuid.UUID) (metadata.Item, error)
	Rejections(ctx context.Context, item uuid.UUID) ([]metadata.Rejection, error)
	LibraryPriority(ctx context.Context, l metadata.Library) ([]metadata.Provider, []string, error)
}

// findFilms links a series' specials to films from what TVDB's episodes
// and the anime lists say. When both name a special, TVDB's link stands.
// It returns notes for links it couldn't make.
func (s *Service) findFilms(ctx context.Context, t Title, seasons []metadata.Season) ([]string, error) {
	if s.items == nil {
		return nil, nil
	}
	eps, err := s.store.Episodes(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	special := map[int]uuid.UUID{}
	for _, e := range eps {
		if e.Season == 0 && !e.Pending {
			special[e.Number] = e.ID
		}
	}
	var notes []string
	link := func(number int, film metadata.ID, source FilmSource) (filmLink, bool) {
		id, ok := special[number]
		if !ok {
			return filmLink{}, false
		}
		item, err := s.items.Resolve(ctx, metadata.Movie, []metadata.ID{film}, string(source))
		if err != nil {
			notes = append(notes, fmt.Sprintf("S00E%02d wasn't linked to %s %s: %v", number, film.Provider.Name(), film.Value, err))
			return filmLink{}, false
		}
		return filmLink{episode: id, movie: item.ID, film: film, source: source}, true
	}

	if t.EpisodeSource().Provider == metadata.TVDB {
		var found []filmLink
		for _, se := range seasons {
			for _, e := range se.Episodes {
				if e.Season != 0 || e.Film.Value == "" {
					continue
				}
				if l, ok := link(e.Number, e.Film, FilmTVDB); ok {
					found = append(found, l)
				}
			}
		}
		if err := s.store.syncFilms(ctx, t.ID, FilmTVDB, found); err != nil {
			return notes, err
		}
	}

	// The lists place films in the source's default order only.
	if s.anime != nil && t.Ordering == "" && (t.EpisodeSource().Provider == metadata.TVDB || t.EpisodeSource().Provider == metadata.TMDB) {
		ix, why := s.anime.Index()
		if ix == nil {
			s.log.Debug("anime lists not used for linked films", "title", t.Name, "reason", why)
			return notes, nil
		}
		var found []filmLink
		taken := map[int]bool{}
		for _, m := range ix.Lookup(metadata.Series, t.EpisodeSource()) {
			if len(m.TMDBMovies) != 1 || m.Type == "TV" {
				continue // not a film, or an entry covering several
			}
			at, ok := ix.MapEpisode(t.EpisodeSource().Provider, m.AniDBID, 1, 1)
			if !ok || at.Season != 0 || taken[at.Number] {
				continue
			}
			taken[at.Number] = true
			if l, ok := link(at.Number, m.TMDBMovies[0], FilmAnimeLists); ok {
				found = append(found, l)
			}
		}
		if err := s.store.syncFilms(ctx, t.ID, FilmAnimeLists, found); err != nil {
			return notes, err
		}
	}
	return notes, nil
}
