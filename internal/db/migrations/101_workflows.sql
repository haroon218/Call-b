-- Automations drawn on a canvas: boxes and lines, with versions, answers that a run waits for, and runs that belong together.
ALTER TABLE automations ADD graph jsonb, ADD version int NOT NULL DEFAULT 0;
COMMENT ON COLUMN automations.graph IS '{nodes:[{id,type,name,x,y,data}],edges:[{from,port,to}]}. Empty: the steps are a list in actions';
CREATE TABLE automation_versions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, automation_id bigint NOT NULL REFERENCES automations(id) ON DELETE CASCADE, version int NOT NULL,
  graph jsonb NOT NULL, start jsonb NOT NULL DEFAULT '{}', user_id bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), UNIQUE (automation_id, version)
);
ALTER TABLE automation_runs ADD given jsonb NOT NULL DEFAULT '{}', ADD wait_ref text NOT NULL DEFAULT '', ADD parent_id bigint, ADD root_id bigint, ADD reply jsonb, ADD version int NOT NULL DEFAULT 0;
COMMENT ON COLUMN automation_runs.given IS 'The values at the start, so that a run can go on again from any box';
COMMENT ON COLUMN automation_runs.wait_ref IS 'What exactly it waits for: call:<person of a campaign>, chat:<conversation>, sms:<phone>, sub:<run>, join:<box>';
COMMENT ON COLUMN automation_runs.root_id IS 'The first run, when it went several ways at the same time';
CREATE INDEX ON automation_runs(company_id, wait_ref) WHERE status='waiting' AND wait_ref<>'';
CREATE INDEX ON automation_runs(root_id) WHERE root_id IS NOT NULL;

-- The calls that a box makes use the machine of the campaigns on demand: times, tries, lines, cost and the do-not-call list.
ALTER TABLE outreach DROP CONSTRAINT outreach_kind_check, ADD CONSTRAINT outreach_kind_check CHECK (kind IN ('campaign','reminder','demand','step'));
ALTER TABLE outreach ADD automation_id bigint REFERENCES automations(id) ON DELETE SET NULL, ADD node text NOT NULL DEFAULT '';
ALTER TABLE outreach_people ADD got jsonb;
COMMENT ON COLUMN outreach_people.got IS 'The values of a call flow after the call, for the automation that waits for them';
CREATE UNIQUE INDEX outreach_step ON outreach(automation_id, node) WHERE automation_id IS NOT NULL;
