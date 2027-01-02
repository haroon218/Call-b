package api

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/fax"
	"github.com/haroon218/call-b/internal/papers"

	"github.com/haroon218/call-b/internal/config"
)

// seedFax gives the demo company two fax lines and some weeks of faxes.
func seedFax(ctx context.Context, cfg *config.Config, d *db.DB, co int64) error {
	s := &Server{Cfg: cfg, DB: d}
	page := func(name, body string) (pdf, pic int64, n int, err error) {
		f, _, _, err := papers.Write(papers.Head{Name: "Northwind Living", Title: name, Words: map[string]string{}}, body, func(string) int { return 0 })
		if err != nil {
			return
		}
		f, sizes, err := papers.Clean(f)
		if err != nil {
			return
		}
		p, err := fax.FromPDF(ctx, f, sizes, true)
		if err != nil {
			return
		}
		raw := fax.TIFF(p, true)
		b, n, err := fax.ToPDF(raw)
		if err != nil {
			return
		}
		a, err := s.keepFile(ctx, co, name+".pdf", "application/pdf", b)
		if err != nil {
			return
		}
		t, err := s.keepFile(ctx, co, name+".tif", "image/tiff", raw)
		if err != nil {
			os.Remove(s.mediaPath(a.Token))
			return
		}
		return a.ID, t.ID, n, nil
	}
	order, orderT, orderN, err := page("Order for the hospital", "# Purchase order 4471\n\nTo Northwind Living, by fax\n\n| Article | Pieces |\n| Desk lamp, brass | 12 |\n| Visitor chair, grey | 20 |\n| Side table, walnut | 6 |\n\nDelivery until the end of the month to the main gate. Please confirm this order by fax.\n\n**City Hospital, purchasing department**")
	if err != nil {
		return fmt.Errorf("seed fax: %w", err)
	}
	offer, offerT, offerN, err := page("Price list for dealers", "# Prices for dealers\n\n| Article | Price |\n| Desk lamp, brass | PKR 11,800 |\n| Visitor chair, grey | PKR 9,400 |\n| Side table, walnut | PKR 14,200 |\n| Bookshelf, oak | PKR 38,500 |\n\nThese prices are good until the end of the quarter.\n\n====\n\n# How to order\n\n- By fax to the number at the top\n- By phone, Monday to Saturday\n- On our website")
	if err != nil {
		return fmt.Errorf("seed fax: %w", err)
	}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		var office, buying, trunk int64
		if err := tx.QueryRow(ctx, "SELECT id FROM trunks WHERE company_id=$1 AND kind='sip' ORDER BY id LIMIT 1", co).Scan(&trunk); err != nil {
			return fmt.Errorf("seed fax: %w", err)
		}
		if err := tx.QueryRow(ctx, "INSERT INTO fax_lines(company_id,name,mail_to,cover_text) VALUES($1,'Office','office@northwind.example.com','These pages are only for the person named above. If they reached you by mistake, please call us.') RETURNING id", co).Scan(&office); err != nil {
			return fmt.Errorf("seed fax: %w", err)
		}
		if err := tx.QueryRow(ctx, "INSERT INTO fax_lines(company_id,name,cover) VALUES($1,'Purchasing',true) RETURNING id", co).Scan(&buying); err != nil {
			return fmt.Errorf("seed fax: %w", err)
		}
		if _, err := tx.Exec(ctx, "WITH n AS (INSERT INTO numbers(company_id,number,label,trunk_id,dest_type,dest_id) VALUES($1,'922135550190','Fax',$2,'fax',$3) RETURNING id) UPDATE fax_lines SET number_id=(SELECT id FROM n) WHERE company_id=$1", co, trunk, office); err != nil {
			return fmt.Errorf("seed fax: %w", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE contacts SET fax='+92213555'||(1000+id) WHERE company_id=$1 AND id IN (SELECT id FROM contacts WHERE company_id=$1 ORDER BY id LIMIT 14)", co); err != nil {
			return fmt.Errorf("seed fax: %w", err)
		}
		_, err := tx.Exec(ctx, `INSERT INTO faxes(company_id,line_id,direction,number,ours,name,title,contact_id,user_id,status,problem,pages,pages_done,tries,file_id,picture_id,source,station,rate,way,seconds,trunk_id,seen_at,created_at,started_at,done_at,next_at)
			SELECT $1,CASE WHEN g%3=0 THEN $3::bigint ELSE $2::bigint END,CASE WHEN g%5<2 THEN 'in' ELSE 'out' END,substr(k.fax,2),'922135550190',k.name,CASE WHEN g%5<2 THEN '' ELSE 'Price list for dealers' END,k.id,CASE WHEN g%5<2 THEN NULL ELSE (SELECT id FROM users u WHERE u.company_id=$1 ORDER BY u.id LIMIT 1 OFFSET g%4) END,
			CASE WHEN g%5>1 AND g%11=3 THEN 'failed' WHEN g%5<2 AND g%13=6 THEN 'partly' ELSE 'done' END,CASE WHEN g%5>1 AND g%11=3 THEN (ARRAY['The line is busy.','Nobody picked up.','No fax machine answered. A person or a voicemail may have picked up.'])[1+g%3] WHEN g%5<2 AND g%13=6 THEN 'The call ended before all pages were through.' ELSE '' END,
			CASE WHEN g%5<2 THEN $6::int ELSE $9::int END,CASE WHEN g%5<2 THEN $6::int WHEN g%11=3 THEN 0 ELSE $9::int END,CASE WHEN g%5<2 THEN 1 WHEN g%11=3 THEN 3 ELSE 1+(g%4=0)::int END,CASE WHEN g%5<2 THEN $4::bigint ELSE $7::bigint END,CASE WHEN g%5<2 THEN $5::bigint ELSE $8::bigint END,CASE WHEN g%5<2 THEN 'line' ELSE 'panel' END,
			CASE WHEN g%5>1 AND g%11=3 THEN '' ELSE k.fax END,CASE WHEN g%5>1 AND g%11=3 THEN 0 ELSE 14400 END,CASE WHEN g%5>1 AND g%11=3 THEN '' ELSE 'audio' END,CASE WHEN g%5<2 THEN 48 WHEN g%11=3 THEN 0 ELSE 86 END,$10,CASE WHEN g%5<2 AND g>4 THEN $11::timestamptz-g*interval '13 hours'+interval '20 minutes' END,
			$11::timestamptz-g*interval '13 hours',$11::timestamptz-g*interval '13 hours',$11::timestamptz-g*interval '13 hours'+interval '2 minutes',$11::timestamptz
			FROM generate_series(0,49) g JOIN LATERAL (SELECT * FROM contacts k WHERE k.company_id=$1 AND k.fax<>'' ORDER BY k.id OFFSET g%14 LIMIT 1) k ON true`, co, office, buying, order, orderT, orderN, offer, offerT, offerN, trunk, time.Now().Add(-90*time.Minute))
		if err != nil {
			return fmt.Errorf("seed fax: %w", err)
		}
		return nil
	})
}
