-- The AI on the phone.
ALTER TABLE ai_agents ADD COLUMN kind text NOT NULL DEFAULT 'chat' CHECK (kind IN ('chat','phone')),
  ADD COLUMN number text, -- colleagues dial it
  ADD COLUMN pace text NOT NULL DEFAULT 'normal' CHECK (pace IN ('quick','normal','patient')), -- how long a pause ends a sentence
  ADD COLUMN interrupt boolean NOT NULL DEFAULT true,
  ADD COLUMN max_minutes int NOT NULL DEFAULT 10 CHECK (max_minutes BETWEEN 1 AND 60),
  ADD COLUMN max_calls int NOT NULL DEFAULT 5 CHECK (max_calls BETWEEN 1 AND 200),
  ADD COLUMN person_type text NOT NULL DEFAULT 'queue' CHECK (person_type IN ('queue','extension','group','flow','number')),
  ADD COLUMN person_id bigint, ADD COLUMN person_number text NOT NULL DEFAULT '',
  ADD COLUMN filler text NOT NULL DEFAULT 'One moment, please.',
  ADD COLUMN quiet_text text NOT NULL DEFAULT 'Are you still there?',
  ADD COLUMN bye_text text NOT NULL DEFAULT 'I cannot hear you, so I will hang up now. Goodbye.',
  ADD COLUMN check_caller text NOT NULL DEFAULT 'number' CHECK (check_caller IN ('number','ask')),
  ADD COLUMN record boolean NOT NULL DEFAULT true,
  ADD COLUMN way text NOT NULL DEFAULT 'auto' CHECK (way IN ('auto','steps','live'));
ALTER TABLE ai_platform ADD COLUMN phone_price numeric(12,4) NOT NULL DEFAULT 0, ADD COLUMN phone_id bigint REFERENCES ai_models(id) ON DELETE SET NULL, ADD COLUMN live_id bigint REFERENCES ai_models(id) ON DELETE SET NULL;
ALTER TABLE companies ADD COLUMN ai_phone_price numeric(12,4), ADD COLUMN ai_live_id bigint REFERENCES ai_models(id) ON DELETE SET NULL;
ALTER TABLE ai_models DROP CONSTRAINT ai_models_job_check, ADD CONSTRAINT ai_models_job_check CHECK (job IN ('chat','hear','speak','live'));
ALTER TABLE ai_runs ADD COLUMN call_id bigint;
CREATE INDEX ON ai_runs(call_id) WHERE call_id IS NOT NULL;

-- Orders and bookings hang on a conversation. A caller gets one too, and it never shows between the chats.
ALTER TABLE meta_accounts DROP CONSTRAINT meta_accounts_channel_check, ADD CONSTRAINT meta_accounts_channel_check CHECK (channel IN ('whatsapp','facebook','instagram','ads','phone'));
ALTER TABLE conversations DROP CONSTRAINT conversations_kind_check, ADD CONSTRAINT conversations_kind_check CHECK (kind IN ('dm','comment','call'));
CREATE POLICY no_phone ON meta_accounts AS RESTRICTIVE FOR ALL TO sy_app USING (channel<>'phone');
CREATE POLICY no_phone ON conversations AS RESTRICTIVE FOR ALL TO sy_app USING (kind<>'call');
CREATE UNIQUE INDEX meta_accounts_phone ON meta_accounts(company_id) WHERE channel='phone';
ALTER TABLE chat_orders ADD COLUMN call_id bigint;

ALTER TABLE numbers DROP CONSTRAINT numbers_dest_type_check, ADD CONSTRAINT numbers_dest_type_check CHECK (dest_type IN ('','flow','queue','extension','group','room','ai'));

CREATE TABLE ai_calls (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE, agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL, agent text NOT NULL DEFAULT '',
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL,
  phone text NOT NULL DEFAULT '', name text NOT NULL DEFAULT '', direction text NOT NULL DEFAULT 'inbound', task text NOT NULL DEFAULT '',
  started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz, seconds int NOT NULL DEFAULT 0,
  outcome text NOT NULL DEFAULT '', reason text NOT NULL DEFAULT '', summary text NOT NULL DEFAULT '', topic text NOT NULL DEFAULT '', mood text NOT NULL DEFAULT '',
  questions int NOT NULL DEFAULT 0, answers int NOT NULL DEFAULT 0, cuts int NOT NULL DEFAULT 0, wait_ms int NOT NULL DEFAULT 0,
  tools text[] NOT NULL DEFAULT '{}', live boolean NOT NULL DEFAULT false,
  price numeric(12,4) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '', cost numeric(12,6) NOT NULL DEFAULT 0
);
CREATE INDEX ON ai_calls(company_id,started_at DESC);
CREATE INDEX ON ai_calls(call_id);
CREATE TABLE ai_call_lines (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, ai_call_id bigint NOT NULL REFERENCES ai_calls(id) ON DELETE CASCADE,
  at timestamptz NOT NULL DEFAULT now(), who text NOT NULL CHECK (who IN ('caller','ai','tool','note')), text text NOT NULL, cut boolean NOT NULL DEFAULT false, ms int NOT NULL DEFAULT 0
);
CREATE INDEX ON ai_call_lines(ai_call_id,id);
ALTER TABLE robocall_templates ADD COLUMN ai_agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL;
ALTER TABLE ring_groups DROP CONSTRAINT ring_groups_else_type_check, ADD CONSTRAINT ring_groups_else_type_check CHECK (else_type IN ('','queue','extension','flow','number','group','ai'));
DO $$ DECLARE n text; BEGIN
  SELECT conname INTO n FROM pg_constraint WHERE conrelid='wa_lines'::regclass AND contype='c' AND pg_get_constraintdef(oid) LIKE '%dest_type%';
  EXECUTE format('ALTER TABLE wa_lines DROP CONSTRAINT %I', n);
END $$;
ALTER TABLE wa_lines ADD CONSTRAINT wa_lines_dest_type_check CHECK (dest_type IN ('','flow','queue','extension','group','ai'));
ALTER TABLE queues ADD COLUMN else_ai_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL; -- answers when nobody is free
CREATE UNIQUE INDEX ON ai_agents(company_id,number) WHERE number IS NOT NULL;
UPDATE roles SET permissions=permissions||'{aicalls.view}'::text[] WHERE permissions && '{ai.edit,floor.view}'::text[];
