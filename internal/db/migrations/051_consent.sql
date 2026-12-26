-- What people agreed to, what they chose, and the proof of it.
CREATE TABLE consent_rules (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE,
  need_yes text[] NOT NULL DEFAULT '{}' CHECK (need_yes <@ '{email,sms,whatsapp}'::text[]),
  page_title text NOT NULL DEFAULT '', page_text text NOT NULL DEFAULT '', pause boolean NOT NULL DEFAULT true,
  confirm_subject text NOT NULL DEFAULT '', confirm_text text NOT NULL DEFAULT '', confirm_button text NOT NULL DEFAULT '', confirm_again int NOT NULL DEFAULT 24 CHECK (confirm_again BETWEEN 0 AND 240),
  footer text NOT NULL DEFAULT ''
);
COMMENT ON COLUMN consent_rules.need_yes IS 'Ways over which campaigns only go to people who said yes. Other ways: everybody who did not say no';
COMMENT ON COLUMN consent_rules.footer IS 'Postal address and other words under every campaign email';

CREATE TABLE topics (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', position int NOT NULL DEFAULT 0,
  chosen_only boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON topics(company_id, lower(name));
COMMENT ON COLUMN topics.chosen_only IS 'Only people who chose it get it. Otherwise everybody who did not switch it off';
CREATE TABLE topic_choices (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, topic_id bigint NOT NULL REFERENCES topics(id) ON DELETE CASCADE, yes boolean NOT NULL, at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (contact_id, topic_id)
);
CREATE INDEX ON topic_choices(topic_id, yes);

ALTER TABLE contacts ADD COLUMN email_on_at timestamptz, ADD COLUMN sms_on_at timestamptz, ADD COLUMN paused_until timestamptz, ADD COLUMN unsure text[] NOT NULL DEFAULT '{}', ADD COLUMN email_asked_at timestamptz, ADD COLUMN email_asks int NOT NULL DEFAULT 0, ADD COLUMN email_ask jsonb NOT NULL DEFAULT '{}';
COMMENT ON COLUMN contacts.unsure IS 'Ways that a form asked about without a yes so far, or whose confirmation has not come. No campaigns over them until then';
CREATE INDEX ON contacts(email_asked_at) WHERE 'email'=ANY(unsure);

ALTER TABLE outreach ADD COLUMN topic_id bigint REFERENCES topics(id) ON DELETE SET NULL;
ALTER TABLE wa_broadcasts ADD COLUMN topic_id bigint REFERENCES topics(id) ON DELETE SET NULL;
ALTER TABLE sequences ADD COLUMN topic_id bigint REFERENCES topics(id) ON DELETE SET NULL;
ALTER TABLE web_forms ADD COLUMN ask text NOT NULL DEFAULT '', ADD COLUMN ask_ways text[] NOT NULL DEFAULT '{email}' CHECK (ask_ways <@ '{email,sms,whatsapp}'::text[]), ADD COLUMN topic_id bigint REFERENCES topics(id) ON DELETE SET NULL, ADD COLUMN confirm boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN web_forms.ask IS 'Words next to a box that people tick to get offers. Empty: the form does not ask';

-- Every yes and no. A trigger writes it, so no way of changing it can forget the record.
CREATE TABLE consents (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now(),
  way text NOT NULL CHECK (way IN ('email','sms','whatsapp','topic','pause')), topic text NOT NULL DEFAULT '', yes boolean NOT NULL,
  source text NOT NULL DEFAULT 'system', detail text NOT NULL DEFAULT '', words text NOT NULL DEFAULT '', ip text NOT NULL DEFAULT '', agent text NOT NULL DEFAULT '', by_user_id bigint REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX ON consents(company_id, id DESC);
CREATE INDEX ON consents(contact_id, id DESC);

-- The code says before a change where it comes from: set_config('sy.why', '{"source":…,"detail":…,"words":…,"ip":…,"agent":…,"user":…}', true)
CREATE FUNCTION note_consent(company bigint, contact bigint, way text, topic text, yes boolean, fallback text, about text) RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE w jsonb := coalesce(nullif(current_setting('sy.why', true), ''), '{}')::jsonb; BEGIN
  INSERT INTO consents(company_id,contact_id,way,topic,yes,source,detail,words,ip,agent,by_user_id)
    VALUES(company,contact,way,topic,yes,coalesce(nullif(w->>'source',''),nullif(fallback,''),'system'),coalesce(nullif(w->>'detail',''),about,''),coalesce(w->>'words',''),coalesce(w->>'ip',''),left(coalesce(w->>'agent',''),300),(SELECT id FROM users WHERE id=nullif(w->>'user','')::bigint));
END $$;
CREATE FUNCTION contact_consent() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ DECLARE fresh boolean := TG_OP='INSERT'; BEGIN
  IF NEW.email_off_at IS NOT NULL AND (fresh OR OLD.email_off_at IS NULL) THEN PERFORM note_consent(NEW.company_id,NEW.id,'email','',false,'',''); END IF;
  IF NEW.email_off_at IS NULL AND NOT fresh AND OLD.email_off_at IS NOT NULL OR NEW.email_on_at IS NOT NULL AND (fresh OR NEW.email_on_at IS DISTINCT FROM OLD.email_on_at) THEN PERFORM note_consent(NEW.company_id,NEW.id,'email','',true,'',''); END IF;
  IF NEW.sms_off_at IS NOT NULL AND (fresh OR OLD.sms_off_at IS NULL) THEN PERFORM note_consent(NEW.company_id,NEW.id,'sms','',false,'',''); END IF;
  IF NEW.sms_off_at IS NULL AND NOT fresh AND OLD.sms_off_at IS NOT NULL OR NEW.sms_on_at IS NOT NULL AND (fresh OR NEW.sms_on_at IS DISTINCT FROM OLD.sms_on_at) THEN PERFORM note_consent(NEW.company_id,NEW.id,'sms','',true,'',''); END IF;
  IF NEW.marketing_off_at IS NOT NULL AND (fresh OR OLD.marketing_off_at IS NULL) THEN PERFORM note_consent(NEW.company_id,NEW.id,'whatsapp','',false,NEW.marketing_off_by,''); END IF;
  IF NEW.marketing_off_at IS NULL AND NOT fresh AND OLD.marketing_off_at IS NOT NULL OR NEW.marketing_on_at IS NOT NULL AND (fresh OR NEW.marketing_on_at IS DISTINCT FROM OLD.marketing_on_at) THEN PERFORM note_consent(NEW.company_id,NEW.id,'whatsapp','',true,CASE WHEN NEW.marketing_on_from IN ('customer','team','meta') THEN NEW.marketing_on_from ELSE '' END,CASE WHEN NEW.marketing_on_from IN ('customer','team','meta') THEN '' ELSE NEW.marketing_on_from END); END IF;
  IF NOT fresh AND NEW.paused_until IS DISTINCT FROM OLD.paused_until AND (NEW.paused_until IS NOT NULL OR OLD.paused_until>now()) THEN PERFORM note_consent(NEW.company_id,NEW.id,'pause','',NEW.paused_until IS NULL,'',CASE WHEN NEW.paused_until IS NOT NULL THEN 'until '||to_char(NEW.paused_until,'YYYY-MM-DD') END); END IF;
  RETURN NULL; END $$;
-- A yes ends the doubt.
CREATE FUNCTION contact_sure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.email_on_at IS DISTINCT FROM OLD.email_on_at AND NEW.email_on_at IS NOT NULL THEN NEW.unsure := array_remove(NEW.unsure,'email'); END IF;
  IF NEW.sms_on_at IS DISTINCT FROM OLD.sms_on_at AND NEW.sms_on_at IS NOT NULL THEN NEW.unsure := array_remove(NEW.unsure,'sms'); END IF;
  IF NEW.marketing_on_at IS DISTINCT FROM OLD.marketing_on_at AND NEW.marketing_on_at IS NOT NULL THEN NEW.unsure := array_remove(NEW.unsure,'whatsapp'); END IF;
  RETURN NEW; END $$;
CREATE TRIGGER sure BEFORE UPDATE OF email_on_at,sms_on_at,marketing_on_at ON contacts FOR EACH ROW EXECUTE FUNCTION contact_sure();
CREATE TRIGGER consent_new AFTER INSERT ON contacts FOR EACH ROW WHEN (NEW.email_off_at IS NOT NULL OR NEW.email_on_at IS NOT NULL OR NEW.sms_off_at IS NOT NULL OR NEW.sms_on_at IS NOT NULL OR NEW.marketing_off_at IS NOT NULL OR NEW.marketing_on_at IS NOT NULL) EXECUTE FUNCTION contact_consent();
CREATE TRIGGER consent AFTER UPDATE OF email_off_at,email_on_at,sms_off_at,sms_on_at,marketing_off_at,marketing_on_at,paused_until ON contacts FOR EACH ROW EXECUTE FUNCTION contact_consent();
CREATE FUNCTION topic_consent() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF TG_OP='INSERT' OR NEW.yes<>OLD.yes THEN PERFORM note_consent(NEW.company_id,NEW.contact_id,'topic',(SELECT name FROM topics WHERE id=NEW.topic_id),NEW.yes,'',''); END IF; RETURN NULL; END $$;
CREATE TRIGGER consent AFTER INSERT OR UPDATE ON topic_choices FOR EACH ROW EXECUTE FUNCTION topic_consent();

-- What was known before starts the record.
INSERT INTO consents(company_id,contact_id,at,way,yes,source,detail) SELECT company_id,id,email_off_at,'email',false,'before','' FROM contacts WHERE email_off_at IS NOT NULL
  UNION ALL SELECT company_id,id,sms_off_at,'sms',false,'before','' FROM contacts WHERE sms_off_at IS NOT NULL
  UNION ALL SELECT company_id,id,marketing_off_at,'whatsapp',false,coalesce(nullif(marketing_off_by,''),'before'),'' FROM contacts WHERE marketing_off_at IS NOT NULL
  UNION ALL SELECT company_id,id,marketing_on_at,'whatsapp',true,'before',marketing_on_from FROM contacts WHERE marketing_on_at IS NOT NULL;

-- Does this person want offers by this way about this topic? way: email, sms, whatsapp, call
CREATE FUNCTION wants(k contacts, way text, topic bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT (k.paused_until IS NULL OR k.paused_until<now()) AND NOT way=ANY(k.unsure)
    AND NOT (coalesce((SELECT way=ANY(r.need_yes) FROM consent_rules r WHERE r.company_id=k.company_id),false) AND CASE way WHEN 'email' THEN k.email_on_at WHEN 'sms' THEN k.sms_on_at WHEN 'whatsapp' THEN k.marketing_on_at END IS NULL)
    AND coalesce((SELECT coalesce(c.yes, NOT t.chosen_only) FROM topics t LEFT JOIN topic_choices c ON c.topic_id=t.id AND c.contact_id=k.id WHERE t.id=topic AND t.company_id=k.company_id),true) $$;
REVOKE ALL ON FUNCTION wants(contacts,text,bigint), note_consent(bigint,bigint,text,text,boolean,text,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION wants(contacts,text,bigint) TO sy_app, sy_sys;
