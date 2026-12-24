CREATE TABLE products (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, sku text NOT NULL DEFAULT '',
  price numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT 'USD', description text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true
);
CREATE TABLE quotes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, number int NOT NULL DEFAULT 0, title text NOT NULL,
  deal_id bigint REFERENCES deals(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  items jsonb NOT NULL DEFAULT '[]', discount numeric(5,2) NOT NULL DEFAULT 0, tax numeric(5,2) NOT NULL DEFAULT 0, total numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT 'USD',
  status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','sent','accepted','declined')), valid_until date, notes text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE targets (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, user_id bigint REFERENCES users(id) ON DELETE CASCADE,
  metric text NOT NULL DEFAULT 'won_amount' CHECK (metric IN ('won_amount','won_deals','calls','talk_minutes','orders_confirmed')), period text NOT NULL DEFAULT 'month' CHECK (period IN ('day','week','month')), goal numeric(14,2) NOT NULL
);
CREATE TABLE web_forms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, public_id text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''),
  fields jsonb NOT NULL DEFAULT '["name","phone","email"]', tag text NOT NULL DEFAULT '', owner_id bigint REFERENCES users(id) ON DELETE SET NULL, campaign_id bigint REFERENCES campaigns(id) ON DELETE SET NULL,
  redirect_url text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true, submissions int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE automations (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, event text NOT NULL, conditions jsonb NOT NULL DEFAULT '[]', actions jsonb NOT NULL DEFAULT '[]',
  enabled boolean NOT NULL DEFAULT true, runs int NOT NULL DEFAULT 0, last_run_at timestamptz, last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE qa_forms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, criteria jsonb NOT NULL DEFAULT '[]', active boolean NOT NULL DEFAULT true
);
CREATE TABLE qa_reviews (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE, form_id bigint NOT NULL REFERENCES qa_forms(id) ON DELETE CASCADE,
  agent_id bigint REFERENCES users(id) ON DELETE SET NULL, reviewer_id bigint REFERENCES users(id) ON DELETE SET NULL, scores jsonb NOT NULL DEFAULT '{}', score numeric(5,2) NOT NULL DEFAULT 0, comment text NOT NULL DEFAULT '',
  seen_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE(call_id, form_id)
);
CREATE TABLE shifts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL, note text NOT NULL DEFAULT '', CHECK (ends_at > starts_at)
);
ALTER TABLE contacts ADD COLUMN score int NOT NULL DEFAULT 0;
ALTER TABLE calls ADD COLUMN tags text[] NOT NULL DEFAULT '{}';
-- Wait time in minutes by call result, for example {"busy":10,"no_answer":120}. Missing results use retry_minutes.
ALTER TABLE campaigns ADD COLUMN recycle jsonb NOT NULL DEFAULT '{}';
ALTER TABLE campaigns ADD COLUMN machine_audio_id bigint REFERENCES audio_files(id) ON DELETE SET NULL;
ALTER TABLE campaigns ADD COLUMN local_presence boolean NOT NULL DEFAULT false;
-- WhatsApp message when an order call is not answered.
ALTER TABLE robocall_templates ADD COLUMN wa_template_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL;
