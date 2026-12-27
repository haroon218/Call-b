-- Networks besides Meta that send leads: Google Ads, and TikTok, LinkedIn or any tool that can call an address.
CREATE TABLE networks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  kind text NOT NULL DEFAULT 'google' CHECK (kind IN ('google','tiktok','linkedin','other')), name text NOT NULL CHECK (name<>''), enabled boolean NOT NULL DEFAULT true,
  public_id text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), key_enc text NOT NULL DEFAULT '',
  tags text[] NOT NULL DEFAULT '{}', owner_id bigint REFERENCES users(id) ON DELETE SET NULL, campaign_id bigint REFERENCES campaigns(id) ON DELETE SET NULL,
  names jsonb NOT NULL DEFAULT '{}', -- their name of a field → ours, where we do not know it
  last_at timestamptz, tested_at timestamptz, problem text NOT NULL DEFAULT '', problem_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON networks(company_id);
ALTER TABLE ad_leads ALTER account_id DROP NOT NULL, ADD network_id bigint REFERENCES networks(id) ON DELETE CASCADE, ADD click text NOT NULL DEFAULT '', ADD CHECK (num_nonnulls(account_id,network_id)=1);
CREATE UNIQUE INDEX ON ad_leads(network_id, external_id) WHERE network_id IS NOT NULL;
COMMENT ON COLUMN ad_leads.click IS 'The number of the click on the ad, with which a sale can be told back to the network';
