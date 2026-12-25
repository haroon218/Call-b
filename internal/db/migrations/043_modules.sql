-- A module brings what it cannot work without. A call centre has lines, phones and call flows; a phone system has call flows.
CREATE FUNCTION with_modules(m text[]) RETURNS text[] LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE WHEN m IS NULL THEN NULL ELSE m
    || CASE WHEN 'calls' = ANY(m) AND NOT 'telephony' = ANY(m) THEN '{telephony}'::text[] ELSE '{}' END
    || CASE WHEN m && '{calls,telephony}' AND NOT 'flows' = ANY(m) THEN '{flows}'::text[] ELSE '{}' END END $$;
CREATE FUNCTION keep_modules() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.modules := with_modules(NEW.modules); RETURN NEW; END $$;
CREATE TRIGGER modules_complete BEFORE INSERT OR UPDATE OF modules ON companies FOR EACH ROW EXECUTE FUNCTION keep_modules();
CREATE TRIGGER modules_complete BEFORE INSERT OR UPDATE OF modules ON plans FOR EACH ROW EXECUTE FUNCTION keep_modules();
UPDATE companies SET modules = modules WHERE modules IS DISTINCT FROM with_modules(modules);
UPDATE plans SET modules = modules WHERE modules IS DISTINCT FROM with_modules(modules);
