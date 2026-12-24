-- Any AI service: accounts of the platform, and of companies that may bring their own.
CREATE TABLE ai_providers (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL, base_url text NOT NULL DEFAULT '', key_enc text NOT NULL DEFAULT '', key_header text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true,
  checked_at timestamptz, last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE NULLS NOT DISTINCT (company_id, name)
);
INSERT INTO ai_providers(name,kind,key_enc,checked_at,last_error) SELECT 'Claude','claude',key_enc,checked_at,last_error FROM ai_platform;
ALTER TABLE ai_models DROP CONSTRAINT ai_models_pkey;
ALTER TABLE ai_models ADD COLUMN id bigserial PRIMARY KEY, ADD COLUMN provider_id bigint REFERENCES ai_providers(id) ON DELETE CASCADE, ADD COLUMN company_id bigint REFERENCES companies(id) ON DELETE CASCADE, -- the same as at the provider
  ADD COLUMN thinks boolean NOT NULL DEFAULT true, ADD COLUMN offered boolean NOT NULL DEFAULT false, ADD COLUMN extra numeric(12,4) NOT NULL DEFAULT 0 CHECK (extra>=0), ADD COLUMN enabled boolean NOT NULL DEFAULT true;
UPDATE ai_models SET provider_id=(SELECT id FROM ai_providers LIMIT 1);
ALTER TABLE ai_models ALTER COLUMN provider_id SET NOT NULL, ADD UNIQUE (provider_id, model);
CREATE INDEX ON ai_models(company_id);
ALTER TABLE ai_platform ADD COLUMN model_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN backup_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN own_price numeric(12,4) NOT NULL DEFAULT 0 CHECK (own_price>=0);
UPDATE ai_platform p SET model_id=(SELECT id FROM ai_models m WHERE m.model=p.model);
ALTER TABLE ai_platform DROP COLUMN key_enc, DROP COLUMN model, DROP COLUMN checked_at, DROP COLUMN last_error;
ALTER TABLE companies ADD COLUMN ai_own boolean NOT NULL DEFAULT false, ADD COLUMN ai_model_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN ai_backup_id bigint REFERENCES ai_models(id) ON DELETE SET NULL;
ALTER TABLE ai_agents ADD COLUMN model_id bigint REFERENCES ai_models(id) ON DELETE SET NULL;
ALTER TABLE ai_runs ADD COLUMN provider text NOT NULL DEFAULT '', ADD COLUMN model_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN own boolean NOT NULL DEFAULT false, ADD COLUMN backup boolean NOT NULL DEFAULT false;
UPDATE ai_runs r SET provider='Claude',model_id=(SELECT id FROM ai_models m WHERE m.model=r.model) WHERE model<>'';
CREATE INDEX ON ai_runs(model_id, at);
