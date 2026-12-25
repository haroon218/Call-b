-- What the platform sells: plans, subscriptions and invoices, sign-up, brands and news.

CREATE TABLE platform_setup (
  one boolean PRIMARY KEY DEFAULT true CHECK (one),
  legal_name text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '', tax_id text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', website text NOT NULL DEFAULT '', timezone text NOT NULL DEFAULT 'UTC',
  invoices_on boolean NOT NULL DEFAULT false, send_auto boolean NOT NULL DEFAULT true, number_format text NOT NULL DEFAULT 'INV-{{year}}-{{number}}', next_number int NOT NULL DEFAULT 1 CHECK (next_number > 0),
  due_days int NOT NULL DEFAULT 14 CHECK (due_days BETWEEN 0 AND 180), ahead_days int NOT NULL DEFAULT 0 CHECK (ahead_days BETWEEN 0 AND 60),
  tax_name text NOT NULL DEFAULT 'VAT', tax_rate numeric(5,2) NOT NULL DEFAULT 0 CHECK (tax_rate BETWEEN 0 AND 100), tax_included boolean NOT NULL DEFAULT false, invoice_note text NOT NULL DEFAULT '',
  remind_days int[] NOT NULL DEFAULT '{-3,1,7}', lock_after int NOT NULL DEFAULT 14 CHECK (lock_after BETWEEN 0 AND 365), trial_remind int[] NOT NULL DEFAULT '{7,3,1}',
  change_plan boolean NOT NULL DEFAULT true, change_seats boolean NOT NULL DEFAULT true, can_leave boolean NOT NULL DEFAULT true, topups boolean NOT NULL DEFAULT true, topup_min numeric(12,2) NOT NULL DEFAULT 10 CHECK (topup_min > 0),
  signup_on boolean NOT NULL DEFAULT false, signup_approve boolean NOT NULL DEFAULT false, signup_text text NOT NULL DEFAULT '', terms_url text NOT NULL DEFAULT '', privacy_url text NOT NULL DEFAULT '',
  signup_block text[] NOT NULL DEFAULT '{}', signup_tell text NOT NULL DEFAULT '', signup_pays_calls boolean NOT NULL DEFAULT true, signup_credit numeric(12,2) NOT NULL DEFAULT 0 CHECK (signup_credit >= 0), signup_deck_id bigint REFERENCES rate_decks(id) ON DELETE SET NULL
);
INSERT INTO platform_setup DEFAULT VALUES;

ALTER TABLE plans ADD COLUMN price_year numeric(12,2) NOT NULL DEFAULT 0 CHECK (price_year >= 0), ADD COLUMN setup_fee numeric(12,2) NOT NULL DEFAULT 0 CHECK (setup_fee >= 0), ADD COLUMN user_price numeric(12,2) NOT NULL DEFAULT 0 CHECK (user_price >= 0),
  ADD COLUMN channel_price numeric(12,2) NOT NULL DEFAULT 0 CHECK (channel_price >= 0), ADD COLUMN trial_days int NOT NULL DEFAULT 14 CHECK (trial_days BETWEEN 0 AND 365), ADD COLUMN public boolean NOT NULL DEFAULT false, ADD COLUMN about text NOT NULL DEFAULT '',
  ADD COLUMN points text[] NOT NULL DEFAULT '{}', ADD COLUMN best boolean NOT NULL DEFAULT false, ADD COLUMN white_label boolean NOT NULL DEFAULT false, ADD COLUMN position int NOT NULL DEFAULT 0;

ALTER TABLE companies ADD COLUMN cycle text NOT NULL DEFAULT 'month' CHECK (cycle IN ('month','year')), ADD COLUMN next_invoice date, ADD COLUMN bill_day int NOT NULL DEFAULT 1 CHECK (bill_day BETWEEN 1 AND 31), ADD COLUMN setup_paid boolean NOT NULL DEFAULT false,
  ADD COLUMN own_price numeric(12,2) CHECK (own_price >= 0), ADD COLUMN discount numeric(5,2) NOT NULL DEFAULT 0 CHECK (discount BETWEEN 0 AND 100), ADD COLUMN discount_until date, ADD COLUMN change_next jsonb, ADD COLUMN never_lock boolean NOT NULL DEFAULT false,
  ADD COLUMN lock_why text NOT NULL DEFAULT '' CHECK (lock_why IN ('','unpaid','trial','left')), ADD COLUMN locked_at timestamptz, ADD COLUMN ends_on date, ADD COLUMN leave_why text NOT NULL DEFAULT '',
  ADD COLUMN bill_name text NOT NULL DEFAULT '', ADD COLUMN bill_address text NOT NULL DEFAULT '', ADD COLUMN bill_tax_id text NOT NULL DEFAULT '', ADD COLUMN bill_email text NOT NULL DEFAULT '', ADD COLUMN own_tax_rate numeric(5,2) CHECK (own_tax_rate BETWEEN 0 AND 100),
  ADD COLUMN white_label boolean NOT NULL DEFAULT false, ADD COLUMN signed_up boolean NOT NULL DEFAULT false, ADD COLUMN trial_told int NOT NULL DEFAULT 1000;

