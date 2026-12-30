package api

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"time"

	"github.com/haroon218/call-b/internal/config"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/papers"
	"github.com/haroon218/call-b/internal/secure"
)

var demoPapers = []struct{ Title, About, Does, Body string }{
	{"Furniture order agreement", "For orders above PKR 200,000. The customer signs first, then we do.", "sign", `This agreement is between **{{company}}** (we) and **{{name}}** (you). It covers the furniture that you ordered on {{today}}.

## 1. What you ordered
| What | How many | Price |
| {{item}} | {{pieces | or 1}} | {{price}} |

## 2. Payment
You pay **{{first_part | or 50%}}** when you sign, and the rest on the day of delivery, before we unload.

## 3. Delivery
- We deliver in {{weeks | or 3}} weeks to the address below.
- Our team carries everything to the room, puts it together and takes the packaging away.
- Tell us two days before if the day does not suit you.

[[text: Customer | Address for the delivery]]
[[choice: Customer | Floor | Ground floor / First floor / Higher, with a lift / Higher, without a lift]]

## 4. If something is wrong
You have five years of guarantee on frames of wood, and two years on everything else. Tell us within three days when something arrives broken, and we bring a new one or repair it.

## 5. Your choice
[[tick: Customer | Take my old furniture away for free?]]

---
[[signature: Customer]] [[signature: Company]]
[[name: Customer]] [[name: Company]]
[[date: Customer]] [[date: Company]]
`},
	{"Delivery receipt", "The driver opens it on the phone, and the customer signs at the door.", "sign", `We brought these things today, {{today}}: **{{item}}**.

- Everything was unpacked and put together.
- You looked at it together with our team.

[[tick: Customer | Everything arrived, and nothing is damaged?]]
[[text: Customer | What we should know?]]

[[signature: Customer]] [[date: Customer]]
`},
	{"Confidentiality agreement", "Before we show drawings to a partner.", "sign", `**{{company}}** and **{{name}}** want to talk about working together. Both sides will hear things that are not public.

1. What one side tells the other stays between them. Nobody passes it on without a written yes.
2. Prices, drawings, customers and plans are confidential even if nobody says so.
3. This does not count for things that are public already, or that somebody knew before.
4. It ends {{years | or 2}} years after the signatures.

[[initials: Customer]] [[initials: Company]]

[[signature: Customer]] [[signature: Company]]
[[date: Customer]] [[date: Company]]
`},
	{"Care guide for oak and linen", "We send it after the delivery. It shows who reads it.", "read", `Thank you for choosing {{company}}. With a little care your furniture stays beautiful for many years.

## Oak
- Wipe it with a soft, damp cloth, and dry it at once.
- Oil the top twice a year. Use little oil and rub it in along the grain.
- Put something under hot pots. Heat leaves white marks.

## Linen
- The covers come off. Wash them at 30 degrees, never warmer.
- Put them back on while they are a little wet. They dry smooth, without ironing.
- Take spots out at once with cold water, never with hot water.

====

## When something goes wrong
| What you see | What helps |
| White ring on the table | Rub it with oil and a soft cloth, and wait one night |
| Cover does not fit | Wash it again and pull it on wet |
| Chair wobbles | Turn the four screws under the seat |

You can always write or call us. We have every part in store for ten years.
`},
}

// demoSign draws something that looks like a signature.
func demoSign(n int) []byte {
	m := image.NewNRGBA(image.Rect(0, 0, 520, 170))
	ink := color.NRGBA{23, 37, 84, 255}
	a, b := 3+float64(n%3), 7+float64(n%5)
	for t := 0.0; t < 1; t += .0002 {
		x := 25 + 455*t + 24*math.Sin(t*b*6.28)
		y := 88 - 48*(1-t*.75)*math.Sin(t*a*6.28*1.6+float64(n)) - 14*math.Cos(t*b*9)
		if t > .93 { // the line under the name
			x, y = 490-(t-.93)*5600, 140-(t-.93)*110
		}
		r := 2.0 + .9*math.Sin(t*31)
		for i := -4; i <= 4; i++ {
			for j := -4; j <= 4; j++ {
				if float64(i*i+j*j) <= r*r {
					m.Set(int(x)+i, int(y)+j, ink)
				}
			}
		}
	}
	var out bytes.Buffer
	png.Encode(&out, m)
	return out.Bytes()
}

