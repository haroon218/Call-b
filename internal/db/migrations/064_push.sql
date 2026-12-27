-- Notifications in the browser: who allowed them, what was sent, and the campaigns that use them.
CREATE TABLE push_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, public_key text NOT NULL, private_enc text NOT NULL,
  ask jsonb NOT NULL DEFAULT '{}', welcome jsonb NOT NULL DEFAULT '{}', cart jsonb NOT NULL DEFAULT '{}'
);
COMMENT ON COLUMN push_setup.ask IS 'Words of the small window that asks';
CREATE TABLE push_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint REFERENCES sites(id) ON DELETE SET NULL, visitor_id bigint REFERENCES visitors(id) ON DELETE SET NULL,
  contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE CASCADE, code text NOT NULL UNIQUE,
  endpoint text NOT NULL, p256dh text NOT NULL, auth text NOT NULL, own boolean NOT NULL DEFAULT false, page text NOT NULL DEFAULT '', device text NOT NULL DEFAULT '', browser text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'on' CHECK (status IN ('on','off','gone')), fails int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz,
  UNIQUE (company_id, endpoint)
);
COMMENT ON COLUMN push_people.user_id IS 'A browser of the team, for tests. It gets no campaigns';
COMMENT ON COLUMN push_people.own IS 'Shown in the name of the website, not of our address';
CREATE INDEX ON push_people(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX ON push_people(visitor_id) WHERE visitor_id IS NOT NULL;
CREATE INDEX ON push_people(company_id, status);
CREATE INDEX ON push_people(site_id);
CREATE TABLE pushes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, people_id bigint REFERENCES push_people(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  person_id bigint REFERENCES outreach_people(id) ON DELETE SET NULL, source text NOT NULL CHECK (source IN ('campaign','automation','series','welcome','cart','test','api')), code text NOT NULL UNIQUE,
  title text NOT NULL, text text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '', image text NOT NULL DEFAULT '', stay boolean NOT NULL DEFAULT false, topic text NOT NULL DEFAULT '', until timestamptz NOT NULL,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','shown','failed')), error text NOT NULL DEFAULT '', tries int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL DEFAULT now(),
  created_at timestamptz NOT NULL DEFAULT now(), sent_at timestamptz, shown_at timestamptz, clicked_at timestamptz
);
COMMENT ON COLUMN pushes.topic IS 'A newer one with the same word takes the place of the older one on the screen';
CREATE INDEX ON pushes(next_at) WHERE status='pending';
CREATE INDEX ON pushes(company_id, created_at);
CREATE INDEX ON pushes(people_id, sent_at);
CREATE INDEX ON pushes(contact_id);
CREATE INDEX ON pushes(person_id);
ALTER TABLE carts ADD COLUMN push_at timestamptz;
ALTER TABLE sites ADD COLUMN push_file text NOT NULL DEFAULT '';
COMMENT ON COLUMN sites.push_file IS 'Address path of our file on the website, once we found it there';
ALTER TABLE outreach DROP CONSTRAINT outreach_channel_check, ADD CONSTRAINT outreach_channel_check CHECK (channel IN ('email','sms','call','push'));
ALTER TABLE touches DROP CONSTRAINT touches_way_check, ADD CONSTRAINT touches_way_check CHECK (way IN ('email','sms','call','whatsapp','push'));
-- May this browser get one more offer? For known people the contact counts, for the others the browser.
CREATE FUNCTION may_push(company bigint, who bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT coalesce((SELECT r.cap_n=0 OR (SELECT count(*) FROM pushes t WHERE t.people_id=who AND t.source='campaign' AND t.created_at>now()-make_interval(days=>r.cap_days))<r.cap_n FROM sending_rules r WHERE r.company_id=company),true) $$;
REVOKE ALL ON FUNCTION may_push(bigint,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION may_push(bigint,bigint) TO sy_app, sy_sys;

-- The record of every yes and no knows notifications too. A browser that is simply gone is not a no.
ALTER TABLE consents DROP CONSTRAINT consents_way_check, ADD CONSTRAINT consents_way_check CHECK (way IN ('email','sms','whatsapp','push','topic','pause'));
CREATE FUNCTION push_consent() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ DECLARE fresh boolean := TG_OP='INSERT'; BEGIN
  IF NEW.contact_id IS NULL OR NEW.user_id IS NOT NULL THEN RETURN NULL; END IF;
  IF NEW.status='on' AND (fresh OR OLD.status='off' OR OLD.contact_id IS NULL) THEN PERFORM note_consent(NEW.company_id,NEW.contact_id,'push','',true,'browser',NEW.browser||' on a '||NEW.device);
  ELSIF NEW.status='off' AND NOT fresh AND OLD.status='on' THEN PERFORM note_consent(NEW.company_id,NEW.contact_id,'push','',false,'browser',NEW.browser||' on a '||NEW.device); END IF;
  RETURN NULL; END $$;
CREATE TRIGGER consent AFTER INSERT OR UPDATE OF status,contact_id ON push_people FOR EACH ROW EXECUTE FUNCTION push_consent();
