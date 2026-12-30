package pbx

import (
	"fmt"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/safe"
)

// Calls from a website. The browser of the visitor signs in for one call only. From there it is a call like any other: flows, queues, transfers, recordings and monitoring work the same.

// WebCall is the website side of a call.
type WebCall struct {
	ID      int64  `json:"-"`
	Line    int64  `json:"line_id"`
	Name    string `json:"line"`   // of the button, as the team calls it
	Page    string `json:"page"`   // where the visitor pressed it
	Title   string `json:"title"`  // of that page
	Topic   string `json:"topic"`  // what the visitor chose
	Email   string `json:"email"`  // what the visitor typed
	Sure    bool   `json:"sure"`   // the number is proved, not only typed
	Proved  string `json:"proved"` // signature, account or chat; empty: nobody proved who this is
	Maybe   int64  `json:"maybe,omitempty"`
	Looks   string `json:"maybe_name,omitempty"` // a contact with the number or address that the visitor typed
	Device  string `json:"device"`
	Who     string `json:"-"`
	Phone   string `json:"-"`
	Contact int64  `json:"-"`
	Conv    int64  `json:"-"`
	Minutes int    `json:"-"`
	max     int
}

// WebEndpoint is the name of the sign-in of one call.
func WebEndpoint(id int64) string { return fmt.Sprintf("w%d", id) }

