-- ───────────── platform ─────────────
CREATE TABLE plans (
  id bigserial PRIMARY KEY, name text NOT NULL UNIQUE, price_month numeric(12,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT 'USD',
  max_users int NOT NULL DEFAULT 10, max_channels int NOT NULL DEFAULT 10, modules text[] NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE companies (
  id bigserial PRIMARY KEY, name text NOT NULL, slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z][a-z0-9]{1,19}$'),
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('trial','active','suspended')),
  plan_id bigint REFERENCES plans(id), modules text[] NOT NULL DEFAULT '{}',
  max_users int NOT NULL DEFAULT 10, max_channels int NOT NULL DEFAULT 10,
  timezone text NOT NULL DEFAULT 'UTC', country_code text NOT NULL DEFAULT '', settings jsonb NOT NULL DEFAULT '{}',
  trial_ends_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE roles (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  name text NOT NULL, description text NOT NULL DEFAULT '', permissions text[] NOT NULL DEFAULT '{}',
  sidebar jsonb NOT NULL DEFAULT '{"order":[],"hidden":[]}', is_system boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (company_id, name)
);
CREATE TABLE users (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, role_id bigint REFERENCES roles(id),
  name text NOT NULL, email text NOT NULL, password_hash text NOT NULL DEFAULT '', is_super boolean NOT NULL DEFAULT false,
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')), must_change_password boolean NOT NULL DEFAULT false,
  totp_secret text, totp_enabled boolean NOT NULL DEFAULT false, totp_last_step bigint NOT NULL DEFAULT 0,
  failed_logins int NOT NULL DEFAULT 0, locked_until timestamptz, last_login_at timestamptz,
  prefs jsonb NOT NULL DEFAULT '{}', skills jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (is_super = (company_id IS NULL))
);
CREATE UNIQUE INDEX users_email ON users(lower(email));
CREATE TABLE sessions (
  id bigserial PRIMARY KEY, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, family uuid NOT NULL, token_hash bytea NOT NULL UNIQUE,
  expires_at timestamptz NOT NULL, used_at timestamptz, revoked_at timestamptz, ip text, user_agent text, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON sessions(family);
CREATE TABLE audit_logs (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, user_id bigint, user_name text NOT NULL DEFAULT '',
  action text NOT NULL, entity text NOT NULL DEFAULT '', entity_id text NOT NULL DEFAULT '', detail jsonb NOT NULL DEFAULT '{}', ip text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON audit_logs(company_id, created_at DESC);
CREATE TABLE api_keys (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL,
  prefix text NOT NULL DEFAULT '', key_hash bytea UNIQUE, scopes text[] NOT NULL DEFAULT '{}', allowed_origins text[] NOT NULL DEFAULT '{}',
  last_used_at timestamptz, revoked_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);

-- ───────────── CRM ─────────────
CREATE TABLE contacts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  name text NOT NULL, phone text NOT NULL DEFAULT '', phone_norm text NOT NULL DEFAULT '', alt_phone text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '',
  organization text NOT NULL DEFAULT '', job_title text NOT NULL DEFAULT '', city text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'new', source text NOT NULL DEFAULT 'manual', owner_id bigint REFERENCES users(id) ON DELETE SET NULL,
  tags text[] NOT NULL DEFAULT '{}', custom jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON contacts(company_id, phone_norm);
CREATE INDEX ON contacts(company_id, created_at DESC);
CREATE TABLE stages (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  name text NOT NULL, position int NOT NULL DEFAULT 0, kind text NOT NULL DEFAULT 'open' CHECK (kind IN ('open','won','lost')), color text NOT NULL DEFAULT '#6b7f7a'
);
CREATE TABLE deals (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  title text NOT NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, stage_id bigint NOT NULL REFERENCES stages(id),
  amount numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT 'USD', owner_id bigint REFERENCES users(id) ON DELETE SET NULL,
  expected_close date, position double precision NOT NULL DEFAULT 0, notes text NOT NULL DEFAULT '', closed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON deals(company_id, stage_id, position);
CREATE TABLE tasks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  title text NOT NULL, kind text NOT NULL DEFAULT 'call', due_at timestamptz, done_at timestamptz, contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE,
  assignee_id bigint REFERENCES users(id) ON DELETE SET NULL, notes text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE tickets (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  subject text NOT NULL, body text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'open', priority text NOT NULL DEFAULT 'normal',
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, assignee_id bigint REFERENCES users(id) ON DELETE SET NULL, call_id bigint,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), resolved_at timestamptz
);
CREATE TABLE notes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE SET NULL, body text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE dispositions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  name text NOT NULL, kind text NOT NULL DEFAULT 'neutral' CHECK (kind IN ('success','neutral','failure','callback','dnc')), position int NOT NULL DEFAULT 0,
  UNIQUE(company_id, name)
);

-- ───────────── telephony ─────────────
CREATE TABLE trunks (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, endpoint_id text UNIQUE,
  host text NOT NULL, port int NOT NULL DEFAULT 5060 CHECK (port BETWEEN 1 AND 65535), mode text NOT NULL DEFAULT 'register' CHECK (mode IN ('register','ip')),
  username text NOT NULL DEFAULT '', secret_enc text NOT NULL DEFAULT '', transport text NOT NULL DEFAULT 'transport-udp',
  codecs text NOT NULL DEFAULT 'ulaw,alaw,g722', match_ips text NOT NULL DEFAULT '', caller_id text NOT NULL DEFAULT '',
  max_channels int NOT NULL DEFAULT 30, enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE extensions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint UNIQUE REFERENCES users(id) ON DELETE SET NULL,
  number text NOT NULL CHECK (number ~ '^[0-9]{2,6}$'), name text NOT NULL, kind text NOT NULL DEFAULT 'webrtc' CHECK (kind IN ('webrtc','sip')),
  endpoint_id text UNIQUE, secret_enc text NOT NULL DEFAULT '', ring_seconds int NOT NULL DEFAULT 25, voicemail boolean NOT NULL DEFAULT true,
  record_calls boolean NOT NULL DEFAULT true, enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(company_id, number)
);
CREATE TABLE audio_files (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL DEFAULT 'upload' CHECK (kind IN ('upload','tts')),
  tts_text text NOT NULL DEFAULT '', tts_lang text NOT NULL DEFAULT '', path text NOT NULL DEFAULT '', seconds numeric(8,2) NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE schedules (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, timezone text NOT NULL DEFAULT 'UTC',
  weekly jsonb NOT NULL DEFAULT '{}', holidays jsonb NOT NULL DEFAULT '[]'
);
CREATE TABLE flows (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, description text NOT NULL DEFAULT '',
  draft jsonb NOT NULL DEFAULT '{"nodes":[],"edges":[]}', published jsonb, version int NOT NULL DEFAULT 0, published_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE flow_versions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, flow_id bigint NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
  version int NOT NULL, graph jsonb NOT NULL, user_id bigint, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(flow_id, version)
);
CREATE TABLE queues (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, number text NOT NULL DEFAULT '',
  strategy text NOT NULL DEFAULT 'longest_idle' CHECK (strategy IN ('ring_all','longest_idle','round_robin','fewest_calls','random','linear','skills')),
  ring_seconds int NOT NULL DEFAULT 20 CHECK (ring_seconds BETWEEN 5 AND 120), wrapup_seconds int NOT NULL DEFAULT 20 CHECK (wrapup_seconds BETWEEN 0 AND 900),
  max_wait_seconds int NOT NULL DEFAULT 300, max_waiting int NOT NULL DEFAULT 50, sla_seconds int NOT NULL DEFAULT 20, priority int NOT NULL DEFAULT 0,
  required_skill text NOT NULL DEFAULT '', moh_class text NOT NULL DEFAULT 'default', welcome_audio_id bigint REFERENCES audio_files(id) ON DELETE SET NULL,
  announce_seconds int NOT NULL DEFAULT 45, announce_position boolean NOT NULL DEFAULT true, callback_enabled boolean NOT NULL DEFAULT false,
  record_calls boolean NOT NULL DEFAULT true, script text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(company_id, name)
);
CREATE TABLE queue_members (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, queue_id bigint NOT NULL REFERENCES queues(id) ON DELETE CASCADE,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, level int NOT NULL DEFAULT 1, UNIQUE(queue_id, user_id)
);
CREATE TABLE numbers (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE SET NULL, trunk_id bigint REFERENCES trunks(id) ON DELETE SET NULL,
  number text NOT NULL, label text NOT NULL DEFAULT '', dest_type text NOT NULL DEFAULT '' CHECK (dest_type IN ('','flow','queue','extension')), dest_id bigint,
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE NULLS NOT DISTINCT (trunk_id, number)
);
CREATE TABLE outbound_routes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, prefix text NOT NULL DEFAULT '',
  trunk_id bigint NOT NULL REFERENCES trunks(id) ON DELETE CASCADE, strip_digits int NOT NULL DEFAULT 0, prepend text NOT NULL DEFAULT '', caller_id text NOT NULL DEFAULT '',
  priority int NOT NULL DEFAULT 10, enabled boolean NOT NULL DEFAULT true
);
CREATE TABLE break_reasons ( id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, max_minutes int NOT NULL DEFAULT 15, paid boolean NOT NULL DEFAULT true );
CREATE TABLE agent_state_log (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  state text NOT NULL, reason text NOT NULL DEFAULT '', started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz
);
CREATE INDEX ON agent_state_log(company_id, user_id, started_at DESC);

CREATE TABLE calls (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, direction text NOT NULL CHECK (direction IN ('inbound','outbound','internal')),
  source text NOT NULL DEFAULT 'manual', from_number text NOT NULL DEFAULT '', to_number text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'ringing',
  result text NOT NULL DEFAULT '', queue_id bigint REFERENCES queues(id) ON DELETE SET NULL, agent_id bigint REFERENCES users(id) ON DELETE SET NULL,
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, campaign_id bigint, order_id bigint, flow_id bigint, trunk_id bigint,
  started_at timestamptz NOT NULL DEFAULT now(), answered_at timestamptz, queued_at timestamptz, connected_at timestamptz, ended_at timestamptz,
  wait_seconds int NOT NULL DEFAULT 0, talk_seconds int NOT NULL DEFAULT 0, hold_seconds int NOT NULL DEFAULT 0, hangup_by text NOT NULL DEFAULT '', hangup_cause int NOT NULL DEFAULT 0,
  disposition_id bigint REFERENCES dispositions(id) ON DELETE SET NULL, notes text NOT NULL DEFAULT '', linkedid text NOT NULL DEFAULT '', variables jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX ON calls(company_id, started_at DESC);
CREATE INDEX ON calls(company_id, contact_id);
CREATE INDEX ON calls(company_id, queue_id, started_at DESC);
CREATE TABLE call_events (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
  type text NOT NULL, detail jsonb NOT NULL DEFAULT '{}', at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON call_events(call_id, id);
CREATE TABLE recordings (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
  kind text NOT NULL DEFAULT 'call' CHECK (kind IN ('call','voicemail')), path text NOT NULL, seconds int NOT NULL DEFAULT 0, extension_id bigint, queue_id bigint,
  heard_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE callbacks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, queue_id bigint REFERENCES queues(id) ON DELETE CASCADE,
  phone text NOT NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, call_id bigint, status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','dialing','done','failed')),
  attempts int NOT NULL DEFAULT 0, due_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now()
);

-- ───────────── dialer ─────────────
CREATE TABLE campaigns (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL,
  mode text NOT NULL DEFAULT 'progressive' CHECK (mode IN ('preview','progressive','power','predictive','broadcast')), status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','running','paused','finished')),
  queue_id bigint REFERENCES queues(id) ON DELETE SET NULL, flow_id bigint REFERENCES flows(id) ON DELETE SET NULL, caller_id text NOT NULL DEFAULT '',
  dial_ratio numeric(4,2) NOT NULL DEFAULT 1.5 CHECK (dial_ratio BETWEEN 1 AND 10), max_channels int NOT NULL DEFAULT 5 CHECK (max_channels BETWEEN 1 AND 500), abandon_cap numeric(5,2) NOT NULL DEFAULT 3,
  ring_seconds int NOT NULL DEFAULT 25 CHECK (ring_seconds BETWEEN 10 AND 90), max_attempts int NOT NULL DEFAULT 3 CHECK (max_attempts BETWEEN 1 AND 20), retry_minutes int NOT NULL DEFAULT 60,
  window_start time NOT NULL DEFAULT '09:00', window_end time NOT NULL DEFAULT '20:00', days int[] NOT NULL DEFAULT '{1,2,3,4,5,6}', timezone text NOT NULL DEFAULT 'UTC',
  amd boolean NOT NULL DEFAULT false, script text NOT NULL DEFAULT '', abandon_audio_id bigint REFERENCES audio_files(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE campaign_contacts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, campaign_id bigint NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, name text NOT NULL DEFAULT '', phone text NOT NULL, data jsonb NOT NULL DEFAULT '{}',
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','dialing','done','failed','dnc')), result text NOT NULL DEFAULT '', attempts int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL DEFAULT now(), last_call_id bigint, locked_by bigint, UNIQUE(campaign_id, phone)
);
CREATE INDEX ON campaign_contacts(campaign_id, status, next_attempt_at);
CREATE TABLE dnc ( id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, phone text NOT NULL, reason text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(company_id, phone) );

-- ───────────── stores, orders, webhooks ─────────────
CREATE TABLE robocall_templates (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, lang text NOT NULL DEFAULT 'en',
  greeting text NOT NULL, keys jsonb NOT NULL DEFAULT '[]', queue_id bigint REFERENCES queues(id) ON DELETE SET NULL, flow_id bigint REFERENCES flows(id) ON DELETE SET NULL,
  repeat_times int NOT NULL DEFAULT 2, caller_id text NOT NULL DEFAULT '', max_attempts int NOT NULL DEFAULT 3 CHECK (max_attempts BETWEEN 1 AND 10), retry_minutes int NOT NULL DEFAULT 30,
  delay_minutes int NOT NULL DEFAULT 0, window_start time NOT NULL DEFAULT '09:00', window_end time NOT NULL DEFAULT '21:00', is_default boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE stores (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, platform text NOT NULL CHECK (platform IN ('shopify','woocommerce','custom')),
  name text NOT NULL, base_url text NOT NULL DEFAULT '', credentials_enc text NOT NULL DEFAULT '', webhook_secret_enc text NOT NULL DEFAULT '', public_id text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''),
  template_id bigint REFERENCES robocall_templates(id) ON DELETE SET NULL, only_cod boolean NOT NULL DEFAULT true, write_back boolean NOT NULL DEFAULT true, enabled boolean NOT NULL DEFAULT true,
  last_event_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE orders (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, store_id bigint REFERENCES stores(id) ON DELETE SET NULL, template_id bigint REFERENCES robocall_templates(id) ON DELETE SET NULL,
  external_id text NOT NULL, number text NOT NULL DEFAULT '', customer_name text NOT NULL DEFAULT '', phone text NOT NULL, amount numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '',
  items jsonb NOT NULL DEFAULT '[]', address text NOT NULL DEFAULT '', callback_url text NOT NULL DEFAULT '', variables jsonb NOT NULL DEFAULT '{}',
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','calling','confirmed','cancelled','change_requested','agent','no_answer','failed')), attempts int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL DEFAULT now(), last_call_id bigint, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, decided_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE NULLS NOT DISTINCT (company_id, store_id, external_id)
);
CREATE INDEX ON orders(status, next_attempt_at);
CREATE TABLE webhooks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, url text NOT NULL, secret_enc text NOT NULL DEFAULT '', events text[] NOT NULL DEFAULT '{}',
  enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE webhook_deliveries (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, webhook_id bigint REFERENCES webhooks(id) ON DELETE CASCADE, url text NOT NULL, event text NOT NULL, payload jsonb NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','delivered','failed')), attempts int NOT NULL DEFAULT 0, next_attempt_at timestamptz NOT NULL DEFAULT now(), response_code int NOT NULL DEFAULT 0, response text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON webhook_deliveries(status, next_attempt_at);

-- ───────────── Meta ─────────────
CREATE TABLE meta_accounts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, channel text NOT NULL CHECK (channel IN ('whatsapp','messenger','instagram','leadads')), name text NOT NULL,
  external_id text NOT NULL, waba_id text NOT NULL DEFAULT '', token_enc text NOT NULL DEFAULT '', app_secret_enc text NOT NULL DEFAULT '', verify_token text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-',''),
  public_id text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), lead_campaign_id bigint REFERENCES campaigns(id) ON DELETE SET NULL, enabled boolean NOT NULL DEFAULT true,
  last_event_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE wa_templates (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, external_id text NOT NULL DEFAULT '',
  name text NOT NULL CHECK (name ~ '^[a-z0-9_]+$'), language text NOT NULL DEFAULT 'en_US', category text NOT NULL DEFAULT 'UTILITY' CHECK (category IN ('UTILITY','MARKETING','AUTHENTICATION')),
  header text NOT NULL DEFAULT '', body text NOT NULL, footer text NOT NULL DEFAULT '', buttons jsonb NOT NULL DEFAULT '[]', examples text[] NOT NULL DEFAULT '{}', status text NOT NULL DEFAULT 'DRAFT', reject_reason text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(account_id, name, language)
);
CREATE TABLE conversations (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  peer_id text NOT NULL, peer_name text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','closed')), assignee_id bigint REFERENCES users(id) ON DELETE SET NULL, unread int NOT NULL DEFAULT 0,
  last_text text NOT NULL DEFAULT '', last_at timestamptz NOT NULL DEFAULT now(), last_inbound_at timestamptz, UNIQUE(account_id, peer_id)
);
CREATE TABLE messages (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, conversation_id bigint NOT NULL REFERENCES conversations(id) ON DELETE CASCADE, direction text NOT NULL CHECK (direction IN ('in','out')),
  kind text NOT NULL DEFAULT 'text', body text NOT NULL DEFAULT '', external_id text, status text NOT NULL DEFAULT 'sent', error text NOT NULL DEFAULT '', user_id bigint, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX messages_ext ON messages(company_id, external_id) WHERE external_id IS NOT NULL;
CREATE INDEX ON messages(conversation_id, id);

-- ───────────── database roles and row-level security ─────────────
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='sy_app') THEN CREATE ROLE sy_app LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='sy_sys') THEN CREATE ROLE sy_sys LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='sy_asterisk') THEN CREATE ROLE sy_asterisk LOGIN; END IF;
END $$;
