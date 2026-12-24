-- Forwarding and do not disturb, per extension. A target is an internal number or an outside one.
ALTER TABLE extensions ADD COLUMN dnd boolean NOT NULL DEFAULT false, ADD COLUMN fwd_always text NOT NULL DEFAULT '', ADD COLUMN fwd_busy text NOT NULL DEFAULT '', ADD COLUMN fwd_no_answer text NOT NULL DEFAULT '',
  ADD COLUMN fwd_offline text NOT NULL DEFAULT '', ADD COLUMN also_ring text NOT NULL DEFAULT '';
CREATE TABLE ring_groups (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, number text CHECK (number ~ '^[1-9][0-9]{1,5}$'),
  strategy text NOT NULL DEFAULT 'all' CHECK (strategy IN ('all','order','random')), ring_seconds int NOT NULL DEFAULT 20 CHECK (ring_seconds BETWEEN 5 AND 120), record_calls boolean NOT NULL DEFAULT true,
  else_type text NOT NULL DEFAULT '' CHECK (else_type IN ('','queue','extension','flow','number','group')), else_id bigint, else_number text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true, UNIQUE (company_id, number)
);
CREATE TABLE ring_group_members (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, group_id bigint NOT NULL REFERENCES ring_groups(id) ON DELETE CASCADE, extension_id bigint NOT NULL REFERENCES extensions(id) ON DELETE CASCADE,
  position int NOT NULL DEFAULT 1, UNIQUE (group_id, extension_id)
);
ALTER TABLE numbers DROP CONSTRAINT numbers_dest_type_check;
ALTER TABLE numbers ADD CONSTRAINT numbers_dest_type_check CHECK (dest_type IN ('','flow','queue','extension','group'));
CREATE TABLE blocked_numbers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, phone text NOT NULL, action text NOT NULL DEFAULT 'reject' CHECK (action IN ('reject','busy','message')),
  reason text NOT NULL DEFAULT '', hits int NOT NULL DEFAULT 0, last_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, phone)
);
CREATE TABLE phonebook (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, phone text NOT NULL, code text CHECK (code ~ '^[0-6][0-9]{0,2}$'), note text NOT NULL DEFAULT '', UNIQUE (company_id, code)
);
ALTER TABLE callbacks ADD COLUMN user_id bigint REFERENCES users(id) ON DELETE CASCADE, ADD COLUMN note text NOT NULL DEFAULT '', ADD COLUMN told_at timestamptz, ADD COLUMN done_at timestamptz;
CREATE INDEX ON callbacks(company_id, phone) WHERE status='pending';
UPDATE roles SET permissions=array_append(permissions,'callcentre.edit') WHERE 'queues.edit'=ANY(permissions);
UPDATE roles SET permissions=array_append(permissions,'clients.edit') WHERE 'orders.edit'=ANY(permissions);
