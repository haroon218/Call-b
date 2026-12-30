package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/haroon218/call-b/internal/webpush"
)

// Notifications in the browser. They reach visitors who never told their name, so a person here is a browser, joined with a contact as soon as we know who it is.

//go:embed push.js
var pushWorker string

//go:embed push.html
var pushFile string

var pushPage = template.Must(template.New("push").Parse(pushFile))

type pushAsk struct {
	Title  string `json:"title,omitempty"`
	Text   string `json:"text,omitempty"`
	Button string `json:"button,omitempty"`
	Done   string `json:"done,omitempty"`
	Closed string `json:"closed,omitempty"` // when the browser refuses
}

type pushAuto struct {
	On    bool   `json:"on"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
	URL   string `json:"url,omitempty"`
}

type pushSetup struct {
	Public  string `json:"-"`
	enc     string
	Ask     pushAsk  `json:"ask"`
	Welcome pushAuto `json:"welcome"`
	Cart    pushAuto `json:"cart"`
}

// pushOf reads the settings of a company. The keys are made the first time somebody needs them, and stay: browsers know a sender by them.
func (s *Server) pushOf(ctx context.Context, company int64) (*pushSetup, error) {
	u := &pushSetup{}
	read := func() error {
		return s.DB.Sys.QueryRow(ctx, "SELECT public_key,private_enc,ask,welcome,cart FROM push_setup WHERE company_id=$1", company).Scan(&u.Public, &u.enc, &u.Ask, &u.Welcome, &u.Cart)
	}
	err := read()
	if !db.NotFound(err) {
		return u, err
	}
	pub, priv, err := webpush.NewKeys()
	if err != nil {
		return nil, err
	}
	if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO push_setup(company_id,public_key,private_enc) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", company, pub, s.Box.Seal(priv)); err != nil {
		return nil, err
	}
	return u, read()
}

func pushResources() {
	define(&Resource{Name: "push_people", Module: smsMod, Label: "Subscribers", One: "subscriber", Table: "push_people", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, Search: []string{"browser", "page"}, Order: "t.last_at DESC,t.id DESC", Where: "t.user_id IS NULL", Empty: "Nobody allowed notifications yet. Ask with a pop-up on your website.",
		Extra: "(SELECT count(*) FROM pushes x WHERE x.people_id=t.id AND x.sent_at IS NOT NULL) AS got,(SELECT count(*) FROM pushes x WHERE x.people_id=t.id AND x.clicked_at IS NOT NULL) AS clicked",
		Fields: []Field{f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("status", "State", "enum").E("on", "off", "gone").RO().L(), f("browser", "Browser", "text").RO().L(), f("device", "Device", "enum").E("phone", "tablet", "computer").RO().L(), f("site_id", "Website", "ref").To("sites").RO().L(), f("page", "Allowed on", "text").RO(), f("lang", "Language", "text").RO(),
			f("own", "In the name of the website", "bool").RO(), f("created_at", "Since", "ts").RO().L(), f("last_at", "Last reached", "ts").RO().L(), f("ended_at", "Ended", "ts").RO()}})
	define(&Resource{Name: "pushes", Module: smsMod, Label: "Notifications", One: "notification", Table: "pushes", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, NoDelete: true, Search: []string{"title", "text"}, Order: "t.id DESC", Empty: "No notification was sent yet.",
		Fields: []Field{f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("title", "Title", "text").RO().L(), f("text", "Text", "text").RO(), f("source", "Comes from", "enum").E("campaign", "automation", "series", "welcome", "cart", "test", "api").RO().L(), f("status", "State", "enum").E("pending", "sent", "shown", "failed").RO().L(),
			f("created_at", "Written", "ts").RO().L(), f("sent_at", "Sent", "ts").RO(), f("shown_at", "Shown", "ts").RO(), f("clicked_at", "Clicked", "ts").RO().L(), f("error", "Problem", "text").RO().L(), f("url", "Leads to", "text").RO(), f("browser", "Browser", "text").X("(SELECT p.browser||' on a '||p.device FROM push_people p WHERE p.id=t.people_id)").RO()}})
}

// ── writing one ──

type outPush struct {
	Company, Sub, Contact, Person int64
	Source                        string
	Title, Text, URL, Image       string
	Stay                          bool
	Topic                         string // a newer one replaces the older one with the same word
	Hours                         int    // afterwards it is not worth showing any more
}

var errNoPush = errors.New("this contact gets no notifications")

// sendPush puts a notification into the queue. A person with several browsers gets it once, where they were last.
func (s *Server) sendPush(ctx context.Context, m outPush) (id int64, err error) {
	m.Title, m.Text = strings.TrimSpace(clean(m.Title)), strings.TrimSpace(clean(m.Text))
	if m.Title == "" || utf8.RuneCountInString(m.Title) > 120 || utf8.RuneCountInString(m.Text) > 500 {
		return 0, badField("title", "Write a title of at most 120 characters and a text of at most 500.")
	}
	if m.URL != "" && !httpAddr.MatchString(m.URL) || len(m.URL) > 1500 {
		return 0, badField("url", "The address starts with https://")
	}
	if m.Image != "" && !strings.HasPrefix(m.Image, "/m/") && !httpAddr.MatchString(m.Image) || len(m.Image) > 1000 {
		return 0, badField("image", "The address of the picture starts with https://")
	}
	if m.Hours <= 0 {
		m.Hours = 24
	}
	var on bool
	if err = s.DB.Sys.QueryRow(ctx, "SELECT 'outreach'=ANY(modules) FROM companies WHERE id=$1 AND status<>'suspended'", m.Company).Scan(&on); err != nil {
		return 0, err
	} else if !on {
		return 0, errors.New("notifications are not part of the plan")
	}
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO pushes(company_id,people_id,contact_id,person_id,source,code,title,text,url,image,stay,topic,until)
		SELECT $1,p.id,p.contact_id,nullif($4::bigint,0),$5,$6,$7,$8,$9,$10,$11,$12,now()+make_interval(hours=>$13) FROM push_people p WHERE p.company_id=$1 AND p.status='on' AND (p.id=$2 OR $3::bigint<>0 AND p.contact_id=$3 AND p.user_id IS NULL) ORDER BY p.id=$2 DESC,p.last_at DESC,p.id DESC LIMIT 1 RETURNING id`,
		m.Company, m.Sub, m.Contact, m.Person, m.Source, secure.Token(12), m.Title, m.Text, m.URL, m.Image, m.Stay, m.Topic, min(m.Hours, 24*28)).Scan(&id)
	if db.NotFound(err) {
		return 0, errNoPush
	}
	if err == nil {
		select {
		case s.pushWake <- struct{}{}:
		default:
		}
	}
	return
}

