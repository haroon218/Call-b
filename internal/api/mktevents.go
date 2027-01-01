package api

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/ics"
	"github.com/haroon218/call-b/internal/qr"
	"github.com/haroon218/call-b/internal/secure"
)

// Events: a page where people register, a ticket for each of them, a list for the door, and what happened afterwards.

//go:embed event.html
var eventFiles embed.FS
var eventTmpl = template.Must(template.New("event.html").Funcs(template.FuncMap{"seq": func(a, b int) (l []int) {
	for ; a <= b; a++ {
		l = append(l, a)
	}
	return
}}).ParseFS(eventFiles, "event.html"))

const (
	evSee  = "outreach.view|meta.edit"
	evEdit = "outreach.edit|meta.edit"
	evDoor = "events.door|" + evEdit
	payMod = talkMod + "|crm|robocall|" + smsMod + "|" + sellerMod

	joinEarly = 30 * time.Minute // the room of an online event opens so long before
)

func eventResources() {
	const n = "(SELECT count(*) FROM mkt_event_people x WHERE x.event_id=t.id AND "
	const heads = "(SELECT coalesce(sum(1+x.guests),0) FROM mkt_event_people x WHERE x.event_id=t.id AND "
	define(&Resource{Name: "mkt_events", Module: mktMod, Label: "Events", One: "event", Table: "mkt_events", View: evSee + "|events.door", Edit: evEdit, Search: []string{"name", "place", "address"}, Order: "t.starts_at DESC,t.id DESC", Empty: "An opening, a workshop, a webinar: make a page for it and see who comes.",
		Extra: "t.code,t.untold,t.cancel_words,t.ends_at<now() AS over,event_taken(t.id) AS taken," + n + "x.state='coming') AS coming," + n + "x.state='waiting') AS waiting," + n + "x.state='unpaid') AS unpaid," + n + "x.came_at IS NOT NULL) AS came," + heads + "x.came_at IS NOT NULL) AS came_heads,(SELECT coalesce(sum(x.paid),0)::float8 FROM mkt_event_people x WHERE x.event_id=t.id) AS money",
		Marks: map[string]string{"coming": "t.ends_at>now() AND t.state<>'cancelled'", "over": "t.ends_at<=now()"}, Flags: [][2]string{{"coming", "Still to come"}, {"over", "Over"}},
		Fields: []Field{f("name", "Name", "text").R().L(), f("starts_at", "Starts", "ts").R().L(), f("ends_at", "Ends", "ts").R().L(), f("kind", "Where", "enum").E("place", "online", "both").D("place").L(), f("place", "Place", "text").L(), f("address", "Address", "text"), f("map_url", "Link to the map", "text"), f("join_url", "Link to the online room", "text"),
			f("state", "State", "enum").E("draft", "open", "closed", "cancelled").D("draft").L(), f("about", "About", "long"), f("image", "Picture", "text"), f("listed", "On the page with all events", "bool").D(true), f("seats", "Places", "int").D(0).B(0, 1000000).L(), f("wait_list", "Waiting list", "bool").D(true), f("guests", "People somebody may bring", "int").D(0).B(0, 20),
			f("close_hours", "Registration ends hours before", "int").D(0).B(0, 2160), f("price", "Price for each person", "num").D(0).B(0, 1e9), f("currency", "Currency", "text"), f("hold_minutes", "Minutes to pay", "int").D(60).B(10, 20160), f("ask_phone", "Phone number", "enum").E("no", "choice", "must").D("choice"),
			f("questions", "Questions", "json").D([]any{}), f("ask", "Words of the consent", "long"), f("ask_ways", "Consent for", "tags").D([]string{"email"}), f("topic_id", "Topic", "ref").To("topics"), f("thanks", "Words after registering", "long"),
			f("remind", "Reminders, minutes before", "ints").D([]int{1440, 60}), f("remind_ways", "Reminders by", "tags").D([]string{"email"}), f("template_id", "WhatsApp template", "ref").To("wa_templates"), f("vars", "Values", "json").D([]any{}), f("owner_id", "Responsible", "ref").To("users"), f("tag", "Tag for the contacts", "text")},
		Before: eventBefore,
		After: func(h *hook) error {
			if h.New {
				return nil
			}
			// A new time or place is news for those who registered. The reminders start again.
			_, err := h.Tx.Exec(h.R.Context(), `WITH e AS (UPDATE mkt_events SET seq=seq+1,untold=untold OR concat_ws('|',extract(epoch FROM starts_at),extract(epoch FROM ends_at),kind,place,address,join_url)<>$2 AND state IN ('open','closed') AND ends_at>now() AND EXISTS (SELECT 1 FROM mkt_event_people p WHERE p.event_id=mkt_events.id AND p.state<>'cancelled') WHERE id=$1 RETURNING id,starts_at)
				UPDATE mkt_event_people p SET told='{}' FROM e WHERE p.event_id=e.id AND extract(epoch FROM e.starts_at)::text<>split_part($2,'|',1)`, h.Row, h.Vals["-was"])
			delete(h.Vals, "-was")
			return err
		},
		Remove: func(h *hook) error {
			var n int
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE e.id=$1 AND e.ends_at>now() AND p.state<>'cancelled'", h.Row).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return conflict("Cancel the event first, so that everybody who registered hears about it.")
			}
			_, err := h.Tx.Exec(h.R.Context(), "DELETE FROM mkt_parts WHERE kind='event' AND ref=$1::bigint::text", h.Row)
			return err
		},
		Done: func(h *hook) error {
			if h.Vals != nil && !h.New {
				h.S.evMoveUp(context.WithoutCancel(h.R.Context()), h.Row) // there may be more places now
			}
			return nil
		}})
	define(&Resource{Name: "mkt_event_people", Module: mktMod, Label: "Registrations", One: "registration", Table: "mkt_event_people", View: evSee + "|events.door", Edit: evEdit, NoCreate: true, Search: []string{"name", "email", "phone"}, Order: "t.id DESC", Empty: "Nobody registered yet.",
		Extra: "t.answers,t.why,t.contact_id,(SELECT e.starts_at FROM mkt_events e WHERE e.id=t.event_id) AS starts_at,(SELECT e.questions FROM mkt_events e WHERE e.id=t.event_id) AS questions,(SELECT e.currency FROM mkt_events e WHERE e.id=t.event_id) AS currency,(SELECT u.name FROM users u WHERE u.id=t.came_by) AS came_by_name",
		Marks: map[string]string{"here": "t.came_at IS NOT NULL", "missing": "t.state='coming' AND t.came_at IS NULL"}, Flags: [][2]string{{"here", "Was there"}, {"missing", "Did not come yet"}},
		Fields: []Field{f("name", "Name", "text").L(), f("event_id", "Event", "ref").To("mkt_events").RO().L(), f("state", "State", "enum").E("coming", "waiting", "unpaid", "cancelled").RO().L(), f("guests", "Brings", "int").RO().L(), f("email", "Email", "email").L(), f("phone", "Phone", "phone").L(), f("came_at", "Was there", "ts").RO().L(), f("paid", "Paid", "num").RO(),
			f("source", "Came by", "enum").E("page", "person", "door", "api").RO(), f("created_at", "Registered", "ts").RO().L(), f("note", "Note", "text")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["name"]; ok && strings.TrimSpace(fmt.Sprint(v)) == "" {
				return badField("name", "Enter a name.")
			}
			return nil
		},
		Remove: func(h *hook) error {
			var active bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT p.state<>'cancelled' AND e.ends_at>now() FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE p.id=$1", h.Row).Scan(&active); err != nil {
				return err
			}
			if active {
				return conflict("Cancel the registration first. Then the place is free, and the person hears about it.")
			}
			return nil
		}})
}

