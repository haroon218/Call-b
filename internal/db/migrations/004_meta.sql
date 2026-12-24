-- One connected asset per row: a WhatsApp number, a Facebook page (Messenger, comments, lead forms), an Instagram account or an ad account.
ALTER TABLE meta_accounts DROP CONSTRAINT meta_accounts_channel_check;
ALTER TABLE meta_accounts ADD CONSTRAINT meta_accounts_channel_check CHECK (channel IN ('whatsapp','facebook','instagram','ads'));
ALTER TABLE messages ADD COLUMN media jsonb NOT NULL DEFAULT '{}';
ALTER TABLE conversations ADD COLUMN kind text NOT NULL DEFAULT 'dm' CHECK (kind IN ('dm','comment'));
ALTER TABLE conversations ADD COLUMN context jsonb NOT NULL DEFAULT '{}';
ALTER TABLE conversations DROP CONSTRAINT conversations_account_id_peer_id_key;
ALTER TABLE conversations ADD CONSTRAINT conversations_peer UNIQUE (account_id, kind, peer_id);

CREATE TABLE wa_broadcasts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL,
  account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, template_id bigint NOT NULL REFERENCES wa_templates(id) ON DELETE CASCADE,
  variables jsonb NOT NULL DEFAULT '[]', status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','scheduled','sending','paused','finished')),
  send_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE wa_recipients (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, broadcast_id bigint NOT NULL REFERENCES wa_broadcasts(id) ON DELETE CASCADE,
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, phone text NOT NULL, name text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','delivered','read','replied','failed')), external_id text, error text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (broadcast_id, phone)
);
CREATE INDEX ON wa_recipients(external_id);
CREATE INDEX ON wa_recipients(broadcast_id, status);

CREATE TABLE ad_campaigns (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE,
  external_id text NOT NULL, name text NOT NULL, objective text NOT NULL DEFAULT '', status text NOT NULL DEFAULT '', effective_status text NOT NULL DEFAULT '',
  daily_budget numeric(14,2), lifetime_budget numeric(14,2), currency text NOT NULL DEFAULT '', synced_at timestamptz NOT NULL DEFAULT now(), UNIQUE(account_id, external_id)
);
CREATE TABLE ad_insights (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, ad_campaign_id bigint NOT NULL REFERENCES ad_campaigns(id) ON DELETE CASCADE,
  day date NOT NULL, impressions bigint NOT NULL DEFAULT 0, reach bigint NOT NULL DEFAULT 0, clicks bigint NOT NULL DEFAULT 0, spend numeric(14,2) NOT NULL DEFAULT 0, leads bigint NOT NULL DEFAULT 0, messages bigint NOT NULL DEFAULT 0, purchases bigint NOT NULL DEFAULT 0,
  UNIQUE(ad_campaign_id, day)
);
