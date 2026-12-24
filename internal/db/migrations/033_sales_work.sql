-- ── sharing out new leads ──
CREATE TABLE lead_rules (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, position integer NOT NULL DEFAULT 0, enabled boolean NOT NULL DEFAULT true,
  sources text[] NOT NULL DEFAULT '{}', -- empty: every way in, but not files that people import
  conds jsonb NOT NULL DEFAULT '[]', people jsonb NOT NULL DEFAULT '[]', -- [{user_id, weight}]
  how text NOT NULL DEFAULT 'turns' CHECK (how IN ('turns','free')), turn jsonb NOT NULL DEFAULT '{}',
  present boolean NOT NULL DEFAULT false, max_open integer NOT NULL DEFAULT 0,
  minutes integer NOT NULL DEFAULT 0, late text NOT NULL DEFAULT 'next' CHECK (late IN ('next','tell')), tell_user_id bigint REFERENCES users ON DELETE SET NULL,
  schedule_id bigint REFERENCES schedules ON DELETE SET NULL, task boolean NOT NULL DEFAULT true, email boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON lead_rules(company_id, position);

-- Contacts without an owner that wait for a rule. The worker empties it.
CREATE TABLE lead_waiting (
  contact_id bigint PRIMARY KEY REFERENCES contacts ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  rule_id bigint REFERENCES lead_rules ON DELETE CASCADE, -- chosen by hand
  created_at timestamptz NOT NULL DEFAULT now(), next_at timestamptz NOT NULL DEFAULT now(), held boolean NOT NULL DEFAULT false);
CREATE INDEX ON lead_waiting(next_at);
CREATE INDEX ON lead_waiting(company_id);

-- Who got a lead, when, and when somebody first got in touch.
CREATE TABLE lead_log (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  contact_id bigint NOT NULL REFERENCES contacts ON DELETE CASCADE, rule_id bigint REFERENCES lead_rules ON DELETE SET NULL, user_id bigint REFERENCES users ON DELETE SET NULL,
  why text NOT NULL CHECK (why IN ('rule','late','hand')), at timestamptz NOT NULL DEFAULT now(), due_at timestamptz, touched_at timestamptz, late_at timestamptz, ended_at timestamptz);
CREATE INDEX ON lead_log(contact_id, id);
CREATE INDEX ON lead_log(company_id, at);
CREATE INDEX ON lead_log(at) WHERE touched_at IS NULL AND ended_at IS NULL;

CREATE FUNCTION lead_new() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.owner_id IS NULL AND EXISTS (SELECT 1 FROM lead_rules r WHERE r.company_id=NEW.company_id AND r.enabled) THEN
    INSERT INTO lead_waiting(contact_id,company_id) VALUES(NEW.id,NEW.company_id) ON CONFLICT DO NOTHING;
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER lead_new AFTER INSERT ON contacts FOR EACH ROW EXECUTE FUNCTION lead_new();

CREATE FUNCTION lead_moved() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.owner_id IS DISTINCT FROM OLD.owner_id THEN
    UPDATE lead_log SET ended_at=now() WHERE contact_id=NEW.id AND ended_at IS NULL;
    IF NEW.owner_id IS NOT NULL THEN
      DELETE FROM lead_waiting WHERE contact_id=NEW.id;
      INSERT INTO lead_log(company_id,contact_id,user_id,why,rule_id,due_at) VALUES(NEW.company_id,NEW.id,NEW.owner_id,coalesce(nullif(current_setting('app.lead_why',true),''),'hand'),nullif(current_setting('app.lead_rule',true),'')::bigint,nullif(current_setting('app.lead_due',true),'')::timestamptz);
    END IF;
  ELSIF NEW.status IS DISTINCT FROM OLD.status AND NEW.status<>'new' AND nullif(current_setting('app.user_id',true),'') IS NOT NULL THEN
    UPDATE lead_log SET touched_at=now() WHERE contact_id=NEW.id AND touched_at IS NULL AND ended_at IS NULL; -- somebody of the team worked on it outside of the panel
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER lead_moved AFTER UPDATE OF owner_id, status ON contacts FOR EACH ROW EXECUTE FUNCTION lead_moved();

-- ── emails that people write ──
CREATE TABLE email_texts (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, subject text NOT NULL, body text NOT NULL, user_id bigint REFERENCES users ON DELETE CASCADE, -- empty: for everybody
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON email_texts(company_id);
CREATE UNIQUE INDEX mail_accounts_user ON mail_accounts(user_id) WHERE user_id IS NOT NULL;
ALTER TABLE emails ADD COLUMN cc text[] NOT NULL DEFAULT '{}', ADD COLUMN from_name text NOT NULL DEFAULT '', ADD COLUMN reply_to text NOT NULL DEFAULT '', ADD COLUMN by_user_id bigint REFERENCES users ON DELETE SET NULL, ADD COLUMN deal_id bigint REFERENCES deals ON DELETE SET NULL;
CREATE INDEX ON emails(contact_id) WHERE contact_id IS NOT NULL;
-- People who do not want automatic emails any more.
ALTER TABLE contacts ADD COLUMN email_off_at timestamptz;

-- ── calendar ──
CREATE TABLE booking_pages (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, code text NOT NULL UNIQUE, intro text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true,
  people bigint[] NOT NULL DEFAULT '{}', how text NOT NULL DEFAULT 'turns' CHECK (how IN ('turns','guest')),
  minutes integer NOT NULL DEFAULT 30, step integer NOT NULL DEFAULT 30, before_min integer NOT NULL DEFAULT 0, after_min integer NOT NULL DEFAULT 0,
  notice_min integer NOT NULL DEFAULT 120, days integer NOT NULL DEFAULT 30, day_max integer NOT NULL DEFAULT 0, schedule_id bigint REFERENCES schedules ON DELETE SET NULL,
  place text NOT NULL DEFAULT 'phone' CHECK (place IN ('phone','video','visit','whatsapp')), place_text text NOT NULL DEFAULT '',
  need_phone boolean NOT NULL DEFAULT true, need_email boolean NOT NULL DEFAULT true, questions jsonb NOT NULL DEFAULT '[]', -- [{name, need}]
  remind integer[] NOT NULL DEFAULT '{1440,60}', change_min integer NOT NULL DEFAULT 120, thanks text NOT NULL DEFAULT '', redirect_url text NOT NULL DEFAULT '', tag text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON booking_pages(company_id);

CREATE TABLE meetings (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  title text NOT NULL, kind text NOT NULL DEFAULT 'phone' CHECK (kind IN ('phone','video','visit','whatsapp','busy')), starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL CHECK (ends_at>starts_at),
  user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE, others bigint[] NOT NULL DEFAULT '{}',
  contact_id bigint REFERENCES contacts ON DELETE SET NULL, deal_id bigint REFERENCES deals ON DELETE SET NULL, place text NOT NULL DEFAULT '', notes text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'planned' CHECK (status IN ('planned','held','missed','cancelled')), page_id bigint REFERENCES booking_pages ON DELETE SET NULL, chat_order_id bigint REFERENCES chat_orders ON DELETE SET NULL,
  guest jsonb NOT NULL DEFAULT '{}', -- {name, email, phone, zone, answers:[[question, answer]]}
  code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''), told integer[] NOT NULL DEFAULT '{}', seq integer NOT NULL DEFAULT 0, invite boolean NOT NULL DEFAULT false,
  created_by bigint REFERENCES users ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON meetings(company_id, starts_at);
CREATE INDEX ON meetings(user_id, starts_at);
CREATE INDEX ON meetings(contact_id);
CREATE INDEX ON meetings(starts_at) WHERE status='planned';

-- The calendar that somebody keeps elsewhere, read by its secret address.
CREATE TABLE calendar_links (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
  name text NOT NULL, url_enc text NOT NULL, checked_at timestamptz, next_at timestamptz NOT NULL DEFAULT now(), last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON calendar_links(user_id);
CREATE TABLE busy_times (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, link_id bigint NOT NULL REFERENCES calendar_links ON DELETE CASCADE,
  user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE, starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL, title text NOT NULL DEFAULT '');
CREATE INDEX ON busy_times(user_id, starts_at);
CREATE INDEX ON busy_times(link_id);
-- The task that a rule made with a lead. It moves on with the lead and is done with the first call or message.
ALTER TABLE tasks ADD COLUMN lead_rule_id bigint REFERENCES lead_rules ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN calendar_key text NOT NULL DEFAULT ''; -- part of the address of the own calendar
