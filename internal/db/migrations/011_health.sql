-- Problems of the phone system, from the moment they appear until they are gone.
CREATE TABLE health_events (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, key text NOT NULL, area text NOT NULL, level text NOT NULL CHECK (level IN ('warn','bad')),
  title text NOT NULL, detail text NOT NULL DEFAULT '', started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz
);
CREATE UNIQUE INDEX ON health_events(key) WHERE ended_at IS NULL;
CREATE INDEX ON health_events(started_at DESC);
-- How well both sides of a call could hear each other. mos goes from 1 (unusable) to 4.4 (perfect).
CREATE TABLE call_quality (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE, side text NOT NULL CHECK (side IN ('agent','outside')),
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, trunk_id bigint REFERENCES trunks(id) ON DELETE SET NULL, mos numeric(3,2) NOT NULL, loss numeric(5,2) NOT NULL DEFAULT 0, jitter_ms int NOT NULL DEFAULT 0, rtt_ms int NOT NULL DEFAULT 0,
  silent boolean NOT NULL DEFAULT false, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON call_quality(call_id); CREATE INDEX ON call_quality(company_id, at DESC); CREATE INDEX ON call_quality(at DESC);
