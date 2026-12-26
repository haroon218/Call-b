package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
)

// seedPoints adds rules for points, older orders so that customers differ, and the counts of the last weeks.
func seedPoints(ctx context.Context, d *db.DB, co int64) error {
	run := func(sql string, args ...any) error {
		_, err := d.Sys.Exec(ctx, sql, args...)
		return err
	}
	for _, q := range []string{
		`INSERT INTO point_setup(company_id,warm,hot) VALUES($1,60,100) ON CONFLICT (company_id) DO UPDATE SET warm=60,hot=100`,
		`INSERT INTO point_rules(company_id,kind,act,detail,rules,points,at_most,days) VALUES
			($1,'does','page','/lamps','[]',6,3,60),($1,'does','product','','[]',4,5,60),($1,'does','cart','','[]',15,2,30),($1,'does','mail_click','','[]',8,4,60),($1,'does','mail_open','','[]',2,5,60),($1,'does','message','','[]',10,3,60),
			($1,'does','meeting','','[]',25,2,60),($1,'does','call','','[]',10,3,60),($1,'does','no_show','','[]',-10,2,60),($1,'does','off','','[]',-40,1,365),
			($1,'who','','','[{"field":"city","op":"is","value":"Lahore"}]',10,1,90),($1,'who','','','[{"field":"tag","op":"is","value":"vip"}]',15,1,90),($1,'who','','','[{"field":"orders","op":"more","value":"2"}]',10,1,90)`,
		// Orders of the last fourteen months. Whoever has no order yet is late, bought once, sleeps or is lost. The others come back more or less often.
		`WITH had AS (SELECT DISTINCT contact_id FROM ` + salesSQL + ` y WHERE company_id=$1 AND contact_id IS NOT NULL),
			k AS (SELECT c.id,h.contact_id IS NULL AS free,row_number() OVER (PARTITION BY h.contact_id IS NULL ORDER BY c.id)::int AS n FROM contacts c LEFT JOIN had h ON h.contact_id=c.id WHERE c.company_id=$1)
			INSERT INTO site_sales(company_id,site_id,contact_id,number,items,amount,currency,at) SELECT $1,(SELECT min(id) FROM sites WHERE company_id=$1),id,'H'||id||'-'||g,'[]',CASE WHEN free AND n<6 THEN (ARRAY[38500,98000,54000])[1+(n+g)%3] ELSE (ARRAY[4500,18500,14500,21500,38500])[1+(n*3+g)%5] END,'PKR',
				now()-make_interval(days=>CASE WHEN NOT free THEN (n*37)%200+30+g*(18+(n*7)%40) WHEN n<6 THEN 58+n*5+g*24 WHEN n<11 THEN n*7 WHEN n<15 THEN 60+n*9 ELSE 290+n*5+g*30 END,mins=>n*53)
				FROM k CROSS JOIN LATERAL generate_series(0,CASE WHEN NOT free THEN (ARRAY[0,1,0,2,0,4])[1+n%6] WHEN n<6 THEN 4 WHEN n<15 THEN 0 ELSE 1 END) g WHERE (free AND n<17 OR NOT free AND n%3<>1) AND EXISTS (SELECT 1 FROM sites WHERE company_id=$1)`,
	} {
		if err := run(q, co); err != nil {
			return err
		}
	}
	for i, n := range valueStages {
		if err := run(`INSERT INTO customer_days(company_id,day,kind,name,n) SELECT $1,current_date-g,'value',$2,greatest(0,$3::int+((60-g)*$4::int)/60+(g*7+$3)%2) FROM generate_series(1,60) g`, co, n, []int{8, 17, 8, 6, 3, 5, 1}[i], []int{3, 5, 2, -1, 2, -1, 1}[i]); err != nil {
			return err
		}
	}
	for i, n := range []string{"hot", "warm", "cold"} {
		if err := run(`INSERT INTO customer_days(company_id,day,kind,name,n) SELECT $1,current_date-g,'level',$2,$3::int+((60-g)*$4::int)/60+(g*5)%3 FROM generate_series(1,60) g`, co, n, []int{4, 34, 25}[i], []int{3, 6, -9}[i]); err != nil {
			return err
		}
	}
	return nil
}
