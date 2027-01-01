-- A series can take its seasons and episodes from another provider than its
-- details (Ian, 2027-01-01). Empty: from the same one.

-- +goose Up
ALTER TABLE titles
    ADD COLUMN episode_provider text NOT NULL DEFAULT '',
    ADD COLUMN episode_id       text NOT NULL DEFAULT '',
    ADD CONSTRAINT titles_episode_source CHECK (episode_provider = '' AND episode_id = ''
        OR kind = 'series' AND episode_provider IN ('tvdb', 'tmdb') AND episode_id <> ''
           AND (episode_provider, episode_id) <> (source_provider, source_id));

-- The preview of changing the episode source of a whole library: one row for
-- each title it would change.
CREATE TABLE episode_source_reviews (
    title_id    uuid PRIMARY KEY REFERENCES titles (id) ON DELETE CASCADE,
    state       text NOT NULL DEFAULT 'waiting'
                CHECK (state IN ('waiting', 'ready', 'review', 'applying', 'applied')),
    provider    text NOT NULL DEFAULT '',
    provider_id text NOT NULL DEFAULT '',
    token       text NOT NULL DEFAULT '',
    files       integer NOT NULL DEFAULT 0, -- with an episode now
    moved       integer NOT NULL DEFAULT 0, -- of those, on another number afterwards
    needs_you   integer NOT NULL DEFAULT 0, -- files and films without a sure place
    reason      text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE episode_source_reviews;
ALTER TABLE titles DROP COLUMN episode_provider, DROP COLUMN episode_id;
