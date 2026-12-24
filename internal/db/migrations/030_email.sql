-- Mail servers of the platform (no company) and of companies, and every email that went out.
CREATE TABLE mail_accounts (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE CASCADE,
  name text NOT NULL, host text NOT NULL, port int NOT NULL DEFAULT 587, security text NOT NULL DEFAULT 'starttls' CHECK (security IN ('starttls','tls','none')),
  username text NOT NULL DEFAULT '', password_enc text NOT NULL DEFAULT '', from_name text NOT NULL DEFAULT '', from_email text NOT NULL, reply_to text NOT NULL DEFAULT '',
  main boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true, checked_at timestamptz, last_error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON mail_accounts(company_id);
CREATE TABLE mail_platform (one boolean PRIMARY KEY DEFAULT true CHECK (one), shared boolean NOT NULL DEFAULT true, day_limit int NOT NULL DEFAULT 200);
INSERT INTO mail_platform DEFAULT VALUES;
CREATE TABLE emails (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, account_id bigint REFERENCES mail_accounts(id) ON DELETE SET NULL, shared boolean NOT NULL DEFAULT false,
  kind text NOT NULL, to_email text NOT NULL, subject text NOT NULL, body text NOT NULL DEFAULT '', button text NOT NULL DEFAULT '', link_enc text NOT NULL DEFAULT '', files jsonb NOT NULL DEFAULT '[]',
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed')), attempts int NOT NULL DEFAULT 0, next_attempt_at timestamptz NOT NULL DEFAULT now(), error text NOT NULL DEFAULT '',
  message_id text NOT NULL DEFAULT '', once text, user_id bigint REFERENCES users(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(), sent_at timestamptz
);
CREATE INDEX ON emails(next_attempt_at) WHERE status='pending';
CREATE INDEX ON emails(company_id,id DESC);
CREATE UNIQUE INDEX ON emails(once);
-- Links to choose a password. Only a hash is kept.
CREATE TABLE password_links (
  token_hash bytea PRIMARY KEY, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, purpose text NOT NULL CHECK (purpose IN ('invite','reset')),
  created_at timestamptz NOT NULL DEFAULT now(), expires_at timestamptz NOT NULL, used_at timestamptz
);
CREATE INDEX ON password_links(user_id);
ALTER TABLE queues ADD COLUMN notify_emails text[] NOT NULL DEFAULT '{}';
ALTER TABLE ring_groups ADD COLUMN notify_emails text[] NOT NULL DEFAULT '{}';
