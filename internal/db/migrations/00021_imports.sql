-- Following downloads and importing their files (DESIGN.md "Download clients").

-- +goose Up
ALTER TABLE downloads
    DROP CONSTRAINT downloads_state_check,
    DROP CONSTRAINT downloads_reason,
    DROP CONSTRAINT downloads_item,
    -- seeding: finished, and its files wait until the goal is met
    -- blocked: the user has to decide, and reason says what
    ADD CONSTRAINT downloads_state_check CHECK (state IN ('sending', 'downloading', 'unclear', 'seeding', 'importing', 'blocked', 'failed', 'imported', 'removed')),
    ADD CONSTRAINT downloads_reason CHECK (state NOT IN ('unclear', 'blocked', 'failed', 'removed') OR reason <> ''),
    ADD CONSTRAINT downloads_item CHECK (state NOT IN ('downloading', 'seeding', 'importing') OR item_id <> ''),
    -- What the client said last.
    ADD COLUMN client_state text   NOT NULL DEFAULT '',
    ADD COLUMN remaining    bigint NOT NULL DEFAULT 0 CHECK (remaining >= 0), -- bytes
    ADD COLUMN note         text   NOT NULL DEFAULT '', -- the client's, such as why it's paused
    ADD COLUMN path         text   NOT NULL DEFAULT '', -- where Curator sees its files
    ADD COLUMN gone_since   timestamptz, -- when the client stopped listing it
    ADD COLUMN import_now   boolean NOT NULL DEFAULT false, -- the user won't wait for seeding
    ADD COLUMN in_library   boolean NOT NULL DEFAULT false, -- only the client is left to do
    ADD COLUMN no_link      boolean NOT NULL DEFAULT false; -- can't be hardlinked, so it moves after seeding
DROP INDEX downloads_active;
CREATE INDEX downloads_active ON downloads (state) WHERE state IN ('sending', 'downloading', 'unclear', 'seeding', 'importing', 'blocked');

-- What an import does, one row for each file, written before the disk is
-- touched so that an interrupted import can be finished.
CREATE TABLE import_files (
    id            uuid        PRIMARY KEY,
    download_id   uuid        NOT NULL REFERENCES downloads (id) ON DELETE CASCADE,
    source        text        NOT NULL CHECK (source LIKE '/%'),
    size          bigint      NOT NULL CHECK (size >= 0),
    modified_at   timestamptz NOT NULL,
    root          text        NOT NULL CHECK (root LIKE '/%'),
    target        text        NOT NULL CHECK (target <> '' AND target NOT LIKE '/%'), -- inside root
    kind          text        NOT NULL CHECK (kind IN ('video', 'subtitle')),
    release_name  text        NOT NULL DEFAULT '',
    method        text        NOT NULL CHECK (method IN ('hardlink', 'move', 'copy')),
    episodes      jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(episodes) = 'array'), -- episode IDs
    parsed        jsonb       NOT NULL DEFAULT '{}', -- library.ParsedFile
    replaces      jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(replaces) = 'array'), -- media file IDs
    state         text        NOT NULL DEFAULT 'planned' CHECK (state IN ('planned', 'placed', 'recorded')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (download_id, source),
    UNIQUE (download_id, root, target)
);

-- Files that made way for a better one. They are kept in the recycle folder.
CREATE TABLE recycled_files (
    id           uuid        PRIMARY KEY,
    title_id     uuid        REFERENCES titles (id) ON DELETE SET NULL,
    download_id  uuid        REFERENCES downloads (id) ON DELETE SET NULL, -- what replaced it
    root         text        NOT NULL CHECK (root LIKE '/%'),
    was          text        NOT NULL, -- inside root
    path         text        NOT NULL, -- inside root
    size         bigint      NOT NULL CHECK (size >= 0),
    release_name text        NOT NULL DEFAULT '',
    moved        boolean     NOT NULL DEFAULT false, -- false: about to be
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (root, path)
);
CREATE INDEX recycled_files_title ON recycled_files (title_id);

-- +goose Down
DROP TABLE recycled_files, import_files;
UPDATE downloads SET state = 'downloading' WHERE state IN ('seeding', 'importing', 'blocked') AND item_id <> '';
UPDATE downloads SET state = 'unclear' WHERE state = 'blocked';
DROP INDEX downloads_active;
ALTER TABLE downloads
    DROP COLUMN client_state, DROP COLUMN remaining, DROP COLUMN note, DROP COLUMN path, DROP COLUMN gone_since, DROP COLUMN import_now, DROP COLUMN in_library, DROP COLUMN no_link,
    DROP CONSTRAINT downloads_state_check,
    DROP CONSTRAINT downloads_reason,
    DROP CONSTRAINT downloads_item,
    ADD CONSTRAINT downloads_state_check CHECK (state IN ('sending', 'downloading', 'unclear', 'failed', 'imported', 'removed')),
    ADD CONSTRAINT downloads_reason CHECK (state NOT IN ('unclear', 'failed', 'removed') OR reason <> ''),
    ADD CONSTRAINT downloads_item CHECK (state <> 'downloading' OR item_id <> '');
CREATE INDEX downloads_active ON downloads (state) WHERE state IN ('sending', 'downloading', 'unclear');
