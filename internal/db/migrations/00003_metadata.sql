-- Metadata: Curator's own ID for each title, every provider ID it maps to,
-- and the cache of provider answers (DESIGN.md "Metadata providers").

-- +goose Up
CREATE TABLE metadata_items (
    id         uuid        PRIMARY KEY,
    kind       text        NOT NULL CHECK (kind IN ('series', 'movie')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    -- Target of metadata_ids' foreign key, so an ID's kind always matches
    -- its item's kind.
    UNIQUE (id, kind)
);

-- One row per provider ID. TMDB and TVDB number series and movies
-- separately, so the key includes the kind. An ID belongs to one item.
CREATE TABLE metadata_ids (
    provider    text        NOT NULL CHECK (provider IN ('tmdb', 'tvdb', 'imdb', 'anilist', 'anidb', 'mal', 'kitsu', 'tvmaze', 'trakt')),
    kind        text        NOT NULL,
    provider_id text        NOT NULL CHECK (provider_id <> '' AND length(provider_id) <= 64),
    item_id     uuid        NOT NULL,
    -- Where the link came from: a provider's external IDs, a mapping list,
    -- or 'manual'. Shown when explaining why two IDs are one title.
    source      text        NOT NULL CHECK (source <> ''),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, kind, provider_id),
    FOREIGN KEY (item_id, kind) REFERENCES metadata_items (id, kind) ON DELETE CASCADE
);
CREATE INDEX metadata_ids_item ON metadata_ids (item_id);

-- When two items turn out to be one title, the newer is folded into the
-- older. Its old ID still resolves through this table, with the reason.
CREATE TABLE metadata_merges (
    from_id   uuid        PRIMARY KEY,
    into_id   uuid        NOT NULL REFERENCES metadata_items (id) ON DELETE CASCADE,
    reason    text        NOT NULL CHECK (reason <> ''),
    merged_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX metadata_merges_into ON metadata_merges (into_id);

-- Provider answers. refresh_after is when to fetch again; expires_at is
-- when the row may no longer be used at all (TMDB's terms: 6 months).
CREATE TABLE metadata_cache (
    provider      text        NOT NULL,
    resource      text        NOT NULL,
    key           text        NOT NULL,
    language      text        NOT NULL DEFAULT '',
    payload       jsonb       NOT NULL,
    etag          text,
    fetched_at    timestamptz NOT NULL,
    refresh_after timestamptz NOT NULL,
    expires_at    timestamptz NOT NULL,
    PRIMARY KEY (provider, resource, key, language),
    CHECK (refresh_after <= expires_at)
);
CREATE INDEX metadata_cache_refresh_after ON metadata_cache (refresh_after);
CREATE INDEX metadata_cache_expires_at ON metadata_cache (expires_at);

-- +goose Down
DROP TABLE metadata_cache;
DROP TABLE metadata_merges;
DROP TABLE metadata_ids;
DROP TABLE metadata_items;
