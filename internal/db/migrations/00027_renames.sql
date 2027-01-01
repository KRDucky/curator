-- Renaming a library's files and folders (DESIGN.md "Naming and import").

-- +goose Up
CREATE TABLE renames (
    id         uuid        PRIMARY KEY,
    library    text        NOT NULL,
    state      text        NOT NULL CHECK (state IN ('queued', 'scanning', 'ready', 'renaming', 'done', 'undoing', 'undone', 'failed')),
    message    text        NOT NULL DEFAULT '',
    revision   text        NOT NULL DEFAULT '', -- of all rows, which the user approves
    formats    jsonb       NOT NULL,            -- rename.Settings
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
-- One at a time works on a library.
CREATE UNIQUE INDEX renames_busy ON renames (library) WHERE state IN ('queued', 'scanning', 'renaming', 'undoing');

CREATE TABLE rename_titles (
    id         uuid PRIMARY KEY,
    rename_id  uuid NOT NULL REFERENCES renames (id) ON DELETE CASCADE,
    title_id   uuid NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    root       text NOT NULL CHECK (root LIKE '/%'),
    folder     text NOT NULL CHECK (folder LIKE '/%'),
    new_folder text NOT NULL CHECK (new_folder LIKE '/%'),
    -- Which folder it is, written down before it's renamed.
    identity   text NOT NULL DEFAULT '',
    state      text NOT NULL DEFAULT 'planned' CHECK (state IN ('planned', 'moving', 'done', 'undoing', 'undone', 'skipped', 'stopped')),
    problem    text NOT NULL DEFAULT '',
    UNIQUE (rename_id, title_id)
);
CREATE INDEX rename_titles_title ON rename_titles (title_id);

-- One row for each file, written before the disk is touched so that an
-- interrupted rename can be finished, and a finished one undone.
CREATE TABLE rename_moves (
    id              uuid        PRIMARY KEY,
    rename_title_id uuid        NOT NULL REFERENCES rename_titles (id) ON DELETE CASCADE,
    was             text        NOT NULL CHECK (was <> '' AND was NOT LIKE '/%'), -- inside the title's folder
    path            text        NOT NULL CHECK (path NOT LIKE '/%'),
    size            bigint      NOT NULL DEFAULT 0 CHECK (size >= 0),
    modified_at     timestamptz NOT NULL,
    problem         text        NOT NULL DEFAULT '',
    moved           boolean     NOT NULL DEFAULT false,
    UNIQUE (rename_title_id, was)
);

-- +goose Down
DROP TABLE rename_moves, rename_titles, renames;
