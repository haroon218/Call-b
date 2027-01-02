package api

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// seedVideo gives the demo company three video rooms and some weeks of meetings.
func seedVideo(ctx context.Context, cfg *config.Config, d *db.DB, co int64) error {
	s := &Server{Cfg: cfg, DB: d}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO video_rooms(company_id,name,owner_id,waiting,record,notes,welcome,rate,room_id,max_people) VALUES
			($1,'Showroom by video',(SELECT id FROM users WHERE company_id=$1 AND email LIKE 'bilal@%'),true,true,true,'Look at our furniture from your sofa. Have the size of your room ready.',true,NULL,6),
			($1,'Help with assembly',NULL,true,false,false,'Keep the parts and the plan near you. Point your camera at them.',true,NULL,4),
			($1,'Team room',(SELECT id FROM users WHERE company_id=$1 AND email LIKE 'admin@%'),false,false,false,'',false,(SELECT id FROM conference_rooms WHERE company_id=$1 ORDER BY id LIMIT 1),20)`, co); err != nil {
			return fmt.Errorf("seed video: %w", err)
		}
		var show, help, team int64
		if err := tx.QueryRow(ctx, "SELECT min(id) FILTER (WHERE name LIKE 'Show%'),min(id) FILTER (WHERE name LIKE 'Help%'),min(id) FILTER (WHERE name LIKE 'Team%') FROM video_rooms WHERE company_id=$1", co).Scan(&show, &help, &team); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `WITH m AS (INSERT INTO video_meetings(company_id,room_id,started_at,ended_at,seconds,people,minutes,contact_id,user_id)
				SELECT $1,CASE WHEN g%4=0 THEN $3::bigint WHEN g%5=0 THEN $4::bigint ELSE $2::bigint END,at,at+make_interval(secs=>s),s,2+g%3,round(s*(2+g%3)/60.0,2),CASE WHEN g%5=0 AND g%4<>0 THEN NULL ELSE k.id END,u.id
				FROM (SELECT g,date_trunc('day',now())-make_interval(days=>g)+make_interval(hours=>7+g%7,mins=>g*13%60) AS at,300+(g*397)%1900 AS s FROM generate_series(1,26) g WHERE g%7<>3) x
				CROSS JOIN LATERAL (SELECT id FROM contacts WHERE company_id=$1 AND name<>'' ORDER BY id OFFSET x.g LIMIT 1) k CROSS JOIN LATERAL (SELECT id FROM users WHERE company_id=$1 AND status='active' ORDER BY id OFFSET x.g%4 LIMIT 1) u RETURNING id,contact_id,user_id,room_id,started_at,ended_at,seconds,people)
			INSERT INTO video_people(company_id,room_id,meeting_id,name,host,user_id,contact_id,state,given,device,browser,joined_at,left_at,seconds,stars,created_at)
				SELECT $1,m.room_id,m.id,u.name,true,u.id,NULL,'left',true,'computer','Chrome',m.started_at,m.ended_at,m.seconds,NULL,m.started_at FROM m JOIN users u ON u.id=m.user_id
				UNION ALL SELECT $1,m.room_id,m.id,k.name,false,NULL,k.id,'left',true,CASE WHEN m.id%3=0 THEN 'computer' ELSE 'phone' END,CASE WHEN m.id%4=0 THEN 'Safari' WHEN m.id%5=0 THEN 'Firefox' ELSE 'Chrome' END,m.started_at+interval '20 seconds',m.ended_at,m.seconds-20,CASE WHEN m.id%3<>1 THEN 5-(m.id%4=1)::int END,m.started_at FROM m JOIN contacts k ON k.id=m.contact_id
				UNION ALL SELECT $1,m.room_id,m.id,u.name,false,u.id,NULL,'left',true,'computer','Edge',m.started_at+interval '1 minute',m.ended_at,m.seconds-60,NULL,m.started_at FROM m JOIN LATERAL (SELECT id,name FROM users WHERE company_id=$1 AND status='active' AND id<>m.user_id ORDER BY id LIMIT 1) u ON m.people>2`, co, show, help, team); err != nil {
			return fmt.Errorf("seed video: %w", err)
		}
		// The newest one in the showroom has everything.
		var id int64
		var at any
		if err := tx.QueryRow(ctx, `UPDATE video_meetings m SET notes_state='done',summary='The customer looked at two sofas and chose the grey one with three seats. They want it before the family visit next week.',
			points='["The grey sofa with three seats, 235 cm, fits the wall of 260 cm","Delivery next Thursday after 4 pm","The old sofa is picked up for PKR 2,500"]',todo=jsonb_build_array(jsonb_build_object('text','Send the quote with delivery and pick-up today','who',(SELECT name FROM users WHERE id=m.user_id)),jsonb_build_object('text','Measure the door of the flat','who',(SELECT name FROM contacts WHERE id=m.contact_id))),
			words='Good morning, can you see me? Yes, very well. I am in our showroom, and this is the grey one you asked about. How wide is it? Two hundred and thirty five centimetres. My wall is two hundred and sixty. Then it fits well. And the blue one? The same size, but it takes three weeks. No, we have visitors next week. Then take the grey one, we can bring it on Thursday after four. Do you take the old one with you? Yes, that is two thousand five hundred. Good. I will send you the quote today. Please measure the door of your flat.'
			WHERE id=(SELECT id FROM video_meetings WHERE room_id=$1 ORDER BY started_at DESC LIMIT 1) RETURNING id,started_at`, show).Scan(&id, &at); err != nil {
			return fmt.Errorf("seed video: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO video_chat(company_id,room_id,meeting_id,person_id,name,text,at) SELECT $1::bigint,$2::bigint,$3::bigint,p.id,p.name,x.t,$4::timestamptz+make_interval(secs=>x.s) FROM (VALUES (false,90,'The wall is 260 cm, and the door to the living room 82 cm.'),(true,140,'Here is the sofa with all sizes: https://northwind.example/sofa-grey-3'),(false,300,'Perfect. Please send the quote to my email.')) x(h,s,t) JOIN LATERAL (SELECT id,name FROM video_people WHERE meeting_id=$3 AND host=x.h ORDER BY id LIMIT 1) p ON true`, co, show, id, at); err != nil {
			return fmt.Errorf("seed video: %w", err)
		}
		path := fmt.Sprintf("c%d/demo/v%d.wav", co, id)
		b := demoTone(24)
		if err := os.MkdirAll(filepath.Dir(s.recPath(path)), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(s.recPath(path), b, 0o640); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO video_records(company_id,meeting_id,kind,path,bytes,seconds,done,started_at) VALUES($1,$2,'sound',$3,$4,24,true,$5)", co, id, path, len(b), at)
		return err
	})
}

// demoTone is a soft sound that rises and falls like speech, because nobody has spoken in the demo company.
func demoTone(seconds int) []byte {
	const rate = 8000
	n := seconds * rate
	b := make([]byte, 44+2*n)
	copy(b, "RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data")
	put := func(at, v int) { b[at], b[at+1], b[at+2], b[at+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24) }
	put(4, len(b)-8)
	put(40, 2*n)
	for i := range n {
		t := float64(i) / rate
		v := int16(3200 * math.Sin(2*math.Pi*(150+30*math.Sin(t*1.7))*t) * math.Abs(math.Sin(t*4.1)) * math.Max(0, math.Sin(t*0.9)+0.4))
		b[44+2*i], b[45+2*i] = byte(v), byte(v>>8)
	}
	return b
}
