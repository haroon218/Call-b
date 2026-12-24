-- ── who works on tickets, and how they are sorted ──
CREATE TABLE ticket_teams (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, people bigint[] NOT NULL DEFAULT '{}', lead_id bigint REFERENCES users ON DELETE SET NULL,
  how text NOT NULL DEFAULT 'none' CHECK (how IN ('none','turns','free')), present boolean NOT NULL DEFAULT false, max_open integer NOT NULL DEFAULT 0,
  last_id bigint, -- whose turn it was
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(company_id,name));

CREATE TABLE ticket_kinds (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, position integer NOT NULL DEFAULT 0, team_id bigint REFERENCES ticket_teams ON DELETE SET NULL, assignee_id bigint REFERENCES users ON DELETE SET NULL,
  priority text NOT NULL DEFAULT '' CHECK (priority IN ('','low','normal','high','urgent')), public boolean NOT NULL DEFAULT true, enabled boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(company_id,name));

CREATE TABLE ticket_targets (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, position integer NOT NULL DEFAULT 0, enabled boolean NOT NULL DEFAULT true, conds jsonb NOT NULL DEFAULT '[]', schedule_id bigint REFERENCES schedules ON DELETE SET NULL,
  times jsonb NOT NULL DEFAULT '[]', -- [{priority, first, next, solve}] in hours, 0: no target
  hold boolean NOT NULL DEFAULT true, -- the time to solve also stands still while a ticket is on hold
  steps jsonb NOT NULL DEFAULT '[]', -- [{at: before|late, minutes, do, user_id}]
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON ticket_targets(company_id, position);

-- ── mailboxes whose emails become tickets ──
CREATE TABLE ticket_boxes (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, address text NOT NULL, how text NOT NULL DEFAULT 'imap' CHECK (how IN ('imap','forward')), enabled boolean NOT NULL DEFAULT true,
  host text NOT NULL DEFAULT '', port integer NOT NULL DEFAULT 993, security text NOT NULL DEFAULT 'tls' CHECK (security IN ('tls','starttls','none')), username text NOT NULL DEFAULT '', password_enc text NOT NULL DEFAULT '',
  folder text NOT NULL DEFAULT 'INBOX', seen boolean NOT NULL DEFAULT true, -- mark as read what became a ticket
  token text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''),
  mail_account_id bigint REFERENCES mail_accounts ON DELETE SET NULL, kind_id bigint REFERENCES ticket_kinds ON DELETE SET NULL, team_id bigint REFERENCES ticket_teams ON DELETE SET NULL,
  ignore text[] NOT NULL DEFAULT '{}', -- addresses and domains
  validity bigint NOT NULL DEFAULT 0, next_uid bigint NOT NULL DEFAULT 0, tries integer NOT NULL DEFAULT 0, looked_at timestamptz, next_at timestamptz NOT NULL DEFAULT now(), last_error text NOT NULL DEFAULT '', last_mail_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE UNIQUE INDEX ON ticket_boxes(company_id, lower(address));
CREATE INDEX ON ticket_boxes(next_at) WHERE enabled;

CREATE TABLE ticket_rules (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, position integer NOT NULL DEFAULT 0, enabled boolean NOT NULL DEFAULT true,
  sources text[] NOT NULL DEFAULT '{}', words text[] NOT NULL DEFAULT '{}', conds jsonb NOT NULL DEFAULT '[]',
  kind_id bigint REFERENCES ticket_kinds ON DELETE SET NULL, team_id bigint REFERENCES ticket_teams ON DELETE SET NULL, assignee_id bigint REFERENCES users ON DELETE SET NULL,
  priority text NOT NULL DEFAULT '' CHECK (priority IN ('','low','normal','high','urgent')), tags text[] NOT NULL DEFAULT '{}', last boolean NOT NULL DEFAULT false, -- no rule after this one
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON ticket_rules(company_id, position);

CREATE TABLE ticket_setup (
  company_id bigint PRIMARY KEY REFERENCES companies ON DELETE CASCADE, prefix text NOT NULL DEFAULT '#', last_number bigint NOT NULL DEFAULT 0,
  sender text NOT NULL DEFAULT 'person' CHECK (sender IN ('person','company')), box_id bigint REFERENCES ticket_boxes ON DELETE SET NULL, above boolean NOT NULL DEFAULT false,
  confirm boolean NOT NULL DEFAULT true, confirm_text text NOT NULL DEFAULT '', solved boolean NOT NULL DEFAULT true, solved_text text NOT NULL DEFAULT '',
  rate boolean NOT NULL DEFAULT true, rate_text text NOT NULL DEFAULT '',
  after_answer text NOT NULL DEFAULT 'waiting' CHECK (after_answer IN ('open','waiting','resolved')),
  reopen_days integer NOT NULL DEFAULT 14, remind_days integer NOT NULL DEFAULT 0, remind_text text NOT NULL DEFAULT '', close_days integer NOT NULL DEFAULT 0,
  page boolean NOT NULL DEFAULT false, page_code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), page_title text NOT NULL DEFAULT '', page_intro text NOT NULL DEFAULT '', page_thanks text NOT NULL DEFAULT '', page_phone boolean NOT NULL DEFAULT false, page_files boolean NOT NULL DEFAULT true);

-- ── the ticket ──
ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_status_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_status_check CHECK (status IN ('open','waiting','hold','resolved'));
ALTER TABLE tickets
  ADD number bigint, ADD code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''),
  ADD source text NOT NULL DEFAULT 'person' CHECK (source IN ('person','email','page','chat','call','flow','ai','automation','api')),
  ADD kind_id bigint REFERENCES ticket_kinds ON DELETE SET NULL, ADD team_id bigint REFERENCES ticket_teams ON DELETE SET NULL,
  ADD box_id bigint REFERENCES ticket_boxes ON DELETE SET NULL, ADD conversation_id bigint REFERENCES conversations ON DELETE SET NULL,
  ADD email text NOT NULL DEFAULT '', ADD cc text[] NOT NULL DEFAULT '{}', ADD tags text[] NOT NULL DEFAULT '{}',
  ADD merged_into bigint REFERENCES tickets ON DELETE CASCADE, ADD follows bigint REFERENCES tickets ON DELETE SET NULL, ADD made_by bigint REFERENCES users ON DELETE SET NULL,
  ADD ready boolean NOT NULL DEFAULT false, -- sorted, given to somebody and confirmed
  ADD dirty boolean NOT NULL DEFAULT true, -- the worker must look at the times
  ADD look_at timestamptz, -- when the next target or step is due
  ADD target_id bigint REFERENCES ticket_targets ON DELETE SET NULL,
  ADD first_need boolean NOT NULL DEFAULT false, ADD first_at timestamptz, ADD first_due timestamptz,
  ADD asked_at timestamptz, ADD next_due timestamptz, -- the customer waits for the next answer since
  ADD worked integer NOT NULL DEFAULT 0, ADD clock_at timestamptz DEFAULT now(), ADD solve_due timestamptz, -- seconds used up to clock_at; no clock_at: it stands still
  ADD late text[] NOT NULL DEFAULT '{}', -- which targets were missed: first, next, solve
  ADD told jsonb NOT NULL DEFAULT '{}', ADD status_at timestamptz NOT NULL DEFAULT now(), ADD reopened integer NOT NULL DEFAULT 0, ADD reminded_at timestamptz,
  ADD last_at timestamptz NOT NULL DEFAULT now(), ADD last_in_at timestamptz, ADD unread boolean NOT NULL DEFAULT false,
  ADD rating smallint CHECK (rating BETWEEN 1 AND 5), ADD rating_text text NOT NULL DEFAULT '', ADD rated_at timestamptz;

