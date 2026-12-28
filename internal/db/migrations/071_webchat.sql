-- Two more ways into the Inbox: the chat window on a website, and SMS.
DO $$ DECLARE n text; BEGIN
  FOR n IN SELECT conname FROM pg_constraint WHERE conrelid='meta_accounts'::regclass AND contype='c' AND pg_get_constraintdef(oid) LIKE '%channel%' LOOP EXECUTE format('ALTER TABLE meta_accounts DROP CONSTRAINT %I', n); END LOOP;
END $$;
ALTER TABLE meta_accounts ADD CONSTRAINT meta_accounts_channel CHECK (channel IN ('whatsapp','facebook','instagram','ads','phone','web','sms'));
CREATE UNIQUE INDEX meta_accounts_sms ON meta_accounts(company_id) WHERE channel='sms';

CREATE TABLE web_chats (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint UNIQUE REFERENCES meta_accounts(id) ON DELETE CASCADE,
  public_id text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,20), name text NOT NULL, enabled boolean NOT NULL DEFAULT true, domains text[] NOT NULL DEFAULT '{}',
  title text NOT NULL DEFAULT '', welcome text NOT NULL DEFAULT 'Hello! How can we help you?', away text NOT NULL DEFAULT 'We are not here at the moment. Leave your message and your email address, and we answer you.',
  accent text NOT NULL DEFAULT '' CHECK (accent='' OR accent ~ '^#[0-9a-f]{6}$'), look text NOT NULL DEFAULT 'auto' CHECK (look IN ('auto','light','dark')), side text NOT NULL DEFAULT 'right' CHECK (side IN ('right','left')),
  label text NOT NULL DEFAULT '', gap_side int NOT NULL DEFAULT 20 CHECK (gap_side BETWEEN 0 AND 200), gap_bottom int NOT NULL DEFAULT 20 CHECK (gap_bottom BETWEEN 0 AND 300), phones boolean NOT NULL DEFAULT true,
  lang text NOT NULL DEFAULT 'auto' CHECK (lang IN ('auto','en','ur','ar','es','fr')), words jsonb NOT NULL DEFAULT '{}',
  ask text NOT NULL DEFAULT 'away' CHECK (ask IN ('no','away','may','must')), ask_fields text[] NOT NULL DEFAULT '{name,email}' CHECK (ask_fields <@ '{name,email,phone}'::text[]),
  schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, closed text NOT NULL DEFAULT 'message' CHECK (closed IN ('message','hide')),
  only_on text[] NOT NULL DEFAULT '{}', not_on text[] NOT NULL DEFAULT '{}', files boolean NOT NULL DEFAULT true, names text NOT NULL DEFAULT 'first' CHECK (names IN ('first','full','team')),
  mail_unread boolean NOT NULL DEFAULT true, mail_minutes int NOT NULL DEFAULT 5 CHECK (mail_minutes BETWEEN 1 AND 1440), secret_enc text NOT NULL DEFAULT '', link_text text NOT NULL DEFAULT '', link_url text NOT NULL DEFAULT '',
  seen_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON web_chats(company_id);
COMMENT ON COLUMN web_chats.seen_at IS 'When a page last loaded this chat';

-- Somebody who wrote. Who only looks at the page is not kept.
CREATE TABLE web_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, chat_id bigint NOT NULL REFERENCES web_chats(id) ON DELETE CASCADE, nonce text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-',''),
  conversation_id bigint UNIQUE REFERENCES conversations(id) ON DELETE CASCADE, name text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', signed text NOT NULL DEFAULT '', visitor text NOT NULL DEFAULT '',
  first_page text NOT NULL DEFAULT '', page text NOT NULL DEFAULT '', page_title text NOT NULL DEFAULT '', pages jsonb NOT NULL DEFAULT '[]', came_from text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT '', zone text NOT NULL DEFAULT '', device text NOT NULL DEFAULT '', browser text NOT NULL DEFAULT '',
  first_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), seen_message bigint NOT NULL DEFAULT 0, mailed_message bigint NOT NULL DEFAULT 0, mails int NOT NULL DEFAULT 0, mailed_on date, invite_id bigint
);
COMMENT ON COLUMN web_people.signed IS 'Who this is, as the website proved with its secret: a customer number, an email address or a phone number';
CREATE UNIQUE INDEX ON web_people(chat_id,signed) WHERE signed<>'';
CREATE INDEX ON web_people(company_id);
CREATE INDEX ON web_people(last_at) WHERE email<>'';

-- What the chat says first on some pages.
CREATE TABLE web_invites (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0, chat_ids int[] NOT NULL DEFAULT '{}',
  text text NOT NULL, buttons text[] NOT NULL DEFAULT '{}', pages text[] NOT NULL DEFAULT '{}', not_pages text[] NOT NULL DEFAULT '{}', seconds int NOT NULL DEFAULT 15 CHECK (seconds BETWEEN 0 AND 3600), scroll int NOT NULL DEFAULT 0 CHECK (scroll BETWEEN 0 AND 100),
  people text NOT NULL DEFAULT 'all' CHECK (people IN ('all','new','back')), device text NOT NULL DEFAULT 'all' CHECK (device IN ('all','computer','phone')), rest_days int NOT NULL DEFAULT 1 CHECK (rest_days BETWEEN 0 AND 365), only_open boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON web_invites(company_id);
CREATE TABLE web_invite_days (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, invite_id bigint NOT NULL REFERENCES web_invites(id) ON DELETE CASCADE, day date NOT NULL, shown int NOT NULL DEFAULT 0, opened int NOT NULL DEFAULT 0, answered int NOT NULL DEFAULT 0, PRIMARY KEY (invite_id,day)
);

-- What a message carries besides its text, on channels that we serve ourselves: buttons with their meaning, and cards.
CREATE TABLE chat_sent (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, external_id text NOT NULL, wire jsonb NOT NULL, at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (company_id,external_id));
UPDATE roles SET permissions=array_append(permissions,'webchat.edit') WHERE 'meta.edit'=ANY(permissions) AND NOT 'webchat.edit'=ANY(permissions);
CREATE FUNCTION forget_sent() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN DELETE FROM chat_sent c USING old_rows o WHERE c.company_id=o.company_id AND c.external_id=o.external_id; RETURN NULL; END $$;
CREATE TRIGGER sent_goes AFTER DELETE ON messages REFERENCING OLD TABLE AS old_rows FOR EACH STATEMENT EXECUTE FUNCTION forget_sent();
