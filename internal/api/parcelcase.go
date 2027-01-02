package api

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// A parcel that could not be handed over is a case: the customer says what should happen, and the courier hears it.
// The customer answers on a page, in the chat, on the phone, or a person of the team writes it down.

//go:embed parcelcase.html returnpage.html
var parcelFiles embed.FS
var casePage = template.Must(template.ParseFS(parcelFiles, "parcelcase.html"))

type caseReason struct {
	Name  string   `json:"name"`
	Words []string `json:"words"`
}

type caseSetup struct {
	On        bool         `json:"enabled"`
	Days      int          `json:"days"`
	OffDays   []int        `json:"off_days"` // 1 is Monday
	Move      bool         `json:"can_move"`
	Refuse    bool         `json:"can_refuse"`
	Fetch     bool         `json:"can_fetch"`
	FetchAt   string       `json:"fetch_at"`
	PageText  string       `json:"page_text"`
	Say       string       `json:"say"`
	Template  *int64       `json:"template_id"`
	SMS       bool         `json:"by_sms"`
	Mail      bool         `json:"by_mail"`
	Call      bool         `json:"call_on"`
	CallAfter int          `json:"call_minutes"`
	TaskAfter int          `json:"task_hours"`
	TaskUser  *int64       `json:"task_user_id"`
	End       string       `json:"end_act"` // what we tell the courier when nobody answers: again, refuse or nothing
	EndAfter  int          `json:"end_hours"`
	Most      int          `json:"max_tries"`
	Reasons   []caseReason `json:"reasons"`
}

const caseSetupCols = "enabled,days,off_days,can_move,can_refuse,can_fetch,fetch_at,page_text,say,template_id,by_sms,by_mail,call_on,call_minutes,task_hours,task_user_id,end_act,end_hours,max_tries,reasons"

func (u *caseSetup) all() []any {
	return []any{&u.On, &u.Days, &u.OffDays, &u.Move, &u.Refuse, &u.Fetch, &u.FetchAt, &u.PageText, &u.Say, &u.Template, &u.SMS, &u.Mail, &u.Call, &u.CallAfter, &u.TaskAfter, &u.TaskUser, &u.End, &u.EndAfter, &u.Most, &u.Reasons}
}

func (s *Server) caseSetup(ctx context.Context, company int64) (*caseSetup, error) {
	u := &caseSetup{}
	err := s.DB.Sys.QueryRow(ctx, "SELECT "+caseSetupCols+" FROM case_setup WHERE company_id=$1", company).Scan(u.all()...)
	if db.NotFound(err) {
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO case_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", company); err == nil {
			err = s.DB.Sys.QueryRow(ctx, "SELECT "+caseSetupCols+" FROM case_setup WHERE company_id=$1", company).Scan(u.all()...)
		}
	}
	return u, err
}

// reasonOf sorts the words of the courier. The longest fitting words win.
func (u *caseSetup) reasonOf(words string) string {
	words = plainWords(words)
	name, n := "", 0
	for _, r := range u.Reasons {
		for _, w := range r.Words {
			if w = strings.TrimSpace(plainWords(w)); len(w) > 2 && len(w) > n && strings.Contains(words, w) {
				name, n = r.Name, len(w)
			}
		}
	}
	return name
}

// free lists the days on which the courier can come again, from tomorrow.
func (u *caseSetup) free(now time.Time) (l []time.Time) {
	for i := 1; len(l) < u.Days && i < 40; i++ {
		d := time.Date(now.Year(), now.Month(), now.Day()+i, 12, 0, 0, 0, now.Location())
		if !slices.Contains(u.OffDays, (int(d.Weekday())+6)%7+1) {
			l = append(l, d)
		}
	}
	return
}

// courierTell says how a courier hears what the customer chose: by a request, by an email, or by hand.
type courierTell struct {
	Method string `json:"method,omitempty"`
	URL    string `json:"url,omitempty"`
	Body   string `json:"body,omitempty"`
	OK     string `json:"ok_path,omitempty"` // some couriers answer 200 and say in the text that it did not work
	Again  string `json:"again,omitempty"`   // its words for the three choices
	Fetch  string `json:"fetch,omitempty"`
	Refuse string `json:"refuse,omitempty"`
	Mail   string `json:"mail,omitempty"`
}

// goodAsk checks the address of a request that a company described. The server is never a value.
func goodAsk(a string) bool {
	u, err := url.Parse(payHole.ReplaceAllString(a, "x"))
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && !strings.Contains(strings.SplitN(strings.SplitN(a, "://", 2)[1], "/", 2)[0], "{{")
}

func (t *courierTell) check() error {
	if t.Mail = strings.TrimSpace(t.Mail); t.Mail != "" && !goodMail(t.Mail) {
		return badField("tell_mail", "This is not an email address.")
	}
	if t.URL == "" {
		return nil
	}
	if !goodAsk(t.URL) {
		return badField("tell_url", "Enter the address of the request. It starts with https://, and the server name cannot be a value.")
	}
	if !strings.Contains(t.URL+t.Body, "{{number}}") || !strings.Contains(t.URL+t.Body, "{{choice}}") {
		return badField("tell_url", "Put {{number}} and {{choice}} into the address or into what is sent.")
	}
	if !slices.Contains([]string{"", "POST", "PUT", "PATCH", "GET"}, t.Method) {
		return badField("tell_method", "Use POST, PUT, PATCH or GET.")
	}
	if _, _, err := payBody(t.Body, map[string]string{"number": "1", "choice": "again"}); err != nil {
		return badField("tell_body", "This is not valid JSON.")
	}
	return nil
}

func (t *courierTell) word(choice string) string {
	return first(map[string]string{"again": t.Again, "fetch": t.Fetch, "refuse": t.Refuse}[choice], map[string]string{"again": "RE-ATTEMPT", "fetch": "HOLD", "refuse": "RETURN"}[choice])
}

type parcelCase struct {
	ID, Company                                        int64
	Code                                               string
	Parcel, Order, Call, Courier, Contact, Conv        *int64
	Number, OrderNo, Name, Phone, Email, Address, City string
	Amount                                             float64
	Currency                                           string
	Tries                                              int
	Reason, Words, State, Choice                       string
	Day                                                *time.Time
	NewAddress, NewCity, NewPhone, Note                string
	Missed                                             bool
	By                                                 string
	Ways                                               []string
	Asked                                              time.Time
	Called, Person                                     bool
	Answered, Told                                     *time.Time
	Problem                                            string
	TellTries                                          int
	Outcome                                            string
	CourierName                                        string
}

const caseCols = "SELECT c.id,c.company_id,c.code,c.parcel_id,c.order_id,c.call_id,c.courier_id,c.contact_id,c.conversation_id,c.number,c.order_no,c.name,c.phone,c.email,c.address,c.city,c.amount::float8,c.currency,c.tries,c.reason,c.words,c.state,c.choice,c.day,c.new_address,c.new_city,c.new_phone,c.note,c.missed,c.by_way,c.ways,c.asked_at,c.called,c.person,c.answered_at,c.told_at,c.told_error,c.told_tries,c.outcome,coalesce((SELECT k.name FROM couriers k WHERE k.id=c.courier_id),'') FROM parcel_cases c WHERE "

