package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Parcels. A courier is described in the panel: how its numbers look, its public page, and the request that tells where a parcel is.
// The words of the courier get one of six meanings, so messages, reports and the AI work the same for every courier.

var parcelStates = []string{"booked", "on_way", "out", "failed", "delivered", "returned"}
var parcelSays = map[string]string{"booked": "the courier does not have it yet", "on_way": "on the way", "out": "out for delivery today", "failed": "the courier tried to deliver it, but nobody could take it", "delivered": "delivered", "returned": "on the way back to the shop"}

type parcelWord struct {
	State string   `json:"state"`
	Words []string `json:"words"`
}

type trackRecipe struct {
	Method   string       `json:"method,omitempty"`
	URL      string       `json:"url,omitempty"`
	Body     string       `json:"body,omitempty"`
	State    string       `json:"state_path,omitempty"` // several with commas, the first one that is there counts
	Words    string       `json:"words_path,omitempty"` // a sentence of the courier, when it is not the state itself
	Place    string       `json:"place_path,omitempty"`
	At       string       `json:"time_path,omitempty"`
	Expected string       `json:"expected_path,omitempty"`
	Number   string       `json:"number_path,omitempty"` // in messages that the courier sends to us
	Means    []parcelWord `json:"means,omitempty"`
	Tell     *courierTell `json:"tell,omitempty"` // how the courier hears what the customer wants
}

type courier struct {
	ID, Company int64
	Name        string
	On          bool
	Patterns    []string
	Link, Enc   string
	Every       int
	Recipe      trackRecipe
}

func (s *Server) couriers(ctx context.Context, where string, args ...any) ([]courier, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,company_id,name,enabled,patterns,link,credentials_enc,every_minutes,recipe FROM couriers WHERE "+where+" ORDER BY position,id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (c courier, err error) {
		var b []byte
		err = r.Scan(&c.ID, &c.Company, &c.Name, &c.On, &c.Patterns, &c.Link, &c.Enc, &c.Every, &b)
		json.Unmarshal(b, &c.Recipe)
		return
	})
}

var notInNumber = regexp.MustCompile(`[^A-Za-z0-9]`)

func parcelKey(n string) string { return strings.ToUpper(notInNumber.ReplaceAllString(n, "")) }

// fits says if a number looks like one of this courier: # is a digit, @ a letter, * anything.
func (c *courier) fits(key string) bool {
	return slices.ContainsFunc(c.Patterns, func(p string) bool {
		t := "^"
		for _, r := range strings.ToUpper(p) {
			switch {
			case r == '#':
				t += "[0-9]"
			case r == '@':
				t += "[A-Z]"
			case r == '*':
				t += ".*"
			case r >= '0' && r <= '9' || r >= 'A' && r <= 'Z':
				t += string(r)
			}
		}
		ok, _ := regexp.MatchString(t+"$", key)
		return ok
	})
}

// courierOf finds who carries a number. Without a fitting pattern only a single courier is a safe answer.
func courierOf(l []courier, key string) *courier {
	for i := range l {
		if l[i].fits(key) {
			return &l[i]
		}
	}
	if len(l) == 1 && len(l[0].Patterns) == 0 {
		return &l[0]
	}
	return nil
}

func (c *courier) page(number string) string {
	if c == nil || c.Link == "" {
		return ""
	}
	return flow.Fill(c.Link, map[string]string{"number": url.QueryEscape(number)})
}

// means gives the state for words of the courier. The longest fitting words win, so “not delivered” is not “delivered”.
func (r *trackRecipe) means(words string) string {
	words = plainWords(words)
	state, n := "", 0
	for _, m := range r.Means {
		for _, w := range m.Words {
			if w = plainWords(w); len(w) > 2 && len(w) > n && strings.Contains(words, w) {
				state, n = m.State, len(w)
			}
		}
	}
	return state
}

func plainWords(t string) string {
	return " " + strings.Join(strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127) }), " ") + " "
}

type sighting struct {
	State, Words, Place, Expected string
	At                            *time.Time
}

func readTime(t string) *time.Time {
	if n, err := strconv.ParseInt(t, 10, 64); err == nil && n > 1e9 {
		if n > 1e11 {
			n /= 1000
		}
		x := time.Unix(n, 0)
		return &x
	}
	for _, f := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if x, err := time.Parse(f, t); err == nil {
			return &x
		}
	}
	return nil
}

func (r *trackRecipe) read(x any) (v sighting) {
	for _, p := range strings.Split(r.State, ",") {
		if v.State = strings.TrimSpace(flow.Pick(x, strings.TrimSpace(p))); v.State != "" {
			break
		}
	}
	pick := func(p string) string {
		if p == "" {
			return ""
		}
		return cutRunes(strings.TrimSpace(flow.Pick(x, p)), 300)
	}
	v.Words, v.Place, v.Expected = first(pick(r.Words), cutRunes(v.State, 300)), pick(r.Place), pick(r.Expected)
	if t := pick(r.At); t != "" {
		v.At = readTime(t)
	}
	return
}

// see asks the courier where a number is.
func (s *Server) see(ctx context.Context, c *courier, number string) (v sighting, err error) {
	x, err := s.askWeb(ctx, "the courier", "", c.Enc, first(c.Recipe.Method, "GET"), c.Recipe.URL, c.Recipe.Body, map[string]string{"number": number})
	if err != nil {
		return v, err
	}
	if v = c.Recipe.read(x); v.State == "" {
		return v, errors.New("the answer of the courier has no state at “" + c.Recipe.State + "”")
	}
	return v, nil
}

