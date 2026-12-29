-- Amounts in other currencies count in every report, in the currency of the company.
CREATE FUNCTION home_currency(co bigint) RETURNS text LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$ SELECT coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=co $$;
GRANT EXECUTE ON FUNCTION home_currency(bigint), find_contact(bigint,text,text) TO sy_app, sy_sys;