func (s *Server) caseBy(ctx context.Context, where string, args ...any) (*parcelCase, error) {
	rows, err := s.DB.Sys.Query(ctx, caseCols+where, args...)
	if err != nil {
		return nil, err
	}
	c, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[parcelCase])
	if db.NotFound(err) {
		return nil, notFound()
	}
	return &c, err
}

func (s *Server) caseURL(c *parcelCase) string { return s.site(c.Company) + "/parcel/" + c.Code }

func (c *parcelCase) what() string {
	if c.Number != "" {
		return "parcel " + c.Number
	}
	return "the parcel of order " + c.OrderNo
}

const caseLog = "history=(CASE WHEN jsonb_array_length(history)>60 THEN history-0 ELSE history END)||jsonb_build_object('at',now(),'what',$2::text,'text',$3::text,'who',$4::text)"

func (s *Server) caseNote(ctx context.Context, id int64, what, text, who string) {
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET "+caseLog+" WHERE id=$1", id, what, cutRunes(text, 400), who); err != nil {
		slog.Error("delivery problem", "case", id, "err", err)
	}
}

// openCase starts a case, or counts one more try of an open one. True means that the customer hears about it from here.
func (s *Server) openCase(ctx context.Context, company int64, p *parcel, order int64, words string) bool {
	u, err := s.caseSetup(ctx, company)
	if err != nil || !u.On {
		return false
	}
	c := parcelCase{Company: company, Words: cutRunes(words, 300)}
	if p != nil {
		c.Parcel, c.Courier, c.Contact, c.Conv, c.Number, c.OrderNo, c.Name, c.Phone, c.City = &p.ID, p.Courier, p.Contact, p.Conv, p.Number, p.OrderNo, p.Name, p.Phone, p.City
		if p.Order != nil {
			var robo int64
			if o, e := s.chatOrderByID(ctx, *p.Order); e == nil {
				c.Address, c.Amount, c.Currency, c.Email = o.Data["address"], o.Amount, o.Currency, o.Data["email"]
				s.DB.Sys.QueryRow(ctx, "SELECT coalesce(robo_id,0) FROM chat_orders WHERE id=$1", o.ID).Scan(&robo)
				order = robo
			}
		} else if p.OrderNo != "" {
			order, _ = s.orderByNumber(ctx, company, 0, p.OrderNo)
		}
	}
	if order != 0 {
		var o orderShort
		if s.shortOrder(ctx, order, &o) == nil && o.Company == company {
			c.Order = &order
			c.OrderNo, c.Name, c.Phone, c.Email, c.Address, c.City = first(c.OrderNo, o.Number), first(c.Name, o.Name), first(c.Phone, o.Phone), first(c.Email, o.Email), first(c.Address, o.Address), first(c.City, o.City)
			if c.Amount == 0 {
				c.Amount, c.Currency = o.Amount, o.Currency
			}
			if c.Contact == nil {
				c.Contact = o.Contact
			}
		}
	}
	if c.Email == "" && c.Contact != nil {
		s.DB.Sys.QueryRow(ctx, "SELECT email FROM contacts WHERE id=$1", *c.Contact).Scan(&c.Email)
	}
	c.Reason = u.reasonOf(c.Words)
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(31,$1::int)", company); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `UPDATE parcel_cases SET tries=tries+1,state='ask',choice='',day=NULL,missed=false,by_way='',user_id=NULL,answered_at=NULL,told_at=NULL,told_error='',told_tries=0,asked_at=now(),called=false,call_id=NULL,person=false,ways='{}',reason=$3,words=$4,next_at=now()+interval '20 seconds',
			parcel_id=coalesce(parcel_id,$1),order_id=coalesce(order_id,$2),number=coalesce(nullif($5,''),number),courier_id=coalesce(courier_id,$6) WHERE id=(SELECT id FROM parcel_cases WHERE company_id=$7 AND state<>'done' AND (parcel_id=$1 OR order_id=$2) ORDER BY id DESC LIMIT 1) RETURNING id`, c.Parcel, c.Order, c.Reason, c.Words, c.Number, c.Courier, company).Scan(&c.ID)
		if db.NotFound(err) {
			err = tx.QueryRow(ctx, `INSERT INTO parcel_cases(company_id,parcel_id,order_id,courier_id,contact_id,conversation_id,number,order_no,name,phone,email,address,city,amount,currency,reason,words,next_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,now()+interval '20 seconds') RETURNING id`,
				company, c.Parcel, c.Order, c.Courier, c.Contact, c.Conv, c.Number, c.OrderNo, c.Name, c.Phone, c.Email, c.Address, c.City, c.Amount, c.Currency, c.Reason, c.Words).Scan(&c.ID)
		}
		return err
	})
	if err != nil {
		slog.Error("delivery problem", "company", company, "err", err)
		return false
	}
	x, err := s.caseBy(ctx, "c.id=$1", c.ID)
	if err != nil {
		return false
	}
	s.caseNote(ctx, x.ID, "failed", first(x.Words, "The parcel could not be handed over."), x.CourierName)
	s.Emit(company, "parcel.problem", s.caseData(x))
	if x.Tries >= u.Most {
		s.casePerson(ctx, u, x, fmt.Sprintf("has failed %d times. Please call the customer.", x.Tries))
	}
	s.askCase(ctx, u, x)
	s.changed("parcel_cases", company)
	return true
}

func (s *Server) caseData(c *parcelCase) M { return c.data(s.caseURL(c)) }

func (c *parcelCase) data(link string) M {
	m := M{"case_id": c.ID, "parcel_id": deref(c.Parcel), "number": c.Number, "order_number": c.OrderNo, "courier": c.CourierName, "name": c.Name, "phone": c.Phone, "contact_id": deref(c.Contact), "conversation_id": deref(c.Conv), "tries": c.Tries, "reason": c.Reason, "words": c.Words, "state": c.State, "link": link}
	if c.Choice != "" {
		m["choice"], m["day"], m["address"], m["city"], m["new_phone"], m["note"], m["nobody_came"], m["by"] = c.Choice, dayISO(c.Day), c.NewAddress, c.NewCity, c.NewPhone, c.Note, c.Missed, c.By
	}
	return m
}

func (c *parcelCase) vars(link string) map[string]string {
	return map[string]string{"name": first(strings.SplitN(strings.TrimSpace(c.Name), " ", 2)[0], "there"), "number": c.Number, "order": c.OrderNo, "courier": first(c.CourierName, "the courier"), "words": c.Words, "reason": c.Reason, "city": c.City, "link": link}
}

// orderNews is one message about a parcel or a return, sent in every way that works: the open chat, a template, an SMS, an email.
type orderNews struct {
	Company, Conv, Contact, Template int64
	Phone, Email, Text, Subject      string
	Button, Link, Source, Kind, Once string
	Vars                             []string
	SMS, Mail                        bool
}

// reach tells a customer something that is about an order, and says which ways were used.
func (s *Server) reach(ctx context.Context, n orderNews) (ways []string) {
	var conv int64
	s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE company_id=$1 AND kind='dm' AND NOT blocked AND last_inbound_at>now()-interval '24 hours' AND (id=$2 OR $3<>0 AND contact_id=$3 OR $4<>'' AND peer_id=$4) ORDER BY id=$2 DESC,last_inbound_at DESC LIMIT 1", n.Company, n.Conv, n.Contact, n.Phone).Scan(&conv)
	if conv != 0 && n.Text != "" {
		c, err := s.convByID(ctx, conv)
		if err == nil {
			var a *metaAccount
			if a, err = s.account(ctx, "a.id=$1 AND a.enabled", c.account); err == nil {
				if _, err = c.window(a.Channel, false); err == nil {
					x := content{Text: n.Text}
					if strings.HasPrefix(n.Link, "https://") && !strings.Contains(n.Text, n.Link) {
						x.Link = [2]string{n.Button, n.Link}
					}
					if err = s.post(ctx, a, c, x, "", nil); err == nil {
						ways = append(ways, "chat")
					}
				}
			}
		}
		if err != nil {
			slog.Info("message about an order", "source", n.Source, "err", err)
		}
	}
	if len(ways) == 0 && n.Template != 0 && n.Phone != "" {
		if err := s.SendTemplate(ctx, n.Company, n.Template, n.Phone, n.Vars); err == nil {
			ways = append(ways, "whatsapp")
		} else {
			slog.Info("template about an order", "source", n.Source, "err", err)
		}
	}
	if len(ways) == 0 && n.SMS && n.Phone != "" && n.Text != "" {
		if _, err := s.sendSMS(ctx, outSMS{Company: n.Company, Phone: n.Phone, Text: n.Text, Source: n.Source, Contact: n.Contact}); err == nil {
			ways = append(ways, "sms")
		} else if !errors.Is(err, errNoSMS) {
			slog.Info("SMS about an order", "source", n.Source, "err", err)
		}
	}
	if n.Mail && goodMail(n.Email) && n.Text != "" {
		if err := s.mail(ctx, outMail{Company: n.Company, Kind: n.Kind, To: n.Email, Subject: n.Subject, Text: n.Text, Button: n.Button, Link: n.Link, Once: n.Once, Contact: n.Contact}); err == nil {
			ways = append(ways, "email")
		} else {
			slog.Info("email about an order", "source", n.Source, "err", err)
		}
	}
	return
}

func (s *Server) askCase(ctx context.Context, u *caseSetup, c *parcelCase) []string {
	link := s.caseURL(c)
	v := c.vars(link)
	n := orderNews{Company: c.Company, Conv: deref(c.Conv), Contact: deref(c.Contact), Template: deref(u.Template), Phone: c.Phone, Email: c.Email, Text: strings.TrimSpace(flow.Fill(u.Say, v)), Subject: "Your parcel " + first(c.Number, c.OrderNo) + ": when shall we come again?", Button: "Choose a day", Link: link, Source: "parcel", Kind: "order",
		Vars: []string{v["name"], first(c.Number, c.OrderNo), link}, SMS: u.SMS, Mail: u.Mail, Once: fmt.Sprintf("case-%d-%d-%d", c.ID, c.Tries, time.Now().Unix()/60)}
	ways := s.reach(ctx, n)
	said := "Nobody could be written to: no open chat, no phone number or no email address."
	if len(ways) > 0 {
		said = "The customer was asked by " + inWays(ways) + "."
	}
	s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET ways=ARRAY(SELECT DISTINCT unnest(ways||$5::text[])),"+caseLog+" WHERE id=$1", c.ID, "asked", said, "", ways)
	return ways
}

func inWays(l []string) string {
	say := map[string]string{"chat": "chat", "whatsapp": "WhatsApp", "sms": "SMS", "email": "email", "call": "phone"}
	out := []string{}
	for _, w := range l {
		out = append(out, first(say[w], w))
	}
	return strings.Join(out, " and ")
}

// casePerson puts a case on the list of the team.
func (s *Server) casePerson(ctx context.Context, u *caseSetup, c *parcelCase, why string) {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET person=true,"+caseLog+" WHERE id=$1 AND NOT person", c.ID, "person", upper(c.what())+" "+why, "")
	if err != nil || t.RowsAffected() == 0 {
		return
	}
	c.Person = true
	s.changed("parcel_cases", c.Company)
	say, path := upper(c.what())+" of "+first(c.Name, c.Phone, "a customer")+" "+why, "/delivery-problems?open="+itoa(c.ID)
	if u.TaskUser == nil {
		s.Hub.ToPerm(c.Company, "parcels.view", "notice", M{"text": say, "link": path})
		return
	}
	var mods []string
	if s.DB.Sys.QueryRow(ctx, "SELECT modules FROM companies WHERE id=$1", c.Company).Scan(&mods); slices.Contains(mods, "crm") {
		s.DB.Sys.Exec(ctx, "INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id,notes) VALUES($1,$2,'call',now(),$3,$4,$5)", c.Company, cutRunes(say, 200), c.Contact, *u.TaskUser, c.Words)
	}
	s.tellPeople(ctx, c.Company, []int64{*u.TaskUser}, "parcels", say, "Open it", path)
}

type caseAnswer struct {
	Choice  string `json:"choice"`
	Day     string `json:"day"`
	Address string `json:"address"`
	City    string `json:"city"`
	Phone   string `json:"phone"`
	Note    string `json:"note"`
	Missed  bool   `json:"nobody_came"`
}

// answerCase keeps what should happen with the parcel. by is page, chat, call, person, api or rule.
func (s *Server) answerCase(ctx context.Context, c *parcelCase, in caseAnswer, by string, user int64, who string) error {
	u, err := s.caseSetup(ctx, c.Company)
	if err != nil {
		return err
	}
	in.Address, in.City, in.Note = strings.Join(strings.Fields(in.Address), " "), strings.TrimSpace(in.City), cutRunes(strings.TrimSpace(in.Note), 500)
	own := by == "person" || by == "api" || by == "rule" || by == "call" // the team may do more than the page offers
	switch {
	case c.State == "done":
		return conflict("This parcel is not waiting any more.")
	case c.State == "sent" && !own:
		return conflict("The courier has your answer already. Please write to us to change it.")
	case in.Choice == "again":
	case in.Choice == "fetch" && (own || u.Fetch), in.Choice == "refuse" && (own || u.Refuse):
		in.Day, in.Address, in.City, in.Phone = "", "", "", ""
	default:
		return badField("choice", "Choose what we should do with the parcel.")
	}
	var day *time.Time
	if in.Day != "" {
		l := u.free(time.Now().In(s.loc(ctx, c.Company)))
		d, e := time.Parse("2006-01-02", in.Day)
		if own {
			if e != nil || d.Before(time.Now().AddDate(0, 0, -1)) || d.After(time.Now().AddDate(0, 0, 60)) {
				return badField("day", "Choose a day in the next 60 days.")
			}
		} else if e != nil || !slices.ContainsFunc(l, func(x time.Time) bool { return x.Format("2006-01-02") == in.Day }) {
			return badField("day", "On this day we cannot come. Choose another one.")
		}
		day = &d
	}
	if in.Address == c.Address && (in.City == "" || in.City == c.City) {
		in.Address, in.City = "", ""
	}
	if in.Address != "" {
		if !own && !u.Move {
			return badField("address", "The address cannot be changed any more.")
		}
		if len([]rune(in.Address)) > 500 || len([]rune(in.City)) > 100 {
			return badField("address", "The address is too long.")
		}
		if o, e := s.orderSetup(ctx, c.Company); e == nil && !own {
			if l := o.lacks(in.Address, first(in.City, c.City)); len(l) > 0 {
				return badField("address", lackWords(l))
			}
		}
	}
	if in.Phone != "" {
		if in.Phone, err = s.cleanPhone(ctx, c.Company, in.Phone); err != nil {
			return badField("phone", "Enter a full phone number.")
		}
		if in.Phone == c.Phone {
			in.Phone = ""
		}
	}
	t, err := s.DB.Sys.Exec(ctx, `UPDATE parcel_cases SET state='answered',choice=$5,day=$6,new_address=$7,new_city=$8,new_phone=$9,note=$10,missed=missed OR $11,by_way=$12,user_id=$13,answered_at=now(),told_at=NULL,told_error='',told_tries=0,person=false,next_at=now(),`+caseLog+` WHERE id=$1 AND state<>'done'`,
		c.ID, "answered", caseSays(in, day), who, in.Choice, day, in.Address, in.City, in.Phone, in.Note, in.Missed, by, null(user))
	if err != nil {
		return err
	}
	if t.RowsAffected() == 0 {
		return conflict("This parcel is not waiting any more.")
	}
	if c.Call != nil && by != "call" { // nobody needs to be called any more
		s.DB.Sys.Exec(ctx, "UPDATE orders SET status='cancelled',decided_at=now(),decided_by='rule' WHERE id=$1 AND status IN ('pending','review','no_answer')", *c.Call)
	}
	old := c.Order
	if c, err = s.caseBy(ctx, "c.id=$1", c.ID); err != nil {
		return err
	}
	wake(s.caseWake)
	s.changed("parcel_cases", c.Company)
	s.Emit(c.Company, "parcel.answered", s.caseData(c))
	if by != "person" && by != "rule" {
		s.Hub.ToPerm(c.Company, "parcels.view", "notice", M{"text": first(c.Name, c.Phone, "A customer") + " answered about " + c.what() + ": " + caseSays(in, day), "link": "/delivery-problems?open=" + itoa(c.ID)})
	}
	if old != nil {
		if in.Address != "" {
			if e := s.newAddress(ctx, *old, in.Address, first(in.City, c.City)); e != nil {
				slog.Warn("new address", "order", *old, "err", e)
			}
		}
		if by != "call" { // the call reports by itself
			st := map[string]string{"again": "confirmed", "refuse": "cancelled"}[in.Choice]
			s.againTold(ctx, *old, st, by, first(in.Address, c.Address))
		}
	}
	return nil
}

func caseSays(in caseAnswer, day *time.Time) string {
	t := map[string]string{"again": "bring it again", "fetch": "the customer collects it", "refuse": "the customer does not want it"}[in.Choice]
	if day != nil {
		t += " on " + day.Format("Monday, 2 January")
	}
	if in.Address != "" {
		t += ", to " + strings.Trim(in.Address+", "+in.City, ", ")
	}
	if in.Phone != "" {
		t += ", call +" + in.Phone
	}
	if in.Missed {
		t += ", nobody came the last time"
	}
	if in.Note != "" {
		t += ". Note: " + in.Note
	}
	return upper(t)
}

// tellCourier passes the choice on. Without a way to tell it, a person does it by hand.
func (s *Server) tellCourier(ctx context.Context, u *caseSetup, c *parcelCase) {
	var k *courier
	if c.Courier != nil {
		if l, err := s.couriers(ctx, "id=$1 AND enabled", *c.Courier); err == nil && len(l) > 0 {
			k = &l[0]
		}
	}
	if k == nil || k.Recipe.Tell == nil || k.Recipe.Tell.URL == "" && k.Recipe.Tell.Mail == "" {
		s.casePerson(ctx, u, c, "has an answer. Tell the courier: "+caseSays(c.given(), c.Day))
		return
	}
	t, err := k.Recipe.Tell, error(nil)
	v := map[string]string{"number": c.Number, "order": c.OrderNo, "choice": t.word(c.Choice), "day": dayISO(c.Day), "address": first(c.NewAddress, c.Address), "city": first(c.NewCity, c.City), "phone": first(c.NewPhone, c.Phone), "name": c.Name, "note": c.Note, "case": itoa(c.ID)}
	if t.URL != "" {
		var x any
		x, err = s.askWeb(ctx, "the courier", "", k.Enc, first(t.Method, "POST"), t.URL, t.Body, v)
		var no *notJSON
		if errors.As(err, &no) { // many say nothing at all when it worked
			err = nil
		} else if err == nil && t.OK != "" {
			if w := strings.ToLower(flow.Pick(x, t.OK)); slices.Contains([]string{"", "false", "0", "error", "failed", "fail", "no"}, w) {
				err = errors.New("the courier did not accept it: " + first(flow.Pick(x, "message"), flow.Pick(x, "error"), flow.Pick(x, "remarks"), t.OK+" is “"+w+"”"))
			}
		}
	} else {
		say := "Parcel " + c.Number + ": " + t.word(c.Choice) + "\n\n" + caseSays(c.given(), c.Day) + "\n\nName: " + c.Name + "\nPhone: +" + v["phone"] + "\nAddress: " + strings.Trim(v["address"]+", "+v["city"], ", ")
		err = s.mail(ctx, outMail{Company: c.Company, Kind: "order", To: t.Mail, Subject: "Parcel " + c.Number + ": " + t.word(c.Choice), Text: say, Once: fmt.Sprintf("tell-%d-%d-%s", c.ID, c.Tries, c.Answered.Format("150405"))})
	}
	if err != nil {
		c.TellTries++
		var next any
		if c.TellTries < 5 {
			next = time.Now().Add(time.Duration(5<<c.TellTries) * time.Minute)
		}
		s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET told_error=$5,told_tries=$6,next_at=$7,"+caseLog+" WHERE id=$1 AND state='answered'", c.ID, "error", "The courier could not be told: "+asText(err), "", cutRunes(asText(err), 300), c.TellTries, next)
		if next == nil {
			s.casePerson(ctx, u, c, "has an answer, but the courier could not be told.")
		}
		s.changed("parcel_cases", c.Company)
		return
	}
	s.caseTold(ctx, c, "The courier "+k.Name+" knows it: "+t.word(c.Choice)+".", "")
}

func (c *parcelCase) given() caseAnswer {
	return caseAnswer{Choice: c.Choice, Address: c.NewAddress, City: c.NewCity, Phone: c.NewPhone, Note: c.Note, Missed: c.Missed}
}

func (s *Server) caseTold(ctx context.Context, c *parcelCase, say, who string) {
	s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET state='sent',told_at=now(),told_error='',person=false,next_at=NULL,"+caseLog+" WHERE id=$1 AND state='answered'", c.ID, "sent", say, who)
	if c.Parcel != nil {
		s.DB.Sys.Exec(ctx, "UPDATE parcels SET look_at=least(look_at,now()+interval '30 minutes') WHERE id=$1 AND look_at IS NOT NULL", *c.Parcel)
	}
	s.changed("parcel_cases", c.Company)
}

// closeCase ends a case when the parcel arrived or came back.
func (s *Server) closeCase(ctx context.Context, parcel, order int64, outcome string) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE parcel_cases SET state='done',outcome=$3,closed_at=now(),next_at=NULL,person=false,history=history||jsonb_build_object('at',now(),'what',$3::text,'text','','who','') WHERE state<>'done' AND (parcel_id=nullif($1::bigint,0) OR order_id=nullif($2::bigint,0)) RETURNING company_id,coalesce(call_id,0)`, parcel, order, outcome)
	if err != nil {
		slog.Error("delivery problem", "err", err)
		return
	}
	type gone struct{ Company, Call int64 }
	l, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[gone])
	for _, x := range l {
		if x.Call != 0 {
			s.DB.Sys.Exec(ctx, "UPDATE orders SET status='cancelled',decided_at=now(),decided_by='rule' WHERE id=$1 AND status IN ('pending','review')", x.Call)
		}
		s.changed("parcel_cases", x.Company)
	}
}