func eventBefore(h *hook) error {
	ctx := h.R.Context()
	now := "draft"
	if !h.New {
		var was string
		if err := h.Tx.QueryRow(ctx, "SELECT concat_ws('|',extract(epoch FROM starts_at),extract(epoch FROM ends_at),kind,place,address,join_url),state FROM mkt_events WHERE id=$1 FOR UPDATE", h.Row).Scan(&was, &now); err != nil {
			return err
		}
		if now == "cancelled" {
			return conflict("This event is cancelled. Make a copy to do it at another time.")
		}
		h.Vals["-was"] = was
	}
	h.together("mkt_events", "starts_at", "ends_at", "state", "kind", "place", "price", "currency", "seats", "template_id")
	_, ways := h.Vals["remind_ways"]
	if v, sent := h.Vals["template_id"]; !h.New && sent && !ways && (v == nil || h.str("template_id") == "") { // the template goes, the way stays
		var need bool
		if h.Tx.QueryRow(h.R.Context(), "SELECT 'whatsapp'=ANY(remind_ways) FROM mkt_events WHERE id=$1", h.Row).Scan(&need); need {
			return badField("template_id", "WhatsApp needs a template to write to somebody first.")
		}
	}
	if h.str("state") == "cancelled" {
		return conflict("Use Cancel the event, so that everybody who registered hears about it.")
	}
	if l, ok := h.Vals["questions"].(string); ok {
		q, err := cleanQuestions(l, false)
		if err != nil {
			return err
		}
		h.Vals["questions"] = q
	}
	for _, k := range []string{"map_url", "join_url"} {
		if err := httpURL(k, h.str(k)); err != nil {
			return err
		}
	}
	if u := h.str("image"); u != "" && !isPicture(u) {
		return badField("image", "Choose a picture, or enter an address that starts with https://")
	}
	for k, may := range map[string][]string{"remind_ways": {"email", "sms", "whatsapp", "push"}, "ask_ways": {"email", "sms", "whatsapp"}} {
		var l []string
		if v := h.str(k); v != "" && (json.Unmarshal([]byte(v), &l) != nil || slices.ContainsFunc(l, func(w string) bool { return !slices.Contains(may, w) })) {
			return badField(k, "Choose the ways from the list.")
		}
		if k == "remind_ways" && slices.Contains(l, "whatsapp") && (h.Vals["template_id"] == nil || h.str("template_id") == "") {
			return badField("template_id", "WhatsApp needs a template to write to somebody first.")
		}
	}
	if v := h.str("remind"); v != "" {
		var l []int
		if json.Unmarshal([]byte(v), &l) != nil || len(l) > 6 || slices.ContainsFunc(l, func(n int) bool { return n < 5 || n > 43200 }) {
			return badField("remind", "Send at most 6 reminders, from 5 minutes to 30 days before.")
		}
	}
	if h.str("starts_at") == "" && h.str("state") == "" && h.str("price") == "" && h.str("seats") == "" {
		return nil
	}
	a, e1 := anyTime(h.str("starts_at"))
	b, e2 := anyTime(h.str("ends_at"))
	switch {
	case e1 != nil:
		return badField("starts_at", "Choose when it starts.")
	case e2 != nil || !b.After(a):
		return badField("ends_at", "The end is before the start.")
	case b.Sub(a) > 31*24*time.Hour:
		return badField("ends_at", "An event can last 31 days at most.")
	}
	var price float64
	fmt.Sscan(h.str("price"), &price)
	cur := strings.ToUpper(strings.TrimSpace(h.str("currency")))
	if _, ok := h.Vals["currency"]; ok {
		h.Vals["currency"] = cur
	}
	if price > 0 && !curCode.MatchString(cur) {
		return badField("currency", "Use the three letters, for example PKR.")
	}
	if !h.New {
		var taken int64
		if err := h.Tx.QueryRow(ctx, "SELECT event_taken($1)", h.Row).Scan(&taken); err != nil {
			return err
		}
		if n := atoi(h.str("seats")); n > 0 && n < taken {
			return badField("seats", fmt.Sprintf("%d places are taken already.", taken))
		}
	}
	if h.str("state") != "open" || now == "open" && b.Before(time.Now()) {
		return nil
	}
	switch {
	case b.Before(time.Now()):
		return badField("starts_at", "This time is over already.")
	case h.str("kind") != "online" && strings.TrimSpace(h.str("place")) == "":
		return badField("place", "Enter where it takes place.")
	}
	if price > 0 {
		if l, err := h.S.ways(ctx, h.ID.Company, []int64{}, cur); err != nil {
			return err
		} else if len(l) == 0 {
			return badField("price", "There is no way to pay in "+cur+". Add one under Payments, Ways to pay.")
		}
	}
	return nil
}

type mktEvent struct {
	ID, Company                     int64
	Code, Name, About, Image, Kind  string
	Place, Address, MapURL, JoinURL string
	Starts, Ends                    time.Time
	State                           string
	Listed                          bool
	Seats                           int64
	Wait                            bool
	Guests, CloseHours              int
	Price                           float64
	Currency                        string
	Hold                            int
	AskPhone                        string
	Questions                       []surveyItem
	Ask                             string
	AskWays                         []string
	Topic                           *int64
	Thanks                          string
	RemindWays                      []string
	Template                        *int64
	Vars                            []string
	Owner                           *int64
	Tag                             string
	Seq                             int
	Words                           string // why it was cancelled
	Co, Zone                        string
	Taken                           int64
}

const evCols = `SELECT e.id,e.company_id,e.code,e.name,e.about,e.image,e.kind,e.place,e.address,e.map_url,e.join_url,e.starts_at,e.ends_at,e.state,e.listed,e.seats::bigint,e.wait_list,e.guests,e.close_hours,e.price::float8,e.currency,e.hold_minutes,e.ask_phone,e.questions,e.ask,e.ask_ways,e.topic_id,e.thanks,e.remind_ways,e.template_id,e.vars,e.owner_id,e.tag,e.seq,e.cancel_words,c.name,c.timezone,event_taken(e.id)
	FROM mkt_events e JOIN companies c ON c.id=e.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach}'::text[] WHERE `

func (s *Server) evList(ctx context.Context, q db.Querier, where string, args ...any) ([]mktEvent, error) {
	rows, err := q.Query(ctx, evCols+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[mktEvent])
}

func (s *Server) evBy(ctx context.Context, where string, args ...any) (*mktEvent, error) {
	l, err := s.evList(ctx, s.DB.Sys, where, args...)
	if err == nil && len(l) == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

func (e *mktEvent) over() bool { return time.Now().After(e.Ends) }

// shut says why nobody can register now, or nothing.
func (e *mktEvent) shut() string {
	switch {
	case e.State == "draft" || e.State == "cancelled":
		return e.State
	case e.over():
		return "over"
	case e.State == "closed" || e.CloseHours > 0 && time.Now().After(e.Starts.Add(-time.Duration(e.CloseHours)*time.Hour)):
		return "closed"
	}
	return ""
}

func (e *mktEvent) full() bool { return e.Seats > 0 && e.Taken >= e.Seats }

// span is when it takes place, in words.
func (e *mktEvent) span() string {
	a, b := e.Starts.In(hours.Zone(e.Zone)), e.Ends.In(hours.Zone(e.Zone))
	if a.Format(time.DateOnly) == b.Format(time.DateOnly) {
		return a.Format("Monday, 2 January 2006, 15:04") + " to " + b.Format("15:04 (MST)")
	}
	return a.Format("Monday, 2 January 2006, 15:04") + " to " + b.Format("Monday, 2 January 2006, 15:04 (MST)")
}

func (e *mktEvent) where() string {
	at := strings.Trim(e.Place+", "+e.Address, ", ")
	switch {
	case e.Kind == "online":
		return "Online"
	case e.Kind == "both" && at != "":
		return at + ", or online"
	}
	return at
}

func (e *mktEvent) cost(guests int) float64 {
	return math.Round(e.Price*float64(1+guests)*100) / 100
}

type eventPerson struct {
	ID, Event, Company       int64
	Contact                  *int64
	Code, Name, Email, Phone string
	Guests                   int
	State, Why, Source       string
	Hold, Came               *time.Time
	Paid                     float64
	Created                  time.Time
}

const evPersonCols = "SELECT p.id,p.event_id,p.company_id,p.contact_id,p.code,p.name,p.email,p.phone,p.guests,p.state,p.why,p.source,p.hold_until,p.came_at,p.paid::float8,p.created_at FROM mkt_event_people p WHERE "

func evPeople(ctx context.Context, q db.Querier, where string, args ...any) ([]eventPerson, error) {
	rows, err := q.Query(ctx, evPersonCols+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[eventPerson])
}

func (s *Server) evPerson(ctx context.Context, where string, args ...any) (*eventPerson, error) {
	l, err := evPeople(ctx, s.DB.Sys, where, args...)
	if err == nil && len(l) == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		return nil, err
	}
	return &l[0], nil
}

func (s *Server) evPass(p *eventPerson) string { return s.site(p.Company) + "/pass/" + p.Code }

func (s *Server) evEmit(e *mktEvent, p *eventPerson, what string, more ...any) {
	d := M{"event_id": e.ID, "event": e.Name, "person_id": p.ID, "contact_id": p.Contact, "name": p.Name, "email": p.Email, "phone": p.Phone, "guests": p.Guests, "state": p.State, "starts_at": e.Starts, "when": e.span(), "place": e.where(), "link": s.evPass(p)}
	for i := 0; i+1 < len(more); i += 2 {
		d[more[i].(string)] = more[i+1]
	}
	s.Emit(e.Company, "event."+what, d)
	s.changed("mkt_event_people", e.Company)
	s.changed("mkt_events", e.Company)
}

type eventGuest struct {
	Name, Email, Phone string
	Guests             int
	Answers            map[string]any
	Contact, By        int64
	Source, Note       string
	Free               bool // does not pay
	Over               bool // gets a place although it is full
	Came               bool // stands at the door
}

// evJoin registers somebody. A person who is on the list already is given back as they are.
func (s *Server) evJoin(ctx context.Context, e *mktEvent, g eventGuest) (p *eventPerson, again bool, err error) {
	var id int64
	if g.Answers == nil {
		g.Answers = map[string]any{}
	}
	ans, _ := json.Marshal(g.Answers)
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		var seats, taken int64
		var state string
		if err := tx.QueryRow(ctx, "SELECT seats,state FROM mkt_events WHERE id=$1 FOR UPDATE", e.ID).Scan(&seats, &state); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, "SELECT id FROM mkt_event_people WHERE event_id=$1 AND state<>'cancelled' AND (contact_id=nullif($2::bigint,0) OR $3<>'' AND lower(email)=lower($3)) ORDER BY id LIMIT 1", e.ID, g.Contact, g.Email).Scan(&id)
		if again = err == nil; again || !db.NotFound(err) {
			return err
		}
		if err = tx.QueryRow(ctx, "SELECT event_taken($1)", e.ID).Scan(&taken); err != nil { // counted under the lock
			return err
		}
		to, hold := "coming", 0
		if fits := seats == 0 || taken+1+int64(g.Guests) <= seats || g.Over; !fits && !e.Wait {
			left := seats - taken
			if left > 0 {
				return badField("guests", fmt.Sprintf("Only %d places are left.", left))
			}
			return conflict("All places are taken.")
		} else if !fits {
			to = "waiting"
		} else if e.Price > 0 && !g.Free {
			to, hold = "unpaid", e.Hold
		}
		return tx.QueryRow(ctx, `INSERT INTO mkt_event_people(company_id,event_id,contact_id,code,name,email,phone,guests,answers,note,state,source,hold_until,came_at,came_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,CASE WHEN $13::int>0 THEN now()+make_interval(mins=>$13) END,CASE WHEN $14 THEN now() END,CASE WHEN $14 THEN nullif($15::bigint,0) END) RETURNING id`,
			e.Company, e.ID, null(g.Contact), secure.Token(16), cutRunes(g.Name, 150), g.Email, g.Phone, g.Guests, string(ans), cutRunes(g.Note, 500), to, g.Source, hold, g.Came, g.By).Scan(&id)
	})
	if err != nil {
		return nil, false, err
	}
	if p, err = s.evPerson(ctx, "p.id=$1", id); err != nil || again {
		return p, again, err
	}
	switch p.State {
	case "coming":
		s.evEmit(e, p, "registered", "source", p.Source)
		if g.Came {
			s.evEmit(e, p, "came")
		}
	case "waiting":
		s.evEmit(e, p, "waiting", "source", p.Source)
	default:
		s.changed("mkt_event_people", e.Company)
	}
	if !g.Came {
		s.evLetter(ctx, e, p, map[string]string{"coming": "in", "waiting": "wait", "unpaid": "pay"}[p.State], "")
	}
	s.evNews(ctx, e.ID, p)
	return p, false, nil
}

