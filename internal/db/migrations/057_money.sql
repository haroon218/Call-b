-- Marketing plans with their budget and cost, who gets the credit for a sale, approval before something goes out, and people who get nothing, to compare.
CREATE TABLE mkt_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, credit text NOT NULL DEFAULT 'last' CHECK (credit IN ('first','last','equal','ends')), days int NOT NULL DEFAULT 7 CHECK (days BETWEEN 1 AND 180),
  margin numeric(5,2) NOT NULL DEFAULT 100 CHECK (margin BETWEEN 1 AND 100), mail_price numeric(12,4) NOT NULL DEFAULT 0 CHECK (mail_price>=0),
  sms_price numeric(12,4) NOT NULL DEFAULT 0 CHECK (sms_price>=0), call_price numeric(12,4) NOT NULL DEFAULT 0 CHECK (call_price>=0),
  approve text[] NOT NULL DEFAULT '{}', approve_from int NOT NULL DEFAULT 0 CHECK (approve_from>=0), two_people boolean NOT NULL DEFAULT false,
  hold_pct int NOT NULL DEFAULT 0 CHECK (hold_pct BETWEEN 0 AND 50), hold_no int NOT NULL DEFAULT 1, hold_since timestamptz
);
COMMENT ON COLUMN mkt_setup.days IS 'A sale counts for what reached the customer in so many days before it';
COMMENT ON COLUMN mkt_setup.margin IS 'What is left of a sale after the goods, in percent';
COMMENT ON COLUMN mkt_setup.mail_price IS 'For a thousand emails';
COMMENT ON COLUMN mkt_setup.sms_price IS 'For one part of a text, where the platform charges nothing for it';
COMMENT ON COLUMN mkt_setup.call_price IS 'For one minute of a robo call, where the platform charges nothing for it';
COMMENT ON COLUMN mkt_setup.two_people IS 'Also somebody who may approve needs a second person';
COMMENT ON COLUMN mkt_setup.hold_pct IS 'So many percent of all customers get no marketing at all, to compare';
CREATE TABLE mkt_plans (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', goal text NOT NULL DEFAULT 'sales' CHECK (goal IN ('sales','orders','leads')), target numeric(14,2) NOT NULL DEFAULT 0 CHECK (target>=0),
  starts date NOT NULL, ends date NOT NULL, budget numeric(14,2) NOT NULL DEFAULT 0 CHECK (budget>=0), stop_at_budget boolean NOT NULL DEFAULT false, owner_id bigint REFERENCES users(id) ON DELETE SET NULL,
  color int NOT NULL DEFAULT 1, told int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), CHECK (ends>=starts AND ends<starts+800)
);
COMMENT ON COLUMN mkt_plans.told IS 'The share of the budget that people were told about: 80 or 100';
CREATE INDEX ON mkt_plans(company_id,starts);
CREATE TABLE mkt_parts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, plan_id bigint NOT NULL REFERENCES mkt_plans(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('campaign','broadcast','series','ad','post','link','form','coupon','utm','source')), ref text NOT NULL CHECK (ref<>''), UNIQUE (company_id,kind,ref)
);
COMMENT ON COLUMN mkt_parts.ref IS 'The number of the thing, or the word in the address of a visit';
CREATE INDEX ON mkt_parts(plan_id);
CREATE TABLE mkt_costs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, plan_id bigint REFERENCES mkt_plans(id) ON DELETE SET NULL, name text NOT NULL,
  kind text NOT NULL DEFAULT 'other' CHECK (kind IN ('ads','agency','people','print','event','goods','software','other')), amount numeric(14,2) NOT NULL CHECK (amount>=0), day date NOT NULL, until date, created_at timestamptz NOT NULL DEFAULT now(), CHECK (until IS NULL OR until>=day)
);
CREATE INDEX ON mkt_costs(company_id,day); CREATE INDEX ON mkt_costs(plan_id);
CREATE TABLE mkt_days (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, day date NOT NULL, until date, yearly boolean NOT NULL DEFAULT false, CHECK (until IS NULL OR until>=day AND until<day+60)
);
CREATE INDEX ON mkt_days(company_id);
CREATE TABLE mkt_checks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('campaign','broadcast','post')), ref bigint NOT NULL, name text NOT NULL DEFAULT '', people int NOT NULL DEFAULT 0,
  print text NOT NULL, state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','approved','returned','withdrawn')), asked_by bigint REFERENCES users(id) ON DELETE SET NULL, asked_at timestamptz NOT NULL DEFAULT now(), note text NOT NULL DEFAULT '',
  by_id bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz, answer text NOT NULL DEFAULT ''
);
COMMENT ON COLUMN mkt_checks.print IS 'What was shown when it was asked or approved. After a change it needs a new approval';
CREATE UNIQUE INDEX ON mkt_checks(company_id,kind,ref) WHERE state='waiting';
CREATE INDEX ON mkt_checks(company_id,kind,ref,id DESC); CREATE INDEX ON mkt_checks(company_id,state,id DESC);
CREATE TABLE mkt_held (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL, ref bigint NOT NULL, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (kind,ref,contact_id)
);
CREATE INDEX ON mkt_held(contact_id);
ALTER TABLE outreach ADD COLUMN hold_share int NOT NULL DEFAULT 0 CHECK (hold_share BETWEEN 0 AND 50);
ALTER TABLE wa_broadcasts ADD COLUMN hold_share int NOT NULL DEFAULT 0 CHECK (hold_share BETWEEN 0 AND 50);
CREATE INDEX ON sms(person_id) WHERE person_id IS NOT NULL;