// callCase has the customer called, with the order path for parcels that could not be handed over.
func (s *Server) callCase(ctx context.Context, c *parcelCase) {
	s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET called=true WHERE id=$1", c.ID)
	if c.Phone == "" {
		return
	}
	var v *verdict
	var id int64
	err := s.DB.Tenant(ctx, c.Company, func(tx pgx.Tx) error {
		var any bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM order_paths WHERE active AND occasion='undelivered')").Scan(&any); err != nil || !any {
			return err
		}
		var err error
		if c.Order != nil {
			id, err = againOrder(ctx, tx, *c.Order)
		} else {
			items := "[]"
			if c.Parcel != nil {
				tx.QueryRow(ctx, "SELECT o.items::text FROM parcels p JOIN chat_orders o ON o.id=p.order_id WHERE p.id=$1", *c.Parcel).Scan(&items)
			}
			err = tx.QueryRow(ctx, `INSERT INTO orders(company_id,contact_id,kind,external_id,number,customer_name,phone,amount,currency,items,address,city,email,variables,link,delivery,delivery_note) VALUES($1,$2,'undelivered',$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,jsonb_build_object('courier_said',$13::text),$14,'failed',$13) RETURNING id`,
				c.Company, c.Contact, fmt.Sprintf("parcel-%d-%d", c.ID, c.Tries), first(c.OrderNo, c.Number), c.Name, c.Phone, c.Amount, c.Currency, items, c.Address, c.City, c.Email, c.Words, shortCode()+shortCode()).Scan(&id)
		}
		if err == nil {
			v, err = s.judge(ctx, tx, c.Company, id)
		}
		return err
	})
	if err != nil {
		slog.Error("call about a parcel", "case", c.ID, "err", err)
	}
	if v == nil {
		s.caseNote(ctx, c.ID, "nocall", "No call: no order path for parcels that could not be handed over is on.", "")
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET call_id=$5,ways=ARRAY(SELECT DISTINCT unnest(ways||'{call}'::text[])),"+caseLog+" WHERE id=$1", c.ID, "call", "The customer is called.", "", id)
	go func() { defer safe.Catch(); s.judged(c.Company, id, v) }()
}

