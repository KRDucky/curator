-- Local metadata evidence and export ownership, separate from media identity.
-- A scan must never confer permission to replace an existing sidecar.
-- +goose Up
CREATE TABLE library_nfo_sidecars (
    root_folder_id uuid NOT NULL REFERENCES root_folders (id) ON DELETE CASCADE,
    path text NOT NULL CHECK (path LIKE '/%' AND length(path) <= 4096),
    title_path text NOT NULL CHECK (title_path LIKE '/%'),
    scope text NOT NULL CHECK (scope IN ('movie', 'tvshow', 'season', 'episodedetails')),
    snapshot jsonb NOT NULL,
    document jsonb NOT NULL,
    read_error text NOT NULL DEFAULT '',
    exported_snapshot jsonb,
    export_error text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (root_folder_id, path)
);
CREATE INDEX library_nfo_title_path ON library_nfo_sidecars (root_folder_id, title_path);
CREATE INDEX library_nfo_document ON library_nfo_sidecars USING gin (document jsonb_path_ops);

-- +goose Down
DROP TABLE library_nfo_sidecars;
