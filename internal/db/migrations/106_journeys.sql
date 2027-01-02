-- The way of a customer over all channels: named steps, who got how far, and who stopped where.
CREATE TABLE journeys (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, about text NOT NULL DEFAULT '',
  steps jsonb NOT NULL DEFAULT '[]',                 -- [{what, of, name, skip}] in their order
  days int NOT NULL DEFAULT 30 CHECK (days BETWEEN 1 AND 365),  -- how long somebody has for the whole way
  in_order boolean NOT NULL DEFAULT true,
  wait_hours int NOT NULL DEFAULT 48 CHECK (wait_hours BETWEEN 1 AND 8760),  -- after this time without a next step somebody has stopped
  live boolean NOT NULL DEFAULT true,                -- keep the list of people, for groups and automations
  live_since timestamptz NOT NULL DEFAULT now(),
  next_at timestamptz NOT NULL DEFAULT now(), ran_at timestamptz, took_ms int NOT NULL DEFAULT 0,
  created_by bigint REFERENCES users ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON journeys(company_id);
CREATE INDEX ON journeys(next_at) WHERE live;
CREATE TABLE journey_people (
  journey_id bigint NOT NULL REFERENCES journeys ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts ON DELETE CASCADE,
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  started_at timestamptz NOT NULL, step int NOT NULL, at timestamptz NOT NULL, done boolean NOT NULL DEFAULT false,
  told int NOT NULL DEFAULT 0,                       -- the step for which the event "stopped" went out
  PRIMARY KEY (journey_id, contact_id));
CREATE INDEX ON journey_people(contact_id);
CREATE INDEX ON messages(company_id, created_at);
CREATE INDEX ON deal_moves(company_id, at);

-- Deleting, joining and erasing people looked through these whole tables.
CREATE INDEX IF NOT EXISTS conversations_person ON conversations(contact_id);
CREATE INDEX IF NOT EXISTS chat_form_answers_person ON chat_form_answers(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS chat_orders_person ON chat_orders(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS deals_person ON deals(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS callbacks_person ON callbacks(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS reward_friends_person ON reward_friends(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS calls_person ON calls(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS payments_person ON payments(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS tickets_person ON tickets(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS portal_keys_person ON portal_keys(contact_id);
CREATE INDEX IF NOT EXISTS notes_person ON notes(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ad_results_person ON ad_results(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS automation_runs_person ON automation_runs(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS tasks_person ON tasks(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ai_calls_person ON ai_calls(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS orders_person ON orders(contact_id) WHERE contact_id IS NOT NULL;
