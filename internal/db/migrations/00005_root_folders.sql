-- Root folders: the container paths each library keeps titles in
-- (DESIGN.md "Libraries and data model", Files screen). Every file Curator
-- touches must resolve to a path under one of them.

-- +goose Up
CREATE TABLE root_folders (
    id         uuid        PRIMARY KEY,
    library    text        NOT NULL CHECK (library IN ('tv', 'anime', 'movies', 'anime_movies')),
    -- Absolute, cleaned container path without a trailing slash, as the
    -- user entered it (symlinks are resolved when a path is checked, not here).
    path       text        NOT NULL UNIQUE
                           CHECK (path LIKE '/%' AND path <> '/' AND path NOT LIKE '%/' AND length(path) <= 4096),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX root_folders_library ON root_folders (library);

-- +goose Down
DROP TABLE root_folders;
