-- AniDB banned Ian's address after 37 requests four seconds apart (2027-01-01).
-- Titles the user opens now have an hourly limit of their own, and users can
-- use their own AniDB client.

-- +goose Up
ALTER TABLE anidb_requests ADD COLUMN opened boolean NOT NULL DEFAULT false; -- for a title the user opened
ALTER TABLE anidb_state
    ADD COLUMN client         text    NOT NULL DEFAULT '', -- empty: Curator's own
    ADD COLUMN client_version integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT anidb_state_client CHECK (client = '' AND client_version = 0 OR client ~ '^[a-z0-9]{2,32}$' AND client_version > 0);

-- +goose Down
ALTER TABLE anidb_state DROP COLUMN client, DROP COLUMN client_version;
ALTER TABLE anidb_requests DROP COLUMN opened;
