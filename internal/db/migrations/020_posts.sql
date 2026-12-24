-- Posts that we plan and publish, what is on the pages, and comments.
CREATE TABLE posts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
  kind text NOT NULL DEFAULT 'post' CHECK (kind IN ('post','reel','story')), body text NOT NULL DEFAULT '', link text NOT NULL DEFAULT '', files bigint[] NOT NULL DEFAULT '{}', first_comment text NOT NULL DEFAULT '',
  draft boolean NOT NULL DEFAULT false, publish_at timestamptz, user_id bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON posts(company_id, publish_at);
CREATE TABLE post_targets (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE,
  body text, -- other words for this account
  state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','working','done','failed')), tries int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL DEFAULT now(),
  container text NOT NULL DEFAULT '', external_id text NOT NULL DEFAULT '', problem text NOT NULL DEFAULT '', done_at timestamptz, UNIQUE (post_id, account_id)
);
CREATE INDEX ON post_targets(next_at) WHERE state IN ('waiting','working');
CREATE TABLE social_posts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, external_id text NOT NULL,
  kind text NOT NULL DEFAULT 'post', body text NOT NULL DEFAULT '', image text NOT NULL DEFAULT '', link text NOT NULL DEFAULT '', posted_at timestamptz NOT NULL,
  likes int NOT NULL DEFAULT 0, comments int NOT NULL DEFAULT 0, shares int NOT NULL DEFAULT 0, saves int NOT NULL DEFAULT 0, reach int NOT NULL DEFAULT 0, views int NOT NULL DEFAULT 0, counted_at timestamptz NOT NULL DEFAULT now(), gone boolean NOT NULL DEFAULT false,
  UNIQUE (account_id, external_id)
);
CREATE INDEX ON social_posts(company_id, posted_at);
CREATE TABLE social_days (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, day date NOT NULL, followers int NOT NULL, PRIMARY KEY (account_id, day)
);
ALTER TABLE messages ADD COLUMN hidden boolean NOT NULL DEFAULT false, ADD COLUMN gone boolean NOT NULL DEFAULT false;
ALTER TABLE meta_accounts ADD COLUMN hide_words text[] NOT NULL DEFAULT '{}', ADD COLUMN hide_links boolean NOT NULL DEFAULT false, ADD COLUMN hide_numbers boolean NOT NULL DEFAULT false;
UPDATE messages m SET media=m.media||jsonb_build_object('post_id',v.context->>'post_id') FROM conversations v WHERE v.id=m.conversation_id AND v.kind='comment' AND m.direction='in' AND v.context ? 'post_id';
CREATE INDEX ON messages((media->>'post_id')) WHERE media ? 'post_id';
CREATE INDEX ON messages(reply_to) WHERE reply_to IS NOT NULL;
