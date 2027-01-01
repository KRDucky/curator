-- What ffprobe found in the library's files (DESIGN.md "What a file holds").

-- +goose Up
ALTER TABLE media_files
    -- probe.Info; describes the file as it is only while probe_needed is false.
    ADD COLUMN probe jsonb,
    -- Why it couldn't be read. With probe_needed it's tried again.
    ADD COLUMN probe_error text NOT NULL DEFAULT '',
    ADD COLUMN probe_after timestamptz;
CREATE INDEX media_files_to_probe ON media_files (id) WHERE probe_needed AND missing_since IS NULL;

-- +goose Down
DROP INDEX media_files_to_probe;
UPDATE media_files SET probe_needed = true;
ALTER TABLE media_files DROP COLUMN probe, DROP COLUMN probe_error, DROP COLUMN probe_after;
