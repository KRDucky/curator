-- +goose Up
-- A special of a series that is really a film. The film lives in the movie
-- library that matches the series' (Movies for TV, Anime Movies for Anime);
-- the series shows the special as a linked film and doesn't track it.
CREATE TABLE linked_films (
    episode_id    uuid PRIMARY KEY,
    title_id      uuid NOT NULL,
    movie_item_id uuid NOT NULL,
    movie_kind    text NOT NULL DEFAULT 'movie' CHECK (movie_kind = 'movie'),
    -- The provider ID the link was made from (TVDB movie, TMDB movie).
    film_provider text NOT NULL CHECK (film_provider <> ''),
    film_id       text NOT NULL CHECK (film_id <> ''),
    -- Who said so. A manual row (link or unlink) is never replaced by the
    -- automatic sources.
    source        text NOT NULL CHECK (source IN ('anime-lists', 'tvdb', 'manual')),
    -- false: the user unlinked it; kept so it isn't linked again.
    linked        boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (linked OR source = 'manual'),
    FOREIGN KEY (episode_id, title_id) REFERENCES episodes (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (movie_item_id, movie_kind) REFERENCES metadata_items (id, kind)
);
CREATE INDEX linked_films_title ON linked_films (title_id);
CREATE INDEX linked_films_movie ON linked_films (movie_item_id);

-- +goose Down
DROP TABLE linked_films;
