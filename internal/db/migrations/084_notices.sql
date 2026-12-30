-- What people were told stays readable, and reaches the devices where they put the app.
CREATE TABLE notices (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind text NOT NULL, text text NOT NULL, path text NOT NULL DEFAULT '', bad boolean NOT NULL DEFAULT false, tag text NOT NULL DEFAULT '', times int NOT NULL DEFAULT 1,
  at timestamptz NOT NULL DEFAULT now(), seen_at timestamptz
);
CREATE INDEX ON notices(user_id,at DESC);
CREATE INDEX ON notices(at);
CREATE UNIQUE INDEX notices_one ON notices(user_id,tag) WHERE tag<>'' AND seen_at IS NULL; -- ten messages of one customer are one line
CREATE TABLE app_devices (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  family uuid NOT NULL, endpoint text NOT NULL UNIQUE, p256dh text NOT NULL, auth text NOT NULL, browser text NOT NULL DEFAULT '', device text NOT NULL DEFAULT '', installed boolean NOT NULL DEFAULT false, removed boolean NOT NULL DEFAULT false, -- removed: by the person, from another device
  fails int NOT NULL DEFAULT 0, error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz
);
CREATE INDEX ON app_devices(user_id);
CREATE TABLE app_keys (one boolean PRIMARY KEY DEFAULT true CHECK (one), public_key text NOT NULL, private_enc text NOT NULL);
