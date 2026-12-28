-- +goose Up
CREATE TABLE library_imports (
    id uuid PRIMARY KEY,
    source jsonb NOT NULL,
    revision text NOT NULL,
    total integer NOT NULL,
    summary jsonb,
    problem text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);
CREATE UNIQUE INDEX one_active_import ON library_imports ((true)) WHERE finished_at IS NULL;
CREATE TABLE library_import_rows (
    run_id uuid NOT NULL REFERENCES library_imports ON DELETE CASCADE,
    position integer NOT NULL,
    outcome jsonb NOT NULL,
    PRIMARY KEY (run_id, position)
);

-- A killed worker can exhaust the last lease without reaching its cleanup.
-- +goose StatementBegin
CREATE FUNCTION finish_abandoned_import() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE library_imports SET finished_at=now(), problem='Import interrupted. Preview again to retry.'
        WHERE id=NEW.id AND finished_at IS NULL;
    DELETE FROM secrets WHERE name='migration.' || replace(NEW.id::text,'-','') || '.api_key';
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER abandoned_import AFTER UPDATE OF state ON jobs
    FOR EACH ROW WHEN (NEW.kind='library.import' AND NEW.state='failed')
    EXECUTE FUNCTION finish_abandoned_import();

-- +goose Down
DROP TRIGGER abandoned_import ON jobs;
DROP FUNCTION finish_abandoned_import();
DROP TABLE library_import_rows, library_imports;
