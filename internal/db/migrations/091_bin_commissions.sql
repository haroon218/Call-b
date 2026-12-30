-- A commission plan that comes back from the recycle bin brings its lines of the open months along, with the questions people asked.
-- Tables that only point at another one (and would lose the link) come back after it too.
DO $do$ DECLARE d text; n text; BEGIN
  d := pg_get_functiondef('bin_take(text,text,bigint,bigint)'::regprocedure);
  n := replace(d,'  IF p_tab=''blog_posts'' THEN','  IF p_tab=''comm_plans'' THEN INSERT INTO pg_temp.bin_seen SELECT ''comm_lines'',x.ctid,0,false FROM comm_lines x WHERE x.company_id=co AND x.plan_id=p_row AND NOT EXISTS (SELECT 1 FROM comm_months m WHERE m.user_id=x.user_id AND m.month=x.month); END IF;
  IF p_tab=''blog_posts'' THEN');
  IF n=d THEN RAISE EXCEPTION 'bin_take has changed'; END IF;
  d := n;
  n := replace(d,'c.confdeltype=''c'' AND c.confrelid::regclass::text=ANY(tabs)) ORDER BY x LIMIT 1;','c.confdeltype=''c'' AND c.confrelid::regclass::text=ANY(tabs)) ORDER BY EXISTS (SELECT 1 FROM pg_constraint c WHERE c.contype=''f'' AND c.conrelid=x::regclass AND c.confrelid<>c.conrelid AND c.confdeltype=''n'' AND c.confrelid::regclass::text=ANY(tabs)),x LIMIT 1;');
  IF n=d THEN RAISE EXCEPTION 'bin_take has changed'; END IF;
  EXECUTE n;
END $do$;
