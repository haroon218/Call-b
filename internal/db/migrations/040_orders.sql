-- Order confirmation: the history of buyers, risk, paths, address check, offers, one-time codes, a page for the buyer, undelivered parcels.
CREATE TABLE order_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
  risk_mid int NOT NULL DEFAULT 30, risk_high int NOT NULL DEFAULT 60, across_clients boolean NOT NULL DEFAULT true, twin_hours int NOT NULL DEFAULT 24, block_returns int NOT NULL DEFAULT 0,
  min_words int NOT NULL DEFAULT 4, need_number boolean NOT NULL DEFAULT true, cities text[] NOT NULL DEFAULT '{}', far_cities boolean NOT NULL DEFAULT false,
  code_digits int NOT NULL DEFAULT 4, code_minutes int NOT NULL DEFAULT 10, code_tries int NOT NULL DEFAULT 3, code_day_max int NOT NULL DEFAULT 5, code_text text NOT NULL DEFAULT '', code_lang text NOT NULL DEFAULT 'en', code_caller text NOT NULL DEFAULT '', code_template_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL, code_first text NOT NULL DEFAULT 'call' CHECK (code_first IN ('call','whatsapp')),
  page_on boolean NOT NULL DEFAULT true, page_text text NOT NULL DEFAULT '', page_address boolean NOT NULL DEFAULT true, page_cancel boolean NOT NULL DEFAULT true, page_mail boolean NOT NULL DEFAULT false
);
CREATE TABLE risk_signs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, conds jsonb NOT NULL DEFAULT '[]', points int NOT NULL DEFAULT 10 CHECK (points BETWEEN -100 AND 100),
  active boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON risk_signs(company_id);
CREATE TABLE order_paths (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, occasion text NOT NULL DEFAULT 'new' CHECK (occasion IN ('new','undelivered')), conds jsonb NOT NULL DEFAULT '[]',
  act text NOT NULL DEFAULT 'call' CHECK (act IN ('call','confirm','review','cancel')), script_id bigint REFERENCES robocall_templates(id) ON DELETE SET NULL, ask_address text NOT NULL DEFAULT 'bad' CHECK (ask_address IN ('bad','always','never')),
  offers boolean NOT NULL DEFAULT true, pay_now boolean NOT NULL DEFAULT false, pay_off numeric(5,2) NOT NULL DEFAULT 0 CHECK (pay_off BETWEEN 0 AND 90), active boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON order_paths(company_id);
CREATE TABLE order_offers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, conds jsonb NOT NULL DEFAULT '[]', item text NOT NULL, sku text NOT NULL DEFAULT '', price numeric(14,2) NOT NULL DEFAULT 0 CHECK (price>=0),
  text text NOT NULL, yes_key text NOT NULL DEFAULT '1', yes_text text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON order_offers(company_id);
CREATE TABLE blocked_buyers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, phone text NOT NULL, name text NOT NULL DEFAULT '', reason text NOT NULL DEFAULT '', until date, by_rule boolean NOT NULL DEFAULT false, user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, phone)
);
CREATE TABLE order_codes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, client_id bigint REFERENCES clients(id) ON DELETE SET NULL, public_id text NOT NULL UNIQUE, phone text NOT NULL, code_enc text NOT NULL, order_ref text NOT NULL DEFAULT '',
  way text NOT NULL DEFAULT 'call' CHECK (way IN ('call','whatsapp')), status text NOT NULL DEFAULT 'sent' CHECK (status IN ('sent','right','wrong','expired','failed')), problem text NOT NULL DEFAULT '', tries int NOT NULL DEFAULT 0, call_id bigint, expires_at timestamptz NOT NULL, right_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON order_codes(company_id, phone, created_at);

