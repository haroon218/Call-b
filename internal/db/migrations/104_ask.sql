-- Ask your data: questions in plain words, answered with reports that are counted live.
CREATE TABLE data_asks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
  title text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON data_asks(company_id,user_id,updated_at DESC);

CREATE TABLE data_answers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  ask_id bigint NOT NULL REFERENCES data_asks ON DELETE CASCADE,
  question text NOT NULL, answer text NOT NULL DEFAULT '', reports jsonb NOT NULL DEFAULT '[]',
  state text NOT NULL DEFAULT 'busy' CHECK (state IN ('busy','done','failed')), error text NOT NULL DEFAULT '',
  good boolean, remark text NOT NULL DEFAULT '', ms int, created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON data_answers(ask_id,id);
CREATE INDEX ON data_answers(created_at);

-- What words mean in this company, so that the AI counts the right thing.
CREATE TABLE data_words (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  word text NOT NULL, means text NOT NULL, active boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE UNIQUE INDEX ON data_words(company_id,lower(word));

ALTER TABLE report_mails ADD COLUMN ai_words boolean NOT NULL DEFAULT false;

UPDATE roles SET permissions=permissions||'{reports.ask}'::text[] WHERE 'reports.build'=ANY(permissions) AND NOT 'reports.ask'=ANY(permissions);
