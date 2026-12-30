-- Commissions: what people earn from what they sell. Months that were approved never change; what changes later comes as a correction in the next open month.
CREATE TABLE comm_plans (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true,
  what text NOT NULL CHECK (what IN ('deal_won','bill_sent','bill_paid','order_confirmed','order_delivered','chat_sale','call_success','meeting_held')),
  everybody boolean NOT NULL DEFAULT false, user_ids bigint[] NOT NULL DEFAULT '{}', team_ids bigint[] NOT NULL DEFAULT '{}',
  pay text NOT NULL DEFAULT 'percent' CHECK (pay IN ('percent','fixed')), rate numeric(14,4) NOT NULL DEFAULT 0 CHECK (rate>=0),
  steps jsonb NOT NULL DEFAULT '[]', step_by text NOT NULL DEFAULT 'amount' CHECK (step_by IN ('amount','count','goal')), step_whole boolean NOT NULL DEFAULT false, goal numeric(14,2) NOT NULL DEFAULT 0, goals jsonb NOT NULL DEFAULT '[]',
  every text NOT NULL DEFAULT 'month' CHECK (every IN ('month','quarter','year')), most numeric(14,2) NOT NULL DEFAULT 0, lead_share numeric(6,3) NOT NULL DEFAULT 0,
  min_amount numeric(14,2) NOT NULL DEFAULT 0, pipeline_id bigint REFERENCES pipelines(id) ON DELETE SET NULL, without_tax boolean NOT NULL DEFAULT true, wait_days int NOT NULL DEFAULT 0,
  starts_on date NOT NULL DEFAULT current_date, ends_on date, rules_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON comm_plans(company_id);
COMMENT ON COLUMN comm_plans.steps IS '[{from, rate}]: from this sum, number or percentage of the goal the rate is another';
COMMENT ON COLUMN comm_plans.goals IS '[{user_id, goal}]: who has another goal than the plan';
COMMENT ON COLUMN comm_plans.rules_at IS 'When the numbers changed. Months approved before keep their old numbers.';
-- Several people share one deal or invoice.
CREATE TABLE comm_shares (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('deals','bills')), row_id bigint NOT NULL,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, percent numeric(6,3) NOT NULL CHECK (percent>0 AND percent<=100), UNIQUE (kind,row_id,user_id)
);
CREATE INDEX ON comm_shares(company_id,kind,row_id);
CREATE TABLE comm_lines (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, month date NOT NULL,
  plan_id bigint REFERENCES comm_plans(id) ON DELETE SET NULL, plan text NOT NULL DEFAULT '', what text NOT NULL DEFAULT '', ref_id bigint NOT NULL DEFAULT 0, role text NOT NULL DEFAULT 'own' CHECK (role IN ('own','lead','hand')), from_user bigint REFERENCES users(id) ON DELETE SET NULL,
  fix boolean NOT NULL DEFAULT false, about text NOT NULL DEFAULT '', path text NOT NULL DEFAULT '', at timestamptz NOT NULL, base numeric(14,2) NOT NULL DEFAULT 0, share numeric(6,3) NOT NULL DEFAULT 100, rate numeric(14,4) NOT NULL DEFAULT 0, percent boolean NOT NULL DEFAULT true,
  amount numeric(14,2) NOT NULL, cut boolean NOT NULL DEFAULT false, by_user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  question text NOT NULL DEFAULT '', asked_at timestamptz, answer text NOT NULL DEFAULT '', answered_by bigint REFERENCES users(id) ON DELETE SET NULL, answered_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON comm_lines(company_id,month,user_id); CREATE INDEX ON comm_lines(user_id,month);
CREATE UNIQUE INDEX comm_lines_key ON comm_lines(company_id,plan_id,user_id,role,what,ref_id,coalesce(from_user,0),month,fix) WHERE role<>'hand';
-- A month of one person that was approved. Without a row it is open.
CREATE TABLE comm_months (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, month date NOT NULL,
  state text NOT NULL DEFAULT 'approved' CHECK (state IN ('approved','paid')), total numeric(14,2) NOT NULL, currency text NOT NULL, approved_by bigint REFERENCES users(id) ON DELETE SET NULL, approved_at timestamptz NOT NULL DEFAULT now(),
  paid_on date, paid_ref text NOT NULL DEFAULT '', paid_by bigint REFERENCES users(id) ON DELETE SET NULL, UNIQUE (user_id,month)
);
CREATE INDEX ON comm_months(company_id,month);
-- Who confirmed an order by hand.
ALTER TABLE orders ADD by_user_id bigint REFERENCES users(id) ON DELETE SET NULL;
-- The amount as it was first counted: another exchange rate tomorrow does not change what somebody earned.
ALTER TABLE comm_lines ADD orig numeric(14,2) NOT NULL DEFAULT 0, ADD cur text NOT NULL DEFAULT '', ADD value numeric(14,2) NOT NULL DEFAULT 0;
UPDATE roles SET permissions=permissions||ARRAY['commissions.view','commissions.edit'] WHERE 'settings.edit'=ANY(permissions) AND 'users.edit'=ANY(permissions) AND NOT 'commissions.view'=ANY(permissions);
