-- How people sign in: a second step for everybody, sign-in with Google, Microsoft or an own service, the networks of the office, the devices.
CREATE TABLE signin_rules (
  company_id bigint REFERENCES companies(id) ON DELETE CASCADE, two_step boolean NOT NULL DEFAULT false, two_step_days int NOT NULL DEFAULT 7 CHECK (two_step_days BETWEEN 0 AND 60), two_step_from timestamptz,
  password_for text NOT NULL DEFAULT 'all' CHECK (password_for IN ('all','roles')), password_roles bigint[] NOT NULL DEFAULT '{}', shared_ways boolean NOT NULL DEFAULT true,
  nets_on boolean NOT NULL DEFAULT false, nets jsonb NOT NULL DEFAULT '[]', nets_free bigint[] NOT NULL DEFAULT '{}',
  idle_minutes int NOT NULL DEFAULT 0 CHECK (idle_minutes BETWEEN 0 AND 1440), max_days int NOT NULL DEFAULT 0 CHECK (max_days BETWEEN 0 AND 365), tell_new_device boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX signin_rules_one ON signin_rules((coalesce(company_id,0)));
COMMENT ON TABLE signin_rules IS 'One line for a company; the line without a company is for the people of the platform';
COMMENT ON COLUMN signin_rules.two_step_from IS 'Since when everybody needs the second step; people have two_step_days from then on or from their first day';
COMMENT ON COLUMN signin_rules.nets_free IS 'Roles that may sign in from anywhere';
CREATE TABLE signin_ways (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('google','microsoft','oidc')), name text NOT NULL, issuer text NOT NULL DEFAULT '',
  client_id text NOT NULL, secret_enc text NOT NULL, domains text[] NOT NULL DEFAULT '{}', make_people boolean NOT NULL DEFAULT false, role_id bigint REFERENCES roles(id) ON DELETE SET NULL,
  trust_second boolean NOT NULL DEFAULT false, trust_email boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true, last_used_at timestamptz, last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON signin_ways(company_id);
COMMENT ON COLUMN signin_ways.issuer IS 'Microsoft: the directory. Own service: its address. Google: empty';
CREATE TABLE signin_links (
  id bigserial PRIMARY KEY, way_id bigint NOT NULL REFERENCES signin_ways(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, subject text NOT NULL, email text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz, UNIQUE (way_id, subject), UNIQUE (way_id, user_id)
);
CREATE INDEX ON signin_links(user_id);
CREATE TABLE signin_states (
  state text PRIMARY KEY, way_id bigint NOT NULL REFERENCES signin_ways(id) ON DELETE CASCADE, nonce text NOT NULL, verifier text NOT NULL, browser bytea NOT NULL, site text NOT NULL,
  link_user bigint REFERENCES users(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE CASCADE, tries int NOT NULL DEFAULT 0, at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN signin_states.link_user IS 'Somebody who is signed in and connects this account';
COMMENT ON COLUMN signin_states.user_id IS 'Who came back from the service and still has to enter the second step';
CREATE TABLE signin_domains (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, domain text NOT NULL, code text NOT NULL, ok_at timestamptz, checked_at timestamptz, UNIQUE (company_id, domain)
);
CREATE UNIQUE INDEX signin_domains_owner ON signin_domains(domain) WHERE ok_at IS NOT NULL;
CREATE TABLE user_codes (user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, code_hash bytea NOT NULL, used_at timestamptz, PRIMARY KEY (user_id, code_hash));
COMMENT ON TABLE user_codes IS 'Codes for the day somebody loses the phone; each works once';
CREATE TABLE user_devices (user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, device_hash bytea NOT NULL, first_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (user_id, device_hash));
ALTER TABLE sessions ADD COLUMN way_id bigint REFERENCES signin_ways(id) ON DELETE CASCADE, ADD COLUMN started_at timestamptz NOT NULL DEFAULT now();
CREATE INDEX ON sessions(user_id);
-- Who decides about people, roles and settings also decides how they sign in.
UPDATE roles SET permissions=array_append(permissions,'security.edit') WHERE permissions @> '{settings.edit,roles.edit,users.edit}'::text[] AND NOT 'security.edit'=ANY(permissions);
