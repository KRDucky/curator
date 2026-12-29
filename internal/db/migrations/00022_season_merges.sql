-- Duplicate season folders of a title that are made one (DESIGN.md "Naming
-- and import").

-- +goose Up
CREATE TABLE season_merges (
    id         uuid        PRIMARY KEY,
    title_id   uuid        NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    season     integer     NOT NULL CHECK (season >= 0),
    root       text        NOT NULL CHECK (root LIKE '/%'),
    folder     text        NOT NULL CHECK (folder <> '' AND folder NOT LIKE '/%'), -- where all goes, inside root
    -- stopped: the user has to look, and reason says why
    state      text        NOT NULL CHECK (state IN ('moving', 'done', 'undoing', 'undone', 'stopped')),
    reason     text        NOT NULL DEFAULT '',
    undo       boolean     NOT NULL DEFAULT false, -- the user wants it undone, so it isn't done again
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (state <> 'stopped' OR reason <> '')
);
CREATE INDEX season_merges_title ON season_merges (title_id, id);
CREATE UNIQUE INDEX season_merges_open ON season_merges (title_id) WHERE state IN ('moving', 'undoing');

-- One row for each file, written before the disk is touched so that an
-- interrupted merge can be finished, and a finished one undone.
CREATE TABLE season_moves (
    id          uuid        PRIMARY KEY,
    merge_id    uuid        NOT NULL REFERENCES season_merges (id) ON DELETE CASCADE,
    was         text        NOT NULL CHECK (was <> '' AND was NOT LIKE '/%'), -- inside root
    path        text        NOT NULL CHECK (path <> '' AND path NOT LIKE '/%'), -- inside root
    same_as     text        NOT NULL DEFAULT '', -- the identical file that stays, if this one goes to the recycle folder
    dropped     jsonb       NOT NULL DEFAULT '{}', -- what was known about a file that went to the recycle folder, for undo
    size        bigint      NOT NULL CHECK (size >= 0),
    modified_at timestamptz NOT NULL,
    moved       boolean     NOT NULL DEFAULT false,
    UNIQUE (merge_id, was),
    UNIQUE (merge_id, path)
);

-- +goose Down
DROP TABLE season_moves, season_merges;
