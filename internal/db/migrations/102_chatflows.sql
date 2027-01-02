-- Chat flows: workflows that begin when somebody writes in a chat.
ALTER TABLE automation_runs ADD conversation_id bigint REFERENCES conversations(id) ON DELETE SET NULL;
COMMENT ON COLUMN automation_runs.conversation_id IS 'The chat that this run talks in';
CREATE INDEX ON automation_runs(conversation_id, started_at) WHERE conversation_id IS NOT NULL;
ALTER TABLE automations ADD position int NOT NULL DEFAULT 0;
COMMENT ON COLUMN automations.position IS 'Chat flows: the first one that fits begins';
