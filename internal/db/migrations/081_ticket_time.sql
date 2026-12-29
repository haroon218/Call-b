-- How long somebody worked on a ticket: a clock that runs, or minutes written down by hand. Billable time becomes lines of an invoice.
CREATE TABLE ticket_times (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, ticket_id bigint NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, who text NOT NULL DEFAULT '', started_at timestamptz NOT NULL DEFAULT now(), seconds int CHECK (seconds BETWEEN 1 AND 86400),
  billable boolean NOT NULL DEFAULT false, note text NOT NULL DEFAULT '', bill_id bigint REFERENCES bills(id) ON DELETE SET NULL
);
COMMENT ON COLUMN ticket_times.seconds IS 'NULL while the clock runs';
CREATE UNIQUE INDEX ticket_times_running ON ticket_times(user_id) WHERE seconds IS NULL;
CREATE INDEX ON ticket_times(ticket_id); CREATE INDEX ON ticket_times(company_id,started_at); CREATE INDEX ON ticket_times(bill_id) WHERE bill_id IS NOT NULL;
ALTER TABLE ticket_setup ADD COLUMN time_on boolean NOT NULL DEFAULT true, ADD COLUMN time_bill boolean NOT NULL DEFAULT false, ADD COLUMN time_need boolean NOT NULL DEFAULT false, ADD COLUMN hour_price numeric(14,2) NOT NULL DEFAULT 0 CHECK (hour_price>=0);

-- Other systems that open at a call.
CREATE TABLE call_links (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, url text NOT NULL, opens text NOT NULL DEFAULT 'button' CHECK (opens IN ('button','ring','answer')),
  direction text NOT NULL DEFAULT 'both' CHECK (direction IN ('both','inbound','outbound')), queues bigint[] NOT NULL DEFAULT '{}', position int NOT NULL DEFAULT 0, enabled boolean NOT NULL DEFAULT true
);
CREATE INDEX ON call_links(company_id);

DO $$ DECLARE t text; BEGIN FOREACH t IN ARRAY ARRAY['ticket_times','call_links'] LOOP
  EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY',t); EXECUTE format('DROP POLICY IF EXISTS tenant ON %I',t); END LOOP; END $$;

-- Getting started: what an administrator ticked by hand, and when the page was put away. Companies that already work do not need it.
ALTER TABLE companies ADD COLUMN start_done text[] NOT NULL DEFAULT '{}', ADD COLUMN start_off timestamptz;
UPDATE companies c SET start_off=now() WHERE c.created_at<now()-interval '14 days';
