-- Inbox tools and automatic answers.
ALTER TABLE messages DROP CONSTRAINT messages_direction_check;
ALTER TABLE messages ADD CONSTRAINT messages_direction_check CHECK (direction IN ('in','out','note')); -- a note is for the team only
ALTER TABLE messages ADD COLUMN reply_to bigint REFERENCES messages(id) ON DELETE SET NULL;
ALTER TABLE conversations ADD COLUMN labels int[] NOT NULL DEFAULT '{}', ADD COLUMN snoozed_until timestamptz, ADD COLUMN rating int CHECK (rating BETWEEN 1 AND 5), ADD COLUMN rated_at timestamptz, ADD COLUMN away_at timestamptz, ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(), ADD COLUMN closed_at timestamptz;
UPDATE conversations v SET created_at=coalesce((SELECT min(created_at) FROM messages m WHERE m.conversation_id=v.id),last_at);
CREATE INDEX ON conversations USING gin(labels);

CREATE TABLE chat_labels (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, color text NOT NULL DEFAULT 'blue' CHECK (color IN ('blue','purple','pink','orange','red','grey')), UNIQUE (company_id, name)
);
CREATE TABLE saved_replies (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, title text NOT NULL, shortcut text NOT NULL DEFAULT '', body text NOT NULL, used int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, title)
);
CREATE UNIQUE INDEX ON saved_replies(company_id, lower(shortcut)) WHERE shortcut<>'';

-- Files that Meta fetches from us: pictures in answers, templates and posts. The token in the address is the only key.
CREATE TABLE media_files (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, token text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''), name text NOT NULL, mime text NOT NULL, size bigint NOT NULL DEFAULT 0, library boolean NOT NULL DEFAULT false,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE chat_rules (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, kind text NOT NULL DEFAULT 'keyword' CHECK (kind IN ('keyword','welcome','away','comment')), enabled boolean NOT NULL DEFAULT true, position int NOT NULL DEFAULT 0,
  account_ids int[] NOT NULL DEFAULT '{}', words text[] NOT NULL DEFAULT '{}', match text NOT NULL DEFAULT 'contains' CHECK (match IN ('contains','exact','starts')), schedule_id bigint REFERENCES schedules(id) ON DELETE SET NULL, post_id text NOT NULL DEFAULT '',
  answer text NOT NULL DEFAULT '', buttons text[] NOT NULL DEFAULT '{}', link_text text NOT NULL DEFAULT '', link_url text NOT NULL DEFAULT '', file_id bigint REFERENCES media_files(id) ON DELETE SET NULL, comment_answers text[] NOT NULL DEFAULT '{}',
  tag text NOT NULL DEFAULT '', label_id bigint REFERENCES chat_labels(id) ON DELETE SET NULL, assign_id bigint REFERENCES users(id) ON DELETE SET NULL, after text NOT NULL DEFAULT 'stop' CHECK (after IN ('stop','ai')),
  runs int NOT NULL DEFAULT 0, last_at timestamptz, last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
CREATE TABLE chat_rule_runs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, rule_id bigint NOT NULL REFERENCES chat_rules(id) ON DELETE CASCADE, conversation_id bigint REFERENCES conversations(id) ON DELETE CASCADE, post_id text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON chat_rule_runs(rule_id, conversation_id);
CREATE INDEX ON chat_rule_runs(company_id, at);

ALTER TABLE meta_accounts ADD COLUMN assign_mode text NOT NULL DEFAULT 'none' CHECK (assign_mode IN ('none','least')), ADD COLUMN assign_users int[] NOT NULL DEFAULT '{}',
  ADD COLUMN rating_on boolean NOT NULL DEFAULT false, ADD COLUMN rating_text text NOT NULL DEFAULT 'How was our help today?', ADD COLUMN rating_thanks text NOT NULL DEFAULT 'Thank you for your answer.',
  ADD COLUMN menu jsonb NOT NULL DEFAULT '{}'; -- {"starters":[{"q":…,"a":…}],"items":[{"title":…,"url":…,"a":…}],"greeting":…}
