-- Re-applied whenever migrations run: grants and tenant policies for every table.
GRANT USAGE ON SCHEMA public TO sy_app, sy_sys, sy_asterisk;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO sy_sys;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO sy_app, sy_sys, sy_asterisk;
DO $$ DECLARE t record; BEGIN
  FOR t IN SELECT c.relname FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='company_id' AND NOT a.attisdropped
           WHERE c.relkind='r' AND c.relnamespace='public'::regnamespace LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t.relname);
    EXECUTE format('DROP POLICY IF EXISTS tenant ON %I', t.relname);
    EXECUTE format('DROP POLICY IF EXISTS sys ON %I', t.relname);
    EXECUTE format($p$CREATE POLICY tenant ON %I TO sy_app USING (company_id = nullif(current_setting('app.company_id', true),'')::bigint) WITH CHECK (company_id = nullif(current_setting('app.company_id', true),'')::bigint)$p$, t.relname);
    EXECUTE format('CREATE POLICY sys ON %I TO sy_sys USING (true) WITH CHECK (true)', t.relname);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO sy_app', t.relname);
  END LOOP;
END $$;
-- Audit entries cannot be changed by the tenant role.
REVOKE UPDATE, DELETE ON audit_logs FROM sy_app;
-- Tenants may use (not edit) shared trunks that the platform owns.
DROP POLICY IF EXISTS shared ON trunks;
CREATE POLICY shared ON trunks FOR SELECT TO sy_app USING (company_id IS NULL);
-- Asterisk: telephony tables only.
GRANT SELECT ON ps_endpoints, ps_auths, ps_aors, ps_domain_aliases, ps_endpoint_id_ips, ps_systems, ps_globals, ps_transports, ps_registrations, musiconhold, musiconhold_entry, ast_config TO sy_asterisk;
GRANT SELECT, INSERT, UPDATE, DELETE ON ps_contacts, ps_subscription_persistence TO sy_asterisk;
GRANT INSERT, SELECT ON cdr, cel TO sy_asterisk;
ALTER ROLE sy_asterisk SET timezone='UTC'; -- Asterisk writes UTC without saying so