// evNews tells the person in charge about a new registration, and when the last place went.
func (s *Server) evNews(ctx context.Context, event int64, p *eventPerson) {
	e, err := s.evBy(ctx, "e.id=$1", event)
	if err != nil || e.Owner == nil || p.Source == "door" {
		return
	}
	path := "/events/" + itoa(e.ID)
	if e.full() && e.Taken-1-int64(p.Guests) < e.Seats && p.State != "waiting" {
		s.tellPeople(ctx, e.Company, []int64{*e.Owner}, "event", e.Name+" is full, all "+itoa(e.Seats)+" places are taken", "Open the event", path)
		return
	}
	s.Hub.ToUser(*e.Owner, "notice", M{"text": p.Name + map[string]string{"coming": " registered for ", "waiting": " waits for a place at ", "unpaid": " registered and still has to pay for "}[p.State] + e.Name, "path": path})
}

// evPay makes the payment of a registration, or gives the open one again.
func (s *Server) evPay(ctx context.Context, e *mktEvent, p *eventPerson) (*payment, error) {
	if p.State != "unpaid" {
		return nil, conflict("There is nothing to pay.")
	}
	sum := e.cost(p.Guests)
	if x, err := s.paymentBy(ctx, "p.event_person_id=$1 AND p.status IN ('open','check') ORDER BY p.id DESC LIMIT 1", p.ID); err == nil && sameSum(x.Amount, sum) {
		return x, nil
	}
	mins := 1
	if p.Hold != nil {
		mins = max(1, int(math.Ceil(time.Until(*p.Hold).Minutes())))
	}
	about := e.Name
	if p.Guests > 0 {
		about += fmt.Sprintf(", %d people", p.Guests+1)
	}
	return s.newPayment(ctx, e.Company, 0, payAsk{Event: p.ID, Contact: deref(p.Contact), Amount: sum, Currency: e.Currency, About: about, Name: p.Name, Phone: p.Phone, Email: p.Email, Minutes: mins})
}

// evPaid is called once when the money for a place came.
func (s *Server) evPaid(ctx context.Context, person int64, m *payment) {
	fits := false
	var event int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT event_id FROM mkt_event_people WHERE id=$1", person).Scan(&event); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT 1 FROM mkt_events WHERE id=$1 FOR UPDATE", event); err != nil {
			return err
		}
		// Money that comes after the time was over still gets a place if there is one.
		if err := tx.QueryRow(ctx, "SELECT p.state IN ('unpaid','coming') OR e.state IN ('open','closed') AND e.ends_at>now() AND (e.seats=0 OR event_taken(e.id)+1+p.guests<=e.seats) FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE p.id=$1", person).Scan(&fits); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE mkt_event_people SET paid=paid+$2,state=CASE WHEN $3 THEN 'coming' ELSE state END,why=CASE WHEN $3 THEN '' ELSE why END,cancelled_at=CASE WHEN NOT $3 THEN cancelled_at END,hold_until=NULL WHERE id=$1", person, m.Amount, fits)
		return err
	})
	if err != nil {
		slog.Error("paid place", "person", person, "err", err)
		return
	}
	e, err := s.evBy(ctx, "e.id=$1", event)
	if err != nil {
		return
	}
	p, err := s.evPerson(ctx, "p.id=$1", person)
	if err != nil {
		return
	}
	if !fits {
		s.evGiveBack(ctx, p, "The place was gone before the money came. Give it back.")
		return
	}
	s.evEmit(e, p, "registered", "source", p.Source, "paid", p.Paid)
	s.evLetter(ctx, e, p, "in", "")
	s.evNews(ctx, e.ID, p)
}

// evGiveBack marks the money of somebody who does not come, for the people who look after payments.
func (s *Server) evGiveBack(ctx context.Context, p *eventPerson, why string) {
	s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE event_person_id=$1 AND status='open'", p.ID)
	rows, err := s.DB.Sys.Query(ctx, "UPDATE payments SET problem=$2 WHERE event_person_id=$1 AND status IN ('paid','check') AND problem='' RETURNING id", p.ID, why)
	if err != nil {
		slog.Error("money of an event", "err", err)
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		if x, err := s.paymentBy(ctx, "p.id=$1", id); err == nil {
			s.payNotice(ctx, x, "paid "+x.sum()+" for "+x.About+" and does not come. "+why)
		}
	}
	s.changed("payments", p.Company)
}

// evLeave takes somebody off the list. by is guest, team, time or event.
func (s *Server) evLeave(ctx context.Context, e *mktEvent, p *eventPerson, by, why string) error {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE mkt_event_people SET state='cancelled',why=$2,cancelled_at=now(),hold_until=NULL WHERE id=$1 AND state<>'cancelled'", p.ID, why)
	if err != nil || t.RowsAffected() == 0 {
		return err
	}
	was := p.State
	p.State, p.Why = "cancelled", why
	s.evGiveBack(ctx, p, map[bool]string{true: "The event was cancelled. Give the money back.", false: "The registration was cancelled. Give the money back, if that is your rule."}[by == "event"])
	s.evEmit(e, p, "cancelled", "by", by, "was", was)
	if by == "guest" && e.Owner != nil {
		s.Hub.ToUser(*e.Owner, "notice", M{"text": p.Name + " does not come to " + e.Name, "path": "/events/" + itoa(e.ID)})
	}
	s.evLetter(ctx, e, p, map[string]string{"guest": "left", "team": "left", "time": "late", "event": "off"}[by], "")
	if by != "event" {
		s.evMoveUp(ctx, e.ID)
	}
	return nil
}

// evMoveUp gives free places to those who wait the longest and fit in.
func (s *Server) evMoveUp(ctx context.Context, event int64) {
	var ids []int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		ids = nil
		var ok bool
		var seats int64
		var price float64
		var hold int
		if err := tx.QueryRow(ctx, "SELECT state IN ('open','closed') AND ends_at>now(),seats,price::float8,hold_minutes FROM mkt_events WHERE id=$1 FOR UPDATE", event).Scan(&ok, &seats, &price, &hold); err != nil || !ok {
			return err
		}
		l, err := evPeople(ctx, tx, "p.event_id=$1 AND p.state='waiting' ORDER BY p.id", event)
		if err != nil || len(l) == 0 {
			return err
		}
		var taken int64
		if err = tx.QueryRow(ctx, "SELECT event_taken($1)", event).Scan(&taken); err != nil {
			return err
		}
		for _, p := range l {
			if n := int64(1 + p.Guests); seats == 0 || taken+n <= seats {
				// Somebody who waited does not sit in front of the page, so there is at least a day to pay.
				if _, err = tx.Exec(ctx, "UPDATE mkt_event_people p SET state=CASE WHEN $2 THEN 'unpaid' ELSE 'coming' END,hold_until=CASE WHEN $2 THEN least(now()+make_interval(mins=>$3),greatest(e.starts_at,now()+interval '30 minutes')) END FROM mkt_events e WHERE p.id=$1 AND e.id=p.event_id", p.ID, price > 0, max(hold, 1440)); err != nil {
					return err
				}
				taken += n
				ids = append(ids, p.ID)
			}
		}
		return nil
	})
	if err != nil {
		if !db.NotFound(err) {
			slog.Error("waiting list", "event", event, "err", err)
		}
		return
	}
	if len(ids) == 0 {
		return
	}
	e, err := s.evBy(ctx, "e.id=$1", event)
	if err != nil {
		return
	}
	for _, id := range ids {
		p, err := s.evPerson(ctx, "p.id=$1", id)
		if err != nil {
			continue
		}
		if p.State == "coming" {
			s.evEmit(e, p, "registered", "source", p.Source, "waited", true)
		} else {
			s.changed("mkt_event_people", e.Company)
		}
		s.evLetter(ctx, e, p, map[string]string{"coming": "up", "unpaid": "up-pay"}[p.State], "")
		s.evNews(ctx, e.ID, p)
	}
}

// evCame notes that somebody is there.
func (s *Server) evCame(ctx context.Context, e *mktEvent, p *eventPerson, by int64) error {
	t, err := s.DB.Sys.Exec(ctx, "UPDATE mkt_event_people SET came_at=now(),came_by=$2,state='coming',hold_until=NULL,after_at=NULL WHERE id=$1 AND came_at IS NULL AND state<>'cancelled'", p.ID, null(by))
	if err != nil || t.RowsAffected() == 0 {
		return err
	}
	now := time.Now()
	p.Came, p.State = &now, "coming"
	s.evEmit(e, p, "came")
	return nil
}

func (s *Server) evICS(e *mktEvent, p *eventPerson) string {
	method := "PUBLISH"
	x := ics.Event{UID: "event-" + p.Code + "@switchyard", Title: e.Name, Place: e.where(), Text: "Your ticket: " + s.evPass(p), URL: s.evPass(p), From: e.Starts, To: e.Ends, Seq: e.Seq}
	if e.State == "cancelled" || p.State == "cancelled" {
		method, x.Cancelled = "CANCEL", true
	}
	return string(ics.Write(method, "", []ics.Event{x}, time.Now()))
}

