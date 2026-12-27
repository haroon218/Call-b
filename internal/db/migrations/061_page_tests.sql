-- Two versions of a landing page at the same time, until it is clear which one brings more entries.
CREATE TABLE landing_tests (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, page_id bigint NOT NULL REFERENCES landing_pages(id) ON DELETE CASCADE,
  blocks_a jsonb NOT NULL, blocks_b jsonb NOT NULL, note text NOT NULL DEFAULT '', share int NOT NULL DEFAULT 50 CHECK (share BETWEEN 5 AND 95), auto boolean NOT NULL DEFAULT true,
  visits_a int NOT NULL DEFAULT 0, visits_b int NOT NULL DEFAULT 0, leads_a int NOT NULL DEFAULT 0, leads_b int NOT NULL DEFAULT 0,
  started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz, kept text NOT NULL DEFAULT '' CHECK (kept IN ('','a','b')), why text NOT NULL DEFAULT '', told_at timestamptz,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, ended_by bigint REFERENCES users(id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX ON landing_tests(page_id) WHERE ended_at IS NULL;
CREATE INDEX ON landing_tests(company_id, page_id);
COMMENT ON COLUMN landing_tests.share IS 'How many of 100 visitors see the second version';
