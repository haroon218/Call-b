-- Practice: people talk or chat with a customer that the AI plays, and get points and advice.
CREATE TABLE practice_cases (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, about text NOT NULL DEFAULT '', -- what the person reads before it begins
  way text NOT NULL DEFAULT 'both' CHECK (way IN ('both','call','chat')),
  starts text NOT NULL DEFAULT 'customer' CHECK (starts IN ('customer','us')), -- who calls or writes first
  person text NOT NULL DEFAULT '', mood text NOT NULL DEFAULT 'calm' CHECK (mood IN ('calm','friendly','hurried','unsure','talkative','suspicious','bargaining','angry')),
  level text NOT NULL DEFAULT 'normal' CHECK (level IN ('easy','normal','hard')),
  opening text NOT NULL DEFAULT '', situation text NOT NULL, facts text NOT NULL DEFAULT '', turns text NOT NULL DEFAULT '', goal text NOT NULL DEFAULT '', answers text NOT NULL DEFAULT '',
  language text NOT NULL DEFAULT '', voice text NOT NULL DEFAULT '', max_minutes int NOT NULL DEFAULT 5 CHECK (max_minutes BETWEEN 1 AND 30),
  form_id bigint REFERENCES qa_forms ON DELETE SET NULL, pass int NOT NULL DEFAULT 80 CHECK (pass BETWEEN 1 AND 100),
  from_call bigint REFERENCES calls ON DELETE SET NULL, active boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
COMMENT ON COLUMN practice_cases.answers IS 'What is right in this company. Only for the points, the customer does not know it.';
CREATE INDEX ON practice_cases(company_id,name);

CREATE TABLE practice_plans (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, note text NOT NULL DEFAULT '', case_ids bigint[] NOT NULL DEFAULT '{}', people bigint[] NOT NULL DEFAULT '{}', teams bigint[] NOT NULL DEFAULT '{}',
  times int NOT NULL DEFAULT 1 CHECK (times BETWEEN 1 AND 20), due_on date, active boolean NOT NULL DEFAULT true,
  told bigint[] NOT NULL DEFAULT '{}', reminded bigint[] NOT NULL DEFAULT '{}',
  created_by bigint REFERENCES users ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON practice_plans(company_id,active);

CREATE TABLE practice_talks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  case_id bigint REFERENCES practice_cases ON DELETE SET NULL, name text NOT NULL, user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
  way text NOT NULL CHECK (way IN ('call','chat')), setup jsonb NOT NULL, -- the case as it was
  state text NOT NULL DEFAULT 'ready' CHECK (state IN ('ready','talking','scoring','done','failed','left')), error text NOT NULL DEFAULT '',
  call_id bigint REFERENCES calls ON DELETE SET NULL, lines jsonb NOT NULL DEFAULT '[]', seconds int NOT NULL DEFAULT 0,
  ended text NOT NULL DEFAULT '', happy boolean, why text NOT NULL DEFAULT '', -- how it ended, as the customer sees it
  criteria jsonb, scores jsonb, reasons jsonb, score numeric(5,2), fatal boolean NOT NULL DEFAULT false, pass int NOT NULL DEFAULT 80, tries int NOT NULL DEFAULT 0,
  passed boolean NOT NULL GENERATED ALWAYS AS (state='done' AND NOT fatal AND coalesce(score,0)>=pass) STORED, good text NOT NULL DEFAULT '', better text NOT NULL DEFAULT '', example text NOT NULL DEFAULT '',
  remark text NOT NULL DEFAULT '', remark_by bigint REFERENCES users ON DELETE SET NULL, remark_at timestamptz, price numeric(12,4) NOT NULL DEFAULT 0,
  started_at timestamptz, ended_at timestamptz, created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON practice_talks(company_id,created_at DESC);
CREATE INDEX ON practice_talks(user_id,case_id);
CREATE INDEX ON practice_talks(call_id) WHERE call_id IS NOT NULL;
CREATE INDEX ON practice_talks(created_at) WHERE state IN ('ready','talking','scoring');

-- What everybody still has to practise. People who join a team later get its tasks too.
CREATE VIEW practice_steps WITH (security_invoker=true) AS
  SELECT p.company_id,p.id AS plan_id,u.id AS user_id,k.id AS case_id,p.times,p.due_on,count(t.id) FILTER (WHERE t.passed)::int AS passed,count(t.id)::int AS tries,max(t.score)::float8 AS best
  FROM practice_plans p CROSS JOIN LATERAL (SELECT DISTINCT unnest(p.case_ids) AS id) x JOIN practice_cases k ON k.id=x.id AND k.active
    JOIN users u ON u.company_id=p.company_id AND u.status='active' AND (u.id=ANY(p.people) OR EXISTS (SELECT 1 FROM teams m WHERE m.id=ANY(p.teams) AND u.id=ANY(m.people)))
    LEFT JOIN practice_talks t ON t.user_id=u.id AND t.case_id=k.id AND t.state='done' AND t.created_at>=p.created_at
  WHERE p.active GROUP BY p.company_id,p.id,u.id,k.id,p.times,p.due_on;
GRANT SELECT ON practice_steps TO sy_app, sy_sys;

UPDATE roles SET permissions=permissions||'{practice.use}'::text[] WHERE permissions && '{agent.use,inbox.reply}'::text[] AND NOT 'practice.use'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{practice.edit}'::text[] WHERE permissions && '{plan.edit,users.edit}'::text[] AND NOT 'practice.edit'=ANY(permissions);
