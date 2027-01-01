-- AniDB (DESIGN.md "AniDB"). It bans an address that asks too often, so what
-- was asked, when, and any pause are kept here and survive a restart.

-- +goose Up
CREATE TABLE anidb_state (
    single         boolean     PRIMARY KEY DEFAULT true CHECK (single), -- one row
    enabled      boolean     NOT NULL DEFAULT true,
    daily_cap    integer     NOT NULL DEFAULT 200 CHECK (daily_cap BETWEEN 1 AND 200),
    -- The request being sent, and when to stop waiting for it if Curator died.
    busy         uuid,
    busy_until   timestamptz,
    next_at      timestamptz, -- no request before this
    bans         integer     NOT NULL DEFAULT 0 CHECK (bans >= 0),     -- in a row
    failures     integer     NOT NULL DEFAULT 0 CHECK (failures >= 0), -- in a row
    paused_until timestamptz,
    pause_reason text        NOT NULL DEFAULT '',
    CHECK ((busy IS NULL) = (busy_until IS NULL)),
    CHECK (paused_until IS NULL OR pause_reason <> '')
);
INSERT INTO anidb_state DEFAULT VALUES;

-- Waiting requests, one per anime. Anime 0 is the title list.
CREATE TABLE anidb_queue (
    aid       integer     PRIMARY KEY CHECK (aid >= 0),
    priority  smallint    NOT NULL CHECK (priority BETWEEN 0 AND 2), -- 0 opened, 1 airing, 2 the rest
    queued_at timestamptz NOT NULL
);
CREATE INDEX anidb_queue_order ON anidb_queue (priority, queued_at, aid);

-- Every request, saved before it's sent.
CREATE TABLE anidb_requests (
    id      uuid        PRIMARY KEY,
    aid     integer     NOT NULL CHECK (aid >= 0),
    sent_at timestamptz NOT NULL,
    outcome text        NOT NULL DEFAULT 'sent' CHECK (outcome IN ('sent', 'ok', 'missing', 'banned', 'failed')),
    reason  text        NOT NULL DEFAULT '',
    CHECK (outcome NOT IN ('banned', 'failed') OR reason <> '')
);
CREATE INDEX anidb_requests_sent ON anidb_requests (sent_at);
CREATE INDEX anidb_requests_aid ON anidb_requests (aid, sent_at);

-- The title list as last downloaded whole.
CREATE TABLE anidb_titles (
    single       boolean     PRIMARY KEY DEFAULT true CHECK (single),
    body       bytea       NOT NULL CHECK (octet_length(body) > 0), -- gzip
    entries    integer     NOT NULL CHECK (entries > 0),
    fetched_at timestamptz NOT NULL
);

-- How to track the episodes of a title whose list wasn't there yet when it
-- was added. Without a row the title's own setting decides.
CREATE TABLE late_episodes (
    title_id uuid PRIMARY KEY REFERENCES titles (id) ON DELETE CASCADE,
    track    text NOT NULL CHECK (track <> '')
);

-- +goose Down
DROP TABLE late_episodes;
DROP TABLE anidb_titles;
DROP TABLE anidb_requests;
DROP TABLE anidb_queue;
DROP TABLE anidb_state;
