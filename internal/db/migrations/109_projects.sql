-- Projects: what happens after the sale. Steps with tasks, the hours that people spend, and the invoice for both.
CREATE TABLE project_templates (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, about text NOT NULL DEFAULT '', steps jsonb NOT NULL DEFAULT '[]',
  on_won boolean NOT NULL DEFAULT false, pipeline_id bigint REFERENCES pipelines ON DELETE SET NULL,
  billing text NOT NULL DEFAULT 'none' CHECK (billing IN ('none','hours','steps')), rate numeric(12,2) NOT NULL DEFAULT 0 CHECK (rate>=0), budget_hours numeric(8,1) NOT NULL DEFAULT 0 CHECK (budget_hours>=0),
  bill_self boolean NOT NULL DEFAULT false, shown boolean NOT NULL DEFAULT true, active boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
COMMENT ON COLUMN project_templates.on_won IS 'A won deal starts a project like this';
CREATE INDEX ON project_templates(company_id);

CREATE TABLE projects (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, number int NOT NULL DEFAULT 0,
  name text NOT NULL, about text NOT NULL DEFAULT '', contact_id bigint REFERENCES contacts ON DELETE SET NULL, organization_id bigint REFERENCES organizations ON DELETE SET NULL,
  deal_id bigint REFERENCES deals ON DELETE SET NULL, template_id bigint REFERENCES project_templates ON DELETE SET NULL,
  lead_id bigint REFERENCES users ON DELETE SET NULL, people bigint[] NOT NULL DEFAULT '{}', status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','paused','done','cancelled')),
  starts_on date NOT NULL DEFAULT current_date, ends_on date, done_at timestamptz,
  billing text NOT NULL DEFAULT 'none' CHECK (billing IN ('none','hours','steps')), price numeric(14,2) NOT NULL DEFAULT 0 CHECK (price>=0), rate numeric(12,2) NOT NULL DEFAULT 0 CHECK (rate>=0), currency text NOT NULL DEFAULT '',
  budget_hours numeric(8,1) NOT NULL DEFAULT 0 CHECK (budget_hours>=0), budget_told int NOT NULL DEFAULT 0, bill_self boolean NOT NULL DEFAULT false, shown boolean NOT NULL DEFAULT false, all_told boolean NOT NULL DEFAULT false,
  created_by bigint REFERENCES users ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), CHECK (ends_on IS NULL OR ends_on>=starts_on));
CREATE UNIQUE INDEX projects_number ON projects(company_id,number);
CREATE INDEX ON projects(company_id,status,ends_on);
CREATE INDEX ON projects(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX ON projects(organization_id) WHERE organization_id IS NOT NULL;
CREATE INDEX ON projects(deal_id) WHERE deal_id IS NOT NULL;
CREATE INDEX ON projects(template_id) WHERE template_id IS NOT NULL;
CREATE INDEX ON projects(lead_id);

CREATE FUNCTION project_number() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('projects',NEW.company_id));
  SELECT coalesce(max(number),0)+1 INTO NEW.number FROM projects WHERE company_id=NEW.company_id;
  RETURN NEW; END $$;
CREATE TRIGGER b_number BEFORE INSERT ON projects FOR EACH ROW WHEN (NEW.number=0) EXECUTE FUNCTION project_number();

CREATE TABLE project_steps (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, project_id bigint NOT NULL REFERENCES projects ON DELETE CASCADE,
  name text NOT NULL, position int NOT NULL DEFAULT 1000, starts_on date, ends_on date, share numeric(6,2) NOT NULL DEFAULT 0 CHECK (share BETWEEN 0 AND 100),
  done_at timestamptz, done_by bigint REFERENCES users ON DELETE SET NULL, bill_id bigint REFERENCES bills ON DELETE SET NULL, late_told boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (starts_on IS NULL OR ends_on IS NULL OR ends_on>=starts_on));
COMMENT ON COLUMN project_steps.share IS 'Percent of the price that is due when the step is done';
CREATE INDEX ON project_steps(project_id,position);
CREATE INDEX ON project_steps(company_id,ends_on) WHERE done_at IS NULL;
CREATE INDEX ON project_steps(bill_id) WHERE bill_id IS NOT NULL;

ALTER TABLE tasks ADD COLUMN project_id bigint REFERENCES projects ON DELETE CASCADE, ADD COLUMN step_id bigint REFERENCES project_steps ON DELETE SET NULL, ADD COLUMN position int NOT NULL DEFAULT 1000, ADD COLUMN hours numeric(6,2) CHECK (hours>=0);
COMMENT ON COLUMN tasks.hours IS 'How long it should take';
CREATE INDEX ON tasks(project_id) WHERE project_id IS NOT NULL;
CREATE INDEX ON tasks(step_id) WHERE step_id IS NOT NULL;

CREATE TABLE project_hours (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, project_id bigint NOT NULL REFERENCES projects ON DELETE CASCADE, task_id bigint REFERENCES tasks ON DELETE SET NULL,
  user_id bigint REFERENCES users ON DELETE SET NULL, who text NOT NULL DEFAULT '', started_at timestamptz NOT NULL DEFAULT now(), seconds int CHECK (seconds BETWEEN 1 AND 86400),
  billable boolean NOT NULL DEFAULT true, note text NOT NULL DEFAULT '', bill_id bigint REFERENCES bills ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now());
COMMENT ON COLUMN project_hours.seconds IS 'NULL while the clock runs';
CREATE UNIQUE INDEX project_hours_running ON project_hours(user_id) WHERE seconds IS NULL;
CREATE INDEX ON project_hours(project_id);
CREATE INDEX ON project_hours(company_id,started_at);
CREATE INDEX ON project_hours(task_id) WHERE task_id IS NOT NULL;
CREATE INDEX ON project_hours(bill_id) WHERE bill_id IS NOT NULL;

ALTER TABLE record_files ADD COLUMN project_id bigint REFERENCES projects ON DELETE SET NULL;
CREATE INDEX ON record_files(project_id) WHERE project_id IS NOT NULL;

-- Who sees only some customers sees their projects, and those that they work in.
CREATE POLICY seen ON projects AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(lead_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR people && (SELECT see_ids('contacts'))::bigint[] OR contact_id IN (SELECT see_own()) OR see_passed('projects',id));
CREATE TRIGGER a_see_pass BEFORE INSERT OR UPDATE ON projects FOR EACH ROW EXECUTE FUNCTION see_pass();
CREATE POLICY seen ON project_steps AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR EXISTS (SELECT 1 FROM projects x WHERE x.id=project_id));
CREATE POLICY seen ON project_hours AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR EXISTS (SELECT 1 FROM projects x WHERE x.id=project_id));
DROP POLICY seen ON tasks;
CREATE POLICY seen ON tasks AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(assignee_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR contact_id IN (SELECT see_own()) OR (project_id IS NOT NULL AND EXISTS (SELECT 1 FROM projects x WHERE x.id=project_id)) OR see_passed('tasks',id));

UPDATE roles SET permissions=permissions||'{projects.view}'::text[] WHERE 'contacts.edit'=ANY(permissions) AND NOT 'projects.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{projects.edit}'::text[] WHERE 'deals.edit'=ANY(permissions) AND permissions && '{plan.edit,settings.edit}'::text[] AND NOT 'projects.edit'=ANY(permissions);

ALTER TABLE portal_setup ALTER COLUMN parts SET DEFAULT '{tickets,quotes,papers,invoices,orders,meetings,projects,files,rewards,choices}';
UPDATE portal_setup SET parts=array_append(parts,'projects') WHERE 'meetings'=ANY(parts) AND NOT 'projects'=ANY(parts);