// ── sending ──

type waitingPush struct {
	ID, Company, Sub               int64
	Contact, Person                *int64
	Source, Code, Title, Text, URL string
	Image, Topic                   string
	Stay                           bool
	Until                          time.Time
	Tries                          int
	Endpoint, Key, Auth, Lang      string
	Site                           *string
}

func (s *Server) browserTick(ctx context.Context) {
	for range 10 { // a large campaign goes on at once
		rows, err := s.DB.Sys.Query(ctx, `WITH d AS (UPDATE pushes SET tries=tries+1,next_at=now()+interval '5 minutes' WHERE id=ANY(ARRAY(SELECT x.id FROM pushes x JOIN companies c ON c.id=x.company_id AND c.status<>'suspended' WHERE x.status='pending' AND x.next_at<=now() ORDER BY x.source='campaign',x.id LIMIT 200 FOR UPDATE OF x SKIP LOCKED)) RETURNING *)
			SELECT d.id,d.company_id,coalesce(d.people_id,0),d.contact_id,d.person_id,d.source,d.code,d.title,d.text,d.url,d.image,d.topic,d.stay,d.until,d.tries,coalesce(p.endpoint,''),coalesce(p.p256dh,''),coalesce(p.auth,''),coalesce(p.lang,''),t.public_id FROM d LEFT JOIN push_people p ON p.id=d.people_id AND p.status='on' LEFT JOIN sites t ON t.id=p.site_id`)
		if err != nil {
			slog.Error("push", "err", err)
			return
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[waitingPush])
		if err != nil {
			slog.Error("push", "err", err)
			return
		}
		sem, setups := make(chan struct{}, 16), map[int64]*pushSetup{}
		for _, m := range list {
			u := setups[m.Company]
			if u == nil {
				if u, err = s.pushOf(ctx, m.Company); err == nil {
					u.enc, err = s.Box.Open(u.enc)
				}
				if err != nil {
					slog.Error("push", "company", m.Company, "err", err)
					continue
				}
				setups[m.Company] = u
			}
			sem <- struct{}{}
			go func() { defer safe.Catch(); defer func() { <-sem }(); s.onePush(ctx, &m, u) }()
		}
		for range cap(sem) {
			sem <- struct{}{}
		}
		for c := range setups {
			s.changed("pushes", c)
			s.changed("outreach", c)
		}
		if len(list) < 200 {
			return
		}
	}
}

var pushHosts = []string{"fcm.googleapis.com", "push.services.mozilla.com", "notify.windows.com", "push.apple.com"}

// pushService gives the sender of an address, if it belongs to a maker of browsers. Browsers tell us the address, so any other one could be a trap.
func (s *Server) pushService(endpoint string) (string, bool) {
	u, err := url.Parse(endpoint)
	if err != nil || len(endpoint) > 1000 || u.User != nil {
		return "", false
	}
	if t, _ := url.Parse(s.Cfg.NetTestHost); t != nil && t.Host != "" && u.Host == t.Host {
		return u.Scheme + "://" + u.Host, true
	}
	h := strings.ToLower(u.Hostname())
	return "https://" + u.Host, u.Scheme == "https" && u.Port() == "" && slices.ContainsFunc(pushHosts, func(k string) bool { return h == k || strings.HasSuffix(h, "."+k) })
}

// pushOut seals a message for one browser and brings it to the service of its maker. Code 0: it did not answer.
func (s *Server) pushOut(ctx context.Context, u *pushSetup, service, endpoint, key, auth, topic, urgency string, left time.Duration, raw []byte) (code, wait int, err error) {
	body, err := webpush.Seal(raw, key, auth)
	if err != nil {
		return
	}
	sign, err := webpush.Sign(service, s.Cfg.PublicURL, u.Public, u.enc, time.Now())
	if err != nil {
		return
	}
	r, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, 0, errors.New("the address of the browser is not valid")
	}
	r.Header.Set("Authorization", sign)
	r.Header.Set("Content-Encoding", "aes128gcm")
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set("TTL", strconv.Itoa(int(left.Seconds())))
	r.Header.Set("Urgency", urgency)
	if topic != "" {
		h := sha256.Sum256([]byte(topic))
		r.Header.Set("Topic", base64.RawURLEncoding.EncodeToString(h[:18]))
	}
	res, e := s.Out.HTTP(20 * time.Second).Do(r)
	if e == nil {
		io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		res.Body.Close()
		code, wait = res.StatusCode, int(atoi(res.Header.Get("Retry-After")))
	}
	return
}

