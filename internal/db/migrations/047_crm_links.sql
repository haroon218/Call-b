-- Connections to other CRMs. People, companies, deals and tickets are kept the same on both sides, field by field; calls, notes, tasks and meetings go into the other system.
CREATE TABLE crm_links (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, provider text NOT NULL CHECK (provider IN ('hubspot','salesforce','zoho','pipedrive','custom')), name text NOT NULL, enabled boolean NOT NULL DEFAULT true,
  address text NOT NULL DEFAULT '', credentials_enc text NOT NULL DEFAULT '', token_enc text NOT NULL DEFAULT '', token_until timestamptz, host text NOT NULL DEFAULT '', account text NOT NULL DEFAULT '', recipe jsonb NOT NULL DEFAULT '{}',
  every_minutes int NOT NULL DEFAULT 2 CHECK (every_minutes BETWEEN 1 AND 1440), acts jsonb NOT NULL DEFAULT '{"calls":true,"notes":true,"tasks":false,"meetings":false,"unknown":"skip"}', people jsonb NOT NULL DEFAULT '[]', people_at timestamptz,
  find_callers boolean NOT NULL DEFAULT true, next_at timestamptz NOT NULL DEFAULT now(), busy_until timestamptz, wait_until timestamptz, error text NOT NULL DEFAULT '', error_at timestamptz, ok_at timestamptz,
  created_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN crm_links.people IS 'Their users: [{id,name,email,user_id,chosen}]. user_id is ours, found by the email or chosen in the panel';
COMMENT ON COLUMN crm_links.acts IS 'What goes into their history: calls, notes, tasks, meetings; unknown: skip or create a person for calls with unknown numbers';
CREATE INDEX ON crm_links(company_id);
CREATE TABLE crm_maps (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, link_id bigint NOT NULL REFERENCES crm_links(id) ON DELETE CASCADE, entity text NOT NULL, object text NOT NULL, label text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT false,
  way text NOT NULL DEFAULT 'both' CHECK (way IN ('both','in','out')), winner text NOT NULL DEFAULT 'newest' CHECK (winner IN ('newest','ours','theirs')), create_here boolean NOT NULL DEFAULT true, create_there boolean NOT NULL DEFAULT true,
  match text[] NOT NULL DEFAULT '{}', fields jsonb NOT NULL DEFAULT '[]', only_in jsonb NOT NULL DEFAULT '{}', segment_id bigint REFERENCES segments(id) ON DELETE SET NULL,
  cur jsonb NOT NULL DEFAULT '{}', first_done boolean NOT NULL DEFAULT false, got int NOT NULL DEFAULT 0, sent int NOT NULL DEFAULT 0, read_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (link_id, object)
);
COMMENT ON COLUMN crm_maps.fields IS '[{ours,theirs,way,values,fixed}]: values gives one of our values its word there, fixed is sent with new records';
CREATE INDEX ON crm_maps(link_id, entity);
CREATE INDEX ON crm_maps(segment_id);
CREATE TABLE crm_pairs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, link_id bigint NOT NULL REFERENCES crm_links(id) ON DELETE CASCADE, entity text NOT NULL, row_id bigint NOT NULL, object text NOT NULL, remote_id text NOT NULL,
  base jsonb NOT NULL DEFAULT '{}', gone boolean NOT NULL DEFAULT false, synced_at timestamptz NOT NULL DEFAULT now(), UNIQUE (link_id, object, row_id), UNIQUE (link_id, object, remote_id)
);
COMMENT ON COLUMN crm_pairs.base IS 'The values both sides had last time. What differs from it was changed since';
CREATE INDEX ON crm_pairs(company_id, entity, row_id);
CREATE TABLE crm_queue (
  link_id bigint NOT NULL REFERENCES crm_links(id) ON DELETE CASCADE, entity text NOT NULL, row_id bigint NOT NULL, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(), due_at timestamptz NOT NULL DEFAULT now(), tries int NOT NULL DEFAULT 0,
  PRIMARY KEY (link_id, entity, row_id)
);
CREATE INDEX ON crm_queue(link_id, due_at);
CREATE TABLE crm_log (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, link_id bigint NOT NULL REFERENCES crm_links(id) ON DELETE CASCADE, entity text NOT NULL, row_id bigint, object text NOT NULL DEFAULT '', remote_id text NOT NULL DEFAULT '',
  way text NOT NULL CHECK (way IN ('in','out')), what text NOT NULL CHECK (what IN ('created','changed','matched','skipped','failed')), label text NOT NULL DEFAULT '', fields text[] NOT NULL DEFAULT '{}', problem text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON crm_log(company_id, id DESC);
CREATE INDEX ON crm_log(link_id, id DESC);
CREATE INDEX ON crm_log(company_id, what, id DESC);

-- Every way that changes a record is noticed here: the panel, imports, automations, the AI, calls. What a connection itself writes does not go back to it.
CREATE FUNCTION crm_note() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE me bigint := nullif(current_setting('app.crm',true),'')::bigint; ent text := TG_ARGV[0]; co bigint; rid bigint; other text[] := '{updated_at,score,stuck_told_at,position,dirty,look_at,unread,told,late,worked,clock_at,seq}';
BEGIN
  co := NEW.company_id;
  IF NOT EXISTS (SELECT 1 FROM crm_links WHERE company_id=co AND enabled) THEN RETURN NULL; END IF;
  IF TG_TABLE_NAME='call_texts' THEN rid := NEW.call_id;
  ELSE
    rid := NEW.id;
    IF TG_OP='UPDATE' AND to_jsonb(NEW)-other = to_jsonb(OLD)-other THEN RETURN NULL; END IF;
  END IF;
  INSERT INTO crm_queue(company_id,link_id,entity,row_id,due_at) SELECT co,l.id,ent,rid,now()+CASE WHEN ent='calls' THEN interval '61 seconds' ELSE interval '2 seconds' END FROM crm_links l
    WHERE l.company_id=co AND l.enabled AND l.id IS DISTINCT FROM me AND (CASE WHEN ent IN ('calls','notes','tasks','meetings') THEN coalesce((l.acts->>ent)::boolean,false) ELSE EXISTS (SELECT 1 FROM crm_maps m WHERE m.link_id=l.id AND m.entity=ent AND m.enabled AND m.way<>'in') END)
    ON CONFLICT (link_id,entity,row_id) DO UPDATE SET at=now(), due_at=greatest(excluded.due_at,least(crm_queue.due_at,now()+interval '1 minute')), tries=0;
  RETURN NULL;
END $$;
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON contacts FOR EACH ROW EXECUTE FUNCTION crm_note('contacts');
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON organizations FOR EACH ROW EXECUTE FUNCTION crm_note('organizations');
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON deals FOR EACH ROW EXECUTE FUNCTION crm_note('deals');
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON tickets FOR EACH ROW EXECUTE FUNCTION crm_note('tickets');
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON notes FOR EACH ROW EXECUTE FUNCTION crm_note('notes');
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION crm_note('tasks');
CREATE TRIGGER crm_note AFTER INSERT OR UPDATE ON meetings FOR EACH ROW EXECUTE FUNCTION crm_note('meetings');
CREATE TRIGGER crm_note AFTER UPDATE OF ended_at, notes, disposition_id, contact_id ON calls FOR EACH ROW WHEN (NEW.ended_at IS NOT NULL) EXECUTE FUNCTION crm_note('calls');
CREATE TRIGGER crm_note AFTER UPDATE OF summary ON call_texts FOR EACH ROW WHEN (NEW.summary<>'' AND NEW.summary IS DISTINCT FROM OLD.summary) EXECUTE FUNCTION crm_note('calls');
-- What is deleted here stays there, and does not come back from there.
CREATE FUNCTION crm_unpair() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  UPDATE crm_pairs SET gone=true WHERE company_id=OLD.company_id AND entity=TG_ARGV[0] AND row_id=OLD.id; DELETE FROM crm_queue WHERE company_id=OLD.company_id AND entity=TG_ARGV[0] AND row_id=OLD.id; RETURN NULL; END $$;
CREATE TRIGGER crm_unpair AFTER DELETE ON contacts FOR EACH ROW EXECUTE FUNCTION crm_unpair('contacts');
CREATE TRIGGER crm_unpair AFTER DELETE ON organizations FOR EACH ROW EXECUTE FUNCTION crm_unpair('organizations');
CREATE TRIGGER crm_unpair AFTER DELETE ON deals FOR EACH ROW EXECUTE FUNCTION crm_unpair('deals');
CREATE TRIGGER crm_unpair AFTER DELETE ON tickets FOR EACH ROW EXECUTE FUNCTION crm_unpair('tickets');