// fromWeb handles a call from the browser of a visitor.
func (e *Engine) fromWeb(l *Leg, ch *ari.Channel) {
	reject := func(code string) { e.ARI.Delete(e.ctx, "/channels/"+l.ID, Q{"reason_code": code}) }
	w := &WebCall{ID: atoi(strings.TrimPrefix(l.Endpoint, "w"))}
	var company int64
	var typ *string
	var dest, queue, contact, conv *int64
	// One sign-in is one call: whoever calls a second time with it is turned away.
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT v.company_id,x.id,x.name,x.max_calls,x.max_minutes,x.dest_type,x.dest_id,v.queue_id,v.name,v.phone,v.email,v.topic,v.page,v.page_title,v.proved,v.contact_id,v.conversation_id,concat_ws(', ',nullif(v.browser,''),nullif(v.device,'')),v.phone_ok
		FROM web_calls v JOIN web_lines x ON x.id=v.line_id AND x.enabled WHERE v.id=$1 AND v.open AND v.call_id IS NULL`, w.ID).
		Scan(&company, &w.Line, &w.Name, &w.max, &w.Minutes, &typ, &dest, &queue, &w.Who, &w.Phone, &w.Email, &w.Topic, &w.Page, &w.Title, &w.Proved, &contact, &conv, &w.Device, &w.Sure)
	if err != nil {
		reject("21")
		return
	}
	if contact != nil {
		w.Contact = *contact
	}
	if conv != nil {
		w.Conv = *conv
	}
	if e.WebLoad(w.Line) >= w.max {
		reject("17")
		return
	}
	var d Dest
	if typ != nil && dest != nil {
		d = Dest{Type: *typ, ID: *dest}
	}
	if queue != nil {
		d = Dest{Type: "queue", ID: *queue}
	}
	from := w.Phone
	if from == "" {
		from = "anonymous"
	}
	e.arrive(l, arrival{company: company, from: from, dialed: "web", dest: d, web: w})
	e.WebOver(w.ID)
}

// Caller is the number that we can trust: what somebody typed on a website is not.
func (c *Call) Caller() string {
	if c.web != nil && !c.web.Sure {
		return "anonymous"
	}
	return c.Outside()
}

// SetContact tells the people on a call who the customer is, once an agent has found out.
func (e *Engine) SetContact(company, call, contact int64, name string) {
	e.mu.Lock()
	c := e.calls[call]
	if c == nil || c.Company != company {
		e.mu.Unlock()
		return
	}
	c.mu.Lock()
	c.contact, c.name = contact, name
	if c.web != nil {
		w := *c.web
		w.Maybe, w.Looks = 0, ""
		c.web = &w
	}
	c.mu.Unlock()
	e.mu.Unlock()
	e.show(c)
}

// WebLoad is how many people talk or wait over one button at this moment.
func (e *Engine) WebLoad(line int64) (n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.calls {
		if c.web != nil && c.web.Line == line {
			n++
		}
	}
	return
}

// WebOver takes the sign-in away.
func (e *Engine) WebOver(id int64) {
	provision.Remove(e.ctx, e.DB.Sys, WebEndpoint(id))
	e.DB.Sys.Exec(e.ctx, "UPDATE web_calls SET open=false WHERE id=$1", id)
}

// withWeb marks a call as a call from the website and shows who it is.
func (e *Engine) withWeb(c *Call, w *WebCall) {
	c.web = w
	if e.WebArrived != nil {
		e.WebArrived(w, c.Company)
	}
	c.mu.Lock()
	c.contact, c.name = w.Contact, w.Who
	c.mu.Unlock()
	c.Vars["channel"], c.Vars["topic"], c.Vars["page"], c.Vars["email"] = "web", w.Topic, w.Page, w.Email
	if !w.Sure { // a flow must not take a typed number for the number of the caller
		c.Vars["caller"], c.Vars["phone"], c.Vars["typed_phone"] = "anonymous", "", w.Phone
	}
	if w.Who != "" {
		c.Vars["name"] = w.Who
	}
	id := func(n int64) any {
		if n == 0 {
			return nil
		}
		return n
	}
	if w.Contact != 0 {
		c.Vars["contact_id"] = fmt.Sprint(w.Contact)
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET via='web',conversation_id=$2,contact_id=$3 WHERE id=$1", c.ID, id(w.Conv), id(w.Contact))
	e.DB.Sys.Exec(e.ctx, "UPDATE web_calls SET call_id=$2,contact_id=$3 WHERE id=$1", w.ID, c.ID, id(w.Contact))
	time.AfterFunc(time.Duration(w.Minutes)*time.Minute, func() {
		defer safe.Catch()
		if c.cust.Alive() {
			c.log(e, "too_long", map[string]any{"minutes": w.Minutes})
			e.finish(c, "system")
		}
	})
}

// WebState tells the visitor what happens with their call.
type WebState struct {
	Talked bool   `json:"talked,omitempty"` // somebody answered before the end
	Status string `json:"status"`           // calling, waiting, talking, held, ended
	Place  int    `json:"place,omitempty"`
	With   string `json:"with,omitempty"`
}

func (e *Engine) WebState(id int64) (v WebState, call int64) {
	v.Status = "ended"
	e.mu.Lock()
	var c *Call
	for _, x := range e.calls {
		if x.web != nil && x.web.ID == id {
			c = x
		}
	}
	if c == nil {
		e.mu.Unlock()
		return
	}
	c.mu.Lock()
	call = c.ID
	switch c.status {
	case "talking":
		v.Status = "talking"
		if a := e.agents[c.user]; a != nil {
			v.With = a.Name
		} else if c.ai != "" {
			v.With = c.ai
		}
	case "ai":
		v.Status, v.With = "talking", c.ai
	case "held", "parked":
		v.Status = "held"
	case "queued":
		v.Status, v.Place = "waiting", 1
	default:
		v.Status = "calling"
	}
	q, at, prio, wait := c.queue, c.queuedAt, c.priority, c.status == "queued"
	c.mu.Unlock()
	if wait {
		for _, x := range e.calls {
			if x == c {
				continue
			}
			x.mu.Lock()
			if x.status == "queued" && x.queue == q && (x.priority > prio || x.priority == prio && x.queuedAt.Before(at)) {
				v.Place++
			}
			x.mu.Unlock()
		}
	}
	e.mu.Unlock()
	return
}