// evLetter writes to one person about their registration.
func (s *Server) evLetter(ctx context.Context, e *mktEvent, p *eventPerson, what, words string) {
	link, site := s.evPass(p), s.site(e.Company)
	facts := "**When** " + e.span()
	if w := e.where(); w != "" {
		facts += "\n**Where** " + w
	}
	if p.Guests > 0 {
		facts += fmt.Sprintf("\n**People** %d", p.Guests+1)
	}
	name, _, _ := strings.Cut(strings.TrimSpace(p.Name), " ")
	hello := "Hello " + name + ",\n\n"
	subject, text, button, ticket := "", "", "Open your ticket", false
	gone := false
	switch what {
	case "in":
		subject, text, ticket = "You are on the list: "+e.Name, first(e.Thanks, "We look forward to seeing you."), true
	case "up":
		subject, text, ticket = "A place is free for you: "+e.Name, "Somebody else cannot come, so you have a place now. If you cannot come any more, please cancel on your ticket.", true
	case "up-pay":
		subject, text, button = "A place is free for you: "+e.Name, "Somebody else cannot come. Your place is kept until "+when(*p.Hold, e.Zone)+". Please pay "+cash(e.cost(p.Guests), e.Currency)+" until then.", "Pay and take the place"
	case "wait":
		subject, text, button = "You are on the waiting list: "+e.Name, "All places are taken at the moment. We write to you as soon as one is free.", "See your registration"
	case "pay":
		subject, text, button = "Please pay for your place: "+e.Name, "Your place is kept until "+when(*p.Hold, e.Zone)+". It costs "+cash(e.cost(p.Guests), e.Currency)+".", "Pay now"
	case "late":
		subject, text, button, gone = "Your place is free again: "+e.Name, "We did not get your payment in time. If you still want to come, register once more.", "Open the event", true
		link = site + "/event/" + e.Code
	case "left":
		subject, text, button, gone = "You are off the list: "+e.Name, "Your registration is cancelled. Thank you for telling us.", "Open the event", true
		link = site + "/event/" + e.Code
	case "off":
		subject, text, button, gone = "Cancelled: "+e.Name, first(e.Words, "We are sorry, this event does not take place."), "", true
		if p.Paid > 0 {
			text += "\n\nWe give you your money back."
		}
	case "moved":
		subject, text, ticket = "Something changed: "+e.Name, first(words, "Please look at the time and the place again. If you cannot come any more, cancel on your ticket."), p.State == "coming"
	case "soon":
		subject, text, ticket = "Reminder: "+e.Name, "See you soon.", true
		if e.Kind == "online" {
			text, button = "The room opens "+itoa(int64(joinEarly.Minutes()))+" minutes before the start.", "Join here"
		}
	case "words":
		subject, text, _ = strings.Cut(words, "\n")
		ticket = p.State == "coming"
	}
	ways := e.RemindWays
	if p.Email != "" && (what != "soon" || slices.Contains(ways, "email")) {
		o := &outreach{Company: e.Company, CompanyName: e.Co, Kind: "service", About: e.Name}
		o.C.Blocks = []block{{Type: "heading", Text: e.Name}, {Type: "text", Text: hello + text}, {Type: "text", Text: facts, Tint: true}}
		if ticket && e.Kind != "online" {
			o.C.Blocks = append(o.C.Blocks, block{Type: "image", URL: link + "/code.png", Text: "Your QR code", Align: "center"}, block{Type: "text", Text: "Show this code at the door, printed or on your phone."})
		}
		if button != "" {
			o.C.Blocks = append(o.C.Blocks, block{Type: "button", Text: button, URL: link})
		}
		page, plain := s.outHTML(ctx, o, map[string]string{}, 0, "", newLinks(s, o))
		m := outMail{Company: e.Company, Kind: "event", To: p.Email, Subject: subject, Text: plain, HTML: page, Contact: deref(p.Contact)}
		if ticket && what != "words" || what == "off" || what == "left" {
			m.Files = []mailFile{{Name: "event.ics", Calendar: s.evICS(e, p)}}
		}
		if err := s.mail(ctx, m); err != nil && !errors.Is(err, errNoMail) {
			slog.Warn("email about an event", "company", e.Company, "err", err)
		}
	}
	short := subject
	if what == "soon" {
		short = "Reminder: " + e.Name
	}
	short += ", " + e.span()
	if what == "words" {
		short = subject + "\n" + text
	}
	if !gone {
		short += "\n" + link
	}
	// Texts are for reminders, for a change, and for people without an email address.
	if p.Phone != "" && slices.Contains(ways, "sms") && (p.Email == "" || slices.Contains([]string{"soon", "moved", "off", "up", "up-pay", "words"}, what)) {
		if _, err := s.sendSMS(ctx, outSMS{Company: e.Company, Phone: p.Phone, Text: cutRunes(short, 1500), Source: "automation", Contact: deref(p.Contact)}); err != nil {
			slog.Info("text about an event", "company", e.Company, "err", err)
		}
	}
	if what != "soon" {
		return
	}
	if slices.Contains(ways, "push") && p.Contact != nil {
		if _, err := s.sendPush(ctx, outPush{Company: e.Company, Contact: *p.Contact, Source: "event", Title: cutRunes(e.Name, 120), Text: e.span() + ". " + e.where(), URL: link, Topic: "event", Hours: 6}); err != nil && !errors.Is(err, errNoPush) {
			slog.Info("notification about an event", "company", e.Company, "err", err)
		}
	}
	if slices.Contains(ways, "whatsapp") && p.Phone != "" && e.Template != nil {
		data, _ := json.Marshal(M{"contact_id": p.Contact, "name": p.Name, "event": e.Name, "when": e.span(), "place": e.where(), "link": link})
		vars, _ := s.eventVars(ctx, e.Company, data)
		l := []string{}
		for _, x := range e.Vars {
			l = append(l, flow.Fill(x, vars))
		}
		if err := s.SendTemplate(ctx, e.Company, *e.Template, p.Phone, l); err != nil {
			slog.Info("whatsapp about an event", "company", e.Company, "err", err)
		}
	}
}

// evTick reminds, frees places that nobody paid for, and notes who did not come.
func (s *Server) evTick(ctx context.Context) {
	type due struct {
		ID, Event int64
		Send      bool
	}
	take := func(sql string) (l []due) {
		rows, err := s.DB.Sys.Query(ctx, sql)
		if err == nil {
			l, err = pgx.CollectRows(rows, pgx.RowToStructByPos[due])
		}
		if err != nil {
			slog.Error("events", "err", err)
		}
		return
	}
	known := map[int64]*mktEvent{}
	each := func(l []due, fn func(e *mktEvent, p *eventPerson)) {
		for _, d := range l {
			if known[d.Event] == nil {
				e, err := s.evBy(ctx, "e.id=$1", d.Event)
				if err != nil {
					continue
				}
				known[d.Event] = e
			}
			if p, err := s.evPerson(ctx, "p.id=$1", d.ID); err == nil && d.Send {
				fn(known[d.Event], p)
			}
		}
	}
	// A reminder that was due before somebody registered is left out.
	each(take(`WITH d AS (SELECT p.id,array_agg(r.n) AS due,bool_or(e.starts_at-make_interval(mins=>r.n)>p.created_at) AS send FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id JOIN companies c ON c.id=e.company_id AND c.status IN ('active','trial') CROSS JOIN LATERAL unnest(e.remind) AS r(n)
			WHERE p.state='coming' AND p.came_at IS NULL AND e.state IN ('open','closed') AND e.starts_at>now() AND e.starts_at-make_interval(mins=>r.n)<=now() AND NOT r.n=ANY(p.told) GROUP BY p.id ORDER BY p.id LIMIT 300)
		UPDATE mkt_event_people p SET told=told||d.due FROM d WHERE p.id=d.id RETURNING p.id,p.event_id,d.send`), func(e *mktEvent, p *eventPerson) { s.evLetter(ctx, e, p, "soon", "") })
	// A receipt that somebody has to look at keeps the place.
	each(take("SELECT p.id,p.event_id,true FROM mkt_event_people p WHERE p.state='unpaid' AND p.hold_until<now()-interval '1 minute' AND NOT EXISTS (SELECT 1 FROM payments y WHERE y.event_person_id=p.id AND y.status='check') ORDER BY p.hold_until LIMIT 100"),
		func(e *mktEvent, p *eventPerson) {
			if err := s.evLeave(ctx, e, p, "time", "Not paid in time"); err != nil {
				slog.Error("events", "err", err)
			}
		})
	// Only where somebody was noted as present we know who did not come.
	each(take(`UPDATE mkt_event_people p SET after_at=now() FROM mkt_events e WHERE e.id=p.event_id AND p.state='coming' AND p.came_at IS NULL AND p.after_at IS NULL AND e.state IN ('open','closed') AND e.ends_at<now()-interval '1 hour' AND e.ends_at>now()-interval '3 days'
		AND EXISTS (SELECT 1 FROM mkt_event_people x WHERE x.event_id=e.id AND x.came_at IS NOT NULL) RETURNING p.id,p.event_id,true`), func(e *mktEvent, p *eventPerson) { s.evEmit(e, p, "missed") })
}

// ── public pages ──

func (s *Server) evHTML(w http.ResponseWriter, d M, code int) error {
	nonce, h := secure.Token(16), w.Header()
	d["Nonce"] = nonce
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	if d["Index"] != true {
		h.Set("X-Robots-Tag", "noindex")
	}
	// The button to the online room leads to another website.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:; script-src 'nonce-"+nonce+"'; form-action 'self' https: http:; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(code)
	return eventTmpl.Execute(w, d)
}

