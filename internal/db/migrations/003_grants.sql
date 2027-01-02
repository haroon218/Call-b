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
CREATE POLICY shared ON trunks FOR SELECT TO sy_app USING (company_id IS NULL AND (everyone OR EXISTS (SELECT 1 FROM trunk_companies tc WHERE tc.trunk_id=trunks.id AND tc.company_id=nullif(current_setting('app.company_id', true),'')::bigint)));
-- What the platform decides or the server measures, a company cannot change.
REVOKE ALL ON trunk_companies, prefixes, health_events, call_quality FROM sy_app;
GRANT SELECT ON trunk_companies, prefixes, health_events, call_quality TO sy_app;
-- Asterisk: telephony tables only.
GRANT SELECT ON ps_endpoints, ps_auths, ps_aors, ps_domain_aliases, ps_endpoint_id_ips, ps_systems, ps_globals, ps_transports, ps_registrations, musiconhold, musiconhold_entry, ast_config TO sy_asterisk;
GRANT SELECT, INSERT, UPDATE, DELETE ON ps_contacts, ps_subscription_persistence TO sy_asterisk;
GRANT INSERT, SELECT ON cdr, cel, queue_log TO sy_asterisk;
GRANT SELECT ON ast_queues, ast_queue_rules TO sy_asterisk;
GRANT SELECT, UPDATE ON ast_queue_members TO sy_asterisk;
REVOKE INSERT, UPDATE, DELETE ON queue_log FROM sy_app;
DROP POLICY IF EXISTS asterisk ON queue_log;
CREATE POLICY asterisk ON queue_log TO sy_asterisk USING (true) WITH CHECK (true);
ALTER ROLE sy_asterisk SET timezone='UTC'; -- Asterisk writes UTC without saying so
-- Money is written by the server only. A company never sees what the provider charges for its calls.
REVOKE ALL ON ledger, call_charges FROM sy_app;
GRANT SELECT ON ledger TO sy_app;
GRANT SELECT (id,company_id,client_id,call_id,module,direction,number,destination,prefix,status,started_at,seconds,per_minute,connect_fee,first_block,next_block,billed_seconds,price,currency,client_price,client_billed_seconds,fax_id) ON call_charges TO sy_app;
-- The balance of a customer changes only through the ledger.
REVOKE INSERT, UPDATE ON clients FROM sy_app;
GRANT INSERT (company_id,name,contact_name,email,phone,template_id,caller_id,status,notes,billing_on,per_minute,connect_fee,first_block,next_block,low_balance), UPDATE (name,contact_name,email,phone,template_id,caller_id,status,notes,billing_on,per_minute,connect_fee,first_block,next_block,low_balance) ON clients TO sy_app;
-- What the AI costs the platform stays with the platform; a company sees its answers and their price.
REVOKE ALL ON ai_runs FROM sy_app;
GRANT SELECT (id,company_id,purpose,agent_id,conversation_id,user_id,outcome,tools,ms,error,price,currency,at,seconds) ON ai_runs TO sy_app;
-- Calls of the AI are written by the server only, and what they cost the platform stays there.
REVOKE ALL ON ai_calls, ai_call_lines FROM sy_app;
GRANT SELECT ON ai_call_lines TO sy_app;
GRANT SELECT (id,company_id,call_id,agent_id,agent,contact_id,conversation_id,phone,name,direction,task,started_at,ended_at,seconds,outcome,reason,summary,topic,mood,questions,answers,cuts,wait_ms,tools,live,price,currency,campaign_id,replies,result,note) ON ai_calls TO sy_app;
-- Emails are written by the server only. The links inside them are for their receiver alone.
REVOKE ALL ON emails, mail_platform, password_links FROM sy_app;
GRANT SELECT (id,company_id,account_id,shared,kind,to_email,subject,body,button,files,status,attempts,next_attempt_at,error,user_id,contact_id,created_at,sent_at,cc,from_name,reply_to,by_user_id,deal_id,ticket_id,answered_at) ON emails TO sy_app;
GRANT UPDATE (contact_id) ON emails, ai_calls TO sy_app; -- when two contacts are joined
-- Invoices, plans and brands belong to the platform. A company reads its own invoices; the server writes them.
REVOKE ALL ON platform_setup, signups, brands, news, news_seen, invoices FROM sy_app;
GRANT SELECT ON invoices TO sy_app;
-- How people sign in is decided and checked by the server only.
REVOKE ALL ON signin_rules, signin_ways, signin_domains FROM sy_app;
-- Requests about the data of a person, and the proof of a deletion, are written by the server only.
REVOKE ALL ON privacy_setup, data_requests, erasures, erased_later, data_keep, data_swept FROM sy_app;
-- What somebody was told is for them alone, and the addresses of their devices are for nobody.
REVOKE ALL ON notices, app_devices, app_keys FROM sy_app;
-- Codes, links and sign-ins of customers are made and checked by the server only.
REVOKE ALL ON portal_keys, portal_sessions FROM sy_app;
