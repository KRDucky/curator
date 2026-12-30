-- An imported library is staged first (DESIGN.md "Staging").

-- +goose Up
ALTER TABLE root_folders ADD COLUMN staged boolean NOT NULL DEFAULT false;
-- A title goes live on its own. While it's staged, nothing changes its files.
ALTER TABLE titles ADD COLUMN staged boolean NOT NULL DEFAULT false;
CREATE INDEX titles_staged ON titles (root_folder_id) WHERE staged;

-- +goose Down
ALTER TABLE titles DROP COLUMN staged;
ALTER TABLE root_folders DROP COLUMN staged;
