-- The time clock: when people came and went, their breaks, corrections, weeks that somebody approved, and the rules for overtime.
CREATE TABLE clock_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, active boolean NOT NULL DEFAULT false,
  phone_on boolean NOT NULL DEFAULT false, phone_gap int NOT NULL DEFAULT 15 CHECK (phone_gap BETWEEN 1 AND 240), link_phone boolean NOT NULL DEFAULT true, must boolean NOT NULL DEFAULT false,
  office_only boolean NOT NULL DEFAULT false, early_min int NOT NULL DEFAULT 0 CHECK (early_min BETWEEN 0 AND 240), remind_min int NOT NULL DEFAULT 10 CHECK (remind_min BETWEEN 0 AND 240), max_hours int NOT NULL DEFAULT 14 CHECK (max_hours BETWEEN 4 AND 24),
  fix_days int NOT NULL DEFAULT 14 CHECK (fix_days BETWEEN 0 AND 90), first_day int NOT NULL DEFAULT 1 CHECK (first_day BETWEEN 1 AND 7),
  round int NOT NULL DEFAULT 0 CHECK (round IN (0,5,6,10,15,30)), round_how text NOT NULL DEFAULT 'near' CHECK (round_how IN ('near','person','company')),
  rest_after int NOT NULL DEFAULT 0 CHECK (rest_after BETWEEN 0 AND 1440), rest int NOT NULL DEFAULT 0 CHECK (rest BETWEEN 0 AND 240),
  day_min int NOT NULL DEFAULT 480 CHECK (day_min BETWEEN 0 AND 1440), double_min int NOT NULL DEFAULT 0 CHECK (double_min BETWEEN 0 AND 1440), week_min int NOT NULL DEFAULT 2400 CHECK (week_min BETWEEN 0 AND 10080),
  day_rate int NOT NULL DEFAULT 150 CHECK (day_rate BETWEEN 100 AND 500), double_rate int NOT NULL DEFAULT 200 CHECK (double_rate BETWEEN 100 AND 500), week_rate int NOT NULL DEFAULT 150 CHECK (week_rate BETWEEN 100 AND 500),
  night_from int NOT NULL DEFAULT 1320 CHECK (night_from BETWEEN 0 AND 1439), night_to int NOT NULL DEFAULT 360 CHECK (night_to BETWEEN 0 AND 1439), night_extra int NOT NULL DEFAULT 0 CHECK (night_extra BETWEEN 0 AND 300), free_extra int NOT NULL DEFAULT 0 CHECK (free_extra BETWEEN 0 AND 300),
  tell_over boolean NOT NULL DEFAULT true
);
COMMENT ON COLUMN clock_setup.phone_on IS 'The first time that somebody is ready for calls clocks them in, and being offline for phone_gap minutes clocks them out';
COMMENT ON COLUMN clock_setup.link_phone IS 'Breaks and the end of work count for the phone too, and the other way round';
CREATE TABLE clock_people (
  user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, clocks boolean NOT NULL DEFAULT true,
  week_min int CHECK (week_min BETWEEN 0 AND 10080), hour_pay numeric(12,2) NOT NULL DEFAULT 0 CHECK (hour_pay>=0), number text NOT NULL DEFAULT '', over_told date
);
CREATE INDEX ON clock_people(company_id);
CREATE TABLE clock_entries (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  starts_at timestamptz NOT NULL, ends_at timestamptz, came text NOT NULL DEFAULT 'button' CHECK (came IN ('button','phone','api','team')), went text NOT NULL DEFAULT '' CHECK (went IN ('','button','phone','api','team','forgotten')),
  ip text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '', forgotten boolean NOT NULL DEFAULT false, changed_by bigint REFERENCES users(id) ON DELETE SET NULL, changed_at timestamptz, CHECK (ends_at IS NULL OR ends_at>=starts_at)
);
CREATE UNIQUE INDEX clock_open ON clock_entries(user_id) WHERE ends_at IS NULL;
CREATE INDEX ON clock_entries(company_id,starts_at); CREATE INDEX ON clock_entries(user_id,starts_at DESC);
CREATE TABLE clock_breaks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, entry_id bigint NOT NULL REFERENCES clock_entries(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  starts_at timestamptz NOT NULL, ends_at timestamptz, name text NOT NULL DEFAULT 'Break', paid boolean NOT NULL DEFAULT false, most int NOT NULL DEFAULT 0, log_id bigint UNIQUE, CHECK (ends_at IS NULL OR ends_at>=starts_at)
);
CREATE INDEX ON clock_breaks(entry_id); CREATE UNIQUE INDEX clock_resting ON clock_breaks(entry_id) WHERE ends_at IS NULL; CREATE INDEX ON clock_breaks(company_id);
COMMENT ON COLUMN clock_breaks.log_id IS 'The line of agent_state_log that this break came from';
CREATE TABLE clock_asks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, entry_id bigint REFERENCES clock_entries(id) ON DELETE CASCADE,
  starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL, breaks jsonb NOT NULL DEFAULT '[]', remove boolean NOT NULL DEFAULT false, note text NOT NULL, state text NOT NULL DEFAULT 'asked' CHECK (state IN ('asked','approved','denied','cancelled')),
  answer text NOT NULL DEFAULT '', decided_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), decided_at timestamptz
);
CREATE INDEX ON clock_asks(company_id,state); CREATE INDEX ON clock_asks(user_id,starts_at);
CREATE TABLE clock_weeks (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, week date NOT NULL, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, state text NOT NULL CHECK (state IN ('sent','approved')),
  sums jsonb NOT NULL DEFAULT '{}', sent_at timestamptz, decided_by bigint REFERENCES users(id) ON DELETE SET NULL, decided_at timestamptz, PRIMARY KEY (user_id,week)
);
CREATE INDEX ON clock_weeks(company_id,week);
ALTER TABLE shifts ADD COLUMN clock_told_at timestamptz;
ALTER TABLE plan_days ADD COLUMN holiday boolean NOT NULL DEFAULT false;
UPDATE roles SET permissions=array_append(permissions,'time.edit') WHERE 'plan.edit'=ANY(permissions) AND NOT 'time.edit'=ANY(permissions);
UPDATE roles SET permissions=array_append(permissions,'time.setup') WHERE 'settings.edit'=ANY(permissions) AND NOT 'time.setup'=ANY(permissions);
