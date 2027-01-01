-- Phone numbers that companies take by themselves and pay for every month.
CREATE TABLE num_setup (one boolean PRIMARY KEY DEFAULT true CHECK (one), shop_on boolean NOT NULL DEFAULT false, rest_days int NOT NULL DEFAULT 30 CHECK (rest_days BETWEEN 0 AND 365), max_numbers int NOT NULL DEFAULT 0 CHECK (max_numbers BETWEEN 0 AND 100000), intro text NOT NULL DEFAULT '');
INSERT INTO num_setup DEFAULT VALUES;
CREATE TABLE num_groups (
  id bigserial PRIMARY KEY, name text NOT NULL, country text NOT NULL DEFAULT '', city text NOT NULL DEFAULT '', kind text NOT NULL DEFAULT 'local' CHECK (kind IN ('local','mobile','national','tollfree')),
  currency text NOT NULL DEFAULT 'USD', setup numeric(14,4) NOT NULL DEFAULT 0 CHECK (setup>=0), rent numeric(14,4) NOT NULL DEFAULT 0 CHECK (rent>=0), cost numeric(14,4) NOT NULL DEFAULT 0 CHECK (cost>=0),
  check_first boolean NOT NULL DEFAULT false, papers text NOT NULL DEFAULT '', for_sale boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE numbers ADD COLUMN group_id bigint REFERENCES num_groups(id) ON DELETE SET NULL, ADD COLUMN own_rent numeric(14,4) CHECK (own_rent>=0), ADD COLUMN taken_on date, ADD COLUMN paid_to date, ADD COLUMN ends_on date, ADD COLUMN rest_until date;
CREATE INDEX ON numbers(company_id); CREATE INDEX ON numbers(group_id);
UPDATE numbers SET taken_on=created_at::date,paid_to=platform_day() WHERE company_id IS NOT NULL;
CREATE TABLE num_orders (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, number_id bigint REFERENCES numbers(id) ON DELETE SET NULL, number text NOT NULL, label text NOT NULL DEFAULT '',
  request_id bigint REFERENCES prov_requests(id) ON DELETE SET NULL, state text NOT NULL DEFAULT 'asked' CHECK (state IN ('asked','given','refused','withdrawn')), user_id bigint REFERENCES users(id) ON DELETE SET NULL, name text NOT NULL,
  answer text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now(), decided_at timestamptz, decided_name text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX num_orders_asked ON num_orders(number_id) WHERE state='asked'; CREATE INDEX ON num_orders(company_id, id DESC);
CREATE TABLE num_log (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE SET NULL, number_id bigint, number text NOT NULL, group_name text NOT NULL DEFAULT '', what text NOT NULL CHECK (what IN ('taken','paid','ends','stays','back')),
  amount numeric(14,4), currency text NOT NULL DEFAULT '', usd numeric(14,4), cost_usd numeric(14,4), from_on date, to_on date, by text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON num_log(company_id, id DESC); CREATE INDEX ON num_log(what, at);
REVOKE ALL ON num_setup, num_groups, num_orders, num_log FROM sy_app; -- only the server itself
ALTER TABLE ledger DROP CONSTRAINT ledger_kind_check, ADD CONSTRAINT ledger_kind_check CHECK (kind IN ('topup','call','refund','correction','ai','sms','number','customer'));
ALTER TABLE invoices DROP CONSTRAINT invoices_kind_check, ADD CONSTRAINT invoices_kind_check CHECK (kind IN ('plan','change','topup','own','numbers','reseller'));

-- A number that changes hands starts afresh, whoever moves it: the shop, an administrator, or a company that is deleted.
CREATE FUNCTION number_moves() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE who text := coalesce(current_setting('sy.by',true),''); g text := coalesce((SELECT name FROM num_groups WHERE id=NEW.group_id),'');
BEGIN
  IF TG_OP='INSERT' THEN
    IF NEW.company_id IS NOT NULL THEN NEW.taken_on := coalesce(NEW.taken_on,platform_day()); NEW.paid_to := coalesce(NEW.paid_to,platform_day()); END IF;
    RETURN NEW;
  END IF;
  IF NEW.company_id IS NOT DISTINCT FROM OLD.company_id THEN RETURN NEW; END IF;
  IF OLD.company_id IS NOT NULL THEN
    NEW.label := ''; NEW.dest_type := ''; NEW.dest_id := NULL; NEW.own_rent := NULL;
    INSERT INTO num_log(company_id,number_id,number,group_name,what,by) SELECT id,OLD.id,OLD.number,g,'back',who FROM companies WHERE id=OLD.company_id;
  END IF;
  NEW.ends_on := NULL;
  IF NEW.company_id IS NULL THEN
    NEW.taken_on := NULL; NEW.paid_to := NULL; NEW.rest_until := CASE WHEN NEW.group_id IS NOT NULL THEN platform_day()+(SELECT rest_days FROM num_setup) END;
  ELSE
    NEW.taken_on := platform_day(); NEW.paid_to := platform_day(); NEW.rest_until := NULL;
    INSERT INTO num_log(company_id,number_id,number,group_name,what,by) VALUES(NEW.company_id,NEW.id,NEW.number,g,'taken',who);
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER number_moves BEFORE INSERT OR UPDATE OF company_id ON numbers FOR EACH ROW EXECUTE FUNCTION number_moves();
UPDATE roles SET permissions=permissions||ARRAY['numbers.buy'] WHERE 'telephony.edit'=ANY(permissions) AND 'invoices.edit'=ANY(permissions) AND NOT 'numbers.buy'=ANY(permissions);