-- The same people for the same seed, spread evenly.
CREATE FUNCTION in_share(id bigint, seed text, pct int) RETURNS boolean LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT ('x'||substr(md5(seed||':'||id),1,7))::bit(28)::int%1000 < pct*10 $$;
-- Is this contact one of those who get no marketing at all?
CREATE FUNCTION held_back(company bigint, contact bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT coalesce((SELECT hold_pct>0 AND in_share(contact,'all'||hold_no||'-'||company,hold_pct) FROM mkt_setup WHERE company_id=company),false) $$;
CREATE OR REPLACE FUNCTION wants(k contacts, way text, topic bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT (k.paused_until IS NULL OR k.paused_until<now()) AND NOT way=ANY(k.unsure) AND NOT (way<>'' AND held_back(k.company_id,k.id))
    AND NOT (coalesce((SELECT way=ANY(r.need_yes) FROM consent_rules r WHERE r.company_id=k.company_id),false) AND CASE way WHEN 'email' THEN k.email_on_at WHEN 'sms' THEN k.sms_on_at WHEN 'whatsapp' THEN k.marketing_on_at END IS NULL)
    AND coalesce((SELECT coalesce(c.yes, NOT t.chosen_only) FROM topics t LEFT JOIN topic_choices c ON c.topic_id=t.id AND c.contact_id=k.id WHERE t.id=topic AND t.company_id=k.company_id),true) $$;
-- For how many days a sale counts for what came before it.
CREATE FUNCTION credit_days() RETURNS interval LANGUAGE sql STABLE AS $$ SELECT make_interval(days=>coalesce((SELECT days FROM mkt_setup LIMIT 1),7)) $$;
-- How much one unit of a currency is in another one. 0: we do not know.
CREATE FUNCTION money_rate(a text, b text) RETURNS float8 LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$ SELECT CASE WHEN a=b OR a='' THEN 1 ELSE coalesce((SELECT y.per_base/x.per_base FROM currencies x,currencies y WHERE x.code=a AND y.code=b),0) END::float8 $$;
REVOKE ALL ON FUNCTION held_back(bigint,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION held_back(bigint,bigint), in_share(bigint,text,int), credit_days(), money_rate(text,text) TO sy_app, sy_sys;

-- Everything that reached a contact. A visit that came from one of our campaigns counts for the campaign. A public coupon is used together with the order, so it counts a little earlier.
CREATE VIEW mkt_touches WITH (security_invoker=true) AS
  SELECT company_id,contact_id,source AS kind,source_id::text AS ref,at FROM touches WHERE source IN ('campaign','broadcast','series') AND source_id IS NOT NULL
  UNION ALL SELECT company_id,contact_id,'link',link_id::text,link_at FROM conversations WHERE link_id IS NOT NULL AND link_at IS NOT NULL
  UNION ALL SELECT v.company_id,v.contact_id,'ad',coalesce((SELECT i.ad_campaign_id::text FROM ad_items i WHERE i.company_id=v.company_id AND i.external_id=v.context->'ad'->>'source_id' LIMIT 1),'?'),v.ad_at FROM conversations v WHERE v.ad_at IS NOT NULL
  UNION ALL SELECT l.company_id,l.contact_id,'ad',coalesce((SELECT i.ad_campaign_id::text FROM ad_items i WHERE i.company_id=l.company_id AND i.external_id=l.ad LIMIT 1),(SELECT c.id::text FROM ad_campaigns c WHERE c.company_id=l.company_id AND c.name=l.campaign LIMIT 1),'?'),l.filled_at FROM ad_leads l
  UNION ALL SELECT v.company_id,r.contact_id,CASE WHEN v.outreach_id IS NOT NULL THEN 'campaign' WHEN v.campaign<>'' THEN 'utm' ELSE 'source' END,coalesce(v.outreach_id::text,nullif(lower(v.campaign),''),nullif(lower(v.source),''),v.way),v.started_at FROM visits v JOIN visitors r ON r.id=v.visitor_id WHERE v.way NOT IN ('','direct')
  UNION ALL SELECT company_id,contact_id,'form',form_id::text,at FROM form_fills WHERE form_id IS NOT NULL
  UNION ALL SELECT u.company_id,u.contact_id,'coupon',u.coupon_id::text,u.at-interval '1 hour' FROM coupon_uses u JOIN coupon_codes c ON c.id=u.code_id AND c.shared;
GRANT SELECT ON mkt_touches TO sy_app, sy_sys;

UPDATE roles SET permissions=array_append(permissions,'marketing.approve') WHERE permissions && '{outreach.edit,meta.edit}'::text[] AND permissions && '{settings.edit,roles.edit}'::text[] AND NOT 'marketing.approve'=ANY(permissions);
