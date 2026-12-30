-- NZBGet, and Weaver, which has the same API.

-- +goose Up
ALTER TABLE download_clients DROP CONSTRAINT download_clients_kind_check,
    ADD CONSTRAINT download_clients_kind_check CHECK (kind IN ('sabnzbd', 'nzbget', 'qbittorrent'));

-- +goose Down
-- Without its client a download can't be followed, so it isn't removed quietly.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT FROM download_clients WHERE kind = 'nzbget') THEN
        RAISE EXCEPTION 'remove the NZBGet and Weaver download clients in Curator before going back to an older version';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE download_clients DROP CONSTRAINT download_clients_kind_check,
    ADD CONSTRAINT download_clients_kind_check CHECK (kind IN ('sabnzbd', 'qbittorrent'));
