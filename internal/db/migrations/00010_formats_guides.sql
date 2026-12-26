-- Custom formats, and the guides (TRaSH-Guides, Dictionarry) they come from.
-- +goose Up
CREATE TABLE custom_formats (
    id         uuid        PRIMARY KEY,
    -- Whose rules and numbers it follows: Sonarr's for TV and Anime, Radarr's
    -- for Movies and Anime Movies.
    app        text        NOT NULL CHECK (app IN ('sonarr', 'radarr')),
    origin     text        NOT NULL CHECK (origin IN ('trash', 'dictionarry', 'user')),
    -- TRaSH's trash_id or Dictionarry's name; '' for the user's own.
    guide_id   text        NOT NULL DEFAULT '',
    -- The origin's own version (customformat.Definition). For a guide's
    -- format only a guide update writes it.
    definition jsonb       NOT NULL,
    -- The user's changes to a guide's format (customformat.Edits).
    edits      jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT custom_formats_guide_id CHECK ((origin = 'user') = (guide_id = '')),
    CONSTRAINT custom_formats_edits CHECK (origin <> 'user' OR edits IS NULL),
    CONSTRAINT custom_formats_name CHECK (COALESCE(definition->>'name', '') <> '')
);
CREATE UNIQUE INDEX custom_formats_guide ON custom_formats (origin, app, guide_id) WHERE origin <> 'user';

-- What Curator last read from each guide, whether or not the user accepted
-- it. A failed or suspicious download only sets check_error: the last good
-- copy stays.
CREATE TABLE guide_sources (
    guide       text        PRIMARY KEY CHECK (guide IN ('trash', 'dictionarry')),
    revision    text        NOT NULL DEFAULT '',
    snapshot    jsonb, -- guide.Snapshot
    fetched_at  timestamptz,
    checked_at  timestamptz,
    check_error text        NOT NULL DEFAULT '',
    CONSTRAINT guide_sources_snapshot CHECK
        ((snapshot IS NULL) = (revision = '') AND (snapshot IS NULL) = (fetched_at IS NULL))
);

-- The guide content in use that has no table of its own. Only applying or
-- undoing a change writes it. Accepted formats are in custom_formats.
CREATE TABLE guide_accepted (
    guide       text        NOT NULL CHECK (guide IN ('trash', 'dictionarry')),
    app         text        NOT NULL CHECK (app IN ('sonarr', 'radarr')),
    item        text        NOT NULL CHECK (item IN ('score_set', 'group', 'conflict', 'quality_sizes')),
    item_id     text        NOT NULL CHECK (item_id <> ''),
    revision    text        NOT NULL CHECK (revision <> ''),
    content     jsonb       NOT NULL,
    accepted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (guide, app, item, item_id)
);

-- Each difference between a guide and what Curator uses, for the user to
-- apply or skip. Nothing from a guide takes effect without one.
CREATE TABLE guide_changes (
    id         uuid        PRIMARY KEY,
    guide      text        NOT NULL CHECK (guide IN ('trash', 'dictionarry')),
    app        text        NOT NULL CHECK (app IN ('sonarr', 'radarr')),
    item       text        NOT NULL CHECK (item IN
                           ('format', 'profile', 'score_set', 'group', 'conflict', 'quality_sizes')),
    item_id    text        NOT NULL CHECK (item_id <> ''),
    revision   text        NOT NULL CHECK (revision <> ''),
    -- guide.Item's content. No before: new in the guide. No after: gone.
    before     jsonb,
    after      jsonb,
    -- What the user has to settle before it can be applied.
    blocked    text        NOT NULL DEFAULT '',
    state      text        NOT NULL DEFAULT 'pending'
                           CHECK (state IN ('pending', 'applied', 'skipped', 'undone', 'superseded')),
    reason     text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    decided_at timestamptz,
    CONSTRAINT guide_changes_has_content CHECK (before IS NOT NULL OR after IS NOT NULL),
    CONSTRAINT guide_changes_not_blocked CHECK (blocked = '' OR state NOT IN ('applied', 'undone')),
    CONSTRAINT guide_changes_decided CHECK ((state = 'pending') = (decided_at IS NULL)),
    CONSTRAINT guide_changes_has_reason CHECK (state = 'pending' OR reason <> '')
);
CREATE UNIQUE INDEX guide_changes_pending ON guide_changes (guide, app, item, item_id) WHERE state = 'pending';
CREATE INDEX guide_changes_item ON guide_changes (guide, app, item, item_id, decided_at);

-- +goose Down
DROP TABLE guide_changes;
DROP TABLE guide_accepted;
DROP TABLE guide_sources;
DROP TABLE custom_formats;
