-- Call flows: ratings by callers, tests that are kept, values shared by all flows.
ALTER TABLE calls ADD COLUMN rating smallint, ADD COLUMN rating_of smallint;
CREATE INDEX ON calls(company_id,flow_id,started_at) WHERE flow_id IS NOT NULL;
CREATE INDEX call_events_steps ON call_events((detail->>'flow'),at) WHERE type='step';
CREATE TABLE flow_tests (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, flow_id bigint NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
  name text NOT NULL, setup jsonb NOT NULL DEFAULT '{}', inputs jsonb NOT NULL DEFAULT '[]', path jsonb NOT NULL DEFAULT '[]', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON flow_tests(flow_id);
CREATE TABLE flow_values (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL CHECK (name ~ '^[A-Za-z_][A-Za-z0-9_]{0,40}$'), value text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE(company_id,name)
);
