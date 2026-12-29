-- The recycle bin. What is deleted by hand is kept for some days with everything that went with it, and can come back as it was.
ALTER TABLE companies ADD COLUMN bin_days int NOT NULL DEFAULT 30 CHECK (bin_days BETWEEN 0 AND 180);
COMMENT ON COLUMN companies.bin_days IS 'How long deleted things can come back. 0 deletes at once.';
CREATE TABLE bin (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, res text NOT NULL, tab text NOT NULL, row_id bigint NOT NULL, title text NOT NULL DEFAULT '',
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, who text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now(), n int NOT NULL DEFAULT 0
);
CREATE INDEX ON bin(company_id,id DESC); CREATE INDEX ON bin(at);
-- The rows themselves, parents first. In kind "link" it says who pointed at something that was deleted.
CREATE TABLE bin_rows (bin_id bigint NOT NULL REFERENCES bin(id) ON DELETE CASCADE, ord int NOT NULL, kind text NOT NULL CHECK (kind IN ('row','link')), tab text NOT NULL, main boolean NOT NULL DEFAULT false, was jsonb NOT NULL);
CREATE INDEX ON bin_rows(bin_id,ord); CREATE INDEX ON bin_rows((was->>'token')) WHERE was ? 'token';
REVOKE ALL ON bin, bin_rows FROM sy_app;

CREATE FUNCTION bin_restoring() RETURNS boolean LANGUAGE sql STABLE AS $$ SELECT coalesce(current_setting('app.restoring',true),'')='1' $$;

-- Keeps one row and all that a DELETE takes along. It runs in the transaction of the DELETE, just before it. The rows are locked,
-- because a row that changes in between would be found at another place, and missed.
CREATE FUNCTION bin_take(p_res text, p_tab text, p_row bigint, p_user bigint) RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE co bigint := nullif(current_setting('app.company_id',true),'')::bigint; b bigint; k record; f record; lvl int; got int; fresh int; tabs text[]; o int; t text;
BEGIN
  IF co IS NULL THEN RETURN NULL; END IF;
  CREATE TEMP TABLE IF NOT EXISTS bin_seen(tab text, at tid, step int, main boolean, PRIMARY KEY(tab,at)) ON COMMIT DROP;
  TRUNCATE pg_temp.bin_seen;
  EXECUTE format('INSERT INTO pg_temp.bin_seen SELECT %L,ctid,0,true FROM %I WHERE id=$1 AND company_id=$2 FOR UPDATE',p_tab,p_tab) USING p_row,co;
  GET DIAGNOSTICS got=ROW_COUNT;
  IF got=0 THEN RETURN NULL; END IF;
  INSERT INTO bin(company_id,res,tab,row_id,title,user_id,who) SELECT co,p_res,p_tab,p_row,'',u.id,coalesce(u.name,'') FROM (SELECT 1) x LEFT JOIN users u ON u.id=p_user RETURNING id INTO b;
  -- What hangs on it without a key in the database.
  IF p_tab='blog_posts' THEN INSERT INTO pg_temp.bin_seen SELECT 'mkt_parts',x.ctid,0,false FROM mkt_parts x WHERE x.company_id=co AND x.kind='article' AND x.ref=p_row::text; END IF;
  IF p_tab='chat_labels' THEN INSERT INTO bin_rows(bin_id,ord,kind,tab,was) SELECT b,1000,'link','conversations',jsonb_build_object('col','labels','key','id','to',p_row,'ids',jsonb_agg(x.id)) FROM conversations x WHERE x.company_id=co AND p_row::int=ANY(x.labels) HAVING count(*)>0; END IF;
  lvl := 0;
  LOOP -- down the keys that delete along
    fresh := 0;
    FOR k IN SELECT DISTINCT tab FROM pg_temp.bin_seen s WHERE s.step=lvl LOOP
      FOR f IN SELECT c.conrelid::regclass::text AS child, a.attname AS col, p.attname AS pcol FROM pg_constraint c JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=c.conkey[1] JOIN pg_attribute p ON p.attrelid=c.confrelid AND p.attnum=c.confkey[1]
        WHERE c.contype='f' AND c.confdeltype='c' AND c.confrelid=k.tab::regclass AND c.conrelid::regclass::text NOT IN ('bin','bin_rows') LOOP
        EXECUTE format('INSERT INTO pg_temp.bin_seen SELECT %L,x.ctid,$1,false FROM %s x JOIN %s y ON x.%I=y.%I JOIN pg_temp.bin_seen s ON s.tab=%L AND s.at=y.ctid AND s.step=$1-1 FOR UPDATE OF x ON CONFLICT DO NOTHING',f.child,f.child,k.tab,f.col,f.pcol,k.tab) USING lvl+1;
        GET DIAGNOSTICS got=ROW_COUNT; fresh := fresh+got;
      END LOOP;
    END LOOP;
    EXIT WHEN fresh=0;
    lvl := lvl+1;
  END LOOP;
  o := 0; tabs := ARRAY(SELECT DISTINCT s.tab FROM pg_temp.bin_seen s);
  WHILE cardinality(tabs)>0 LOOP -- parents first, so that they can come back in this order
    SELECT x INTO t FROM unnest(tabs) x WHERE NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.contype='f' AND c.conrelid=x::regclass AND c.confrelid<>c.conrelid AND c.confdeltype='c' AND c.confrelid::regclass::text=ANY(tabs)) ORDER BY x LIMIT 1;
    t := coalesce(t,tabs[1]); tabs := array_remove(tabs,t); o := o+1;
    EXECUTE format('INSERT INTO bin_rows(bin_id,ord,kind,tab,main,was) SELECT $1,$2,''row'',%L,s.main,to_jsonb(x) FROM %s x JOIN pg_temp.bin_seen s ON s.tab=%L AND s.at=x.ctid',t,t,t) USING b,o;
  END LOOP;
  -- What stays, but loses its link.
  FOR f IN SELECT c.conrelid::regclass::text AS child, a.attname AS col, p.attname AS pcol, c.confrelid::regclass::text AS parent, i.attname AS key FROM pg_constraint c JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=c.conkey[1] JOIN pg_attribute p ON p.attrelid=c.confrelid AND p.attnum=c.confkey[1]
    JOIN pg_constraint x ON x.conrelid=c.conrelid AND x.contype='p' AND cardinality(x.conkey)=1 JOIN pg_attribute i ON i.attrelid=c.conrelid AND i.attnum=x.conkey[1] -- the row itself, or the settings of the company
    WHERE c.contype='f' AND c.confdeltype='n' AND c.confrelid::regclass::text IN (SELECT DISTINCT s.tab FROM pg_temp.bin_seen s) AND i.attname IN ('id','company_id') LOOP
    EXECUTE format('INSERT INTO bin_rows(bin_id,ord,kind,tab,was) SELECT $1,$2,''link'',%L,jsonb_build_object(''col'',%L,''key'',%L,''to'',y.%I,''ids'',jsonb_agg(x.%I)) FROM %s x JOIN %s y ON x.%I=y.%I JOIN pg_temp.bin_seen s ON s.tab=%L AND s.at=y.ctid WHERE NOT EXISTS (SELECT 1 FROM pg_temp.bin_seen z WHERE z.tab=%L AND z.at=x.ctid) GROUP BY y.%I',
      f.child,f.col,f.key,f.pcol,f.key,f.child,f.parent,f.col,f.pcol,f.parent,f.child,f.pcol) USING b,o+1;
  END LOOP;
  UPDATE bin SET title=(SELECT left(CASE WHEN r.tab='tickets' THEN '#'||(r.was->>'number')||' '||(r.was->>'subject') WHEN r.tab IN ('quotes','bills') THEN trim(concat_ws(' ',nullif(r.was->>'number',''),nullif(r.was->>'title','')))
    ELSE coalesce(nullif(r.was->>'name',''),nullif(r.was->>'title',''),nullif(r.was->>'subject',''),nullif(r.was->>'body',''),nullif(r.was->>'phone',''),nullif(r.was->>'email',''),'') END,200) FROM bin_rows r WHERE r.bin_id=b AND r.main),n=(SELECT count(*) FROM bin_rows r WHERE r.bin_id=b AND r.kind='row' AND NOT r.main) WHERE id=b;
  RETURN b;
