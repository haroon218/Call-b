-- Staff planning: kinds of shifts, drafts, open shifts and swaps, leave, what the forecast needs. Points for teams. Alerts.
CREATE TABLE plan_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, goal int NOT NULL DEFAULT 80 CHECK (goal BETWEEN 1 AND 99), busy_max int NOT NULL DEFAULT 85 CHECK (busy_max BETWEEN 30 AND 100),
  shrink int NOT NULL DEFAULT 15 CHECK (shrink BETWEEN 0 AND 70), weeks int NOT NULL DEFAULT 6 CHECK (weeks BETWEEN 1 AND 26), grow int NOT NULL DEFAULT 0 CHECK (grow BETWEEN -90 AND 500),
  work_days int[] NOT NULL DEFAULT '{1,2,3,4,5}', max_away int NOT NULL DEFAULT 0 CHECK (max_away>=0), swap_check boolean NOT NULL DEFAULT true, late_min int NOT NULL DEFAULT 5 CHECK (late_min BETWEEN 0 AND 240),
  week_hours int NOT NULL DEFAULT 45 CHECK (week_hours BETWEEN 1 AND 100), rest_hours int NOT NULL DEFAULT 10 CHECK (rest_hours BETWEEN 0 AND 24), remind_min int NOT NULL DEFAULT 0 CHECK (remind_min BETWEEN 0 AND 1440)
);
CREATE TABLE shift_kinds (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, starts time NOT NULL DEFAULT '09:00', ends time NOT NULL DEFAULT '17:00',
  parts jsonb NOT NULL DEFAULT '[]', days int[] NOT NULL DEFAULT '{}', auto boolean NOT NULL DEFAULT true
);
CREATE INDEX ON shift_kinds(company_id);
ALTER TABLE shifts ALTER COLUMN user_id DROP NOT NULL, ADD COLUMN kind_id bigint REFERENCES shift_kinds(id) ON DELETE SET NULL, ADD COLUMN parts jsonb NOT NULL DEFAULT '[]', ADD COLUMN draft boolean NOT NULL DEFAULT false, ADD COLUMN reminded_at timestamptz;
CREATE INDEX ON shifts(company_id,starts_at);
CREATE TABLE shift_swaps (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, shift_id bigint NOT NULL REFERENCES shifts(id) ON DELETE CASCADE, from_user bigint REFERENCES users(id) ON DELETE CASCADE,
  to_user bigint REFERENCES users(id) ON DELETE CASCADE, back_id bigint REFERENCES shifts(id) ON DELETE CASCADE, taker bigint REFERENCES users(id) ON DELETE CASCADE,
  state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','taken','done','denied','cancelled')), note text NOT NULL DEFAULT '', answer text NOT NULL DEFAULT '', decided_by bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), done_at timestamptz
);
CREATE UNIQUE INDEX ON shift_swaps(shift_id) WHERE state IN ('open','taken');
CREATE INDEX ON shift_swaps(company_id,state);
CREATE TABLE leave_kinds (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, days_year numeric(6,1) NOT NULL DEFAULT 0 CHECK (days_year>=0), ask boolean NOT NULL DEFAULT true,
  notice_days int NOT NULL DEFAULT 0 CHECK (notice_days BETWEEN 0 AND 365), paid boolean NOT NULL DEFAULT true, private boolean NOT NULL DEFAULT false, active boolean NOT NULL DEFAULT true
);
CREATE INDEX ON leave_kinds(company_id);
CREATE TABLE leaves (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, kind_id bigint REFERENCES leave_kinds(id) ON DELETE SET NULL,
  starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL, whole boolean NOT NULL DEFAULT true, days numeric(6,2) NOT NULL DEFAULT 0, state text NOT NULL DEFAULT 'asked' CHECK (state IN ('asked','approved','denied','cancelled')),
  note text NOT NULL DEFAULT '', answer text NOT NULL DEFAULT '', decided_by bigint REFERENCES users(id) ON DELETE SET NULL, decided_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), CHECK (ends_at>starts_at)
);
CREATE INDEX ON leaves(company_id,starts_at);
CREATE INDEX ON leaves(user_id,ends_at) WHERE state='approved';
CREATE TABLE plan_days (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, day date NOT NULL, name text NOT NULL, factor int NOT NULL DEFAULT 100 CHECK (factor BETWEEN 0 AND 1000), queues bigint[] NOT NULL DEFAULT '{}'
);
CREATE INDEX ON plan_days(company_id,day);

CREATE TABLE boards (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, period text NOT NULL DEFAULT 'week' CHECK (period IN ('day','week','month','dates')), starts_on date, ends_on date,
  points jsonb NOT NULL DEFAULT '[]', people bigint[] NOT NULL DEFAULT '{}', goal numeric(14,2) NOT NULL DEFAULT 0 CHECK (goal>=0), show text NOT NULL DEFAULT 'all' CHECK (show IN ('all','top','own')), prize text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true
);
CREATE INDEX ON boards(company_id);

CREATE TABLE alert_rules (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, what text NOT NULL, most numeric(12,2) NOT NULL DEFAULT 0, hold_seconds int NOT NULL DEFAULT 0 CHECK (hold_seconds BETWEEN 0 AND 3600),
  queues bigint[] NOT NULL DEFAULT '{}', tell bigint[] NOT NULL DEFAULT '{}', email boolean NOT NULL DEFAULT false, repeat_min int NOT NULL DEFAULT 0 CHECK (repeat_min BETWEEN 0 AND 1440), schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, active boolean NOT NULL DEFAULT true
);
CREATE INDEX ON alert_rules(company_id);
CREATE TABLE alerts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, rule_id bigint REFERENCES alert_rules(id) ON DELETE CASCADE, subject text NOT NULL, what text NOT NULL, text text NOT NULL, value numeric(12,2) NOT NULL DEFAULT 0,
  queue_id bigint REFERENCES queues(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE CASCADE, started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz, told_at timestamptz NOT NULL DEFAULT now(), seen_by bigint REFERENCES users(id) ON DELETE SET NULL, seen_at timestamptz
);
CREATE UNIQUE INDEX ON alerts(rule_id,subject) WHERE ended_at IS NULL;
CREATE INDEX ON alerts(company_id,started_at DESC);

INSERT INTO leave_kinds(company_id,name,days_year,ask,notice_days,paid,private) SELECT c.id,x.* FROM companies c CROSS JOIN (VALUES ('Holiday',20,true,7,true,false),('Sick',0,false,0,true,true),('Unpaid leave',0,true,7,false,false)) x(a,b,c,d,e,f);
INSERT INTO shift_kinds(company_id,name,starts,ends,parts) SELECT c.id,x.a,x.b::time,x.c::time,'[{"name":"Break","after":120,"minutes":15},{"name":"Lunch","after":240,"minutes":30}]' FROM companies c CROSS JOIN (VALUES ('Morning','08:00','16:00'),('Day','10:00','18:00'),('Evening','14:00','22:00')) x(a,b,c);
UPDATE roles SET permissions=array_append(permissions,'plan.edit') WHERE permissions && '{settings.edit,floor.control}'::text[] AND NOT 'plan.edit'=ANY(permissions);
