-- Importing a folder (Ian, 2027-01-01): Curator first lists what it finds in a
-- root folder, the user checks it, and only then is anything added. One scan
-- per root folder; a new one replaces it.

-- +goose Up
CREATE TABLE folder_scans (
    id             uuid PRIMARY KEY,
    root_folder_id uuid NOT NULL UNIQUE REFERENCES root_folders (id) ON DELETE CASCADE,
    state          text NOT NULL CHECK (state IN ('looking', 'ready', 'importing', 'failed')),
    total          integer NOT NULL DEFAULT 0, -- folders no title owns
    existing       integer NOT NULL DEFAULT 0, -- folders that are titles already
    loose          integer NOT NULL DEFAULT 0, -- videos directly in the root folder
    message        text NOT NULL DEFAULT '',   -- why it failed
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE folder_scan_rows (
    id          uuid PRIMARY KEY,
    scan_id     uuid NOT NULL REFERENCES folder_scans (id) ON DELETE CASCADE,
    path        text NOT NULL,
    files       integer NOT NULL DEFAULT 0,
    -- The title it is, by Curator's match or (picked) the user's choice.
    provider    text NOT NULL DEFAULT '',
    provider_id text NOT NULL DEFAULT '',
    name        text NOT NULL DEFAULT '',
    year        integer NOT NULL DEFAULT 0,
    picked      boolean NOT NULL DEFAULT false,
    matched_by  text NOT NULL DEFAULT '',
    reason      text NOT NULL DEFAULT '', -- why there is no sure match
    candidates  jsonb NOT NULL DEFAULT '[]',
    state       text NOT NULL CHECK (state IN ('found', 'unsure', 'waiting', 'importing', 'imported', 'failed')),
    track       text NOT NULL DEFAULT 'all',
    -- No foreign key: if the profile is deleted before the import, that has to
    -- be said, not turned into the library's default.
    profile_id  uuid,
    message     text NOT NULL DEFAULT '', -- what came of importing it
    title_id    uuid REFERENCES titles (id) ON DELETE SET NULL,
    -- Its import stopped halfway, so its title may be there without its files.
    interrupted boolean NOT NULL DEFAULT false,
    UNIQUE (scan_id, path),
    CHECK ((provider = '') = (provider_id = ''))
);
CREATE INDEX folder_scan_rows_title ON folder_scan_rows (title_id) WHERE title_id IS NOT NULL;

-- +goose Down
DROP TABLE folder_scan_rows;
DROP TABLE folder_scans;
