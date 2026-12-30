-- Calls from a website: a visitor presses a button and talks to the team over the browser, without a phone and without a phone line.
CREATE TABLE web_lines (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, public_id text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,20), name text NOT NULL, enabled boolean NOT NULL DEFAULT true,
  domains text[] NOT NULL DEFAULT '{}', only_on text[] NOT NULL DEFAULT '{}', not_on text[] NOT NULL DEFAULT '{}', phones boolean NOT NULL DEFAULT true, button boolean NOT NULL DEFAULT true,
  title text NOT NULL DEFAULT '', welcome text NOT NULL DEFAULT 'Talk to us right here. You need no phone, and it costs you nothing.', away text NOT NULL DEFAULT 'We are closed at the moment. Leave your number, and we call you back.', notice text NOT NULL DEFAULT '',
  accent text NOT NULL DEFAULT '' CHECK (accent='' OR accent ~ '^#[0-9a-f]{6}$'), look text NOT NULL DEFAULT 'auto' CHECK (look IN ('auto','light','dark')), side text NOT NULL DEFAULT 'right' CHECK (side IN ('right','left')), label text NOT NULL DEFAULT 'Call us',
  gap_side int NOT NULL DEFAULT 20 CHECK (gap_side BETWEEN 0 AND 200), gap_bottom int NOT NULL DEFAULT 20 CHECK (gap_bottom BETWEEN 0 AND 300),
  ask text[] NOT NULL DEFAULT '{name}' CHECK (ask <@ '{name,phone,email}'::text[]), must text[] NOT NULL DEFAULT '{name}' CHECK (must <@ ask), topics jsonb NOT NULL DEFAULT '[]',
  dest_type text CHECK (dest_type IN ('flow','queue','extension','group','room','ai')), dest_id bigint, schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, closed text NOT NULL DEFAULT 'callback' CHECK (closed IN ('callback','message','hide')),
  max_calls int NOT NULL DEFAULT 5 CHECK (max_calls BETWEEN 1 AND 500), max_minutes int NOT NULL DEFAULT 60 CHECK (max_minutes BETWEEN 1 AND 600), rate boolean NOT NULL DEFAULT true, call_back text NOT NULL DEFAULT 'person' CHECK (call_back IN ('person','queue')),
  chat_id bigint REFERENCES web_chats(id) ON DELETE SET NULL, account boolean NOT NULL DEFAULT false,
  secret_enc text NOT NULL DEFAULT '', seen_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON web_lines(company_id);
CREATE UNIQUE INDEX ON web_lines(chat_id) WHERE chat_id IS NOT NULL;
COMMENT ON COLUMN web_lines.topics IS 'What the visitor chooses from: [{"name":"Delivery","queue_id":3}]. Without a queue the call goes where all calls go';
COMMENT ON COLUMN web_lines.chat_id IS 'The website chat that shows a call button too';
COMMENT ON COLUMN web_lines.account IS 'The customer account shows a call button for this one';
COMMENT ON COLUMN web_lines.call_back IS 'Who calls back: a person from the list, or the queue by itself (only numbers of the own country, because anybody can type a number here)';
COMMENT ON COLUMN web_lines.notice IS 'Shown before the call, for example that calls are recorded';

-- One row for each time somebody pressed the button. The sign-in for the phone system belongs to this one call and ends with it.
CREATE TABLE web_calls (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, line_id bigint REFERENCES web_lines(id) ON DELETE SET NULL, call_id bigint UNIQUE REFERENCES calls(id) ON DELETE SET NULL, key_hash bytea NOT NULL,
  name text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', topic text NOT NULL DEFAULT '', queue_id bigint REFERENCES queues(id) ON DELETE SET NULL, page text NOT NULL DEFAULT '', page_title text NOT NULL DEFAULT '',
  proved text NOT NULL DEFAULT '', phone_ok boolean NOT NULL DEFAULT false, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, device text NOT NULL DEFAULT '', browser text NOT NULL DEFAULT '', ip text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(), open boolean NOT NULL DEFAULT true
);
CREATE INDEX ON web_calls(company_id, created_at);
CREATE INDEX ON web_calls(line_id);
CREATE INDEX ON web_calls(contact_id);
CREATE INDEX ON web_calls(conversation_id);
CREATE INDEX ON web_calls(created_at) WHERE open;
COMMENT ON COLUMN web_calls.proved IS 'How we know who it is: signature, account or chat. Empty: only what the visitor typed';
COMMENT ON COLUMN web_calls.phone_ok IS 'The phone number is proved too, so flows and the AI may use it like a caller number';
COMMENT ON COLUMN web_calls.open IS 'The phone system still has a sign-in for this call';

ALTER TABLE calls DROP CONSTRAINT calls_via_check, ADD CONSTRAINT calls_via_check CHECK (via IN ('phone','whatsapp','web'));
