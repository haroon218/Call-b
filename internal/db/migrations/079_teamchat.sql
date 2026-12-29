-- Colleagues write to each other: two people, a group, or an open room that everybody can join.
CREATE TABLE talk_rooms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('direct','group','open')), name text NOT NULL DEFAULT '', about text NOT NULL DEFAULT '',
  pair text, created_by bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), closed_at timestamptz, UNIQUE(company_id,pair)
);
COMMENT ON COLUMN talk_rooms.pair IS 'The two people of a direct chat, the smaller number first, so that there is only one chat between them';
CREATE TABLE talk_messages (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, room_id bigint NOT NULL REFERENCES talk_rooms(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE SET NULL, who text NOT NULL DEFAULT '',
  kind text NOT NULL DEFAULT 'text' CHECK (kind IN ('text','info')), body text NOT NULL DEFAULT '', reply_to bigint REFERENCES talk_messages(id) ON DELETE SET NULL, tells bigint[] NOT NULL DEFAULT '{}',
  link_res text NOT NULL DEFAULT '', link_id bigint, link_title text NOT NULL DEFAULT '', file_name text NOT NULL DEFAULT '', file_mime text NOT NULL DEFAULT '', file_size bigint NOT NULL DEFAULT 0, token text UNIQUE,
  at timestamptz NOT NULL DEFAULT now(), edited_at timestamptz, deleted_at timestamptz
);
COMMENT ON COLUMN talk_messages.tells IS 'Who is named in the message with @, or 0 for everybody in the room';
CREATE INDEX ON talk_messages(room_id,id DESC); CREATE INDEX ON talk_messages(company_id,at); CREATE INDEX ON talk_messages(company_id,link_res,link_id) WHERE link_id IS NOT NULL;
CREATE TABLE talk_members (
  room_id bigint NOT NULL REFERENCES talk_rooms(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  read_to bigint NOT NULL DEFAULT 0, since bigint NOT NULL DEFAULT 0, muted boolean NOT NULL DEFAULT false, mailed_to bigint NOT NULL DEFAULT 0, joined_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(room_id,user_id)
);
CREATE INDEX ON talk_members(user_id);
ALTER TABLE companies ADD COLUMN talk_on boolean NOT NULL DEFAULT true, ADD COLUMN talk_groups text NOT NULL DEFAULT 'all' CHECK (talk_groups IN ('all','managers')), ADD COLUMN talk_files boolean NOT NULL DEFAULT true;
REVOKE ALL ON talk_rooms, talk_messages, talk_members FROM sy_app;
-- Everybody who works in a company may write to colleagues; who leads people may also make and close open rooms.
UPDATE roles SET permissions=array_append(permissions,'talk.use') WHERE NOT 'talk.use'=ANY(permissions) AND NOT 'portal.view'=ANY(permissions);
UPDATE roles SET permissions=array_append(permissions,'talk.manage') WHERE ('users.edit'=ANY(permissions) OR 'users.view'=ANY(permissions) AND 'plan.edit'=ANY(permissions)) AND NOT 'talk.manage'=ANY(permissions);
-- Two contacts became one: messages about the second one lead to the first. A company cannot write into the chat itself.
CREATE FUNCTION talk_moved(keep bigint, gone bigint) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path=public AS $$
  UPDATE talk_messages m SET link_id=k.id,link_title=coalesce(nullif(k.name,''),m.link_title) FROM contacts k, contacts d WHERE k.id=keep AND d.id=gone AND d.company_id=k.company_id AND k.company_id=nullif(current_setting('app.company_id',true),'')::bigint AND m.company_id=k.company_id AND m.link_res='contacts' AND m.link_id=gone;
$$;