func (s *Server) evData(ctx context.Context, e *mktEvent) M {
	look := s.brand(ctx, e.Company)
	site := s.site(e.Company)
	z := hours.Zone(e.Zone)
	d := M{"E": e, "Look": look.page(), "Company": first(look.Customer, e.Co), "When": e.span(), "Where": e.where(), "Day": e.Starts.In(z).Format("2"), "Month": e.Starts.In(z).Format("Jan"), "Shut": e.shut(), "Full": e.full(), "From": e.Starts.UTC().Format(time.RFC3339), "To": e.Ends.UTC().Format(time.RFC3339), "Zone": hours.Zone(e.Zone).String(), "Site": site, "Image": e.Image}
	if strings.HasPrefix(e.Image, "/") {
		d["Share"] = site + e.Image
	} else {
		d["Share"] = e.Image
	}
	if e.Price > 0 {
		d["Price"] = cash(e.Price, e.Currency)
	}
	if left := e.Seats - e.Taken; e.Seats > 0 && left > 0 && (left <= 10 || left*5 <= e.Seats) {
		d["Left"] = left
	}
	d["Map"] = first(e.MapURL, map[bool]string{true: "https://www.google.com/maps/search/?api=1&query=" + url.QueryEscape(strings.Trim(e.Place+", "+e.Address, ", "))}[e.Kind != "online" && e.Address != ""])
	return d
}

// evSchema lets search engines show the event with its date.
func (s *Server) evSchema(e *mktEvent, company string) template.JS {
	m := M{"@context": "https://schema.org", "@type": "Event", "name": e.Name, "startDate": e.Starts, "endDate": e.Ends, "description": cutRunes(e.About, 500), "organizer": M{"@type": "Organization", "name": company}, "eventAttendanceMode": "https://schema.org/" + map[string]string{"place": "Offline", "online": "Online", "both": "Mixed"}[e.Kind] + "EventAttendanceMode",
		"eventStatus": "https://schema.org/Event" + map[bool]string{true: "Cancelled", false: "Scheduled"}[e.State == "cancelled"], "offers": M{"@type": "Offer", "price": e.Price, "priceCurrency": first(e.Currency, "USD"), "url": s.site(e.Company) + "/event/" + e.Code, "availability": "https://schema.org/" + map[bool]string{true: "SoldOut", false: "InStock"}[e.full()]}}
	if e.Kind == "online" {
		m["location"] = M{"@type": "VirtualLocation", "url": s.site(e.Company) + "/event/" + e.Code}
	} else {
		m["location"] = M{"@type": "Place", "name": e.Place, "address": first(e.Address, e.Place)}
	}
	b, _ := json.Marshal(m) // Marshal writes < as \u003c, so nothing ends the script
	return template.JS(b)
}

func noSuchPage(w http.ResponseWriter) error {
	http.Error(w, "This page does not exist any more.", 404)
	return nil
}

func (s *Server) evPage(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if !s.limits.ok("event:"+s.ip(r), 90, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
	}
	e, err := s.evBy(ctx, "e.code=$1 AND e.state<>'draft'", r.PathValue("code"))
	if db.NotFound(err) {
		return noSuchPage(w)
	} else if err != nil {
		return err
	}
	d := s.evData(ctx, e)
	d["Page"], d["Form"], d["Index"] = "event", url.Values{}, e.Listed
	d["Schema"] = s.evSchema(e, d["Company"].(string))
	if r.URL.Query().Get("again") != "" {
		d["Again"] = true
	}
	if r.Method != http.MethodPost || e.shut() != "" {
		return s.evHTML(w, d, 200)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 200<<10)
	if err = r.ParseForm(); err != nil {
		return bad("The form is too large.")
	}
	fail := func(msg string, code int) error {
		d["Bad"], d["Form"] = msg, r.Form
		return s.evHTML(w, d, code)
	}
	if r.FormValue("_website") != "" { // a robot
		http.Redirect(w, r, r.URL.Path+"?again=1", http.StatusSeeOther)
		return nil
	}
	if !s.limits.ok("event-join:"+s.ip(r), 20, 10*time.Minute) {
		return fail("Too many registrations from here. Try again in a few minutes.", 429)
	}
	g := eventGuest{Name: strings.TrimSpace(r.FormValue("name")), Email: strings.ToLower(strings.TrimSpace(r.FormValue("email"))), Phone: strings.TrimSpace(r.FormValue("phone")), Guests: int(atoi(r.FormValue("guests"))), Source: "page"}
	switch {
	case g.Name == "":
		return fail("Enter your name.", 400)
	case g.Email == "" && e.AskPhone != "must":
		return fail("Enter your email address. We send your ticket there.", 400)
	case g.Email != "" && (!mailWord.MatchString(g.Email) || len(g.Email) > 200):
		return fail("This email address is not complete.", 400)
	case g.Phone == "" && e.AskPhone == "must":
		return fail("Enter your phone number.", 400)
	case g.Guests < 0 || g.Guests > e.Guests:
		return fail(fmt.Sprintf("You can bring %d people at most.", e.Guests), 400)
	}
	if g.Phone != "" {
		if g.Phone, err = s.cleanPhone(ctx, e.Company, g.Phone); err != nil {
			return fail("This phone number is not complete.", 400)
		}
	}
	got, err := (&survey{Kind: "event", Questions: e.Questions}).read(r, false)
	if err != nil {
		return fail(err.Error(), 400)
	}
	g.Answers = got.All
	in := leadIn{Name: g.Name, Phone: g.Phone, Email: g.Email}
	if e.Tag != "" {
		in.Tags = []string{e.Tag}
	}
	fresh := false
	if g.Contact, fresh, err = s.lead(ctx, e.Company, "event", in); err != nil {
		return err
	}
	if err = s.formConsent(r, e.Company, g.Contact, fresh, e.Name, e.Ask, e.AskWays, e.Topic, false, r.FormValue("_offers") != ""); err != nil {
		return err
	}
	p, again, err := s.evJoin(ctx, e, g)
	var x *Err
	if errors.As(err, &x) {
		return fail(x.Message, x.Status)
	} else if err != nil {
		return err
	}
	if again { // whoever typed this may be somebody else, so the ticket only goes to the address
		s.evLetter(ctx, e, p, map[string]string{"coming": "in", "waiting": "wait", "unpaid": "pay"}[p.State], "")
		http.Redirect(w, r, r.URL.Path+"?again=1", http.StatusSeeOther)
		return nil
	}
	if p.State == "unpaid" {
		if m, err := s.evPay(ctx, e, p); err == nil {
			http.Redirect(w, r, s.payURL(m), http.StatusSeeOther)
			return nil
		} else {
			slog.Warn("payment of an event", "event", e.ID, "err", err)
		}
	}
	http.Redirect(w, r, "/pass/"+p.Code+"?new=1", http.StatusSeeOther)
	return nil
}

// evTicket finds the person of a ticket, and the event.
func (s *Server) evTicket(w http.ResponseWriter, r *http.Request) (*mktEvent, *eventPerson, error) {
	if !s.limits.ok("pass:"+s.ip(r), 120, time.Minute) {
		return nil, nil, &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
	}
	p, err := s.evPerson(r.Context(), "p.code=$1", r.PathValue("code"))
	if err != nil {
		return nil, nil, err
	}
	e, err := s.evBy(r.Context(), "e.id=$1", p.Event)
	return e, p, err
}

