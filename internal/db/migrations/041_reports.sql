-- Reports that people build by themselves, dashboards made of them, and reports that arrive by email.
CREATE TABLE own_reports (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', def jsonb NOT NULL,
  owner_id bigint REFERENCES users(id) ON DELETE SET NULL, shared text NOT NULL DEFAULT 'me' CHECK (shared IN ('me','everyone','roles')), roles bigint[] NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON own_reports(company_id);
CREATE TABLE report_boards (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', items jsonb NOT NULL DEFAULT '[]',
  owner_id bigint REFERENCES users(id) ON DELETE SET NULL, shared text NOT NULL DEFAULT 'me' CHECK (shared IN ('me','everyone','roles')), roles bigint[] NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON report_boards(company_id);
CREATE TABLE report_mails (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL,
  what text NOT NULL CHECK (what IN ('module','own','board')), kind text NOT NULL DEFAULT '', report_id bigint REFERENCES own_reports(id) ON DELETE CASCADE, board_id bigint REFERENCES report_boards(id) ON DELETE CASCADE,
  period text NOT NULL DEFAULT '', every text NOT NULL DEFAULT 'day' CHECK (every IN ('day','week','month')), days int[] NOT NULL DEFAULT '{}', month_day int NOT NULL DEFAULT 1 CHECK (month_day BETWEEN 1 AND 31), at time NOT NULL DEFAULT '08:00',
  people bigint[] NOT NULL DEFAULT '{}', emails text[] NOT NULL DEFAULT '{}', note text NOT NULL DEFAULT '', file text NOT NULL DEFAULT 'none' CHECK (file IN ('none','csv','xlsx')), skip_empty boolean NOT NULL DEFAULT false, active boolean NOT NULL DEFAULT true,
  owner_id bigint REFERENCES users(id) ON DELETE SET NULL, next_at timestamptz, last_at timestamptz, state text NOT NULL DEFAULT '', error text NOT NULL DEFAULT '', fails int NOT NULL DEFAULT 0, sent int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON report_mails(company_id);
CREATE INDEX ON report_mails(next_at) WHERE active;
-- A ready email with tables, and files that belong to it alone. Both are read by the server only.
ALTER TABLE emails ADD COLUMN html text NOT NULL DEFAULT '', ADD COLUMN attached jsonb NOT NULL DEFAULT '[]';
-- Who changes the company or runs the floor builds reports.
UPDATE roles SET permissions=permissions||'{reports.build,reports.mail}'::text[] WHERE 'reports.view'=ANY(permissions) AND permissions && '{settings.edit,floor.control,plan.edit}'::text[] AND NOT 'reports.build'=ANY(permissions);
