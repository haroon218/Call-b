-- Invoices that a company writes to its own customers. A draft can change. Once it is sent it has a number and "doc" is what the customer has;
-- after that only a credit note or a cancellation corrects it.
CREATE TABLE bills (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''),
  kind text NOT NULL DEFAULT 'invoice' CHECK (kind IN ('invoice','credit')), number int NOT NULL DEFAULT 0, label text NOT NULL DEFAULT '', title text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','open','paid','void')), credit_of bigint REFERENCES bills(id) ON DELETE SET NULL,
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, deal_id bigint REFERENCES deals(id) ON DELETE SET NULL, quote_id bigint REFERENCES quotes(id) ON DELETE SET NULL, plan_id bigint, owner_id bigint REFERENCES users(id) ON DELETE SET NULL,
  currency text NOT NULL DEFAULT 'USD', lang text NOT NULL DEFAULT 'en', items jsonb NOT NULL DEFAULT '[]', discount numeric(6,3) NOT NULL DEFAULT 0, tax numeric(5,2) NOT NULL DEFAULT 0, tax_in boolean NOT NULL DEFAULT false,
  intro text NOT NULL DEFAULT '', terms text NOT NULL DEFAULT '', notes text NOT NULL DEFAULT '', date date, due date, ref text NOT NULL DEFAULT '', period text NOT NULL DEFAULT '', remind boolean NOT NULL DEFAULT true,
  doc jsonb, total numeric(14,2) NOT NULL DEFAULT 0, paid numeric(14,2) NOT NULL DEFAULT 0, credited numeric(14,2) NOT NULL DEFAULT 0,
  to_email text NOT NULL DEFAULT '', sent_at timestamptz, opened_at timestamptz, seen_at timestamptz, opens int NOT NULL DEFAULT 0, reminded int NOT NULL DEFAULT 0, reminded_at timestamptz, late_told boolean NOT NULL DEFAULT false, paid_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX bills_number ON bills(company_id,kind,number) WHERE number>0;
CREATE INDEX ON bills(company_id,status,due); CREATE INDEX ON bills(contact_id); CREATE INDEX ON bills(deal_id); CREATE INDEX ON bills(quote_id); CREATE INDEX ON bills(plan_id); CREATE INDEX ON bills(credit_of);
CREATE TABLE bill_events (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, bill_id bigint NOT NULL REFERENCES bills(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(),
  kind text NOT NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, who text NOT NULL DEFAULT '', note text NOT NULL DEFAULT ''
);
CREATE INDEX ON bill_events(bill_id,id);
-- The same invoice again and again: a fee for care, rent, a subscription.
CREATE TABLE bill_plans (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, title text NOT NULL, contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE, deal_id bigint REFERENCES deals(id) ON DELETE SET NULL,
  quote_id bigint REFERENCES quotes(id) ON DELETE SET NULL, owner_id bigint REFERENCES users(id) ON DELETE SET NULL,
  every text NOT NULL DEFAULT 'month' CHECK (every IN ('week','month','quarter','half','year')), first_on date NOT NULL, next_on date, ends_on date, made int NOT NULL DEFAULT 0, most int,
  send boolean NOT NULL DEFAULT false, status text NOT NULL DEFAULT 'on' CHECK (status IN ('on','paused','ended')), due_days int NOT NULL DEFAULT 14, problem text NOT NULL DEFAULT '',
  currency text NOT NULL DEFAULT 'USD', lang text NOT NULL DEFAULT 'en', items jsonb NOT NULL DEFAULT '[]', discount numeric(6,3) NOT NULL DEFAULT 0, tax numeric(5,2) NOT NULL DEFAULT 0, tax_in boolean NOT NULL DEFAULT false,
  intro text NOT NULL DEFAULT '', terms text NOT NULL DEFAULT '', notes text NOT NULL DEFAULT '', total numeric(14,2) NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON bill_plans(company_id,status,next_on); CREATE INDEX ON bill_plans(contact_id); CREATE INDEX ON bill_plans(deal_id); CREATE INDEX ON bill_plans(quote_id);
ALTER TABLE bills ADD FOREIGN KEY (plan_id) REFERENCES bill_plans(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX bills_plan_day ON bills(plan_id,date) WHERE plan_id IS NOT NULL AND kind='invoice';
CREATE TABLE bill_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, prefix text NOT NULL DEFAULT 'INV-', credit_prefix text NOT NULL DEFAULT 'CN-', start_no int NOT NULL DEFAULT 1001, due_days int NOT NULL DEFAULT 14,
  intro text NOT NULL DEFAULT '', terms text NOT NULL DEFAULT '', remind_days int[] NOT NULL DEFAULT '{-3,1,7,14}', on_quote text NOT NULL DEFAULT 'draft' CHECK (on_quote IN ('no','draft','send')), repeat_quote text NOT NULL DEFAULT 'draft' CHECK (repeat_quote IN ('no','draft','send')),
  attach boolean NOT NULL DEFAULT true, thanks boolean NOT NULL DEFAULT true
);
ALTER TABLE payments ADD COLUMN bill_id bigint REFERENCES bills(id) ON DELETE SET NULL, ADD COLUMN by_hand text NOT NULL DEFAULT '';
CREATE INDEX ON payments(bill_id) WHERE bill_id IS NOT NULL;
UPDATE roles SET permissions=permissions||ARRAY['bills.view','bills.edit'] WHERE 'deals.edit'=ANY(permissions) AND 'reports.view'=ANY(permissions) AND NOT 'bills.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||ARRAY['bills.view'] WHERE 'deals.view'=ANY(permissions) AND 'payments.view'=ANY(permissions) AND NOT 'bills.view'=ANY(permissions);
