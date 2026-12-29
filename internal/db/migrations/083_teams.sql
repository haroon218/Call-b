-- Teams, and which customers and records a role sees: its own, those of its teams, or everything.
CREATE TABLE teams (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '',
  parent_id bigint REFERENCES teams(id) ON DELETE SET NULL, lead_id bigint REFERENCES users(id) ON DELETE SET NULL, people bigint[] NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON teams(company_id,lower(name)); CREATE INDEX ON teams(parent_id); CREATE INDEX ON teams(lead_id);
COMMENT ON TABLE teams IS 'Who works together. The lead also sees what the teams below work on.';
-- One contact, company, deal or ticket for a colleague or a team that would not see it.
CREATE TABLE record_shares (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('contacts','organizations','deals','tickets')), row_id bigint NOT NULL,
  user_id bigint REFERENCES users(id) ON DELETE CASCADE, team_id bigint REFERENCES teams(id) ON DELETE CASCADE, until date, note text NOT NULL DEFAULT '', by_user_id bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(),
  CHECK (num_nonnulls(user_id,team_id)=1)
);
CREATE UNIQUE INDEX ON record_shares(company_id,kind,row_id,coalesce(user_id,0),coalesce(team_id,0)); CREATE INDEX ON record_shares(user_id,kind); CREATE INDEX ON record_shares(team_id,kind);
ALTER TABLE roles ADD COLUMN sees jsonb NOT NULL DEFAULT '{}';
COMMENT ON COLUMN roles.sees IS 'contacts, deals, tickets, chats, calls: own or team, everything when missing; free: also what nobody has; help: also customers they are helping';
CREATE INDEX ON contacts(company_id,owner_id); CREATE INDEX ON deals(company_id,owner_id);

-- app.see holds the limits of the person who asks, for one transaction. Without it, everything of the company is there.
CREATE FUNCTION see_ids(k text) RETURNS bigint[] LANGUAGE sql STABLE AS $$ SELECT array_agg(v::text::bigint) FROM jsonb_array_elements(nullif(current_setting('app.see',true),'')::jsonb->k) v $$;
CREATE FUNCTION see_me() RETURNS bigint LANGUAGE sql STABLE AS $$ SELECT (nullif(current_setting('app.see',true),'')::jsonb->>'me')::bigint $$;
-- What was shared with them.
CREATE FUNCTION see_shared(k text) RETURNS SETOF bigint LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT row_id FROM record_shares WHERE company_id=nullif(current_setting('app.company_id',true),'')::bigint AND kind=k AND (until IS NULL OR until>=current_date) AND (user_id=see_me() OR team_id=ANY(see_ids('teams'))) $$;
-- The customers they look after: whoever has a customer also sees the deals, tickets, chats and calls of that customer.
CREATE FUNCTION see_own() RETURNS SETOF bigint LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT id FROM contacts WHERE company_id=nullif(current_setting('app.company_id',true),'')::bigint AND owner_id=ANY(coalesce(array_remove(see_ids('contacts'),0),ARRAY[see_me()])) UNION SELECT see_shared('contacts') $$;
-- And those they are helping now or helped in the last 30 days, because somebody who answers a call has to see who calls.
CREATE FUNCTION see_contacts() RETURNS SETOF bigint LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  WITH me AS (SELECT nullif(current_setting('app.company_id',true),'')::bigint AS co,see_me() AS id,coalesce(array_remove(see_ids('contacts'),0),ARRAY[see_me()]) AS we,now()-interval '30 days' AS since)
  SELECT see_own() UNION SELECT x.contact_id FROM me, LATERAL (
    SELECT contact_id FROM calls WHERE company_id=me.co AND agent_id=ANY(me.we) AND started_at>me.since UNION ALL
    SELECT contact_id FROM conversations WHERE company_id=me.co AND assignee_id=ANY(me.we) AND (status<>'closed' OR last_at>me.since) UNION ALL
    SELECT contact_id FROM tickets WHERE company_id=me.co AND assignee_id=ANY(me.we) AND (status<>'resolved' OR last_at>me.since) UNION ALL
    SELECT contact_id FROM deals WHERE company_id=me.co AND owner_id=ANY(me.we) UNION ALL
    SELECT contact_id FROM tasks WHERE company_id=me.co AND assignee_id=ANY(me.we) AND (done_at IS NULL OR done_at>me.since) UNION ALL
    SELECT contact_id FROM meetings WHERE company_id=me.co AND (user_id=ANY(me.we) OR me.id=ANY(others)) AND ends_at>me.since UNION ALL
    SELECT contact_id FROM callbacks WHERE company_id=me.co AND user_id=ANY(me.we) AND (done_at IS NULL OR done_at>me.since)) x
  WHERE x.contact_id IS NOT NULL AND (nullif(current_setting('app.see',true),'')::jsonb->>'help')::boolean $$;
CREATE FUNCTION see_orgs() RETURNS SETOF bigint LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT k.org_id FROM contacts k WHERE k.company_id=nullif(current_setting('app.company_id',true),'')::bigint AND k.org_id IS NOT NULL AND (coalesce(k.owner_id,0)=ANY(see_ids('contacts')) OR k.id IN (SELECT see_contacts())) UNION SELECT see_shared('organizations') $$;
CREATE FUNCTION see_passed(t text, id bigint) RETURNS boolean LANGUAGE sql STABLE AS $$ SELECT position(','||t||id||',' IN coalesce(current_setting('app.passed',true),''))>0 $$;
GRANT EXECUTE ON FUNCTION see_ids(text), see_me(), see_shared(text), see_own(), see_contacts(), see_orgs(), see_passed(text,bigint) TO sy_app, sy_sys;

