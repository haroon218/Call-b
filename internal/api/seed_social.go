package api

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/haroon218/call-b/internal/config"
)

// demoPicture draws a room with one piece of furniture, so that the demo has pictures of its own.
func demoPicture(n int) []byte {
	const w, h = 800, 800
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	hex := func(v uint32) color.RGBA { return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255} }
	walls := []uint32{0xe9dfd0, 0xd9dee8, 0xe8d3c8, 0xcfd4dd, 0xefe6da, 0xddd2e3}
	main := []uint32{0x3d5a8c, 0xb5583c, 0x8a5a36, 0xd9a441, 0x6b4a7d, 0x2f3e55}[n%6]
	box := func(x0, y0, x1, y1, r int, c uint32) { // a box with round corners
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				dx, dy := max(x0+r-x, x-(x1-1-r), 0), max(y0+r-y, y-(y1-1-r), 0)
				if dx*dx+dy*dy <= r*r {
					m.SetRGBA(x, y, hex(c))
				}
			}
		}
	}
	box(0, 0, w, h, 0, walls[n%6])
	box(0, 590, w, h, 0, 0xb99a78)
	box(0, 584, w, 592, 0, 0xf7f3ec)
	switch n % 4 {
	case 0: // sofa
		box(130, 380, 670, 580, 34, main)
		box(90, 440, 190, 640, 30, main)
		box(610, 440, 710, 640, 30, main)
		box(170, 500, 630, 640, 18, 0xf0e8dc)
		box(230, 430, 330, 520, 16, 0xd9a441)
		box(140, 636, 160, 680, 4, 0x5a3b22)
		box(640, 636, 660, 680, 4, 0x5a3b22)
	case 1: // floor lamp
		for y := 170; y < 330; y++ {
			d := 60 + (y-170)*45/160
			box(400-d, y, 400+d, y+1, 0, 0xf2c75c)
		}
		box(394, 330, 406, 670, 0, 0x5a3b22)
		box(330, 664, 470, 684, 9, 0x5a3b22)
		box(560, 520, 730, 670, 26, main)
	case 2: // table with a vase
		box(110, 440, 690, 472, 8, 0x8a5a36)
		box(150, 470, 176, 690, 4, 0x7a4d2d)
		box(624, 470, 650, 690, 4, 0x7a4d2d)
		box(370, 350, 430, 442, 22, main)
		for i := range 5 {
			a := (float64(i) - 2) * 0.35
			for t := range 130 {
				x, y := 400+int(math.Sin(a)*float64(t)), 352-int(math.Cos(a)*float64(t))
				box(x-2, y-2, x+3, y+3, 2, 0x6b5a45)
			}
			x, y := 400+int(math.Sin(a)*130), 352-int(math.Cos(a)*130)
			box(x-17, y-17, x+18, y+18, 17, 0xb5583c)
		}
	default: // bed
		box(120, 330, 680, 600, 26, 0x8a5a36)
		box(100, 500, 700, 670, 24, 0xf7f3ec)
		box(100, 560, 700, 680, 24, main)
		box(170, 450, 370, 530, 24, 0xffffff)
		box(430, 450, 630, 530, 24, 0xffffff)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, m, &jpeg.Options{Quality: 88})
	return b.Bytes()
}

