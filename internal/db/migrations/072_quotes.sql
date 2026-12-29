-- Quotes that a customer opens, signs and pays. The row is what the team works on; doc is what the customer sees since it was sent.
ALTER TABLE quotes DROP CONSTRAINT quotes_status_check;
ALTER TABLE quotes ADD CONSTRAINT quotes_status_check CHECK (status IN ('draft','sent','accepted','declined','expired','withdrawn')),
  ADD COLUMN code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), ADD COLUMN version int NOT NULL DEFAULT 0,
  ADD COLUMN owner_id bigint REFERENCES users(id) ON DELETE SET NULL, ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN lang text NOT NULL DEFAULT 'en' CHECK (lang IN ('en','ur','ar','es','fr')), ADD COLUMN intro text NOT NULL DEFAULT '', ADD COLUMN terms text NOT NULL DEFAULT '', ADD COLUMN tax_in boolean NOT NULL DEFAULT false,
  ADD COLUMN pay text NOT NULL DEFAULT 'no' CHECK (pay IN ('no','part','full')), ADD COLUMN pay_share numeric(5,2) NOT NULL DEFAULT 50 CHECK (pay_share>0 AND pay_share<=100), ADD COLUMN sign boolean NOT NULL DEFAULT true,
  ADD COLUMN value numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN monthly numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN yearly numeric(14,2) NOT NULL DEFAULT 0,
  ADD COLUMN doc jsonb, ADD COLUMN doc_hash text NOT NULL DEFAULT '', ADD COLUMN to_email text NOT NULL DEFAULT '', ADD COLUMN sent_at timestamptz, ADD COLUMN sent_by bigint REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN opened_at timestamptz, ADD COLUMN seen_at timestamptz, ADD COLUMN opens int NOT NULL DEFAULT 0, ADD COLUMN read_seconds int NOT NULL DEFAULT 0,
  ADD COLUMN reminded int NOT NULL DEFAULT 0, ADD COLUMN reminded_at timestamptz, ADD COLUMN end_told boolean NOT NULL DEFAULT false,
  ADD COLUMN asked_at timestamptz, ADD COLUMN asked_by bigint REFERENCES users(id) ON DELETE SET NULL, ADD COLUMN approved_hash text NOT NULL DEFAULT '', ADD COLUMN approved_by bigint REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN answered_at timestamptz, ADD COLUMN reason text NOT NULL DEFAULT '', ADD COLUMN reason_note text NOT NULL DEFAULT '',
  ADD COLUMN signer text NOT NULL DEFAULT '', ADD COLUMN signer_role text NOT NULL DEFAULT '', ADD COLUMN signature bytea, ADD COLUMN signer_ip text NOT NULL DEFAULT '', ADD COLUMN signer_device text NOT NULL DEFAULT '', ADD COLUMN by_hand boolean NOT NULL DEFAULT false, ADD COLUMN seal text NOT NULL DEFAULT '',
  ADD COLUMN paid numeric(14,2) NOT NULL DEFAULT 0;
UPDATE quotes SET value=total;
UPDATE quotes SET code=md5(random()::text||clock_timestamp()::text||id) WHERE code='';
CREATE INDEX ON quotes(company_id,status); CREATE INDEX ON quotes(deal_id); CREATE INDEX ON quotes(contact_id);
CREATE TABLE quote_events (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, quote_id bigint NOT NULL REFERENCES quotes(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(),
  kind text NOT NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, who text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '', version int NOT NULL DEFAULT 0
);
CREATE INDEX ON quote_events(quote_id,id);
CREATE TABLE quote_versions (
  quote_id bigint NOT NULL REFERENCES quotes(id) ON DELETE CASCADE, version int NOT NULL, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(), doc jsonb NOT NULL, total numeric(14,2) NOT NULL DEFAULT 0,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, PRIMARY KEY (quote_id,version)
);
CREATE TABLE quote_templates (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', doc jsonb NOT NULL DEFAULT '{}', position int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE quote_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
  prefix text NOT NULL DEFAULT 'Q-', valid_days int NOT NULL DEFAULT 30, lang text NOT NULL DEFAULT 'en', currency text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', terms text NOT NULL DEFAULT '',
  tax numeric(5,2) NOT NULL DEFAULT 0, tax_in boolean NOT NULL DEFAULT false, tax_name text NOT NULL DEFAULT '', pay text NOT NULL DEFAULT 'no', pay_share numeric(5,2) NOT NULL DEFAULT 50, sign boolean NOT NULL DEFAULT true, agree text NOT NULL DEFAULT '',
  max_discount numeric(5,2), remind_days int[] NOT NULL DEFAULT '{3,7}', remind_before int NOT NULL DEFAULT 2, win_deal boolean NOT NULL DEFAULT true,
  seller_name text NOT NULL DEFAULT '', seller_address text NOT NULL DEFAULT '', seller_tax text NOT NULL DEFAULT '', seller_email text NOT NULL DEFAULT '', seller_phone text NOT NULL DEFAULT ''
);
ALTER TABLE products ADD COLUMN unit text NOT NULL DEFAULT '', ADD COLUMN tax numeric(5,2), ADD COLUMN every text NOT NULL DEFAULT '' CHECK (every IN ('','month','year'));
ALTER TABLE payments ADD COLUMN quote_id bigint REFERENCES quotes(id) ON DELETE SET NULL;
CREATE INDEX ON payments(quote_id) WHERE quote_id IS NOT NULL;
UPDATE roles SET permissions=array_append(permissions,'quotes.approve') WHERE 'settings.edit'=ANY(permissions) AND 'deals.edit'=ANY(permissions) AND NOT 'quotes.approve'=ANY(permissions);
