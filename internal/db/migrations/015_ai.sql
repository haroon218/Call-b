-- The AI assistant: one set-up for the platform, knowledge and agents for each company.
CREATE TABLE ai_platform (
  id int PRIMARY KEY DEFAULT 1 CHECK (id=1), enabled boolean NOT NULL DEFAULT false, key_enc text NOT NULL DEFAULT '', model text NOT NULL DEFAULT 'claude-opus-5-6',
  effort text NOT NULL DEFAULT 'low' CHECK (effort IN ('low','medium','high')), price numeric(12,4) NOT NULL DEFAULT 0 CHECK (price>=0), month_limit int CHECK (month_limit>=0), checked_at timestamptz, last_error text NOT NULL DEFAULT ''
);
INSERT INTO ai_platform DEFAULT VALUES;
-- What the provider charges, in US dollars for a million tokens.
CREATE TABLE ai_models ( model text PRIMARY KEY, name text NOT NULL, input numeric(10,4) NOT NULL, output numeric(10,4) NOT NULL, cache_read numeric(10,4) NOT NULL, cache_write numeric(10,4) NOT NULL, position int NOT NULL DEFAULT 0 );
INSERT INTO ai_models VALUES ('claude-opus-5-6','Claude Opus 5.6',4,20,0.2,5,1),('claude-sonnet-5-6','Claude Sonnet 5.6',2,10,0.1,2.5,2),('claude-haiku-5-5','Claude Haiku 5.5',0.1,0.5,0.01,0.125,3);
ALTER TABLE companies ADD COLUMN ai_price numeric(12,4) CHECK (ai_price>=0), ADD COLUMN ai_month_limit int CHECK (ai_month_limit>=0); -- empty: as the platform says

CREATE TABLE kb_sources (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('article','qa','website','file')), title text NOT NULL, content text NOT NULL DEFAULT '',
  url text NOT NULL DEFAULT '', max_pages int NOT NULL DEFAULT 20 CHECK (max_pages BETWEEN 1 AND 200), refresh_days int NOT NULL DEFAULT 7 CHECK (refresh_days BETWEEN 0 AND 365), folder text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true,
  status text NOT NULL DEFAULT 'ready' CHECK (status IN ('ready','waiting','reading','failed')), error text NOT NULL DEFAULT '', pages int NOT NULL DEFAULT 0, chars int NOT NULL DEFAULT 0, synced_at timestamptz, next_sync_at timestamptz,
  review_at date, checked_at timestamptz NOT NULL DEFAULT now(), updated_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON kb_sources(company_id, kind); CREATE INDEX ON kb_sources(next_sync_at) WHERE next_sync_at IS NOT NULL;
CREATE TABLE kb_chunks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, source_id bigint NOT NULL REFERENCES kb_sources(id) ON DELETE CASCADE, n int NOT NULL, title text NOT NULL, url text NOT NULL DEFAULT '', body text NOT NULL,
  -- "english" finds other forms of a word, "simple" keeps every other language usable
  words tsvector GENERATED ALWAYS AS (setweight(to_tsvector('english',title),'A')||setweight(to_tsvector('simple',title),'A')||to_tsvector('english',body)||to_tsvector('simple',body)) STORED
);
CREATE INDEX ON kb_chunks USING gin(words); CREATE INDEX ON kb_chunks(source_id, n); CREATE INDEX ON kb_chunks(company_id);

CREATE TABLE ai_agents (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT false,
  mode text NOT NULL DEFAULT 'answer' CHECK (mode IN ('answer','draft')), about text NOT NULL DEFAULT '', instructions text NOT NULL DEFAULT '', never text NOT NULL DEFAULT '', tone text NOT NULL DEFAULT 'friendly' CHECK (tone IN ('friendly','formal','short','warm')),
  language text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', account_ids int[] NOT NULL DEFAULT '{}', folders text[] NOT NULL DEFAULT '{}',
  works text NOT NULL DEFAULT 'always' CHECK (works IN ('always','open','closed')), schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, wait_seconds int NOT NULL DEFAULT 5 CHECK (wait_seconds BETWEEN 0 AND 120), max_answers int NOT NULL DEFAULT 25 CHECK (max_answers BETWEEN 1 AND 200),
  can_orders boolean NOT NULL DEFAULT true, can_details boolean NOT NULL DEFAULT true, can_tags boolean NOT NULL DEFAULT false, can_ticket boolean NOT NULL DEFAULT false, can_deal boolean NOT NULL DEFAULT false, tags text[] NOT NULL DEFAULT '{}',
  handover_text text NOT NULL DEFAULT 'I am passing you to a colleague. They will answer here.', handover_user_id bigint REFERENCES users(id) ON DELETE SET NULL, handover_when text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
-- Requests to the company's own systems that an agent may make.
CREATE TABLE ai_actions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_]{1,50}$'), description text NOT NULL, method text NOT NULL DEFAULT 'GET' CHECK (method IN ('GET','POST','PUT','PATCH')), url text NOT NULL,
  headers_enc text NOT NULL DEFAULT '', body text NOT NULL DEFAULT '', inputs jsonb NOT NULL DEFAULT '[]', enabled boolean NOT NULL DEFAULT true, last_error text NOT NULL DEFAULT '', last_at timestamptz, runs int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
ALTER TABLE conversations
  ADD COLUMN ai_state text NOT NULL DEFAULT '' CHECK (ai_state IN ('','on','off','handed')), ADD COLUMN ai_agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL, ADD COLUMN ai_due_at timestamptz, ADD COLUMN ai_answers int NOT NULL DEFAULT 0,
  ADD COLUMN ai_reason text NOT NULL DEFAULT '', ADD COLUMN ai_summary text NOT NULL DEFAULT '', ADD COLUMN ai_draft text NOT NULL DEFAULT '', ADD COLUMN ai_handed_at timestamptz, ADD COLUMN ai_tries int NOT NULL DEFAULT 0;
CREATE INDEX ON conversations(ai_due_at) WHERE ai_due_at IS NOT NULL;
ALTER TABLE messages ADD COLUMN ai boolean NOT NULL DEFAULT false, ADD COLUMN sources jsonb NOT NULL DEFAULT '[]';
CREATE TABLE ai_runs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, purpose text NOT NULL, agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  outcome text NOT NULL DEFAULT 'answered', tools text[] NOT NULL DEFAULT '{}', ms int NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '', price numeric(12,4) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT 'USD', at timestamptz NOT NULL DEFAULT now(),
  model text NOT NULL DEFAULT '', input int NOT NULL DEFAULT 0, output int NOT NULL DEFAULT 0, cache_read int NOT NULL DEFAULT 0, cache_write int NOT NULL DEFAULT 0, cost numeric(12,6) NOT NULL DEFAULT 0
);
CREATE INDEX ON ai_runs(company_id, at DESC); CREATE INDEX ON ai_runs(at);
CREATE TABLE ai_questions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, question text NOT NULL, times int NOT NULL DEFAULT 1, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','answered','ignored')), source_id bigint REFERENCES kb_sources(id) ON DELETE SET NULL, first_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON ai_questions(company_id, lower(question));
ALTER TABLE ledger DROP CONSTRAINT ledger_kind_check;
ALTER TABLE ledger ADD CONSTRAINT ledger_kind_check CHECK (kind IN ('topup','call','refund','correction','ai'));
UPDATE roles SET permissions=permissions||'{ai.edit,ai.use}'::text[] WHERE 'settings.edit'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{ai.use}'::text[] WHERE 'inbox.reply'=ANY(permissions) AND NOT 'ai.use'=ANY(permissions);