ALTER TABLE orders DROP CONSTRAINT orders_status_check, ADD CONSTRAINT orders_status_check CHECK (status IN ('pending','calling','confirmed','cancelled','change_requested','agent','no_answer','failed','review'));
ALTER TABLE orders ADD COLUMN kind text NOT NULL DEFAULT 'order' CHECK (kind IN ('order','undelivered')), ADD COLUMN parent_id bigint REFERENCES orders(id) ON DELETE CASCADE, ADD COLUMN email text NOT NULL DEFAULT '', ADD COLUMN city text NOT NULL DEFAULT '', ADD COLUMN note text NOT NULL DEFAULT '',
  ADD COLUMN risk int NOT NULL DEFAULT 0, ADD COLUMN risk_why jsonb NOT NULL DEFAULT '[]', ADD COLUMN path_id bigint REFERENCES order_paths(id) ON DELETE SET NULL,
  ADD COLUMN past_orders int NOT NULL DEFAULT 0, ADD COLUMN past_delivered int NOT NULL DEFAULT 0, ADD COLUMN past_returned int NOT NULL DEFAULT 0, ADD COLUMN past_cancelled int NOT NULL DEFAULT 0, ADD COLUMN past_unanswered int NOT NULL DEFAULT 0, ADD COLUMN day_orders int NOT NULL DEFAULT 0,
  ADD COLUMN twin_id bigint, ADD COLUMN blocked boolean NOT NULL DEFAULT false, ADD COLUMN code_ok boolean NOT NULL DEFAULT false, ADD COLUMN address_ok boolean NOT NULL DEFAULT true, ADD COLUMN address_lacks text[] NOT NULL DEFAULT '{}', ADD COLUMN old_address text NOT NULL DEFAULT '',
  ADD COLUMN offer_id bigint REFERENCES order_offers(id) ON DELETE SET NULL, ADD COLUMN offer_state text NOT NULL DEFAULT '' CHECK (offer_state IN ('','said','taken','declined')), ADD COLUMN offer_amount numeric(14,2) NOT NULL DEFAULT 0,
  ADD COLUMN delivery text NOT NULL DEFAULT '' CHECK (delivery IN ('','sent','failed','delivered','returned')), ADD COLUMN delivery_at timestamptz, ADD COLUMN delivery_note text NOT NULL DEFAULT '',
  ADD COLUMN link text UNIQUE, ADD COLUMN paid numeric(14,2) NOT NULL DEFAULT 0, ADD COLUMN asked_at timestamptz, ADD COLUMN decided_by text NOT NULL DEFAULT '';
UPDATE orders SET link=substr(replace(gen_random_uuid()::text,'-',''),1,18);
CREATE INDEX orders_phone ON orders(company_id, phone, id);
CREATE INDEX orders_number ON orders(company_id, number);
ALTER TABLE payments ADD COLUMN robo_id bigint REFERENCES orders(id) ON DELETE SET NULL;
CREATE INDEX ON payments(robo_id) WHERE robo_id IS NOT NULL;
ALTER TABLE robocall_templates ADD COLUMN wa_first_minutes int NOT NULL DEFAULT 0, ADD COLUMN address_text text NOT NULL DEFAULT '', ADD COLUMN address_ask text NOT NULL DEFAULT '', ADD COLUMN address_done text NOT NULL DEFAULT '';

ALTER TABLE recordings DROP CONSTRAINT recordings_kind_check, ADD CONSTRAINT recordings_kind_check CHECK (kind IN ('call','voicemail','address'));

CREATE FUNCTION company_zone(company bigint) RETURNS text LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$ SELECT timezone FROM companies WHERE id=company $$;

-- Signs that most shops start with. All of them can be changed.
CREATE FUNCTION usual_signs(company bigint) RETURNS void LANGUAGE sql AS $$
  INSERT INTO risk_signs(company_id,name,conds,points,position) SELECT company,n,c::jsonb,p,i FROM (VALUES
    ('Refused a parcel before','[{"f":"past_returned","o":"gt","v":1}]',35,1),
    ('Refused two parcels or more','[{"f":"past_returned","o":"gt","v":2}]',35,2),
    ('Cancelled two orders or more','[{"f":"past_cancelled","o":"gt","v":2}]',15,3),
    ('Did not answer before','[{"f":"past_unanswered","o":"gt","v":1}]',10,4),
    ('First order','[{"f":"past_orders","o":"lt","v":0}]',10,5),
    ('Address is not complete','[{"f":"address_ok","o":"is","v":"false"}]',25,6),
    ('The same order twice','[{"f":"twin","o":"is","v":"true"}]',30,7),
    ('Three orders or more in a day','[{"f":"day_orders","o":"gt","v":2}]',20,8),
    ('Ordered at night','[{"f":"hour","o":"lt","v":4}]',5,9),
    ('The phone number is proven by a code','[{"f":"code_ok","o":"is","v":"true"}]',-20,10),
    ('Two parcels or more delivered','[{"f":"past_delivered","o":"gt","v":2}]',-40,11)) v(n,c,p,i) $$;
SELECT usual_signs(id) FROM companies;
INSERT INTO order_setup(company_id) SELECT id FROM companies;