func (s *Server) onePush(ctx context.Context, m *waitingPush, u *pushSetup) {
	fail := func(why string) {
		s.DB.Sys.Exec(ctx, "UPDATE pushes SET status='failed',error=$2 WHERE id=$1", m.ID, why)
		if m.Person != nil {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='failed',error=$2 WHERE id=$1", *m.Person, why)
		}
	}
	gone := func() { // another browser of the same person takes over
		s.DB.Sys.Exec(ctx, "UPDATE push_people SET status='gone',ended_at=now() WHERE id=$1 AND status='on'", m.Sub)
		s.changed("push_people", m.Company)
		if m.Contact != nil {
			t, err := s.DB.Sys.Exec(ctx, "UPDATE pushes SET people_id=p.id,next_at=now(),tries=0 FROM (SELECT id FROM push_people WHERE contact_id=$2 AND status='on' AND user_id IS NULL ORDER BY last_at DESC LIMIT 1) p WHERE pushes.id=$1", m.ID, *m.Contact)
			if err == nil && t.RowsAffected() > 0 {
				return
			}
		}
		fail("This browser takes no notifications any more.")
	}
	if m.Endpoint == "" {
		gone()
		return
	}
	left := time.Until(m.Until)
	if left <= 0 {
		fail("It was too late to show it.")
		return
	}
	service, ok := s.pushService(m.Endpoint)
	if !ok {
		gone()
		return
	}
	b := s.brand(ctx, m.Company)
	x := M{"title": m.Title, "body": m.Text, "c": m.Code, "stay": m.Stay, "lang": m.Lang}
	if icon := first(b.Icon, b.Logo); icon != "" {
		x["icon"] = s.site(m.Company) + icon
	}
	if m.Image != "" {
		x["image"] = m.Image
		if strings.HasPrefix(m.Image, "/") {
			x["image"] = s.site(m.Company) + m.Image
		}
	}
	if m.Topic != "" {
		x["tag"] = m.Topic
	}
	raw, _ := json.Marshal(x)
	code, wait, err := s.pushOut(ctx, u, service, m.Endpoint, m.Key, m.Auth, m.Topic, "normal", left, raw)
	if err != nil {
		fail(asText(err))
		return
	}
	switch {
	case code >= 200 && code < 300:
		s.DB.Sys.Exec(ctx, "UPDATE pushes SET status=CASE WHEN status='pending' THEN 'sent' ELSE status END,sent_at=now(),error='' WHERE id=$1", m.ID)
		s.DB.Sys.Exec(ctx, "UPDATE push_people SET fails=0 WHERE id=$1", m.Sub)
		if m.Person != nil {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status=CASE WHEN status='working' THEN 'sent' ELSE status END,sent_at=coalesce(sent_at,now()),error='' WHERE id=$1", *m.Person)
		}
	case code == 404 || code == 410:
		gone()
	case (code == 0 || code == 408 || code == 429 || code >= 500) && m.Tries < 6:
		s.DB.Sys.Exec(ctx, "UPDATE pushes SET error=$2,next_at=now()+make_interval(secs=>$3) WHERE id=$1", m.ID, "The service of the browser does not answer now. We try again.", min(max(wait, m.Tries*m.Tries*20), 6*3600))
	default:
		slog.Warn("push", "company", m.Company, "service", service, "code", code)
		if code == 401 || code == 403 { // allowed for other keys: it can never work
			s.DB.Sys.Exec(ctx, "UPDATE push_people SET fails=fails+1,status=CASE WHEN fails>=2 THEN 'gone' ELSE status END,ended_at=CASE WHEN fails>=2 THEN now() END WHERE id=$1", m.Sub)
		}
		fail(fmt.Sprintf("The service of the browser refused it (%d).", code))
	}
}

// ── campaigns ──

// pushWho is the list of browsers for a campaign, one for each person. $1 is the company, and the condition on contacts begins at the number after it.
func (o *outreach) pushWho(where string) string {
	anon := "false"
	if o.Everyone && o.Again == nil {
		anon = "true"
		if o.Topic != nil { // who never chose a topic that must be chosen does not get it
			anon = fmt.Sprintf("NOT coalesce((SELECT chosen_only FROM topics WHERE id=%d),false)", *o.Topic)
		}
		if o.Quiet > 0 {
			anon += fmt.Sprintf(" AND NOT EXISTS (SELECT 1 FROM pushes y WHERE y.people_id=p.id AND y.source='campaign' AND y.created_at>now()-interval '%d days')", o.Quiet)
		}
		if !o.Past && o.Kind == "campaign" {
			anon += " AND may_push(p.company_id,p.id)"
		}
	}
	return `SELECT DISTINCT ON (coalesce(p.contact_id,-p.id)) p.id,p.contact_id,coalesce(nullif(k.name,''),'Visitor, '||p.browser||' on a '||p.device) AS name FROM push_people p LEFT JOIN contacts k ON k.id=p.contact_id WHERE p.company_id=$1 AND ` + o.pushOn() + ` AND (k.id IS NOT NULL AND ` + where + ` OR p.contact_id IS NULL AND ` + anon + `) ORDER BY coalesce(p.contact_id,-p.id),p.last_at DESC,p.id DESC`
}

