package api

import (
	"context"

	"github.com/haroon218/call-b/internal/db"
)

// seedNetworks adds leads from Google and TikTok to the demo. The keys are made when somebody opens the address.
func seedNetworks(ctx context.Context, d *db.DB, co int64) error {
	for _, q := range []string{
		`INSERT INTO networks(company_id,kind,name,tags,tested_at,last_at,created_at) VALUES($1,'google','Google Ads','{sofa}',now()-interval '40 days',now()-interval '5 hours',now()-interval '41 days'),($1,'tiktok','TikTok','{}',NULL,now()-interval '2 days',now()-interval '20 days')`,
		`INSERT INTO ad_leads(company_id,network_id,external_id,form,ad,campaign,contact_id,name,phone,email,answers,filled_at,click)
			SELECT $1,n.id,n.kind||'-'||x.r,CASE n.kind WHEN 'google' THEN 'Sofa offer' ELSE 'Beds' END,'',CASE n.kind WHEN 'google' THEN 'Sofas Lahore, search' ELSE 'Bedroom ideas' END,x.id,x.name,x.phone,x.email,
				CASE n.kind WHEN 'google' THEN '{"Which size?":"3 seats"}' ELSE '{"When do you need it?":"This month"}' END::jsonb,n.last_at-make_interval(hours=>(x.r*31)::int),CASE n.kind WHEN 'google' THEN 'Cj0KDemo'||x.r ELSE '' END
			FROM networks n JOIN (SELECT k.*,row_number() OVER (ORDER BY id) AS r FROM contacts k WHERE company_id=$1 AND phone<>'' AND source='leadads') x ON x.r%3=CASE n.kind WHEN 'google' THEN 0 ELSE 1 END AND x.r<=CASE n.kind WHEN 'google' THEN 30 ELSE 14 END
			WHERE n.company_id=$1`,
	} {
		if _, err := d.Sys.Exec(ctx, q, co); err != nil {
			return err
		}
	}
	return nil
}
