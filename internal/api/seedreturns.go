package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedReturns gives the demo company parcels that could not be handed over, with the answers of customers, and goods that came back.
func seedReturns(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE case_setup SET enabled=true,can_fetch=true,fetch_at=E'Northwind Living, Showroom Lahore\n14 Main Boulevard, Gulberg\nOpen from 10 to 20, not on Sunday',task_user_id=(SELECT id FROM users WHERE company_id=$1 AND email LIKE 'bilal%' LIMIT 1) WHERE company_id=$1`,
			`UPDATE return_setup SET enabled=true,credit_extra=10,keep_off=20,fee=350,restock=true,excluded='{gift card,mattress}',address=E'Northwind Living, Returns\n22 Industrial Road\nLahore 54000',how='Put the goods into the box they came in. Any courier is fine.',page_text='We are sorry that it did not fit. Tell us what happened, and we find a solution.' WHERE company_id=$1`,
			`INSERT INTO return_rules(company_id,name,conds,act,say,position) VALUES
				($1,'Small things stay with the customer','[{"f":"wish","o":"is","v":["keep"]},{"f":"amount","o":"lt","v":"1500"}]','approve','',0),
				($1,'Sends very much back','[{"f":"before","o":"gt","v":"3"}]','review','',1),
				($1,'Credit or exchange: yes','[{"f":"wish","o":"is","v":["credit","exchange"]}]','approve','',2),
				($1,'Our fault, with a photo','[{"f":"photo","o":"is","v":"true"}]','approve','We are sorry for the trouble.',3)`,
			// the last three months of parcels that nobody could hand over
			`INSERT INTO parcel_cases(company_id,order_id,courier_id,contact_id,number,order_no,name,phone,address,city,amount,currency,tries,reason,words,state,choice,day,missed,by_way,ways,asked_at,answered_at,told_at,outcome,created_at,closed_at,history)
				SELECT $1,o.id,(SELECT id FROM couriers WHERE company_id=$1 ORDER BY id LIMIT 1),o.contact_id,'DX7'||lpad(o.id::text,7,'0'),coalesce(nullif(o.number,''),o.external_id),o.customer_name,o.phone,o.address,o.city,o.amount,o.currency,1+x.v%5/4,w.r,w.w,'done',
					CASE WHEN x.v%10<2 THEN '' WHEN o.delivery='delivered' THEN 'again' WHEN x.v%3=0 THEN 'again' ELSE 'refuse' END,CASE WHEN x.v%10>=2 AND o.delivery='delivered' THEN (x.at+interval '1 day')::date END,x.v%9=4,CASE WHEN x.v%10<2 THEN '' ELSE (ARRAY['page','page','chat','call','page','person'])[1+x.v%6] END,(ARRAY['{chat}','{sms,email}','{sms}'])[1+x.v%3]::text[],
					x.at,CASE WHEN x.v%10>=2 THEN x.at+make_interval(mins=>12+x.v*9) END,CASE WHEN x.v%10>=2 THEN x.at+make_interval(mins=>15+x.v*9) END,o.delivery,x.at,x.at+interval '2 days',
					jsonb_build_array(jsonb_build_object('at',x.at,'what','failed','text',w.w,'who','Demo Express'),jsonb_build_object('at',x.at+interval '2 days','what','closed','text',CASE o.delivery WHEN 'delivered' THEN 'The parcel was delivered.' ELSE 'The parcel went back.' END,'who',''))
				FROM orders o,LATERAL (SELECT ('x'||substr(md5('k'||o.external_id),1,6))::bit(24)::int%100 AS v,o.created_at+interval '2 days' AS at) x,
					LATERAL (SELECT (ARRAY['Nobody at home','Address not found','Could not be reached','Customer refused','No money ready','Nobody at home'])[1+x.v%6] AS r,(ARRAY['Customer not at home','Address not found','Phone not answering','Refused by customer','Cash not ready','Shop closed'])[1+x.v%6] AS w) w
				WHERE o.company_id=$1 AND o.delivery IN ('delivered','returned') AND o.created_at BETWEEN now()-interval '60 days' AND now()-interval '5 days' AND (o.delivery='returned' OR x.v<14)`,
			// the ones of today
			`INSERT INTO parcel_cases(company_id,parcel_id,courier_id,contact_id,number,order_no,name,phone,address,city,amount,currency,reason,words,ways,asked_at,next_at,created_at,history)
				SELECT $1,p.id,p.courier_id,p.contact_id,p.number,p.order_number,p.name,p.phone,'12 Canal View',p.city,8900,'PKR','Nobody at home',p.words,'{chat}',now()-interval '3 hours',NULL,now()-interval '3 hours',jsonb_build_array(jsonb_build_object('at',now()-interval '3 hours','what','failed','text',p.words,'who','Demo Express'),jsonb_build_object('at',now()-interval '3 hours','what','asked','text','Asked in the chat.','who',''))
				FROM parcels p WHERE p.company_id=$1 AND p.state='failed'`,
			`INSERT INTO parcel_cases(company_id,order_id,courier_id,contact_id,number,order_no,name,phone,address,city,amount,currency,tries,reason,words,state,choice,day,new_address,note,missed,by_way,person,ways,asked_at,answered_at,told_at,created_at,history)
				SELECT $1,o.id,(SELECT id FROM couriers WHERE company_id=$1 ORDER BY id LIMIT 1),o.contact_id,'DX9'||lpad(o.id::text,7,'0'),coalesce(nullif(o.number,''),o.external_id),o.customer_name,o.phone,o.address,o.city,o.amount,o.currency,CASE WHEN o.n=3 THEN 3 ELSE 1 END,(ARRAY['Address not found','Nobody at home','Could not be reached','Customer refused','Nobody at home'])[o.n],(ARRAY['Address not found','Customer not at home','Phone not answering','Refused by customer','Shop closed'])[o.n],
					(ARRAY['answered','sent','ask','answered','sent'])[o.n],(ARRAY['again','again','','refuse','fetch'])[o.n],CASE WHEN o.n<3 THEN (now()+interval '1 day')::date END,CASE WHEN o.n=1 THEN 'House 14, Street 7, next to the pharmacy' ELSE '' END,CASE WHEN o.n=2 THEN 'Please call before you come' ELSE '' END,o.n=4,(ARRAY['page','chat','','call','page'])[o.n],o.n=3,'{sms}',now()-make_interval(hours=>o.n*4),CASE WHEN o.n<>3 THEN now()-make_interval(hours=>o.n*4-1) END,CASE WHEN o.n IN (2,5) THEN now()-make_interval(hours=>o.n*4-1) END,now()-make_interval(hours=>o.n*4),
					jsonb_build_array(jsonb_build_object('at',now()-make_interval(hours=>o.n*4),'what','failed','text',(ARRAY['Address not found','Customer not at home','Phone not answering','Refused by customer','Shop closed'])[o.n],'who','Demo Express'))
				FROM (SELECT *,row_number() OVER (ORDER BY id DESC)::int AS n FROM orders WHERE company_id=$1 AND delivery='sent' AND created_at<now()-interval '1 day') o WHERE o.n<=5`,
			// returns of the last three months
			`INSERT INTO returns(company_id,order_id,contact_id,order_no,name,phone,email,city,items,whole,reason_id,reason,words,wish,instead,state,amount,fee,currency,shop_pays,why,tracking,carrier,way,reference,paid_back,source,delivered_at,decided_at,sent_at,arrived_at,done_at,created_at,history)
				SELECT $1,o.id,o.contact_id,coalesce(nullif(o.number,''),o.external_id),o.customer_name,o.phone,o.email,o.city,jsonb_build_array(jsonb_build_object('line',0)||(o.items->0)||jsonb_build_object('qty',coalesce((o.items->0->>'qty')::int,1))),jsonb_array_length(o.items)=1,k.id,k.name,'',y.w,CASE WHEN y.w='exchange' THEN 'The same in another colour' ELSE '' END,y.s,round(o.amount),CASE WHEN y.w='refund' AND NOT k.shop_pays THEN 350 ELSE 0 END,o.currency,k.shop_pays,
					CASE WHEN y.s='declined' THEN 'The product was used.' ELSE '' END,CASE WHEN y.s IN ('sent','arrived','done') AND y.w<>'keep' THEN 'RT'||lpad(o.id::text,7,'0') ELSE '' END,CASE WHEN y.s IN ('sent','arrived','done') AND y.w<>'keep' THEN 'Demo Express' ELSE '' END,CASE WHEN y.s='done' AND y.w IN ('refund','keep') THEN 'Bank transfer' ELSE '' END,CASE WHEN y.s='done' AND y.w IN ('refund','keep') THEN 'FT-3'||o.id ELSE '' END,CASE WHEN y.s='done' AND y.w='refund' THEN round(o.amount) WHEN y.s='done' AND y.w='keep' THEN round(o.amount/5) ELSE 0 END,
					(ARRAY['page','page','chat','page','person'])[1+y.v%5],o.delivery_at,CASE WHEN y.s<>'asked' THEN y.at+interval '5 hours' END,CASE WHEN y.s IN ('sent','arrived','done') THEN y.at+interval '2 days' END,CASE WHEN y.s IN ('arrived','done') THEN y.at+interval '4 days' END,CASE WHEN y.s='done' THEN y.at+interval '5 days' END,y.at,jsonb_build_array(jsonb_build_object('at',y.at,'what','asked','text','','who',''))
				FROM (SELECT o.*,('x'||substr(md5('z'||o.external_id),1,6))::bit(24)::int%1000 AS v0 FROM orders o WHERE o.company_id=$1 AND o.kind='order' AND o.delivery='delivered' AND jsonb_array_length(o.items)>0 AND o.delivery_at BETWEEN now()-interval '80 days' AND now()-interval '30 hours') o,
					LATERAL (SELECT o.v0/90*7+o.v0 AS v,least(o.delivery_at+interval '1 day',now()-interval '4 hours') AS at) q,
					LATERAL (SELECT q.v AS v,q.at AS at,(ARRAY['refund','refund','exchange','credit','refund','keep','exchange'])[1+q.v%7] AS w,CASE WHEN q.at<now()-interval '9 days' THEN CASE WHEN q.v%11=3 THEN 'declined' WHEN q.v%13=5 THEN 'cancelled' ELSE 'done' END WHEN q.at<now()-interval '5 days' THEN (ARRAY['arrived','sent','done'])[1+q.v%3] ELSE (ARRAY['asked','approved','asked'])[1+q.v%3] END AS s) y,
					LATERAL (SELECT r.* FROM return_reasons r WHERE r.company_id=$1 ORDER BY r.position OFFSET (ARRAY[3,0,4,3,1,6,3,0,5,2])[1+q.v%10] LIMIT 1) k
				WHERE o.v0<110`,
		} {
			if _, err := tx.Exec(ctx, q, co); err != nil {
				return err
			}
		}
		return nil
	})
}
