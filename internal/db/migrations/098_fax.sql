-- Fax: lines with their own settings, and every fax in and out.
CREATE TABLE fax_lines (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT true,
  number_id bigint REFERENCES numbers(id) ON DELETE SET NULL, head text NOT NULL DEFAULT '', fine boolean NOT NULL DEFAULT true, ecm boolean NOT NULL DEFAULT true,
  tries int NOT NULL DEFAULT 3 CHECK (tries BETWEEN 1 AND 10), pause_minutes int NOT NULL DEFAULT 5 CHECK (pause_minutes BETWEEN 1 AND 240), at_once int NOT NULL DEFAULT 2 CHECK (at_once BETWEEN 1 AND 50),
  cover boolean NOT NULL DEFAULT false, cover_text text NOT NULL DEFAULT '', mail_to text NOT NULL DEFAULT '', mail_file boolean NOT NULL DEFAULT true, tell_sender boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON fax_lines(company_id);
COMMENT ON COLUMN fax_lines.number_id IS 'The own number that the other side sees';
COMMENT ON COLUMN fax_lines.at_once IS 'Faxes that go out at the same time';

CREATE TABLE faxes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, line_id bigint REFERENCES fax_lines(id) ON DELETE SET NULL, direction text NOT NULL CHECK (direction IN ('in','out')),
  number text NOT NULL DEFAULT '', ours text NOT NULL DEFAULT '', name text NOT NULL DEFAULT '', title text NOT NULL DEFAULT '', contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, org_id bigint REFERENCES organizations(id) ON DELETE SET NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, status text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting','sending','receiving','done','partly','failed','cancelled')), problem text NOT NULL DEFAULT '',
  pages int NOT NULL DEFAULT 0, pages_done int NOT NULL DEFAULT 0, tries int NOT NULL DEFAULT 0, max_tries int NOT NULL DEFAULT 3, next_at timestamptz NOT NULL DEFAULT now(),
  file_id bigint REFERENCES media_files(id) ON DELETE SET NULL, picture_id bigint REFERENCES media_files(id) ON DELETE SET NULL, about text NOT NULL DEFAULT '', about_id bigint, source text NOT NULL DEFAULT 'panel', batch text NOT NULL DEFAULT '',
  station text NOT NULL DEFAULT '', rate int NOT NULL DEFAULT 0, way text NOT NULL DEFAULT '', seconds int NOT NULL DEFAULT 0, trunk_id bigint REFERENCES trunks(id) ON DELETE SET NULL, call_id bigint REFERENCES calls(id) ON DELETE SET NULL,
  seen_at timestamptz, seen_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), started_at timestamptz, done_at timestamptz
);
CREATE INDEX ON faxes(company_id,direction,created_at DESC);
CREATE INDEX ON faxes(contact_id);
CREATE INDEX faxes_due ON faxes(next_at) WHERE status='waiting';
COMMENT ON COLUMN faxes.picture_id IS 'The pages in the form that goes over the line';
COMMENT ON COLUMN faxes.way IS 'audio, or t38 over the internet';

ALTER TABLE call_charges ADD fax_id bigint REFERENCES faxes(id) ON DELETE SET NULL;
ALTER TABLE numbers DROP CONSTRAINT numbers_dest_type_check, ADD CONSTRAINT numbers_dest_type_check CHECK (dest_type IN ('','flow','queue','extension','group','room','ai','fax')),
  ADD fax_line_id bigint REFERENCES fax_lines(id) ON DELETE SET NULL;
COMMENT ON COLUMN numbers.fax_line_id IS 'Takes the call over when a fax machine is heard on a number for calls';
CREATE FUNCTION number_moved() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.fax_line_id:=NULL; RETURN NEW; END $$;
CREATE TRIGGER a_moved BEFORE UPDATE OF company_id ON numbers FOR EACH ROW WHEN (OLD.company_id IS DISTINCT FROM NEW.company_id) EXECUTE FUNCTION number_moved();
ALTER TABLE trunks ADD t38 boolean NOT NULL DEFAULT false;
ALTER TABLE contacts ADD fax text NOT NULL DEFAULT '';
ALTER TABLE organizations ADD fax text NOT NULL DEFAULT '';

-- A fax machine on a line for calls: Asterisk hears its tone and sends the call here.
INSERT INTO ast_config_static(cat_metric,var_metric,filename,category,var_name,var_val)
  SELECT max(cat_metric),90+n,'extensions.conf','from-trunk','exten',v FROM ast_config_static,(VALUES (0,'fax,1,Stasis(switchyard,fax)'),(1,'fax,n,Hangup()')) x(n,v) WHERE filename='extensions.conf' AND category='from-trunk' GROUP BY n,v;

UPDATE roles SET permissions=permissions||'{fax.view,fax.send}' WHERE 'inbox.reply'=ANY(permissions) AND NOT 'fax.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{fax.view,fax.send,fax.edit}' WHERE 'telephony.edit'=ANY(permissions) AND NOT 'fax.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{fax.edit}' WHERE 'telephony.edit'=ANY(permissions) AND NOT 'fax.edit'=ANY(permissions);

-- Who sees only some customers sees the faxes of those customers, and those of nobody.
CREATE POLICY seen ON faxes AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR contact_id IS NULL OR user_id=(SELECT see_me()) OR EXISTS (SELECT 1 FROM contacts x WHERE x.id=contact_id) OR see_passed('faxes',id));
CREATE TRIGGER a_see_pass BEFORE INSERT OR UPDATE ON faxes FOR EACH ROW EXECUTE FUNCTION see_pass();