type parcel struct {
	ID, Company                             int64
	Courier, Order, Conv, Contact           *int64
	Number, OrderNo, Name, Phone, City, URL string
	State, Words, Place, Expected           string
	Seen, Looked                            *time.Time
	Changed, Created                        time.Time
	CourierName                             string
	Told                                    []string
}

const parcelCols = "SELECT p.id,p.company_id,p.courier_id,p.order_id,p.conversation_id,p.contact_id,p.number,coalesce((SELECT coalesce(nullif(o.external_number,''),'C'||o.id) FROM chat_orders o WHERE o.id=p.order_id),p.order_number),p.name,p.phone,p.city,p.url,p.state,p.words,p.place,p.expected,p.seen_at,p.looked_at,p.changed_at,p.created_at,coalesce((SELECT c.name FROM couriers c WHERE c.id=p.courier_id),''),p.told FROM parcels p WHERE "

func (s *Server) parcelsBy(ctx context.Context, where string, args ...any) ([]parcel, error) {
	rows, err := s.DB.Sys.Query(ctx, parcelCols+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[parcel])
}

func (s *Server) parcelBy(ctx context.Context, where string, args ...any) (*parcel, error) {
	l, err := s.parcelsBy(ctx, where, args...)
	if err == nil && len(l) == 0 {
		err = notFound()
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

type parcelIn struct {
	Number   string `json:"number"`
	Courier  string `json:"courier"` // its name; empty: found by the number
	CourierN int64  `json:"courier_id"`
	Order    string `json:"order"` // C14, or the number of the shop
	Phone    string `json:"phone"`
	Name     string `json:"name"`
	City     string `json:"city"`
	URL      string `json:"url"`
	State    string `json:"state"`
	Words    string `json:"words"`
	Place    string `json:"place"`
	Expected string `json:"expected"`
	Conv     int64  `json:"conversation_id"`
	Contact  int64  `json:"contact_id"`
	orderID  int64
}

// saveParcel adds a parcel, or completes the one that is there. What it belongs to is found by the order and the phone.
func (s *Server) saveParcel(ctx context.Context, company int64, in parcelIn) (p *parcel, fresh bool, err error) {
	in.Number = cutRunes(strings.TrimSpace(in.Number), 60)
	key := parcelKey(in.Number)
	if len(key) < 4 {
		return nil, false, badField("number", "Enter the tracking number.")
	}
	if in.State != "" && !slices.Contains(parcelStates, in.State) {
		return nil, false, badField("state", "Use one of: "+strings.Join(parcelStates, ", ")+".")
	}
	l, err := s.couriers(ctx, "company_id=$1 AND enabled", company)
	if err != nil {
		return nil, false, err
	}
	var c *courier
	if in.Courier != "" || in.CourierN != 0 {
		i := slices.IndexFunc(l, func(x courier) bool {
			return x.ID == in.CourierN || in.CourierN == 0 && strings.EqualFold(x.Name, strings.TrimSpace(in.Courier))
		})
		if i < 0 {
			return nil, false, badField("courier", "There is no courier with this name. Add it under Couriers.")
		}
		c = &l[i]
	} else {
		c = courierOf(l, key)
	}
	if in.orderID == 0 && in.Order != "" {
		s.DB.Sys.QueryRow(ctx, "SELECT id FROM chat_orders WHERE company_id=$1 AND (upper($2)='C'||id OR external_number=$2 OR external_id=$2) ORDER BY id DESC LIMIT 1", company, strings.TrimPrefix(strings.TrimSpace(in.Order), "#")).Scan(&in.orderID)
	}
	if in.orderID != 0 {
		if o, e := s.chatOrderBy(ctx, "o.id=$1 AND o.company_id=$2", in.orderID, company); e == nil {
			in.Name, in.Phone, in.City = first(in.Name, o.Name), first(in.Phone, o.Phone), first(in.City, o.Data["city"])
			if o.Conv != nil && in.Conv == 0 {
				in.Conv = *o.Conv
			}
			if o.Contact != nil && in.Contact == 0 {
				in.Contact = *o.Contact
			}
		} else {
			in.orderID = 0
		}
	}
	if in.orderID == 0 && in.Order != "" { // an order that came in for a confirmation call
		var name, phone, city string
		var contact int64
		if s.DB.Sys.QueryRow(ctx, "SELECT customer_name,phone,city,coalesce(contact_id,0) FROM orders WHERE company_id=$1 AND kind='order' AND (number=$2 OR external_id=$2) ORDER BY id DESC LIMIT 1", company, strings.TrimPrefix(strings.TrimSpace(in.Order), "#")).Scan(&name, &phone, &city, &contact) == nil {
			in.Name, in.Phone, in.City = first(in.Name, name), first(in.Phone, phone), first(in.City, city)
			if in.Contact == 0 {
				in.Contact = contact
			}
		}
	}
	if in.Contact != 0 {
		var name, phone, city string
		if e := s.DB.Sys.QueryRow(ctx, "SELECT name,phone_norm,city FROM contacts WHERE id=$1 AND company_id=$2", in.Contact, company).Scan(&name, &phone, &city); e != nil {
			return nil, false, badField("contact_id", "This contact does not exist.")
		}
		in.Name, in.Phone, in.City = first(in.Name, name), first(in.Phone, phone), first(in.City, city)
	}
	if in.Conv != 0 {
		var name string
		if e := s.DB.Sys.QueryRow(ctx, "SELECT coalesce(contact_id,0),peer_name FROM conversations WHERE id=$1 AND company_id=$2", in.Conv, company).Scan(&in.Contact, &name); e != nil {
			return nil, false, badField("conversation_id", "This chat does not exist.")
		}
		in.Name = first(in.Name, name)
	}
	if in.Phone != "" {
		if in.Phone, err = s.cleanPhone(ctx, company, in.Phone); err != nil {
			return nil, false, badField("phone", "Enter the phone number with the country code.")
		}
		if in.Contact == 0 {
			s.DB.Sys.QueryRow(ctx, "SELECT id,name FROM contacts WHERE id=find_contact($1,$2)", company, in.Phone).Scan(&in.Contact, &in.Name)
		}
	}
	if u := in.URL; u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return nil, false, badField("url", "Enter a full address that starts with https://")
	}
	var cid int64
	if c != nil {
		cid = c.ID
	}
	var id int64
	err = s.DB.Sys.QueryRow(ctx, `INSERT INTO parcels AS p(company_id,courier_id,number,order_id,order_number,conversation_id,contact_id,name,phone,city,url,look_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,CASE WHEN $12 THEN now() END)
		ON CONFLICT (company_id,number_key) DO UPDATE SET courier_id=coalesce(excluded.courier_id,p.courier_id),order_id=coalesce(excluded.order_id,p.order_id),order_number=coalesce(nullif(excluded.order_number,''),p.order_number),conversation_id=coalesce(excluded.conversation_id,p.conversation_id),contact_id=coalesce(excluded.contact_id,p.contact_id),
		name=coalesce(nullif(excluded.name,''),p.name),phone=coalesce(nullif(excluded.phone,''),p.phone),city=coalesce(nullif(excluded.city,''),p.city),url=coalesce(nullif(excluded.url,''),p.url) RETURNING id,xmax=0`,
		company, null(cid), in.Number, null(in.orderID), cutRunes(in.Order, 60), null(in.Conv), null(in.Contact), cutRunes(in.Name, 120), in.Phone, cutRunes(in.City, 80), in.URL, c != nil && c.Recipe.URL != "").Scan(&id, &fresh)
	if err != nil {
		return nil, false, err
	}
	s.changed("parcels", company)
	if fresh && in.State == "" {
		wake(s.parcelWake)
	}
	if p, err = s.parcelBy(ctx, "p.id=$1", id); err != nil {
		return nil, fresh, err
	}
	if in.State != "" || in.Words != "" {
		s.moveParcel(ctx, p, sighting{State: first(in.State, p.State), Words: cutRunes(in.Words, 300), Place: cutRunes(in.Place, 300), Expected: cutRunes(in.Expected, 300)}, "")
	}
	return p, fresh, nil
}

func (s *Server) cleanPhone(ctx context.Context, company int64, phone string) (string, error) {
	n := ""
	err := s.DB.Sys.QueryRow(ctx, "SELECT country_code FROM companies WHERE id=$1", company).Scan(&n)
	if err != nil {
		return "", err
	}
	if n = NormPhone(phone, n); len(n) < 7 || len(n) > 15 {
		return "", errors.New("not a phone number")
	}
	return n, nil
}

// lookParcel asks the courier now. A word that has no meaning yet is remembered for the people who set the courier up.
func (s *Server) lookParcel(ctx context.Context, p *parcel) error {
	if p.Courier == nil {
		return errors.New("this parcel has no courier")
	}
	l, err := s.couriers(ctx, "id=$1", *p.Courier)
	if err != nil || len(l) == 0 {
		return cmp.Or[error](err, notFound())
	}
	c := &l[0]
	if c.Recipe.URL == "" || !c.On {
		return errors.New("this courier only has a public page")
	}
	// Less often when it takes long, more often on the day of the delivery. Nothing is asked for ever.
	s.DB.Sys.Exec(ctx, `UPDATE parcels SET looked_at=now(),looks=looks+1,look_at=CASE WHEN created_at<now()-interval '45 days' OR state IN ('delivered','returned') THEN NULL ELSE now()+make_interval(mins=>CASE WHEN state='out' THEN least($2,30) WHEN changed_at<now()-interval '7 days' THEN least($2*4,720) ELSE $2 END) END WHERE id=$1`, p.ID, c.Every)
	v, err := s.see(ctx, c, p.Number)
	if err != nil {
		var w *webErr
		text := asText(err)
		if errors.As(err, &w) && w.code == 404 { // the courier has not scanned it yet: a matter of this parcel, not of the connection
			s.DB.Sys.Exec(ctx, "UPDATE parcels SET problem='The courier does not know this number yet.' WHERE id=$1", p.ID)
			return err
		}
		s.DB.Sys.Exec(ctx, "UPDATE couriers SET last_error=$2,last_at=now() WHERE id=$1", c.ID, text)
		return err
	}
	s.DB.Sys.Exec(ctx, "UPDATE couriers SET last_error='',last_at=now() WHERE id=$1 AND (last_error<>'' OR last_at IS NULL OR last_at<now()-interval '5 minutes')", c.ID)
	s.seen(ctx, c, p, v)
	return nil
}

func (s *Server) seen(ctx context.Context, c *courier, p *parcel, v sighting) {
	word := v.State
	if v.State = c.Recipe.means(word); v.State == "" {
		v.State = c.Recipe.means(v.Words)
	}
	if v.State == "" {
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE couriers SET unknown=unknown||$2::text WHERE id=$1 AND NOT $2=ANY(unknown) AND cardinality(unknown)<50", c.ID, cutRunes(word, 120)); err == nil && t.RowsAffected() > 0 {
			s.changed("couriers", c.Company)
		}
		v.State = p.State
	}
	s.moveParcel(ctx, p, v, c.Name)
}