END $$;

-- Puts it back with the same numbers. Whatever else is gone since is left empty; a row that cannot be without it stays away.
CREATE FUNCTION bin_give(p_bin bigint) RETURNS jsonb LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE co bigint := nullif(current_setting('app.company_id',true),'')::bigint; b bin; g record; f record; cols text; vals text; sets text; keep text; back int := 0; lost int := 0; got int; had int;
BEGIN
  SELECT * INTO b FROM bin WHERE id=p_bin AND company_id=co FOR UPDATE;
  IF b.id IS NULL THEN RETURN NULL; END IF;
  PERFORM set_config('app.restoring','1',true);
  FOR g IN SELECT ord,tab,bool_or(main) AS main,count(*) AS n FROM bin_rows WHERE bin_id=b.id AND kind='row' GROUP BY 1,2 ORDER BY 1 LOOP
    CONTINUE WHEN to_regclass(g.tab) IS NULL;
    sets := ''; keep := '';
    FOR f IN SELECT a.attname AS col,a.attnotnull AS must,p.attname AS pcol,c.confrelid::regclass::text AS parent,c.confrelid=c.conrelid AS own FROM pg_constraint c JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=c.conkey[1] JOIN pg_attribute p ON p.attrelid=c.confrelid AND p.attnum=c.confkey[1] WHERE c.contype='f' AND c.conrelid=g.tab::regclass LOOP
      IF f.own THEN CONTINUE; END IF;
      IF g.tab='deals' AND f.col='stage_id' THEN -- the stage may be gone: then the first one
        sets := sets||format('||jsonb_build_object(''stage_id'',coalesce((SELECT s.id FROM stages s WHERE s.id=(q.was->>''stage_id'')::bigint),(SELECT s.id FROM stages s JOIN pipelines p ON p.id=s.pipeline_id WHERE s.company_id=%s ORDER BY p.position,p.id,s.position,s.id LIMIT 1)))',co);
      ELSIF f.must THEN keep := keep||format(' AND EXISTS (SELECT 1 FROM %s z WHERE z.%I::text=q.was->>%L)',f.parent,f.pcol,f.col);
      ELSE sets := sets||format('||CASE WHEN q.was->>%L IS NOT NULL AND NOT EXISTS (SELECT 1 FROM %s z WHERE z.%I::text=q.was->>%L) THEN jsonb_build_object(%L,NULL) ELSE ''{}''::jsonb END',f.col,f.parent,f.pcol,f.col,f.col);
      END IF;
    END LOOP;
    -- Only what the table had on that day: a column that came later takes its default.
    SELECT string_agg(quote_ident(a.attname),',' ORDER BY a.attnum),string_agg(CASE WHEN a.attnotnull AND a.atttypid='jsonb'::regtype THEN format('coalesce(%1$I,''null'')',a.attname) ELSE quote_ident(a.attname) END,',' ORDER BY a.attnum) INTO cols,vals FROM pg_attribute a WHERE a.attrelid=g.tab::regclass AND a.attnum>0 AND NOT a.attisdropped AND a.attgenerated='' AND a.attname IN (SELECT jsonb_object_keys((SELECT r.was FROM bin_rows r WHERE r.bin_id=b.id AND r.kind='row' AND r.ord=g.ord LIMIT 1)));
    EXECUTE format('INSERT INTO %s(%s) OVERRIDING SYSTEM VALUE SELECT %s FROM (SELECT (jsonb_populate_record(NULL::%s,q.was%s)).* FROM bin_rows q WHERE q.bin_id=$1 AND q.ord=$2 AND q.kind=''row''%s) x %s',g.tab,cols,vals,g.tab,sets,keep,CASE WHEN g.main THEN '' ELSE 'ON CONFLICT DO NOTHING' END) USING b.id,g.ord;
    GET DIAGNOSTICS got=ROW_COUNT;
    back := back+got; lost := lost+(g.n-got)::int;
    IF g.main AND got=0 THEN RAISE EXCEPTION 'bin_place'; END IF;
  END LOOP;
  FOR g IN SELECT tab,was->>'col' AS col,was->>'key' AS key,was->'to' AS too,was->'ids' AS ids FROM bin_rows WHERE bin_id=b.id AND kind='link' LOOP
    CONTINUE WHEN to_regclass(g.tab) IS NULL;
    IF g.tab='conversations' AND g.col='labels' THEN UPDATE conversations SET labels=labels||b.row_id::int WHERE id IN (SELECT (jsonb_array_elements_text(g.ids))::bigint) AND NOT b.row_id::int=ANY(labels); CONTINUE; END IF;
    BEGIN -- only where nobody has written something else there in the meantime
      EXECUTE format('UPDATE %s SET %I=($1#>>''{}'')::bigint WHERE %I IN (SELECT (jsonb_array_elements_text($2))::bigint) AND %I IS NULL',g.tab,g.col,g.key,g.col) USING g.too,g.ids;
    EXCEPTION WHEN foreign_key_violation OR unique_violation OR undefined_column OR check_violation THEN NULL; END;
  END LOOP;
  IF b.tab='organizations' THEN UPDATE contacts k SET organization=o.name FROM organizations o WHERE o.id=b.row_id AND k.org_id=o.id AND k.organization=''; END IF;
  DELETE FROM bin WHERE id=b.id;
  PERFORM set_config('app.restoring','',true);
  RETURN jsonb_build_object('back',back-1,'lost',lost);
