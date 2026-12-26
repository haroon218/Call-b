-- Safe sending: is the domain trusted, which emails came back, whom to leave in peace.
CREATE TABLE sending_rules (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
  cap_n int NOT NULL DEFAULT 0 CHECK (cap_n BETWEEN 0 AND 1000), cap_days int NOT NULL DEFAULT 7 CHECK (cap_days BETWEEN 1 AND 90),
  sleep_after int NOT NULL DEFAULT 0 CHECK (sleep_after BETWEEN 0 AND 100),
  stop_returned numeric(5,2) NOT NULL DEFAULT 8 CHECK (stop_returned BETWEEN 0 AND 100), stop_spam numeric(5,2) NOT NULL DEFAULT 0.3 CHECK (stop_spam BETWEEN 0 AND 100), soft_tries int NOT NULL DEFAULT 5 CHECK (soft_tries BETWEEN 1 AND 20)
);
COMMENT ON TABLE sending_rules IS 'cap: at most so many offers for a person over all ways, 0 is no limit. sleep_after: leave out people who opened none of their last emails. stop: a campaign pauses by itself above this share (%)';

CREATE TABLE mail_blocked (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, address text NOT NULL, why text NOT NULL DEFAULT '' CHECK (why IN ('','returned','spam','hand')), detail text NOT NULL DEFAULT '',
  soft int NOT NULL DEFAULT 0, blocked_at timestamptz, seen_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, address)
);
COMMENT ON COLUMN mail_blocked.why IS 'Empty: it only came back for a short time (soft counts how often)';

CREATE TABLE mail_domains (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, domain text NOT NULL, sign boolean NOT NULL DEFAULT false, selector text NOT NULL DEFAULT '', key_enc text NOT NULL DEFAULT '', public text NOT NULL DEFAULT '',
  service_selector text NOT NULL DEFAULT '', state text NOT NULL DEFAULT '' CHECK (state IN ('','ok','warn','bad')), findings jsonb NOT NULL DEFAULT '[]', signs boolean NOT NULL DEFAULT false, problem text NOT NULL DEFAULT '', checked_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE NULLS NOT DISTINCT (company_id, domain)
);
COMMENT ON COLUMN mail_domains.signs IS 'Our key was found in the DNS, so we sign';

ALTER TABLE mail_accounts ADD COLUMN for_campaigns boolean NOT NULL DEFAULT false, ADD COLUMN day_limit int NOT NULL DEFAULT 0 CHECK (day_limit BETWEEN 0 AND 10000000), ADD COLUMN warm boolean NOT NULL DEFAULT false, ADD COLUMN warm_from timestamptz,
  ADD COLUMN hook text NOT NULL DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''), ADD COLUMN hook_at timestamptz,
  ADD COLUMN back_host text NOT NULL DEFAULT '', ADD COLUMN back_port int NOT NULL DEFAULT 993 CHECK (back_port BETWEEN 1 AND 65535), ADD COLUMN back_security text NOT NULL DEFAULT 'tls' CHECK (back_security IN ('tls','starttls','none')), ADD COLUMN back_username text NOT NULL DEFAULT '', ADD COLUMN back_password_enc text NOT NULL DEFAULT '',
  ADD COLUMN back_validity bigint NOT NULL DEFAULT 0, ADD COLUMN back_uid bigint NOT NULL DEFAULT 0, ADD COLUMN back_tries int NOT NULL DEFAULT 0, ADD COLUMN back_next timestamptz NOT NULL DEFAULT now(), ADD COLUMN back_at timestamptz, ADD COLUMN back_error text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX ON mail_accounts(hook);

ALTER TABLE emails ADD COLUMN returned text NOT NULL DEFAULT '';
CREATE INDEX ON emails(message_id) WHERE message_id<>'';
CREATE INDEX ON emails(company_id, lower(to_email), id DESC);
ALTER TABLE outreach ADD COLUMN past_limit boolean NOT NULL DEFAULT false, ADD COLUMN why text NOT NULL DEFAULT '', ADD COLUMN risk_ok boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN outreach.past_limit IS 'Goes out in spite of the limit for each person and of the rule for people who never open';
COMMENT ON COLUMN outreach.why IS 'Why it paused by itself';
ALTER TABLE outreach_people ADD COLUMN returned_at timestamptz, ADD COLUMN spam_at timestamptz;

