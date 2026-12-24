-- Ads from our own screen, audiences, lead forms and their leads, rules that watch the money, and results sent back to Meta.
CREATE TABLE ad_items (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, ad_campaign_id bigint NOT NULL REFERENCES ad_campaigns(id) ON DELETE CASCADE, external_id text NOT NULL, name text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT '', picture text NOT NULL DEFAULT '', synced_at timestamptz NOT NULL DEFAULT now(), UNIQUE(ad_campaign_id, external_id)
);
CREATE INDEX ON ad_items(company_id, external_id);
CREATE TABLE ad_audiences (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, external_id text NOT NULL DEFAULT '', name text NOT NULL,
  kind text NOT NULL DEFAULT 'group' CHECK (kind IN ('group','similar','other')), segment_id bigint REFERENCES segments(id) ON DELETE SET NULL, origin_id bigint REFERENCES ad_audiences(id) ON DELETE SET NULL, country text NOT NULL DEFAULT '', share int NOT NULL DEFAULT 1 CHECK (share BETWEEN 1 AND 10),
  daily boolean NOT NULL DEFAULT true, people int NOT NULL DEFAULT 0, size_from bigint, size_to bigint, state text NOT NULL DEFAULT 'new', problem text NOT NULL DEFAULT '', sent_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON ad_audiences(account_id, external_id) WHERE external_id<>'';
CREATE TABLE lead_forms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, external_id text NOT NULL DEFAULT '', name text NOT NULL, status text NOT NULL DEFAULT 'DRAFT',
  intro_title text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', questions jsonb NOT NULL DEFAULT '[]', privacy_url text NOT NULL DEFAULT '', thanks_title text NOT NULL DEFAULT '', thanks text NOT NULL DEFAULT '', website text NOT NULL DEFAULT '',
  tags text[] NOT NULL DEFAULT '{}', owner_id bigint REFERENCES users(id) ON DELETE SET NULL, campaign_id bigint REFERENCES campaigns(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON lead_forms(account_id, external_id) WHERE external_id<>'';
CREATE TABLE ad_leads (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, external_id text NOT NULL, form text NOT NULL DEFAULT '', ad text NOT NULL DEFAULT '', campaign text NOT NULL DEFAULT '',
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, name text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', answers jsonb NOT NULL DEFAULT '{}', problem text NOT NULL DEFAULT '', filled_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(account_id, external_id)
);
CREATE INDEX ON ad_leads(company_id, filled_at); CREATE INDEX ON ad_leads(contact_id);
CREATE TABLE ad_rules (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT true, ad_campaign_id bigint REFERENCES ad_campaigns(id) ON DELETE CASCADE,
  metric text NOT NULL CHECK (metric IN ('cost','spend','results','ctr')), op text NOT NULL CHECK (op IN ('more','less')), value numeric(14,2) NOT NULL, days int NOT NULL DEFAULT 3 CHECK (days BETWEEN 1 AND 30), min_spend numeric(14,2) NOT NULL DEFAULT 0,
  action text NOT NULL CHECK (action IN ('notify','pause','raise','lower')), percent int NOT NULL DEFAULT 20 CHECK (percent BETWEEN 1 AND 100), budget_limit numeric(14,2), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE ad_rule_runs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, rule_id bigint NOT NULL REFERENCES ad_rules(id) ON DELETE CASCADE, ad_campaign_id bigint NOT NULL REFERENCES ad_campaigns(id) ON DELETE CASCADE, text text NOT NULL, ok boolean NOT NULL DEFAULT true, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON ad_rule_runs(rule_id, ad_campaign_id, at);
ALTER TABLE meta_accounts ADD COLUMN dataset_id text NOT NULL DEFAULT '', ADD COLUMN results_since timestamptz;
CREATE TABLE ad_results (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, key text NOT NULL, event text NOT NULL, who jsonb NOT NULL DEFAULT '{}',
  amount numeric(14,2), currency text NOT NULL DEFAULT '', at timestamptz NOT NULL, status text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting','sent','failed')), tries int NOT NULL DEFAULT 0, problem text NOT NULL DEFAULT '', next_at timestamptz NOT NULL DEFAULT now(), sent_at timestamptz, UNIQUE(account_id, key)
);
CREATE INDEX ON ad_results(next_at) WHERE status='waiting';
