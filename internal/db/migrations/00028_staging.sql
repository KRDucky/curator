-- An imported library is staged first (DESIGN.md "Staging").

-- +goose Up
ALTER TABLE root_folders ADD COLUMN staged boolean NOT NULL DEFAULT false;
-- A title goes live on its own. While it's staged, nothing changes its files.
ALTER TABLE titles ADD COLUMN staged boolean NOT NULL DEFAULT false;
CREATE INDEX titles_staged ON titles (root_folder_id) WHERE staged;

-- Applying a staged root folder is a rename of its titles. A preview has no
-- names yet; the titles the user picks from it go to a rename of their own.
ALTER TABLE renames ADD COLUMN root_folder_id uuid REFERENCES root_folders (id) ON DELETE CASCADE;
ALTER TABLE renames ADD COLUMN names text NOT NULL DEFAULT '' CHECK (names IN ('', 'rename', 'keep'));
ALTER TABLE renames ADD COLUMN stop boolean NOT NULL DEFAULT false; -- before the next title
ALTER TABLE renames ADD COLUMN follows uuid; -- the rename whose leftovers a preview shows
CREATE INDEX renames_root ON renames (root_folder_id) WHERE root_folder_id IS NOT NULL;
ALTER TABLE rename_titles ADD COLUMN seen text NOT NULL DEFAULT '';  -- what the title was when the user looked
ALTER TABLE rename_titles ADD COLUMN needs text NOT NULL DEFAULT ''; -- why the user should look first
ALTER TABLE rename_titles ADD COLUMN live_at timestamptz;

-- +goose Down
DELETE FROM renames WHERE root_folder_id IS NOT NULL;
ALTER TABLE rename_titles DROP COLUMN live_at, DROP COLUMN needs, DROP COLUMN seen;
ALTER TABLE renames DROP COLUMN follows, DROP COLUMN stop, DROP COLUMN names, DROP COLUMN root_folder_id;
ALTER TABLE titles DROP COLUMN staged;
ALTER TABLE root_folders DROP COLUMN staged;
