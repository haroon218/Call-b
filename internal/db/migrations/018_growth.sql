-- Groups of customers, message series, broadcasts with a test of two templates, sending hours and a limit per person, and where sales came from.
CREATE TABLE segments (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, about text NOT NULL DEFAULT '', match text NOT NULL DEFAULT 'all' CHECK (match IN ('all','any')), rules jsonb NOT NULL DEFAULT '[]', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);
CREATE TABLE sequences (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, enabled boolean NOT NULL DEFAULT false,
  start_on text NOT NULL DEFAULT 'hand' CHECK (start_on IN ('hand','event','group')), event text NOT NULL DEFAULT '', conditions jsonb NOT NULL DEFAULT '[]', segment_id bigint REFERENCES segments(id) ON DELETE RESTRICT,
  stop_on_reply boolean NOT NULL DEFAULT true, stop_on_order boolean NOT NULL DEFAULT true, again_days int NOT NULL DEFAULT 0, from_hour int NOT NULL DEFAULT 9 CHECK (from_hour BETWEEN 0 AND 23), to_hour int NOT NULL DEFAULT 21 CHECK (to_hour BETWEEN 0 AND 24),
  steps jsonb NOT NULL DEFAULT '[]', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE sequence_people (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, sequence_id bigint NOT NULL REFERENCES sequences(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
  step int NOT NULL DEFAULT 0, next_at timestamptz NOT NULL DEFAULT now(), status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','done','stopped')), why text NOT NULL DEFAULT '', vars jsonb NOT NULL DEFAULT '{}', started_at timestamptz NOT NULL DEFAULT now(), ended_at timestamptz
);
CREATE UNIQUE INDEX ON sequence_people(sequence_id, contact_id) WHERE status='active';
CREATE INDEX ON sequence_people(next_at) WHERE status='active';
CREATE INDEX ON sequence_people(contact_id);

ALTER TABLE wa_broadcasts ADD COLUMN segment_id bigint REFERENCES segments(id) ON DELETE SET NULL, ADD COLUMN quiet_days int NOT NULL DEFAULT 0 CHECK (quiet_days BETWEEN 0 AND 90), ADD COLUMN from_hour int NOT NULL DEFAULT 0 CHECK (from_hour BETWEEN 0 AND 23), ADD COLUMN to_hour int NOT NULL DEFAULT 24 CHECK (to_hour BETWEEN 0 AND 24),
  ADD COLUMN template_b_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL, ADD COLUMN variables_b jsonb NOT NULL DEFAULT '[]', ADD COLUMN test_share int NOT NULL DEFAULT 20 CHECK (test_share BETWEEN 1 AND 100), ADD COLUMN test_hours int NOT NULL DEFAULT 4 CHECK (test_hours BETWEEN 1 AND 72),
  ADD COLUMN test_by text NOT NULL DEFAULT 'read' CHECK (test_by IN ('read','clicked','replied')), ADD COLUMN test_until timestamptz, ADD COLUMN winner text NOT NULL DEFAULT '', ADD COLUMN started_at timestamptz;
ALTER TABLE wa_recipients ALTER COLUMN broadcast_id DROP NOT NULL, ADD COLUMN sequence_id bigint REFERENCES sequences(id) ON DELETE CASCADE, ADD COLUMN step int NOT NULL DEFAULT 0, ADD COLUMN variant text NOT NULL DEFAULT '', ADD COLUMN sent_at timestamptz, ADD COLUMN read_at timestamptz, ADD COLUMN clicked_at timestamptz, ADD COLUMN replied_at timestamptz, ADD COLUMN retry_at timestamptz, ADD COLUMN tries int NOT NULL DEFAULT 0;
ALTER TABLE wa_recipients DROP CONSTRAINT wa_recipients_status_check, ADD CONSTRAINT wa_recipients_status_check CHECK (status IN ('pending','sent','delivered','read','replied','failed','skipped')), ADD CONSTRAINT wa_recipients_of CHECK (broadcast_id IS NOT NULL OR sequence_id IS NOT NULL);
UPDATE wa_recipients SET sent_at=updated_at WHERE status IN ('sent','delivered','read','replied');
CREATE INDEX ON wa_recipients(sequence_id, contact_id) WHERE sequence_id IS NOT NULL;
CREATE INDEX ON wa_recipients(company_id, phone, sent_at);
CREATE INDEX ON wa_recipients(contact_id, sent_at);
ALTER TABLE conversations ADD COLUMN ad_at timestamptz, ADD COLUMN link_at timestamptz;
UPDATE conversations SET ad_at=created_at WHERE context ? 'ad';
UPDATE conversations SET link_at=created_at WHERE link_id IS NOT NULL;
