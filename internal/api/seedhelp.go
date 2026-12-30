package api

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-pdf/fpdf"
	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/haroon218/call-b/internal/tts"
)

type demoHelp struct {
	topic, name, slug, summary, body, who, lang, twin string
	alike                                             []string
	visits, yes, no                                   int
	old, pinned                                       bool
}

var demoHelps = []demoHelp{
	{"delivery", "How long does delivery take?", "delivery-times", "One to two days in Lahore, two to four days in other cities. Furniture that is made for you takes three weeks.", `<p>We send everything that is in stock on the next working day.</p><table><tbody><tr><th>Where</th><th>Small parcels</th><th>Furniture</th></tr><tr><td>Lahore</td><td>1 day</td><td>1 to 2 days</td></tr><tr><td>Karachi, Islamabad, Faisalabad</td><td>2 days</td><td>3 days</td></tr><tr><td>Other cities</td><td>3 days</td><td>4 days</td></tr></tbody></table><h2>Made for you</h2><p>Sofas and curtains in your own colour take about three weeks. The day is on your order, and we call you two days before.</p><h2>What if nobody is at home?</h2><p>The driver calls one hour before. If nobody can be there, we come again on another day without extra costs.</p>`, "", "", "", []string{"shipping time", "when does it arrive", "how many days"}, 412, 96, 9, false, true},
	{"delivery", "Where is my order?", "where-is-my-order", "Open the link in your message, or ask in the chat with the number of your order.", `<p>As soon as your order leaves the store you get a message with a link. It shows where the parcel is.</p><ol><li>Open the last message from us.</li><li>Tap on the link.</li><li>You see the day, and on the day itself the hour.</li></ol><p>You have no message? Write to us in the chat and send the number of your order. It starts with a letter, for example C1084.</p>`, "", "", "", []string{"tracking", "track my parcel", "status of my order", "not arrived"}, 388, 74, 12, false, true},
	{"delivery", "What does delivery cost?", "delivery-costs", "Free from PKR 25,000. Below that PKR 450 in Lahore and PKR 850 elsewhere.", `<ul><li>Orders from <strong>PKR 25,000</strong> are free.</li><li>Lahore: PKR 450.</li><li>All other cities: PKR 850.</li><li>We carry furniture to the room you want, up to the third floor. Higher floors without a lift cost PKR 1,500.</li></ul>`, "", "", "", []string{"shipping price", "delivery charges", "free delivery"}, 241, 58, 4, false, false},
	{"orders", "How can I pay?", "ways-to-pay", "By card, bank transfer, wallet, or in cash when it arrives.", `<p>You choose the way at the end of your order:</p><ul><li>Card</li><li>Bank transfer: send us the receipt, and we start on the same day</li><li>JazzCash or Easypaisa</li><li>Cash when it arrives, up to PKR 60,000</li></ul><p>We never ask for the number of your card on the phone or in a chat.</p>`, "", "", "", []string{"payment methods", "cash on delivery", "cod", "installments"}, 296, 61, 6, false, true},
	{"orders", "Change or cancel an order", "change-or-cancel", "Until it leaves the store you can change everything. After that you can still send it back.", `<p>Write to us in the chat or call us. We need the number of your order.</p><h2>Before it leaves the store</h2><p>You can change the address, the colour or the number of pieces, or cancel it for free.</p><h2>After that</h2><p>Let it come and send it back within 14 days. See <em>Send something back</em>.</p><h2>Made for you</h2><p>Sofas in your own fabric can be changed for 48 hours. After that the workshop has started.</p>`, "", "", "", []string{"cancel order", "wrong address", "change colour"}, 187, 33, 8, false, false},
	{"orders", "Get an invoice with your tax number", "invoice-tax-number", "Write to us with the number of your order and your tax number. You get the new invoice by email.", `<p>Every order has an invoice in the email that confirms it. If you need your company or tax number on it:</p><ol><li>Reply to that email.</li><li>Write the name of the company, the address and the tax number (NTN).</li><li>You get the new invoice on the same working day.</li></ol>`, "", "", "", []string{"ntn", "bill", "receipt"}, 74, 19, 2, false, false},
	{"returns", "Send something back", "returns", "You have 14 days. We pick large things up, and you get the money back in 5 working days.", `<p>You can send things back within <strong>14 days</strong> if they are not used.</p><ol><li>Tell us in the chat or on the phone what you want to send back.</li><li>Keep the box if you can.</li><li>We pick furniture up at your home. Small things go back with the courier; we send you the label.</li></ol><h2>What cannot come back</h2><p>Mattresses that were unpacked, and everything that was made for you.</p>`, "", "", "", []string{"return", "exchange", "14 days", "money back"}, 334, 71, 11, false, true},
	{"returns", "When do I get my money back?", "refund-time", "Five working days after we have the goods. Cards can need some days more.", `<p>We look at the goods on the day they arrive and pay the money back within <strong>five working days</strong>, the same way you paid.</p><ul><li>Card: your bank can need up to seven days more.</li><li>Wallet: on the same day.</li><li>Cash: we send it to your bank account.</li></ul>`, "", "", "", []string{"refund", "money back"}, 203, 22, 27, false, false},
	{"returns", "Something arrived broken", "arrived-broken", "Send us two photos within three days. We bring a new one or repair it, as you like.", `<p>We are sorry. Please do this:</p><ol><li>Take one photo of the whole piece and one of the damage.</li><li>Send them in the chat with the number of your order, within three days.</li><li>Tell us if you want a new one or a repair.</li></ol><p>We answer on the same working day. The driver takes the broken piece with him when the new one comes.</p>`, "", "", "", []string{"damaged", "scratch", "broken", "defect"}, 158, 39, 3, false, false},
	{"care", "Clean a linen sofa", "clean-linen-sofa", "The covers come off. Wash them at 30 degrees and put them back on while they are a little wet.", `<ol><li>Open the zips and take the covers off.</li><li>Wash them at 30 degrees with a gentle detergent.</li><li>Do not use a dryer. Hang them up in the shade.</li><li>Put them back on while they are a little wet. Then they fit again.</li></ol><p>A fresh stain: put a cloth on it, do not rub, and use cold water.</p>`, "", "", "", []string{"wash", "stain", "covers"}, 121, 34, 2, true, false},
	{"care", "Put the Arc floor lamp together", "arc-lamp-assembly", "Ten minutes, no tools. Let somebody hold the foot while you turn the pole in.", `<ol><li>Put the foot on a flat floor.</li><li>Turn the three parts of the pole together, then turn them into the foot.</li><li>Hang the shade on the hook and fix it with the ring.</li><li>Use a bulb with E27, at most 12 W LED.</li></ol><p>Does it lean to one side? The lowest part is not tight.</p>`, "", "", "", []string{"assembly", "build", "lamp leans"}, 66, 17, 1, true, false},
	{"care", "The guarantee", "guarantee", "Five years on frames of wood, two years on everything else.", `<p>We repair or replace what breaks although you used it in the normal way.</p><ul><li>Frames of sofas, beds and tables: five years</li><li>Lamps, fabrics, handles and rails: two years</li></ul><p>You need the invoice. If you lost it, we find your order with your phone number.</p>`, "", "", "", []string{"warranty"}, 97, 26, 2, false, false},
	{"", "What to do when a customer is upset", "upset-customer", "Listen to the end, say sorry once, and give one clear next step with a day.", `<ol><li>Let the customer finish. Do not explain yet.</li><li>Say what you understood, in one sentence.</li><li>Say sorry once and mean it.</li><li>Offer one step with a day: a new piece, a repair, or money back.</li></ol><p>You may give up to <strong>PKR 3,000</strong> without asking. Above that ask Bilal.</p>`, "team", "", "", []string{"angry", "complaint"}, 44, 12, 0, false, false},
	{"", "Refunds above PKR 50,000", "large-refunds", "Two people have to agree, and accounting pays them on Tuesday and Friday.", `<p>Write a ticket in the category Invoice and payment and give it to the team Orders and billing. The lead agrees, then accounting pays it on the next Tuesday or Friday. Tell the customer the day.</p>`, "team", "", "", nil, 19, 5, 0, false, false},
	{"delivery", "ڈیلیوری میں کتنے دن لگتے ہیں؟", "delivery-ur", "لاہور میں ایک سے دو دن، دوسرے شہروں میں دو سے چار دن۔", `<p>جو چیز اسٹاک میں ہو، ہم اسے اگلے کام کے دن بھیج دیتے ہیں۔</p><ul><li>لاہور: ایک سے دو دن</li><li>کراچی، اسلام آباد، فیصل آباد: دو سے تین دن</li><li>دوسرے شہر: چار دن تک</li></ul><p>آپ کی پسند کے کپڑے میں بنا صوفہ تقریباً تین ہفتے لیتا ہے۔ ڈرائیور پہنچنے سے ایک گھنٹہ پہلے فون کرتا ہے۔</p>`, "", "ur", "delivery-times", nil, 58, 14, 1, false, false},
	{"returns", "چیز واپس کیسے کریں؟", "returns-ur", "آپ کے پاس چودہ دن ہیں۔ بڑی چیزیں ہم خود گھر سے اٹھاتے ہیں۔", `<p>اگر چیز استعمال نہیں ہوئی تو آپ اسے <strong>چودہ دن</strong> کے اندر واپس کر سکتے ہیں۔</p><ol><li>چیٹ یا فون پر ہمیں بتائیں کہ کیا واپس کرنا ہے۔</li><li>ہو سکے تو ڈبہ رکھیں۔</li><li>فرنیچر ہم آپ کے گھر سے لے جاتے ہیں۔</li></ol><p>پیسے پانچ کام کے دنوں میں واپس مل جاتے ہیں۔</p>`, "", "ur", "returns", nil, 41, 9, 1, false, false},
}

