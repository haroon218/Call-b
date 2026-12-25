-- SMS services: described by a request, like ways to pay and couriers. Without a company it is a service of the platform that companies may use for a price.
CREATE TABLE sms_services (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, enabled boolean NOT NULL DEFAULT true, main boolean NOT NULL DEFAULT false, sender text NOT NULL DEFAULT '',
  credentials_enc text NOT NULL DEFAULT '', recipe jsonb NOT NULL DEFAULT '{}', hook text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-','') UNIQUE, per_minute int NOT NULL DEFAULT 120 CHECK (per_minute BETWEEN 1 AND 6000),
  cost numeric(12,6) NOT NULL DEFAULT 0 CHECK (cost>=0), price numeric(12,6) NOT NULL DEFAULT 0 CHECK (price>=0), last_error text NOT NULL DEFAULT '', last_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN sms_services.cost IS 'What one part costs the platform, in its base currency';
CREATE UNIQUE INDEX ON sms_services(company_id) WHERE main AND company_id IS NOT NULL;

CREATE TABLE outreach (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, channel text NOT NULL CHECK (channel IN ('email','sms','call')), kind text NOT NULL DEFAULT 'campaign' CHECK (kind IN ('campaign','reminder','demand')),
  status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','scheduled','running','paused','finished')), segment_id bigint REFERENCES segments(id) ON DELETE SET NULL, everyone boolean NOT NULL DEFAULT false,
  content jsonb NOT NULL DEFAULT '{}', send_at timestamptz, repeat text NOT NULL DEFAULT '' CHECK (repeat IN ('','day','week','month')), from_hour int NOT NULL DEFAULT 9 CHECK (from_hour BETWEEN 0 AND 23), to_hour int NOT NULL DEFAULT 20 CHECK (to_hour BETWEEN 0 AND 24),
  weekdays int[] NOT NULL DEFAULT '{1,2,3,4,5,6,7}', quiet_days int NOT NULL DEFAULT 0 CHECK (quiet_days BETWEEN 0 AND 90), per_hour int NOT NULL DEFAULT 0 CHECK (per_hour>=0),
  test_share int NOT NULL DEFAULT 0 CHECK (test_share BETWEEN 0 AND 100), test_hours int NOT NULL DEFAULT 4 CHECK (test_hours BETWEEN 1 AND 72), test_until timestamptz, winner text NOT NULL DEFAULT '',
  about text NOT NULL DEFAULT '', offset_n int NOT NULL DEFAULT 1 CHECK (offset_n BETWEEN 0 AND 1000), offset_unit text NOT NULL DEFAULT 'days' CHECK (offset_unit IN ('minutes','hours','days')), offset_side text NOT NULL DEFAULT 'before' CHECK (offset_side IN ('before','after')), at_hour int NOT NULL DEFAULT 10 CHECK (at_hour BETWEEN 0 AND 23), yearly boolean NOT NULL DEFAULT false,
  started_at timestamptz, finished_at timestamptz, created_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN outreach.about IS 'The date a reminder belongs to: meeting, payment, quote, deal, joined, or field:<key> of an own field';
CREATE INDEX ON outreach(company_id, channel, id DESC);
CREATE INDEX ON outreach(status) WHERE status IN ('scheduled','running');
CREATE TABLE outreach_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, outreach_id bigint NOT NULL REFERENCES outreach(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  turn text NOT NULL DEFAULT '', address text NOT NULL, name text NOT NULL DEFAULT '', vars jsonb NOT NULL DEFAULT '{}', variant text NOT NULL DEFAULT '', code text NOT NULL DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,12) UNIQUE,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','working','sent','delivered','answered','no_answer','failed','skipped')), error text NOT NULL DEFAULT '', tries int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL DEFAULT now(),
  sent_at timestamptz, opened_at timestamptz, clicked_at timestamptz, replied_at timestamptz, stopped_at timestamptz, choice text NOT NULL DEFAULT '', pressed text NOT NULL DEFAULT '', call_id bigint REFERENCES calls(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN outreach_people.turn IS 'Which round of a repeating campaign, or which date of a reminder';
CREATE UNIQUE INDEX ON outreach_people(outreach_id, turn, address);
CREATE INDEX ON outreach_people(outreach_id, status, next_at);
CREATE INDEX ON outreach_people(contact_id, sent_at);
CREATE INDEX ON outreach_people(company_id, sent_at);
CREATE TABLE outreach_links (id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, outreach_id bigint NOT NULL REFERENCES outreach(id) ON DELETE CASCADE, n int NOT NULL, url text NOT NULL, clicks int NOT NULL DEFAULT 0, people int NOT NULL DEFAULT 0, UNIQUE (outreach_id, n));

CREATE TABLE sms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, service_id bigint REFERENCES sms_services(id) ON DELETE SET NULL, direction text NOT NULL DEFAULT 'out' CHECK (direction IN ('out','in')),
  phone text NOT NULL, sender text NOT NULL DEFAULT '', text text NOT NULL, parts int NOT NULL DEFAULT 1, status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','delivered','failed','received')), error text NOT NULL DEFAULT '', external_id text NOT NULL DEFAULT '',
  source text NOT NULL DEFAULT 'person', contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL, person_id bigint REFERENCES outreach_people(id) ON DELETE SET NULL,
  tries int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL DEFAULT now(), price numeric(12,6) NOT NULL DEFAULT 0, cost_base numeric(12,6) NOT NULL DEFAULT 0, price_base numeric(12,6) NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), sent_at timestamptz, delivered_at timestamptz
);
CREATE INDEX ON sms(next_at) WHERE status='pending';
CREATE INDEX ON sms(company_id, id DESC);
CREATE INDEX ON sms(contact_id);
CREATE INDEX ON sms(service_id, external_id) WHERE external_id<>'';
CREATE INDEX ON sms(company_id, phone);

ALTER TABLE contacts ADD COLUMN sms_off_at timestamptz;
ALTER TABLE emails ADD COLUMN person_id bigint REFERENCES outreach_people(id) ON DELETE SET NULL;
ALTER TABLE ledger DROP CONSTRAINT ledger_kind_check;
ALTER TABLE ledger ADD CONSTRAINT ledger_kind_check CHECK (kind IN ('topup','call','refund','correction','ai','sms'));
ALTER TABLE sequences ALTER COLUMN account_id DROP NOT NULL; -- a series of emails, texts and calls needs no WhatsApp number

-- Landing pages: a page for one offer, with a form of the company.
CREATE TABLE landing_pages (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{2,60}$'), title text NOT NULL DEFAULT '', summary text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT false,
  blocks jsonb NOT NULL DEFAULT '[]', accent text NOT NULL DEFAULT '', form_id bigint REFERENCES web_forms(id) ON DELETE SET NULL, visits int NOT NULL DEFAULT 0, leads int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE landing_days (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, page_id bigint NOT NULL REFERENCES landing_pages(id) ON DELETE CASCADE, day date NOT NULL, visits int NOT NULL DEFAULT 0, leads int NOT NULL DEFAULT 0, PRIMARY KEY (page_id, day));

UPDATE roles SET permissions=permissions||'{outreach.view,outreach.edit}'::text[] WHERE permissions && '{meta.edit,campaigns.edit,settings.edit}'::text[];

-- What happens to an email, a text or a call also shows on the person of the campaign.
CREATE FUNCTION outreach_follow() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  UPDATE outreach_people SET status=CASE NEW.status WHEN 'sent' THEN CASE WHEN status='delivered' THEN status ELSE 'sent' END WHEN 'delivered' THEN 'delivered' WHEN 'failed' THEN 'failed' ELSE status END,
    error=CASE WHEN NEW.status='failed' THEN NEW.error ELSE '' END, sent_at=CASE WHEN NEW.status IN ('sent','delivered') THEN coalesce(sent_at,now()) ELSE sent_at END WHERE id=NEW.person_id AND status IN ('working','sent','delivered');
  RETURN NULL; END $$;
CREATE TRIGGER follow AFTER UPDATE OF status ON emails FOR EACH ROW WHEN (NEW.person_id IS NOT NULL AND NEW.status IS DISTINCT FROM OLD.status) EXECUTE FUNCTION outreach_follow();
CREATE TRIGGER follow AFTER UPDATE OF status ON sms FOR EACH ROW WHEN (NEW.person_id IS NOT NULL AND NEW.status IS DISTINCT FROM OLD.status) EXECUTE FUNCTION outreach_follow();
