-- Every decision on a release for a title, with the checks and scores behind
-- it (DESIGN.md "Decision engine", BUILD-PLAN.md milestone 5, task 6).

-- +goose Up
CREATE TABLE decisions (
    id              uuid        PRIMARY KEY,
    -- Kept without its title when that is deleted: a grab stays explained.
    title_id        uuid        REFERENCES titles (id) ON DELETE SET NULL,
    title_name      text        NOT NULL CHECK (title_name <> ''),
    release_name    text        NOT NULL CHECK (release_name <> ''),
    verdict         text        NOT NULL CHECK (verdict IN ('grabbed', 'not_needed', 'waiting', 'rejected', 'override')),
    reason          text        NOT NULL CHECK (reason <> ''),
    score           integer     NOT NULL,
    -- The user's reason, for an override, and the decision it overrules. That
    -- one may be cleaned up before it.
    override_reason text        NOT NULL DEFAULT '',
    override_of     uuid        UNIQUE REFERENCES decisions (id) ON DELETE SET NULL,
    decided_at      timestamptz NOT NULL,
    trace           jsonb       NOT NULL, -- decision.Decision
    CONSTRAINT decisions_override CHECK ((verdict = 'override') = (btrim(override_reason) <> '')),
    CONSTRAINT decisions_override_of CHECK (override_of IS NULL OR verdict = 'override'),
    CONSTRAINT decisions_trace CHECK (jsonb_typeof(trace) = 'object' AND trace->>'verdict' IS NOT DISTINCT FROM verdict)
);
-- A title's history, newest first: IDs go up with time.
CREATE INDEX decisions_title ON decisions (title_id, id);
-- What the cleanup looks for. Grabs and overrides are kept.
CREATE INDEX decisions_ordinary ON decisions (decided_at) WHERE verdict NOT IN ('grabbed', 'override');

-- +goose Down
DROP TABLE decisions;
