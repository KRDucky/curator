-- Source events are evidence of prior activity, separate from Curator's decisions.
-- Never retain source API keys, arbitrary event data or download URLs.
-- +goose Up
CREATE TABLE imported_history (
    id uuid PRIMARY KEY,
    title_id uuid NOT NULL REFERENCES titles(id) ON DELETE CASCADE,
    app text NOT NULL CHECK (app IN ('sonarr','radarr')),
    source text NOT NULL CHECK (source <> ''),
    source_id bigint NOT NULL CHECK (source_id > 0),
    episode_id bigint,
    event_type text NOT NULL CHECK (event_type <> ''),
    release_name text NOT NULL,
    occurred_at timestamptz NOT NULL,
    UNIQUE (app, source, source_id)
);
CREATE INDEX imported_history_title ON imported_history (title_id, occurred_at DESC);

-- +goose Down
DROP TABLE imported_history;
