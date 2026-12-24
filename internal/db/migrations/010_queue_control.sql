-- An agent can belong to a queue and be signed out of it for a while. Queues say when supervisors should worry.
ALTER TABLE queue_members ADD COLUMN signed_in boolean NOT NULL DEFAULT true, ADD COLUMN changed_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE queues ADD COLUMN open_join boolean NOT NULL DEFAULT false, ADD COLUMN warn_waiting int NOT NULL DEFAULT 5, ADD COLUMN warn_seconds int NOT NULL DEFAULT 60;
