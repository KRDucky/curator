-- Quality profiles: which qualities a title accepts, when upgrades stop and
-- what each custom format scores (DESIGN.md "Custom formats", BUILD-PLAN.md
-- milestone 5, task 5).

-- +goose Up
-- Lets scores require a format of their profile's app.
ALTER TABLE custom_formats ADD CONSTRAINT custom_formats_id_app UNIQUE (id, app);

-- Profile templates join the accepted guide content.
ALTER TABLE guide_accepted
    DROP CONSTRAINT guide_accepted_item_check,
    ADD CONSTRAINT guide_accepted_item_check CHECK (item IN ('score_set', 'group', 'conflict', 'quality_sizes', 'profile'));

CREATE TABLE quality_profiles (
    id            uuid        PRIMARY KEY,
    app           text        NOT NULL CHECK (app IN ('sonarr', 'radarr')),
    origin        text        NOT NULL CHECK (origin IN ('trash', 'dictionarry', 'user')),
    -- The accepted template it follows; '' for one built by hand.
    guide_id      text        NOT NULL DEFAULT '',
    -- The origin's own name and settings (profile.Settings). For a guide's
    -- profile only a guide update writes them; the user's are in edits.
    name          text        NOT NULL CHECK (btrim(name) <> ''),
    settings      jsonb       NOT NULL CHECK (jsonb_typeof(settings) = 'object'),
    edits         jsonb,      -- profile.Edits
    -- Whose formats the user wants where they overlap. Stored when the profile
    -- is made, so changing the default guide changes no profile.
    prefer        text        NOT NULL CHECK (prefer IN ('trash', 'dictionarry', 'user')),
    -- The guide it is built on; '' until it uses one. It never changes: moving
    -- to the other guide needs a preview the user reviews.
    guide         text        NOT NULL DEFAULT '' CHECK (guide IN ('', 'trash', 'dictionarry')),
    -- The user chose to use both guides' formats here. Otherwise the profile
    -- keeps to one guide (checked in Go: it depends on the scores).
    mix_guides    boolean     NOT NULL DEFAULT false,
    delay_prefer  text        NOT NULL DEFAULT '' CHECK (delay_prefer IN ('', 'usenet', 'torrent')),
    delay_usenet  integer     NOT NULL DEFAULT 0 CHECK (delay_usenet BETWEEN 0 AND 525600),   -- minutes
    delay_torrent integer     NOT NULL DEFAULT 0 CHECK (delay_torrent BETWEEN 0 AND 525600),
    -- The guides' format groups the user turned on (profile.GroupUse).
    group_uses    jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(group_uses) = 'array'),
    -- The overlapping formats and which of them score (profile.Overlap).
    -- Worked out from the scores and choices on every save.
    overlap_sets  jsonb       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(overlap_sets) = 'array'),
    -- Goes up with every change, so that a stale copy isn't saved over it.
    revision      bigint      NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT quality_profiles_guide_id CHECK ((origin = 'user') = (guide_id = '')),
    CONSTRAINT quality_profiles_guide CHECK (origin = 'user' OR guide = origin),
    CONSTRAINT quality_profiles_edits CHECK (origin <> 'user' OR edits IS NULL),
    CONSTRAINT quality_profiles_id_app UNIQUE (id, app)
);
CREATE INDEX quality_profiles_template ON quality_profiles (origin, app, guide_id) WHERE origin <> 'user';

-- What a format is worth in a profile. The guide's score and the user's are
-- apart: an update writes only the first. A format in use can't be deleted.
CREATE TABLE quality_profile_scores (
    profile_id  uuid    NOT NULL,
    format_id   uuid    NOT NULL,
    app         text    NOT NULL,
    guide_score integer,
    user_score  integer,
    PRIMARY KEY (profile_id, format_id),
    FOREIGN KEY (profile_id, app) REFERENCES quality_profiles (id, app) ON DELETE CASCADE,
    FOREIGN KEY (format_id, app) REFERENCES custom_formats (id, app),
    CONSTRAINT quality_profile_scores_value CHECK (guide_score IS NOT NULL OR user_score IS NOT NULL)
);
CREATE INDEX quality_profile_scores_format ON quality_profile_scores (format_id);

-- The user's picks for overlapping formats, kept also while the formats
-- don't overlap. A format is in at most one choice of a profile.
CREATE TABLE quality_profile_choices (
    profile_id uuid    NOT NULL,
    format_id  uuid    NOT NULL,
    app        text    NOT NULL,
    choice_id  uuid    NOT NULL, -- the same for all formats of one choice
    scoring    boolean NOT NULL,
    PRIMARY KEY (profile_id, format_id),
    FOREIGN KEY (profile_id, app) REFERENCES quality_profiles (id, app) ON DELETE CASCADE,
    FOREIGN KEY (format_id, app) REFERENCES custom_formats (id, app)
);
CREATE INDEX quality_profile_choices_format ON quality_profile_choices (format_id);

-- Each library's default profile, for titles without their own.
CREATE TABLE library_profiles (
    library    text        PRIMARY KEY CHECK (library IN ('tv', 'anime', 'movies', 'anime_movies')),
    app        text        NOT NULL,
    profile_id uuid        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (profile_id, app) REFERENCES quality_profiles (id, app),
    CONSTRAINT library_profiles_app CHECK ((library IN ('tv', 'anime')) = (app = 'sonarr'))
);
CREATE INDEX library_profiles_profile ON library_profiles (profile_id);

-- The titles with a profile of their own.
CREATE TABLE title_profiles (
    title_id   uuid        PRIMARY KEY,
    title_kind text        NOT NULL,
    app        text        NOT NULL,
    profile_id uuid        NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (title_id, title_kind) REFERENCES titles (id, kind) ON DELETE CASCADE,
    FOREIGN KEY (profile_id, app) REFERENCES quality_profiles (id, app),
    CONSTRAINT title_profiles_app CHECK ((title_kind = 'series') = (app = 'sonarr'))
);
CREATE INDEX title_profiles_profile ON title_profiles (profile_id);

-- +goose Down
DROP TABLE title_profiles;
DROP TABLE library_profiles;
DROP TABLE quality_profile_choices;
DROP TABLE quality_profile_scores;
DROP TABLE quality_profiles;
-- The older schema can't hold templates, nor use a group that names one.
-- The guide offers both again after the next upgrade.
DELETE FROM guide_accepted
    WHERE item = 'profile' OR (item = 'group' AND content->'profiles' NOT IN ('[]', 'null'));
ALTER TABLE guide_accepted
    DROP CONSTRAINT guide_accepted_item_check,
    ADD CONSTRAINT guide_accepted_item_check CHECK (item IN ('score_set', 'group', 'conflict', 'quality_sizes'));
ALTER TABLE custom_formats DROP CONSTRAINT custom_formats_id_app;
