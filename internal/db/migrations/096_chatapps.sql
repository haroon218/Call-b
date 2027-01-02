-- Two more ways into the Inbox: Telegram bots, and any other app that is connected over our API.
ALTER TABLE meta_accounts DROP CONSTRAINT meta_accounts_channel, ADD CONSTRAINT meta_accounts_channel CHECK (channel IN ('whatsapp','facebook','instagram','ads','phone','web','sms','telegram','own'));
CREATE UNIQUE INDEX meta_accounts_telegram ON meta_accounts(external_id) WHERE channel='telegram';

CREATE TABLE chat_apps (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint UNIQUE REFERENCES meta_accounts(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('telegram','own')),
  name text NOT NULL, enabled boolean NOT NULL DEFAULT true, token_enc text NOT NULL DEFAULT '', username text NOT NULL DEFAULT '', about text NOT NULL DEFAULT '', greeting text NOT NULL DEFAULT '', start_text text NOT NULL DEFAULT 'Hello {{name}}! How can we help you?',
  ask_phone text NOT NULL DEFAULT 'may' CHECK (ask_phone IN ('no','may','first')), ask_text text NOT NULL DEFAULT 'Share your phone number, so we find your orders.', ask_button text NOT NULL DEFAULT 'Share my number', ask_thanks text NOT NULL DEFAULT 'Thank you!',
  app_label text NOT NULL DEFAULT '', app_url text NOT NULL DEFAULT '', send_url text NOT NULL DEFAULT '', pull boolean NOT NULL DEFAULT false, next_update bigint NOT NULL DEFAULT 0,
  state text NOT NULL DEFAULT 'new' CHECK (state IN ('new','on','error')), problem text NOT NULL DEFAULT '', business boolean NOT NULL DEFAULT false, fails int NOT NULL DEFAULT 0, checked_at timestamptz, seen_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON chat_apps(company_id);
COMMENT ON COLUMN chat_apps.pull IS 'Telegram cannot reach our address, so we ask for new messages';
COMMENT ON COLUMN chat_apps.seen_at IS 'When the last message came';

-- Who writes through such an app.
CREATE TABLE chat_app_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, app_id bigint NOT NULL REFERENCES chat_apps(id) ON DELETE CASCADE, conversation_id bigint NOT NULL UNIQUE REFERENCES conversations(id) ON DELETE CASCADE,
  user_id text NOT NULL, username text NOT NULL DEFAULT '', name text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '', proved boolean NOT NULL DEFAULT false, asked_at timestamptz,
  business_id text NOT NULL DEFAULT '', offers boolean NOT NULL DEFAULT true, gone_at timestamptz, first_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON chat_app_people(app_id);
CREATE INDEX ON chat_app_people(company_id);
COMMENT ON COLUMN chat_app_people.business_id IS 'The person wrote to the own Telegram account of somebody in the team, which is connected to the bot';
COMMENT ON COLUMN chat_app_people.gone_at IS 'The person blocked the bot';

ALTER TABLE outreach DROP CONSTRAINT outreach_channel_check, ADD CONSTRAINT outreach_channel_check CHECK (channel IN ('email','sms','call','push','telegram'));
ALTER TABLE touches DROP CONSTRAINT touches_way_check, ADD CONSTRAINT touches_way_check CHECK (way IN ('email','sms','call','whatsapp','push','telegram'));
ALTER TABLE consents DROP CONSTRAINT consents_way_check, ADD CONSTRAINT consents_way_check CHECK (way IN ('email','sms','whatsapp','push','telegram','topic','pause'));
-- Whoever runs website chats or Meta also runs these. Companies get the module from their plan.
UPDATE roles SET permissions=array_append(permissions,'chatapps.edit') WHERE ('webchat.edit'=ANY(permissions) OR 'meta.edit'=ANY(permissions)) AND NOT 'chatapps.edit'=ANY(permissions);
-- The record of every yes and no knows Telegram too.
CREATE FUNCTION app_consent() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ DECLARE who bigint; BEGIN
  SELECT v.contact_id INTO who FROM conversations v JOIN meta_accounts a ON a.id=v.account_id AND a.channel='telegram' WHERE v.id=NEW.conversation_id;
  IF who IS NOT NULL THEN PERFORM note_consent(NEW.company_id,who,'telegram','',NEW.offers,'message',NEW.name); END IF;
  RETURN NULL; END $$;
CREATE TRIGGER consent AFTER UPDATE OF offers ON chat_app_people FOR EACH ROW WHEN (NEW.offers<>OLD.offers) EXECUTE FUNCTION app_consent();
-- May this person in a chat get one more offer? For known people the contact counts, for the others the chat.
CREATE FUNCTION may_app(company bigint, who bigint) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT coalesce((SELECT r.cap_n=0 OR (SELECT count(*) FROM outreach_people x JOIN outreach o ON o.id=x.outreach_id AND o.channel='telegram' AND o.kind='campaign' WHERE x.company_id=company AND x.address=who::text AND x.sent_at>now()-make_interval(days=>r.cap_days) AND x.turn NOT LIKE 'test%')<r.cap_n FROM sending_rules r WHERE r.company_id=company),true) $$;
REVOKE ALL ON FUNCTION may_app(bigint,bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION may_app(bigint,bigint) TO sy_app, sy_sys;
CREATE INDEX outreach_people_address ON outreach_people(company_id,address);
