-- Queues run in Asterisk itself (app_queue). Asterisk reads them live through these views, so there is one place for every setting.
ALTER TABLE queues DROP CONSTRAINT queues_strategy_check;
ALTER TABLE queues ADD CONSTRAINT queues_strategy_check CHECK (strategy IN ('ring_all','longest_idle','round_robin','fewest_calls','random','weighted','linear','skills')),
  ADD COLUMN announce_wait boolean NOT NULL DEFAULT false,                                                       -- tell how long it may take
  ADD COLUMN message_audio_id bigint REFERENCES audio_files(id) ON DELETE SET NULL,                              -- repeated message while waiting
  ADD COLUMN message_seconds int NOT NULL DEFAULT 60 CHECK (message_seconds BETWEEN 15 AND 1800),
  ADD COLUMN hear text NOT NULL DEFAULT 'music' CHECK (hear IN ('music','ringing')),
  ADD COLUMN when_empty text NOT NULL DEFAULT 'let_in' CHECK (when_empty IN ('let_in','nobody_here','nobody_ready')), -- who is let in when no agent is there
  ADD COLUMN leave_empty boolean NOT NULL DEFAULT false,                                                         -- the same rule for callers who already wait
  ADD COLUMN next_level_seconds int NOT NULL DEFAULT 0 CHECK (next_level_seconds BETWEEN 0 AND 3600),            -- 0: the next level helps as soon as a level is busy
  ADD COLUMN pause_after_missed int NOT NULL DEFAULT 3 CHECK (pause_after_missed BETWEEN 0 AND 20),
  ADD COLUMN tell_agent text NOT NULL DEFAULT 'nothing' CHECK (tell_agent IN ('nothing','queue','queue_and_wait')),
  ADD COLUMN same_agent_seconds int NOT NULL DEFAULT 0 CHECK (same_agent_seconds BETWEEN 0 AND 600),             -- wait this long for the agent who spoke to them last
  ADD COLUMN native_say text NOT NULL DEFAULT '';                                                                -- sound files for Asterisk, written by the server
ALTER TABLE queue_members ADD COLUMN paused boolean NOT NULL DEFAULT false, ADD COLUMN pause_reason text NOT NULL DEFAULT '';

-- A queue that rings in a fixed order has another name: Asterisk cannot change to that order while a queue is in memory.
CREATE FUNCTION native_queue(id bigint, strategy text) RETURNS text LANGUAGE sql IMMUTABLE AS $$ SELECT 'q'||id||CASE WHEN strategy='linear' THEN 'l' ELSE '' END $$;

CREATE VIEW ast_queues AS SELECT native_queue(id,strategy) AS name, moh_class AS musiconhold,
  CASE strategy WHEN 'ring_all' THEN 'ringall' WHEN 'round_robin' THEN 'rrmemory' WHEN 'fewest_calls' THEN 'fewestcalls' WHEN 'random' THEN 'random' WHEN 'weighted' THEN 'wrandom' WHEN 'linear' THEN 'linear' ELSE 'leastrecent' END AS strategy,
  ring_seconds AS timeout, 1 AS retry, 'app'::text AS timeoutpriority, 'no'::text AS timeoutrestart, priority AS weight, 'yes'::text AS autofill, max_waiting AS maxlen, 'no'::text AS ringinuse, 0 AS wrapuptime, 'no'::text AS autopause,
  sla_seconds AS servicelevel, CASE WHEN announce_position OR announce_wait THEN announce_seconds ELSE 0 END AS announce_frequency, 15 AS min_announce_frequency, CASE WHEN announce_position THEN 'yes' ELSE 'no' END AS announce_position,
  CASE WHEN announce_wait THEN 'yes' ELSE 'no' END AS announce_holdtime, 0 AS announce_round_seconds, 'no'::text AS announce_to_first_user, nullif(native_say,'') AS periodic_announce,
  CASE WHEN native_say='' THEN 0 WHEN message_audio_id IS NOT NULL THEN message_seconds ELSE announce_seconds END AS periodic_announce_frequency, CASE WHEN callback_enabled THEN 5 WHEN message_audio_id IS NOT NULL THEN message_seconds ELSE -1 END AS periodic_announce_startdelay,
  CASE when_empty WHEN 'nobody_here' THEN 'unavailable,invalid,unknown' WHEN 'nobody_ready' THEN 'paused,unavailable,invalid,unknown' ELSE 'no' END AS joinempty,
  CASE WHEN leave_empty THEN CASE when_empty WHEN 'nobody_here' THEN 'unavailable,invalid,unknown' WHEN 'nobody_ready' THEN 'paused,unavailable,invalid,unknown' ELSE 'no' END ELSE 'no' END AS leavewhenempty,
  CASE WHEN next_level_seconds>0 THEN 'w'||id END AS defaultrule, 'no'::text AS setinterfacevar, 'no'::text AS setqueuevar, 'no'::text AS setqueueentryvar, 'no'::text AS reportholdtime
  FROM queues WHERE enabled;

