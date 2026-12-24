-- Desk phones with their own setup file, shared desks, keys with lamps, intercom and paging, greetings, how long recordings stay, special opening days.
CREATE TABLE phone_keysets (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, keys jsonb NOT NULL DEFAULT '[]'
);
CREATE INDEX ON phone_keysets(company_id);
CREATE TABLE desk_phones (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, mac text NOT NULL DEFAULT '' CHECK (mac ~ '^([0-9a-f]{12})?$'),
  brand text NOT NULL DEFAULT 'other' CHECK (brand IN ('yealink','grandstream','fanvil','snom','poly','other')), model text NOT NULL DEFAULT '',
  shared boolean NOT NULL DEFAULT false, extension_id bigint REFERENCES extensions(id) ON DELETE SET NULL, signed_at timestamptz,
  keyset_id bigint REFERENCES phone_keysets(id) ON DELETE SET NULL, keys jsonb NOT NULL DEFAULT '[]', enabled boolean NOT NULL DEFAULT true,
  endpoint_id text UNIQUE, secret_enc text NOT NULL DEFAULT '', open_until timestamptz NOT NULL DEFAULT now()+interval '24 hours',
  fetched_at timestamptz, fetched_ip text NOT NULL DEFAULT '', fetched_agent text NOT NULL DEFAULT '', refused_at timestamptz, refused_ip text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON desk_phones(company_id,mac) WHERE mac<>'';
CREATE INDEX ON desk_phones(extension_id);
CREATE TABLE desk_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, token text NOT NULL UNIQUE, server text NOT NULL DEFAULT '', transport text NOT NULL DEFAULT 'udp' CHECK (transport IN ('udp','tcp')),
  admin_pw_enc text NOT NULL DEFAULT '', ntp text NOT NULL DEFAULT 'pool.ntp.org', book boolean NOT NULL DEFAULT true, sign_out_at time, nobody text NOT NULL DEFAULT 'inside' CHECK (nobody IN ('none','inside')),
  always_numbers text[] NOT NULL DEFAULT '{}', lang text NOT NULL DEFAULT 'en', old_token text NOT NULL DEFAULT '', old_until timestamptz
);
ALTER TABLE extensions ADD COLUMN pin_enc text NOT NULL DEFAULT '', ADD COLUMN greeting_text text NOT NULL DEFAULT '', ADD COLUMN greeting_lang text NOT NULL DEFAULT '',
  ADD COLUMN greeting_audio_id bigint REFERENCES audio_files(id) ON DELETE SET NULL, ADD COLUMN greeting_until timestamptz, ADD COLUMN message_seconds int NOT NULL DEFAULT 180 CHECK (message_seconds BETWEEN 0 AND 900);

CREATE TABLE page_groups (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, number text NOT NULL DEFAULT '', extensions bigint[] NOT NULL DEFAULT '{}', phones bigint[] NOT NULL DEFAULT '{}',
  talk_back boolean NOT NULL DEFAULT false, tone boolean NOT NULL DEFAULT true, who bigint[] NOT NULL DEFAULT '{}', max_seconds int NOT NULL DEFAULT 120 CHECK (max_seconds BETWEEN 10 AND 3600), enabled boolean NOT NULL DEFAULT true
);
CREATE UNIQUE INDEX ON page_groups(company_id,number) WHERE number<>'';
CREATE TABLE page_times (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, group_id bigint NOT NULL REFERENCES page_groups(id) ON DELETE CASCADE, name text NOT NULL, at time NOT NULL, days int[] NOT NULL DEFAULT '{1,2,3,4,5}',
  say text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT 'en', audio_id bigint REFERENCES audio_files(id) ON DELETE SET NULL, schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, enabled boolean NOT NULL DEFAULT true, last_on date
);
CREATE INDEX ON page_times(company_id);

CREATE TABLE keep_rules (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, calls_days int NOT NULL DEFAULT 0 CHECK (calls_days BETWEEN 0 AND 3650), voicemail_days int NOT NULL DEFAULT 0 CHECK (voicemail_days BETWEEN 0 AND 3650)
);
ALTER TABLE queues ADD COLUMN keep_days int CHECK (keep_days BETWEEN 0 AND 3650);
ALTER TABLE plans ADD COLUMN keep_days int NOT NULL DEFAULT 0 CHECK (keep_days BETWEEN 0 AND 3650);
ALTER TABLE recordings ADD COLUMN bytes bigint, ADD COLUMN keep boolean NOT NULL DEFAULT false;
CREATE INDEX ON recordings(company_id,created_at);

ALTER TABLE schedules ADD COLUMN forced text NOT NULL DEFAULT '' CHECK (forced IN ('','open','closed')), ADD COLUMN forced_until timestamptz, ADD COLUMN code text NOT NULL DEFAULT '' CHECK (code ~ '^[0-9]{0,2}$');
CREATE UNIQUE INDEX ON schedules(company_id,code) WHERE code<>'';
-- The special days of a schedule, and what was switched by hand. Every module reads them with this.
CREATE FUNCTION special_days(s schedules) RETURNS jsonb LANGUAGE sql STABLE AS $$
  SELECT CASE WHEN s.forced<>'' AND (s.forced_until IS NULL OR s.forced_until>now()) THEN s.holidays||to_jsonb('now '||s.forced||coalesce(' '||to_char(s.forced_until AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),'')) ELSE s.holidays END
$$;
-- Phones that are already on a desk get their transfer button and lamps too.
UPDATE ps_endpoints e SET allow_transfer='yes',allow_subscribe='yes',subscribe_context='lamps-'||x.company_id,set_var='TRANSFER_CONTEXT=desk-transfer' FROM extensions x WHERE x.endpoint_id=e.id AND x.kind='sip';
INSERT INTO ast_config_static(cat_metric,var_metric,filename,category,var_name,var_val) SELECT DISTINCT 100000+company_id,0,'extensions.conf','lamps-'||company_id,'exten','_[*0-9].,hint,Stasis:lamps-'||company_id||'-${EXTEN}' FROM extensions WHERE kind='sip';
ALTER TABLE extensions ADD COLUMN intercom boolean NOT NULL DEFAULT true;
-- Whether a phone is connected. Companies cannot read the table of Asterisk itself.
CREATE FUNCTION phone_online(ep text) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$ SELECT EXISTS (SELECT 1 FROM ps_contacts p WHERE p.endpoint=ep AND p.expiration_time>extract(epoch FROM now())) $$;