// moveParcel writes what is new about a parcel, and tells the customer, the order and the team.
func (s *Server) moveParcel(ctx context.Context, p *parcel, v sighting, by string) {
	var was string
	var seen *time.Time
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT state,seen_at FROM parcels WHERE id=$1 FOR UPDATE", p.ID).Scan(&was, &seen); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE parcels SET state=$2,words=coalesce(nullif($3,''),words),place=coalesce(nullif($4,''),place),expected=coalesce(nullif($5,''),expected),seen_at=coalesce($6,CASE WHEN $2<>state OR $3<>words OR $4<>place THEN now() ELSE seen_at END),changed_at=CASE WHEN $2<>state THEN now() ELSE changed_at END,
			delivered_at=CASE WHEN $2='delivered' THEN coalesce(delivered_at,$6,now()) END,problem='',look_at=CASE WHEN $2 IN ('delivered','returned') THEN NULL ELSE look_at END,
			history=CASE WHEN $2<>state OR ($3<>'' AND $3<>words) OR ($4<>'' AND $4<>place) THEN (CASE WHEN $3<>'' AND history->-1->>'words'=$3 AND history->-1->>'place'=$4 THEN history- -1 WHEN jsonb_array_length(history)>60 THEN history-0 ELSE history END)||jsonb_build_object('at',coalesce($6,now()),'state',$2,'words',$3,'place',$4) ELSE history END WHERE id=$1`, p.ID, v.State, v.Words, v.Place, v.Expected, v.At)
		return err
	})
	if err != nil {
		slog.Error("parcel", "parcel", p.ID, "err", err)
		return
	}
	x, err := s.parcelBy(ctx, "p.id=$1", p.ID)
	if err != nil {
		return
	}
	if *p = *x; was == p.State {
		// Nobody was there once more, and the courier never said “out for delivery” in between.
		if was == "failed" && v.At != nil && seen != nil && v.At.Sub(*seen) > 6*time.Hour {
			s.openCase(ctx, p.Company, p, 0, p.Words)
		}
		return
	}
	asked := false // the customer is asked about a parcel that could not be handed over, which is more than the message below
	switch p.State {
	case "failed":
		if p.Seen == nil || time.Since(*p.Seen) < 7*24*time.Hour {
			asked = s.openCase(ctx, p.Company, p, 0, p.Words)
		}
	case "delivered", "returned":
		s.closeCase(ctx, p.ID, 0, p.State)
	}
	s.changed("parcels", p.Company)
	moved := *p
	go func() { defer safe.Catch(); s.parcelOrder(context.WithoutCancel(ctx), &moved) }()
	s.Emit(p.Company, "parcel.moved", M{"parcel_id": p.ID, "number": p.Number, "courier": p.CourierName, "state": p.State, "before": was, "words": p.Words, "place": p.Place, "expected": p.Expected, "url": s.parcelPage(ctx, p), "order_id": p.Order, "order_number": p.OrderNo, "conversation_id": p.Conv, "contact_id": p.Contact, "name": p.Name, "phone": p.Phone})
	if p.State == "failed" && !asked || p.State == "returned" {
		s.Hub.ToPerm(p.Company, "parcels.view", "notice", M{"text": "Parcel " + p.Number + " of " + first(p.Name, p.Phone, "a customer") + map[string]string{"failed": " could not be delivered.", "returned": " comes back."}[p.State] + map[bool]string{true: " " + p.Words}[p.Words != ""], "conversation_id": p.Conv, "parcel_id": p.ID})
	}
	// The order goes along. When its chat service has its own message for this, the customer gets only that one.
	order := map[string]string{"on_way": "sent", "out": "sent", "delivered": "done"}[p.State]
	quiet := asked
	if p.Order != nil && order != "" {
		if o, e := s.chatOrderByID(ctx, *p.Order); e == nil && o.Status != "cancelled" {
			if o.Service != nil && p.State != "out" {
				if svc, e := s.service(ctx, p.Company, *o.Service); e == nil {
					quiet = slices.ContainsFunc(svc.Updates, func(u serviceUpdate) bool { return u.Status == order })
				}
			}
			if slices.Index(orderStates, order) > slices.Index(orderStates, o.Status) {
				s.setOrder(ctx, o, order, "courier", nil)
			}
		}
	}
	// Old news is not sent: a parcel that was added after it arrived.
	if !quiet && (p.Seen == nil || time.Since(*p.Seen) < 72*time.Hour) {
		s.tellParcel(ctx, p)
	}
}

func (s *Server) parcelPage(ctx context.Context, p *parcel) string {
	if p.URL != "" || p.Courier == nil {
		return p.URL
	}
	if l, err := s.couriers(ctx, "id=$1", *p.Courier); err == nil && len(l) > 0 {
		return l[0].page(p.Number)
	}
	return ""
}

func (s *Server) tellParcel(ctx context.Context, p *parcel) {
	var words string
	var template int64
	if s.DB.Sys.QueryRow(ctx, `WITH t AS (SELECT text,coalesce(template_id,0) AS template FROM parcel_texts WHERE company_id=$2 AND state=$3 AND enabled) UPDATE parcels SET told=told||$3::text FROM t WHERE parcels.id=$1 AND NOT $3=ANY(told) RETURNING t.text,t.template`, p.ID, p.Company, p.State).Scan(&words, &template) != nil {
		return // no message for this, or it was sent already
	}
	page := s.parcelPage(ctx, p)
	m := map[string]string{"name": first(strings.SplitN(strings.TrimSpace(p.Name), " ", 2)[0], "there"), "number": p.Number, "order": p.OrderNo, "courier": first(p.CourierName, "the courier"), "place": p.Place, "expected": p.Expected, "link": page, "state": parcelSays[p.State], "words": p.Words}
	var conv int64
	s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE company_id=$1 AND kind='dm' AND NOT blocked AND last_inbound_at>now()-interval '24 hours' AND (id=$2 OR contact_id=$3 OR $4<>'' AND peer_id=$4) ORDER BY id=$2 DESC,last_inbound_at DESC LIMIT 1", p.Company, p.Conv, p.Contact, p.Phone).Scan(&conv)
	if conv != 0 && words != "" {
		t := strings.TrimSpace(flow.Fill(words, m))
		c, err := s.convByID(ctx, conv)
		if err == nil {
			var a *metaAccount
			if a, err = s.account(ctx, "a.id=$1 AND a.enabled", c.account); err == nil {
				if _, err = c.window(a.Channel, false); err == nil {
					x := content{Text: t}
					if strings.HasPrefix(page, "https://") && !strings.Contains(t, page) {
						x.Link = [2]string{"Track parcel", page}
					}
					err = s.post(ctx, a, c, x, "", nil)
				}
			}
		}
		if err == nil {
			return
		}
		slog.Info("parcel message", "parcel", p.ID, "err", err)
	}
	if template != 0 && p.Phone != "" {
		if err := s.SendTemplate(ctx, p.Company, template, p.Phone, []string{m["name"], p.Number, first(p.OrderNo, m["courier"])}); err != nil {
			slog.Warn("parcel message", "parcel", p.ID, "err", err)
		}
	}
}

func (s *Server) parcelTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT o.company_id,o.id,o.tracking,o.tracking_url FROM chat_orders o WHERE o.tracking<>'' AND o.status<>'cancelled' AND o.created_at>now()-interval '60 days' AND length(regexp_replace(o.tracking,'[^A-Za-z0-9]','','g'))>=4
		AND NOT EXISTS (SELECT 1 FROM parcels p WHERE p.company_id=o.company_id AND p.number_key=upper(regexp_replace(left(o.tracking,60),'[^A-Za-z0-9]','','g'))) ORDER BY o.id LIMIT 200`)
	if err != nil {
		slog.Error("parcels", "err", err)
		return
	}
	type found struct {
		Company, Order int64
		Number, URL    string
	}
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[found])
	for _, x := range l {
		if u := x.URL; !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			x.URL = ""
		}
		if _, _, err := s.saveParcel(ctx, x.Company, parcelIn{Number: x.Number, URL: x.URL, orderID: x.Order}); err != nil {
			slog.Warn("parcel of an order", "order", x.Order, "err", err)
		}
	}
	ids, err := s.DB.Sys.Query(ctx, `UPDATE parcels SET look_at=now()+interval '10 minutes' WHERE id = ANY(ARRAY(SELECT p.id FROM parcels p JOIN couriers c ON c.id=p.courier_id AND c.enabled AND c.recipe->>'url'<>'' JOIN companies k ON k.id=p.company_id AND k.status<>'suspended' WHERE p.look_at<=now() ORDER BY p.look_at LIMIT 40 FOR UPDATE OF p SKIP LOCKED)) RETURNING id`)
	if err != nil {
		slog.Error("parcels", "err", err)
		return
	}
	due, _ := pgx.CollectRows(ids, pgx.RowTo[int64])
	slots := make(chan bool, 8)
	for _, id := range due {
		slots <- true
		go func() {
			defer safe.Catch()

			defer func() { <-slots }()
			if p, err := s.parcelBy(ctx, "p.id=$1", id); err == nil {
				if err = s.lookParcel(ctx, p); err != nil {
					slog.Info("parcel", "parcel", id, "err", err)
				}
			}
		}()
	}
	for range cap(slots) {
		slots <- true
	}
}