// seedSocial fills the calendar, the published posts and the comments.
func seedSocial(co int64, user int64, ins func(string, ...any) int64, run func(string, ...any)) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	dir := cfg.MediaDir
	os.MkdirAll(dir, 0o750)
	var files []int64
	for i := range 8 {
		b := demoPicture(i)
		token := fmt.Sprintf("%064x", co*100+int64(i)+0x5e1d)
		files = append(files, ins("INSERT INTO media_files(company_id,token,name,mime,size,user_id) VALUES($1,$2,$3,'image/jpeg',$4,$5)", co, token, []string{"Blue sofa.jpg", "Brass lamp.jpg", "Oak table.jpg", "Bed.jpg", "Violet sofa.jpg", "Reading corner.jpg", "Dining room.jpg", "Bedroom.jpg"}[i], len(b), user))
		os.WriteFile(filepath.Join(dir, token), b, 0o640)
	}
	const page, insta = "(SELECT id FROM meta_accounts WHERE company_id=$1 AND external_id='3000001')", "(SELECT id FROM meta_accounts WHERE company_id=$1 AND external_id='4000001')"
	texts := []string{"Room for the whole family. The Harbor sofa, now in deep blue.", "Warm light for long evenings. #lamps #home", "Six people, one oak table. Made in our workshop in Lahore.", "Sleep well. New beds in the Gulberg showroom.", "Which colour would you choose?", "A quiet corner to read.", "Dinner at home, done right.", "Sunday starts here."}
	rnd := rand.New(rand.NewPCG(5, 8))
	now := time.Now()
	for d := 60; d >= 0; d-- {
		run("INSERT INTO social_days(company_id,account_id,day,followers) SELECT $1,"+page+",current_date-$2::int,$3::int UNION ALL SELECT $1,"+insta+",current_date-$2::int,$4::int", co, d, 8420-d*9-rnd.IntN(8), 12650-d*21-rnd.IntN(14))
	}
	for i := range 28 {
		at := now.AddDate(0, 0, -i*2-1)
		at = time.Date(at.Year(), at.Month(), at.Day(), []int{14, 6, 14, 9}[i%4], 10+rnd.IntN(40), 0, 0, time.UTC)
		on, ext, kind := page, fmt.Sprintf("3000001_9%03d", i), "post"
		n := 600 + rnd.IntN(1500)
		if i%2 == 1 {
			on, ext, n = insta, fmt.Sprintf("179%06d", i), n*2
			if i%6 == 1 {
				kind, n = "reel", n*2
			}
		}
		if at.Hour() == 14 {
			n = n * 3 / 2
		}
		run("INSERT INTO social_posts(company_id,account_id,external_id,kind,body,image,link,posted_at,likes,comments,shares,saves,reach,views) SELECT $1,"+on+",$2,$3,$4,'/m/'||token,'https://www.facebook.com/',$5,$6,$7,$8,$9,$10,$11 FROM media_files WHERE id=$12",
			co, ext, kind, texts[i%8], at, n/14+rnd.IntN(20), n/110+rnd.IntN(5), n/180, (i%2)*n/90, n, n*13/10, files[i%8])
	}
	talk := []struct {
		on, post, who, text, answer string
		ago                         int
		hidden                      bool
	}{
		{insta, "179000001", "sana.interiors", "How tall is this lamp?", "", 25, false}, {page, "3000001_9000", "Omar Sheikh", "Do you deliver to Multan?", "", 70, false}, {insta, "179000003", "hira_home", "Love the wood! Is it real oak?", "", 190, false},
		{page, "3000001_9000", "Best Offers", "Cheap copies at www.sofa-deals.example.com", "", 240, true}, {page, "3000001_9002", "Nadia Malik", "Can I get it with eight chairs?", "Hi Nadia, yes. We make the table up to 2.4 m long, with room for eight.", 1500, false}, {insta, "179000005", "ali.builds", "Price please", "Hi Ali, the price is in the shop. We sent you the link.", 1800, false}, {insta, "179000001", "mehwish.r", "Beautiful", "Thank you!", 2600, false},
	}
	for i, t := range talk {
		at := now.Add(-time.Duration(t.ago) * time.Minute)
		v := ins("INSERT INTO conversations(company_id,account_id,kind,peer_id,peer_name,status,unread,last_text,last_at,last_inbound_at,context,created_at) SELECT $1,"+t.on+",'comment',$2,$3,$4,$5,$6,$7,$7,jsonb_build_object('comment_id',$8::text,'post_id',$9::text),$7", co, fmt.Sprintf("88%04d", i), t.who, map[bool]string{true: "closed", false: "open"}[t.answer != "" || t.hidden], map[bool]int{true: 0, false: 1}[t.answer != "" || t.hidden], t.text, at, fmt.Sprintf("77%04d", i), t.post)
		m := ins("INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,media,hidden,created_at) VALUES($1,$2,'in','comment',$3,$4,jsonb_build_object('post_id',$5::text),$6,$7)", co, v, t.text, fmt.Sprintf("77%04d", i), t.post, t.hidden, at)
		if t.answer != "" {
			run("INSERT INTO messages(company_id,conversation_id,direction,kind,body,user_id,reply_to,created_at) VALUES($1,$2,'out','comment',$3,$4,$5,$6)", co, v, t.answer, user, m, at.Add(time.Duration(8+i*7)*time.Minute))
		}
	}
	run("UPDATE meta_accounts SET hide_links=true,hide_words='{scam,fake}' WHERE company_id=$1 AND channel IN ('facebook','instagram')", co)
	plan := func(days, hour int, kind, text string, file int, draft bool) {
		at := time.Date(now.Year(), now.Month(), now.Day()+days, hour, 0, 0, 0, time.UTC)
		p := ins("INSERT INTO posts(company_id,kind,body,files,draft,publish_at,user_id) VALUES($1,$2,$3,$4,$5,$6,$7)", co, kind, text, []int64{files[file]}, draft, at, user)
		run("INSERT INTO post_targets(company_id,post_id,account_id,next_at) SELECT $1,$2,x,$3 FROM (VALUES("+page+"),("+insta+")) y(x)", co, p, at)
	}
	plan(1, 14, "post", "New year, new corner. Lamps from the workshop, made by hand.", 1, false)
	plan(3, 6, "story", "", 4, false)
	plan(4, 14, "post", "Six people, one oak table. Order until Friday for delivery next week.", 2, false)
	plan(6, 9, "post", "Showroom open on Sunday. Ask for text from Bilal.", 6, true)
}
