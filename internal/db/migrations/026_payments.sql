-- Payments that customers make from a link: how a company can be paid, and every payment that was asked for.
CREATE TABLE pay_methods (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL, enabled boolean NOT NULL DEFAULT true, hint text NOT NULL DEFAULT '',
  credentials_enc text NOT NULL DEFAULT '', currencies text[] NOT NULL DEFAULT '{}', details text NOT NULL DEFAULT '', recipe jsonb NOT NULL DEFAULT '{}', position int NOT NULL DEFAULT 0, hook text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-','') UNIQUE,
  last_error text NOT NULL DEFAULT '', last_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
CREATE TABLE payments (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE, order_id bigint REFERENCES chat_orders(id) ON DELETE SET NULL, conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, about text NOT NULL DEFAULT '', name text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', amount numeric(14,2) NOT NULL CHECK (amount>0), currency text NOT NULL,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','check','paid','expired','cancelled','returned')), method_ids int[] NOT NULL DEFAULT '{}', method_id bigint REFERENCES pay_methods(id) ON DELETE SET NULL,
  reference text NOT NULL DEFAULT '', proof_id bigint REFERENCES messages(id) ON DELETE SET NULL, paid_by text NOT NULL DEFAULT '', paid_at timestamptz, opened_at timestamptz, expires_at timestamptz, remind_at timestamptz, problem text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON payments(company_id, created_at DESC);
CREATE INDEX ON payments(order_id);
CREATE INDEX ON payments(conversation_id);
CREATE INDEX ON payments(expires_at) WHERE status='open';
CREATE INDEX ON payments(remind_at) WHERE status='open';
-- Every link that was made at a payment service. A customer can open two and pay the first one, so none is forgotten.
CREATE TABLE payment_tries (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, payment_id bigint NOT NULL REFERENCES payments(id) ON DELETE CASCADE, method_id bigint NOT NULL REFERENCES pay_methods(id) ON DELETE CASCADE,
  external_id text NOT NULL, url text NOT NULL, until timestamptz NOT NULL, state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','paid','closed')), look_at timestamptz NOT NULL DEFAULT now()+interval '30 seconds', looks int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (method_id, external_id)
);
CREATE INDEX ON payment_tries(payment_id);
CREATE INDEX ON payment_tries(look_at) WHERE state='open';

ALTER TABLE chat_services ADD COLUMN pay text NOT NULL DEFAULT 'no' CHECK (pay IN ('no','choice','always')), ADD COLUMN pay_answers text[] NOT NULL DEFAULT '{}', ADD COLUMN pay_method_ids int[] NOT NULL DEFAULT '{}', ADD COLUMN pay_part int NOT NULL DEFAULT 100 CHECK (pay_part BETWEEN 1 AND 100),
  ADD COLUMN pay_fixed numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN pay_first boolean NOT NULL DEFAULT true, ADD COLUMN pay_minutes int NOT NULL DEFAULT 1440, ADD COLUMN pay_remind int NOT NULL DEFAULT 0, ADD COLUMN pay_text text NOT NULL DEFAULT '', ADD COLUMN paid_text text NOT NULL DEFAULT '';
ALTER TABLE chat_orders ADD COLUMN paid numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN paid_told numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN paid_tell_at timestamptz;
UPDATE roles SET permissions=permissions||'{payments.view}'::text[] WHERE permissions && '{inbox.reply,deals.edit}'::text[];
UPDATE roles SET permissions=permissions||'{payments.check}'::text[] WHERE permissions && '{meta.edit,settings.edit}'::text[] OR permissions @> '{floor.control,inbox.reply}'::text[];
UPDATE roles SET permissions=permissions||'{payments.edit}'::text[] WHERE permissions && '{meta.edit,settings.edit}'::text[];