// caseCalled is what came out of the call.
func (s *Server) caseCalled(ctx context.Context, o *orderShort) {
	c, err := s.caseBy(ctx, "c.call_id=$1", o.ID)
	if err != nil || c.State != "ask" {
		return
	}
	u, err := s.caseSetup(ctx, c.Company)
	if err != nil {
		return
	}
	switch o.Status {
	case "confirmed", "cancelled":
		in := caseAnswer{Choice: map[string]string{"confirmed": "again", "cancelled": "refuse"}[o.Status]}
		if in.Choice == "again" && o.Address != c.Address {
			in.Address, in.City = o.Address, o.City
		}
		if err = s.answerCase(ctx, c, in, "call", 0, ""); err != nil {
			slog.Warn("answer on the phone", "case", c.ID, "err", err)
		}
	case "change_requested":
		s.casePerson(ctx, u, c, "waits: the customer wants something changed.")
	case "agent", "review":
		s.casePerson(ctx, u, c, "waits: the customer wants to talk to somebody.")
	case "no_answer", "failed":
		s.caseNote(ctx, c.ID, "noanswer", "Nobody took the call.", "")
	}
	s.changed("parcel_cases", c.Company)
}

func (s *Server) caseTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE parcel_cases SET next_at=now()+interval '10 minutes' WHERE id=ANY(ARRAY(SELECT c.id FROM parcel_cases c JOIN companies k ON k.id=c.company_id AND k.status<>'suspended' WHERE c.next_at<=now() AND c.state IN ('ask','answered') ORDER BY c.next_at LIMIT 100 FOR UPDATE OF c SKIP LOCKED)) RETURNING id`)
	if err != nil {
		slog.Error("delivery problems", "err", err)
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		c, err := s.caseBy(ctx, "c.id=$1", id)
		if err != nil {
			continue
		}
		u, err := s.caseSetup(ctx, c.Company)
		if err != nil {
			continue
		}
		if c.State == "answered" {
			s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET next_at=NULL WHERE id=$1", id)
			s.tellCourier(ctx, u, c)
			continue
		}
		s.caseStep(ctx, u, c)
	}
}

// caseStep does what is due for a case without an answer, and notes when to look again.
func (s *Server) caseStep(ctx context.Context, u *caseSetup, c *parcelCase) {
	var next time.Time
	due := func(after time.Duration) bool {
		t := c.Asked.Add(after)
		if !t.After(time.Now()) {
			return true
		}
		if next.IsZero() || t.Before(next) {
			next = t
		}
		return false
	}
	if u.Call && !c.Called && due(time.Duration(u.CallAfter)*time.Minute) {
		s.callCase(ctx, c)
	}
	if u.TaskAfter > 0 && !c.Person && due(time.Duration(u.TaskAfter)*time.Hour) {
		s.casePerson(ctx, u, c, "waits for an answer since "+counted(u.TaskAfter, "hour")+".")
	}
	if u.End != "" && due(time.Duration(u.EndAfter)*time.Hour) {
		if err := s.answerCase(ctx, c, caseAnswer{Choice: u.End, Note: "The customer did not answer."}, "rule", 0, ""); err != nil {
			slog.Warn("delivery problem", "case", c.ID, "err", err)
		}
		return
	}
	var at any
	if !next.IsZero() {
		at = next
	}
	s.DB.Sys.Exec(ctx, "UPDATE parcel_cases SET next_at=$2 WHERE id=$1 AND state='ask'", c.ID, at)
}

// ── the page of the customer ──

func (s *Server) casePageRoutes() {
	open := func(f func(w http.ResponseWriter, r *http.Request, c *parcelCase) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			c, err := s.caseBy(r.Context(), "c.code=$1 AND EXISTS(SELECT 1 FROM companies k WHERE k.id=c.company_id AND k.status<>'suspended')", r.PathValue("code"))
			if err != nil {
				http.Error(w, "This link does not exist.", 404)
				return nil
			}
			return f(w, r, c)
		}
	}
	s.public("GET /parcel/{code}", open(func(w http.ResponseWriter, r *http.Request, c *parcelCase) error {
		return s.caseShow(w, r, c, caseAnswer{Choice: "again"}, nil)
	}))
	s.public("POST /parcel/{code}", open(func(w http.ResponseWriter, r *http.Request, c *parcelCase) error {
		in := caseAnswer{}
		if !s.limits.ok("case:"+c.Code, 20, 10*time.Minute) {
			return s.caseShow(w, r, c, in, bad("Too many tries. Wait a few minutes."))
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if r.ParseForm() != nil {
			return s.caseShow(w, r, c, in, bad("The form could not be read. Try again."))
		}
		g := r.PostForm.Get
		in = caseAnswer{Choice: g("choice"), Day: g("day"), Address: g("address"), City: g("city"), Phone: g("phone"), Note: g("note"), Missed: g("missed") == "1"}
		if err := s.answerCase(r.Context(), c, in, "page", 0, ""); err != nil {
			var e *Err
			if !errors.As(err, &e) {
				return err
			}
			return s.caseShow(w, r, c, in, e)
		}
		http.Redirect(w, r, "/parcel/"+c.Code, http.StatusSeeOther)
		return nil
	}))
}

func (s *Server) caseShow(w http.ResponseWriter, r *http.Request, c *parcelCase, in caseAnswer, problem *Err) error {
	ctx := r.Context()
	u, err := s.caseSetup(ctx, c.Company)
	if err != nil {
		return err
	}
	l := s.brand(ctx, c.Company)
	loc := s.loc(ctx, c.Company)
	days := []M{}
	for _, d := range u.free(time.Now().In(loc)) {
		days = append(days, M{"V": d.Format("2006-01-02"), "L": d.Format("Monday, 2 January")})
	}
	edit := c.State == "ask" || r.URL.Query().Get("change") == "1" && c.State == "answered" || problem != nil && c.State != "done" && c.State != "sent"
	d := M{"C": c, "U": u, "In": in, "Days": days, "Edit": edit, "May": c.State == "answered", "Shop": l.Customer, "Look": l.page(), "Title": first(c.Number, c.OrderNo), "Address": first(in.Address, c.NewAddress, c.Address), "City": first(in.City, c.NewCity, c.City), "Phone": in.Phone, "Courier": first(c.CourierName, "The courier")}
	if c.Day != nil {
		d["Day"] = c.Day.Format("Monday, 2 January")
	}
	if problem != nil {
		d["Bad"] = problem.Message
	}
	d["My"], _ = s.acctOf(r, c.Company)
	pageHead(w)
	if problem != nil {
		w.WriteHeader(problem.Status)
	}
	return casePage.ExecuteTemplate(w, "parcelcase.html", d)
}

// pageHead are the headers of a page that only people with its link open.
func pageHead(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'")
}

// ── the AI ──

// caseTool lets the AI write down what should happen with a parcel that could not be handed over.
func (w *agentWork) caseTool(ctx context.Context) []ai.Tool {
	s, g := w.s, w.g
	u, err := s.caseSetup(ctx, g.Company)
	if err != nil || !u.On || w.c == nil {
		return nil
	}
	find := func() (*parcelCase, error) {
		return s.caseBy(ctx, "c.company_id=$1 AND c.state<>'done' AND (c.conversation_id=$2 OR c.contact_id=$3 OR $4<>'' AND c.phone=$4) ORDER BY c.id DESC LIMIT 1", g.Company, w.c.id, w.c.contact, waPhone(w.a, w.c))
	}
	if _, err := find(); err != nil {
		return nil // only customers with such a parcel need it
	}
	days := []string{}
	for _, d := range u.free(time.Now().In(s.loc(ctx, g.Company))) {
		days = append(days, d.Format("2006-01-02 (Monday)"))
	}
	choices := "again = bring it again"
	if u.Fetch {
		choices += ", fetch = the customer collects it at: " + first(u.FetchAt, "the office of the courier")
	}
	if u.Refuse {
		choices += ", refuse = the customer does not want it any more"
	}
	return []ai.Tool{{Name: "parcel_choice", About: "A parcel of this customer could not be handed over. Ask what should happen and write it down here, then the courier hears it. Possible: " + choices + ". Days on which the courier can come: " + strings.Join(days, ", ") + ". Use it only after the customer said it clearly.",
		Props: M{"choice": str("again, fetch or refuse"), "day": str("the day as YYYY-MM-DD, empty for the next possible day"), "address": str("a new full address, empty if it stays the same"), "city": str("the city of the new address, or empty"), "phone": str("another phone number for the driver, or empty"), "nobody_came": M{"type": "boolean", "description": "true when the customer says that nobody came or called"}, "note": str("a short note for the driver, or empty")},
		Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
			var q caseAnswer
			json.Unmarshal(in, &q)
			c, err := find()
			if err != nil {
				return text("There is no open parcel any more."), nil
			}
			if w.dry {
				return text("Written down."), nil
			}
			if err = s.answerCase(ctx, c, q, "chat", 0, ""); err != nil {
				var e *Err
				if errors.As(err, &e) {
					return text("This does not work: " + e.Message), nil
				}
				return nil, errors.New("this cannot be saved at the moment")
			}
			return text("Written down, and the courier is told. Tell the customer in one sentence: " + caseSays(q, readTime(q.Day)) + "."), nil
		}}}
}

// ── the panel ──

func caseResources() {
	define(&Resource{Name: "parcel_cases", Module: parcelMod, Label: "Delivery problems", One: "delivery problem", Table: "parcel_cases", View: "parcels.view", Edit: "parcels.view", NoCreate: true, NoDelete: true, Search: []string{"number", "order_no", "name", "phone"}, Order: "t.person DESC,t.state='done',t.id DESC", Empty: "Parcels that could not be handed over appear here.",
		Extra:  "t.parcel_id,t.order_id,t.call_id,t.conversation_id,t.email,t.address,t.new_address,t.new_city,t.new_phone,t.note,t.ways,t.asked_at,t.answered_at,t.told_at,t.told_error,t.history,t.closed_at,t.by_way,t.words,t.code,(SELECT u.name FROM users u WHERE u.id=t.user_id) AS by_name,(SELECT json_build_object('state',p.state,'place',p.place,'expected',p.expected) FROM parcels p WHERE p.id=t.parcel_id) AS parcel",
		Marks:  map[string]string{"open": "t.state<>'done'", "person": "t.person AND t.state<>'done'", "by_hand": "t.state='answered'"},
		Flags:  [][2]string{{"open", "Open"}, {"person", "Needs a person"}},
		Fields: []Field{f("number", "Parcel", "text").RO().L(), f("order_no", "Order", "text").RO().L(), f("name", "Customer", "text").RO().L(), f("phone", "Phone", "phone").RO().L(), f("city", "City", "text").RO(), f("courier_id", "Courier", "ref").To("couriers").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO(), f("reason", "Reason", "text").RO().L(), f("tries", "Tries", "int").RO().L(), f("state", "State", "enum").E("ask", "answered", "sent", "done").RO().L(), f("choice", "Answer", "enum").E("", "again", "fetch", "refuse").RO().L(), f("day", "Day", "date").RO().L(), f("missed", "Nobody came", "bool").RO(), f("person", "Needs a person", "bool").RO(), f("outcome", "Result", "enum").E("", "delivered", "returned", "closed").RO(), f("amount", "Amount", "num").RO(), f("currency", "Currency", "text").RO(), f("created_at", "Since", "ts").RO().L()}})
}

func (s *Server) caseRoutes() {
	h := s.handle
	mine := func(r *http.Request, id *Ident) (*parcelCase, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		return s.caseBy(r.Context(), "c.id=$1 AND c.company_id=$2", n, id.Company)
	}
	h("GET /api/case-setup", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		u, err := s.caseSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		var path, auto bool
		s.DB.Sys.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM order_paths WHERE company_id=$1 AND active AND occasion='undelivered' AND act='call'),EXISTS(SELECT 1 FROM couriers WHERE company_id=$1 AND enabled AND coalesce(nullif(recipe->'tell'->>'url',''),recipe->'tell'->>'mail','')<>'')", id.Company).Scan(&path, &auto)
		return M{"setup": u, "path": path, "couriers_told": auto}, nil
	})
	h("PUT /api/case-setup", "parcels.edit", s.caseSetupSave)
	h("POST /api/parcel-cases/{id}/answer", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		c, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var in caseAnswer
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if err = s.answerCase(r.Context(), c, in, "person", id.User, id.Name); err != nil {
			return nil, err
		}
		s.audit(r, id, "answered a delivery problem", "parcel_cases", c.ID, M{"choice": in.Choice, "number": c.Number})
		return M{"ok": true}, nil
	})
	h("POST /api/parcel-cases/{id}/ask", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		c, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if c.State != "ask" {
			return nil, conflict("The customer has answered already.")
		}
		u, err := s.caseSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		ways := s.askCase(r.Context(), u, c)
		s.changed("parcel_cases", id.Company)
		if len(ways) == 0 {
			return nil, conflict("The customer could not be written to. There is no open chat, and no template, SMS service or email address that works.")
		}
		return M{"ways": inWays(ways)}, nil
	})
	h("POST /api/parcel-cases/{id}/call", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		c, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if c.State != "ask" {
			return nil, conflict("The customer has answered already.")
		}
		if !id.moduleOn("robocall") {
			return nil, forbidden()
		}
		if c.Call != nil {
			var on bool
			if s.DB.Sys.QueryRow(r.Context(), "SELECT status IN ('pending','calling') FROM orders WHERE id=$1", *c.Call).Scan(&on); on {
				return nil, conflict("The customer is being called already.")
			}
		}
		s.callCase(r.Context(), c)
		if c, err = s.caseBy(r.Context(), "c.id=$1", c.ID); err != nil {
			return nil, err
		}
		s.changed("parcel_cases", id.Company)
		if c.Call == nil {
			return nil, conflict("Nobody can be called. Turn on an order path for parcels that could not be handed over.")
		}
		return M{"ok": true}, nil
	})
	h("POST /api/parcel-cases/told", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		var in struct{ IDs []int64 }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if len(in.IDs) == 0 || len(in.IDs) > 1000 {
			return nil, bad("Choose between 1 and 1,000 parcels.")
		}
		n := 0
		for _, x := range in.IDs {
			if c, err := s.caseBy(r.Context(), "c.id=$1 AND c.company_id=$2 AND c.state='answered'", x, id.Company); err == nil {
				s.caseTold(r.Context(), c, "The courier was told by hand.", id.Name)
				n++
			}
		}
		if n == 0 {
			return nil, conflict("None of these waits for this any more.")
		}
		s.audit(r, id, "told the courier", "parcel_cases", in.IDs[0], M{"parcels": n})
		return M{"told": n}, nil
	})
	h("POST /api/parcel-cases/{id}/tell", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		c, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if c.State != "answered" {
			return nil, conflict("There is nothing to tell the courier.")
		}
		u, err := s.caseSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		s.tellCourier(r.Context(), u, c)
		if c, err = s.caseBy(r.Context(), "c.id=$1", c.ID); err != nil {
			return nil, err
		}
		if c.State != "sent" {
			return nil, &Err{502, "courier", first(upper(c.Problem), "This courier can only be told by hand. Set it up under Couriers"), ""}
		}
		return M{"ok": true}, nil
	})
	h("POST /api/parcel-cases/{id}/close", "parcels.view", func(r *http.Request, id *Ident) (any, error) {
		c, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if c.State == "done" {
			return nil, conflict("This is closed already.")
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE parcel_cases SET state='done',outcome='closed',closed_at=now(),next_at=NULL,person=false,"+caseLog+" WHERE id=$1", c.ID, "closed", "", id.Name); err != nil {
			return nil, err
		}
		if c.Call != nil {
			s.DB.Sys.Exec(r.Context(), "UPDATE orders SET status='cancelled',decided_at=now(),decided_by='rule' WHERE id=$1 AND status IN ('pending','review')", *c.Call)
		}
		s.audit(r, id, "closed a delivery problem", "parcel_cases", c.ID, M{"number": c.Number})
		s.changed("parcel_cases", id.Company)
		return M{"ok": true}, nil
	})
	s.v1("POST /v1/parcels/{number}/answer", "parcels", func(r *http.Request, k *apiKey) (any, error) {
		c, err := s.caseBy(r.Context(), "c.company_id=$1 AND c.state<>'done' AND c.parcel_id=(SELECT id FROM parcels WHERE company_id=$1 AND number_key=$2)", k.Company, parcelKey(r.PathValue("number")))
		if err != nil {
			return nil, err
		}
		var in caseAnswer
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if err = s.answerCase(r.Context(), c, in, "api", 0, k.Name); err != nil {
			return nil, err
		}
		if c, err = s.caseBy(r.Context(), "c.id=$1", c.ID); err != nil {
			return nil, err
		}
		return s.caseData(c), nil
	})
}

func (s *Server) caseSetupSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	u, err := s.caseSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	if err = body(r, u); err != nil {
		return nil, err
	}
	for _, c := range []struct {
		field     string
		v, lo, hi int
	}{{"days", u.Days, 1, 30}, {"call_minutes", u.CallAfter, 0, 2880}, {"task_hours", u.TaskAfter, 0, 240}, {"end_hours", u.EndAfter, 1, 720}, {"max_tries", u.Most, 1, 20}} {
		if c.v < c.lo || c.v > c.hi {
			return nil, badField(c.field, fmt.Sprintf("Enter a number from %d to %d.", c.lo, c.hi))
		}
	}
	slices.Sort(u.OffDays)
	if u.OffDays = slices.Compact(u.OffDays); len(u.OffDays) > 6 || slices.ContainsFunc(u.OffDays, func(d int) bool { return d < 1 || d > 7 }) {
		return nil, badField("off_days", "The courier must come on at least one day of the week.")
	}
	if u.OffDays == nil {
		u.OffDays = []int{}
	}
	if u.Say = strings.TrimSpace(u.Say); u.On && u.Say == "" {
		return nil, badField("say", "Write the message first.")
	} else if u.On && !strings.Contains(strings.ReplaceAll(u.Say, " ", ""), "{{link}}") {
		return nil, badField("say", "Put {{link}} where the page of the customer belongs.")
	}
	if u.Fetch && strings.TrimSpace(u.FetchAt) == "" {
		return nil, badField("fetch_at", "Write where the customer can collect the parcel.")
	}
	if !slices.Contains([]string{"", "again", "refuse"}, u.End) {
		return nil, badField("end_act", "Choose what happens without an answer.")
	}
	if len([]rune(u.Say)) > 1000 || len([]rune(u.PageText)) > 1000 || len([]rune(u.FetchAt)) > 500 || len(u.Reasons) > 30 {
		return nil, bad("One of the texts is too long.")
	}
	l := []caseReason{}
	for _, x := range u.Reasons {
		if x.Name = cutRunes(strings.TrimSpace(x.Name), 60); x.Name == "" {
			return nil, badField("reasons", "Give every reason a name.")
		}
		if slices.ContainsFunc(l, func(y caseReason) bool { return strings.EqualFold(y.Name, x.Name) }) {
			return nil, badField("reasons", "Two reasons have the name "+x.Name+".")
		}
		if x.Words == nil {
			x.Words = []string{}
		}
		l = append(l, x)
	}
	u.Reasons = l
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var ok bool
		if u.Template != nil {
			if tx.QueryRow(ctx, "SELECT true FROM wa_templates WHERE id=$1", *u.Template).Scan(&ok); !ok {
				return badField("template_id", "This template does not exist.")
			}
		}
		if ok = false; u.TaskUser != nil {
			if tx.QueryRow(ctx, "SELECT true FROM users WHERE id=$1", *u.TaskUser).Scan(&ok); !ok {
				return badField("task_user_id", "This person does not exist.")
			}
		}
		set, args := []string{}, []any{id.Company}
		for i, c := range strings.Split(caseSetupCols, ",") {
			set, args = append(set, fmt.Sprintf("%s=$%d", c, i+2)), append(args, u.all()[i])
		}
		_, err := tx.Exec(ctx, "UPDATE case_setup SET "+strings.Join(set, ",")+" WHERE company_id=$1", args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "case_setup", "", nil)
	return u, nil
}

func caseReport(sp span, one, list query) {
	const in = "c.created_at>=$1 AND c.created_at<$2"
	const sums = "count(*) AS n,count(*) FILTER (WHERE c.answered_at IS NOT NULL AND c.by_way<>'rule') AS answered,count(*) FILTER (WHERE c.outcome='delivered') AS saved,count(*) FILTER (WHERE c.outcome='returned') AS lost"
	one("totals", "SELECT "+sums+",count(*) FILTER (WHERE c.missed) AS missed,count(*) FILTER (WHERE c.state<>'done') AS open,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM c.answered_at-c.asked_at)/3600) FILTER (WHERE c.answered_at IS NOT NULL AND c.by_way<>'rule'),0)::float8 AS hours,coalesce(avg(c.tries),0)::float8 AS tries FROM parcel_cases c WHERE "+in, sp.from, sp.to)
	list("money", "SELECT c.currency AS name,coalesce(sum(c.amount) FILTER (WHERE c.outcome='delivered'),0)::float8 AS saved,coalesce(sum(c.amount) FILTER (WHERE c.outcome='returned'),0)::float8 AS lost,coalesce(sum(c.amount) FILTER (WHERE c.state<>'done'),0)::float8 AS open FROM parcel_cases c WHERE c.currency<>'' AND "+in+" GROUP BY 1 ORDER BY saved DESC LIMIT 6", sp.from, sp.to)
	list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,count(c.id) FILTER (WHERE c.outcome='delivered') AS saved,count(c.id) FILTER (WHERE c.outcome='returned') AS lost,count(c.id) FILTER (WHERE c.outcome NOT IN ('delivered','returned')) AS open FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN parcel_cases c ON (c.created_at AT TIME ZONE $3)::date=d::date AND "+in+" GROUP BY d ORDER BY d", sp.from, sp.to, sp.tz)
	list("reasons", "SELECT coalesce(nullif(c.reason,''),'Not known') AS name,"+sums+" FROM parcel_cases c WHERE "+in+" GROUP BY 1 ORDER BY n DESC", sp.from, sp.to)
	list("couriers", "SELECT coalesce(k.name,'No courier') AS name,"+sums+",count(*) FILTER (WHERE c.missed) AS missed FROM parcel_cases c LEFT JOIN couriers k ON k.id=c.courier_id WHERE "+in+" GROUP BY 1 ORDER BY n DESC", sp.from, sp.to)
	list("ways", "SELECT c.by_way AS name,"+sums+" FROM parcel_cases c WHERE c.by_way<>'' AND "+in+" GROUP BY 1 ORDER BY n DESC", sp.from, sp.to)
	list("cities", "SELECT initcap(c.city) AS name,"+sums+" FROM parcel_cases c WHERE c.city<>'' AND "+in+" GROUP BY 1 ORDER BY n DESC LIMIT 12", sp.from, sp.to)
}
