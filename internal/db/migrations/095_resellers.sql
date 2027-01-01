-- A reseller is a company that has companies of its own as customers: it sells the plans, calls and numbers of the platform at its own
-- prices, writes its own invoices, and pays the platform a wholesale price for everything its customers use.

CREATE TABLE resellers (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
  active boolean NOT NULL DEFAULT true,
  -- the terms of the platform
  plan_off numeric(5,2) NOT NULL DEFAULT 20 CHECK (plan_off BETWEEN 0 AND 100), usage_off numeric(5,2) NOT NULL DEFAULT 20 CHECK (usage_off BETWEEN 0 AND 100), number_off numeric(5,2) NOT NULL DEFAULT 20 CHECK (number_off BETWEEN 0 AND 100),
  deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL, plan_ids bigint[] NOT NULL DEFAULT '{}', max_companies int NOT NULL DEFAULT 0 CHECK (max_companies>=0), may_enter boolean NOT NULL DEFAULT true,
  -- what the reseller decides
  legal_name text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '', tax_id text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', website text NOT NULL DEFAULT '',
  number_format text NOT NULL DEFAULT '{{year}}-{{number}}', next_number int NOT NULL DEFAULT 1, due_days int NOT NULL DEFAULT 7, ahead_days int NOT NULL DEFAULT 0, tax_name text NOT NULL DEFAULT '', tax_rate numeric(6,3) NOT NULL DEFAULT 0, tax_included boolean NOT NULL DEFAULT false,
  invoice_note text NOT NULL DEFAULT '', send_auto boolean NOT NULL DEFAULT true, remind_days int[] NOT NULL DEFAULT '{-3,1,7}', lock_after int NOT NULL DEFAULT 14,
  change_plan boolean NOT NULL DEFAULT true, change_seats boolean NOT NULL DEFAULT true, can_leave boolean NOT NULL DEFAULT false, topups boolean NOT NULL DEFAULT true, topup_min numeric(12,2) NOT NULL DEFAULT 10,
  call_up numeric(6,2) NOT NULL DEFAULT 30 CHECK (call_up BETWEEN 0 AND 1000), number_up numeric(6,2) NOT NULL DEFAULT 0 CHECK (number_up BETWEEN 0 AND 1000),
  own_help boolean NOT NULL DEFAULT true, help_email text NOT NULL DEFAULT '', help_intro text NOT NULL DEFAULT '', help_topics text[] NOT NULL DEFAULT '{}',
  created_at timestamptz NOT NULL DEFAULT now());

CREATE TABLE reseller_prices (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, plan_id bigint NOT NULL REFERENCES plans(id) ON DELETE CASCADE, PRIMARY KEY (company_id,plan_id),
  name text NOT NULL DEFAULT '', about text NOT NULL DEFAULT '', price_month numeric(12,2) NOT NULL DEFAULT 0, price_year numeric(12,2) NOT NULL DEFAULT 0, setup_fee numeric(12,2) NOT NULL DEFAULT 0, user_price numeric(12,2) NOT NULL DEFAULT 0, channel_price numeric(12,2) NOT NULL DEFAULT 0, on_sale boolean NOT NULL DEFAULT true);

ALTER TABLE companies ADD reseller_id bigint REFERENCES companies(id) ON DELETE RESTRICT CHECK (reseller_id<>id), ADD call_up numeric(6,2) CHECK (call_up BETWEEN 0 AND 1000), ADD resold_to date;
CREATE INDEX ON companies(reseller_id) WHERE reseller_id IS NOT NULL;

-- what a reseller owes for its customers and did not pay from a balance: the plans day by day, and the use when it has no balance
CREATE TABLE reseller_items (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, customer_id bigint REFERENCES companies(id) ON DELETE SET NULL, customer text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('plan','setup','number','call','sms','ai')), what text NOT NULL DEFAULT '', month date NOT NULL, days int NOT NULL DEFAULT 0, amount numeric(16,6) NOT NULL DEFAULT 0, currency text NOT NULL,
  billed_id bigint REFERENCES invoices(id) ON DELETE SET NULL);
CREATE UNIQUE INDEX reseller_open ON reseller_items(company_id,customer_id,kind,what,month) WHERE billed_id IS NULL;
CREATE INDEX ON reseller_items(company_id,month);
REVOKE ALL ON resellers,reseller_prices,reseller_items FROM sy_app;