// ── the AI ──

func (p *parcel) tell(page string, loc *time.Location) string {
	t := "Parcel " + p.Number + map[bool]string{true: " with " + p.CourierName}[p.CourierName != ""] + map[bool]string{true: ", order " + p.OrderNo}[p.OrderNo != ""] + ": " + parcelSays[p.State] + "."
	if p.Words != "" {
		t += " The courier writes: “" + p.Words + "”" + map[bool]string{true: ", " + p.Place}[p.Place != ""] + "."
	} else if p.Place != "" {
		t += " Last seen in " + p.Place + "."
	}
	if p.Seen != nil {
		t += " That was on " + p.Seen.In(loc).Format("Monday, 2 January, 15:04") + "."
	}
	if p.Expected != "" && p.State != "delivered" && p.State != "returned" {
		t += " Expected: " + p.Expected + "."
	}
	if page != "" {
		t += " Page of the courier: " + page
	}
	return t
}

func (w *agentWork) trackTool(ctx context.Context) []ai.Tool {
	s, g := w.s, w.g
	var has bool
	if !g.Parcels || !slices.ContainsFunc(g.Modules, func(m string) bool {
		return m == "meta" || m == webMod || m == appsMod || m == "crm" || m == "robocall"
	}) && g.Kind != "phone" || s.DB.Sys.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM couriers WHERE company_id=$1 AND enabled) OR EXISTS(SELECT 1 FROM parcels WHERE company_id=$1)", g.Company).Scan(&has) != nil || !has {
		return nil
	}
	return []ai.Tool{{Name: "track_parcel", About: "Tells where a parcel is now. Use it when the customer asks about a parcel, a delivery or a tracking number. Without a number it finds the parcels of this customer. Say only what it tells: never promise a day or an hour yourself.", Props: M{"number": str("the tracking number that the customer wrote, or empty")}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
		var q struct{ Number string }
		json.Unmarshal(in, &q)
		key := parcelKey(q.Number)
		var l []parcel
		var err error
		if len(key) >= 4 {
			l, err = s.parcelsBy(ctx, "p.company_id=$1 AND p.number_key=$2", g.Company, key)
			if err == nil && len(l) == 0 {
				l, err = w.newParcel(ctx, q.Number, key)
			}
		} else if w.c != nil {
			phone := waPhone(w.a, w.c)
			s.parcelTick(ctx) // a number that the shop gave a second ago
			l, err = s.parcelsBy(ctx, "p.company_id=$1 AND (p.conversation_id=$2 OR p.contact_id=$3 OR $4<>'' AND p.phone=$4) AND p.created_at>now()-interval '90 days' ORDER BY p.state IN ('delivered','returned'),p.id DESC LIMIT 3", g.Company, w.c.id, w.c.contact, phone)
		}
		if err != nil {
			return nil, errors.New("this cannot be read at the moment")
		}
		if len(l) == 0 {
			if key == "" {
				return text("No parcel is known for this customer. Ask for the tracking number, or look at the orders."), nil
			}
			return text("Nobody knows the number " + q.Number + ". Ask the customer to check it once, and otherwise hand over."), nil
		}
		loc, e := time.LoadLocation(g.Zone)
		if e != nil {
			loc = time.UTC
		}
		t := []string{}
		for i := range l {
			p := &l[i]
			if p.State != "delivered" && p.State != "returned" && (p.Looked == nil || time.Since(*p.Looked) > 5*time.Minute) {
				if e := s.lookParcel(ctx, p); e != nil {
					slog.Info("parcel", "parcel", p.ID, "err", e)
				}
			}
			t = append(t, p.tell(s.parcelPage(ctx, p), loc))
		}
		return text(strings.Join(t, "\n")), nil
	}}}
}