func (o *outreach) pushOn() string {
	q := "p.status='on' AND p.user_id IS NULL"
	if o.C.Site != 0 {
		q += " AND p.site_id=" + itoa(o.C.Site)
	}
	return q
}

func (s *Server) pushFill(ctx context.Context, tx pgx.Tx, o *outreach, turn string) (int64, error) {
	rules := o.quiet() + o.calm() + o.wanted()
	where, args, err := o.who(ctx, tx, 5)
	if err != nil {
		return 0, err
	}
	if where = "(" + where + ")" + rules; o.Hold > 0 && o.Kind == "campaign" {
		w, held, err := o.who(ctx, tx, 4)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO mkt_held(company_id,kind,ref,contact_id) SELECT $1,'campaign',$2::bigint,k.id FROM contacts k WHERE k.company_id=$1 AND EXISTS (SELECT 1 FROM push_people p WHERE p.contact_id=k.id AND "+o.pushOn()+") AND ("+w+")"+rules+" AND in_share(k.id,'campaign'||$2::bigint,$3::int) ON CONFLICT DO NOTHING", append([]any{o.Company, o.ID, o.Hold}, held...)...); err != nil {
			return 0, err
		}
		where += " AND NOT EXISTS (SELECT 1 FROM mkt_held h WHERE h.kind='campaign' AND h.ref=" + itoa(o.ID) + " AND h.contact_id=k.id)"
	}
	t, err := tx.Exec(ctx, `INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,name,variant) SELECT $1,$2,contact_id,$3,id::text,name,CASE WHEN $4::int=0 THEN '' WHEN n*100<=$4*total THEN CASE WHEN n%2=1 THEN 'a' ELSE 'b' END ELSE '' END
		FROM (SELECT x.*,row_number() OVER (ORDER BY md5(x.id::text||($2::bigint)::text)) AS n,count(*) OVER () AS total FROM (`+o.pushWho(where)+`) x) z ON CONFLICT DO NOTHING`, append([]any{o.Company, o.ID, turn, o.Share}, args...)...)
	if err == nil && o.Share == 0 {
		err = o.hours(ctx, tx)
	}
	return t.RowsAffected(), err
}

// pushReach tells how many people a campaign would reach, and why others do not get it.
func (s *Server) pushReach(ctx context.Context, tx pgx.Tx, o *outreach) (M, error) {
	where, args, err := o.who(ctx, tx, 2)
	if err != nil {
		return nil, err
	}
	where = "(" + where + ")"
	args = append([]any{o.Company}, args...)
	var people, able, unknown, none, unwanted, enough, held int
	rules := o.quiet() + o.calm() + o.wanted()
	if err = tx.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE contact_id IS NULL) FROM ("+o.pushWho(where+rules)+") x", args...).Scan(&able, &unknown); err != nil {
		return nil, err
	}
	const has = "EXISTS (SELECT 1 FROM push_people p WHERE p.contact_id=k.id AND "
	on := has + o.pushOn() + ")"
	if err = tx.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE NOT "+on+"),count(*) FILTER (WHERE "+on+" AND NOT (true"+o.wanted()+") AND NOT held_back(k.company_id,k.id)),count(*) FILTER (WHERE "+on+" AND NOT may_touch(k.company_id,k.id)),count(*) FILTER (WHERE "+on+" AND held_back(k.company_id,k.id)) FROM contacts k WHERE k.company_id=$1 AND "+where, args...).Scan(&people, &none, &unwanted, &enough, &held); err != nil {
		return nil, err
	}
	out := M{"people": people + unknown, "reach": able, "unknown": unknown, "no_address": none, "unwanted": unwanted}
	if o.Kind == "campaign" {
		out["held"] = held
		if !o.Past {
			out["enough"], out["asleep"] = enough, 0
		}
	}
	return out, nil
}

// pushSend sends a campaign to one person.
func (s *Server) pushSend(ctx context.Context, o *outreach, p *outPerson, v map[string]string, contact int64) error {
	title, text := o.C.Subject, o.C.Text
	if p.Variant == "b" {
		title, text = first(o.C.SubjectB, title), first(o.C.TextB, text)
	}
	m := outPush{Company: o.Company, Sub: atoi(p.Address), Contact: contact, Person: p.ID, Source: "campaign", Title: cutRunes(flow.Fill(title, v), 120), Text: cutRunes(flow.Fill(text, v), 500), URL: strings.TrimSpace(flow.Fill(o.C.URL, v)), Image: o.C.Image, Stay: o.C.Stay, Hours: o.C.Hours}
	if strings.HasPrefix(p.Turn, "test") {
		m.Source, m.Contact = "test", 0
	}
	_, err := s.sendPush(ctx, m)
	if errors.Is(err, errNoPush) {
		err = errors.New("This browser takes no notifications any more.")
	}
	return err
}

// ── by themselves ──