CREATE TABLE invoices (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE SET NULL, code text NOT NULL UNIQUE, number text UNIQUE, -- a draft has no number
  kind text NOT NULL CHECK (kind IN ('plan','change','topup','own')), status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','open','paid','void','returned')),
  issued_on date, due_on date, from_on date, to_on date, currency text NOT NULL, lines jsonb NOT NULL DEFAULT '[]', plan text NOT NULL DEFAULT '',
  subtotal numeric(14,2) NOT NULL DEFAULT 0, tax_name text NOT NULL DEFAULT '', tax_rate numeric(5,2) NOT NULL DEFAULT 0, tax numeric(14,2) NOT NULL DEFAULT 0, tax_included boolean NOT NULL DEFAULT false, total numeric(14,2) NOT NULL DEFAULT 0, topup numeric(14,2) NOT NULL DEFAULT 0,
  seller jsonb NOT NULL DEFAULT '{}', bill_name text NOT NULL DEFAULT '', bill_address text NOT NULL DEFAULT '', bill_tax_id text NOT NULL DEFAULT '', bill_email text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '',
  paid_at timestamptz, paid_by text NOT NULL DEFAULT '', reference text NOT NULL DEFAULT '', reminded int[] NOT NULL DEFAULT '{}', sent_at timestamptz, opened_at timestamptz, made_by text NOT NULL DEFAULT '', per_base numeric(18,6) NOT NULL DEFAULT 1, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON invoices(company_id, id DESC);
CREATE INDEX ON invoices(due_on) WHERE status='open';
CREATE UNIQUE INDEX invoice_period ON invoices(company_id,from_on,to_on) WHERE kind='plan' AND status<>'void'; -- a period is charged once

-- The platform takes money in the same way as its companies do.
ALTER TABLE pay_methods ALTER COLUMN company_id DROP NOT NULL;
ALTER TABLE payments ALTER COLUMN company_id DROP NOT NULL, ADD COLUMN invoice_id bigint REFERENCES invoices(id) ON DELETE SET NULL;
ALTER TABLE payment_tries ALTER COLUMN company_id DROP NOT NULL;
CREATE UNIQUE INDEX pay_methods_platform ON pay_methods(name) WHERE company_id IS NULL;
CREATE INDEX ON payments(invoice_id) WHERE invoice_id IS NOT NULL;

CREATE TABLE signups (
  id bigserial PRIMARY KEY, company text NOT NULL, name text NOT NULL, email text NOT NULL, phone text NOT NULL DEFAULT '', timezone text NOT NULL DEFAULT 'UTC', country_code text NOT NULL DEFAULT '', plan_id bigint REFERENCES plans(id) ON DELETE SET NULL,
  cycle text NOT NULL DEFAULT 'month' CHECK (cycle IN ('month','year')), token_hash bytea UNIQUE, password_hash text NOT NULL DEFAULT '', status text NOT NULL DEFAULT 'new' CHECK (status IN ('new','waiting','open','refused')), made_id bigint REFERENCES companies(id) ON DELETE SET NULL,
  why text NOT NULL DEFAULT '', ip text NOT NULL DEFAULT '', came_from text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), confirmed_at timestamptz, decided_at timestamptz
);
CREATE INDEX ON signups(status, id DESC);

CREATE TABLE brands (
  id bigserial PRIMARY KEY, company_id bigint UNIQUE NULLS NOT DISTINCT REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL DEFAULT '', accent text NOT NULL DEFAULT '' CHECK (accent='' OR accent ~ '^#[0-9a-f]{6}$'), title text NOT NULL DEFAULT '', words text NOT NULL DEFAULT '',
  host text NOT NULL DEFAULT '', host_ok_at timestamptz, logo bytea, logo_mime text NOT NULL DEFAULT '', icon bytea, icon_mime text NOT NULL DEFAULT '', version int NOT NULL DEFAULT 1
);
CREATE UNIQUE INDEX ON brands(host) WHERE host<>'';
INSERT INTO brands(company_id) VALUES (NULL);

CREATE TABLE news (
  id bigserial PRIMARY KEY, title text NOT NULL, body text NOT NULL DEFAULT '', kind text NOT NULL DEFAULT 'new' CHECK (kind IN ('new','change','maintenance','problem')), live boolean NOT NULL DEFAULT false, banner boolean NOT NULL DEFAULT false,
  starts_at timestamptz NOT NULL DEFAULT now(), ends_at timestamptz, work_from timestamptz, work_to timestamptz, who text NOT NULL DEFAULT 'everyone' CHECK (who IN ('everyone','admins')), plans bigint[] NOT NULL DEFAULT '{}', companies bigint[] NOT NULL DEFAULT '{}', modules text[] NOT NULL DEFAULT '{}',
  link text NOT NULL DEFAULT '', link_text text NOT NULL DEFAULT '', by_email boolean NOT NULL DEFAULT false, mailed_at timestamptz, told_at timestamptz, made_by text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE news_seen (news_id bigint NOT NULL REFERENCES news(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, seen_at timestamptz NOT NULL DEFAULT now(), closed boolean NOT NULL DEFAULT false, PRIMARY KEY (news_id, user_id));

UPDATE roles SET permissions=permissions||'{invoices.view,invoices.edit}'::text[] WHERE 'settings.edit'=ANY(permissions) AND 'users.edit'=ANY(permissions) AND NOT 'invoices.view'=ANY(permissions);