// newParcel looks for a number that nobody entered. It is kept only when a courier knows it.
func (w *agentWork) newParcel(ctx context.Context, number, key string) ([]parcel, error) {
	s, g := w.s, w.g
	l, err := s.couriers(ctx, "company_id=$1 AND enabled", g.Company)
	if err != nil {
		return nil, err
	}
	c := courierOf(l, key)
	if c == nil {
		return nil, nil
	}
	if c.Recipe.URL == "" { // only the page of the courier can help
		if c.Link == "" {
			return nil, nil
		}
		return []parcel{{Number: number, CourierName: c.Name, State: "on_way", Words: "The state is only on the page of the courier. Send the customer the link", URL: c.page(number)}}, nil
	}
	v, err := s.see(ctx, c, number)
	if err != nil {
		return nil, nil
	}
	now := time.Now()
	p := parcel{Company: g.Company, Courier: &c.ID, CourierName: c.Name, Number: number, State: first(c.Recipe.means(v.State), c.Recipe.means(v.Words), "on_way"), Words: v.Words, Place: v.Place, Expected: v.Expected, Seen: v.At, Looked: &now}
	if w.dry || w.c == nil {
		return []parcel{p}, nil
	}
	var n int
	if s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM parcels WHERE conversation_id=$1 AND created_at>now()-interval '1 day'", w.c.id).Scan(&n); n < 10 {
		if x, _, e := s.saveParcel(ctx, g.Company, parcelIn{Number: number, CourierN: c.ID, Conv: w.c.id}); e == nil {
			s.DB.Sys.Exec(ctx, "UPDATE parcels SET told=told||$2::text,looked_at=now() WHERE id=$1", x.ID, p.State) // the customer hears it now
			s.seen(ctx, c, x, v)
			x.Looked = &now
			return []parcel{*x}, nil
		}
	}
	return []parcel{p}, nil
}

