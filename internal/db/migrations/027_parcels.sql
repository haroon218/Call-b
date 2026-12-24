-- Parcels: who carries them, where they are, and what the customer hears about it.
CREATE TABLE couriers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0,
  patterns text[] NOT NULL DEFAULT '{}', link text NOT NULL DEFAULT '', credentials_enc text NOT NULL DEFAULT '', recipe jsonb NOT NULL DEFAULT '{}', every_minutes int NOT NULL DEFAULT 120 CHECK (every_minutes BETWEEN 15 AND 1440),
  hook text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-','') UNIQUE, unknown text[] NOT NULL DEFAULT '{}', last_error text NOT NULL DEFAULT '', last_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
COMMENT ON COLUMN couriers.patterns IS 'How the numbers look: # a digit, @ a letter, * anything';
COMMENT ON COLUMN couriers.unknown IS 'Words of the courier that nobody has given a meaning yet';
CREATE TABLE parcels (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, courier_id bigint REFERENCES couriers(id) ON DELETE SET NULL, number text NOT NULL, number_key text GENERATED ALWAYS AS (upper(regexp_replace(number,'[^A-Za-z0-9]','','g'))) STORED,
  order_id bigint REFERENCES chat_orders(id) ON DELETE SET NULL, order_number text NOT NULL DEFAULT '', conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  name text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', city text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '', state text NOT NULL DEFAULT 'booked' CHECK (state IN ('booked','on_way','out','failed','delivered','returned')),
  words text NOT NULL DEFAULT '', place text NOT NULL DEFAULT '', expected text NOT NULL DEFAULT '', seen_at timestamptz, changed_at timestamptz NOT NULL DEFAULT now(), delivered_at timestamptz, history jsonb NOT NULL DEFAULT '[]',
  told text[] NOT NULL DEFAULT '{}', look_at timestamptz DEFAULT now(), looks int NOT NULL DEFAULT 0, looked_at timestamptz, problem text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX parcels_number ON parcels(company_id, number_key);
CREATE INDEX ON parcels(company_id, created_at DESC);
CREATE INDEX ON parcels(look_at) WHERE look_at IS NOT NULL;
CREATE INDEX ON parcels(order_id);
CREATE INDEX ON parcels(conversation_id);
CREATE INDEX ON parcels(contact_id);
CREATE INDEX ON chat_orders(created_at) WHERE tracking<>'';
CREATE TABLE parcel_texts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, state text NOT NULL CHECK (state IN ('booked','on_way','out','failed','delivered','returned')), enabled boolean NOT NULL DEFAULT false, text text NOT NULL DEFAULT '',
  template_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL, UNIQUE (company_id, state)
);
ALTER TABLE ai_agents ADD COLUMN can_parcels boolean NOT NULL DEFAULT true;
UPDATE roles SET permissions=permissions||'{parcels.view}'::text[] WHERE permissions && '{inbox.reply,deals.edit,orders.view}'::text[];
UPDATE roles SET permissions=permissions||'{parcels.edit}'::text[] WHERE permissions && '{meta.edit,settings.edit,orders.edit}'::text[] OR permissions @> '{floor.control,inbox.reply}'::text[];
