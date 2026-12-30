-- What a library import preview showed, so that a refused import can say what
-- changed since (DESIGN.md "Migration"). Revision is the hash of snapshot.

-- +goose Up
CREATE TABLE library_previews (
    revision   text        PRIMARY KEY,
    snapshot   jsonb       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE library_previews;