// ── the panel ──

func parcelResources() {
	define(&Resource{Name: "couriers", Module: parcelMod, Label: "Couriers", One: "courier", Table: "couriers", View: "parcels.view", Edit: "parcels.edit", Order: "t.position,t.name", Empty: "Add the couriers that bring your parcels.",
		Extra:  "t.last_error,t.last_at,t.hook,t.unknown,(t.credentials_enc<>'') AS ready,(SELECT count(*) FROM parcels p WHERE p.courier_id=t.id AND p.created_at>now()-interval '30 days') AS parcels_30d",
		Fields: []Field{f("name", "Name", "text").R().L(), f("enabled", "On", "bool").D(true).L(), f("patterns", "How its numbers look", "tags").D([]string{}), f("link", "Public page", "text"), f("credentials", "Key", "secret"), f("recipe", "Request", "json").D(map[string]any{}), f("every_minutes", "Look every (minutes)", "int").D(120).B(15, 1440), f("position", "Order", "int").D(0)},
		After: func(h *hook) error {
			var link string
			var b []byte
			var pats []string
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT link,recipe,patterns FROM couriers WHERE id=$1", h.Row).Scan(&link, &b, &pats); err != nil {
				return err
			}
			if link != "" && (!strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") || !strings.Contains(link, "{{number}}")) {
				return badField("link", "Enter the full address with {{number}} where the tracking number belongs.")
			}
			for _, p := range pats {
				if len(regexp.MustCompile(`[#@A-Za-z0-9]`).FindAllString(p, -1)) < 2 {
					return badField("patterns", "Write at least two signs of the number, for example TCS#######, otherwise every number fits.")
				}
			}
			var r trackRecipe
			if json.Unmarshal(b, &r) != nil {
				return badField("recipe", "The request is not valid.")
			}
			return r.check()
		}})
	r := resources["couriers"]
	r.After = func(was func(*hook) error) func(*hook) error {
		return func(h *hook) error {
			if err := was(h); err != nil {
				return err
			}
			// words that have a meaning now are not open any more, and waiting parcels are looked at again
			_, err := h.Tx.Exec(h.R.Context(), `UPDATE couriers c SET unknown=ARRAY(SELECT u FROM unnest(c.unknown) u WHERE NOT EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.recipe->'means')='array' THEN c.recipe->'means' ELSE '[]' END) m,jsonb_array_elements_text(m->'words') w WHERE lower(u) LIKE '%'||lower(w)||'%')) WHERE id=$1`, h.Row)
			if err == nil && !h.New {
				_, err = h.Tx.Exec(h.R.Context(), "UPDATE parcels SET look_at=now() WHERE courier_id=$1 AND state NOT IN ('delivered','returned') AND created_at>now()-interval '45 days'", h.Row)
			}
			return err
		}
	}(r.After)
	define(&Resource{Name: "parcels", Module: parcelMod, Label: "Parcels", One: "parcel", Table: "parcels", View: "parcels.view", Edit: "parcels.view", NoCreate: true, Search: []string{"number", "name", "phone", "order_number"}, Order: "t.id DESC", Empty: "Parcels appear here as soon as an order has a tracking number.",
		Extra:  "t.order_id,t.words,t.expected,t.seen_at,t.looked_at,t.history,t.problem,t.told,t.delivered_at,coalesce((SELECT coalesce(nullif(o.external_number,''),'C'||o.id) FROM chat_orders o WHERE o.id=t.order_id),t.order_number) AS order_no,(SELECT coalesce(nullif(t.url,''),replace(c.link,'{{number}}',t.number)) FROM (SELECT 1) one LEFT JOIN couriers c ON c.id=t.courier_id) AS page,(SELECT c.recipe->>'url'<>'' FROM couriers c WHERE c.id=t.courier_id) AS asks",
		Fields: []Field{f("number", "Number", "text").RO().L(), f("courier_id", "Courier", "ref").To("couriers").L(), f("name", "Customer", "text").L(), f("phone", "Phone", "phone").L(), f("city", "City", "text").L(), f("order_number", "Order", "text"), f("state", "State", "enum").E(parcelStates...).RO().L(), f("place", "Last seen", "text").RO().L(), f("changed_at", "Since", "ts").RO().L(), f("created_at", "Added", "ts").RO(), f("conversation_id", "Chat", "int").RO(), f("contact_id", "Contact", "int").RO()}})
	define(&Resource{Name: "parcel_texts", Module: "meta", Label: "Parcel messages", One: "message", Table: "parcel_texts", View: "parcels.view", Edit: "parcels.edit", Order: "array_position('{booked,on_way,out,failed,delivered,returned}',t.state)",
		Fields: []Field{f("state", "State", "enum").E(parcelStates...).R().O().L(), f("enabled", "On", "bool").D(false).L(), f("text", "Words", "long").L(), f("template_id", "Template", "ref").To("wa_templates")},
		After: func(h *hook) error {
			var bad bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT enabled AND text='' AND template_id IS NULL FROM parcel_texts WHERE id=$1", h.Row).Scan(&bad); err != nil {
				return err
			}
			if bad {
				return badField("text", "Write the message first.")
			}
			return nil
		}})
}