END $$;
REVOKE ALL ON FUNCTION bin_take(text,text,bigint,bigint), bin_give(bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION bin_take(text,text,bigint,bigint), bin_give(bigint) TO sy_app, sy_sys;

-- What comes back is not new: no new number, no new lead, no second line in a history. Data feeds and other CRMs hear of it.
DO $$
DECLARE t record; d text; w text; i int;
BEGIN
  FOR t IN SELECT g.oid,g.tgname,g.tgrelid::regclass::text AS tab,pg_get_triggerdef(g.oid) AS def FROM pg_trigger g WHERE NOT g.tgisinternal AND (g.tgtype&4)<>0 AND g.tgrelid::regclass::text NOT IN ('companies','plans','queue_log') AND g.tgname NOT IN ('crm_note','feed_note') LOOP
    d := t.def; i := position(' WHEN (' IN d);
    IF i>0 THEN d := left(d,i)||'WHEN (NOT bin_restoring() AND '||substr(d,i+6);
      d := replace(d,' EXECUTE FUNCTION',') EXECUTE FUNCTION');
    ELSE d := replace(d,' EXECUTE FUNCTION',' WHEN (NOT bin_restoring()) EXECUTE FUNCTION'); END IF;
    EXECUTE format('DROP TRIGGER %I ON %s',t.tgname,t.tab); EXECUTE d;
  END LOOP;
END $$;
UPDATE roles SET permissions=array_append(permissions,'bin.use') WHERE ('settings.edit'=ANY(permissions) OR 'users.view'=ANY(permissions) AND 'plan.edit'=ANY(permissions)) AND NOT 'bin.use'=ANY(permissions);
