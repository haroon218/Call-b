-- Lists from a file, with what came in, what stayed out and a way back; and a copy of everything that a company has.
CREATE TABLE list_imports (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, res text NOT NULL, file text NOT NULL DEFAULT '', user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  at timestamptz NOT NULL DEFAULT now(), beat timestamptz NOT NULL DEFAULT now(), done_at timestamptz, lines int NOT NULL DEFAULT 0, seen int NOT NULL DEFAULT 0, added int NOT NULL DEFAULT 0, updated int NOT NULL DEFAULT 0, skipped int NOT NULL DEFAULT 0, also int NOT NULL DEFAULT 0,
  problems jsonb NOT NULL DEFAULT '[]', rest text NOT NULL DEFAULT '', made jsonb NOT NULL DEFAULT '{}', error text NOT NULL DEFAULT '', undone_at timestamptz, undone_by bigint REFERENCES users(id) ON DELETE SET NULL, undone int NOT NULL DEFAULT 0
);
COMMENT ON COLUMN list_imports.also IS 'Contacts and companies that a line named and that were not there yet';
COMMENT ON COLUMN list_imports.rest IS 'The lines that stayed out, as CSV with the reason, to correct and send again';
COMMENT ON COLUMN list_imports.made IS 'The new rows by list, so that they can go again: {"deals":[1,2]}';
CREATE INDEX ON list_imports(company_id,at DESC); CREATE UNIQUE INDEX list_imports_one ON list_imports(company_id) WHERE done_at IS NULL;

CREATE TABLE company_copies (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, status text NOT NULL DEFAULT 'wait' CHECK (status IN ('wait','work','ready','failed','over')),
  files boolean NOT NULL DEFAULT true, recordings boolean NOT NULL DEFAULT false, since date, planned boolean NOT NULL DEFAULT false, user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, ready_at timestamptz, until timestamptz, tries int NOT NULL DEFAULT 0, beat timestamptz, part text NOT NULL DEFAULT '', share int NOT NULL DEFAULT 0, file text NOT NULL DEFAULT '', bytes bigint NOT NULL DEFAULT 0, counts jsonb NOT NULL DEFAULT '{}', error text NOT NULL DEFAULT '', got_at timestamptz, got_by bigint REFERENCES users(id) ON DELETE SET NULL, open_hash bytea, open_until timestamptz
);
CREATE INDEX ON company_copies(company_id,at DESC); CREATE INDEX ON company_copies(status) WHERE status IN ('wait','work');
CREATE UNIQUE INDEX company_copies_one ON company_copies(company_id) WHERE status IN ('wait','work');
CREATE TABLE copy_setup (company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, every text NOT NULL DEFAULT '' CHECK (every IN ('','week','month')), files boolean NOT NULL DEFAULT true, recordings boolean NOT NULL DEFAULT false, keep int NOT NULL DEFAULT 2 CHECK (keep BETWEEN 1 AND 5), next_at timestamptz, user_id bigint REFERENCES users(id) ON DELETE SET NULL);
REVOKE ALL ON company_copies, copy_setup FROM sy_app; -- only the server itself, never a list or a report

UPDATE roles SET permissions=permissions||ARRAY['lists.export'] WHERE ('settings.edit'=ANY(permissions) OR 'contacts.export'=ANY(permissions)) AND NOT 'lists.export'=ANY(permissions);
UPDATE roles SET permissions=permissions||ARRAY['company.copy'] WHERE 'settings.edit'=ANY(permissions) AND 'users.edit'=ANY(permissions) AND 'privacy.edit'=ANY(permissions) AND NOT 'company.copy'=ANY(permissions);

-- A quiet import: what comes from a file is history. It starts no automation, no webhook and no other CRM, and nobody gets a message.
DO $$ DECLARE d text; BEGIN
  d := pg_get_functiondef('feed_note()'::regprocedure);
  d := replace(d, 'INSERT INTO record_feed(', 'IF current_setting(''app.quiet'',true)=''1'' THEN RETURN NULL; END IF;
  INSERT INTO record_feed(');
  IF d NOT LIKE '%app.quiet%' THEN RAISE EXCEPTION 'feed_note has changed'; END IF; EXECUTE d;
  d := pg_get_functiondef('crm_note()'::regprocedure);
  d := replace(d, 'co := NEW.company_id;', 'IF current_setting(''app.quiet'',true)=''1'' THEN RETURN NULL; END IF;
  co := NEW.company_id;');
  IF d NOT LIKE '%app.quiet%' THEN RAISE EXCEPTION 'crm_note has changed'; END IF; EXECUTE d;
  d := pg_get_functiondef('lead_new()'::regprocedure);
  d := replace(d, 'IF NEW.owner_id IS NULL AND', 'IF current_setting(''app.quiet'',true) IS DISTINCT FROM ''1'' AND NEW.owner_id IS NULL AND');
  IF d NOT LIKE '%app.quiet%' THEN RAISE EXCEPTION 'lead_new has changed'; END IF; EXECUTE d;
END $$;
-- Regular copies come in the night of the company: on Sunday, or on the first of the month.
CREATE FUNCTION copy_next(every text, zone text) RETURNS timestamptz LANGUAGE sql STABLE AS $$
  SELECT CASE every WHEN 'week' THEN (date_trunc('week',now() AT TIME ZONE zone)+interval '6 days 3 hours'+CASE WHEN now() AT TIME ZONE zone>=date_trunc('week',now() AT TIME ZONE zone)+interval '6 days 3 hours' THEN interval '7 days' ELSE interval '0' END) AT TIME ZONE zone
    WHEN 'month' THEN (date_trunc('month',now() AT TIME ZONE zone)+interval '1 month 3 hours') AT TIME ZONE zone END $$;