func (r *trackRecipe) check() error {
	if r.Tell != nil {
		if err := r.Tell.check(); err != nil {
			return err
		}
	}
	for _, m := range r.Means {
		if !slices.Contains(parcelStates, m.State) {
			return badField("means", "A meaning is not known: "+m.State+".")
		}
	}
	if r.URL == "" {
		if r.Number != "" && r.State == "" {
			return badField("state_path", "Say where the message of the courier has the state, for example status.")
		}
		return nil
	}
	if !goodAsk(r.URL) {
		return badField("url", "Enter the address of the request. It starts with https://, and the server name cannot be a value.")
	}
	if !strings.Contains(r.URL+r.Body, "{{number}}") {
		return badField("url", "Put {{number}} into the address or into what is sent.")
	}
	if strings.TrimSpace(r.State) == "" {
		return badField("state_path", "Say where the answer has the state, for example data.status.")
	}
	if !slices.Contains([]string{"", "GET", "POST"}, r.Method) {
		return badField("method", "Use GET or POST.")
	}
	if _, _, err := payBody(r.Body, map[string]string{"number": "1"}); err != nil {
		return badField("body", "This is not valid JSON.")
	}
	return nil
}

func (s *Server) parcelRoutes() {
	h := s.handle
	mine := func(r *http.Request, id *Ident) (*parcel, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		return s.parcelBy(r.Context(), "p.id=$1 AND p.company_id=$2", n, id.Company)
	}
	h("POST /api/parcels", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		var in struct{ Rows []parcelIn }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if len(in.Rows) == 0 || len(in.Rows) > 2000 {
			return nil, bad("Enter between 1 and 2,000 parcels.")
		}
		added, known := 0, 0
		for i, x := range in.Rows {
			_, fresh, err := s.saveParcel(r.Context(), id.Company, x)
			if err != nil {
				if len(in.Rows) == 1 {
					return nil, err
				}
				var e *Err
				if errors.As(err, &e) {
					return nil, bad("Line " + strconv.Itoa(i+1) + ": " + e.Message + " The lines before it are saved.")
				}
				return nil, err
			}
			if fresh {
				added++
			} else {
				known++
			}
		}
		s.audit(r, id, "added parcels", "parcels", 0, M{"added": added, "known": known})
		return M{"added": added, "known": known}, nil
	})
	h("POST /api/parcels/{id}/look", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		p, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if err = s.lookParcel(r.Context(), p); err != nil {
			return nil, &Err{502, "courier", asText(err), ""}
		}
		return M{"state": p.State}, nil
	})
	h("POST /api/parcels/{id}/state", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		p, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var in struct{ State, Words string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if !slices.Contains(parcelStates, in.State) {
			return nil, bad("Choose a state.")
		}
		s.moveParcel(r.Context(), p, sighting{State: in.State, Words: cutRunes(in.Words, 300)}, id.Name)
		s.audit(r, id, "changed a parcel", "parcels", p.ID, M{"state": in.State})
		return M{"state": p.State}, nil
	})
	h("POST /api/couriers/{id}/check", "parcels.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ Number string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		l, err := s.couriers(r.Context(), "id=$1 AND company_id=$2", n, id.Company)
		if err != nil || len(l) == 0 {
			return nil, cmp.Or[error](err, notFound())
		}
		if len(parcelKey(in.Number)) < 4 {
			return nil, badField("number", "Enter a real tracking number.")
		}
		c := &l[0]
		out := M{"page": c.page(in.Number), "fits": c.fits(parcelKey(in.Number)) || len(c.Patterns) == 0}
		if c.Recipe.URL == "" {
			return out, nil
		}
		v, err := s.see(r.Context(), c, in.Number)
		if err != nil {
			return nil, &Err{502, "courier", asText(err), ""}
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE couriers SET last_error='',last_at=now() WHERE id=$1", c.ID)
		out["word"], out["words"], out["place"], out["expected"], out["at"], out["state"] = v.State, v.Words, v.Place, v.Expected, v.At, first(c.Recipe.means(v.State), c.Recipe.means(v.Words))
		return out, nil
	})
	// Couriers that send news by themselves. The secret address belongs to one courier of one company.
	s.public("POST /parcel-hook/{hook}", func(w http.ResponseWriter, r *http.Request) error {
		l, err := s.couriers(r.Context(), "hook=$1 AND enabled", r.PathValue("hook"))
		if err != nil || len(l) == 0 {
			return notFound()
		}
		c := &l[0]
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<18))
		if err != nil {
			return bad("The message is too large.")
		}
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.UseNumber()
		var x any
		if c.Recipe.Number == "" || d.Decode(&x) != nil {
			return bad("The message could not be read. Check under Couriers where it has the tracking number.")
		}
		p, err := s.parcelBy(r.Context(), "p.company_id=$1 AND p.number_key=$2", c.Company, parcelKey(flow.Pick(x, c.Recipe.Number)))
		if err == nil {
			ctx := context.WithoutCancel(r.Context())
			go func() {
				defer safe.Catch()

				ctx, stop := context.WithTimeout(ctx, time.Minute)
				defer stop()
				if c.Recipe.URL != "" { // the message is a hint, the courier is asked
					s.lookParcel(ctx, p)
				} else if v := c.Recipe.read(x); v.State != "" {
					s.seen(ctx, c, p, v)
				}
			}()
		}
		writeJSON(w, 200, M{"ok": true, "known": err == nil}) // numbers of other shops are no error
		return nil
	})

	v1 := func(ctx context.Context, p *parcel) M {
		return M{"id": p.ID, "number": p.Number, "courier": p.CourierName, "order": p.OrderNo, "state": p.State, "words": p.Words, "place": p.Place, "expected": p.Expected, "url": s.parcelPage(ctx, p), "name": p.Name, "phone": p.Phone, "conversation_id": p.Conv, "contact_id": p.Contact, "changed_at": p.Changed, "created_at": p.Created}
	}
	s.v1("POST /v1/parcels", "parcels", func(r *http.Request, k *apiKey) (any, error) {
		var in parcelIn
		if err := body(r, &in); err != nil {
			return nil, err
		}
		p, _, err := s.saveParcel(r.Context(), k.Company, in)
		if err != nil {
			return nil, err
		}
		return v1(r.Context(), p), nil
	})
	s.v1("GET /v1/parcels/{number}", "parcels", func(r *http.Request, k *apiKey) (any, error) {
		p, err := s.parcelBy(r.Context(), "p.company_id=$1 AND p.number_key=$2", k.Company, parcelKey(r.PathValue("number")))
		if err != nil {
			return nil, err
		}
		return v1(r.Context(), p), nil
	})
}

