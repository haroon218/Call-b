-- Opening the data to other systems: live data addresses, subscriptions made through the API, and requests that may be repeated safely.
CREATE TABLE data_feeds (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, data text NOT NULL, days int NOT NULL DEFAULT 90 CHECK (days BETWEEN 1 AND 730), personal boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true,
  token_hash bytea UNIQUE, token_enc text NOT NULL DEFAULT '', reads bigint NOT NULL DEFAULT 0, read_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON data_feeds(company_id);
CREATE TABLE api_replies (
  key_id bigint NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE, idem text NOT NULL, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, sum bytea NOT NULL, reply jsonb, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (key_id, idem)
);
CREATE INDEX ON api_replies(created_at); CREATE INDEX ON api_replies(company_id);
ALTER TABLE webhooks ADD COLUMN api_key_id bigint REFERENCES api_keys(id) ON DELETE CASCADE, ADD COLUMN format text NOT NULL DEFAULT 'json' CHECK (format IN ('json','slack','discord','teams'));
ALTER TABLE kb_sources ADD COLUMN ref text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX ON kb_sources(company_id, ref) WHERE ref<>'';