// pushCarts reminds of a left cart, also people whose name nobody knows.
func (s *Server) pushCarts(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `WITH d AS (SELECT c.id,(SELECT p.id FROM push_people p LEFT JOIN contacts k ON k.id=p.contact_id WHERE p.company_id=c.company_id AND p.status='on' AND p.user_id IS NULL AND (p.visitor_id=c.visitor_id OR p.contact_id=c.contact_id) AND (k.id IS NULL OR wants(k,'push',NULL)) ORDER BY p.last_at DESC LIMIT 1) AS sub
			FROM carts c JOIN push_setup u ON u.company_id=c.company_id AND u.cart->>'on'='true' JOIN companies m ON m.id=c.company_id AND m.status<>'suspended' WHERE c.status='left' AND c.pieces>0 AND c.push_at IS NULL AND c.left_at>now()-interval '1 day' ORDER BY c.id LIMIT 200)
		UPDATE carts c SET push_at=now() FROM d,sites t WHERE c.id=d.id AND d.sub IS NOT NULL AND t.id=c.site_id
		RETURNING c.id,c.company_id,d.sub,coalesce((SELECT name FROM contacts WHERE id=c.contact_id),''),c.currency,coalesce(nullif(c.url,''),'https://'||ltrim(t.domains[1],'*.')||'/'),c.total::float8,c.items`)
	if err != nil {
		slog.Error("push carts", "err", err)
		return
	}
	type left struct {
		id, company, sub    int64
		name, currency, url string
		total               float64
		items               []siteItem
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x left, err error) {
		err = r.Scan(&x.id, &x.company, &x.sub, &x.name, &x.currency, &x.url, &x.total, &x.items)
		return
	})
	if err != nil {
		slog.Error("push carts", "err", err)
		return
	}
	for _, c := range list {
		u, err := s.pushOf(ctx, c.company)
		if err != nil {
			slog.Error("push carts", "err", err)
			continue
		}
		names, img := []string{}, ""
		for _, i := range c.items {
			names = append(names, i.Name)
			img = first(img, i.Img)
		}
		if !strings.HasPrefix(img, "https://") {
			img = ""
		}
		v := map[string]string{"products": strings.Join(names, ", "), "product": names[0], "total": strconv.FormatFloat(c.total, 'f', -1, 64), "currency": c.currency, "name": c.name, "first_name": firstName(c.name)}
		if _, err = s.sendPush(ctx, outPush{Company: c.company, Sub: c.sub, Source: "cart", Title: cutRunes(flow.Fill(first(u.Cart.Title, pushCartTitle), v), 120), Text: cutRunes(flow.Fill(first(u.Cart.Text, pushCartText), v), 500), URL: c.url, Image: img, Topic: "cart", Hours: 12}); err != nil && !errors.Is(err, errNoPush) {
			slog.Error("push carts", "err", err)
		}
	}
}

const (
	pushCartTitle = "Your cart is still here"
	pushCartText  = "{{products}}"
	pushHello     = "Thank you!"
	pushHelloText = "From now on you hear from us here."
)

// ── what browsers ask ──

type pushSub struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
	Visitor string `json:"v"`
	Page    string `json:"p"`
	Own     bool   `json:"own"`
	Team    string `json:"team"`
	Code    string `json:"c"`
	Old     string `json:"old"`
	Lang    string `json:"l"`
	Box     int64  `json:"box"`
	Version int    `json:"n"`
}

// pushFrom reads what a browser sends, and refuses pages that are not on the list of the website.
func (s *Server) pushFrom(w http.ResponseWriter, r *http.Request) (*site, *pushSub, error) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "no-store")
	x, err := s.siteOf(r.Context(), r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, notFound()
	} else if err != nil {
		return nil, nil, err
	}
	in := &pushSub{}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil || json.Unmarshal(raw, in) != nil {
		return nil, nil, bad("This could not be read.")
	}
	from, _ := url.Parse(r.Header.Get("Origin"))
	ours, _ := url.Parse(s.site(x.Company))
	base, _ := url.Parse(s.Cfg.PublicURL)
	if from == nil || from.Host == "" || !x.owns(from.Host) && from.Host != ours.Host && from.Host != base.Host {
		return nil, nil, &Err{403, "wrong_site", "This address is not on the list of the website.", ""}
	}
	return x, in, nil
}

func (s *Server) teamKey(user int64) string {
	return itoa(user) + "-" + secure.HMACHex(string(s.Box.Derive("push-team")), []byte(itoa(user)))[:32]
}

