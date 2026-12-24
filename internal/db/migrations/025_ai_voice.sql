-- Voice for the AI: models that listen and speak, voice messages as text, and answers by voice.
ALTER TABLE ai_models ADD COLUMN job text NOT NULL DEFAULT 'chat' CHECK (job IN ('chat','hear','speak')), ADD COLUMN unit numeric(12,6) NOT NULL DEFAULT 0 CHECK (unit>=0), ADD COLUMN voice text NOT NULL DEFAULT '';
COMMENT ON COLUMN ai_models.unit IS 'What the service charges: for a minute of listening, or for a million characters of speech';
ALTER TABLE ai_platform ADD COLUMN hear_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN speak_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN voice_price numeric(12,4) NOT NULL DEFAULT 0 CHECK (voice_price>=0);
ALTER TABLE companies ADD COLUMN ai_hear_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN ai_speak_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN ai_languages text[] NOT NULL DEFAULT '{}', ADD COLUMN ai_words text[] NOT NULL DEFAULT '{}';
ALTER TABLE ai_agents ADD COLUMN speak text NOT NULL DEFAULT 'never' CHECK (speak IN ('never','voice','always')), ADD COLUMN voice text NOT NULL DEFAULT '';
ALTER TABLE ai_runs ADD COLUMN seconds numeric(10,1) NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN heard text NOT NULL DEFAULT '', ADD COLUMN heard_error text NOT NULL DEFAULT '';
ALTER TABLE meta_accounts ADD COLUMN hear_all boolean NOT NULL DEFAULT false;
