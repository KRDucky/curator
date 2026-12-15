-- Conventions for every migration (PostgreSQL only):
--   * Primary keys are uuid holding UUIDv7 values made by Curator, so they sort
--     by creation time (db.NewID). No database default: gen_random_uuid() makes
--     v4 IDs, and uuidv7() needs PostgreSQL 18 while Curator supports 15+.
--   * Timestamps are timestamptz. Structured data is jsonb.
--   * Status columns are text with a CHECK, so adding a state is one ALTER.

-- +goose Up
CREATE TABLE settings (
    key        text        PRIMARY KEY,
    value      jsonb       NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE jobs (
    id           uuid        PRIMARY KEY,
    kind         text        NOT NULL,
    payload      jsonb       NOT NULL DEFAULT '{}',
    state        text        NOT NULL DEFAULT 'pending'
                             CHECK (state IN ('pending', 'running', 'done', 'failed')),
    attempts     integer     NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts integer     NOT NULL DEFAULT 5 CHECK (max_attempts >= 1),
    run_at       timestamptz NOT NULL DEFAULT now(),
    locked_by    text,
    lease_until  timestamptz,
    last_error   text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz,
    CONSTRAINT jobs_running_has_lease CHECK ((state = 'running') = (lease_until IS NOT NULL)),
    CONSTRAINT jobs_failed_has_reason CHECK (state <> 'failed' OR last_error IS NOT NULL)
);

-- Claiming looks for due pending jobs and for running jobs whose lease ran out.
CREATE INDEX jobs_pending_run_at ON jobs (run_at) WHERE state = 'pending';
CREATE INDEX jobs_running_lease_until ON jobs (lease_until) WHERE state = 'running';
CREATE INDEX jobs_kind_state ON jobs (kind, state);

-- +goose Down
DROP TABLE jobs;
DROP TABLE settings;
