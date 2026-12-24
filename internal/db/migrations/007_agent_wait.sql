-- How long an answered campaign call waits for an agent before it hears the message that nobody is free.
ALTER TABLE campaigns ADD COLUMN agent_wait_seconds int NOT NULL DEFAULT 10 CHECK (agent_wait_seconds BETWEEN 1 AND 60);
