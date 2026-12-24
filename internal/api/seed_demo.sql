-- Demo data for prices, balances, order confirmation customers and the newer call centre pages. Company 1 is the demo company.
INSERT INTO currencies(code,per_base) VALUES('PKR',280) ON CONFLICT DO NOTHING;
WITH d AS (INSERT INTO rate_decks(name,kind,currency,notes) VALUES('Carrier costs','cost','USD','Price list of the provider'),('Standard prices','price','PKR','30 seconds, then every 6'),('Order confirmation','price','PKR','Per started 30 seconds') RETURNING id,name)
INSERT INTO rates(deck_id,direction,prefix,destination,per_minute,connect_fee,first_block,next_block)
SELECT d.id,r.dir,r.prefix,r.dest,r.pm,r.fee,r.a,r.b FROM d JOIN (VALUES
 ('Carrier costs','out','923','Pakistan mobile',0.0062,0,60,60),('Carrier costs','out','92','Pakistan landline',0.0041,0,60,60),('Carrier costs','out','971','United Arab Emirates',0.098,0,30,6),('Carrier costs','out','44','United Kingdom',0.0065,0,1,1),('Carrier costs','out','','Everywhere else',0.12,0,60,60),
 ('Standard prices','out','923','Pakistan mobile',3.2,0,30,6),('Standard prices','out','92','Pakistan landline',2.4,0,30,6),('Standard prices','out','971','United Arab Emirates',42,0,30,6),('Standard prices','out','44','United Kingdom',4.5,0,30,6),('Standard prices','out','','Everywhere else',55,0,60,60),
 ('Order confirmation','out','923','Pakistan mobile',4,0.5,30,30),('Order confirmation','out','92','Pakistan landline',3.5,0.5,30,30)) r(deck,dir,prefix,dest,pm,fee,a,b) ON r.deck=d.name;
UPDATE trunks SET cost_deck_id=(SELECT id FROM rate_decks WHERE name='Carrier costs') WHERE company_id=1;
UPDATE companies SET billing_on=true,billing_currency='PKR',low_balance=2000,price_deck_id=p.id,own_trunk_deck_id=p.id,order_deck_id=o.id FROM (SELECT id FROM rate_decks WHERE name='Standard prices') p,(SELECT id FROM rate_decks WHERE name='Order confirmation') o WHERE companies.id=1;

INSERT INTO clients(company_id,name,contact_name,email,phone,status,billing_on,per_minute,connect_fee,first_block,next_block,low_balance,notes) VALUES
 (1,'Zari Boutique','Sana Malik','orders@zari.example.com','+923005558001','active',true,8,0,30,30,500,'Clothes, about 40 orders a day'),
 (1,'Gadget House','Omar Farid','omar@gadgets.example.com','+923005558002','active',true,7,1,30,6,300,''),
 (1,'Green Leaf Organics','Nadia Aslam','hello@greenleaf.example.com','+923005558003','paused',false,0,0,30,30,0,'Starts in January');
INSERT INTO stores(company_id,client_id,platform,name,base_url,webhook_secret_enc,only_cod,last_event_at) SELECT 1,id,CASE name WHEN 'Zari Boutique' THEN 'shopify' ELSE 'woocommerce' END,name||' shop','https://shop.example.com','',true,now()-interval '14 minutes' FROM clients WHERE company_id=1 AND status='active';
INSERT INTO orders(company_id,client_id,store_id,external_id,number,customer_name,phone,amount,currency,items,status,attempts,decided_at,created_at)
SELECT 1,c.id,s.id,'d'||c.id||'-'||g,'#'||(5000+g*3+c.id),(ARRAY['Ali Qureshi','Hina Baig','Kamran Butt','Sadia Mirza','Faisal Akhtar','Iqra Sheikh','Noor Farooq'])[1+(g*5+c.id)%7],'92300555'||lpad((2000+g*2%80)::text,4,'0'),1500+(g*937)%14000,'PKR','[{"name":"Item","qty":1}]'::jsonb,
 st.v,CASE WHEN st.v='pending' THEN 0 ELSE 1+(g%5=0)::int+(g%11=0)::int END,CASE WHEN st.v IN ('confirmed','cancelled') THEN now()-make_interval(mins=>g*g%30000)+interval '20 minutes' END,now()-make_interval(mins=>g*g%30000)
FROM clients c JOIN stores s ON s.client_id=c.id CROSS JOIN generate_series(5,150) g CROSS JOIN LATERAL (SELECT (ARRAY['confirmed','confirmed','confirmed','confirmed','cancelled','confirmed','no_answer','confirmed','cancelled','agent'])[1+abs(hashint4(g*31+c.id::int))%10] AS v) st WHERE c.company_id=1 AND (c.name='Zari Boutique' OR g%2=0);

-- What the calls of the last weeks cost.
CREATE TEMP TABLE c_ AS
 SELECT id AS call_id,NULL::bigint AS client_id,CASE WHEN id%4=0 THEN 'dialer' ELSE 'calls' END AS module,to_number AS number,started_at,talk_seconds AS secs,3.2::numeric AS pm,0::numeric AS fee,30 AS a,6 AS b,0::numeric AS cpm,0::numeric AS cfee,30 AS ca,30 AS cb FROM calls WHERE company_id=1 AND direction='outbound' AND talk_seconds>0 AND source='manual'
 UNION ALL SELECT NULL,o.client_id,'orders',o.phone,o.created_at+interval '4 minutes',24+(o.id*13%44)::int,4,0.5,30,30,k.per_minute,k.connect_fee,k.first_block,k.next_block FROM orders o JOIN clients k ON k.id=o.client_id WHERE o.company_id=1 AND o.status IN ('confirmed','cancelled','agent') AND o.external_id LIKE 'd%';
