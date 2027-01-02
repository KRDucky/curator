-- +goose Up
CREATE TABLE prowlarr_connection (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    base_url text NOT NULL,
    token_hash bytea NOT NULL CHECK (octet_length(token_hash)=32)
);

-- Prowlarr uses integer IDs. Keep its two application views separate,
-- including when both push the same tracker for different libraries.
CREATE TABLE prowlarr_feeds (
    id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    app text NOT NULL CHECK (app IN ('sonarr','radarr')),
    indexer_id uuid NOT NULL UNIQUE REFERENCES indexers(id) ON DELETE CASCADE,
    endpoint text NOT NULL,
    resource jsonb NOT NULL,
    UNIQUE (app,endpoint)
);

-- +goose Down
DROP TABLE prowlarr_feeds, prowlarr_connection;
