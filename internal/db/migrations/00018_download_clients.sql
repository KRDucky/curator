-- Download clients (DESIGN.md "Download clients"). Passwords and API keys are
-- in secrets, never here.

-- +goose Up
CREATE TABLE download_clients (
    id          uuid        PRIMARY KEY,
    kind        text        NOT NULL CHECK (kind IN ('sabnzbd', 'qbittorrent')),
    name        text        NOT NULL CHECK (btrim(name) <> ''),
    url         text        NOT NULL CHECK (url ~ '^https?://'),
    username    text        NOT NULL DEFAULT '',
    settings    jsonb       NOT NULL CHECK (jsonb_typeof(settings) = 'object'), -- downloadclient.Settings
    paused      boolean     NOT NULL DEFAULT false,

    failures    integer     NOT NULL DEFAULT 0 CHECK (failures >= 0), -- of one kind in a row
    fail_kind   text        NOT NULL DEFAULT '',
    fail_reason text        NOT NULL DEFAULT '',
    retry_at    timestamptz, -- nothing is asked before
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(), -- by the user
    CONSTRAINT download_clients_failure CHECK ((failures = 0) = (fail_kind = ''))
);

-- +goose Down
DROP TABLE download_clients;
