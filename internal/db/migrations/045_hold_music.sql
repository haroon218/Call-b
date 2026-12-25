-- Hold music of a company: lists of its own audio files. Asterisk reads them as playlists.
CREATE TABLE hold_music (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, files int[] NOT NULL DEFAULT '{}', shuffle boolean NOT NULL DEFAULT false,
  main boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON hold_music(company_id) WHERE main;
ALTER TABLE queues ADD COLUMN music_id bigint REFERENCES hold_music(id) ON DELETE SET NULL;

-- The server calls this with the folder where Asterisk finds the sounds.
CREATE FUNCTION hold_music_sync(music bigint, dir text) RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  DELETE FROM musiconhold_entry WHERE name='m'||music;
  INSERT INTO musiconhold(name,mode,sort,stamp) SELECT 'm'||id,'playlist',CASE WHEN shuffle THEN 'randstart' ELSE '' END,now() FROM hold_music WHERE id=music
    ON CONFLICT (name) DO UPDATE SET mode='playlist',sort=EXCLUDED.sort,stamp=now();
  INSERT INTO musiconhold_entry(name,position,entry) SELECT 'm'||m.id,row_number() OVER (ORDER BY f.n),dir||'/'||a.path FROM hold_music m, unnest(m.files) WITH ORDINALITY f(id,n) JOIN audio_files a ON a.id=f.id
    WHERE m.id=music AND a.company_id=m.company_id AND a.path<>''; END $$;
CREATE FUNCTION hold_music_gone() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  DELETE FROM musiconhold_entry WHERE name='m'||OLD.id; DELETE FROM musiconhold WHERE name='m'||OLD.id; RETURN OLD; END $$;
CREATE TRIGGER gone AFTER DELETE ON hold_music FOR EACH ROW EXECUTE FUNCTION hold_music_gone();
CREATE FUNCTION audio_file_gone() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF OLD.path<>'' THEN DELETE FROM musiconhold_entry e USING hold_music m WHERE e.name='m'||m.id AND m.company_id=OLD.company_id AND right(e.entry,length(OLD.path)+1)='/'||OLD.path; END IF;
  UPDATE hold_music SET files=array_remove(files,OLD.id::int) WHERE company_id=OLD.company_id AND OLD.id::int=ANY(files); RETURN OLD; END $$;
CREATE TRIGGER gone AFTER DELETE ON audio_files FOR EACH ROW EXECUTE FUNCTION audio_file_gone();
REVOKE ALL ON FUNCTION hold_music_sync(bigint,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION hold_music_sync(bigint,text) TO sy_sys;

-- What a caller of this company hears: the chosen list, else the main one of the company, else the music that comes with Asterisk. Lists without files do not count.
CREATE FUNCTION hold_class(company bigint, music bigint) RETURNS text LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  SELECT coalesce((SELECT 'm'||m.id FROM hold_music m WHERE m.company_id=company AND (m.id=music OR m.main) AND EXISTS (SELECT 1 FROM musiconhold_entry e WHERE e.name='m'||m.id) ORDER BY m.id=music DESC NULLS LAST LIMIT 1),'default') $$;
CREATE OR REPLACE VIEW ast_queues AS SELECT native_queue(id,strategy) AS name, CASE WHEN moh_class NOT IN ('','default') THEN moh_class ELSE hold_class(company_id,music_id) END::text AS musiconhold,
  CASE strategy WHEN 'ring_all' THEN 'ringall' WHEN 'round_robin' THEN 'rrmemory' WHEN 'fewest_calls' THEN 'fewestcalls' WHEN 'random' THEN 'random' WHEN 'weighted' THEN 'wrandom' WHEN 'linear' THEN 'linear' ELSE 'leastrecent' END AS strategy,
  ring_seconds AS timeout, 1 AS retry, 'app'::text AS timeoutpriority, 'no'::text AS timeoutrestart, priority AS weight, 'yes'::text AS autofill, max_waiting AS maxlen, 'no'::text AS ringinuse, 0 AS wrapuptime, 'no'::text AS autopause,
  sla_seconds AS servicelevel, CASE WHEN announce_position OR announce_wait THEN announce_seconds ELSE 0 END AS announce_frequency, 15 AS min_announce_frequency, CASE WHEN announce_position THEN 'yes' ELSE 'no' END AS announce_position,
  CASE WHEN announce_wait THEN 'yes' ELSE 'no' END AS announce_holdtime, 0 AS announce_round_seconds, 'no'::text AS announce_to_first_user, nullif(native_say,'') AS periodic_announce,
  CASE WHEN native_say='' THEN 0 WHEN message_audio_id IS NOT NULL THEN message_seconds ELSE announce_seconds END AS periodic_announce_frequency, CASE WHEN callback_enabled THEN 5 WHEN message_audio_id IS NOT NULL THEN message_seconds ELSE -1 END AS periodic_announce_startdelay,
  CASE when_empty WHEN 'nobody_here' THEN 'unavailable,invalid,unknown' WHEN 'nobody_ready' THEN 'paused,unavailable,invalid,unknown' ELSE 'no' END AS joinempty,
  CASE WHEN leave_empty THEN CASE when_empty WHEN 'nobody_here' THEN 'unavailable,invalid,unknown' WHEN 'nobody_ready' THEN 'paused,unavailable,invalid,unknown' ELSE 'no' END ELSE 'no' END AS leavewhenempty,
  CASE WHEN next_level_seconds>0 THEN 'w'||id END AS defaultrule, 'no'::text AS setinterfacevar, 'no'::text AS setqueuevar, 'no'::text AS setqueueentryvar, 'no'::text AS reportholdtime
  FROM queues WHERE enabled;