// seedPapers gives the demo company templates, and documents in every state. The files are real: they are made like in the panel.
func seedPapers(ctx context.Context, cfg *config.Config, d *db.DB, co int64) error {
	s := &Server{Cfg: cfg, DB: d}
	if err := os.MkdirAll(cfg.MediaDir, 0o750); err != nil {
		return err
	}
	var err error
	run := func(q string, args ...any) {
		if err == nil {
			_, err = d.Sys.Exec(ctx, q, args...)
		}
	}
	person := func(mail string) (n int64) {
		d.Sys.QueryRow(ctx, "SELECT id FROM users WHERE company_id=$1 AND email=$2", co, mail).Scan(&n)
		return
	}
	tpl := make([]int64, len(demoPapers))
	for i, t := range demoPapers {
		if err = d.Sys.QueryRow(ctx, "INSERT INTO papers(company_id,template,title,about,does,body,owner_id) VALUES($1,true,$2,$3,$4,$5,$6) RETURNING id", co, t.Title, t.About, t.Does, t.Body, person("bilal@northwind.test")).Scan(&tpl[i]); err != nil {
			return err
		}
		run("INSERT INTO paper_people(company_id,paper_id,n,part,does,auto) SELECT $1,$2,v.n,v.part,CASE $3::text WHEN 'read' THEN 'read' ELSE 'sign' END,v.auto FROM (VALUES(1,'Customer','contact'),(2,'Company','owner')) v(n,part,auto) WHERE v.n=1 OR $3='sign' AND $4::text<>'Delivery receipt'", co, tpl[i], t.Does, t.Title)
	}
	none := map[string]string{}
	bilal, ayesha, hamza := person("bilal@northwind.test"), person("ayesha@northwind.test"), person("hamza@northwind.test")
	for i, x := range []struct {
		tpl, contact int
		owner        int64
		title, state string // draft, wait (sent), half (the customer signed), done, declined, expired, read
		days         int
		fills        map[string]string
	}{
		{0, 1, bilal, "Order agreement, Oslo sofa", "done", 24, map[string]string{"item": "Oslo sofa, three seats", "price": "PKR 145,000"}},
		{0, 2, bilal, "Order agreement, dining room", "half", 3, map[string]string{"item": "Oak dining table with six chairs", "price": "PKR 182,000"}},
		{0, 3, ayesha, "Order agreement, bedroom", "wait", 2, map[string]string{"item": "Bed 180 cm, two bedside tables", "price": "PKR 210,000", "first_part": "40%"}},
		{2, 4, ayesha, "Confidentiality agreement, hotel lobby", "done", 40, none},
		{2, 5, hamza, "Confidentiality agreement, showroom Dubai", "declined", 12, none},
		{1, 6, hamza, "Delivery receipt, office chairs", "done", 9, map[string]string{"item": "12 task chairs"}},
		{0, 7, bilal, "Order agreement, office desks", "expired", 30, map[string]string{"item": "8 oak desks, 160 cm", "price": "PKR 432,000"}},
		{0, 8, bilal, "Order agreement, reading corner", "draft", 1, map[string]string{"item": "Arc floor lamp and wool rug"}},
		{3, 1, bilal, "Care guide for oak and linen", "read", 18, none},
	} {
		if err != nil {
			return err
		}
		var contact, id int64
		if err = d.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND email<>'' ORDER BY id OFFSET $2 LIMIT 1", co, x.contact).Scan(&contact); err != nil {
			return err
		}
		sent := time.Now().Add(-time.Duration(x.days)*24*time.Hour - time.Duration(i)*37*time.Minute).Truncate(time.Second)
		if err = d.Sys.QueryRow(ctx, "INSERT INTO papers(company_id,title,does,body,fills,contact_id,owner_id,from_id,in_order,created_at,updated_at) SELECT company_id,$2,does,body,$3::text::jsonb,$4,$5,id,true,$6,$6 FROM papers WHERE id=$1 RETURNING id", tpl[x.tpl], x.title, mustJSON(x.fills), contact, x.owner, sent.Add(-time.Hour)).Scan(&id); err != nil {
			return err
		}
		run("INSERT INTO paper_people(company_id,paper_id,n,part,does,auto,contact_id,user_id) SELECT company_id,$2,n,part,does,auto,CASE auto WHEN 'contact' THEN $3::bigint END,CASE auto WHEN 'owner' THEN $4::bigint END FROM paper_people WHERE paper_id=$1", tpl[x.tpl], id, contact, x.owner)
		if x.state == "draft" || err != nil {
			continue
		}
		p, e := readPaper(ctx, d.Sys, "p.id=$1", id)
		if e != nil {
			return e
		}
		all, e := paperPeople(ctx, d.Sys, id)
		if e != nil {
			return e
		}
		s.whoIs(ctx, p, all)
		p.Today = sent
		m, e := s.makePaper(ctx, p, all)
		if e != nil {
			return e
		}
		token := secure.Hex(32)
		if err = os.WriteFile(s.mediaPath(token), m.File, 0o640); err != nil {
			return err
		}
		log := func(at time.Time, kind string, who *paperPerson, note, ip string) {
			var n any
			name := ""
			if who != nil {
				n, name = who.ID, who.Name
			}
			run("INSERT INTO paper_log(company_id,paper_id,person_id,at,kind,who,note,ip,user_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,CASE WHEN $5::text='sent' THEN $9::bigint END)", co, id, n, at, kind, name, note, ip, x.owner)
		}
		state := map[string]string{"wait": "sent", "half": "sent", "read": "sent"}[x.state]
		state = first(state, x.state)
		run("UPDATE papers SET status=$2,sent_at=$3,sent_by=owner_id,token=$4,size=$5,pages=$6,marks=$7::text::jsonb,hash=$8,ends_on=CASE WHEN does='sign' THEN $3::timestamptz::date+14 END,updated_at=$3 WHERE id=$1", id, state, sent, token, len(m.File), m.Pages, mustJSON(append([]papers.Mark{}, m.Marks...)), papers.Hash(m.File))
		log(sent, "sent", nil, "", "")
		const phone, desk = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Safari/537.36"
		end := sent
		for j := range all {
			y := &all[j]
			ip, ua, at := "203.0.113."+itoa(int64(20+i*3+j)), []string{phone, desk}[j%2], end.Add(time.Duration(2+i%4)*time.Hour+time.Duration(i*7+j*11)*time.Minute)
			done, looked := x.state == "done" || x.state == "half" && j == 0, j == 0 && x.state != "wait"
			asked := j == 0 || done || x.state == "half"
			run("UPDATE paper_people SET name=$2,email=$3,phone=$4,status=CASE WHEN $5 THEN 'seen' WHEN $6 THEN 'sent' ELSE 'wait' END,sent_at=CASE WHEN $6 THEN $7::timestamptz END WHERE id=$1", y.ID, y.Name, y.Email, y.Phone, looked, asked, end)
			if asked && x.state != "read" {
				log(end, "asked", y, "", "")
			}
			if looked || done {
				run("UPDATE paper_people SET first_at=$2,last_at=$2,opens=$3,seconds=$4 WHERE id=$1", y.ID, at, 1+i%3, 95+i*31)
				run("INSERT INTO paper_looks(company_id,paper_id,person_id,key,at,last_at,seconds,pages,device) VALUES($1,$2,$3,$4,$5::timestamptz,$5::timestamptz+make_interval(secs=>$6),$6,jsonb_build_object('1',$6::int*2/3,'2',$6::int/3),$7)", co, id, y.ID, secure.Hex(12), at, 95+i*31, deviceName(ua))
				log(at, "opened", y, "", ip)
			}
			if done {
				got, pic := map[string]papers.Answer{}, demoSign(int(contact)+j*3)
				for _, k := range m.Marks {
					if k.Who != y.N {
						continue
					}
					switch k.Kind {
					case "sign", "initials":
						got[k.ID] = papers.Answer{Text: y.Name, Pic: pic}
					case "name":
						got[k.ID] = papers.Answer{Text: y.Name}
					case "date":
						got[k.ID] = papers.Answer{Text: paperDay(at, "en")}
					case "check":
						got[k.ID] = papers.Answer{Text: "yes"}
					case "choice":
						got[k.ID] = papers.Answer{Text: k.Options[1]}
					case "text":
						got[k.ID] = papers.Answer{Text: "House 14, Street 3, Gulberg, Lahore"}
						if x.tpl == 1 {
							delete(got, k.ID)
						}
					}
				}
				end = at.Add(4 * time.Minute)
				run("UPDATE paper_people SET status='done',answers=$2::text::jsonb,signature=$3,done_at=$4,last_at=$4,ip=$5,device=$6 WHERE id=$1", y.ID, mustJSON(got), pic, end, ip, ua)
				log(end, "signed", y, "", ip)
			}
			if x.state == "declined" && j == 0 {
				end = at.Add(9 * time.Minute)
				run("UPDATE paper_people SET status='declined',reason='Two years are too long for us. One year would be fine.',done_at=$2 WHERE id=$1", y.ID, end)
				run("UPDATE papers SET done_at=$2 WHERE id=$1", id, end)
				log(end, "declined", y, "Two years are too long for us. One year would be fine.", ip)
				for _, o := range all[1:] {
					run("UPDATE paper_people SET name=$2,email=$3,phone=$4 WHERE id=$1", o.ID, o.Name, o.Email, o.Phone)
				}
				break
			}
		}
		switch x.state {
		case "expired":
			log(sent.Add(15*24*time.Hour), "expired", nil, "", "")
		case "done":
			run("UPDATE papers SET done_at=$2 WHERE id=$1", id, end)
			log(end, "done", nil, "", "")
			if err != nil {
				return err
			}
			if p, err = readPaper(ctx, d.Sys, "p.id=$1", id); err != nil {
				return err
			}
			if all, err = paperPeople(ctx, d.Sys, id); err != nil {
				return err
			}
			proof, e := s.paperProof(ctx, p, all)
			if e != nil {
				return e
			}
			file, e := papers.Stamp(m.File, p.Marks, soFar(all), p.t("p_no")+" "+p.Hash[:16], proof)
			if e != nil {
				return e
			}
			token = secure.Hex(32)
			if err = os.WriteFile(s.mediaPath(token), file, 0o640); err != nil {
				return err
			}
			run("UPDATE papers SET final_token=$2,final_hash=$3,size=size+$4 WHERE id=$1", id, token, papers.Hash(file), len(file))
		case "read": // the link for everybody, and who read it
			run("UPDATE papers SET open_code=$2 WHERE id=$1", id, secure.Hex(16))
			run(`WITH k AS (SELECT id,name,email,(row_number() OVER (ORDER BY id))::int AS n FROM contacts WHERE company_id=$1 AND email<>'' AND id<>$3 ORDER BY id LIMIT 7),
				x AS (INSERT INTO paper_people(company_id,paper_id,n,does,name,email,contact_id,way,status,sent_at,first_at,last_at,opens,seconds) SELECT $1,$2,n+1,'read',name,email,id,'link','seen',now()-make_interval(days=>n*2),now()-make_interval(days=>n*2),now()-make_interval(days=>n*2),1+n%2,40+n*37 FROM k RETURNING id,n,first_at,seconds)
				INSERT INTO paper_looks(company_id,paper_id,person_id,key,at,last_at,seconds,pages,got,device) SELECT $1,$2,id,md5(id::text),first_at,first_at+make_interval(secs=>seconds),seconds,jsonb_build_object('1',seconds*2/5,'2',seconds*3/5),n%3=0,CASE n%2 WHEN 0 THEN 'Chrome on Windows' ELSE 'Safari on iPhone' END FROM x`, co, id, contact)
		}
	}
	return err
}
