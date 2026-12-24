-- Conference rooms: a number that several people call to talk together.
CREATE TABLE conference_rooms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, number text NOT NULL DEFAULT '', pin text NOT NULL DEFAULT '',
  max_people int NOT NULL DEFAULT 20 CHECK (max_people BETWEEN 2 AND 100), record_calls boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX conference_rooms_number ON conference_rooms(company_id,number) WHERE number<>'';
ALTER TABLE numbers DROP CONSTRAINT numbers_dest_type_check;
ALTER TABLE numbers ADD CONSTRAINT numbers_dest_type_check CHECK (dest_type IN ('','flow','queue','extension','group','room'));
