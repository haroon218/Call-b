-- Posts on LinkedIn, TikTok, YouTube and Google Business, and the reviews on Google.
ALTER TABLE net_apps DROP CONSTRAINT net_apps_provider_check, ADD CHECK (provider IN ('google','linkedin','linkedin_pages','tiktok'));
CREATE TABLE net_channels (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, login_id bigint REFERENCES net_logins(id) ON DELETE SET NULL,
  kind text NOT NULL CHECK (kind IN ('linkedin','tiktok','youtube','business')), remote text NOT NULL, name text NOT NULL, image text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true,
  problem text NOT NULL DEFAULT '', looked_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, kind, remote)
);
COMMENT ON TABLE net_channels IS 'A LinkedIn page, a TikTok account, a YouTube channel or a place on Google Maps';
ALTER TABLE post_targets ALTER account_id DROP NOT NULL, ADD channel_id bigint REFERENCES net_channels(id) ON DELETE CASCADE, ADD options jsonb NOT NULL DEFAULT '{}', ADD CHECK (num_nonnulls(account_id,channel_id)=1), ADD UNIQUE (post_id, channel_id);
ALTER TABLE reviews ADD channel_id bigint REFERENCES net_channels(id) ON DELETE CASCADE;
