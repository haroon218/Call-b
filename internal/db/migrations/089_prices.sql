-- Exchange rates that come by themselves, own rates of a company, and price lists for customers.
ALTER TABLE currencies ADD fixed boolean NOT NULL DEFAULT false, ADD source text NOT NULL DEFAULT 'hand', ADD updated_at timestamptz NOT NULL DEFAULT now();
CREATE TABLE currency_days ( code text NOT NULL, day date NOT NULL, per_base numeric(18,6) NOT NULL, PRIMARY KEY (code,day) );
INSERT INTO currency_days SELECT code,(now() AT TIME ZONE 'UTC')::date,per_base FROM currencies;
CREATE FUNCTION currency_day() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  INSERT INTO currency_days(code,day,per_base) VALUES(NEW.code,(now() AT TIME ZONE 'UTC')::date,NEW.per_base) ON CONFLICT (code,day) DO UPDATE SET per_base=excluded.per_base; RETURN NEW; END $$;
CREATE TRIGGER currency_day AFTER INSERT OR UPDATE ON currencies FOR EACH ROW EXECUTE FUNCTION currency_day();
-- Where the platform gets its rates. held: changes that are too large to be taken without a look.
CREATE TABLE rate_source (
  one boolean PRIMARY KEY DEFAULT true CHECK (one), kind text NOT NULL DEFAULT 'hand' CHECK (kind IN ('hand','open','ecb','own')), url text NOT NULL DEFAULT '', hour int NOT NULL DEFAULT 5 CHECK (hour BETWEEN 0 AND 23), most numeric(5,1) NOT NULL DEFAULT 20 CHECK (most BETWEEN 1 AND 500),
  every_code boolean NOT NULL DEFAULT true, tried_at timestamptz, done_at timestamptz, problem text NOT NULL DEFAULT '', held jsonb NOT NULL DEFAULT '[]'
);
INSERT INTO rate_source DEFAULT VALUES;
GRANT SELECT ON currency_days TO sy_app; GRANT SELECT,INSERT,UPDATE,DELETE ON currency_days,rate_source TO sy_sys;
REVOKE ALL ON rate_source FROM sy_app;

-- One unit of the currency in the money of the company ("home" at that time).
CREATE TABLE company_rates (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL CHECK (code ~ '^[A-Z]{3}$'), home text NOT NULL, rate numeric(24,10) NOT NULL CHECK (rate > 0), user_id bigint REFERENCES users(id) ON DELETE SET NULL, updated_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (company_id,code)
);
-- How much one unit of a currency is in another one. 0: we do not know. The own rates of the company in this transaction come first.
CREATE OR REPLACE FUNCTION money_rate(a text, b text) RETURNS float8 LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=public AS $$
DECLARE co bigint; h text; va float8; vb float8; one float8; BEGIN
  IF a=b OR a='' THEN RETURN 1; END IF;
  co:=nullif(current_setting('app.company_id',true),'')::bigint;
  IF co IS NOT NULL AND EXISTS (SELECT 1 FROM company_rates WHERE company_id=co) THEN
    h:=home_currency(co);
    one:=(SELECT 1/per_base FROM currencies WHERE code=h);
    va:=CASE WHEN a=h THEN coalesce(one,1) ELSE (SELECT rate FROM company_rates WHERE company_id=co AND code=a AND home=h)*coalesce(one,1) END;
    vb:=CASE WHEN b=h THEN coalesce(one,1) ELSE (SELECT rate FROM company_rates WHERE company_id=co AND code=b AND home=h)*coalesce(one,1) END;
    IF one IS NULL THEN RETURN coalesce(va/vb,0); END IF; -- the platform does not know this currency at all
  END IF;
  va:=coalesce(va,(SELECT 1/per_base FROM currencies WHERE code=a)); vb:=coalesce(vb,(SELECT 1/per_base FROM currencies WHERE code=b));
  RETURN coalesce(va/vb,0); END $$;

CREATE TABLE price_lists (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'), active boolean NOT NULL DEFAULT true,
  base text NOT NULL DEFAULT 'price' CHECK (base IN ('price','cost','list','none')), base_id bigint REFERENCES price_lists(id) ON DELETE RESTRICT, change numeric(7,2) NOT NULL DEFAULT 0 CHECK (change BETWEEN -100 AND 10000),
  round_to numeric(12,2) NOT NULL DEFAULT 0 CHECK (round_to >= 0), round_less numeric(12,2) NOT NULL DEFAULT 0 CHECK (round_less >= 0),
  who text NOT NULL DEFAULT 'chosen' CHECK (who IN ('chosen','groups','everybody')), segment_ids bigint[] NOT NULL DEFAULT '{}', rank int NOT NULL DEFAULT 0, starts_on date, ends_on date, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id,name)
);
CREATE TABLE price_items (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, list_id bigint NOT NULL REFERENCES price_lists(id) ON DELETE CASCADE, product_id bigint NOT NULL REFERENCES products(id) ON DELETE CASCADE,
  from_qty numeric(14,3) NOT NULL DEFAULT 0 CHECK (from_qty >= 0), way text NOT NULL DEFAULT 'price' CHECK (way IN ('price','off')), value numeric(14,2) NOT NULL CHECK (value >= 0 AND (way='price' OR value<=100)), UNIQUE (list_id,product_id,from_qty)
);
CREATE INDEX ON price_items(product_id);
ALTER TABLE products ADD cost numeric(14,2) CHECK (cost >= 0);
ALTER TABLE contacts ADD price_list_id bigint REFERENCES price_lists(id) ON DELETE SET NULL;
ALTER TABLE organizations ADD price_list_id bigint REFERENCES price_lists(id) ON DELETE SET NULL;
CREATE INDEX ON contacts(price_list_id) WHERE price_list_id IS NOT NULL; CREATE INDEX ON organizations(price_list_id) WHERE price_list_id IS NOT NULL;
UPDATE roles SET permissions=permissions||ARRAY['prices.edit'] WHERE 'settings.edit'=ANY(permissions) AND 'deals.edit'=ANY(permissions) AND NOT 'prices.edit'=ANY(permissions);

GRANT SELECT ON currencies,currency_days TO sy_app; -- rates are the same for everybody and no secret