func (s *Server) pushJoin(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	x, in, err := s.pushFrom(w, r)
	if err != nil {
		return err
	}
	if !s.limits.ok("push:"+s.ip(r), 20, time.Minute) {
		return &Err{429, "slow_down", "Too many tries. Wait a minute.", ""}
	}
	if _, ok := s.pushService(in.Endpoint); !ok || webpush.Check(in.Keys.P256dh, in.Keys.Auth) != nil {
		return bad("This browser gave no valid address for notifications.")
	}
	var visitor, contact, user *int64
	if visitorKey.MatchString(in.Visitor) {
		if err = s.DB.Sys.QueryRow(ctx, "SELECT id,contact_id FROM visitors WHERE site_id=$1 AND key=$2", x.ID, in.Visitor).Scan(&visitor, &contact); err != nil && !db.NotFound(err) {
			return err
		}
	}
	if in.Team != "" {
		n := atoi(strings.SplitN(in.Team, "-", 2)[0])
		var ok bool
		if in.Team != s.teamKey(n) || s.DB.Sys.QueryRow(ctx, "SELECT true FROM users WHERE id=$1 AND company_id=$2", n, x.Company).Scan(&ok) != nil {
			return forbidden()
		}
		user, visitor, contact = &n, nil, nil
	}
	device, browser := deviceOf(r.UserAgent(), 0)
	var id int64
	var fresh bool
	code := secure.Token(18)
	// A browser of the team stays one, and somebody who was gone or left can come back.
	if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO push_people(company_id,site_id,visitor_id,contact_id,user_id,code,endpoint,p256dh,auth,own,page,device,browser,lang) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT(company_id,endpoint) DO UPDATE SET site_id=$2,visitor_id=coalesce($3,push_people.visitor_id),contact_id=CASE WHEN $3::bigint IS NULL THEN push_people.contact_id ELSE $4 END,user_id=coalesce($5,push_people.user_id),p256dh=$8,auth=$9,own=$10,status='on',ended_at=NULL,fails=0,last_at=now()
		RETURNING id,code,xmax=0`, x.Company, x.ID, visitor, contact, user, code, in.Endpoint, in.Keys.P256dh, in.Keys.Auth, in.Own, cutRunes(clean(in.Page), 300), device, browser, cutRunes(clean(in.Lang), 20)).Scan(&id, &code, &fresh); err != nil {
		return err
	}
	if fresh && user == nil {
		s.Emit(x.Company, "site.notifications_on", M{"contact_id": contact, "site": x.Name, "page": cutRunes(clean(in.Page), 300), "browser": browser, "device": device})
		if u, err := s.pushOf(ctx, x.Company); err == nil && u.Welcome.On {
			to := u.Welcome.URL
			if to == "" && len(x.Domains) > 0 {
				to = "https://" + strings.TrimPrefix(x.Domains[0], "*.") + "/"
			}
			if _, err := s.sendPush(ctx, outPush{Company: x.Company, Sub: id, Source: "welcome", Title: first(u.Welcome.Title, pushHello), Text: first(u.Welcome.Text, pushHelloText), URL: to, Hours: 1}); err != nil {
				slog.Error("push welcome", "err", err)
			}
		}
	}
	s.changed("push_people", x.Company)
	writeJSON(w, 200, M{"code": code})
	return nil
}

// pushTell takes what happens later: it was shown, somebody else uses the browser now, the address changed, or enough of it.
func (s *Server) pushTell(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	x, in, err := s.pushFrom(w, r)
	if err != nil {
		return err
	}
	if !s.limits.ok("pushtell:"+s.ip(r), 240, time.Minute) {
		w.WriteHeader(204)
		return nil
	}
	switch r.PathValue("act") {
	case "shown":
		var person, sub *int64
		if s.DB.Sys.QueryRow(ctx, "UPDATE pushes SET status='shown',shown_at=now() WHERE code=$1 AND company_id=$2 AND shown_at IS NULL RETURNING person_id,people_id", in.Code, x.Company).Scan(&person, &sub) == nil {
			s.DB.Sys.Exec(ctx, "UPDATE push_people SET last_at=now() WHERE id=$1", sub)
			if person != nil {
				s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='delivered' WHERE id=$1 AND status IN ('working','sent')", *person)
			}
		}
	case "who":
		if visitorKey.MatchString(in.Visitor) {
			_, err = s.DB.Sys.Exec(ctx, "UPDATE push_people p SET visitor_id=v.id,contact_id=v.contact_id,last_at=now() FROM visitors v WHERE v.site_id=$1 AND v.key=$2 AND p.code=$3 AND p.company_id=$4 AND p.user_id IS NULL", x.ID, in.Visitor, in.Code, x.Company)
		}
	case "moved":
		if _, ok := s.pushService(in.Endpoint); !ok || webpush.Check(in.Keys.P256dh, in.Keys.Auth) != nil || in.Old == "" {
			return bad("This could not be read.")
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE push_people SET endpoint=$3,p256dh=$4,auth=$5,status=CASE WHEN status='gone' THEN 'on' ELSE status END,last_at=now() WHERE company_id=$1 AND endpoint=$2 AND NOT EXISTS (SELECT 1 FROM push_people y WHERE y.company_id=$1 AND y.endpoint=$3)", x.Company, in.Old, in.Endpoint, in.Keys.P256dh, in.Keys.Auth)
	case "off":
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE push_people SET status='off',ended_at=now() WHERE code=$1 AND company_id=$2 AND status='on'", in.Code, x.Company); err == nil {
			s.changed("push_people", x.Company)
		}
	default:
		return notFound()
	}
	if err == nil {
		w.WriteHeader(204)
	}
	return err
}

// pushClick counts and leads on.
func (s *Server) pushClick(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var id, company int64
	var person, contact, sub *int64
	var to, code, name, source, domain string
	var before bool
	if s.DB.Sys.QueryRow(ctx, `SELECT x.id,x.company_id,x.person_id,x.contact_id,x.people_id,x.url,x.clicked_at IS NOT NULL,x.source,coalesce(o.code,''),coalesce(k.name,''),coalesce(ltrim(t.domains[1],'*.'),'') FROM pushes x JOIN sites t ON t.public_id=$2 AND t.company_id=x.company_id LEFT JOIN outreach_people o ON o.id=x.person_id LEFT JOIN contacts k ON k.id=x.contact_id WHERE x.code=$1`, r.PathValue("code"), r.PathValue("public")).
		Scan(&id, &company, &person, &contact, &sub, &to, &before, &source, &code, &name, &domain) != nil {
		http.Error(w, "This link does not exist.", 404)
		return nil
	}
	if to == "" {
		to = "https://" + domain + "/"
	}
	if r.Method == http.MethodGet && !before {
		s.DB.Sys.Exec(ctx, "UPDATE pushes SET status='shown',shown_at=coalesce(shown_at,now()),clicked_at=now() WHERE id=$1", id)
		s.DB.Sys.Exec(ctx, "UPDATE push_people SET last_at=now() WHERE id=$1", sub)
		if person != nil {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET clicked_at=coalesce(clicked_at,now()),opened_at=coalesce(opened_at,now()),status=CASE WHEN status IN ('working','sent') THEN 'delivered' ELSE status END WHERE id=$1", *person)
		}
		s.Emit(company, "link.clicked", M{"contact_id": contact, "name": name, "url": to})
		s.changed("pushes", company)
	}
	if code != "" {
		to = s.siteLink(ctx, company, to, code)
	} else if u, err := url.Parse(to); err == nil && strings.EqualFold(u.Hostname(), strings.Split(domain, ":")[0]) && u.Query().Get("utm_source") == "" {
		q := u.Query()
		q.Set("utm_source", "push")
		q.Set("utm_medium", "push")
		q.Set("utm_campaign", source)
		u.RawQuery = q.Encode()
		to = u.String()
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, to, http.StatusFound)
	return nil
}

// pushScript is the small program that stays in the browser and shows what comes.
func (s *Server) pushScript(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	x, err := s.siteOf(r.Context(), r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	u, err := s.pushOf(r.Context(), x.Company)
	if err != nil {
		return err
	}
	j, _ := json.Marshal(M{"url": s.site(x.Company) + "/push/" + x.Public, "key": u.Public, "name": s.brand(r.Context(), x.Company).Customer})
	_, err = io.WriteString(w, strings.Replace(pushWorker, "__CONFIG__", string(j), 1))
	return err
}

// pushWindow asks on our own address, for websites that cannot take a file.
func (s *Server) pushWindow(w http.ResponseWriter, r *http.Request) error {
	ctx, q := r.Context(), r.URL.Query()
	x, err := s.siteOf(ctx, r.PathValue("public"))
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "This page does not exist.", 404)
		return nil
	} else if err != nil {
		return err
	}
	u, err := s.pushOf(ctx, x.Company)
	if err != nil {
		return err
	}
	b := s.brand(ctx, x.Company)
	back := "" // the page that opened the window, if it is ours or on the website
	if o, e := url.Parse(q.Get("o")); e == nil && (o.Scheme == "https" || o.Scheme == "http") {
		ours, _ := url.Parse(s.site(x.Company))
		base, _ := url.Parse(s.Cfg.PublicURL)
		if x.owns(o.Host) || o.Host == ours.Host || o.Host == base.Host {
			back = o.Scheme + "://" + o.Host
		}
	}
	v, team := "", ""
	if visitorKey.MatchString(q.Get("v")) {
		v = q.Get("v")
	}
	if len(q.Get("team")) < 80 {
		team = q.Get("team")
	}
	nonce := secure.Token(12)
	c := M{"url": "/push/" + x.Public, "key": u.Public, "v": v, "team": team, "page": cutRunes(clean(q.Get("p")), 300), "back": back, "closed": first(u.Ask.Closed, "Your browser blocks notifications for this address. You can change that beside the address of the page."), "none": "This browser cannot show notifications."}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; script-src 'nonce-"+nonce+"'; worker-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	return pushPage.Execute(w, M{"Company": b.Customer, "Look": b.page(), "Nonce": nonce, "C": c, "Title": first(u.Ask.Title, "Notifications from "+b.Customer), "Text": first(u.Ask.Text, "We tell you about offers and news. You can stop it at any time."), "Button": first(u.Ask.Button, "Allow"), "Done": first(u.Ask.Done, "Thank you. You hear from us.")})
}

// ── the panel ──

func (s *Server) pushRoutes() {
	s.public("GET /push/{public}", s.pushWindow)
	s.public("POST /push/{public}", s.pushJoin)
	s.public("POST /push/{public}/{act}", s.pushTell)
	s.public("GET /push/{public}/sw.js", s.pushScript)
	s.public("GET /push/{public}/to/{code}", s.pushClick)
	s.public("GET /w/{public}/push.js", s.pushScript)
	h := s.handle
	const see, edit = "outreach.view", "outreach.edit"
	mine := func(id *Ident) error {
		if !id.moduleOn(smsMod) {
			return forbidden()
		}
		return nil
	}
	h("GET /api/push/setup", see, func(r *http.Request, id *Ident) (any, error) {
		if err := mine(id); err != nil {
			return nil, err
		}
		u, err := s.pushOf(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		out := M{"ask": u.Ask, "welcome": u.Welcome, "cart": u.Cart, "address": s.site(id.Company), "name": s.brand(r.Context(), id.Company).Customer}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["sites"], err = db.List(r.Context(), tx, "SELECT t.id,t.name,t.public_id,t.push_file,t.domains,t.cart_minutes,t.last_event_at,(SELECT count(*) FROM push_people p WHERE p.site_id=t.id AND p.status='on' AND p.user_id IS NULL) AS people,(SELECT jsonb_build_object('id',b.id,'name',b.name,'enabled',b.enabled) FROM site_boxes b WHERE b.site_id=t.id AND (b.content->>'goal'='push' OR b.other->>'goal'='push') ORDER BY b.enabled DESC,b.id DESC LIMIT 1) AS box FROM sites t WHERE t.enabled ORDER BY t.id"); err != nil {
				return
			}
			out["count"], err = db.One(r.Context(), tx, "SELECT count(*) FILTER (WHERE status='on') AS people,count(*) FILTER (WHERE status='on' AND contact_id IS NOT NULL) AS known,count(*) FILTER (WHERE status<>'on') AS lost FROM push_people WHERE user_id IS NULL")
			return
		})
	})
	h("PUT /api/push/setup", edit, func(r *http.Request, id *Ident) (any, error) {
		if err := mine(id); err != nil {
			return nil, err
		}
		var in pushSetup
		if err := body(r, &in); err != nil {
			return nil, err
		}
		a := in.Ask
		for _, t := range []string{a.Title, a.Text, a.Button, a.Done, a.Closed} {
			if utf8.RuneCountInString(t) > 300 {
				return nil, badField("ask", "This is too long.")
			}
		}
		for k, x := range map[string]pushAuto{"welcome": in.Welcome, "cart": in.Cart} {
			if utf8.RuneCountInString(x.Title) > 120 || utf8.RuneCountInString(x.Text) > 500 {
				return nil, badField(k, "Write a title of at most 120 characters and a text of at most 500.")
			}
			if x.URL != "" && !httpAddr.MatchString(x.URL) {
				return nil, badField(k, "The address starts with https://")
			}
		}
		if _, err := s.pushOf(r.Context(), id.Company); err != nil { // the keys
			return nil, err
		}
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "UPDATE push_setup SET ask=$1,welcome=$2,cart=$3", in.Ask, in.Welcome, in.Cart)
			return err
		})
		if err == nil {
			s.audit(r, id, "update", "push_setup", 0, nil)
		}
		return nil, err
	})
	// Is our file on the website? Then notifications come in its own name.
	h("POST /api/push/sites/{id}/look", edit, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if err = mine(id); err != nil {
			return nil, err
		}
		var public string
		var domains []string
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT public_id,domains FROM sites WHERE id=$1", n).Scan(&public, &domains)
		}); db.NotFound(err) {
			return nil, notFound()
		} else if err != nil {
			return nil, err
		}
		if !s.limits.ok("pushlook:"+itoa(id.User), 20, time.Minute) {
			return nil, &Err{429, "slow_down", "Too many tries. Wait a minute.", ""}
		}
		const file = "/sy-push.js"
		i := slices.IndexFunc(domains, func(d string) bool { return !strings.HasPrefix(d, "*.") })
		if i < 0 {
			return nil, conflict("Add the full address of the website first, without a star.")
		}
		found, why := "", ""
		for _, scheme := range []string{"https", "http"} {
			if local := strings.HasPrefix(domains[i], "localhost") || strings.HasPrefix(domains[i], "127.0.0.1"); scheme == "http" && !local {
				break // browsers take such files only over https
			}
			code, b, e := s.Out.Get(r.Context(), scheme+"://"+domains[i]+file, 20<<10)
			switch {
			case e != nil:
				why = "The website did not answer."
			case code != 200:
				why = fmt.Sprintf("There is no file at %s%s (%d).", domains[i], file, code)
			case !strings.Contains(string(b), "importScripts") || !strings.Contains(string(b), "/w/"+public+"/push.js"):
				why = "There is another file at " + domains[i] + file + "."
			default:
				found, why = file, ""
			}
			if found != "" {
				break
			}
		}
		if err = s.tenant(r, id, func(tx pgx.Tx) error {
			_, err := tx.Exec(r.Context(), "UPDATE sites SET push_file=$2 WHERE id=$1", n, found)
			return err
		}); err != nil {
			return nil, err
		}
		s.siteCache.Clear()
		return M{"found": found != "", "why": why}, nil
	})
	// The window that makes the browser of a team member a place for tests.
	h("GET /api/push/here", edit, func(r *http.Request, id *Ident) (any, error) {
		if err := mine(id); err != nil {
			return nil, err
		}
		var public string
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT public_id FROM sites WHERE enabled ORDER BY id LIMIT 1").Scan(&public)
		})
		if db.NotFound(err) {
			return nil, conflict("Add your website first.")
		}
		return M{"url": s.site(id.Company) + "/push/" + public + "?team=" + s.teamKey(id.User)}, err
	})
	s.v1("POST /v1/notifications", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Contact int64  `json:"contact_id"`
			Title   string `json:"title"`
			Text    string `json:"text"`
			URL     string `json:"url"`
			Image   string `json:"image"`
			Hours   int    `json:"hours"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Contact == 0 {
			return nil, badField("contact_id", "Tell which contact gets it.")
		}
		n, err := s.sendPush(r.Context(), outPush{Company: k.Company, Contact: in.Contact, Source: "api", Title: in.Title, Text: in.Text, URL: in.URL, Image: in.Image, Hours: in.Hours})
		return M{"id": n}, outErr(err)
	})
	s.v1("GET /v1/notifications/{id}", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1One(r, k, "notification", "SELECT id,contact_id,title,text,url,status,error,created_at,sent_at,shown_at,clicked_at FROM pushes WHERE id=$1", atoi(r.PathValue("id")))
	})
}
