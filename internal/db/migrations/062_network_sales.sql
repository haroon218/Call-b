-- Signing in at Google, LinkedIn and TikTok, and telling them which clicks became sales.
CREATE TABLE net_apps (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, provider text NOT NULL CHECK (provider IN ('google','linkedin','tiktok')),
  client_id text NOT NULL, secret_enc text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE NULLS NOT DISTINCT (company_id, provider)
);
COMMENT ON COLUMN net_apps.company_id IS 'Empty: the app of the platform, for every company without one of its own';
CREATE TABLE net_logins (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, app_id bigint NOT NULL REFERENCES net_apps(id) ON DELETE CASCADE,
  provider text NOT NULL, goal text NOT NULL, name text NOT NULL DEFAULT '', remote text NOT NULL DEFAULT '', scopes text NOT NULL DEFAULT '',
  token_enc text NOT NULL, token_until timestamptz NOT NULL, refresh_enc text NOT NULL DEFAULT '', refresh_until timestamptz, problem text NOT NULL DEFAULT '', warned_at timestamptz,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON net_logins(company_id, provider);
-- One row for each person on the way to the sign-in page of a network and back.
CREATE TABLE net_states (
  state text PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, app_id bigint NOT NULL REFERENCES net_apps(id) ON DELETE CASCADE,
  provider text NOT NULL, goal text NOT NULL, ref bigint, site text NOT NULL, at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE networks ADD login_id bigint REFERENCES net_logins(id) ON DELETE SET NULL, ADD sales jsonb NOT NULL DEFAULT '{}', ADD sales_key_enc text NOT NULL DEFAULT '', ADD sales_since timestamptz;
ALTER TABLE ad_results ALTER account_id DROP NOT NULL, ADD network_id bigint REFERENCES networks(id) ON DELETE CASCADE, ADD request text NOT NULL DEFAULT '', ADD look_at timestamptz, ADD CHECK (num_nonnulls(account_id,network_id)=1);
CREATE UNIQUE INDEX ON ad_results(network_id, key) WHERE network_id IS NOT NULL;
CREATE INDEX ON ad_results(look_at) WHERE look_at IS NOT NULL;
COMMENT ON COLUMN ad_results.look_at IS 'Google checks a sale later: then we ask what became of it';
