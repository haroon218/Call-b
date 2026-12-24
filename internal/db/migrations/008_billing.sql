-- Money: what the provider charges for a call (cost) and what the company pays for it (price).
CREATE TABLE currencies ( code text PRIMARY KEY CHECK (code ~ '^[A-Z]{3}$'), per_base numeric(18,6) NOT NULL DEFAULT 1 CHECK (per_base > 0) ); -- units for one unit of the platform's own currency
INSERT INTO currencies VALUES ('USD',1),('PKR',280),('EUR',0.92),('GBP',0.79),('AED',3.6725),('SAR',3.75),('INR',85);
CREATE TABLE rate_decks (
  id bigserial PRIMARY KEY, name text NOT NULL UNIQUE, kind text NOT NULL CHECK (kind IN ('cost','price')), currency text NOT NULL DEFAULT 'USD' REFERENCES currencies(code),
  notes text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE rates (
  id bigserial PRIMARY KEY, deck_id bigint NOT NULL REFERENCES rate_decks(id) ON DELETE CASCADE, direction text NOT NULL DEFAULT 'out' CHECK (direction IN ('out','in')),
  prefix text NOT NULL DEFAULT '' CHECK (prefix ~ '^[0-9]{0,15}$'), destination text NOT NULL DEFAULT '', per_minute numeric(12,6) NOT NULL DEFAULT 0 CHECK (per_minute >= 0),
  connect_fee numeric(12,6) NOT NULL DEFAULT 0 CHECK (connect_fee >= 0), first_block int NOT NULL DEFAULT 60 CHECK (first_block BETWEEN 1 AND 3600), next_block int NOT NULL DEFAULT 60 CHECK (next_block BETWEEN 1 AND 3600),
  UNIQUE (deck_id, direction, prefix)
);
ALTER TABLE trunks ADD COLUMN cost_deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL;
ALTER TABLE companies
  ADD COLUMN billing_on boolean NOT NULL DEFAULT false, ADD COLUMN billing_currency text NOT NULL DEFAULT 'USD' REFERENCES currencies(code),
  ADD COLUMN balance numeric(16,6) NOT NULL DEFAULT 0, ADD COLUMN credit_limit numeric(16,2) NOT NULL DEFAULT 0 CHECK (credit_limit >= 0), ADD COLUMN low_balance numeric(16,2) NOT NULL DEFAULT 0,
  ADD COLUMN price_deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL, ADD COLUMN order_deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL,
  ADD COLUMN dialer_deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL, ADD COLUMN own_trunk_deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL;

-- Customers of a company in order confirmation: shops that send it their orders.
CREATE TABLE clients (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, contact_name text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '',
  template_id bigint REFERENCES robocall_templates(id) ON DELETE SET NULL, caller_id text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused')), notes text NOT NULL DEFAULT '',
  billing_on boolean NOT NULL DEFAULT false, balance numeric(16,6) NOT NULL DEFAULT 0, per_minute numeric(12,6) NOT NULL DEFAULT 0, connect_fee numeric(12,6) NOT NULL DEFAULT 0,
  first_block int NOT NULL DEFAULT 30 CHECK (first_block BETWEEN 1 AND 3600), next_block int NOT NULL DEFAULT 30 CHECK (next_block BETWEEN 1 AND 3600), low_balance numeric(16,2) NOT NULL DEFAULT 0,
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
ALTER TABLE stores ADD COLUMN client_id bigint REFERENCES clients(id) ON DELETE SET NULL;
ALTER TABLE orders ADD COLUMN client_id bigint REFERENCES clients(id) ON DELETE SET NULL, ADD COLUMN hold text NOT NULL DEFAULT '';
ALTER TABLE api_keys ADD COLUMN client_id bigint REFERENCES clients(id) ON DELETE CASCADE;
ALTER TABLE users ADD COLUMN client_id bigint REFERENCES clients(id) ON DELETE CASCADE;
ALTER TABLE orders DROP CONSTRAINT orders_company_id_store_id_external_id_key;
ALTER TABLE orders ADD CONSTRAINT orders_once UNIQUE NULLS NOT DISTINCT (company_id, client_id, store_id, external_id);
CREATE INDEX ON orders(client_id, created_at DESC);

CREATE TABLE call_charges (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, client_id bigint REFERENCES clients(id) ON DELETE SET NULL, call_id bigint REFERENCES calls(id) ON DELETE SET NULL,
  module text NOT NULL, direction text NOT NULL, number text NOT NULL, trunk_id bigint REFERENCES trunks(id) ON DELETE SET NULL, destination text NOT NULL DEFAULT '', prefix text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','done')), started_at timestamptz NOT NULL DEFAULT now(), seen_at timestamptz NOT NULL DEFAULT now(), seconds int NOT NULL DEFAULT 0,
  per_minute numeric(12,6) NOT NULL DEFAULT 0, connect_fee numeric(12,6) NOT NULL DEFAULT 0, first_block int NOT NULL DEFAULT 60, next_block int NOT NULL DEFAULT 60, billed_seconds int NOT NULL DEFAULT 0,
  price numeric(16,6) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT 'USD', client_price numeric(16,6) NOT NULL DEFAULT 0, client_billed_seconds int NOT NULL DEFAULT 0,
  has_cost boolean NOT NULL DEFAULT false, has_price boolean NOT NULL DEFAULT false, cost_billed_seconds int NOT NULL DEFAULT 0, cost numeric(16,6) NOT NULL DEFAULT 0, cost_currency text NOT NULL DEFAULT 'USD',
  cost_base numeric(16,6) NOT NULL DEFAULT 0, price_base numeric(16,6) NOT NULL DEFAULT 0
);
CREATE INDEX ON call_charges(company_id, started_at DESC);
CREATE INDEX ON call_charges(call_id);
CREATE INDEX ON call_charges(started_at);
CREATE INDEX ON call_charges(id) WHERE status='open';
CREATE TABLE ledger (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, client_id bigint REFERENCES clients(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('topup','call','refund','correction')), amount numeric(16,6) NOT NULL, balance numeric(16,6) NOT NULL, charge_id bigint, reference text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
  user_name text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON ledger(company_id, client_id, id DESC);
CREATE UNIQUE INDEX ON ledger(charge_id, coalesce(client_id,0)) WHERE charge_id IS NOT NULL; -- a call is charged once
ALTER TABLE webhooks ADD COLUMN client_id bigint REFERENCES clients(id) ON DELETE CASCADE;
-- The script of an order: its own, else the shop's, else the customer's, else the default of the company.
CREATE FUNCTION order_script(company bigint, script bigint, store bigint, client bigint) RETURNS bigint LANGUAGE sql STABLE AS $$
  SELECT coalesce(script, (SELECT template_id FROM stores WHERE id=store), (SELECT template_id FROM clients WHERE id=client),
    (SELECT id FROM robocall_templates WHERE company_id=company AND is_default ORDER BY id LIMIT 1)) $$;
-- Companies that exist already get the new right in roles that run the company.
UPDATE roles SET permissions=array_append(permissions,'billing.view') WHERE 'settings.edit'=ANY(permissions);