-- Every offer that reached a person, over all ways. The limit for each person counts these, and so do the reports about sales.
CREATE TABLE touches (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(),
  way text NOT NULL CHECK (way IN ('email','sms','call','whatsapp')), source text NOT NULL CHECK (source IN ('campaign','broadcast','series')), source_id bigint NOT NULL, person bigint
);
CREATE UNIQUE INDEX ON touches(source, person) WHERE person IS NOT NULL;
CREATE INDEX ON touches(contact_id, at DESC);
CREATE INDEX ON touches(company_id, at DESC);

CREATE FUNCTION touch_outreach() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  INSERT INTO touches(company_id,contact_id,at,way,source,source_id,person) SELECT NEW.company_id,NEW.contact_id,NEW.sent_at,o.channel,'campaign',o.id,NEW.id FROM outreach o WHERE o.id=NEW.outreach_id AND o.kind='campaign' ON CONFLICT DO NOTHING;
  RETURN NULL; END $$;
CREATE TRIGGER touch AFTER UPDATE OF sent_at ON outreach_people FOR EACH ROW WHEN (OLD.sent_at IS NULL AND NEW.sent_at IS NOT NULL AND NEW.contact_id IS NOT NULL AND NEW.turn NOT LIKE 'test%') EXECUTE FUNCTION touch_outreach();
CREATE FUNCTION touch_whatsapp() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF TG_OP='UPDATE' AND OLD.sent_at IS NOT NULL THEN RETURN NULL; END IF;
  INSERT INTO touches(company_id,contact_id,at,way,source,source_id,person) VALUES(NEW.company_id,NEW.contact_id,NEW.sent_at,'whatsapp',CASE WHEN NEW.sequence_id IS NULL THEN 'broadcast' ELSE 'series' END,coalesce(NEW.sequence_id,NEW.broadcast_id),NEW.id) ON CONFLICT DO NOTHING;
  RETURN NULL; END $$;
CREATE TRIGGER touch AFTER INSERT OR UPDATE OF sent_at ON wa_recipients FOR EACH ROW WHEN (NEW.sent_at IS NOT NULL AND NEW.contact_id IS NOT NULL) EXECUTE FUNCTION touch_whatsapp();
INSERT INTO touches(company_id,contact_id,at,way,source,source_id,person) SELECT p.company_id,p.contact_id,p.sent_at,o.channel,'campaign',o.id,p.id FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id AND o.kind='campaign' WHERE p.sent_at IS NOT NULL AND p.contact_id IS NOT NULL AND p.turn NOT LIKE 'test%';
INSERT INTO touches(company_id,contact_id,at,way,source,source_id,person) SELECT company_id,contact_id,sent_at,'whatsapp',CASE WHEN sequence_id IS NULL THEN 'broadcast' ELSE 'series' END,coalesce(sequence_id,broadcast_id),id FROM wa_recipients WHERE sent_at IS NOT NULL AND contact_id IS NOT NULL AND coalesce(sequence_id,broadcast_id) IS NOT NULL;

-- May this person get one more offer?
CREATE FUNCTION may_touch(company bigint, contact bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT coalesce((SELECT r.cap_n=0 OR (SELECT count(*) FROM touches t WHERE t.contact_id=contact AND t.at>now()-make_interval(days=>r.cap_days))<r.cap_n FROM sending_rules r WHERE r.company_id=company),true) $$;
-- Did this person open none of the last emails?
CREATE FUNCTION mail_asleep(company bigint, contact bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT coalesce((SELECT r.sleep_after>0 AND (SELECT count(*)>=r.sleep_after AND count(coalesce(z.opened_at,z.clicked_at))=0 FROM (SELECT p.opened_at,p.clicked_at FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id AND o.channel='email' WHERE p.contact_id=contact AND p.sent_at IS NOT NULL AND p.turn NOT LIKE 'test%' ORDER BY p.sent_at DESC LIMIT greatest(r.sleep_after,1)) z) FROM sending_rules r WHERE r.company_id=company),false) $$;
REVOKE ALL ON FUNCTION may_touch(bigint,bigint), mail_asleep(bigint,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION may_touch(bigint,bigint), mail_asleep(bigint,bigint) TO sy_app, sy_sys;
