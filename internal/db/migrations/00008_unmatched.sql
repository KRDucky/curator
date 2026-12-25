-- +goose Up
-- Folders and files Curator found in a root folder but couldn't place
-- without the user ("Unmatched files", counted as Needs you). Each says why.
CREATE TABLE unmatched (
    id             uuid PRIMARY KEY,
    path           text NOT NULL UNIQUE CHECK (path LIKE '/%' AND length(path) <= 4096),
    kind           text NOT NULL CHECK (kind IN ('folder', 'file')),
    library        text NOT NULL CHECK (library IN ('tv', 'anime', 'movies', 'anime_movies')),
    root_folder_id uuid NOT NULL REFERENCES root_folders ON DELETE CASCADE,
    -- Set for a file of a title already in the library.
    title_id       uuid REFERENCES titles ON DELETE CASCADE,
    reason         text NOT NULL CHECK (reason <> ''),
    -- Titles it might be: [{"provider","id","name","year"}].
    candidates     jsonb NOT NULL DEFAULT '[]',
    -- What the name says (library.ParsedFile for files).
    parsed         jsonb NOT NULL DEFAULT '{}',
    size           bigint CHECK (size >= 0),
    found_at       timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (kind = 'file' OR title_id IS NULL)
);
CREATE INDEX unmatched_library ON unmatched (library, path);
CREATE INDEX unmatched_title ON unmatched (title_id) WHERE title_id IS NOT NULL;
CREATE INDEX unmatched_root ON unmatched (root_folder_id);

-- +goose Down
DROP TABLE unmatched;