UPDATE tickets t SET number=x.n,source=CASE WHEN t.call_id IS NULL THEN 'person' ELSE 'call' END,ready=true,dirty=false,told=CASE WHEN t.resolved_at IS NULL THEN '{}' ELSE jsonb_build_object('solved:'||floor(extract(epoch FROM t.resolved_at))::bigint,true) END,last_at=coalesce(t.updated_at,t.created_at),status_at=coalesce(t.resolved_at,t.updated_at,t.created_at),clock_at=CASE WHEN t.status='open' THEN t.created_at END
  FROM (SELECT id,row_number() OVER (PARTITION BY company_id ORDER BY id) AS n FROM tickets) x WHERE x.id=t.id;
INSERT INTO ticket_setup(company_id,last_number) SELECT c.id,(SELECT count(*) FROM tickets t WHERE t.company_id=c.id) FROM companies c;
ALTER TABLE tickets ALTER number SET NOT NULL;
CREATE UNIQUE INDEX ON tickets(company_id, number);
CREATE INDEX ON tickets(company_id, status, last_at DESC);
CREATE INDEX ON tickets(conversation_id) WHERE conversation_id IS NOT NULL;
CREATE INDEX ON tickets(company_id, lower(email)) WHERE email<>'';
CREATE INDEX ON tickets(id) WHERE dirty OR NOT ready;
CREATE INDEX ON tickets(look_at) WHERE look_at IS NOT NULL;
CREATE INDEX ON tickets(merged_into) WHERE merged_into IS NOT NULL;

