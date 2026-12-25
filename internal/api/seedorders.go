package api

// seedOrders makes the orders of two months with their deliveries, so that buyers, risk and offers have a history.
func seedOrders(run func(string, ...any), ins func(string, ...any) int64, co, store int64) {
	strict := ins(`INSERT INTO robocall_templates(company_id,name,lang,greeting,keys,window_start,window_end,retry_minutes,max_attempts) VALUES($1,'Risky orders','en','Hello {{customer_name}}. This is {{store}}. You ordered {{items}} for {{amount}} {{currency}}. We only send it when you confirm. Press 1 to confirm. Press 2 to cancel. Press 4 to pay now with a discount. Press 9 to hear this again.','[{"key":"1","action":"confirm"},{"key":"2","action":"cancel"},{"key":"4","action":"pay"},{"key":"9","action":"repeat"}]','10:00','20:00',60,4)`, co)
	run(`INSERT INTO order_paths(company_id,name,occasion,conds,act,script_id,ask_address,offers,pay_now,pay_off,position) VALUES
		($1,'Blocked buyers','new','[{"f":"blocked","o":"is","v":"true"}]','review',NULL,'never',false,false,0,1),
		($1,'High risk','new','[{"f":"risk","o":"gt","v":60}]','call',$2,'always',false,true,10,2),
		($1,'Good customers, small orders','new','[{"f":"past_delivered","o":"gt","v":3},{"f":"past_returned","o":"lt","v":0},{"f":"amount","o":"lt","v":5000}]','confirm',NULL,'never',false,false,0,3),
		($1,'All other orders','new','[]','call',NULL,'bad',true,true,5,4),
		($1,'Parcel could not be handed over','undelivered','[]','call',NULL,'never',false,false,0,5)`, co, strict)
	run(`INSERT INTO order_offers(company_id,name,conds,item,sku,price,text,position) VALUES
		($1,'Cushion with a sofa','[{"f":"products","o":"has","v":"sofa"}]','Cushion cover','CC-01',900,'One more thing. Add a cushion cover for only {{offer_price}} {{currency}}. Press 1 to add it, or 2 for no.',1),
		($1,'Care kit','[{"f":"amount","o":"gt","v":4000}]','Furniture care kit','FK-02',650,'One more thing. Add our furniture care kit for only {{offer_price}} {{currency}}. Press 1 to add it, or 2 for no.',2)`, co)
	run(`WITH x AS (
		SELECT g,('x'||substr(md5('b'||g),1,6))::bit(24)::int%110 AS b,('x'||substr(md5('o'||g),1,6))::bit(24)::int%1000 AS h,('x'||substr(md5('p'||g),1,6))::bit(24)::int%6 AS p FROM generate_series(1,460) g)
		INSERT INTO orders(company_id,store_id,external_id,number,customer_name,phone,email,amount,currency,items,address,city,status,attempts,delivery,delivery_at,decided_by,decided_at,created_at,link)
		SELECT $1::bigint,$2,(870000+g)::text,(300+g)::text,(ARRAY['Bilal','Sana','Omar','Nadia','Faisal','Hira','Kamran','Maria','Tariq','Rabia','Junaid'])[1+b%11]||' '||(ARRAY['Khan','Malik','Sheikh','Butt','Raza','Qureshi','Siddiqui'])[1+b%7],'92333444'||lpad(b::text,4,'0'),'buyer'||b||'@example.com',
			(ARRAY[42000,8900,3200,14500,2400,6700])[1+p],'PKR',jsonb_build_array(jsonb_build_object('name',(ARRAY['Corner sofa','Floor lamp','Cushion set','Dining chair','Wall clock','Side table'])[1+p],'qty',1,'price',(ARRAY[42000,8900,3200,14500,2400,6700])[1+p])),
			CASE WHEN b%9=4 THEN 'near the school' ELSE 'House '||(3+b*7%90)||', Street '||(1+b%24)||', '||(ARRAY['Gulberg','Clifton','F-10','Cantt','Saddar'])[1+b%5] END,(ARRAY['Lahore','Karachi','Islamabad','Multan','Hyderabad'])[1+b%5],
			CASE WHEN h<110+CASE WHEN b%9=4 THEN 120 ELSE 0 END THEN 'cancelled' WHEN h<330 AND h>270 THEN 'no_answer' ELSE 'confirmed' END,1+h%3,'',NULL,'call',now()-make_interval(hours=>g*3-1,mins=>h%50),now()-make_interval(hours=>g*3,mins=>h%50),substr(md5('l'||$1::bigint||'/'||g),1,18) FROM x`, co, store)
	// Some buyers send most things back. A short address and high prices make it worse.
	run(`UPDATE orders o SET delivery=CASE WHEN y.v<CASE WHEN y.b%13=5 THEN 72 WHEN y.b%9=4 THEN 44 WHEN o.city IN ('Multan','Hyderabad') THEN 24 WHEN o.amount>20000 THEN 19 ELSE 9 END THEN 'returned' ELSE 'delivered' END,delivery_at=o.created_at+interval '4 days'
		FROM (SELECT id,('x'||substr(md5('d'||external_id),1,6))::bit(24)::int%100 AS v,right(phone,4)::int AS b FROM orders WHERE company_id=$1 AND external_id LIKE '87%') y WHERE y.id=o.id AND o.status='confirmed' AND o.created_at<now()-interval '4 days'`, co)
	run("UPDATE orders SET delivery='sent',delivery_at=created_at+interval '1 day' WHERE company_id=$1 AND external_id LIKE '87%' AND status='confirmed' AND delivery='' AND created_at<now()-interval '1 day'", co)
	// The history of the phone number at the time of each order.
	run(`UPDATE orders o SET past_orders=h.n,past_delivered=h.d,past_returned=h.r,past_cancelled=h.c,past_unanswered=h.u,address_ok=o.address<>'near the school',address_lacks=CASE WHEN o.address='near the school' THEN '{words,number}'::text[] ELSE '{}' END
		FROM orders y,LATERAL (SELECT count(*) AS n,count(*) FILTER (WHERE delivery='delivered') AS d,count(*) FILTER (WHERE delivery='returned') AS r,count(*) FILTER (WHERE status='cancelled') AS c,count(*) FILTER (WHERE status='no_answer') AS u FROM orders p WHERE p.company_id=y.company_id AND p.phone=y.phone AND p.created_at<y.created_at) h WHERE o.id=y.id AND o.company_id=$1`, co)
	run(`UPDATE orders o SET risk=greatest(0,least(100,w.s)),risk_why=w.l FROM (SELECT o.id,coalesce(sum(x.p),0)::int AS s,coalesce(jsonb_agg(jsonb_build_object('name',x.n,'points',x.p)) FILTER (WHERE x.n IS NOT NULL),'[]') AS l FROM orders o LEFT JOIN LATERAL (SELECT * FROM (VALUES
		('Refused a parcel before',35,o.past_returned>=1),('Refused two parcels or more',35,o.past_returned>=2),('Cancelled two orders or more',15,o.past_cancelled>=2),('Did not answer before',10,o.past_unanswered>=1),('First order',10,o.past_orders=0),('Address is not complete',25,NOT o.address_ok),('Two parcels or more delivered',-40,o.past_delivered>=2)) v(n,p,t) WHERE v.t) x ON true WHERE o.company_id=$1 GROUP BY o.id) w WHERE w.id=o.id`, co)
	run("UPDATE orders o SET path_id=(SELECT id FROM order_paths p WHERE p.company_id=$1 AND p.occasion='new' AND p.name=CASE WHEN o.risk>=60 THEN 'High risk' WHEN o.past_delivered>=3 AND o.past_returned=0 AND o.amount<=5000 THEN 'Good customers, small orders' ELSE 'All other orders' END) WHERE company_id=$1", co)
	run("UPDATE orders o SET decided_by='rule',attempts=0,status='confirmed' FROM order_paths p WHERE o.company_id=$1 AND p.id=o.path_id AND p.act='confirm' AND o.status<>'cancelled'", co)
	run(`UPDATE orders o SET offer_id=f.id,offer_state=CASE WHEN y.v<27 THEN 'taken' WHEN y.v<92 THEN 'declined' ELSE 'said' END,offer_amount=CASE WHEN y.v<27 THEN f.price ELSE 0 END,amount=o.amount+CASE WHEN y.v<27 THEN f.price ELSE 0 END
		FROM (SELECT id,('x'||substr(md5('f'||external_id),1,6))::bit(24)::int%100 AS v FROM orders) y,order_paths p,order_offers f WHERE o.company_id=$1 AND y.id=o.id AND p.id=o.path_id AND p.offers AND o.status='confirmed' AND o.decided_by='call' AND o.amount>=4000 AND f.company_id=$1 AND f.position=CASE WHEN o.items::text ILIKE '%sofa%' THEN 1 ELSE 2 END`, co)
	run("UPDATE orders SET decided_by='whatsapp' WHERE company_id=$1 AND decided_by='call' AND id%7=3", co)
	run("UPDATE orders SET decided_by='page' WHERE company_id=$1 AND decided_by='call' AND id%11=5", co)
	run("INSERT INTO blocked_buyers(company_id,phone,name,reason,by_rule) SELECT $1,phone,max(customer_name),count(*)||' parcels came back',true FROM orders WHERE company_id=$1 AND delivery='returned' GROUP BY phone HAVING count(*)>=4 ON CONFLICT DO NOTHING", co)
	run("UPDATE order_setup SET cities='{Lahore,Karachi,Islamabad,Rawalpindi,Multan,Hyderabad,Faisalabad,Peshawar,Quetta}' WHERE company_id=$1", co)
	run(`INSERT INTO order_codes(company_id,public_id,phone,code_enc,order_ref,way,status,tries,expires_at,right_at,created_at) SELECT $1::bigint,'demo-'||$1::bigint||'-'||g,'92333444'||lpad((g*3)::text,4,'0'),'',(300+g)::text,CASE WHEN g%3=0 THEN 'whatsapp' ELSE 'call' END,(ARRAY['right','right','right','right','expired','right','wrong'])[1+g%7],1+g%2,now()-make_interval(hours=>g*5),CASE WHEN g%7 NOT IN (4,6) THEN now()-make_interval(hours=>g*5) END,now()-make_interval(hours=>g*5,mins=>2) FROM generate_series(1,24) g`, co)
}
