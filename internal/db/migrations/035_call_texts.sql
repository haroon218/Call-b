-- What is said in calls: written down, summed up, searched and scored.
ALTER TABLE recordings ADD COLUMN started_at timestamptz, ADD COLUMN sides boolean NOT NULL DEFAULT false, ADD COLUMN skew int[] NOT NULL DEFAULT '{0,0}', ADD COLUMN user_id bigint REFERENCES users(id) ON DELETE SET NULL;
COMMENT ON COLUMN recordings.sides IS 'Next to the file there is one with what the customer says (-in) and one with what they hear (-out), until the call is written down.';
CREATE TABLE call_text_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, enabled boolean NOT NULL DEFAULT false,
  directions text[] NOT NULL DEFAULT '{inbound,outbound}', queues bigint[] NOT NULL DEFAULT '{}', share int NOT NULL DEFAULT 100 CHECK (share BETWEEN 1 AND 100), min_seconds int NOT NULL DEFAULT 20 CHECK (min_seconds BETWEEN 0 AND 3600),
  sum_up boolean NOT NULL DEFAULT true, coach boolean NOT NULL DEFAULT true, score boolean NOT NULL DEFAULT true, agents_see boolean NOT NULL DEFAULT true, hide_numbers boolean NOT NULL DEFAULT true, language text NOT NULL DEFAULT '', about text NOT NULL DEFAULT '', keep_days int NOT NULL DEFAULT 0 CHECK (keep_days BETWEEN 0 AND 3650)
);
CREATE TABLE call_texts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL UNIQUE REFERENCES calls(id) ON DELETE CASCADE,
  state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','hearing','reading','done','failed')), tries int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL DEFAULT now(), error text NOT NULL DEFAULT '', code text NOT NULL DEFAULT '',
  heard boolean NOT NULL DEFAULT false, asked_by bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), done_at timestamptz,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, queue_id bigint REFERENCES queues(id) ON DELETE SET NULL,
  seconds int NOT NULL DEFAULT 0, customer_ms int NOT NULL DEFAULT 0, agent_ms int NOT NULL DEFAULT 0, quiet_ms int NOT NULL DEFAULT 0, longest_ms int NOT NULL DEFAULT 0, cuts int NOT NULL DEFAULT 0, sided boolean NOT NULL DEFAULT true,
  summary text NOT NULL DEFAULT '', topic text NOT NULL DEFAULT '', reason text NOT NULL DEFAULT '', result text NOT NULL DEFAULT '', mood text NOT NULL DEFAULT '', next_steps jsonb NOT NULL DEFAULT '[]', good text NOT NULL DEFAULT '', better text NOT NULL DEFAULT '',
  body text NOT NULL DEFAULT ''
);
CREATE INDEX ON call_texts(company_id,at DESC);
CREATE INDEX ON call_texts(next_at) WHERE state IN ('waiting','hearing','reading');
CREATE INDEX ON call_texts USING gin (to_tsvector('simple',body||' '||summary||' '||topic));
CREATE TABLE call_lines (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE, recording_id bigint REFERENCES recordings(id) ON DELETE SET NULL,
  who text NOT NULL CHECK (who IN ('customer','agent','ai','unknown')), user_id bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL, at_ms int NOT NULL DEFAULT 0, ms int NOT NULL DEFAULT 0, body text NOT NULL
);
CREATE INDEX ON call_lines(call_id,at,id);
CREATE TABLE call_words (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, words text[] NOT NULL DEFAULT '{}', side text NOT NULL DEFAULT 'any' CHECK (side IN ('any','customer','agent')),
  mode text NOT NULL DEFAULT 'said' CHECK (mode IN ('said','missing')), queues bigint[] NOT NULL DEFAULT '{}', directions text[] NOT NULL DEFAULT '{}', tag text NOT NULL DEFAULT '', people bigint[] NOT NULL DEFAULT '{}', active boolean NOT NULL DEFAULT true, UNIQUE(company_id,name)
);
CREATE TABLE call_hits (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE, word_id bigint NOT NULL REFERENCES call_words(id) ON DELETE CASCADE,
  n int NOT NULL DEFAULT 0, line_id bigint REFERENCES call_lines(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(call_id,word_id)
);
CREATE INDEX ON call_hits(company_id,word_id,at DESC);
ALTER TABLE qa_forms ADD COLUMN auto boolean NOT NULL DEFAULT false, ADD COLUMN share int NOT NULL DEFAULT 100 CHECK (share BETWEEN 1 AND 100), ADD COLUMN queues bigint[] NOT NULL DEFAULT '{}', ADD COLUMN directions text[] NOT NULL DEFAULT '{}', ADD COLUMN min_seconds int NOT NULL DEFAULT 30, ADD COLUMN target int NOT NULL DEFAULT 80 CHECK (target BETWEEN 0 AND 100), ADD COLUMN people bigint[] NOT NULL DEFAULT '{}';
ALTER TABLE qa_reviews ADD COLUMN criteria jsonb, ADD COLUMN by_ai boolean NOT NULL DEFAULT false, ADD COLUMN state text NOT NULL DEFAULT 'done' CHECK (state IN ('open','done','disputed')), ADD COLUMN evidence jsonb NOT NULL DEFAULT '{}', ADD COLUMN ai_scores jsonb, ADD COLUMN ai_score numeric(5,2),
  ADD COLUMN fatal boolean NOT NULL DEFAULT false, ADD COLUMN dispute text NOT NULL DEFAULT '', ADD COLUMN disputed_at timestamptz, ADD COLUMN answer text NOT NULL DEFAULT '', ADD COLUMN target int NOT NULL DEFAULT 80;
UPDATE qa_reviews r SET criteria=f.criteria FROM qa_forms f WHERE f.id=r.form_id;
CREATE INDEX ON qa_reviews(company_id,agent_id,created_at DESC);
