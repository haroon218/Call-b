-- Points for who people are and what they do, that fade with time, and the value of each customer: how recently, how often and for how much they buy.
CREATE TABLE point_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, warm int NOT NULL DEFAULT 30, hot int NOT NULL DEFAULT 60, half_days int NOT NULL DEFAULT 30,
  new_days int NOT NULL DEFAULT 30, late_days int NOT NULL DEFAULT 0, lost_days int NOT NULL DEFAULT 0, run_at timestamptz, value_at timestamptz, day date
);
COMMENT ON COLUMN point_setup.half_days IS 'Points for what people do are worth half after so many days. 0: they never fade';
COMMENT ON COLUMN point_setup.late_days IS '0: by the usual time between two orders';
COMMENT ON COLUMN point_setup.run_at IS 'Empty: work everything out again, without events';
CREATE TABLE point_rules (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL DEFAULT 'does', act text NOT NULL DEFAULT '', detail text NOT NULL DEFAULT '', match text NOT NULL DEFAULT 'all', rules jsonb NOT NULL DEFAULT '[]',
  points int NOT NULL DEFAULT 5, at_most int NOT NULL DEFAULT 5, days int NOT NULL DEFAULT 90, enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON point_rules(company_id);
CREATE TABLE contact_scores (
  contact_id bigint PRIMARY KEY REFERENCES contacts(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, hand int NOT NULL DEFAULT 0, who int NOT NULL DEFAULT 0, does int NOT NULL DEFAULT 0, total int NOT NULL DEFAULT 0,
  level text NOT NULL DEFAULT 'cold', level_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN contact_scores.hand IS 'Points given by hand or by an automation';
CREATE INDEX ON contact_scores(company_id,level,total DESC);
CREATE TABLE contact_points (
  contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, rule_id bigint NOT NULL REFERENCES point_rules(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  points int NOT NULL, times int NOT NULL DEFAULT 1, last_at timestamptz, PRIMARY KEY (contact_id,rule_id)
);
CREATE INDEX ON contact_points(rule_id);
CREATE INDEX ON contact_points(company_id);
CREATE TABLE contact_value (
  id bigserial PRIMARY KEY, contact_id bigint NOT NULL UNIQUE REFERENCES contacts(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, orders int NOT NULL, spent numeric(16,2) NOT NULL, first_at timestamptz NOT NULL, last_at timestamptz NOT NULL,
  pace int NOT NULL, next_at timestamptz, year numeric(16,2), r smallint NOT NULL, f smallint NOT NULL, m smallint NOT NULL, stage text NOT NULL, stage_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN contact_value.pace IS 'Usual days between two orders';
COMMENT ON COLUMN contact_value.year IS 'Sales of the next twelve months at the pace so far';
CREATE INDEX ON contact_value(company_id,stage,spent DESC);
CREATE TABLE customer_days (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, day date NOT NULL, kind text NOT NULL, name text NOT NULL, n int NOT NULL, PRIMARY KEY (company_id,day,kind,name));
CREATE TABLE form_fills (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, form_id bigint REFERENCES web_forms(id) ON DELETE SET NULL,
  name text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON form_fills(contact_id);
CREATE INDEX ON form_fills(company_id,at);
CREATE INDEX ON form_fills(form_id);
