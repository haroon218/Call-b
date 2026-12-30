-- Customer accounts: one page where a customer signs in and sees everything between them and the company.
CREATE TABLE portal_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,12), enabled boolean NOT NULL DEFAULT false,
  title text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', home_url text NOT NULL DEFAULT '', ways text[] NOT NULL DEFAULT '{email}', parts text[] NOT NULL DEFAULT '{tickets,quotes,invoices,orders,meetings,files,rewards,choices}',
  new_ok boolean NOT NULL DEFAULT false, edit_me boolean NOT NULL DEFAULT true, files_in boolean NOT NULL DEFAULT true, days int NOT NULL DEFAULT 30 CHECK (days BETWEEN 1 AND 365)
);
COMMENT ON COLUMN portal_setup.new_ok IS 'People we do not know yet can open an account; they become contacts';
CREATE TABLE portal_people (
  contact_id bigint PRIMARY KEY REFERENCES contacts(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, first_at timestamptz, last_at timestamptz, visits int NOT NULL DEFAULT 0,
  blocked boolean NOT NULL DEFAULT false, whole boolean NOT NULL DEFAULT false, invited_at timestamptz, invited_by bigint REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX ON portal_people(company_id, last_at DESC NULLS LAST);
COMMENT ON COLUMN portal_people.whole IS 'Sees the requests, quotes, invoices and files of everybody in their company';
CREATE TABLE portal_keys (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, public text NOT NULL UNIQUE, kind text NOT NULL CHECK (kind IN ('code','invite','link','change')), way text NOT NULL CHECK (way IN ('email','sms','contact')),
  address text NOT NULL, contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE, code_hash bytea, link_hash bytea UNIQUE, tries int NOT NULL DEFAULT 0, ip text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), ends_at timestamptz NOT NULL, used_at timestamptz
);
CREATE INDEX ON portal_keys(company_id, address, created_at);
CREATE INDEX ON portal_keys(ends_at);
COMMENT ON TABLE portal_keys IS 'Codes and links that open an account once. Only their hashes are kept';
CREATE TABLE portal_sessions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, way text NOT NULL, address text NOT NULL, key_hash bytea NOT NULL UNIQUE, created_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), ends_at timestamptz NOT NULL,
  ip text NOT NULL DEFAULT '', device text NOT NULL DEFAULT ''
);
CREATE INDEX ON portal_sessions(company_id, address);
COMMENT ON COLUMN portal_sessions.address IS 'What the person has proved: their email address or phone number. Whoever has it in the contacts is this person, looked up at every visit';
ALTER TABLE record_files ADD COLUMN shared boolean NOT NULL DEFAULT false, ADD COLUMN got_at timestamptz;
COMMENT ON COLUMN record_files.shared IS 'The customer sees it in their account';
UPDATE roles SET permissions=array_append(permissions,'portal.edit') WHERE 'settings.edit'=ANY(permissions) AND NOT 'portal.edit'=ANY(permissions);