func (s *Server) eventRoutes() {
	h := s.handle
	ticket := func(fn func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			e, p, err := s.evTicket(w, r)
			if db.NotFound(err) {
				return noSuchPage(w)
			} else if err != nil {
				return err
			}
			return fn(w, r, e, p)
		}
	}
	s.public("GET /event/{code}", s.evPage)
	s.public("POST /event/{code}", s.evPage)
	s.public("GET /events-of/{code}", s.evAll)
	s.public("GET /pass/{code}", ticket(func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error {
		d := s.evData(r.Context(), e)
		d["Page"], d["P"], d["New"], d["Over"] = "pass", p, r.URL.Query().Get("new") != "", e.over()
		now := time.Now()
		d["Room"] = p.State == "coming" && e.Kind != "place" && !e.over()
		d["Open"] = e.JoinURL != "" && now.After(e.Starts.Add(-joinEarly))
		d["Can"] = p.State != "cancelled" && p.Came == nil && now.Before(e.Starts) && e.State != "cancelled"
		if p.State == "unpaid" {
			d["Sum"], d["Until"] = cash(e.cost(p.Guests), e.Currency), when(*p.Hold, e.Zone)
		}
		d["Google"] = "https://calendar.google.com/calendar/render?action=TEMPLATE&text=" + url.QueryEscape(e.Name) + "&dates=" + e.Starts.UTC().Format("20060102T150405Z") + "/" + e.Ends.UTC().Format("20060102T150405Z") + "&location=" + url.QueryEscape(e.where()) + "&details=" + url.QueryEscape(s.evPass(p))
		return s.evHTML(w, d, 200)
	}))
	s.public("GET /pass/{code}/code.png", ticket(func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error {
		c, err := qr.New(s.Cfg.PublicURL + "/event-door/" + p.Code) // any phone of the team opens the check-in with it
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		_, err = w.Write(c.PNG(6))
		return err
	}))
	s.public("GET /pass/{code}/event.ics", ticket(func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error {
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="event.ics"`)
		_, err := w.Write([]byte(s.evICS(e, p)))
		return err
	}))
	s.public("GET /pass/{code}/pay", ticket(func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error {
		to := "/pass/" + p.Code
		if m, err := s.evPay(r.Context(), e, p); err == nil {
			to = s.payURL(m)
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return nil
	}))
	// A button and not a link: programs that look at links in emails would count as people.
	s.public("POST /pass/{code}/join", ticket(func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error {
		to := "/pass/" + p.Code
		if p.State == "coming" && e.Kind != "place" && e.JoinURL != "" && e.State != "cancelled" && !e.over() && time.Now().After(e.Starts.Add(-joinEarly)) {
			if err := s.evCame(r.Context(), e, p, 0); err != nil {
				return err
			}
			to = e.JoinURL
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return nil
	}))
	s.public("POST /pass/{code}/cancel", ticket(func(w http.ResponseWriter, r *http.Request, e *mktEvent, p *eventPerson) error {
		if p.State != "cancelled" && p.Came == nil && time.Now().Before(e.Starts) {
			if err := s.evLeave(r.Context(), e, p, "guest", "Cancelled by the guest"); err != nil {
				return err
			}
		}
		http.Redirect(w, r, "/pass/"+p.Code, http.StatusSeeOther)
		return nil
	}))
	h("GET /api/mkt-events/{id}", evSee, s.evShow)
	h("POST /api/mkt-events/preview", evSee, s.evPreview)
	h("POST /api/mkt-events/{id}/people", evDoor, s.evAdd)
	h("POST /api/mkt-events/{id}/cancel", evEdit, s.evOff)
	h("POST /api/mkt-events/{id}/tell", evEdit, s.evTell)
	h("POST /api/mkt-events/{id}/copy", evEdit, s.evCopy)
	h("POST /api/mkt-event-people/{id}/{act}", evDoor, s.evAct)
	h("GET /api/event-door", evDoor, s.evDoors)
	h("POST /api/event-door", evDoor, s.evScan)
	h("GET /api/event-page", evSee, func(r *http.Request, id *Ident) (any, error) {
		if _, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO mkt_event_setup(company_id) VALUES($1) ON CONFLICT DO NOTHING", id.Company); err != nil {
			return nil, err
		}
		var code, title, intro string
		err := s.DB.Sys.QueryRow(r.Context(), "SELECT code,title,intro FROM mkt_event_setup WHERE company_id=$1", id.Company).Scan(&code, &title, &intro)
		return M{"url": s.site(id.Company) + "/events-of/" + code, "title": title, "intro": intro}, err
	})
	h("PUT /api/event-page", evEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Title, Intro string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if len(in.Title) > 200 || len(in.Intro) > 4000 {
			return nil, badField("intro", "This is too long.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO mkt_event_setup(company_id,title,intro) VALUES($1,$2,$3) ON CONFLICT(company_id) DO UPDATE SET title=$2,intro=$3", id.Company, strings.TrimSpace(in.Title), strings.TrimSpace(in.Intro))
		return nil, err
	})
	s.v1("GET /v1/marketing/events", "contacts|outreach", func(r *http.Request, k *apiKey) (any, error) {
		l, err := s.evList(r.Context(), s.DB.Sys, "e.company_id=$1 AND e.state IN ('open','closed') AND e.ends_at>now() ORDER BY e.starts_at,e.id LIMIT 200", k.Company)
		out := []M{}
		for _, e := range l {
			x := M{"id": e.ID, "name": e.Name, "about": e.About, "kind": e.Kind, "place": e.Place, "address": e.Address, "starts_at": e.Starts, "ends_at": e.Ends, "price": e.Price, "currency": e.Currency, "url": s.site(e.Company) + "/event/" + e.Code, "open": e.shut() == "", "full": e.full(), "left": nil}
			if e.Seats > 0 {
				x["left"] = max(0, e.Seats-e.Taken)
			}
			out = append(out, x)
		}
		return M{"events": out}, err
	})
	s.v1("POST /v1/marketing/events/{id}/people", "contacts|outreach", func(r *http.Request, k *apiKey) (any, error) {
		var in evNew
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.Door, in.Free, in.Over = false, false, false
		e, err := s.evBy(r.Context(), "e.id=$1 AND e.company_id=$2 AND e.state<>'draft'", atoi(r.PathValue("id")), k.Company)
		if err != nil {
			return nil, err
		}
		if e.shut() != "" {
			return nil, conflict("Nobody can register for this event at the moment.")
		}
		p, _, err := s.evTake(r.Context(), e, in, "api", 0)
		if err != nil {
			return nil, err
		}
		return M{"id": p.ID, "state": p.State, "ticket_url": s.evPass(p)}, nil
	})
}

// evAll is the page with everything that is still to come.
func (s *Server) evAll(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if !s.limits.ok("event:"+s.ip(r), 90, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
	}
	var company int64
	var title, intro, name string
	err := s.DB.Sys.QueryRow(ctx, "SELECT x.company_id,x.title,x.intro,c.name FROM mkt_event_setup x JOIN companies c ON c.id=x.company_id AND c.status<>'suspended' AND c.modules && '{meta,outreach}'::text[] WHERE x.code=$1", r.PathValue("code")).Scan(&company, &title, &intro, &name)
	if db.NotFound(err) {
		return noSuchPage(w)
	} else if err != nil {
		return err
	}
	l, err := s.evList(ctx, s.DB.Sys, "e.company_id=$1 AND e.listed AND e.state IN ('open','closed') AND e.ends_at>now() ORDER BY e.starts_at,e.id LIMIT 100", company)
	if err != nil {
		return err
	}
	all := []M{}
	for i := range l {
		all = append(all, s.evData(ctx, &l[i]))
	}
	look := s.brand(ctx, company)
	return s.evHTML(w, M{"Page": "all", "All": all, "Title": first(title, "Events"), "Intro": intro, "Look": look.page(), "Company": first(look.Customer, name), "Index": true}, 200)
}

// ── the panel ──

func (s *Server) evOwn(r *http.Request, id *Ident) (*mktEvent, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.evBy(r.Context(), "e.id=$1 AND e.company_id=$2", n, id.Company)
}

func (s *Server) evShow(r *http.Request, id *Ident) (any, error) {
	e, err := s.evOwn(r, id)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	out := M{"url": s.site(e.Company) + "/event/" + e.Code, "zone": e.Zone, "left": nil}
	if e.Seats > 0 {
		out["left"] = max(0, e.Seats-e.Taken)
	}
	qs := []M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		if out["event"], err = db.One(ctx, tx, resources["mkt_events"].selectSQL()+" WHERE t.id=$1", e.ID); err != nil {
			return err
		}
		if out["days"], err = db.List(ctx, tx, `WITH d AS (SELECT g::date AS day FROM (SELECT min(created_at AT TIME ZONE $2)::date AS a FROM mkt_event_people WHERE event_id=$1) x,generate_series(greatest(x.a,(now() AT TIME ZONE $2)::date-180),least((now() AT TIME ZONE $2)::date,$3::date),interval '1 day') g)
			SELECT to_char(d.day,'YYYY-MM-DD') AS t,(SELECT count(*) FROM mkt_event_people p WHERE p.event_id=$1 AND (p.created_at AT TIME ZONE $2)::date=d.day) AS people FROM d ORDER BY 1`, e.ID, e.Zone, e.Ends.In(hours.Zone(e.Zone)).Format(time.DateOnly)); err != nil {
			return err
		}
		if out["sources"], err = db.List(ctx, tx, "SELECT source AS name,count(*) AS n FROM mkt_event_people WHERE event_id=$1 GROUP BY 1 ORDER BY 2 DESC", e.ID); err != nil {
			return err
		}
		for _, q := range e.Questions {
			x := M{"id": q.ID, "label": q.Label, "type": q.Type}
			if q.Type == "text" {
				x["rows"], err = db.List(ctx, tx, "SELECT id,name,answers->>$2 AS text FROM mkt_event_people WHERE event_id=$1 AND state<>'cancelled' AND answers->>$2<>'' ORDER BY id DESC LIMIT 30", e.ID, q.ID)
			} else {
				x["rows"], err = db.List(ctx, tx, "SELECT CASE a.v WHEN 'true' THEN 'Yes' WHEN 'false' THEN 'No' ELSE a.v END AS name,count(*) AS n FROM mkt_event_people p CROSS JOIN LATERAL (SELECT jsonb_array_elements_text(CASE jsonb_typeof(p.answers->$2) WHEN 'array' THEN p.answers->$2 ELSE jsonb_build_array(p.answers->$2) END) AS v) a WHERE p.event_id=$1 AND p.state<>'cancelled' AND p.answers ? $2 GROUP BY 1 ORDER BY 2 DESC LIMIT 25", e.ID, q.ID)
			}
			if err != nil {
				return err
			}
			qs = append(qs, x)
		}
		out["questions"] = qs
		return nil
	})
}

func (s *Server) evPreview(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Name, About, Image, Kind, Place, Address, Currency, Ask, Thanks string
		Starts                                                          string       `json:"starts_at"`
		Ends                                                            string       `json:"ends_at"`
		AskPhone                                                        string       `json:"ask_phone"`
		Price                                                           float64      `json:"price"`
		Seats                                                           int64        `json:"seats"`
		Guests                                                          int          `json:"guests"`
		Questions                                                       []surveyItem `json:"questions"`
		Page                                                            string       `json:"page"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	e := &mktEvent{ID: 0, Company: id.Company, Code: "preview", Name: first(in.Name, "Your event"), About: in.About, Image: in.Image, Kind: in.Kind, Place: in.Place, Address: in.Address, State: "open", Seats: in.Seats, Guests: in.Guests, Price: in.Price, Currency: strings.ToUpper(in.Currency), AskPhone: in.AskPhone, Ask: in.Ask, Thanks: in.Thanks, Starts: time.Now().Add(72 * time.Hour).Truncate(time.Hour)}
	if err := s.DB.Sys.QueryRow(ctx, "SELECT name,timezone FROM companies WHERE id=$1", id.Company).Scan(&e.Co, &e.Zone); err != nil {
		return nil, err
	}
	if t, err := anyTime(in.Starts); err == nil {
		e.Starts = t
	}
	e.Ends = e.Starts.Add(2 * time.Hour)
	if t, err := anyTime(in.Ends); err == nil && t.After(e.Starts) {
		e.Ends = t
	}
	for _, q := range in.Questions {
		if q.Label != "" && len(e.Questions) < 20 {
			e.Questions = append(e.Questions, q)
		}
	}
	d := s.evData(ctx, e)
	d["Page"], d["Form"], d["Shut"], d["Nonce"], d["Sample"] = "event", url.Values{}, "", "", true
	if in.Page == "pass" {
		c, err := qr.New(s.Cfg.PublicURL + "/events")
		if err != nil {
			return nil, err
		}
		d["Page"], d["P"], d["New"], d["Room"], d["Can"] = "pass", &eventPerson{Name: id.Name, State: "coming", Code: "preview"}, true, e.Kind != "place", true
		d["Picture"] = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG(6)))
	}
	var b strings.Builder
	err := eventTmpl.Execute(&b, d)
	return M{"html": noScripts(b.String())}, err
}

