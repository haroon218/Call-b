-- Events: who comes, who waits for a place, who paid, and who was there.
CREATE TABLE mkt_events (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''),
  name text NOT NULL, about text NOT NULL DEFAULT '', image text NOT NULL DEFAULT '', kind text NOT NULL DEFAULT 'place' CHECK (kind IN ('place','online','both')),
  place text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '', map_url text NOT NULL DEFAULT '', join_url text NOT NULL DEFAULT '',
  starts_at timestamptz NOT NULL, ends_at timestamptz NOT NULL CHECK (ends_at>starts_at),
  state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft','open','closed','cancelled')), listed boolean NOT NULL DEFAULT true,
  seats int NOT NULL DEFAULT 0 CHECK (seats>=0), wait_list boolean NOT NULL DEFAULT true, guests int NOT NULL DEFAULT 0 CHECK (guests BETWEEN 0 AND 20), close_hours int NOT NULL DEFAULT 0 CHECK (close_hours BETWEEN 0 AND 2160),
  price numeric(14,2) NOT NULL DEFAULT 0 CHECK (price>=0), currency text NOT NULL DEFAULT '', hold_minutes int NOT NULL DEFAULT 60 CHECK (hold_minutes BETWEEN 10 AND 20160),
  ask_phone text NOT NULL DEFAULT 'choice' CHECK (ask_phone IN ('no','choice','must')), questions jsonb NOT NULL DEFAULT '[]', ask text NOT NULL DEFAULT '', ask_ways text[] NOT NULL DEFAULT '{email}', topic_id bigint REFERENCES topics(id) ON DELETE SET NULL,
  thanks text NOT NULL DEFAULT '', remind int[] NOT NULL DEFAULT '{1440,60}', remind_ways text[] NOT NULL DEFAULT '{email}', template_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL, vars jsonb NOT NULL DEFAULT '[]',
  owner_id bigint REFERENCES users(id) ON DELETE SET NULL, tag text NOT NULL DEFAULT '', seq int NOT NULL DEFAULT 0, untold boolean NOT NULL DEFAULT false, cancel_words text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN mkt_events.untold IS 'The time or the place changed and the people do not know it yet';
CREATE INDEX ON mkt_events(company_id, starts_at);
CREATE INDEX ON mkt_events(starts_at) WHERE state IN ('open','closed');
CREATE TABLE mkt_event_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, event_id bigint NOT NULL REFERENCES mkt_events(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  code text NOT NULL UNIQUE, name text NOT NULL, email text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', guests int NOT NULL DEFAULT 0 CHECK (guests BETWEEN 0 AND 20), answers jsonb NOT NULL DEFAULT '{}', note text NOT NULL DEFAULT '',
  state text NOT NULL CHECK (state IN ('coming','waiting','unpaid','cancelled')), why text NOT NULL DEFAULT '', source text NOT NULL DEFAULT 'page' CHECK (source IN ('page','person','door','api')),
  hold_until timestamptz, paid numeric(14,2) NOT NULL DEFAULT 0, told int[] NOT NULL DEFAULT '{}', came_at timestamptz, came_by bigint REFERENCES users(id) ON DELETE SET NULL, after_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(), cancelled_at timestamptz
);
COMMENT ON COLUMN mkt_event_people.after_at IS 'When we told the automations that somebody did not come';
CREATE INDEX ON mkt_event_people(event_id, state);
CREATE INDEX ON mkt_event_people(company_id, created_at);
CREATE INDEX ON mkt_event_people(contact_id);
CREATE INDEX ON mkt_event_people(hold_until) WHERE state='unpaid';
CREATE TABLE mkt_event_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), title text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT ''
);
ALTER TABLE payments ADD COLUMN event_person_id bigint REFERENCES mkt_event_people(id) ON DELETE SET NULL;
CREATE INDEX ON payments(event_person_id) WHERE event_person_id IS NOT NULL;
ALTER TABLE pushes DROP CONSTRAINT pushes_source_check, ADD CONSTRAINT pushes_source_check CHECK (source IN ('campaign','automation','series','welcome','cart','test','api','event'));
-- Surveys may ask after an event, and an event belongs to a plan like everything else.
ALTER TABLE surveys DROP CONSTRAINT surveys_after_check, ADD CONSTRAINT surveys_after_check CHECK (after IN ('','bought','delivered','ticket','call','meeting','event'));
ALTER TABLE mkt_parts DROP CONSTRAINT mkt_parts_kind_check, ADD CONSTRAINT mkt_parts_kind_check CHECK (kind IN ('campaign','broadcast','series','ad','post','link','form','coupon','utm','source','event'));

