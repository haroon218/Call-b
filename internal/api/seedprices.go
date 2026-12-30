package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedPrices gives the demo company costs, price lists and customers who have them.
func seedPrices(ctx context.Context, d *db.DB, co int64) error {
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		var err error
		run := func(q string, args ...any) {
			if err == nil {
				_, err = tx.Exec(ctx, q, args...)
			}
		}
		for n, p := range []struct {
			N, Unit     string
			Price, Cost float64
		}{{"Oslo sofa, three seats", "", 145000, 91000}, {"Oak dining table", "", 98000, 61500}, {"Linen curtains, pair", "pair", 12500, 6900}, {"Task chair", "", 32000, 21400}, {"Oak desk, 160 cm", "", 54000, 35200}, {"Dining chair, oak", "", 14500, 8600}, {"Sound panels", "", 9500, 5200}, {"Wall shelf, oak", "", 8800, 4700}, {"Wool rug, 2 x 3 m", "", 64000, 47500}, {"Floor lamp, brass", "", 21500, 12900}} {
			if n > 3 {
				run("INSERT INTO products(company_id,name,sku,price,currency,unit,cost) VALUES($1,$2,'NW-'||lpad($3::int::text,3,'0'),$4,'PKR',$5,$6)", co, p.N, n+1, p.Price, p.Unit, p.Cost)
			} else {
				run("UPDATE products SET cost=$3 WHERE company_id=$1 AND name=$2", co, p.N, p.Cost)
			}
		}
		run(`INSERT INTO price_lists(company_id,name,about,currency,base,change,round_to,round_less,who,rank,starts_on,ends_on) VALUES
			($1,'Dealers','Furniture shops that sell our things. Twelve percent less, chairs are cheaper from ten on.','PKR','price',-12,100,0,'chosen',0,NULL,NULL),
			($1,'Gulf showrooms','Partners in Dubai and Sharjah, with transport.','AED','price',18,5,1,'chosen',0,NULL,NULL),
			($1,'Large orders','For everybody who takes a lot of one thing.','PKR','none',0,0,0,'everybody',50,NULL,NULL),
			($1,'Winter sale','Ten percent less in January.','PKR','price',-10,100,1,'everybody',10,make_date(extract(year FROM now())::int-1,1,2),make_date(extract(year FROM now())::int-1,1,31))`, co)
		run(`INSERT INTO price_items(company_id,list_id,product_id,from_qty,way,value) SELECT $1,l.id,p.id,x.f,x.w,x.v FROM (VALUES
			('Dealers','Task chair',10,'price',26500),('Dealers','Task chair',50,'price',25000),('Dealers','Dining chair, oak',12,'off',5),('Dealers','Wool rug, 2 x 3 m',0,'price',59500),
			('Large orders','Task chair',25,'price',29500),('Large orders','Sound panels',20,'price',8500),('Large orders','Sound panels',60,'price',7900),('Gulf showrooms','Oslo sofa, three seats',0,'price',2290)) x(l,p,f,w,v)
			JOIN price_lists l ON l.company_id=$1 AND l.name=x.l JOIN products p ON p.company_id=$1 AND p.name=x.p`, co)
		run("UPDATE organizations o SET price_list_id=(SELECT id FROM price_lists WHERE company_id=$1 AND name='Dealers') WHERE o.id IN (SELECT id FROM organizations WHERE company_id=$1 ORDER BY id LIMIT 2)", co)
		run("UPDATE contacts k SET price_list_id=(SELECT id FROM price_lists WHERE company_id=$1 AND name='Gulf showrooms') WHERE k.id=(SELECT id FROM contacts WHERE company_id=$1 AND org_id IS NULL ORDER BY id DESC LIMIT 1)", co)
		// What was sold before gets its product and its price of the list.
		for _, t := range []string{"quotes", "bills", "bill_plans"} {
			run(`UPDATE `+t+` t SET items=(SELECT jsonb_agg(CASE WHEN p.id IS NULL THEN i ELSE i||jsonb_build_object('product_id',p.id,'list',p.price)||CASE WHEN t.id%4=0 THEN jsonb_build_object('list_id',(SELECT id FROM price_lists WHERE company_id=$1 AND name='Dealers')) ELSE '{}' END END ORDER BY n)
				FROM jsonb_array_elements(t.items) WITH ORDINALITY x(i,n) LEFT JOIN products p ON p.company_id=$1 AND p.name=i->>'name') WHERE t.company_id=$1 AND jsonb_array_length(t.items)>0`, co)
		}
		// Rates of the last weeks, for the small charts, and one own rate.
		run(`INSERT INTO currency_days(code,day,per_base) SELECT c.code,current_date-n,round((c.per_base*(1+CASE WHEN c.code='USD' THEN 0 ELSE 0.012*sin(n/9.0+length(c.code)+ascii(c.code))+n*0.0002 END))::numeric,6) FROM currencies c,generate_series(1,89) n ON CONFLICT DO NOTHING`)
		run("INSERT INTO company_rates(company_id,code,home,rate,user_id) SELECT $1,'AED','PKR',77.5,(SELECT min(id) FROM users WHERE company_id=$1)", co)
		return err
	})
}