type evNew struct {
	Contact int64          `json:"contact_id"`
	Name    string         `json:"name"`
	Email   string         `json:"email"`
	Phone   string         `json:"phone"`
	Guests  int            `json:"guests"`
	Note    string         `json:"note"`
	Answers map[string]any `json:"answers"`
	Free    bool           `json:"free"`
	Over    bool           `json:"over"`
	Door    bool           `json:"door"`
}

// evTake puts somebody on the list who did not use the page.
func (s *Server) evTake(ctx context.Context, e *mktEvent, in evNew, source string, by int64) (*eventPerson, bool, error) {
	g := eventGuest{Name: strings.TrimSpace(in.Name), Email: strings.ToLower(strings.TrimSpace(in.Email)), Phone: strings.TrimSpace(in.Phone), Guests: in.Guests, Note: strings.TrimSpace(in.Note), Source: source, Free: in.Free, Over: in.Over, By: by, Came: in.Door}
	if in.Contact != 0 {
		var a, b, c string
		if err := s.DB.Sys.QueryRow(ctx, "SELECT name,email,phone_norm FROM contacts WHERE id=$1 AND company_id=$2", in.Contact, e.Company).Scan(&a, &b, &c); err != nil {
			return nil, false, badField("contact_id", "Choose a contact.")
		}
		g.Contact, g.Name, g.Email, g.Phone = in.Contact, first(g.Name, a), first(g.Email, b), first(g.Phone, c)
	}
	if g.Name == "" {
		return nil, false, badField("name", "Enter a name.")
	}
	if g.Email != "" && !mailWord.MatchString(g.Email) {
		return nil, false, badField("email", "This email address is not complete.")
	}
	if g.Guests < 0 || g.Guests > 20 || g.Guests > e.Guests && source == "api" {
		return nil, false, badField("guests", "Nobody can bring so many people.")
	}
	var err error
	if g.Phone != "" {
		if g.Phone, err = s.cleanPhone(ctx, e.Company, g.Phone); err != nil {
			return nil, false, badField("phone", "This phone number is not complete.")
		}
	}
	g.Answers = map[string]any{}
	for _, q := range e.Questions {
		if v, ok := in.Answers[q.ID]; ok {
			if t, ok := v.(string); ok {
				v = cutRunes(t, 4000)
			}
			g.Answers[q.ID] = v
		}
	}
	if g.Contact == 0 && g.Phone+g.Email != "" { // at the door a name is enough
		lead := leadIn{Name: g.Name, Phone: g.Phone, Email: g.Email}
		if e.Tag != "" {
			lead.Tags = []string{e.Tag}
		}
		if g.Contact, _, err = s.lead(ctx, e.Company, "event", lead); err != nil {
			return nil, false, err
		}
	} else if g.Contact == 0 && source != "door" {
		return nil, false, badField("email", "Enter an email address or a phone number.")
	}
	return s.evJoin(ctx, e, g)
}

func (s *Server) evAdd(r *http.Request, id *Ident) (any, error) {
	e, err := s.evOwn(r, id)
	if err != nil {
		return nil, err
	}
	var in evNew
	if err = body(r, &in); err != nil {
		return nil, err
	}
	source := "person"
	if in.Door {
		source, in.Over, in.Free = "door", true, true
	} else if !id.Can(evEdit) {
		return nil, forbidden()
	}
	if e.State == "cancelled" || e.over() && !in.Door {
		return nil, conflict("This event is over or cancelled.")
	}
	p, again, err := s.evTake(r.Context(), e, in, source, id.User)
	if err != nil {
		return nil, err
	}
	if again {
		if in.Door {
			return M{"id": p.ID, "state": p.State, "again": true}, s.evCame(r.Context(), e, p, id.User)
		}
		return nil, conflict(p.Name + " is on the list already.")
	}
	s.audit(r, id, "registered somebody", "mkt_event_people", p.ID, M{"event": e.Name, "name": p.Name})
	return M{"id": p.ID, "state": p.State}, nil
}

