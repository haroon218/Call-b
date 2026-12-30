-- An AI agent talks to the people of a campaign: what it should reach, what it asks, and what came out.
ALTER TABLE campaigns DROP CONSTRAINT campaigns_mode_check, ADD CONSTRAINT campaigns_mode_check CHECK (mode IN ('preview','progressive','power','predictive','broadcast','ai')),
  ADD agent_id bigint REFERENCES ai_agents(id) ON DELETE SET NULL, ADD goal text NOT NULL DEFAULT '', ADD opening text NOT NULL DEFAULT '', ADD machine_text text NOT NULL DEFAULT '',
  ADD questions jsonb NOT NULL DEFAULT '[]';
COMMENT ON COLUMN campaigns.questions IS '[{name, kind: text|number|yes_no|choice|date, options: "a, b", need, into: a field of the contact}]';
ALTER TABLE ai_calls ADD campaign_id bigint REFERENCES campaigns(id) ON DELETE SET NULL, ADD replies jsonb NOT NULL DEFAULT '{}', ADD result text NOT NULL DEFAULT '', ADD note text NOT NULL DEFAULT '';
COMMENT ON COLUMN ai_calls.replies IS 'What the person answered to the questions of the campaign';
CREATE INDEX ai_calls_campaign ON ai_calls(campaign_id,id DESC) WHERE campaign_id IS NOT NULL;
