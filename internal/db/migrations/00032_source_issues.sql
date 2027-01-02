-- What's wrong with where a title gets its metadata or episodes from, found
-- when it was refreshed (Ian, 2027-01-01). Empty: nothing.

-- +goose Up
ALTER TABLE titles
    -- dropped: the provider no longer has the title. episodes: its episode list
    -- lost so much that it wasn't used.
    ADD COLUMN source_issue   text NOT NULL DEFAULT '' CHECK (source_issue IN ('', 'dropped', 'episodes')),
    ADD COLUMN source_warning text NOT NULL DEFAULT '',
    ADD CONSTRAINT titles_source_warning CHECK ((source_issue = '') = (source_warning = ''));

-- +goose Down
ALTER TABLE titles DROP COLUMN source_issue, DROP COLUMN source_warning;