-- Agents. The interface leads back to the server, which rings the phones of the person; the state comes from the server too, so a phone that Asterisk misjudges cannot block a queue.
CREATE VIEW ast_queue_members AS SELECT m.id::text AS uniqueid, native_queue(q.id,q.strategy) AS queue_name, 'Local/a'||lpad(m.user_id::text,8,'0')||'@sy-agent/n' AS interface, 'Stasis:agent-'||m.user_id AS state_interface,
  regexp_replace(u.name,'[^[:alnum:] ._-]','','g')||' #'||u.id AS membername, CASE WHEN q.strategy='weighted' THEN m.level-1 ELSE (m.level-1)*10+CASE WHEN q.strategy='skills' AND q.required_skill<>'' THEN greatest(0,9-s.lvl) ELSE 0 END END AS penalty,
  m.paused::int AS paused, m.pause_reason AS reason_paused, 'no'::text AS ringinuse, 0 AS wrapuptime
  FROM queue_members m JOIN queues q ON q.id=m.queue_id JOIN users u ON u.id=m.user_id AND u.status='active'
  LEFT JOIN LATERAL (SELECT max(CASE WHEN x.value ~ '^[0-9]+$' THEN x.value::int ELSE 0 END) AS lvl FROM jsonb_each_text(u.skills) x WHERE lower(x.key)=lower(q.required_skill)) s ON true
  WHERE m.signed_in AND q.enabled AND (q.strategy<>'skills' OR q.required_skill='' OR s.lvl>0);
-- QueuePause writes the pause back.
CREATE FUNCTION ast_member_write() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  UPDATE queue_members SET paused=(NEW.paused<>0), pause_reason=coalesce(NEW.reason_paused,'') WHERE id=OLD.uniqueid::bigint; RETURN NEW; END $$;
CREATE TRIGGER write INSTEAD OF UPDATE ON ast_queue_members FOR EACH ROW EXECUTE FUNCTION ast_member_write();

-- Which levels may answer after how many seconds.
CREATE VIEW ast_queue_rules AS SELECT 'w'||q.id AS rule_name, (q.next_level_seconds*k)::text AS time, ''::text AS min_penalty, (k*10+9)::text AS max_penalty, ''::text AS raise_penalty FROM queues q, generate_series(1,9) k WHERE q.enabled AND q.next_level_seconds>0;

-- Asterisk's own queue log. The trigger finds out whose entry it is.
CREATE TABLE queue_log (
  id bigserial PRIMARY KEY, at timestamptz NOT NULL DEFAULT now(), time text, callid text, queuename text, agent text, event text, data text, data1 text, data2 text, data3 text, data4 text, data5 text,
  company_id bigint REFERENCES companies(id) ON DELETE CASCADE, queue_id bigint REFERENCES queues(id) ON DELETE CASCADE, user_id bigint REFERENCES users(id) ON DELETE SET NULL, call_id bigint
);
CREATE INDEX ON queue_log(company_id, at);
CREATE INDEX ON queue_log(call_id);
CREATE INDEX ON queue_log(at);
CREATE FUNCTION queue_log_owner() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF NEW.event IN ('ADDMEMBER','REMOVEMEMBER','PAUSE','UNPAUSE') OR NEW.event='RINGNOANSWER' AND coalesce(NEW.data1,'') ~ '^[0-9]{1,3}$' THEN RETURN NULL; END IF; -- loading, offers that the server passed on at once, and breaks in each queue (PAUSEALL is the same for all)
  SELECT q.id,q.company_id INTO NEW.queue_id,NEW.company_id FROM queues q WHERE q.id=substring(NEW.queuename FROM '^q([0-9]+)')::bigint;
  SELECT u.id INTO NEW.user_id FROM users u WHERE u.id=substring(NEW.agent FROM ' #([0-9]+)$')::bigint; -- Asterisk logs the name of the member
  IF NEW.company_id IS NULL THEN SELECT u.company_id INTO NEW.company_id FROM users u WHERE u.id=NEW.user_id; END IF;
  NEW.call_id := substring(NEW.callid FROM '^sy-q([0-9]+)-')::bigint;
  RETURN NEW; END $$;
CREATE TRIGGER owner BEFORE INSERT ON queue_log FOR EACH ROW EXECUTE FUNCTION queue_log_owner();
