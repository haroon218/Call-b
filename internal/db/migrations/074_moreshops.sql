-- Magento and Daraz. Both are asked for new orders, because they do not send them by themselves.
ALTER TABLE stores DROP CONSTRAINT stores_platform_check, ADD CONSTRAINT stores_platform_check CHECK (platform IN ('shopify','woocommerce','magento','daraz','custom')),
  ADD COLUMN tokens_enc text NOT NULL DEFAULT '', ADD COLUMN tokens_until timestamptz, ADD COLUMN account text NOT NULL DEFAULT '',
  ADD COLUMN read_minutes int NOT NULL DEFAULT 3 CHECK (read_minutes BETWEEN 1 AND 1440), ADD COLUMN read_from timestamptz NOT NULL DEFAULT now(), ADD COLUMN read_due_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN read_at timestamptz, ADD COLUMN read_error text NOT NULL DEFAULT '', ADD COLUMN no_phone int NOT NULL DEFAULT 0;
ALTER TABLE chat_shops DROP CONSTRAINT chat_shops_platform_check, ADD CONSTRAINT chat_shops_platform_check CHECK (platform IN ('shopify','woocommerce','magento','daraz','api','list')),
  ADD COLUMN tokens_enc text NOT NULL DEFAULT '', ADD COLUMN tokens_until timestamptz, ADD COLUMN account text NOT NULL DEFAULT '';
CREATE INDEX stores_read ON stores(read_due_at) WHERE enabled AND platform IN ('magento','daraz');
-- Sign-ins at Daraz that have been started.
CREATE TABLE shop_states (
  state text PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('stores','chat_shops')), ref bigint NOT NULL, site text NOT NULL, at timestamptz NOT NULL DEFAULT now()
);
-- Orders without a phone number that can be called, so that the shop is not asked for them again and people can look at them there.
CREATE TABLE store_skips (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, store_id bigint NOT NULL REFERENCES stores(id) ON DELETE CASCADE, external_id text NOT NULL, number text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (store_id,external_id)
);
