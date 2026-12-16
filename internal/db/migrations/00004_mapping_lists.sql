-- Anime ID mapping lists (Anime-Lists XML, Fribb JSON) as last downloaded,
-- and hand-made corrections that win over them (BUILD-PLAN milestone 3,
-- task 7). The raw body is stored because it's what Curator parses: the
-- in-memory index is rebuilt from these rows at startup and after each
-- download. Both lists can be downloaded again, so bytea is fine.

-- +goose Up
CREATE TABLE mapping_lists (
    name       text        PRIMARY KEY CHECK (name IN ('anime-lists', 'fribb')),
    -- ETag the server gave, sent as If-None-Match next time.
    etag       text        CHECK (etag IS NULL OR (etag <> '' AND length(etag) <= 256)),
    sha256     text        NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    body       bytea       NOT NULL CHECK (octet_length(body) > 0),
    -- Entries the body parsed to; a new download with fewer than half as
    -- many is refused as broken, and this copy is kept.
    entries    integer     NOT NULL CHECK (entries > 0),
    -- fetched_at: when this body was downloaded; checked_at: when the
    -- server last confirmed it (a 304 moves only checked_at).
    fetched_at timestamptz NOT NULL,
    checked_at timestamptz NOT NULL,
    CHECK (checked_at >= fetched_at)
);

-- One correction to one anime entry (animelists.Override), applied in
-- created_at order on top of both lists. The entry is found by an AniDB,
-- AniList, MAL or Kitsu ID. A null jsonb column means "leave unchanged".
CREATE TABLE anime_mapping_overrides (
    id             uuid        PRIMARY KEY,
    key_provider   text        NOT NULL CHECK (key_provider IN ('anidb', 'anilist', 'mal', 'kitsu')),
    key_id         text        NOT NULL CHECK (key_id ~ '^[0-9]{1,10}$'),
    -- IDs to set, replacing each listed provider's IDs: [{"provider":"tvdb","id":"123"}].
    set_ids        jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(set_ids) = 'array'),
    -- Providers whose IDs are dropped: ["tmdb"].
    unlink         jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(unlink) = 'array'),
    -- TMDB movie IDs replacing the entry's films (an empty array clears them).
    tmdb_movies    jsonb       CHECK (tmdb_movies IS NULL OR jsonb_typeof(tmdb_movies) = 'array'),
    -- {"season": 1, "absolute": false, "offset": 0}
    tvdb_placement jsonb       CHECK (tvdb_placement IS NULL OR jsonb_typeof(tvdb_placement) = 'object'),
    tmdb_placement jsonb       CHECK (tmdb_placement IS NULL OR jsonb_typeof(tmdb_placement) = 'object'),
    -- Episode mapping rows replacing the entry's.
    mappings       jsonb       CHECK (mappings IS NULL OR jsonb_typeof(mappings) = 'array'),
    -- Why, shown to the user wherever the override changes a result.
    reason         text        NOT NULL CHECK (reason <> '' AND length(reason) <= 1024),
    -- Free-form note for the admin (where the fix came from, an upstream issue link).
    note           text        NOT NULL DEFAULT '' CHECK (length(note) <= 4096),
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX anime_mapping_overrides_key ON anime_mapping_overrides (key_provider, key_id);

-- A provider ID the user removed from a title (metadata.Store.Unlink).
-- Resolve never links that ID to that item again, whatever a provider or
-- mapping list says, until the rejection is removed.
CREATE TABLE metadata_rejected_links (
    provider    text        NOT NULL CHECK (provider IN ('tmdb', 'tvdb', 'imdb', 'anilist', 'anidb', 'mal', 'kitsu', 'tvmaze', 'trakt')),
    kind        text        NOT NULL,
    provider_id text        NOT NULL CHECK (provider_id <> '' AND length(provider_id) <= 64),
    item_id     uuid        NOT NULL,
    reason      text        NOT NULL CHECK (reason <> '' AND length(reason) <= 1024),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, kind, provider_id, item_id),
    FOREIGN KEY (item_id, kind) REFERENCES metadata_items (id, kind) ON DELETE CASCADE
);
CREATE INDEX metadata_rejected_links_item ON metadata_rejected_links (item_id);

-- A title an item holds the ID of that the provider no longer has (a 404
-- when the refresh sweep fetched it again; DESIGN.md "If a provider drops
-- a title, flag it"). Removed when a later fetch finds it again.
CREATE TABLE metadata_dropped (
    provider    text        NOT NULL CHECK (provider IN ('tmdb', 'tvdb', 'anilist')),
    kind        text        NOT NULL CHECK (kind IN ('series', 'movie')),
    provider_id text        NOT NULL CHECK (provider_id <> '' AND length(provider_id) <= 64),
    -- Says what happened and which providers still have the title.
    reason      text        NOT NULL CHECK (reason <> ''),
    noticed_at  timestamptz NOT NULL,
    PRIMARY KEY (provider, kind, provider_id)
);

-- Refresh failures: the sweep pushes a failed answer's refresh_after back
-- (1, 2, 4… days, never past expires_at) so it doesn't take the sweep's
-- budget every day. CachePut resets both.
ALTER TABLE metadata_cache
    ADD COLUMN failures   integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    ADD COLUMN last_error text;

-- +goose Down
ALTER TABLE metadata_cache DROP COLUMN last_error, DROP COLUMN failures;
DROP TABLE metadata_dropped;
DROP TABLE metadata_rejected_links;
DROP TABLE anime_mapping_overrides;
DROP TABLE mapping_lists;