func parcelReport(sp span, one, list query) {
	const in = "p.created_at>=$1 AND p.created_at<$2"
	const sums = "count(*) AS n,count(*) FILTER (WHERE p.state='delivered') AS delivered,count(*) FILTER (WHERE p.state='returned') AS returned,count(*) FILTER (WHERE p.state='failed' OR p.history @> '[{\"state\":\"failed\"}]') AS failed,coalesce(avg(extract(epoch FROM p.delivered_at-p.created_at)/86400) FILTER (WHERE p.delivered_at IS NOT NULL),0)::float8 AS days"
	one("totals", "SELECT "+sums+",count(*) FILTER (WHERE p.state IN ('on_way','out','failed') AND p.created_at<now()-interval '7 days') AS slow FROM parcels p WHERE "+in, sp.from, sp.to)
	list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,count(p.id) FILTER (WHERE p.state='delivered') AS delivered,count(p.id) FILTER (WHERE p.state='returned') AS returned,count(p.id) FILTER (WHERE p.state NOT IN ('delivered','returned')) AS open FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN parcels p ON (p.created_at AT TIME ZONE $3)::date=d::date AND "+in+" GROUP BY d ORDER BY d", sp.from, sp.to, sp.tz)
	list("couriers", "SELECT coalesce(c.name,'No courier') AS name,"+sums+" FROM parcels p LEFT JOIN couriers c ON c.id=p.courier_id WHERE "+in+" GROUP BY 1 ORDER BY n DESC", sp.from, sp.to)
	list("cities", "SELECT initcap(p.city) AS name,"+sums+" FROM parcels p WHERE p.city<>'' AND "+in+" GROUP BY 1 ORDER BY n DESC LIMIT 12", sp.from, sp.to)
}