CREATE TABLE ticket_items (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, ticket_id bigint NOT NULL REFERENCES tickets ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('in','out','note','event')), via text NOT NULL DEFAULT '' CHECK (via IN ('','email','page','person','api')),
  user_id bigint REFERENCES users ON DELETE SET NULL, who text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '', cc text[] NOT NULL DEFAULT '{}',
  body text NOT NULL DEFAULT '', quoted text NOT NULL DEFAULT '', files jsonb NOT NULL DEFAULT '[]', -- [{id, name, mime, size, token}]
  message_id text, data jsonb NOT NULL DEFAULT '{}', at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON ticket_items(ticket_id, id);
CREATE UNIQUE INDEX ON ticket_items(company_id, message_id) WHERE message_id IS NOT NULL;

ALTER TABLE emails ADD ticket_id bigint REFERENCES tickets ON DELETE SET NULL, ADD in_reply_to text NOT NULL DEFAULT '', ADD refs text[] NOT NULL DEFAULT '{}';
CREATE INDEX ON emails(ticket_id) WHERE ticket_id IS NOT NULL;
ALTER TABLE media_files ADD ticket_id bigint REFERENCES tickets ON DELETE CASCADE;
CREATE INDEX ON media_files(ticket_id) WHERE ticket_id IS NOT NULL;

-- Every way in gets the next number, also those that only write a line into tickets.
CREATE FUNCTION ticket_new() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.number IS NULL THEN
    INSERT INTO ticket_setup AS s(company_id,last_number) VALUES(NEW.company_id,1) ON CONFLICT(company_id) DO UPDATE SET last_number=s.last_number+1 RETURNING last_number INTO NEW.number;
  END IF;
  IF NEW.source='person' THEN NEW.made_by := coalesce(NEW.made_by,nullif(nullif(current_setting('app.user_id',true),''),'0')::bigint); END IF;
  NEW.first_need := NEW.source IN ('email','page','chat','ai','api') OR NEW.first_need; -- the customer wrote and waits
  IF NEW.status<>'open' THEN NEW.clock_at := NULL; END IF;
  IF NEW.status='resolved' THEN NEW.resolved_at := coalesce(NEW.resolved_at,now()); END IF;
  IF NEW.email='' AND NEW.contact_id IS NOT NULL THEN NEW.email := coalesce((SELECT k.email FROM contacts k WHERE k.id=NEW.contact_id),''); END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER ticket_new BEFORE INSERT ON tickets FOR EACH ROW EXECUTE FUNCTION ticket_new();

CREATE FUNCTION ticket_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.status IS DISTINCT FROM OLD.status THEN
    NEW.status_at := now(); NEW.reminded_at := NULL;
    IF NEW.status='resolved' THEN NEW.resolved_at := now(); NEW.asked_at := NULL; NEW.unread := false;
    ELSE
      NEW.resolved_at := NULL;
      IF OLD.status='resolved' THEN NEW.reopened := OLD.reopened+1; END IF;
    END IF;
    NEW.dirty := true;
  END IF;
  IF NEW.assignee_id IS DISTINCT FROM OLD.assignee_id AND NEW.team_id IS NULL AND NEW.assignee_id IS NOT NULL THEN
    NEW.team_id := (SELECT m.id FROM ticket_teams m WHERE m.company_id=NEW.company_id AND NEW.assignee_id=ANY(m.people) ORDER BY m.id LIMIT 1);
  END IF;
  IF NEW.team_id IS DISTINCT FROM OLD.team_id AND NEW.team_id IS NOT NULL AND NEW.assignee_id IS NOT DISTINCT FROM OLD.assignee_id AND NEW.assignee_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM ticket_teams m WHERE m.id=NEW.team_id AND NEW.assignee_id=ANY(m.people)) THEN
    NEW.assignee_id := NULL; -- it moved on to another team
  END IF;
  IF (NEW.assignee_id,NEW.priority,NEW.kind_id,NEW.team_id,NEW.contact_id,NEW.tags,NEW.custom,NEW.asked_at,NEW.first_at) IS DISTINCT FROM (OLD.assignee_id,OLD.priority,OLD.kind_id,OLD.team_id,OLD.contact_id,OLD.tags,OLD.custom,OLD.asked_at,OLD.first_at) THEN NEW.dirty := true; END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER ticket_changed BEFORE UPDATE ON tickets FOR EACH ROW EXECUTE FUNCTION ticket_changed();

