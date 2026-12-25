-- The day where the business is, not the day of the server's clock (UTC).
CREATE FUNCTION platform_day() RETURNS date LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public AS $$ SELECT (now() AT TIME ZONE coalesce((SELECT nullif(timezone,'') FROM platform_setup LIMIT 1),'UTC'))::date $$;
CREATE FUNCTION company_day(company bigint) RETURNS date LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public AS $$ SELECT (now() AT TIME ZONE coalesce((SELECT nullif(timezone,'') FROM companies WHERE id=company),'UTC'))::date $$;
REVOKE ALL ON FUNCTION platform_day(), company_day(bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform_day(), company_day(bigint) TO sy_app, sy_sys;
