-- Provider keys, client passwords and other services' secrets, encrypted by
-- the secrets package (AES-256-GCM, key in CURATOR_CONFIG_DIR/secret.key).
-- A database dump alone doesn't expose them. The name is bound into the
-- ciphertext, so a value copied to another row doesn't decrypt.

-- +goose Up
CREATE TABLE secrets (
    name       text        PRIMARY KEY CHECK (name ~ '^[a-z0-9]+(\.[a-z0-9_]+)+$'),
    ciphertext bytea       NOT NULL CHECK (octet_length(ciphertext) > 28),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE secrets;
