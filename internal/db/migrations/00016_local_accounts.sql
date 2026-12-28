-- +goose Up
CREATE TABLE local_accounts (
    id uuid PRIMARY KEY,
    username text NOT NULL CHECK (length(username) BETWEEN 1 AND 80),
    salt bytea NOT NULL CHECK (octet_length(salt) = 16),
    password_hash bytea NOT NULL CHECK (octet_length(password_hash) = 32),
    role text NOT NULL CHECK (role IN ('admin','viewer','service')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX local_accounts_name ON local_accounts(lower(username));
CREATE TABLE local_sessions (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    account_id uuid NOT NULL REFERENCES local_accounts(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX local_sessions_expiry ON local_sessions(expires_at);
CREATE TABLE sign_in_attempts (
    address inet PRIMARY KEY,
    attempts integer NOT NULL,
    reset_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE sign_in_attempts;
DROP TABLE local_sessions;
DROP TABLE local_accounts;
