-- Indexers, and the managers (Jackett, NZBHydra2) Curator lists them from
-- (DESIGN.md "Indexers"). API keys are in secrets, never here.

-- +goose Up
CREATE TABLE indexer_sources (
    id            uuid        PRIMARY KEY,
    kind          text        NOT NULL CHECK (kind IN ('jackett', 'nzbhydra2')),
    url           text        NOT NULL UNIQUE CHECK (url ~ '^https?://'),
    every_minutes integer     NOT NULL DEFAULT 360 CHECK (every_minutes BETWEEN 60 AND 10080),
    checked_at    timestamptz,
    check_error   text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE indexers (
    id          uuid        PRIMARY KEY,
    -- What the source owns: a sync writes these. Neither: added by hand.
    source_id   uuid        REFERENCES indexer_sources (id) ON DELETE CASCADE,
    remote_id   text        NOT NULL DEFAULT '',
    name        text        NOT NULL CHECK (btrim(name) <> ''),
    protocol    text        NOT NULL CHECK (protocol IN ('usenet', 'torrent')),
    url         text        NOT NULL CHECK (url ~ '^https?://'),
    site        text        NOT NULL DEFAULT '', -- the tracker's host, to notice it twice
    gone_since  timestamptz,                     -- the source no longer lists it

    -- The user's: a sync never writes these again.
    settings    jsonb       NOT NULL CHECK (jsonb_typeof(settings) = 'object'), -- indexer.Settings
    paused      boolean     NOT NULL DEFAULT false,
    preferred   boolean     NOT NULL DEFAULT false, -- use this copy of a duplicate

    caps        jsonb,       -- indexer.Caps; none until it was read
    failures    integer     NOT NULL DEFAULT 0 CHECK (failures >= 0), -- in a row
    fail_kind   text        NOT NULL DEFAULT '',
    fail_reason text        NOT NULL DEFAULT '',
    retry_at    timestamptz, -- nothing is asked before
    grabs_at    timestamptz, -- the indexer allows no download before
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT indexers_source CHECK ((source_id IS NULL) = (remote_id = '') AND (source_id IS NOT NULL OR gone_since IS NULL)),
    CONSTRAINT indexers_failure CHECK ((failures = 0) = (fail_kind = ''))
);
CREATE UNIQUE INDEX indexers_remote ON indexers (source_id, remote_id) WHERE source_id IS NOT NULL;

-- What each was asked, by the hour, to keep to daily limits.
CREATE TABLE indexer_usage (
    indexer_id uuid        NOT NULL REFERENCES indexers (id) ON DELETE CASCADE,
    hour       timestamptz NOT NULL,
    requests   integer     NOT NULL DEFAULT 0 CHECK (requests >= 0),
    grabs      integer     NOT NULL DEFAULT 0 CHECK (grabs >= 0),
    PRIMARY KEY (indexer_id, hour)
);

-- +goose Down
DROP TABLE indexer_usage;
DROP TABLE indexers;
DROP TABLE indexer_sources;
