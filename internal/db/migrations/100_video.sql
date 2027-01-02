-- Video meetings: rooms with a link, every time people met in one, who was there, what was written and recorded.
CREATE TABLE video_rooms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL DEFAULT 'room' CHECK (kind IN ('room','once','call')),
  token text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), enabled boolean NOT NULL DEFAULT true, room_id bigint UNIQUE REFERENCES conference_rooms(id) ON DELETE SET NULL,
  owner_id bigint REFERENCES users(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, ticket_id bigint REFERENCES tickets(id) ON DELETE SET NULL, deal_id bigint REFERENCES deals(id) ON DELETE SET NULL,
  calendar_id bigint REFERENCES meetings(id) ON DELETE CASCADE, call_id bigint REFERENCES calls(id) ON DELETE CASCADE, waiting boolean NOT NULL DEFAULT true, record boolean NOT NULL DEFAULT false, notes boolean NOT NULL DEFAULT false,
  max_people int NOT NULL DEFAULT 12 CHECK (max_people BETWEEN 2 AND 50), chat boolean NOT NULL DEFAULT true, share text NOT NULL DEFAULT 'all' CHECK (share IN ('all','host','nobody')), welcome text NOT NULL DEFAULT '', rate boolean NOT NULL DEFAULT false,
  ends_at timestamptz, created_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON video_rooms(company_id,kind,created_at DESC);
CREATE INDEX ON video_rooms(calendar_id);
CREATE INDEX ON video_rooms(contact_id);
COMMENT ON COLUMN video_rooms.kind IS 'room: a room for good; once: for one meeting; call: the picture beside a phone call';
COMMENT ON COLUMN video_rooms.room_id IS 'The conference room that people reach by phone: both are one room';
COMMENT ON COLUMN video_rooms.notes IS 'The AI writes down what was said';

CREATE TABLE video_meetings (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, room_id bigint NOT NULL REFERENCES video_rooms(id) ON DELETE CASCADE, started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz,
  people int NOT NULL DEFAULT 0, seconds int NOT NULL DEFAULT 0, minutes numeric(12,2) NOT NULL DEFAULT 0, price numeric(12,4) NOT NULL DEFAULT 0, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  notes_state text NOT NULL DEFAULT '' CHECK (notes_state IN ('','waiting','done','failed')), notes_error text NOT NULL DEFAULT '', summary text NOT NULL DEFAULT '', points jsonb NOT NULL DEFAULT '[]', todo jsonb NOT NULL DEFAULT '[]', words text NOT NULL DEFAULT ''
);
CREATE INDEX ON video_meetings(company_id,started_at DESC);
CREATE INDEX ON video_meetings(room_id);
CREATE INDEX ON video_meetings(contact_id);
COMMENT ON COLUMN video_meetings.minutes IS 'The minutes of everybody together, this is what costs';

CREATE TABLE video_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, room_id bigint NOT NULL REFERENCES video_rooms(id) ON DELETE CASCADE, meeting_id bigint REFERENCES video_meetings(id) ON DELETE CASCADE,
  key_hash bytea NOT NULL DEFAULT '', kind text NOT NULL DEFAULT 'web' CHECK (kind IN ('web','screen','phone')), of_id bigint REFERENCES video_people(id) ON DELETE CASCADE, name text NOT NULL DEFAULT '', host boolean NOT NULL DEFAULT false,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, call_id bigint REFERENCES calls(id) ON DELETE SET NULL,
  state text NOT NULL DEFAULT 'ready' CHECK (state IN ('asking','ready','in','left','refused','sent')), given boolean NOT NULL DEFAULT false, device text NOT NULL DEFAULT '', browser text NOT NULL DEFAULT '', ip text NOT NULL DEFAULT '',
  seen_at timestamptz NOT NULL DEFAULT now(), joined_at timestamptz, left_at timestamptz, seconds int NOT NULL DEFAULT 0, stars int CHECK (stars BETWEEN 1 AND 5), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON video_people(room_id,state);
CREATE INDEX ON video_people(meeting_id);
CREATE INDEX ON video_people(contact_id);
COMMENT ON COLUMN video_people.given IS 'The sign-in for the phone system was handed out';

CREATE TABLE video_chat (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, room_id bigint NOT NULL REFERENCES video_rooms(id) ON DELETE CASCADE, meeting_id bigint REFERENCES video_meetings(id) ON DELETE CASCADE,
  person_id bigint REFERENCES video_people(id) ON DELETE SET NULL, name text NOT NULL, text text NOT NULL, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON video_chat(room_id,id);

CREATE TABLE video_records (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, meeting_id bigint NOT NULL REFERENCES video_meetings(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('sound','picture')),
  path text NOT NULL DEFAULT '', bytes bigint NOT NULL DEFAULT 0, seconds int NOT NULL DEFAULT 0, parts int NOT NULL DEFAULT 0, done boolean NOT NULL DEFAULT false, started_at timestamptz NOT NULL DEFAULT now(), created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON video_records(meeting_id);

ALTER TABLE companies ADD video_price numeric(12,6) NOT NULL DEFAULT 0;
COMMENT ON COLUMN companies.video_price IS 'For one minute of one person in a video meeting';
ALTER TABLE ledger DROP CONSTRAINT ledger_kind_check, ADD CONSTRAINT ledger_kind_check CHECK (kind IN ('topup','call','refund','correction','ai','sms','number','customer','video'));
ALTER TABLE meetings ADD video boolean NOT NULL DEFAULT false;
COMMENT ON COLUMN meetings.video IS 'The place is a video room of our own';

UPDATE roles SET permissions=permissions||'{video.view,video.host}' WHERE 'contacts.view'=ANY(permissions) AND NOT 'video.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{video.edit}' WHERE 'telephony.edit'=ANY(permissions) AND NOT 'video.edit'=ANY(permissions);

-- Who sees only some customers sees the meetings with those customers, and those with nobody.
CREATE POLICY seen ON video_rooms AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR contact_id IS NULL OR owner_id=(SELECT see_me()) OR EXISTS (SELECT 1 FROM contacts x WHERE x.id=contact_id) OR see_passed('video_rooms',id));
CREATE TRIGGER a_see_pass BEFORE INSERT OR UPDATE ON video_rooms FOR EACH ROW EXECUTE FUNCTION see_pass();
CREATE POLICY seen ON video_meetings AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR contact_id IS NULL OR user_id=(SELECT see_me()) OR EXISTS (SELECT 1 FROM contacts x WHERE x.id=contact_id));

-- What the database does by itself does not depend on what somebody may see.
ALTER FUNCTION number_moved() SET app.see TO '';

-- Whatever deletes a recording, its file has to go too. The files wait here until the server has removed them.
CREATE TABLE gone_files (id bigserial PRIMARY KEY, path text NOT NULL, at timestamptz NOT NULL DEFAULT now());
REVOKE ALL ON gone_files FROM sy_app;
CREATE FUNCTION video_gone() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public SET app.see TO '' AS $$ BEGIN INSERT INTO gone_files(path) VALUES (OLD.path); RETURN OLD; END $$;
CREATE TRIGGER z_gone AFTER DELETE ON video_records FOR EACH ROW WHEN (OLD.path<>'') EXECUTE FUNCTION video_gone();
