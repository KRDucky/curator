-- Looking up a file at AniDB by its hash (Ian, 2027-01-01), to tell which anime
-- a folder is. AniDB only offers that over UDP, with the user's own account
-- and client. Its password and key are in the secrets table.

-- +goose Up
CREATE TABLE anidb_udp (
    single         boolean     PRIMARY KEY DEFAULT true CHECK (single), -- one row
    mode           text        NOT NULL DEFAULT 'off' CHECK (mode IN ('off', 'unsure', 'all')),
    username       text        NOT NULL DEFAULT '',
    client         text        NOT NULL DEFAULT '',
    client_version integer     NOT NULL DEFAULT 0,
    port           integer     NOT NULL DEFAULT 45678 CHECK (port BETWEEN 1025 AND 65535), -- AniDB wants a fixed one
    next_at        timestamptz, -- no packet before this
    bans           integer     NOT NULL DEFAULT 0 CHECK (bans >= 0),     -- in a row
    failures       integer     NOT NULL DEFAULT 0 CHECK (failures >= 0), -- in a row
    paused_until   timestamptz,
    pause_kind     text        NOT NULL DEFAULT '' CHECK (pause_kind IN ('', 'login', 'ban', 'failure')),
    pause_reason   text        NOT NULL DEFAULT '',
    CHECK (client = '' AND client_version = 0 OR client ~ '^[a-z0-9]{2,32}$' AND client_version > 0),
    CHECK (paused_until IS NULL OR pause_kind <> '' AND pause_reason <> '')
);
INSERT INTO anidb_udp DEFAULT VALUES;

-- What a file's hash is, and which anime AniDB says it belongs to. A file with
-- another size or date is a new one.
CREATE TABLE anidb_files (
    path        text        PRIMARY KEY,
    size        bigint      NOT NULL,
    modified_at timestamptz NOT NULL,
    ed2k        text        NOT NULL CHECK (ed2k ~ '^[0-9a-f]{32}$'),
    aid         integer     CHECK (aid >= 0), -- 0: AniDB doesn't know it; null: not asked yet
    asked_at    timestamptz,
    CHECK ((aid IS NULL) = (asked_at IS NULL))
);
CREATE INDEX anidb_files_hash ON anidb_files (ed2k, size);
CREATE INDEX anidb_files_asked ON anidb_files (asked_at);

ALTER TABLE folder_scan_rows
    ADD COLUMN file_check text NOT NULL DEFAULT '' CHECK (file_check IN ('', 'waiting', 'done', 'matched')),
    ADD COLUMN check_note text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE folder_scan_rows DROP COLUMN file_check, DROP COLUMN check_note;
DROP TABLE anidb_files;
DROP TABLE anidb_udp;
DELETE FROM secrets WHERE name IN ('anidb.password', 'anidb.udp_key');