// evOff cancels an event and writes to everybody.
func (s *Server) evOff(r *http.Request, id *Ident) (any, error) {
	e, err := s.evOwn(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Words string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if e.over() {
		return nil, conflict("This event is over already.")
	}
	t, err := s.DB.Sys.Exec(r.Context(), "UPDATE mkt_events SET state='cancelled',seq=seq+1,untold=false,cancel_words=$2 WHERE id=$1 AND state<>'cancelled'", e.ID, cutRunes(strings.TrimSpace(in.Words), 1000))
	if err != nil {
		return nil, err
	} else if t.RowsAffected() == 0 {
		return nil, conflict("This event is cancelled already.")
	}
	if e, err = s.evBy(r.Context(), "e.id=$1", e.ID); err != nil {
		return nil, err
	}
	l, err := evPeople(r.Context(), s.DB.Sys, "p.event_id=$1 AND p.state<>'cancelled' ORDER BY p.id", e.ID)
	if err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(r.Context())
	go func() {
		defer safe.Catch()

		for i := range l {
			if err := s.evLeave(ctx, e, &l[i], "event", "The event was cancelled"); err != nil {
				slog.Error("cancelled event", "err", err)
			}
		}
	}()
	s.changed("mkt_events", e.Company)
	s.audit(r, id, "cancelled an event", "mkt_events", e.ID, M{"event": e.Name, "people": len(l)})
	return M{"people": len(l)}, nil
}

// evTell writes to the people of an event, about a change or in own words.
func (s *Server) evTell(r *http.Request, id *Ident) (any, error) {
	e, err := s.evOwn(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		To, Subject, Text string
		Moved, Skip       bool
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	in.Subject, in.Text = strings.TrimSpace(in.Subject), strings.TrimSpace(in.Text)
	if e.over() || e.State == "cancelled" || e.State == "draft" {
		return nil, conflict("Afterwards write to them with a campaign to a customer group. This is only for people who still come.")
	}
	where := "p.state<>'cancelled'"
	switch {
	case in.Moved:
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE mkt_events SET untold=false WHERE id=$1", e.ID); err != nil {
			return nil, err
		}
		if s.changed("mkt_events", e.Company); in.Skip {
			return M{"people": 0}, nil
		}
	case in.Subject == "" || len(in.Subject) > 200:
		return nil, badField("subject", "Enter a subject.")
	case in.Text == "" || len(in.Text) > 5000:
		return nil, badField("text", "Write what they should know.")
	case in.To == "coming" || in.To == "waiting" || in.To == "unpaid":
		where = "p.state='" + in.To + "'"
	case in.To != "all":
		return nil, badField("to", "Choose who gets it.")
	}
	if !in.Moved && !s.limits.ok("event-tell:"+itoa(e.ID), 5, time.Hour) {
		return nil, &Err{429, "slow_down", "They got five messages in the last hour. Wait a little.", ""}
	}
	l, err := evPeople(r.Context(), s.DB.Sys, "p.event_id=$1 AND "+where+" ORDER BY p.id", e.ID)
	if err != nil {
		return nil, err
	}
	ctx := context.WithoutCancel(r.Context())
	go func() {
		defer safe.Catch()

		for i := range l {
			if in.Moved {
				s.evLetter(ctx, e, &l[i], "moved", in.Text)
			} else {
				s.evLetter(ctx, e, &l[i], "words", strings.Join(strings.Fields(in.Subject), " ")+"\n"+in.Text)
			}
		}
	}()
	s.audit(r, id, "wrote to the people of an event", "mkt_events", e.ID, M{"event": e.Name, "people": len(l)})
	return M{"people": len(l)}, nil
}

// evCopy makes the same event again, once or for a whole series.
func (s *Server) evCopy(r *http.Request, id *Ident) (any, error) {
	e, err := s.evOwn(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Starts time.Time `json:"starts_at"`
		Every  string    `json:"every"`
		Times  int       `json:"times"`
		Open   bool      `json:"open"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	step := map[string][2]int{"": {0, 0}, "day": {0, 1}, "week": {0, 7}, "2weeks": {0, 14}, "month": {1, 0}}
	x, ok := step[in.Every]
	switch {
	case in.Starts.IsZero() || in.Starts.Before(time.Now()):
		return nil, badField("starts_at", "Choose a time that is still to come.")
	case !ok || in.Times < 0 || in.Times > 52:
		return nil, badField("times", "Make at most 52 at once.")
	}
	if in.Every == "" || in.Times == 0 {
		in.Times = 1
	}
	state := "draft"
	if in.Open && e.State != "draft" {
		state = "open"
	}
	first, long, ids := in.Starts.In(hours.Zone(e.Zone)), e.Ends.Sub(e.Starts), []int64{}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		for i := range in.Times {
			var n int64
			at := first.AddDate(0, 0, x[1]*i) // at the same hour, also when the clocks change
			if x[0] > 0 {                     // the 31st becomes the last day of a short month
				m := time.Date(first.Year(), first.Month()+time.Month(i), 1, first.Hour(), first.Minute(), 0, 0, first.Location())
				at = m.AddDate(0, 0, min(first.Day(), m.AddDate(0, 1, -1).Day())-1)
			}
			if err := tx.QueryRow(r.Context(), `INSERT INTO mkt_events(company_id,name,about,image,kind,place,address,map_url,join_url,starts_at,ends_at,state,listed,seats,wait_list,guests,close_hours,price,currency,hold_minutes,ask_phone,questions,ask,ask_ways,topic_id,thanks,remind,remind_ways,template_id,vars,owner_id,tag)
				SELECT company_id,name,about,image,kind,place,address,map_url,join_url,$2,$3,$4,listed,seats,wait_list,guests,close_hours,price,currency,hold_minutes,ask_phone,questions,ask,ask_ways,topic_id,thanks,remind,remind_ways,template_id,vars,owner_id,tag FROM mkt_events WHERE id=$1 RETURNING id`, e.ID, at, at.Add(long), state).Scan(&n); err != nil {
				return err
			}
			ids = append(ids, n)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.changed("mkt_events", e.Company)
	s.audit(r, id, "copied an event", "mkt_events", e.ID, M{"event": e.Name, "times": in.Times})
	return M{"ids": ids}, nil
}

func (s *Server) evAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx, act := r.Context(), r.PathValue("act")
	p, err := s.evPerson(ctx, "p.id=$1 AND p.company_id=$2", n, id.Company)
	if err != nil {
		return nil, err
	}
	e, err := s.evBy(ctx, "e.id=$1", p.Event)
	if err != nil {
		return nil, err
	}
	if act != "came" && act != "not-came" && !id.Can(evEdit) {
		return nil, forbidden()
	}
	switch act {
	case "came":
		if p.State == "cancelled" || e.State == "cancelled" {
			return nil, conflict("This registration is cancelled.")
		}
		err = s.evCame(ctx, e, p, id.User)
	case "not-came":
		_, err = s.DB.Sys.Exec(ctx, "UPDATE mkt_event_people SET came_at=NULL,came_by=NULL WHERE id=$1", p.ID)
		s.changed("mkt_event_people", e.Company)
		s.changed("mkt_events", e.Company)
	case "cancel":
		if p.State == "cancelled" || p.Came != nil {
			return nil, conflict("This is not possible any more.")
		}
		err = s.evLeave(ctx, e, p, "team", "Cancelled by "+id.Name)
	case "accept": // from the waiting list, without paying, or after a mistake
		if p.State == "coming" || e.State == "cancelled" || e.over() {
			return nil, conflict("This is not possible any more.")
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE mkt_event_people SET state='coming',why='',hold_until=NULL,cancelled_at=NULL WHERE id=$1", p.ID); err != nil {
			return nil, err
		}
		s.DB.Sys.Exec(ctx, "UPDATE payments SET status='cancelled' WHERE event_person_id=$1 AND status='open'", p.ID)
		p.State = "coming"
		s.evEmit(e, p, "registered", "source", p.Source)
		s.evLetter(ctx, e, p, "in", "")
	case "link":
		return M{"ticket": s.evPass(p)}, nil
	case "send":
		if p.State == "cancelled" || e.over() || p.Email == "" && p.Phone == "" {
			return nil, conflict("There is no ticket to send.")
		}
		s.evLetter(ctx, e, p, map[string]string{"coming": "in", "waiting": "wait", "unpaid": "pay"}[p.State], "")
	default:
		return nil, notFound()
	}
	if err == nil && act != "came" && act != "not-came" {
		s.audit(r, id, "registration "+act, "mkt_event_people", p.ID, M{"event": e.Name, "name": p.Name})
	}
	return M{"ticket": s.evPass(p)}, err
}

// evDoors are the events that somebody may stand at now.
func (s *Server) evDoors(r *http.Request, id *Ident) (rows any, err error) {
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err = db.List(r.Context(), tx, `SELECT e.id,e.name,e.kind,e.place,e.starts_at,e.ends_at,e.seats,(SELECT count(*) FROM mkt_event_people p WHERE p.event_id=e.id AND p.state='coming') AS coming,(SELECT coalesce(sum(1+p.guests),0) FROM mkt_event_people p WHERE p.event_id=e.id AND p.state='coming') AS heads,
			(SELECT count(*) FROM mkt_event_people p WHERE p.event_id=e.id AND p.came_at IS NOT NULL) AS came,(SELECT coalesce(sum(1+p.guests),0) FROM mkt_event_people p WHERE p.event_id=e.id AND p.came_at IS NOT NULL) AS came_heads
			FROM mkt_events e WHERE e.state IN ('open','closed') AND e.kind<>'online' AND e.ends_at>now()-interval '12 hours' ORDER BY (e.starts_at<now()+interval '12 hours') DESC,e.starts_at LIMIT 50`)
		return err
	})
	return M{"rows": rows}, err
}

// evScan checks a ticket at the door.
func (s *Server) evScan(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Code  string `json:"code"`
		Event int64  `json:"event_id"`
		Any   bool   `json:"any"` // let them in although something is not right
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	code := strings.TrimSpace(in.Code)
	if u, err := url.Parse(code); err == nil { // the whole address out of the code, or the link of the ticket
		code = strings.TrimRight(u.Path, "/")
		code = code[strings.LastIndex(code, "/")+1:]
	}
	ctx := r.Context()
	p, err := s.evPerson(ctx, "p.code=$1 AND p.company_id=$2", code, id.Company)
	if db.NotFound(err) {
		return M{"result": "unknown"}, nil
	} else if err != nil {
		return nil, err
	}
	e, err := s.evBy(ctx, "e.id=$1", p.Event)
	if err != nil {
		return nil, err
	}
	out := M{"event": e.Name, "event_id": e.ID, "starts_at": e.Starts, "id": p.ID, "name": p.Name, "guests": p.Guests, "state": p.State, "came_at": p.Came, "result": "ok"}
	now := time.Now()
	switch {
	case p.State == "cancelled" || e.State == "cancelled":
		out["result"] = "cancelled"
	case p.Came != nil:
		out["result"] = "again"
	case in.Event != 0 && in.Event != e.ID:
		out["result"] = "other"
	case !in.Any && (now.Before(e.Starts.Add(-12*time.Hour)) || now.After(e.Ends.Add(12*time.Hour))):
		out["result"] = "day"
	case !in.Any && p.State != "coming":
		out["result"] = p.State
	default:
		err = s.evCame(ctx, e, p, id.User)
		out["came_at"] = p.Came
	}
	return out, err
}

func eventReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const held = " e.starts_at>=$1 AND e.starts_at<$2 AND e.state IN ('open','closed')"
	one("totals", `SELECT (SELECT count(*) FROM mkt_events e WHERE`+held+`) AS events,(SELECT count(*) FROM mkt_event_people WHERE created_at>=$1 AND created_at<$2) AS registered,(SELECT count(*) FROM mkt_event_people WHERE cancelled_at>=$1 AND cancelled_at<$2) AS cancelled,
		(SELECT count(*) FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE`+held+` AND p.state='coming' AND e.ends_at<now()) AS expected,(SELECT count(*) FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE`+held+` AND p.came_at IS NOT NULL AND e.ends_at<now()) AS came,
		(SELECT count(DISTINCT p.contact_id) FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id JOIN contacts k ON k.id=p.contact_id WHERE`+held+` AND k.source='event') AS fresh,(SELECT coalesce(sum(amount*money_rate(currency,$3)),0)::float8 FROM payments WHERE event_person_id IS NOT NULL AND status='paid' AND paid_at>=$1 AND paid_at<$2) AS amount,$3::text AS currency`, sp.from, sp.to, sp.cur)
	list("series", grid("count(x.id) AS registered,count(x.id) FILTER (WHERE x.state='cancelled') AS cancelled", "mkt_event_people", "created_at", ""), sp.from, sp.to, sp.tz)
	list("rows", `SELECT e.id,e.name,e.starts_at,e.kind,e.seats,e.ends_at<now() AS over,count(p.id) AS registered,count(p.id) FILTER (WHERE p.state='coming') AS coming,count(p.came_at) AS came,count(p.id) FILTER (WHERE p.state='cancelled') AS cancelled,count(p.id) FILTER (WHERE p.state='waiting') AS waiting,coalesce(sum(p.paid*money_rate(e.currency,$3)),0)::float8 AS amount
		FROM mkt_events e LEFT JOIN mkt_event_people p ON p.event_id=e.id WHERE`+held+` OR e.state IN ('open','closed') AND EXISTS(SELECT 1 FROM mkt_event_people y WHERE y.event_id=e.id AND y.created_at>=$1 AND y.created_at<$2) GROUP BY e.id ORDER BY e.starts_at DESC LIMIT 100`, sp.from, sp.to, sp.cur)
	list("sources", "SELECT source AS name,count(*) AS n,count(came_at) AS came FROM mkt_event_people WHERE created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("ahead", `SELECT x.name,count(*) AS n FROM (SELECT CASE WHEN d<1 THEN 'On the day' WHEN d<3 THEN '1 to 3 days before' WHEN d<7 THEN '3 to 7 days before' WHEN d<14 THEN '1 to 2 weeks before' ELSE 'Earlier' END AS name,CASE WHEN d<1 THEN 1 WHEN d<3 THEN 2 WHEN d<7 THEN 3 WHEN d<14 THEN 4 ELSE 5 END AS i FROM (SELECT extract(epoch FROM e.starts_at-p.created_at)/86400 AS d FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE p.source='page' AND p.created_at>=$1 AND p.created_at<$2) y) x GROUP BY x.name,x.i ORDER BY x.i`, sp.from, sp.to)
}