-- What was changed, by whom.
CREATE FUNCTION ticket_log() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE d jsonb := '{}'; w text := coalesce(current_setting('app.ticket_why',true),'');
BEGIN
  IF current_setting('app.ticket_quiet',true)='1' THEN RETURN NULL; END IF;
  IF NEW.status<>OLD.status THEN d := d||jsonb_build_object('status',jsonb_build_array(OLD.status,NEW.status)); END IF;
  IF NEW.priority<>OLD.priority THEN d := d||jsonb_build_object('priority',jsonb_build_array(OLD.priority,NEW.priority)); END IF;
  IF NEW.subject<>OLD.subject THEN d := d||jsonb_build_object('subject',jsonb_build_array(OLD.subject,NEW.subject)); END IF;
  IF NEW.assignee_id IS DISTINCT FROM OLD.assignee_id THEN d := d||jsonb_build_object('person',jsonb_build_array((SELECT name FROM users WHERE id=OLD.assignee_id),(SELECT name FROM users WHERE id=NEW.assignee_id))); END IF;
  IF NEW.team_id IS DISTINCT FROM OLD.team_id THEN d := d||jsonb_build_object('team',jsonb_build_array((SELECT name FROM ticket_teams WHERE id=OLD.team_id),(SELECT name FROM ticket_teams WHERE id=NEW.team_id))); END IF;
  IF NEW.kind_id IS DISTINCT FROM OLD.kind_id THEN d := d||jsonb_build_object('kind',jsonb_build_array((SELECT name FROM ticket_kinds WHERE id=OLD.kind_id),(SELECT name FROM ticket_kinds WHERE id=NEW.kind_id))); END IF;
  IF d<>'{}' THEN
    INSERT INTO ticket_items(company_id,ticket_id,kind,user_id,body,data) VALUES(NEW.company_id,NEW.id,'event',(SELECT id FROM users WHERE id=nullif(current_setting('app.user_id',true),'')::bigint),w,d);
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER ticket_log AFTER UPDATE OF status, priority, subject, assignee_id, team_id, kind_id ON tickets FOR EACH ROW EXECUTE FUNCTION ticket_log();

-- A public answer of a person stops the clock, an email of the customer starts it.
CREATE FUNCTION ticket_said() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.kind='out' THEN
    UPDATE tickets SET first_at=coalesce(first_at,NEW.at),asked_at=NULL,last_at=NEW.at,unread=false,reminded_at=NULL,updated_at=now() WHERE id=NEW.ticket_id;
  ELSIF NEW.kind='in' THEN
    UPDATE tickets SET asked_at=CASE WHEN first_need AND first_at IS NULL THEN NULL ELSE coalesce(asked_at,NEW.at) END,last_at=NEW.at,last_in_at=NEW.at,unread=true,updated_at=now() WHERE id=NEW.ticket_id;
  ELSIF NEW.kind='note' THEN
    UPDATE tickets SET last_at=NEW.at,updated_at=now() WHERE id=NEW.ticket_id;
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER ticket_said AFTER INSERT ON ticket_items FOR EACH ROW EXECUTE FUNCTION ticket_said();

-- The same for a ticket that belongs to a chat.
CREATE FUNCTION ticket_chat() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.direction='out' THEN
    UPDATE tickets SET first_at=coalesce(first_at,now()),asked_at=NULL,last_at=now(),unread=false,reminded_at=NULL,updated_at=now() WHERE conversation_id=NEW.conversation_id AND status<>'resolved';
  ELSE
    UPDATE tickets SET asked_at=CASE WHEN first_need AND first_at IS NULL THEN NULL ELSE coalesce(asked_at,now()) END,last_at=now(),last_in_at=now(),unread=true,updated_at=now(),status=CASE WHEN status='waiting' THEN 'open' ELSE status END WHERE conversation_id=NEW.conversation_id AND status<>'resolved';
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER ticket_chat_in AFTER INSERT ON messages FOR EACH ROW WHEN (NEW.direction='in') EXECUTE FUNCTION ticket_chat();
CREATE TRIGGER ticket_chat_out AFTER INSERT ON messages FOR EACH ROW WHEN (NEW.direction='out' AND NEW.user_id IS NOT NULL) EXECUTE FUNCTION ticket_chat();