INSERT INTO call_charges(company_id,client_id,call_id,module,direction,number,trunk_id,destination,prefix,status,started_at,seconds,per_minute,connect_fee,first_block,next_block,billed_seconds,price,currency,client_price,client_billed_seconds,has_cost,has_price,cost_billed_seconds,cost,cost_currency,cost_base,price_base)
SELECT 1,client_id,call_id,module,'out',number,(SELECT id FROM trunks WHERE company_id=1 LIMIT 1),'Pakistan mobile','923','done',started_at,secs,pm,fee,a,b,x.bs,round(fee+pm*x.bs/60,6),'PKR',CASE WHEN client_id IS NULL THEN 0 ELSE round(cfee+cpm*x.cs/60,6) END,CASE WHEN client_id IS NULL THEN 0 ELSE x.cs END,true,true,x.ks,round(0.0062*x.ks/60,6),'USD',round(0.0062*x.ks/60,6),round((fee+pm*x.bs/60)/280,6)
FROM c_ CROSS JOIN LATERAL (SELECT a+b*ceil(greatest(secs-a,0)::numeric/b)::int AS bs,ca+cb*ceil(greatest(secs-ca,0)::numeric/cb)::int AS cs,60*ceil(secs/60.0)::int AS ks) x ORDER BY started_at;
DROP TABLE c_;
INSERT INTO ledger(company_id,client_id,kind,amount,balance,charge_id,reference,user_name,created_at)
SELECT 1,NULL,kind,amount,sum(amount) OVER (ORDER BY at,kind DESC),cid,ref,who,at FROM (
 SELECT 'topup' AS kind,12000::numeric AS amount,NULL::bigint AS cid,'Bank transfer 20931' AS ref,'Platform' AS who,now()-interval '23 days' AS at UNION ALL SELECT 'topup',9000,NULL,'Bank transfer 21077','Platform',now()-interval '6 days'
 UNION ALL SELECT 'call',-price,id,'','',started_at FROM call_charges WHERE company_id=1 AND status='done' AND started_at>now()-interval '23 days' AND price>0 AND trunk_id IS NOT NULL AND id NOT IN (SELECT charge_id FROM ledger WHERE charge_id IS NOT NULL AND client_id IS NULL)) x ORDER BY at,kind DESC;
INSERT INTO ledger(company_id,client_id,kind,amount,balance,charge_id,reference,user_name,created_at)
SELECT 1,k,kind,amount,sum(amount) OVER (PARTITION BY k ORDER BY at,kind DESC),cid,ref,who,at FROM (
 SELECT id AS k,'topup' AS kind,CASE name WHEN 'Zari Boutique' THEN 5000 ELSE 1200 END::numeric AS amount,NULL::bigint AS cid,'Cash, receipt 118' AS ref,'Admin' AS who,now()-interval '22 days' AS at FROM clients WHERE company_id=1 AND billing_on
 UNION ALL SELECT client_id,'call',-client_price,id,'','',started_at FROM call_charges WHERE company_id=1 AND client_id IS NOT NULL AND client_price>0) x ORDER BY at,kind DESC;
UPDATE companies SET balance=(SELECT balance FROM ledger WHERE company_id=1 AND client_id IS NULL ORDER BY id DESC LIMIT 1) WHERE id=1;
UPDATE clients k SET balance=(SELECT balance FROM ledger l WHERE l.client_id=k.id ORDER BY l.id DESC LIMIT 1) WHERE company_id=1 AND billing_on;

INSERT INTO ring_groups(company_id,name,number,strategy,ring_seconds) VALUES(1,'Front desk','600','all',20),(1,'Night guard','601','order',15);
INSERT INTO ring_group_members(company_id,group_id,extension_id,position) SELECT 1,g.id,x.id,row_number() OVER (PARTITION BY g.id ORDER BY x.number) FROM ring_groups g JOIN extensions x ON x.company_id=1 AND (x.number IN ('101','102','103') AND g.number='600' OR x.number IN ('104','105') AND g.number='601') WHERE g.company_id=1;
INSERT INTO phonebook(company_id,name,phone,code,note) VALUES(1,'Courier desk','+923005559001','21','Mon to Sat, until 18:00'),(1,'Warehouse','+922135559002','22',''),(1,'Fabric supplier','+923005559003',NULL,'Ask for Mr Rauf'),(1,'Building office','+922135559004',NULL,'');
INSERT INTO blocked_numbers(company_id,phone,action,reason,hits,last_at) VALUES(1,'923005559911','busy','Prank calls',14,now()-interval '3 hours'),(1,'92300777*','reject','Unwanted sales calls',6,now()-interval '2 days');
INSERT INTO callbacks(company_id,phone,contact_id,user_id,due_at,note) SELECT 1,k.phone_norm,k.id,u.id,now()+make_interval(mins=>(k.n*55-60)::int),(ARRAY['Wants a quote for curtains','Ask about the delivery day','Prefers the afternoon'])[k.n] FROM (SELECT *,row_number() OVER (ORDER BY id) AS n FROM contacts WHERE company_id=1 ORDER BY id LIMIT 3) k,users u WHERE u.email='bilal@northwind.test';
