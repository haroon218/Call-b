-- Documents that people sign, approve or only read. A text that is written in the panel becomes a PDF when it is sent, an uploaded PDF stays as it is.
CREATE TABLE papers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, template boolean NOT NULL DEFAULT false, title text NOT NULL, about text NOT NULL DEFAULT '',
  does text NOT NULL DEFAULT 'sign' CHECK (does IN ('sign','read')), made text NOT NULL DEFAULT 'text' CHECK (made IN ('text','file')), lang text NOT NULL DEFAULT 'en' CHECK (lang IN ('en','es','fr')),
  body text NOT NULL DEFAULT '', fills jsonb NOT NULL DEFAULT '{}', token text NOT NULL DEFAULT '', file_name text NOT NULL DEFAULT '', size bigint NOT NULL DEFAULT 0, pages int NOT NULL DEFAULT 0, marks jsonb NOT NULL DEFAULT '[]',
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, deal_id bigint REFERENCES deals(id) ON DELETE SET NULL, owner_id bigint REFERENCES users(id) ON DELETE SET NULL, from_id bigint REFERENCES papers(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','sent','done','declined','expired','cancelled')), in_order boolean NOT NULL DEFAULT false, message text NOT NULL DEFAULT '', ends_on date,
  valid_days int NOT NULL DEFAULT 14 CHECK (valid_days BETWEEN 0 AND 365), remind int NOT NULL DEFAULT 3 CHECK (remind BETWEEN 0 AND 30), proof boolean NOT NULL DEFAULT false, take boolean NOT NULL DEFAULT true,
  open_code text NOT NULL DEFAULT '', open_ask boolean NOT NULL DEFAULT true, hash text NOT NULL DEFAULT '', final_token text NOT NULL DEFAULT '', final_hash text NOT NULL DEFAULT '', final_tries int NOT NULL DEFAULT 0,
  sent_at timestamptz, sent_by bigint REFERENCES users(id) ON DELETE SET NULL, done_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN papers.marks IS 'Where somebody signs or writes: id, page, x, y, w, h as parts of the page, kind, who (number of the person), label, need, options';
COMMENT ON COLUMN papers.fills IS 'What the sender wrote into the blanks of the text';
COMMENT ON COLUMN papers.hash IS 'SHA-256 of the file that people saw. final_hash belongs to the signed file';
COMMENT ON COLUMN papers.open_code IS 'A link for everybody. Only for documents that are read';
CREATE INDEX ON papers(company_id,template,status); CREATE INDEX ON papers(contact_id); CREATE INDEX ON papers(deal_id); CREATE INDEX ON papers(final_hash) WHERE final_hash<>''; CREATE UNIQUE INDEX ON papers(open_code) WHERE open_code<>'';

CREATE TABLE paper_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, paper_id bigint NOT NULL REFERENCES papers(id) ON DELETE CASCADE, n int NOT NULL, part text NOT NULL DEFAULT '',
  does text NOT NULL DEFAULT 'sign' CHECK (does IN ('sign','approve','copy','read')), auto text NOT NULL DEFAULT '' CHECK (auto IN ('','contact','owner')), name text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '',
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''), way text NOT NULL DEFAULT 'email' CHECK (way IN ('email','sms','chat','link')),
  status text NOT NULL DEFAULT 'wait' CHECK (status IN ('wait','sent','seen','done','declined')), sent_at timestamptz, first_at timestamptz, last_at timestamptz, opens int NOT NULL DEFAULT 0, seconds int NOT NULL DEFAULT 0,
  answers jsonb NOT NULL DEFAULT '{}', signature bytea, initials bytea, done_at timestamptz, ip text NOT NULL DEFAULT '', device text NOT NULL DEFAULT '', reason text NOT NULL DEFAULT '', reminded int NOT NULL DEFAULT 0, reminded_at timestamptz,
  pin bytea, pin_at timestamptz, pin_tries int NOT NULL DEFAULT 0, pin_ok_at timestamptz, UNIQUE (paper_id,n)
);
CREATE INDEX ON paper_people(contact_id); CREATE INDEX ON paper_people(company_id);
CREATE TABLE paper_log (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, paper_id bigint NOT NULL REFERENCES papers(id) ON DELETE CASCADE, person_id bigint REFERENCES paper_people(id) ON DELETE CASCADE,
  at timestamptz NOT NULL DEFAULT now(), kind text NOT NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, who text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '', ip text NOT NULL DEFAULT ''
);
CREATE INDEX ON paper_log(paper_id,id); CREATE INDEX ON paper_log(company_id,at);
CREATE TABLE paper_looks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, paper_id bigint NOT NULL REFERENCES papers(id) ON DELETE CASCADE, person_id bigint REFERENCES paper_people(id) ON DELETE CASCADE,
  key text NOT NULL, at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), seconds int NOT NULL DEFAULT 0, pages jsonb NOT NULL DEFAULT '{}', got boolean NOT NULL DEFAULT false, device text NOT NULL DEFAULT '', UNIQUE (paper_id,key)
);
COMMENT ON TABLE paper_looks IS 'One visit: how long, and how long on each page';
CREATE INDEX ON paper_looks(company_id,at);

-- Who sees only some customers sees the documents of those customers.
CREATE POLICY seen ON papers AS RESTRICTIVE TO sy_app USING (template OR (SELECT see_ids('deals')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('deals'))::bigint[]) OR contact_id IN (SELECT see_own()) OR deal_id IN (SELECT see_shared('deals')) OR see_passed('papers',id));

UPDATE roles SET permissions=permissions||ARRAY['papers.view'] WHERE 'deals.view'=ANY(permissions) AND NOT 'papers.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||ARRAY['papers.edit'] WHERE 'deals.edit'=ANY(permissions) AND NOT 'papers.edit'=ANY(permissions);
ALTER TABLE portal_setup ALTER COLUMN parts SET DEFAULT '{tickets,quotes,papers,invoices,orders,meetings,files,rewards,choices}';
UPDATE portal_setup SET parts=array_append(parts,'papers') WHERE 'quotes'=ANY(parts) AND NOT 'papers'=ANY(parts);
CREATE TRIGGER a_see_pass BEFORE INSERT OR UPDATE ON papers FOR EACH ROW EXECUTE FUNCTION see_pass();