-- What somebody gives away stays in sight until the change is saved, so that the database lets it through.
CREATE FUNCTION see_pass() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF coalesce(current_setting('app.see',true),'')<>'' THEN PERFORM set_config('app.passed',coalesce(current_setting('app.passed',true),'')||','||TG_TABLE_NAME||NEW.id||',',true); END IF;
  RETURN NEW;
END $$;
DO $$ DECLARE t text; BEGIN FOREACH t IN ARRAY ARRAY['contacts','organizations','deals','quotes','bills','tasks','tickets','conversations','meetings','calls'] LOOP
  EXECUTE format('CREATE TRIGGER a_see_pass BEFORE INSERT OR UPDATE ON %I FOR EACH ROW EXECUTE FUNCTION see_pass()',t);
END LOOP; END $$;

CREATE POLICY seen ON contacts AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR id IN (SELECT see_contacts()) OR see_passed('contacts',id));
CREATE POLICY seen ON organizations AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR id IN (SELECT see_orgs()) OR see_passed('organizations',id));
CREATE POLICY seen ON deals AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('deals')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('deals'))::bigint[]) OR contact_id IN (SELECT see_own()) OR id IN (SELECT see_shared('deals')) OR see_passed('deals',id));
CREATE POLICY seen ON tasks AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(assignee_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR contact_id IN (SELECT see_own()) OR see_passed('tasks',id));
CREATE POLICY seen ON meetings AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(user_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR (SELECT see_me())=ANY(others) OR contact_id IN (SELECT see_own()) OR see_passed('meetings',id));
CREATE POLICY seen ON tickets AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('tickets')) IS NULL OR coalesce(assignee_id,0)=ANY((SELECT see_ids('tickets'))::bigint[]) OR team_id=ANY((SELECT see_ids('desks'))::bigint[]) OR contact_id IN (SELECT see_own()) OR id IN (SELECT see_shared('tickets')) OR see_passed('tickets',id));
CREATE POLICY seen ON conversations AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('chats')) IS NULL OR coalesce(assignee_id,0)=ANY((SELECT see_ids('chats'))::bigint[]) OR contact_id IN (SELECT see_own()) OR see_passed('conversations',id));
CREATE POLICY seen ON calls AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('calls')) IS NULL OR ended_at IS NULL OR agent_id IS NULL OR agent_id=ANY((SELECT see_ids('calls'))::bigint[]) OR contact_id IN (SELECT see_own()) OR see_passed('calls',id));
-- Quotes and invoices go with the deals.
CREATE POLICY seen ON quotes AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('deals')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('deals'))::bigint[]) OR contact_id IN (SELECT see_own()) OR deal_id IN (SELECT see_shared('deals')) OR see_passed('quotes',id));
CREATE POLICY seen ON bills AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('deals')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('deals'))::bigint[]) OR contact_id IN (SELECT see_own()) OR deal_id IN (SELECT see_shared('deals')) OR see_passed('bills',id));
CREATE POLICY seen ON bill_plans AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('deals')) IS NULL OR coalesce(owner_id,0)=ANY((SELECT see_ids('deals'))::bigint[]) OR contact_id IN (SELECT see_own()) OR deal_id IN (SELECT see_shared('deals')));
-- What hangs on a record goes with it: the inner question is answered under the same limits.
DO $$ DECLARE x text[]; BEGIN FOREACH x SLICE 1 IN ARRAY ARRAY[
  ['notes','contacts','contact_id','contacts'],['emails','contacts','contact_id','contacts'],['lead_log','contacts','contact_id','contacts'],['deal_moves','deals','deal_id','deals'],['messages','chats','conversation_id','conversations'],
  ['ticket_items','tickets','ticket_id','tickets'],['ticket_times','tickets','ticket_id','tickets'],['recordings','calls','call_id','calls'],['call_texts','calls','call_id','calls'],['call_lines','calls','call_id','calls'],['call_hits','calls','call_id','calls'],['qa_reviews','calls','call_id','calls']] LOOP
  EXECUTE format('CREATE POLICY seen ON %I AS RESTRICTIVE TO sy_app USING ((SELECT see_ids(%L)) IS NULL OR %I IS NULL OR EXISTS (SELECT 1 FROM %I x WHERE x.id=%I.%I))',x[1],x[2],x[3],x[4],x[1],x[3]);
END LOOP; END $$;
CREATE POLICY seen ON record_files AS RESTRICTIVE TO sy_app USING (((SELECT see_ids('contacts')) IS NULL OR contact_id IS NULL AND organization_id IS NULL OR EXISTS (SELECT 1 FROM contacts x WHERE x.id=contact_id) OR EXISTS (SELECT 1 FROM organizations x WHERE x.id=organization_id))
  AND ((SELECT see_ids('deals')) IS NULL OR deal_id IS NULL OR EXISTS (SELECT 1 FROM deals x WHERE x.id=deal_id)));

-- Triggers and searches for a known customer work with all rows of the company, whoever started them.
DO $$ DECLARE f regprocedure; BEGIN FOR f IN SELECT p.oid::regprocedure FROM pg_proc p WHERE p.pronamespace='public'::regnamespace AND p.probin IS NULL AND NOT p.prosecdef AND p.proname<>'see_pass' AND (p.prorettype='trigger'::regtype OR p.proname='find_contact') LOOP
  EXECUTE format('ALTER FUNCTION %s SET app.see TO %L',f,'');
END LOOP; END $$;
