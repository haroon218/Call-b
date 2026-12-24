-- Selling and serving in chats: shops, what customers can do in a chat, unfinished requests, and which agent answers what.
CREATE TABLE chat_shops (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, platform text NOT NULL CHECK (platform IN ('shopify','woocommerce','api','list')), base_url text NOT NULL DEFAULT '', credentials_enc text NOT NULL DEFAULT '',
  currency text NOT NULL DEFAULT '', delivery jsonb NOT NULL DEFAULT '{}', send_orders boolean NOT NULL DEFAULT true, enabled boolean NOT NULL DEFAULT true, sync_minutes int NOT NULL DEFAULT 60,
  synced_at timestamptz, sync_due_at timestamptz DEFAULT now(), sync_state text NOT NULL DEFAULT '', sync_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
CREATE INDEX ON chat_shops(sync_due_at) WHERE enabled AND platform<>'list';
CREATE TABLE shop_items (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, shop_id bigint NOT NULL REFERENCES chat_shops(id) ON DELETE CASCADE, external_id text NOT NULL, name text NOT NULL, description text NOT NULL DEFAULT '', category text NOT NULL DEFAULT '',
  url text NOT NULL DEFAULT '', image text NOT NULL DEFAULT '', sku text NOT NULL DEFAULT '', price numeric(14,2) NOT NULL DEFAULT 0, old_price numeric(14,2), currency text NOT NULL DEFAULT '', available boolean NOT NULL DEFAULT true, stock int, variants jsonb NOT NULL DEFAULT '[]',
  hidden boolean NOT NULL DEFAULT false, checked_at timestamptz NOT NULL DEFAULT now(), synced_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (shop_id, external_id),
  words tsvector GENERATED ALWAYS AS (setweight(to_tsvector('simple',name),'A') || setweight(to_tsvector('simple',category||' '||sku),'B') || setweight(to_tsvector('simple',left(description,3000)||' '||left(variants::text,20000)),'C')) STORED
);
CREATE INDEX ON shop_items USING gin(words);
CREATE INDEX ON shop_items(company_id);

CREATE TABLE chat_services (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL CHECK (kind IN ('order','booking','lead','request')), enabled boolean NOT NULL DEFAULT true, about text NOT NULL DEFAULT '', fields jsonb NOT NULL DEFAULT '[]',
  shop_ids int[] NOT NULL DEFAULT '{}', min_amount numeric(14,2) NOT NULL DEFAULT 0, max_amount numeric(14,2) NOT NULL DEFAULT 0, max_qty int NOT NULL DEFAULT 20, max_open int NOT NULL DEFAULT 5,
  confirm boolean NOT NULL DEFAULT true, confirm_text text NOT NULL DEFAULT '', yes_label text NOT NULL DEFAULT 'Confirm', no_label text NOT NULL DEFAULT 'Change', done_text text NOT NULL DEFAULT '',
  schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, slot_minutes int NOT NULL DEFAULT 30, slot_places int NOT NULL DEFAULT 1, slot_days int NOT NULL DEFAULT 30, notice_minutes int NOT NULL DEFAULT 60,
  cancel_minutes int NOT NULL DEFAULT 0, action_id bigint REFERENCES ai_actions(id) ON DELETE SET NULL, call_confirm boolean NOT NULL DEFAULT false, call_first boolean NOT NULL DEFAULT false, script_id bigint REFERENCES robocall_templates(id) ON DELETE SET NULL,
  updates jsonb NOT NULL DEFAULT '[]', remind_minutes int NOT NULL DEFAULT 0, remind_text text NOT NULL DEFAULT '', tag text NOT NULL DEFAULT '', make_deal boolean NOT NULL DEFAULT false, make_ticket boolean NOT NULL DEFAULT false, notify_user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
CREATE TABLE chat_drafts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, conversation_id bigint NOT NULL UNIQUE REFERENCES conversations(id) ON DELETE CASCADE, service_id bigint NOT NULL REFERENCES chat_services(id) ON DELETE CASCADE,
  agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, data jsonb NOT NULL DEFAULT '{}', items jsonb NOT NULL DEFAULT '[]', missing text[] NOT NULL DEFAULT '{}', amount numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '',
  seal text NOT NULL DEFAULT '', shown_at timestamptz, reminded_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON chat_drafts(company_id, updated_at);

ALTER TABLE chat_orders DROP CONSTRAINT chat_orders_status_check, ADD CONSTRAINT chat_orders_status_check CHECK (status IN ('new','accepted','sent','done','cancelled')),
  ADD COLUMN kind text NOT NULL DEFAULT 'order' CHECK (kind IN ('order','booking','lead','request')), ADD COLUMN service_id bigint REFERENCES chat_services(id) ON DELETE SET NULL, ADD COLUMN agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL, ADD COLUMN user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN shop_id bigint REFERENCES chat_shops(id) ON DELETE SET NULL, ADD COLUMN data jsonb NOT NULL DEFAULT '{}', ADD COLUMN delivery numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN starts_at timestamptz, ADD COLUMN robo_id bigint REFERENCES orders(id) ON DELETE SET NULL,
  ADD COLUMN push text NOT NULL DEFAULT '' CHECK (push IN ('','held','waiting','sending','done','failed')), ADD COLUMN push_at timestamptz, ADD COLUMN push_tries int NOT NULL DEFAULT 0, ADD COLUMN push_error text NOT NULL DEFAULT '',
  ADD COLUMN external_id text NOT NULL DEFAULT '', ADD COLUMN external_number text NOT NULL DEFAULT '', ADD COLUMN external_url text NOT NULL DEFAULT '', ADD COLUMN tracking text NOT NULL DEFAULT '', ADD COLUMN tracking_url text NOT NULL DEFAULT '', ADD COLUMN checked_at timestamptz, ADD COLUMN cancelled_by text NOT NULL DEFAULT '';
CREATE INDEX ON chat_orders(push_at) WHERE push IN ('waiting','sending');
CREATE INDEX ON chat_orders(conversation_id);
CREATE INDEX ON chat_orders(service_id, starts_at) WHERE starts_at IS NOT NULL;

ALTER TABLE ai_agents ADD COLUMN topic text NOT NULL DEFAULT '', ADD COLUMN shop_ids int[] NOT NULL DEFAULT '{}', ADD COLUMN service_ids int[] NOT NULL DEFAULT '{}', ADD COLUMN can_actions boolean NOT NULL DEFAULT true, ADD COLUMN action_ids int[] NOT NULL DEFAULT '{}';
CREATE TABLE ai_routes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL CHECK (kind IN ('words','ad','link')), words text[] NOT NULL DEFAULT '{}', link_id bigint REFERENCES short_links(id) ON DELETE CASCADE, agent_id bigint REFERENCES ai_agents(id) ON DELETE CASCADE,
  item_id bigint REFERENCES shop_items(id) ON DELETE SET NULL, note text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0, used int NOT NULL DEFAULT 0, used_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON ai_routes(company_id);
