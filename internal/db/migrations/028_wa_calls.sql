-- WhatsApp calls. A WhatsApp number becomes a line of its own, next to the trunks: calls arrive over SIP from Meta and go to the same flows and queues.
ALTER TABLE trunks ADD COLUMN kind text NOT NULL DEFAULT 'sip' CHECK (kind IN ('sip','whatsapp'));
CREATE TABLE wa_lines (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL UNIQUE REFERENCES meta_accounts(id) ON DELETE CASCADE,
  trunk_id bigint REFERENCES trunks(id) ON DELETE SET NULL, number text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT false,
  dest_type text NOT NULL DEFAULT '' CHECK (dest_type IN ('','flow','queue','extension','group')), dest_id bigint, max_channels int NOT NULL DEFAULT 10 CHECK (max_channels BETWEEN 1 AND 1000),
  show_button boolean NOT NULL DEFAULT true, countries text[] NOT NULL DEFAULT '{}', schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, ask_back boolean NOT NULL DEFAULT true,
  voicemail boolean NOT NULL DEFAULT false, voicemail_text text NOT NULL DEFAULT 'STANDARD' CHECK (voicemail_text IN ('STANDARD','REGRET','BUSY')), voicemail_lang text NOT NULL DEFAULT 'en', voicemail_secs int NOT NULL DEFAULT 25 CHECK (voicemail_secs BETWEEN 0 AND 30),
  missed_text text NOT NULL DEFAULT '', permission_template_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL, per_minute numeric(12,6) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '',
  state text NOT NULL DEFAULT 'off' CHECK (state IN ('off','on','problem')), problem text NOT NULL DEFAULT '', synced_at timestamptz, meta jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX wa_lines_number ON wa_lines(number) WHERE enabled AND number<>''; -- one number rings in one company only
CREATE INDEX ON wa_lines(company_id);
CREATE INDEX ON wa_lines(trunk_id);
-- Who allows us to call them. Only the customer decides this, in WhatsApp.
CREATE TABLE wa_permissions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, peer text NOT NULL,
  status text NOT NULL DEFAULT 'none' CHECK (status IN ('none','asked','temporary','permanent','refused')), until timestamptz, asked_at timestamptz, asked_by bigint REFERENCES users(id) ON DELETE SET NULL, asks int NOT NULL DEFAULT 0,
  answered_at timestamptz, source text NOT NULL DEFAULT '', unanswered int NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE (account_id, peer)
);
CREATE INDEX ON wa_permissions(company_id, updated_at DESC);
ALTER TABLE calls ADD COLUMN via text NOT NULL DEFAULT 'phone' CHECK (via IN ('phone','whatsapp')), ADD COLUMN wacid text, ADD COLUMN conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, ADD COLUMN wa_ref text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX calls_wacid ON calls(company_id, wacid) WHERE wacid IS NOT NULL;
CREATE INDEX calls_whatsapp ON calls(company_id, started_at DESC) WHERE via='whatsapp';
-- A link can open a chat or start a call.
ALTER TABLE short_links ADD COLUMN opens text NOT NULL DEFAULT 'chat' CHECK (opens IN ('chat','call')), ADD COLUMN calls int NOT NULL DEFAULT 0;
-- The certificate of the encrypted phone line. Meta calls over TLS only and checks it.
CREATE TABLE sip_tls (
  id int PRIMARY KEY DEFAULT 1 CHECK (id=1), domain text NOT NULL DEFAULT '', mode text NOT NULL DEFAULT 'auto' CHECK (mode IN ('auto','own')), cert text NOT NULL DEFAULT '', key_enc text NOT NULL DEFAULT '',
  names text[] NOT NULL DEFAULT '{}', issuer text NOT NULL DEFAULT '', not_after timestamptz, fingerprint text NOT NULL DEFAULT '', problem text NOT NULL DEFAULT '', loaded_at timestamptz, checked_at timestamptz, updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO sip_tls(id) VALUES(1);
-- Meta signs in with the number of the business. The endpoint of a WhatsApp line has that name.
UPDATE ast_config_static SET var_val='ip,username,auth_username' WHERE filename='pjsip.conf' AND category='global' AND var_name='endpoint_identifier_order' AND var_val='ip,username';
