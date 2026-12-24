-- WhatsApp numbers, opt-outs, usernames, chat links, blocking, costs; rich templates, customer forms, catalogue and orders from chats.
ALTER TABLE contacts ADD COLUMN wa_user_id text NOT NULL DEFAULT '', ADD COLUMN marketing_on_at timestamptz, ADD COLUMN marketing_on_from text NOT NULL DEFAULT '', ADD COLUMN marketing_off_at timestamptz, ADD COLUMN marketing_off_by text NOT NULL DEFAULT '';
CREATE INDEX ON contacts(company_id, wa_user_id) WHERE wa_user_id<>'';
ALTER TABLE conversations ADD COLUMN peer_user text NOT NULL DEFAULT '', ADD COLUMN blocked boolean NOT NULL DEFAULT false, ADD COLUMN link_id bigint;
CREATE INDEX ON conversations(account_id, peer_user) WHERE peer_user<>'';
ALTER TABLE messages ADD COLUMN price_kind text NOT NULL DEFAULT '', ADD COLUMN billable boolean;
CREATE INDEX ON messages(company_id, created_at) WHERE billable;
ALTER TABLE meta_accounts ADD COLUMN info jsonb NOT NULL DEFAULT '{}', ADD COLUMN info_at timestamptz, ADD COLUMN app_id text NOT NULL DEFAULT '', ADD COLUMN catalog_id text NOT NULL DEFAULT '', ADD COLUMN catalog_at timestamptz,
  ADD COLUMN rates jsonb NOT NULL DEFAULT '{}', ADD COLUMN rate_currency text NOT NULL DEFAULT 'USD',
  ADD COLUMN stop_words text[] NOT NULL DEFAULT '{stop,unsubscribe,"opt out","stop promotions"}', ADD COLUMN start_words text[] NOT NULL DEFAULT '{start,subscribe}',
  ADD COLUMN stop_text text NOT NULL DEFAULT 'You will not get offers from us any more. Write START if you change your mind.', ADD COLUMN start_text text NOT NULL DEFAULT 'Welcome back. You will get our offers again.';

CREATE TABLE short_links (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL DEFAULT 'chat' CHECK (kind IN ('chat','message')), code text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,10), name text NOT NULL DEFAULT '', account_id bigint REFERENCES meta_accounts(id) ON DELETE CASCADE,
  text text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '', external_id text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', clicks int NOT NULL DEFAULT 0, clicked_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON short_links(company_id, external_id) WHERE external_id<>'';
ALTER TABLE conversations ADD CONSTRAINT conversations_link FOREIGN KEY (link_id) REFERENCES short_links(id) ON DELETE SET NULL;

ALTER TABLE wa_templates ADD COLUMN header_kind text NOT NULL DEFAULT 'text' CHECK (header_kind IN ('text','image','video','document')), ADD COLUMN header_file bigint REFERENCES media_files(id) ON DELETE SET NULL,
  ADD COLUMN offer jsonb NOT NULL DEFAULT '{}', ADD COLUMN cards jsonb NOT NULL DEFAULT '[]', ADD COLUMN handles jsonb NOT NULL DEFAULT '{}';

CREATE TABLE chat_forms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, external_id text NOT NULL DEFAULT '', name text NOT NULL, category text NOT NULL DEFAULT 'LEAD_GENERATION',
  pages jsonb NOT NULL DEFAULT '[]', invite text NOT NULL DEFAULT 'Please fill this short form.', button text NOT NULL DEFAULT 'Open form', thanks text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published','deprecated')), problems text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
CREATE TABLE chat_form_answers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, form_id bigint NOT NULL REFERENCES chat_forms(id) ON DELETE CASCADE, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  answers jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON chat_form_answers(form_id, id);
ALTER TABLE chat_rules ADD COLUMN form_id bigint REFERENCES chat_forms(id) ON DELETE SET NULL;

CREATE TABLE chat_products (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, retailer_id text NOT NULL, name text NOT NULL, description text NOT NULL DEFAULT '', price text NOT NULL DEFAULT '', available boolean NOT NULL DEFAULT true,
  image text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '', synced_at timestamptz NOT NULL DEFAULT now(), UNIQUE (account_id, retailer_id)
);
CREATE TABLE chat_orders (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, name text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '',
  items jsonb NOT NULL DEFAULT '[]', amount numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'new' CHECK (status IN ('new','accepted','sent','cancelled')), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON chat_orders(company_id, created_at);
ALTER TABLE ai_agents ADD COLUMN can_products boolean NOT NULL DEFAULT true;
