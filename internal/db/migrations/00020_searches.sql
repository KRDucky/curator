-- Searches, the releases they offer, and downloads on their way (DESIGN.md
-- "Search and decisions"). Links may hold a key, so they are sealed.

-- +goose Up
CREATE TABLE searches (
    id          uuid        PRIMARY KEY,
    title_id    uuid        NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    trigger     text        NOT NULL CHECK (trigger IN ('user', 'choose', 'missing')),
    season      integer,
    want        jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(want) = 'array'), -- episode IDs
    state       text        NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'done', 'failed')),
    summary     text        NOT NULL DEFAULT '',
    report      jsonb       NOT NULL DEFAULT '{}', -- search.Report
    created_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CONSTRAINT searches_finished CHECK ((state IN ('done', 'failed')) = (finished_at IS NOT NULL)),
    CONSTRAINT searches_summary CHECK (finished_at IS NULL OR summary <> '')
);
CREATE INDEX searches_title ON searches (title_id, id);

-- A release the user may pick, or one that is taken once its wait is over.
CREATE TABLE offers (
    id          uuid        PRIMARY KEY,
    search_id   uuid        REFERENCES searches (id) ON DELETE CASCADE,
    title_id    uuid        NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    decision_id uuid        NOT NULL REFERENCES decisions (id) ON DELETE CASCADE,
    indexer_id  uuid        NOT NULL REFERENCES indexers (id) ON DELETE CASCADE,
    release_key bytea       NOT NULL, -- of the GUID, which may hold a key too
    link        bytea       NOT NULL, -- secrets.Store.Seal
    seeders     integer,
    page        text        NOT NULL DEFAULT '', -- the release's page at the indexer
    wait_until  timestamptz,
    asked       boolean     NOT NULL DEFAULT false, -- by the user, rather than found by itself
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT offers_wait CHECK ((search_id IS NULL) = (wait_until IS NOT NULL))
);
CREATE INDEX offers_search ON offers (search_id);
CREATE INDEX offers_decision ON offers (decision_id);
CREATE UNIQUE INDEX offers_waiting ON offers (title_id, indexer_id, release_key) WHERE search_id IS NULL;

-- Kept without their title, indexer or client when those are deleted.
CREATE TABLE downloads (
    id           uuid        PRIMARY KEY,
    title_id     uuid        REFERENCES titles (id) ON DELETE SET NULL,
    title_name   text        NOT NULL,
    library      text        NOT NULL CHECK (library IN ('tv', 'anime', 'movies', 'anime_movies')),
    episodes     jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(episodes) = 'array'), -- episode IDs
    decision_id  uuid        REFERENCES decisions (id) ON DELETE SET NULL,
    release_name text        NOT NULL CHECK (release_name <> ''),
    size         bigint      NOT NULL DEFAULT 0,
    hash         text        NOT NULL DEFAULT '',
    protocol     text        NOT NULL CHECK (protocol IN ('usenet', 'torrent')),
    indexer_id   uuid        REFERENCES indexers (id) ON DELETE SET NULL,
    indexer      text        NOT NULL,
    client_id    uuid        REFERENCES download_clients (id) ON DELETE SET NULL,
    client       text        NOT NULL DEFAULT '',
    item_id      text        NOT NULL DEFAULT '', -- the client's
    -- unclear: the client's answer was lost, so it may have the release
    state        text        NOT NULL CHECK (state IN ('sending', 'downloading', 'unclear', 'failed', 'imported', 'removed')),
    reason       text        NOT NULL DEFAULT '',
    never_again  boolean     NOT NULL DEFAULT false, -- the release is at fault
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT downloads_reason CHECK (state NOT IN ('unclear', 'failed', 'removed') OR reason <> ''),
    CONSTRAINT downloads_item CHECK (state <> 'downloading' OR item_id <> '')
);
CREATE INDEX downloads_title ON downloads (title_id, id);
CREATE INDEX downloads_active ON downloads (state) WHERE state IN ('sending', 'downloading', 'unclear');
CREATE INDEX downloads_never ON downloads (id) WHERE never_again;

-- What the RSS check has dealt with.
CREATE TABLE feed_seen (
    indexer_id  uuid        NOT NULL REFERENCES indexers (id) ON DELETE CASCADE,
    release_key bytea       NOT NULL,
    seen_at     timestamptz NOT NULL,
    PRIMARY KEY (indexer_id, release_key)
);
CREATE INDEX feed_seen_age ON feed_seen (seen_at);

-- +goose Down
DROP TABLE feed_seen, downloads, offers, searches;