-- what a reseller paid in all ways, for its own report and for the one of the platform
CREATE TABLE reseller_costs (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, customer_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, day date NOT NULL, kind text NOT NULL, amount numeric(16,6) NOT NULL DEFAULT 0, usd numeric(16,6) NOT NULL DEFAULT 0, sold numeric(16,6) NOT NULL DEFAULT 0,
  PRIMARY KEY (company_id,customer_id,day,kind));
REVOKE ALL ON reseller_costs FROM sy_app;

-- No reference: a company keeps the invoices of a reseller that is gone, and they never count as those of the platform.
ALTER TABLE invoices ADD reseller_id bigint;
ALTER TABLE invoices DROP CONSTRAINT invoices_number_key;
CREATE UNIQUE INDEX invoices_number_key ON invoices(coalesce(reseller_id,0),number);
CREATE INDEX ON invoices(reseller_id,id DESC) WHERE reseller_id IS NOT NULL;

ALTER TABLE call_charges ADD reseller_id bigint, ADD whole_minute numeric(14,6), ADD whole_fee numeric(14,6), ADD whole numeric(16,6) NOT NULL DEFAULT 0;

ALTER TABLE prov_requests ADD reseller_id bigint REFERENCES companies(id) ON DELETE SET NULL;
ALTER TABLE prov_access ADD reseller_id bigint REFERENCES companies(id) ON DELETE CASCADE;
ALTER TABLE prov_visits ADD reseller_id bigint REFERENCES companies(id) ON DELETE SET NULL;

-- how much more a customer of a reseller pays for a number, and how much of it the platform gets
CREATE FUNCTION num_up(c bigint) RETURNS numeric LANGUAGE sql STABLE AS 'SELECT coalesce((SELECT 1+r.number_up/100 FROM companies k JOIN resellers r ON r.company_id=k.reseller_id WHERE k.id=c),1)';
CREATE FUNCTION num_share(c bigint) RETURNS numeric LANGUAGE sql STABLE AS 'SELECT coalesce((SELECT (1-r.number_off/100)/(1+r.number_up/100) FROM companies k JOIN resellers r ON r.company_id=k.reseller_id WHERE k.id=c),1)';

UPDATE roles SET permissions=array_append(permissions,'reseller.manage') WHERE is_system AND 'settings.edit'=ANY(permissions) AND 'users.edit'=ANY(permissions) AND NOT 'reseller.manage'=ANY(permissions);
DROP INDEX prov_access_asked, prov_access_live;
CREATE UNIQUE INDEX prov_access_asked ON prov_access(company_id,coalesce(reseller_id,0)) WHERE state='asked';
CREATE UNIQUE INDEX prov_access_live ON prov_access(company_id,coalesce(reseller_id,0)) WHERE state='live';
DROP INDEX ledger_charge_id_coalesce_idx;
CREATE UNIQUE INDEX ledger_charge ON ledger(charge_id,company_id,coalesce(client_id,0)) WHERE charge_id IS NOT NULL; -- a call is charged once to everybody who pays for it

-- A reseller and its customers count in one currency, and the use of a customer is always paid from a balance: otherwise nobody would pay the
-- platform for it. Whether a company is a reseller stands in resellers; the module follows, whatever plan the company has.
CREATE FUNCTION reseller_rules() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
BEGIN
  IF NEW.reseller_id IS NOT NULL THEN
    SELECT billing_currency,true INTO NEW.billing_currency,NEW.billing_on FROM companies WHERE id=NEW.reseller_id;
  END IF;
  NEW.modules := array_remove(NEW.modules,'reseller');
  IF EXISTS (SELECT 1 FROM resellers WHERE company_id=NEW.id AND active) THEN NEW.modules := array_append(NEW.modules,'reseller'); END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER reseller_rules BEFORE INSERT OR UPDATE OF reseller_id,billing_currency,billing_on,modules ON companies FOR EACH ROW EXECUTE FUNCTION reseller_rules();

-- what a company can still use: its own balance, and that of its reseller when it has one
CREATE FUNCTION can_use(c bigint) RETURNS numeric LANGUAGE sql STABLE AS 'SELECT least(k.balance+k.credit_limit,CASE WHEN r.billing_on THEN r.balance+r.credit_limit END) FROM companies k LEFT JOIN companies r ON r.id=k.reseller_id WHERE k.id=c';
