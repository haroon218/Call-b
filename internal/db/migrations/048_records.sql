-- Record types that a company makes by itself, their records, and automations with branches, waiting and a log.
CREATE TABLE record_types (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, key text NOT NULL, name text NOT NULL, one text NOT NULL, icon text NOT NULL DEFAULT 'box', title_label text NOT NULL DEFAULT 'Name', about text NOT NULL DEFAULT '',
  place text NOT NULL DEFAULT 'Records', prefix text NOT NULL DEFAULT '', last_number bigint NOT NULL DEFAULT 0, steps jsonb NOT NULL DEFAULT '[]', with_contact boolean NOT NULL DEFAULT true, with_org boolean NOT NULL DEFAULT false, with_owner boolean NOT NULL DEFAULT true,
  see_roles bigint[] NOT NULL DEFAULT '{}', edit_roles bigint[] NOT NULL DEFAULT '{}', only_own boolean NOT NULL DEFAULT false, position int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, key)
);
COMMENT ON COLUMN record_types.place IS 'The group of the sidebar that shows it';
COMMENT ON COLUMN record_types.steps IS '[{key,name,color,done}]: the way of a record, empty for none';
COMMENT ON COLUMN record_types.see_roles IS 'Empty: every role';
CREATE TABLE records (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, type_id bigint NOT NULL REFERENCES record_types(id) ON DELETE CASCADE, number bigint NOT NULL DEFAULT 0, title text NOT NULL, step text NOT NULL DEFAULT '', step_since timestamptz NOT NULL DEFAULT now(),
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, org_id bigint REFERENCES organizations(id) ON DELETE SET NULL, owner_id bigint REFERENCES users(id) ON DELETE SET NULL, custom jsonb NOT NULL DEFAULT '{}', created_by bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON records(company_id, type_id, id DESC);
CREATE INDEX ON records(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX ON records(org_id) WHERE org_id IS NOT NULL;
CREATE INDEX ON records(owner_id) WHERE owner_id IS NOT NULL;
CREATE INDEX ON records USING gin (custom jsonb_path_ops);
CREATE FUNCTION records_before() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF TG_OP='INSERT' THEN
    UPDATE record_types SET last_number=last_number+1 WHERE id=NEW.type_id AND company_id=NEW.company_id RETURNING last_number INTO NEW.number;
    IF NOT FOUND THEN RAISE EXCEPTION 'record type of another company'; END IF;
    NEW.created_by := coalesce(NEW.created_by,(SELECT id FROM users WHERE id=nullif(current_setting('app.user_id',true),'')::bigint));
  ELSE NEW.updated_at := now(); IF NEW.step<>OLD.step THEN NEW.step_since := now(); END IF; END IF;
  RETURN NEW; END $$;
CREATE TRIGGER records_before BEFORE INSERT OR UPDATE ON records FOR EACH ROW EXECUTE FUNCTION records_before();
CREATE TABLE record_log (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, record_id bigint NOT NULL REFERENCES records(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('made','changed','note')),
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, body text NOT NULL DEFAULT '', was jsonb NOT NULL DEFAULT '{}', now jsonb NOT NULL DEFAULT '{}', auto boolean NOT NULL DEFAULT false, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON record_log(record_id, id DESC);

ALTER TABLE custom_fields DROP CONSTRAINT custom_fields_entity_check, ADD CONSTRAINT custom_fields_entity_check CHECK (entity IN ('contacts','organizations','deals','tickets') OR entity LIKE 'x\_%');
ALTER TABLE custom_fields ADD target text NOT NULL DEFAULT '', ADD formula text NOT NULL DEFAULT '';
COMMENT ON COLUMN custom_fields.target IS 'The kind of record that a link leads to';

ALTER TABLE automations ADD entity text NOT NULL DEFAULT '', ADD trigger jsonb NOT NULL DEFAULT '{}', ADD match text NOT NULL DEFAULT 'all' CHECK (match IN ('all','any')), ADD once boolean NOT NULL DEFAULT false, ADD about text NOT NULL DEFAULT '',
  ADD hook text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-',''), ADD last_data jsonb, ADD next_at timestamptz, ADD turn int NOT NULL DEFAULT 0, ADD updated_at timestamptz NOT NULL DEFAULT now();
CREATE UNIQUE INDEX ON automations(hook);
CREATE INDEX ON automations(company_id, entity) WHERE enabled AND entity<>'';
CREATE INDEX ON automations(next_at) WHERE enabled AND next_at IS NOT NULL;
COMMENT ON COLUMN automations.turn IS 'Whose turn it is when work is given out in turns';
CREATE TABLE automation_runs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, automation_id bigint NOT NULL REFERENCES automations(id) ON DELETE CASCADE, status text NOT NULL DEFAULT 'ready' CHECK (status IN ('ready','running','waiting','done','failed','stopped')),
  event text NOT NULL DEFAULT '', entity text NOT NULL DEFAULT '', row_id bigint, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, title text NOT NULL DEFAULT '', vars jsonb NOT NULL DEFAULT '{}', steps jsonb NOT NULL DEFAULT '[]', pc int NOT NULL DEFAULT 0,
  wake_at timestamptz, wait_event text NOT NULL DEFAULT '', wait jsonb NOT NULL DEFAULT '{}', log jsonb NOT NULL DEFAULT '[]', error text NOT NULL DEFAULT '', hops int NOT NULL DEFAULT 0, user_id bigint REFERENCES users(id) ON DELETE SET NULL, started_at timestamptz NOT NULL DEFAULT now(), touched_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz
);
CREATE INDEX ON automation_runs(automation_id, id DESC);
CREATE INDEX ON automation_runs(company_id, id DESC);
CREATE INDEX ON automation_runs(status, wake_at) WHERE status IN ('ready','running','waiting');
CREATE INDEX ON automation_runs(company_id, wait_event) WHERE status='waiting' AND wait_event<>'';
CREATE INDEX ON automation_runs(automation_id, row_id, started_at) WHERE row_id IS NOT NULL;
-- What an automation did once for a record: "once for each record", and dates that it has seen.
CREATE TABLE automation_seen (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, automation_id bigint NOT NULL REFERENCES automations(id) ON DELETE CASCADE, row_id bigint NOT NULL, mark text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (automation_id, row_id, mark));

-- Every change of a record that an automation or a webhook waits for, whoever made it.
CREATE TABLE record_feed (id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, entity text NOT NULL, row_id bigint NOT NULL, op text NOT NULL, title text NOT NULL DEFAULT '', was jsonb NOT NULL DEFAULT '{}', now jsonb NOT NULL DEFAULT '{}', user_id bigint, hops int NOT NULL DEFAULT 0, at timestamptz NOT NULL DEFAULT now());
CREATE FUNCTION feed_note() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE o jsonb; n jsonb; was jsonb := '{}'; cur jsonb := '{}'; k text; ent text := TG_TABLE_NAME; co bigint; rid bigint; kind text := lower(TG_OP); who bigint := nullif(nullif(current_setting('app.user_id',true),''),'0')::bigint; h int := coalesce(nullif(current_setting('app.hops',true),'')::int,0);
  other text[] := '{updated_at,custom,stuck_told_at,position,dirty,look_at,unread,told,late,worked,clock_at,seq,step_since,stage_since,status_at,last_at,last_in_at,ready,phone_norm,wa_user_id,number,company_id,type_id,id,created_at,next_attempt_at}';
BEGIN
  IF TG_OP<>'INSERT' THEN o := to_jsonb(OLD); END IF;
  IF TG_OP<>'DELETE' THEN n := to_jsonb(NEW); END IF;
  co := (coalesce(n,o)->>'company_id')::bigint; rid := (coalesce(n,o)->>'id')::bigint;
  IF TG_TABLE_NAME='records' THEN SELECT key INTO ent FROM record_types WHERE id=(coalesce(n,o)->>'type_id')::bigint; IF NOT FOUND THEN RETURN NULL; END IF;
  ELSIF NOT EXISTS (SELECT 1 FROM automations WHERE company_id=co AND enabled AND entity=ent AND event LIKE 'record.%')
    AND NOT EXISTS (SELECT 1 FROM automation_runs WHERE company_id=co AND status='waiting' AND wait_event='record.changed' AND entity=ent AND row_id=rid)
    AND NOT EXISTS (SELECT 1 FROM webhooks WHERE company_id=co AND enabled AND events && '{record.created,record.changed,record.deleted}'::text[]) THEN RETURN NULL;
  END IF;
  IF TG_OP='UPDATE' THEN
    FOR k IN SELECT jsonb_object_keys(n) LOOP
      IF k<>ALL(other) AND n->k IS DISTINCT FROM o->k THEN was := was||jsonb_build_object(k,o->k); cur := cur||jsonb_build_object(k,n->k); END IF;
    END LOOP;
    IF n->'custom' IS DISTINCT FROM o->'custom' THEN
      FOR k IN SELECT jsonb_object_keys(coalesce(n->'custom','{}')||coalesce(o->'custom','{}')) LOOP
        IF n->'custom'->k IS DISTINCT FROM o->'custom'->k THEN was := was||jsonb_build_object('custom.'||k,o->'custom'->k); cur := cur||jsonb_build_object('custom.'||k,n->'custom'->k); END IF;
      END LOOP;
    END IF;
    IF cur='{}' THEN RETURN NULL; END IF;
  END IF;
  IF TG_OP='DELETE' THEN
    FOR k IN SELECT jsonb_object_keys(o) LOOP IF k<>ALL(other) THEN was := was||jsonb_build_object(k,o->k); END IF; END LOOP;
    FOR k IN SELECT jsonb_object_keys(coalesce(o->'custom','{}')) LOOP was := was||jsonb_build_object('custom.'||k,o->'custom'->k); END LOOP;
  END IF;
  IF TG_TABLE_NAME='records' AND TG_OP<>'DELETE' THEN
    INSERT INTO record_log(company_id,record_id,kind,user_id,was,now,auto) VALUES(co,rid,CASE TG_OP WHEN 'INSERT' THEN 'made' ELSE 'changed' END,(SELECT id FROM users WHERE id=who),was,cur,h>0);
  END IF;
  INSERT INTO record_feed(company_id,entity,row_id,op,title,was,now,user_id,hops) SELECT co,ent,rid,CASE TG_OP WHEN 'INSERT' THEN 'created' WHEN 'UPDATE' THEN 'changed' ELSE 'deleted' END,coalesce(coalesce(n,o)->>'title',coalesce(n,o)->>'name',coalesce(n,o)->>'subject',coalesce(n,o)->>'number',''),was,cur,who,h WHERE EXISTS (SELECT 1 FROM companies WHERE id=co);
  RETURN NULL;
END $$;
DO $$ DECLARE t text; BEGIN FOREACH t IN ARRAY '{contacts,organizations,deals,tickets,tasks,meetings,orders,records}'::text[] LOOP
  EXECUTE format('CREATE TRIGGER feed_note AFTER INSERT OR UPDATE OR DELETE ON %I FOR EACH ROW EXECUTE FUNCTION feed_note()', t); END LOOP; END $$;
