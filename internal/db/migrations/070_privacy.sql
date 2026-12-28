-- Data of one person: a copy, a correction or a deletion, the proof of it, and how long things are kept at all.
CREATE TABLE privacy_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE, page_on boolean NOT NULL DEFAULT false,
  title text NOT NULL DEFAULT '', words text NOT NULL DEFAULT '', kinds text[] NOT NULL DEFAULT '{copy,correct,delete}', policy text NOT NULL DEFAULT '',
  days int NOT NULL DEFAULT 30 CHECK (days BETWEEN 1 AND 90), link_days int NOT NULL DEFAULT 14 CHECK (link_days BETWEEN 1 AND 60),
  money_years int NOT NULL DEFAULT 0 CHECK (money_years BETWEEN 0 AND 30), money_why text NOT NULL DEFAULT ''
);
COMMENT ON COLUMN privacy_setup.money_years IS 'Names on orders and payments stay this many years after a deletion, because tax law asks for them. 0: they go at once.';

CREATE TABLE data_requests (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('copy','correct','delete')),
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('confirm','open','done','refused')), source text NOT NULL DEFAULT 'team' CHECK (source IN ('team','page','api')),
  name text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', words text NOT NULL DEFAULT '', contacts bigint[] NOT NULL DEFAULT '{}',
  email_ok boolean NOT NULL DEFAULT false, phone_ok boolean NOT NULL DEFAULT false, confirm_hash bytea, note text NOT NULL DEFAULT '', answer text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(), due_on date NOT NULL, longer text NOT NULL DEFAULT '', told int NOT NULL DEFAULT 0, done_at timestamptz,
  made_by bigint REFERENCES users(id) ON DELETE SET NULL, done_by bigint REFERENCES users(id) ON DELETE SET NULL,
  job text NOT NULL DEFAULT '' CHECK (job IN ('','copy','erase')), job_at timestamptz, job_error text NOT NULL DEFAULT '',
  file text NOT NULL DEFAULT '', file_bytes bigint NOT NULL DEFAULT 0, file_at timestamptz, file_until timestamptz, file_key bytea, file_sent_at timestamptz, file_got_at timestamptz, file_counts jsonb NOT NULL DEFAULT '{}'
);
COMMENT ON COLUMN data_requests.phone_ok IS 'Somebody of the team checked that the phone number belongs to this person. The email address is proved by a link.';
CREATE INDEX ON data_requests(company_id,created_at DESC); CREATE UNIQUE INDEX ON data_requests(confirm_hash) WHERE confirm_hash IS NOT NULL; CREATE UNIQUE INDEX ON data_requests(file_key) WHERE file_key IS NOT NULL;

-- The proof. It says what went and when, and nothing about who it was: only marks that can be compared with a number or an address.
CREATE TABLE erasures (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, request_id bigint, at timestamptz NOT NULL DEFAULT now(), user_name text NOT NULL DEFAULT '',
  asked_on timestamptz, source text NOT NULL DEFAULT '', marks text[] NOT NULL DEFAULT '{}', gone jsonb NOT NULL DEFAULT '{}', blanked jsonb NOT NULL DEFAULT '{}', kept jsonb NOT NULL DEFAULT '{}', kept_why text NOT NULL DEFAULT '',
  files text[] NOT NULL DEFAULT '{}', files_gone int NOT NULL DEFAULT 0, others jsonb NOT NULL DEFAULT '[]', back int NOT NULL DEFAULT 0, back_at timestamptz
);
COMMENT ON COLUMN erasures.files IS 'Files that still have to go from the disk. Empty when all are gone.';
CREATE INDEX ON erasures(company_id,at DESC); CREATE INDEX ON erasures USING gin(marks);
CREATE TABLE erased_later (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, part text NOT NULL, row_id bigint NOT NULL, erasure_id bigint NOT NULL REFERENCES erasures(id) ON DELETE CASCADE, due_on date NOT NULL, PRIMARY KEY (part,row_id)
);
CREATE INDEX ON erased_later(due_on);

CREATE TABLE data_keep (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL, days int NOT NULL CHECK (days BETWEEN 7 AND 7300), PRIMARY KEY (company_id,kind));
CREATE TABLE data_swept (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL, day date NOT NULL, n int NOT NULL, PRIMARY KEY (company_id,kind,day));
ALTER TABLE contacts ADD COLUMN hold text NOT NULL DEFAULT '';
COMMENT ON COLUMN contacts.hold IS 'Why nothing about this person may be deleted for now, for example a claim in court. Empty: no such reason.';

-- Administrators decide about data of people. Who may change roles got their right in the same way before.
UPDATE roles SET permissions=array_append(permissions,'privacy.edit') WHERE 'settings.edit'=ANY(permissions) AND 'security.edit'=ANY(permissions) AND NOT 'privacy.edit'=ANY(permissions);
CREATE INDEX contacts_hold ON contacts(company_id) WHERE hold<>'';
