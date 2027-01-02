-- LINE and Viber are ways into the Inbox like Telegram, and RCS makes a richer message out of an SMS.
ALTER TABLE meta_accounts DROP CONSTRAINT meta_accounts_channel, ADD CONSTRAINT meta_accounts_channel CHECK (channel IN ('whatsapp','facebook','instagram','ads','phone','web','sms','telegram','line','viber','own'));
CREATE UNIQUE INDEX meta_accounts_line_viber ON meta_accounts(channel,external_id) WHERE channel IN ('line','viber');
ALTER TABLE chat_apps DROP CONSTRAINT chat_apps_kind_check, ADD CONSTRAINT chat_apps_kind_check CHECK (kind IN ('telegram','line','viber','own')),
  ADD COLUMN secret_enc text NOT NULL DEFAULT '', ADD COLUMN sender text NOT NULL DEFAULT '', ADD COLUMN most int NOT NULL DEFAULT 0, ADD COLUMN used int NOT NULL DEFAULT 0;
COMMENT ON COLUMN chat_apps.secret_enc IS 'LINE signs what it sends with this secret';
COMMENT ON COLUMN chat_apps.most IS 'LINE: messages that the plan of the account has in a month, 0 without a limit';
ALTER TABLE chat_app_people ADD COLUMN reply_token text NOT NULL DEFAULT '', ADD COLUMN reply_until timestamptz;
COMMENT ON COLUMN chat_app_people.reply_token IS 'LINE: an answer with this token costs nothing. It works once and for less than a minute';

-- Who sends RCS for a company: an agent at Google, or the request of another service.
CREATE TABLE rcs_senders (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT true, main boolean NOT NULL DEFAULT false,
  kind text NOT NULL DEFAULT 'google' CHECK (kind IN ('google','other')), agent text NOT NULL DEFAULT '', region text NOT NULL DEFAULT 'asia' CHECK (region IN ('asia','europe','us')), credentials_enc text NOT NULL DEFAULT '', recipe jsonb NOT NULL DEFAULT '{}',
  use text NOT NULL DEFAULT 'all' CHECK (use IN ('all','rich')), wait_min int NOT NULL DEFAULT 10 CHECK (wait_min BETWEEN 0 AND 1440), hook text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), client_token text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-',''),
  last_error text NOT NULL DEFAULT '', last_at timestamptz, seen_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON rcs_senders(company_id);
COMMENT ON COLUMN rcs_senders.use IS 'all: every text goes as RCS where the phone can show it. rich: only texts with a picture or buttons';
COMMENT ON COLUMN rcs_senders.wait_min IS 'So long a message may wait for the phone before it goes out as SMS. 0: never';

-- Which phones can show RCS. Asked again after some days.
CREATE TABLE rcs_phones (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, phone text NOT NULL, can boolean NOT NULL, checked_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (company_id,phone)
);

ALTER TABLE sms ADD COLUMN way text NOT NULL DEFAULT 'sms' CHECK (way IN ('sms','rcs')), ADD COLUMN rich jsonb, ADD COLUMN rcs_id bigint REFERENCES rcs_senders(id) ON DELETE SET NULL, ADD COLUMN read_at timestamptz, ADD COLUMN fell text NOT NULL DEFAULT '';
CREATE INDEX sms_rcs_wait ON sms(sent_at) WHERE way='rcs' AND status='sent' AND direction='out';
CREATE INDEX sms_rcs_ext ON sms(external_id) WHERE way='rcs';
COMMENT ON COLUMN sms.rich IS 'Picture, title and buttons for phones that can show them';
COMMENT ON COLUMN sms.fell IS 'Why it went out as SMS although it was meant as RCS';
