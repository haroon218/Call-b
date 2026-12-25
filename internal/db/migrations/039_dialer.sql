-- Dialer: lead lists of their own, second numbers, calling rules, limits.
CREATE TABLE dial_lists (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, campaign_id bigint REFERENCES campaigns(id) ON DELETE SET NULL, name text NOT NULL, about text NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true, main boolean NOT NULL DEFAULT false, share int NOT NULL DEFAULT 100 CHECK (share BETWEEN 0 AND 100), position int NOT NULL DEFAULT 0,
  caller_id text NOT NULL DEFAULT '', script text NOT NULL DEFAULT '', expires_on date, columns jsonb NOT NULL DEFAULT '[]', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON dial_lists(company_id, campaign_id);
CREATE TABLE dial_rules (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, prefixes text[] NOT NULL DEFAULT '{}', days int[] NOT NULL DEFAULT '{1,2,3,4,5,6}',
  window_start time NOT NULL DEFAULT '08:00', window_end time NOT NULL DEFAULT '21:00', off_days text[] NOT NULL DEFAULT '{}', max_per_day int NOT NULL DEFAULT 0, max_per_week int NOT NULL DEFAULT 0,
  enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON dial_rules(company_id);

ALTER TABLE campaigns ADD COLUMN by_zone boolean NOT NULL DEFAULT true, ADD COLUMN max_per_day int NOT NULL DEFAULT 0, ADD COLUMN fresh_share int NOT NULL DEFAULT 0 CHECK (fresh_share BETWEEN 0 AND 100),
  ADD COLUMN lead_order text NOT NULL DEFAULT 'fewest' CHECK (lead_order IN ('fewest','new','old','random','score')), ADD COLUMN mix text NOT NULL DEFAULT 'together' CHECK (mix IN ('together','order','share')),
  ADD COLUMN alt_mode text NOT NULL DEFAULT 'off' CHECK (alt_mode IN ('off','next','after')), ADD COLUMN filter jsonb NOT NULL DEFAULT '[]', ADD COLUMN start_at timestamptz, ADD COLUMN stop_at timestamptz, ADD COLUMN priority int NOT NULL DEFAULT 0,
  ADD COLUMN callers text[] NOT NULL DEFAULT '{}', ADD COLUMN caller_max int NOT NULL DEFAULT 0, ADD COLUMN tries jsonb NOT NULL DEFAULT '{}', ADD COLUMN keep_open boolean NOT NULL DEFAULT false, ADD COLUMN schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL;
ALTER TABLE dispositions ADD COLUMN again_minutes int NOT NULL DEFAULT 0;

ALTER TABLE campaign_contacts ADD COLUMN list_id bigint REFERENCES dial_lists(id) ON DELETE CASCADE, ADD COLUMN alts text[] NOT NULL DEFAULT '{}', ADD COLUMN turn int NOT NULL DEFAULT 0, ADD COLUMN zone text, ADD COLUMN calls int NOT NULL DEFAULT 0,
  ADD COLUMN tally jsonb NOT NULL DEFAULT '{}', ADD COLUMN last_at timestamptz, ADD COLUMN priority int NOT NULL DEFAULT 0, ADD COLUMN waits text NOT NULL DEFAULT '', ADD COLUMN added_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE campaign_contacts ALTER COLUMN campaign_id DROP NOT NULL, DROP CONSTRAINT campaign_contacts_campaign_id_fkey, ADD FOREIGN KEY (campaign_id) REFERENCES campaigns(id) ON DELETE SET NULL;
INSERT INTO dial_lists(company_id,campaign_id,name,main) SELECT DISTINCT c.company_id,c.id,left(c.name,60)||' list',true FROM campaigns c JOIN campaign_contacts x ON x.campaign_id=c.id;
UPDATE campaign_contacts x SET list_id=l.id, calls=x.attempts FROM dial_lists l WHERE l.campaign_id=x.campaign_id;
ALTER TABLE campaign_contacts ALTER COLUMN list_id SET NOT NULL;
CREATE INDEX ON campaign_contacts(list_id, status);
CREATE UNIQUE INDEX campaign_contacts_list_phone ON campaign_contacts(list_id, phone);
CREATE INDEX campaign_contacts_zone ON campaign_contacts(campaign_id) WHERE zone IS NULL;
CREATE INDEX ON campaign_contacts(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX ON campaign_contacts(company_id, phone);

ALTER TABLE calls ADD COLUMN lead_id bigint, ADD COLUMN list_id bigint;
CREATE INDEX calls_live ON calls(company_id) WHERE ended_at IS NULL;
CREATE INDEX calls_dialer ON calls(company_id, to_number, started_at) WHERE campaign_id IS NOT NULL;
CREATE INDEX calls_list ON calls(list_id, started_at) WHERE list_id IS NOT NULL;

-- The same rules as NormPhone in the server: a local number gets the country code of the company.
CREATE FUNCTION company_phone(company bigint, raw text) RETURNS text LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT CASE WHEN btrim(raw) LIKE '+%' THEN d WHEN d LIKE '00%' THEN substr(d,3) WHEN d LIKE '0%' AND length(d)>=7 AND coalesce((SELECT country_code FROM companies WHERE id=company),'')<>'' THEN (SELECT country_code FROM companies WHERE id=company)||substr(d,2) ELSE d END
  FROM (SELECT regexp_replace(raw,'\D','','g') AS d) x $$;

-- Whoever joins a campaign without a list joins its main list. The second number comes from the contact.
CREATE FUNCTION lead_added() RETURNS trigger LANGUAGE plpgsql AS $$ DECLARE a text; BEGIN
  IF NEW.list_id IS NULL AND NEW.campaign_id IS NOT NULL THEN
    PERFORM pg_advisory_xact_lock(7391, NEW.campaign_id::int);
    SELECT id INTO NEW.list_id FROM dial_lists WHERE campaign_id=NEW.campaign_id AND main ORDER BY id LIMIT 1;
    IF NEW.list_id IS NULL THEN
      INSERT INTO dial_lists(company_id,campaign_id,name,main) SELECT NEW.company_id,id,left(name,60)||' list',true FROM campaigns WHERE id=NEW.campaign_id RETURNING id INTO NEW.list_id;
    END IF;
  ELSIF NEW.campaign_id IS NULL THEN
    SELECT campaign_id INTO NEW.campaign_id FROM dial_lists WHERE id=NEW.list_id;
  END IF;
  IF NEW.contact_id IS NOT NULL AND NEW.alts='{}' THEN
    SELECT company_phone(NEW.company_id,alt_phone) INTO a FROM contacts WHERE id=NEW.contact_id;
    IF length(a) BETWEEN 5 AND 20 AND a<>NEW.phone THEN NEW.alts := ARRAY[a]; END IF;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER lead_added BEFORE INSERT ON campaign_contacts FOR EACH ROW EXECUTE FUNCTION lead_added();

-- A list that moves takes its people along. Who is in the new campaign already, through another list, stays out: nobody is called twice.
CREATE FUNCTION list_moved() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.campaign_id IS DISTINCT FROM OLD.campaign_id THEN
    UPDATE campaign_contacts SET campaign_id=NULL WHERE list_id=NEW.id AND campaign_id IS NOT NULL;
    IF NEW.campaign_id IS NOT NULL THEN
      UPDATE campaign_contacts x SET campaign_id=NEW.campaign_id WHERE x.list_id=NEW.id AND NOT EXISTS (SELECT 1 FROM campaign_contacts y WHERE y.campaign_id=NEW.campaign_id AND y.phone=x.phone);
    END IF;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER list_moved AFTER UPDATE OF campaign_id ON dial_lists FOR EACH ROW EXECUTE FUNCTION list_moved();
