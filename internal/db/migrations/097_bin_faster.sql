-- Deleting compares the numbers of tables instead of their names, so a large list goes into the bin faster.
CREATE OR REPLACE FUNCTION bin_take(p_res text, p_tab text, p_row bigint, p_user bigint) RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$
DECLARE co bigint := nullif(current_setting('app.company_id',true),'')::bigint; b bigint; k record; f record; lvl int; got int; fresh int; tabs text[]; o int; t text; ids oid[];
BEGIN
  IF co IS NULL THEN RETURN NULL; END IF;
  IF to_regclass('pg_temp.bin_seen') IS NULL THEN CREATE TEMP TABLE bin_seen(tab text, at tid, step int, main boolean, PRIMARY KEY(tab,at)) ON COMMIT DROP; ELSE DELETE FROM pg_temp.bin_seen; END IF;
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
        WHERE c.contype='f' AND c.confdeltype='c' AND c.confrelid=k.tab::regclass AND c.conrelid NOT IN ('bin'::regclass,'bin_rows'::regclass) LOOP
        EXECUTE format('INSERT INTO pg_temp.bin_seen SELECT %L,x.ctid,$1,false FROM %s x JOIN %s y ON x.%I=y.%I JOIN pg_temp.bin_seen s ON s.tab=%L AND s.at=y.ctid AND s.step=$1-1 FOR UPDATE OF x ON CONFLICT DO NOTHING',f.child,f.child,k.tab,f.col,f.pcol,k.tab) USING lvl+1;
        GET DIAGNOSTICS got=ROW_COUNT; fresh := fresh+got;
      END LOOP;
    END LOOP;
    EXIT WHEN fresh=0;
    lvl := lvl+1;
  END LOOP;
  o := 0; tabs := ARRAY(SELECT DISTINCT s.tab FROM pg_temp.bin_seen s);
  WHILE cardinality(tabs)>0 LOOP -- parents first, so that they can come back in this order
    SELECT x INTO t FROM unnest(tabs) x WHERE NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.contype='f' AND c.conrelid=x::regclass AND c.confrelid<>c.conrelid AND c.confdeltype='c' AND c.confrelid=ANY(SELECT y::regclass::oid FROM unnest(tabs) y)) ORDER BY x LIMIT 1;
    t := coalesce(t,tabs[1]); tabs := array_remove(tabs,t); o := o+1;
    EXECUTE format('INSERT INTO bin_rows(bin_id,ord,kind,tab,main,was) SELECT $1,$2,''row'',%L,s.main,to_jsonb(x) FROM %s x JOIN pg_temp.bin_seen s ON s.tab=%L AND s.at=x.ctid',t,t,t) USING b,o;
  END LOOP;
  -- What stays, but loses its link.
  ids := ARRAY(SELECT DISTINCT s.tab::regclass::oid FROM pg_temp.bin_seen s);
  FOR f IN SELECT c.conrelid::regclass::text AS child, a.attname AS col, p.attname AS pcol, c.confrelid::regclass::text AS parent, i.attname AS key FROM pg_constraint c JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=c.conkey[1] JOIN pg_attribute p ON p.attrelid=c.confrelid AND p.attnum=c.confkey[1]
    JOIN pg_constraint x ON x.conrelid=c.conrelid AND x.contype='p' AND cardinality(x.conkey)=1 JOIN pg_attribute i ON i.attrelid=c.conrelid AND i.attnum=x.conkey[1] -- the row itself, or the settings of the company
    WHERE c.contype='f' AND c.confdeltype='n' AND c.confrelid=ANY(ids) AND i.attname IN ('id','company_id') LOOP
    EXECUTE format('INSERT INTO bin_rows(bin_id,ord,kind,tab,was) SELECT $1,$2,''link'',%L,jsonb_build_object(''col'',%L,''key'',%L,''to'',y.%I,''ids'',jsonb_agg(x.%I)) FROM %s x JOIN %s y ON x.%I=y.%I JOIN pg_temp.bin_seen s ON s.tab=%L AND s.at=y.ctid WHERE NOT EXISTS (SELECT 1 FROM pg_temp.bin_seen z WHERE z.tab=%L AND z.at=x.ctid) GROUP BY y.%I',
      f.child,f.col,f.key,f.pcol,f.key,f.child,f.parent,f.col,f.pcol,f.parent,f.child,f.pcol) USING b,o+1;
  END LOOP;
  UPDATE bin SET title=(SELECT left(CASE WHEN r.tab='tickets' THEN '#'||(r.was->>'number')||' '||(r.was->>'subject') WHEN r.tab IN ('quotes','bills') THEN trim(concat_ws(' ',coalesce(nullif(nullif(r.was->>'number',''),'0'),'Draft'),nullif(r.was->>'title','')))
    ELSE coalesce(nullif(r.was->>'name',''),nullif(r.was->>'title',''),nullif(r.was->>'subject',''),nullif(r.was->>'body',''),nullif(r.was->>'phone',''),nullif(r.was->>'email',''),'') END,200) FROM bin_rows r WHERE r.bin_id=b AND r.main),n=(SELECT count(*) FROM bin_rows r WHERE r.bin_id=b AND r.kind='row' AND NOT r.main) WHERE id=b;
  RETURN b;
END $$;