// seedHelp fills the help pages, some files on customers, and messages on the voicemail with their text. All people in it are made up.
func seedHelp(ctx context.Context, cfg *config.Config, d *db.DB, box *secure.Box, co int64) error {
	s := New(cfg, d, box, hub.New())
	set, err := s.helpOf(ctx, co)
	if err != nil {
		return err
	}
	var admin, bilal int64
	if err = d.Sys.QueryRow(ctx, "SELECT min(id),coalesce(min(id) FILTER (WHERE email LIKE 'bilal@%'),min(id)) FROM users WHERE company_id=$1 AND client_id IS NULL", co).Scan(&admin, &bilal); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, d.Sys, func(tx pgx.Tx) (ferr error) {
		run := func(sql string, a ...any) {
			if ferr == nil {
				_, ferr = tx.Exec(ctx, sql, a...)
			}
		}
		run("SELECT set_config('app.company_id',$1::text,true)", fmt.Sprint(co))
		run("UPDATE help_setup SET enabled=true,title='How can we help?',intro='Answers about delivery, orders, returns and care.',home_url='https://www.example.com',chat_id=(SELECT min(id) FROM web_chats WHERE company_id=$1) WHERE company_id=$1", co)
		run("UPDATE web_chats SET help=true WHERE company_id=$1", co)
		run(`INSERT INTO web_lines(company_id,name,domains,title,topics,ask,must,notice,dest_type,dest_id,chat_id,account,seen_at) SELECT $1,'Shop','{shop.example.com}','Northwind Trading',(SELECT jsonb_agg(jsonb_build_object('name',t.n,'queue_id',coalesce((SELECT id FROM queues WHERE company_id=$1 AND name=t.q),0))) FROM (VALUES ('Buying something','Sales'),('An order or a delivery','Support'),('Something else','')) t(n,q)),
			'{name,phone}','{name}','We record calls to get better.','queue',q.id,(SELECT id FROM web_chats WHERE company_id=$1 ORDER BY id LIMIT 1),true,now() FROM (SELECT id FROM queues WHERE company_id=$1 ORDER BY (name='Support') DESC,id LIMIT 1) q`, co)
		run(`INSERT INTO help_topics(company_id,name,slug,about,icon,position,names) VALUES($1,'Delivery','delivery','When it comes, what it costs and where it is.','truck',1,'{"ur":"ڈیلیوری"}'),($1,'Orders and payment','orders','Pay, change, cancel, invoices.','card',2,'{"ur":"آرڈر اور ادائیگی"}'),
			($1,'Returns and refunds','returns','Send something back and get your money.','swap',3,'{"ur":"واپسی"}'),($1,'Care and assembly','care','Clean it, build it, repair it.','tool',4,'{}')`, co)
		set.Enabled = true
		for i, x := range demoHelps {
			if ferr != nil {
				return
			}
			b := &helpText{Name: x.name, Slug: x.slug, Summary: x.summary, Body: x.body, Who: x.who, Lang: x.lang, Alike: x.alike}
			tx.QueryRow(ctx, "SELECT id FROM help_topics WHERE company_id=$1 AND slug=$2", co, x.topic).Scan(&b.Topic)
			tx.QueryRow(ctx, "SELECT id FROM help_articles WHERE company_id=$1 AND slug=$2", co, x.twin).Scan(&b.Twin)
			var n int64
			if n, _, ferr = s.helpKeep(ctx, tx, co, bilal, 0, b, "", true); ferr != nil {
				return
			}
			run("UPDATE help_versions SET online=true,at=now()-interval '60 days' WHERE article_id=$1", n)
			run("UPDATE help_articles SET state='live',live_at=now()-interval '90 days',fresh_at=now()-make_interval(days=>$2),checked_at=now()-make_interval(days=>$3),updated_at=now()-make_interval(days=>$2),visits=$4,yes=$5,no=$6,pinned=$7,position=$8 WHERE id=$1", n, 12+i*3, map[bool]int{true: 230, false: 20 + i}[x.old], x.visits, x.yes, x.no, x.pinned, i)
			run(`INSERT INTO help_days(company_id,article_id,day,place,visits,yes,no) SELECT $1,$2::bigint,current_date-g,p.place,ceil($3::int*p.part/30.0*(1+0.5*sin(g*1.3+$2::bigint))),CASE WHEN p.place='page' THEN ceil($4::int/45.0*(1+0.6*sin(g+$2::bigint)))-CASE WHEN g%3=0 THEN 1 ELSE 0 END ELSE 0 END,CASE WHEN p.place='page' AND g%4=0 THEN ceil($5::int/14.0) ELSE 0 END
				FROM generate_series(0,29) g,(VALUES('page',0.7),('chat',0.22),('form',0.08)) p(place,part) WHERE $6 OR p.place='page' ON CONFLICT DO NOTHING`, co, n, float64(x.visits), float64(x.yes), float64(x.no), x.who == "")
		}
		if ferr == nil {
			ferr = s.helpFeed(ctx, tx, set, 0)
		}
		for i, q := range []struct {
			q     string
			n, of int
		}{{"delivery time", 9, 2}, {"refund", 7, 2}, {"track order", 8, 1}, {"cash on delivery", 5, 1}, {"warranty", 3, 1}, {"gift card", 4, 0}, {"open on sunday", 3, 0}, {"spare parts", 2, 0}, {"rent furniture", 1, 0}, {"student discount", 2, 0}} {
			run("INSERT INTO help_finds(company_id,day,q,n,found) SELECT $1,current_date-g*2-$5::int%2,$2,1+(($3::int*7+g*3)%$3::int),$4::int FROM generate_series(0,11) g WHERE $4::int>0 OR g%3=0 ON CONFLICT DO NOTHING", co, q.q, q.n, q.of, i)
		}
		run("INSERT INTO help_ways(company_id,day,asked,wrote,solved) SELECT $1,current_date-g,5+g%4,1+g%3,2+g%3 FROM generate_series(0,29) g ON CONFLICT DO NOTHING", co)
		run(`INSERT INTO help_notes(company_id,article_id,text,at) SELECT $1,(SELECT id FROM help_articles WHERE company_id=$1 AND slug=x.a),x.t,now()-make_interval(hours=>x.h) FROM (VALUES('refund-time','I paid with Easypaisa. Is that a wallet?',5),('refund-time','It is nine days now and I still have no money. Who do I call?',30),('where-is-my-order','I ordered in the shop and have no message.',52),('change-or-cancel','How much does it cost if the workshop has started?',120)) x(a,t,h)`, co)

		// Files on customers, companies and deals.
		for _, x := range []struct{ on, name, kind, note, mime, ends string }{
			{"contacts", "Room plan living room.pdf", "Plan", "From the visit in the showroom", "application/pdf", ""}, {"contacts", "Delivery address.txt", "Note", "The gate is on the left side", "text/plain", ""},
			{"organizations", "Framework agreement.pdf", "Contract", "Signed by both sides. 8% on everything until it ends.", "application/pdf", "+20"}, {"organizations", "Price list for hotels.csv", "Prices", "", "text/csv", "+200"},
			{"deals", "Floor plan first floor.pdf", "Plan", "", "application/pdf", ""}, {"deals", "Wishes of the customer.txt", "Note", "", "text/plain", ""},
		} {
			if ferr != nil {
				return
			}
			data := []byte(x.name + "\n\nThis is an example file of the demo company.\n")
			switch x.mime {
			case "application/pdf":
				p := fpdf.New("P", "mm", "A4", "")
				p.AddPage()
				p.SetFont("Helvetica", "B", 18)
				p.Text(20, 30, strings.TrimSuffix(x.name, ".pdf"))
				p.SetFont("Helvetica", "", 11)
				p.Text(20, 40, "Northwind Living. This is an example file of the demo company.")
				p.Rect(20, 55, 120, 80, "D")
				p.Line(80, 55, 80, 100)
				p.Line(20, 100, 110, 100)
				var out bytes.Buffer
				if ferr = p.Output(&out); ferr != nil {
					return
				}
				data = out.Bytes()
			case "text/csv":
				data = []byte("Product,Price\nHarbor sofa 3 seats,133400\nArc floor lamp,17900\n")
			}
			var token string
			var day any
			if x.ends != "" {
				day = strings.TrimPrefix(x.ends, "+")
			}
			if ferr = tx.QueryRow(ctx, "INSERT INTO record_files(company_id,"+fileCol(x.on)+",name,mime,size,kind,note,ends_on,user_id,at) SELECT $1,(SELECT min(id) FROM "+x.on+" WHERE company_id=$1),$2,$3,$4,$5,$6,current_date+$7::text::int,$8,now()-interval '9 days' RETURNING token", co, x.name, x.mime, len(data), x.kind, x.note, day, admin).Scan(&token); ferr != nil {
				return
			}
			if ferr = os.MkdirAll(cfg.MediaDir, 0o750); ferr == nil {
				ferr = os.WriteFile(s.mediaPath(token), data, 0o640)
			}
		}

		// Customer accounts: the page is on, some people use it, and two of the files are for them.
		run("INSERT INTO portal_setup(company_id,enabled,intro,home_url) VALUES($1,true,'Your requests, invoices, orders and files in one place.','https://www.example.com') ON CONFLICT (company_id) DO UPDATE SET enabled=true,intro=excluded.intro,home_url=excluded.home_url", co)
		run(`INSERT INTO portal_people(contact_id,company_id,first_at,last_at,visits,whole,invited_at,invited_by) SELECT id,$1,CASE WHEN n%4<>3 THEN now()-make_interval(days=>20+n*3) END,CASE WHEN n%4<>3 THEN now()-make_interval(hours=>3+n*17) END,CASE WHEN n%4<>3 THEN 1+(n*5)%9 ELSE 0 END,n=1 AND org_id IS NOT NULL,CASE WHEN n%2=1 THEN now()-make_interval(days=>25+n*3) END,CASE WHEN n%2=1 THEN $2::bigint END
			FROM (SELECT id,org_id,(row_number() OVER (ORDER BY id)-1)::int n FROM contacts WHERE company_id=$1 AND email<>'') k WHERE n<14`, co, bilal)
		run("UPDATE record_files SET shared=true,got_at=CASE WHEN contact_id IS NOT NULL THEN now()-interval '2 days' END WHERE company_id=$1 AND kind IN ('Plan','Contract')", co)

		// Messages on the voicemail. The voice is the one of the system.
		say := tts.New(cfg.SoundsDir, cfg.TTSCommand)
		for _, x := range []struct {
			words, gist, wants, back string
			urgent, done, queue      bool
			hours                    int
		}{
			{"Hello, this is about my dining table. It should come tomorrow, but I have to be at the hospital in the morning. Please call me back today, so that we find another time. Thank you.", "The table comes tomorrow, but nobody is at home in the morning. Wants another time.", "delivery time", "today", true, false, true, 2},
			{"Hi, I am looking for six task chairs for our office. Can somebody send me an offer? You can reach me after four o'clock.", "Asks for an offer for six task chairs.", "offer for chairs", "after 4 pm", false, false, false, 7},
			{"Good morning. I only want to say thank you, the new lamp is wonderful and the driver was very friendly.", "Says thank you for the lamp and the driver.", "thanks", "", false, true, true, 26},
			{"Hello, my name is Imran. I sent a chair back two weeks ago and I still wait for my money. Please check it.", "Waits for the money for a chair that was returned two weeks ago.", "refund", "", false, false, true, 31},
		} {
			if ferr != nil {
				return
			}
			var call int64
			if ferr = tx.QueryRow(ctx, `INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,contact_id,queue_id,started_at,answered_at,ended_at,hangup_by) SELECT $1,'inbound','trunk',k.phone_norm,'922135550100','ended','voicemail',k.id,CASE WHEN $3 THEN (SELECT min(id) FROM queues WHERE company_id=$1) END,now()-make_interval(hours=>$2),now()-make_interval(hours=>$2),now()-make_interval(hours=>$2,secs=>-38),'customer'
				FROM contacts k WHERE k.company_id=$1 AND k.phone_norm<>'' ORDER BY k.id OFFSET $2%9 LIMIT 1 RETURNING id`, co, x.hours, x.queue).Scan(&call); ferr != nil {
				return
			}
			path, secs := fmt.Sprintf("c%d/demo-voicemail-%d.wav", co, x.hours), 9.0
			if base, err := say.Say(ctx, co, "en", x.words); err == nil { // without a voice on this machine there is only the text
				if b, err := os.ReadFile(base + ".wav"); err == nil {
					os.MkdirAll(filepath.Dir(s.recPath(path)), 0o755)
					os.WriteFile(s.recPath(path), b, 0o644)
					secs = tts.Seconds(base + ".wav")
				}
			}
			run(`INSERT INTO recordings(company_id,call_id,kind,path,seconds,extension_id,queue_id,created_at,text_state,words,gist,wants,call_back,urgent,done_at,done_by,heard_at,told_at) SELECT $1,$2,'voicemail',$3,$4,CASE WHEN NOT $5 THEN (SELECT min(id) FROM extensions WHERE company_id=$1 AND user_id IS NOT NULL) END,CASE WHEN $5 THEN (SELECT min(id) FROM queues WHERE company_id=$1) END,
				now()-make_interval(hours=>$6),'done',$7,$8,$9,$10,$11,CASE WHEN $12 THEN now()-interval '20 hours' END,CASE WHEN $12 THEN $13::bigint END,CASE WHEN $12 THEN now()-interval '20 hours' END,now()`, co, call, path, secs, x.queue, x.hours, x.words, x.gist, x.wants, x.back, x.urgent, x.done, bilal)
		}
		return
	})
}
