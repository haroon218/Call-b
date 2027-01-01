-- Help from the provider: conversations between a company and the platform, and access to a company only with its permission.
CREATE TABLE prov_platform (
  one boolean PRIMARY KEY DEFAULT true CHECK (one),
  help_on boolean NOT NULL DEFAULT true, email text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', topics text[] NOT NULL DEFAULT '{Question,Problem,Phone lines,Invoices,Wish}',
  entry text NOT NULL DEFAULT 'ask' CHECK (entry IN ('ask','free')), emergency boolean NOT NULL DEFAULT true
);
COMMENT ON COLUMN prov_platform.entry IS 'ask: administrators of the platform enter a company only when it allows it. free: at any time, and the company sees it';
INSERT INTO prov_platform DEFAULT VALUES;
REVOKE ALL ON prov_platform FROM sy_app;

CREATE TABLE prov_setup (company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, entry text NOT NULL DEFAULT 'ask' CHECK (entry IN ('ask','always')));
CREATE TABLE prov_requests (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE SET NULL, name text NOT NULL, topic text NOT NULL DEFAULT '', subject text NOT NULL,
  urgent boolean NOT NULL DEFAULT false, page text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','answered','solved')), assigned_to bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(), changed_at timestamptz NOT NULL DEFAULT now(), answered_at timestamptz, solved_at timestamptz, seen_at timestamptz, happy boolean
);
COMMENT ON COLUMN prov_requests.status IS 'open: the provider has to answer. answered: the company has to. solved: done';
COMMENT ON COLUMN prov_requests.seen_at IS 'When somebody of the company last looked at it';
CREATE INDEX ON prov_requests(company_id, changed_at DESC); CREATE INDEX ON prov_requests(status, changed_at DESC);
CREATE TABLE prov_messages (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, request_id bigint NOT NULL REFERENCES prov_requests(id) ON DELETE CASCADE, provider boolean NOT NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, name text NOT NULL, text text NOT NULL, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON prov_messages(request_id, id);
CREATE TABLE prov_notes (id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, request_id bigint NOT NULL REFERENCES prov_requests(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE SET NULL, name text NOT NULL, text text NOT NULL, at timestamptz NOT NULL DEFAULT now());
COMMENT ON TABLE prov_notes IS 'What administrators of the platform write for each other. Never shown to the company';
CREATE INDEX ON prov_notes(request_id, id);
CREATE TABLE prov_files (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, message_id bigint REFERENCES prov_messages(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  name text NOT NULL, mime text NOT NULL DEFAULT 'application/octet-stream', size bigint NOT NULL DEFAULT 0, token text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''), at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON prov_files(message_id);
CREATE TABLE prov_access (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, request_id bigint REFERENCES prov_requests(id) ON DELETE SET NULL,
  state text NOT NULL CHECK (state IN ('asked','live','refused','withdrawn','over')), level text NOT NULL DEFAULT 'look' CHECK (level IN ('look','change')), hours int NOT NULL CHECK (hours BETWEEN 1 AND 720), reason text NOT NULL DEFAULT '', emergency boolean NOT NULL DEFAULT false,
  asked_by bigint REFERENCES users(id) ON DELETE SET NULL, asked_name text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now(), decided_by bigint REFERENCES users(id) ON DELETE SET NULL, decided_name text NOT NULL DEFAULT '', decided_at timestamptz, answer text NOT NULL DEFAULT '',
  until timestamptz, ended_at timestamptz, ended_name text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX prov_access_asked ON prov_access(company_id) WHERE state='asked'; CREATE UNIQUE INDEX prov_access_live ON prov_access(company_id) WHERE state='live'; CREATE INDEX ON prov_access(company_id, id DESC);
CREATE TABLE prov_visits (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, access_id bigint REFERENCES prov_access(id) ON DELETE SET NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, name text NOT NULL,
  why text NOT NULL, level text NOT NULL, at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), over boolean NOT NULL DEFAULT false
);
CREATE INDEX ON prov_visits(company_id, at DESC);
REVOKE ALL ON prov_setup, prov_requests, prov_messages, prov_notes, prov_files, prov_access, prov_visits FROM sy_app; -- only the server itself, never a list or a report

UPDATE roles SET permissions=permissions||ARRAY['provider.help'] WHERE ('settings.edit'=ANY(permissions) OR 'users.edit'=ANY(permissions) OR 'floor.view'=ANY(permissions)) AND NOT 'provider.help'=ANY(permissions);
UPDATE roles SET permissions=permissions||ARRAY['provider.access'] WHERE 'settings.edit'=ANY(permissions) AND 'users.edit'=ANY(permissions) AND NOT 'provider.access'=ANY(permissions);