-- How many places are gone. Somebody who has not paid yet keeps theirs until the time is over.
CREATE FUNCTION event_taken(event bigint) RETURNS bigint LANGUAGE sql STABLE SECURITY INVOKER SET search_path=public AS $$
  SELECT coalesce(sum(1+guests),0) FROM mkt_event_people WHERE event_id=event AND (state='coming' OR state='unpaid') $$;
GRANT EXECUTE ON FUNCTION event_taken(bigint) TO sy_app, sy_sys;

CREATE OR REPLACE VIEW mkt_touches WITH (security_invoker=true) AS
  SELECT company_id,contact_id,source AS kind,source_id::text AS ref,at FROM touches WHERE source IN ('campaign','broadcast','series') AND source_id IS NOT NULL
  UNION ALL SELECT company_id,contact_id,'link',link_id::text,link_at FROM conversations WHERE link_id IS NOT NULL AND link_at IS NOT NULL
  UNION ALL SELECT v.company_id,v.contact_id,'ad',coalesce((SELECT i.ad_campaign_id::text FROM ad_items i WHERE i.company_id=v.company_id AND i.external_id=v.context->'ad'->>'source_id' LIMIT 1),'?'),v.ad_at FROM conversations v WHERE v.ad_at IS NOT NULL
  UNION ALL SELECT l.company_id,l.contact_id,'ad',coalesce((SELECT i.ad_campaign_id::text FROM ad_items i WHERE i.company_id=l.company_id AND i.external_id=l.ad LIMIT 1),(SELECT c.id::text FROM ad_campaigns c WHERE c.company_id=l.company_id AND c.name=l.campaign LIMIT 1),'?'),l.filled_at FROM ad_leads l
  UNION ALL SELECT v.company_id,r.contact_id,CASE WHEN v.outreach_id IS NOT NULL THEN 'campaign' WHEN v.campaign<>'' THEN 'utm' ELSE 'source' END,coalesce(v.outreach_id::text,nullif(lower(v.campaign),''),nullif(lower(v.source),''),v.way),v.started_at FROM visits v JOIN visitors r ON r.id=v.visitor_id WHERE v.way NOT IN ('','direct')
  UNION ALL SELECT company_id,contact_id,'form',form_id::text,at FROM form_fills WHERE form_id IS NOT NULL
  UNION ALL SELECT u.company_id,u.contact_id,'coupon',u.coupon_id::text,u.at-interval '1 hour' FROM coupon_uses u JOIN coupon_codes c ON c.id=u.code_id AND c.shared
  UNION ALL SELECT company_id,contact_id,'event',event_id::text,CASE WHEN source='page' THEN created_at ELSE came_at END FROM mkt_event_people WHERE contact_id IS NOT NULL AND state<>'cancelled' AND (source='page' OR came_at IS NOT NULL)
  UNION ALL SELECT company_id,contact_id,'event',event_id::text,came_at FROM mkt_event_people WHERE contact_id IS NOT NULL AND came_at IS NOT NULL AND source='page';

-- Whoever may send campaigns may stand at the door too. Who only checks people in gets this right alone.
UPDATE roles SET permissions=array_append(permissions,'events.door') WHERE permissions && '{outreach.edit,meta.edit}'::text[] AND NOT 'events.door'=ANY(permissions);
-- Payments of events: companies with only the marketing module take them as well.
UPDATE roles SET permissions=permissions||ARRAY(SELECT x FROM unnest('{payments.view,payments.check,payments.edit}'::text[]) x WHERE NOT x=ANY(permissions)) WHERE permissions && '{outreach.edit}'::text[] AND permissions && '{settings.edit,roles.edit}'::text[];
