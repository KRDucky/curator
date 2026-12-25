-- Titles in the libraries (series and movies), their episodes and their
-- files (DESIGN.md "Libraries and data model"; BUILD-PLAN.md milestone 4).
-- Seasons aren't stored: they're the distinct season numbers of a series'
-- episodes, and have no settings of their own.

-- +goose Up
CREATE TABLE titles (
    id              uuid        PRIMARY KEY,
    -- The metadata item (step 3) this title is. One title per item: a
    -- title is in one library.
    item_id         uuid        NOT NULL UNIQUE,
    kind            text        NOT NULL CHECK (kind IN ('series', 'movie')),
    library         text        NOT NULL CHECK (library IN ('tv', 'anime', 'movies', 'anime_movies')),
    -- Where this title's metadata comes from ("Metadata from: AniList").
    -- Titles keep their source when a library's priority changes.
    source_provider text        NOT NULL CHECK (source_provider <> ''),
    source_id       text        NOT NULL CHECK (source_id <> ''),
    -- Series only: the provider's episode order ('' is its aired order).
    ordering        text        NOT NULL DEFAULT '',
    -- Copies of the metadata, for sorting and lists without the cache.
    name            text        NOT NULL CHECK (name <> ''),
    sort_name       text        NOT NULL,
    year            integer     CHECK (year BETWEEN 1800 AND 3000),
    -- The title's folder: absolute container path under root_folder_id.
    path            text        NOT NULL UNIQUE CHECK (path LIKE '/%' AND path NOT LIKE '%/'),
    root_folder_id  uuid        NOT NULL REFERENCES root_folders (id),
    -- The title's Tracked toggle, and whether episodes that appear later
    -- are tracked (set from the Track choice when the title was added).
    tracked         boolean     NOT NULL,
    track_new       boolean     NOT NULL,
    added_at        timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (item_id, kind) REFERENCES metadata_items (id, kind),
    CHECK ((kind = 'series') = (library IN ('tv', 'anime'))),
    CHECK (kind = 'series' OR ordering = ''),
    -- Referenced by episodes and files so they can't attach to a title of
    -- the wrong kind.
    UNIQUE (id, kind)
);
CREATE INDEX titles_library_sort ON titles (library, sort_name);
CREATE INDEX titles_root_folder ON titles (root_folder_id);

CREATE TABLE episodes (
    id          uuid        PRIMARY KEY,
    title_id    uuid        NOT NULL,
    title_kind  text        NOT NULL DEFAULT 'series' CHECK (title_kind = 'series'),
    season      integer     NOT NULL CHECK (season >= 0),  -- 0 holds specials
    number      integer     NOT NULL CHECK (number >= 0),
    absolute    integer     CHECK (absolute > 0),
    -- The source provider's episode ID; '' for a pending episode.
    source_id   text        NOT NULL DEFAULT '',
    name        text        NOT NULL DEFAULT '',
    aired       timestamptz,
    runtime     integer     CHECK (runtime >= 0),          -- minutes
    tracked     boolean     NOT NULL,
    -- Made from a file before the provider listed the episode ("Episode 65
    -- isn't on AniList yet"); filled in when the metadata arrives.
    pending     boolean     NOT NULL DEFAULT false,
    -- Set when the provider stopped listing an episode that still has a
    -- file, so it's kept and the reason shown.
    note        text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (title_id, title_kind) REFERENCES titles (id, kind) ON DELETE CASCADE,
    UNIQUE (title_id, season, number),
    UNIQUE (id, title_id),
    CHECK (pending = (source_id = ''))
);
CREATE INDEX episodes_absolute ON episodes (title_id, absolute) WHERE absolute IS NOT NULL;
CREATE INDEX episodes_aired ON episodes (aired) WHERE aired IS NOT NULL;

CREATE TABLE media_files (
    id            uuid        PRIMARY KEY,
    title_id      uuid        NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    -- Absolute container path. A linked film's file may still sit in its
    -- series' folder until it's renamed, so it isn't tied to the title's
    -- folder, only to a root folder (checked by Curator).
    path          text        NOT NULL UNIQUE CHECK (path LIKE '/%'),
    size          bigint      NOT NULL CHECK (size >= 0),
    modified_at   timestamptz NOT NULL,
    -- The release name the file came from, if known, and what the parser
    -- read from it (quality, group, edition, languages).
    release_name  text        NOT NULL DEFAULT '',
    parsed        jsonb       NOT NULL DEFAULT '{}',
    -- How it got here: adopted in place, or imported by hardlink, move or copy.
    import_method text        NOT NULL CHECK (import_method IN ('adopted', 'hardlink', 'move', 'copy')),
    added_at      timestamptz NOT NULL DEFAULT now(),
    -- Set by a rescan when the file is gone; cleared if it comes back.
    missing_since timestamptz,
    -- true until ffprobe has read the file as it is now; a rescan that sees
    -- a new size or modified time sets it again.
    probe_needed  boolean     NOT NULL DEFAULT true,
    UNIQUE (id, title_id)
);
CREATE INDEX media_files_title ON media_files (title_id);

-- Which episodes a file holds: several for a multi-episode file, none
-- while it waits for you to say which. Both belong to the same title.
CREATE TABLE episode_files (
    file_id    uuid NOT NULL,
    episode_id uuid NOT NULL,
    title_id   uuid NOT NULL,
    PRIMARY KEY (file_id, episode_id),
    FOREIGN KEY (file_id, title_id) REFERENCES media_files (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (episode_id, title_id) REFERENCES episodes (id, title_id)
);
CREATE INDEX episode_files_episode ON episode_files (episode_id);

-- +goose Down
DROP TABLE episode_files;
DROP TABLE media_files;
DROP TABLE episodes;
DROP TABLE titles;
