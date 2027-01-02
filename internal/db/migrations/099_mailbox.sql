-- The own mailbox of a colleague, in both directions: answers of customers stand with the customer.

-- ── signing in to a mailbox with Google or Microsoft, which take no passwords of programs anymore ──
ALTER TABLE signin_ways ADD COLUMN mailboxes boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN signin_ways.mailboxes IS 'People may connect their mailbox with it too';
ALTER TABLE signin_states ADD COLUMN mail_for text NOT NULL DEFAULT '';
COMMENT ON COLUMN signin_states.mail_for IS 'me: the own mailbox, server: a mail server of the company, box: a support mailbox';
CREATE TABLE mail_tokens (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint REFERENCES companies ON DELETE CASCADE, way_id bigint NOT NULL REFERENCES signin_ways ON DELETE CASCADE, user_id bigint REFERENCES users ON DELETE SET NULL,
  address text NOT NULL, token_enc text NOT NULL, last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), used_at timestamptz);
CREATE INDEX ON mail_tokens(company_id);
ALTER TABLE mail_accounts ADD COLUMN token_id bigint REFERENCES mail_tokens ON DELETE SET NULL;
ALTER TABLE ticket_boxes ADD COLUMN token_id bigint REFERENCES mail_tokens ON DELETE SET NULL;

-- ── reading ──
ALTER TABLE mail_accounts
  ADD COLUMN in_on boolean NOT NULL DEFAULT false, ADD COLUMN in_host text NOT NULL DEFAULT '', ADD COLUMN in_port int NOT NULL DEFAULT 993, ADD COLUMN in_security text NOT NULL DEFAULT 'tls' CHECK (in_security IN ('tls','starttls','none')),
  ADD COLUMN in_sent boolean NOT NULL DEFAULT true, ADD COLUMN in_back int NOT NULL DEFAULT 30 CHECK (in_back BETWEEN 0 AND 365), ADD COLUMN in_share boolean NOT NULL DEFAULT true, ADD COLUMN in_ignore text[] NOT NULL DEFAULT '{}',
  ADD COLUMN in_state jsonb NOT NULL DEFAULT '{}', ADD COLUMN in_tries int NOT NULL DEFAULT 0, ADD COLUMN in_at timestamptz, ADD COLUMN in_next timestamptz NOT NULL DEFAULT now(), ADD COLUMN in_error text NOT NULL DEFAULT '';
COMMENT ON COLUMN mail_accounts.in_back IS 'How many days of old emails with known contacts come along at the start';
COMMENT ON COLUMN mail_accounts.in_share IS 'Colleagues who may see the contact may read these emails too';
COMMENT ON COLUMN mail_accounts.in_state IS 'For each folder: validity, next, fresh (emails below this number are old ones)';
CREATE INDEX ON mail_accounts(in_next) WHERE in_on;

CREATE TABLE mail_in (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
  contact_id bigint NOT NULL REFERENCES contacts ON DELETE CASCADE, email_id bigint REFERENCES emails ON DELETE SET NULL, dir text NOT NULL DEFAULT 'in' CHECK (dir IN ('in','out')),
  message_id text NOT NULL, refs text[] NOT NULL DEFAULT '{}', who text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '', to_list text[] NOT NULL DEFAULT '{}', cc text[] NOT NULL DEFAULT '{}',
  subject text NOT NULL DEFAULT '', body text NOT NULL DEFAULT '', quoted text NOT NULL DEFAULT '', files jsonb NOT NULL DEFAULT '[]', auto text NOT NULL DEFAULT '', shared boolean NOT NULL DEFAULT true,
  seen_at timestamptz, at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (user_id, message_id));
COMMENT ON TABLE mail_in IS 'Emails from the own mailboxes of colleagues that belong to a contact; dir out: sent from another program';
CREATE INDEX ON mail_in(contact_id, at DESC);
CREATE INDEX ON mail_in(company_id, at DESC);
CREATE INDEX ON mail_in(user_id) WHERE seen_at IS NULL;

ALTER TABLE emails ADD COLUMN answered_at timestamptz, ADD COLUMN task_id bigint REFERENCES tasks ON DELETE SET NULL;
COMMENT ON COLUMN emails.task_id IS 'The reminder for when nobody answers';
CREATE INDEX ON emails(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX ON emails(company_id, message_id) WHERE message_id<>'';
-- A file of an email goes when the email goes.
ALTER TABLE media_files ADD COLUMN mail_id bigint REFERENCES mail_in ON DELETE CASCADE;
CREATE INDEX ON media_files(mail_id) WHERE mail_id IS NOT NULL;

-- A right to a mailbox goes with the mailbox, whichever way that goes, and when another one takes its place.
CREATE FUNCTION mail_token_gone() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF TG_OP='DELETE' OR NEW.token_id IS DISTINCT FROM OLD.token_id THEN DELETE FROM mail_tokens WHERE id=OLD.token_id; END IF; RETURN NULL; END $$;
CREATE TRIGGER mail_token_gone AFTER DELETE OR UPDATE OF token_id ON mail_accounts FOR EACH ROW WHEN (OLD.token_id IS NOT NULL) EXECUTE FUNCTION mail_token_gone();
CREATE TRIGGER mail_token_gone AFTER DELETE OR UPDATE OF token_id ON ticket_boxes FOR EACH ROW WHEN (OLD.token_id IS NOT NULL) EXECUTE FUNCTION mail_token_gone();

-- The name of the service for the panel. Companies cannot read the rights themselves.
CREATE FUNCTION mail_way(token bigint) RETURNS text LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$ SELECT w.name FROM mail_tokens k JOIN signin_ways w ON w.id=k.way_id WHERE k.id=token $$;
