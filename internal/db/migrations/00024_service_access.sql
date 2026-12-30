-- +goose Up
CREATE TABLE service_keys (
 id uuid PRIMARY KEY, name text NOT NULL CHECK(length(name) BETWEEN 1 AND 80),
 scope text NOT NULL CHECK(scope IN ('sonarr','radarr','both')),
 requests boolean NOT NULL DEFAULT false,
 digest bytea UNIQUE CHECK(octet_length(digest)=32),
 changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE service_log (
 seq bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, key_id uuid REFERENCES service_keys(id) ON DELETE SET NULL,
 event text NOT NULL, status int NOT NULL, at timestamptz NOT NULL DEFAULT now(),
 attempts bigint NOT NULL DEFAULT 1, failure_minute timestamptz,
 -- A 401 has no matching key. Known keys get an individual audit row
 -- even when access is refused (403). Never store invalid credentials.
 CHECK ((status = 401) = (failure_minute IS NOT NULL)),
 CHECK (status <> 401 OR key_id IS NULL)
);
CREATE UNIQUE INDEX service_log_anonymous_minute ON service_log(event,failure_minute) WHERE status=401;
CREATE INDEX service_log_by_key ON service_log(key_id);
CREATE INDEX service_log_at ON service_log(at);

-- Stable positive v3 IDs, including across backups and deletion. Never
-- renumber objects just because another title was removed.
CREATE TABLE service_ids (
 kind text NOT NULL, object_id uuid NOT NULL,
 number integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 UNIQUE(kind,object_id)
);
-- +goose StatementBegin
CREATE FUNCTION service_number() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO service_ids(kind,object_id) VALUES (TG_TABLE_NAME,NEW.id) ON CONFLICT DO NOTHING;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$
DECLARE rel text;
BEGIN
 FOREACH rel IN ARRAY ARRAY['titles','episodes','media_files','root_folders','quality_profiles'] LOOP
  EXECUTE format('CREATE TRIGGER service_number AFTER INSERT ON %I FOR EACH ROW EXECUTE FUNCTION service_number()',rel);
  EXECUTE format('INSERT INTO service_ids(kind,object_id) SELECT %L,id FROM %I ORDER BY id',rel,rel);
 END LOOP;
END;
$$;
-- +goose StatementEnd

-- Limit later episode refreshes to the seasons requested by the service.
CREATE TABLE requested_seasons (
 title_id uuid PRIMARY KEY REFERENCES titles(id) ON DELETE CASCADE,
 seasons jsonb NOT NULL CHECK(jsonb_typeof(seasons)='object')
);

CREATE TABLE media_connections (
 id uuid PRIMARY KEY, name text NOT NULL, kind text NOT NULL, library text NOT NULL,
 enabled boolean NOT NULL, sealed bytea NOT NULL, health text NOT NULL DEFAULT 'Untested',
 checked_at timestamptz
);

-- +goose Down
DROP TABLE media_connections,requested_seasons;
DROP TRIGGER service_number ON titles;
DROP TRIGGER service_number ON episodes;
DROP TRIGGER service_number ON media_files;
DROP TRIGGER service_number ON root_folders;
DROP TRIGGER service_number ON quality_profiles;
DROP FUNCTION service_number();
DROP TABLE service_ids,service_log,service_keys;
