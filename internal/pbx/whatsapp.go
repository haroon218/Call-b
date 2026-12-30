package pbx

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ari"
)

// WhatsApp calls. Meta sends them over SIP to the line of the number. From there they are calls like any other: flows, queues, transfers, recordings and monitoring work the same.

// WACall is the WhatsApp side of a call.
type WACall struct {
	Line, Account, Company, Trunk int64
	Number                        string // our number, digits
	Peer, User, Name              string // the customer: number (or user ID when the number is hidden), user ID, name in WhatsApp
	ID, Ref                       string // Meta's ID of the call; what the button or link carried
	Conv, Contact                 int64
	ContactName                   string
}

var waID = regexp.MustCompile(`^[A-Z]{2}\.[A-Za-z0-9.]{3,150}$`)

// waLineOf finds the line behind a number that Meta called.
func (e *Engine) waLineOf(number string) (w *WACall, dest Dest, max int) {
	w = &WACall{Number: number}
	var id *int64
	if e.DB.Sys.QueryRow(e.ctx, "SELECT w.id,w.account_id,w.company_id,w.trunk_id,w.dest_type,w.dest_id,w.max_channels FROM wa_lines w JOIN meta_accounts a ON a.id=w.account_id AND a.enabled JOIN companies c ON c.id=w.company_id AND c.modules @> ARRAY['meta','calls'] WHERE w.enabled AND w.trunk_id IS NOT NULL AND w.number=$1", number).
		Scan(&w.Line, &w.Account, &w.Company, &w.Trunk, &dest.Type, &id, &max) != nil {
		return nil, dest, 0
	}
	if id != nil {
		dest.ID = *id
	}
	return
}

// header reads a SIP header of the INVITE.
func (e *Engine) header(l *Leg, name string) string {
	var v struct{ Value string }
	e.ARI.Do(e.ctx, "GET", "/channels/"+l.ID+"/variable", Q{"variable": "PJSIP_HEADER(read," + name + ")"}, nil, &v)
	return cutTo(strings.TrimSpace(v.Value), 512)
}

func cutTo(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// fromWhatsApp handles a call from a customer who pressed the call button.
func (e *Engine) fromWhatsApp(l *Leg, ch *ari.Channel) {
	w, dest, max := e.waLineOf(l.Endpoint)
	reject := func(code string) { e.ARI.Delete(e.ctx, "/channels/"+l.ID, Q{"reason_code": code}) }
	if w == nil {
		reject("1")
		return
	}
	if e.trunkLoad(w.Trunk) >= max {
		reject("17")
		return
	}
	l.Trunk = w.Trunk
	w.ID, w.Ref = e.header(l, "x-wa-meta-wacid"), first(e.header(l, "x-wa-meta-cta-payload"), e.header(l, "x-wa-meta-deeplink-payload"))
	w.User, w.Name = first(e.header(l, "x-wa-meta-user-id"), e.header(l, "x-wa-meta-parent-user-id")), e.header(l, "x-wa-meta-username")
	from := strings.TrimPrefix(ch.Caller.Number, "+")
	if waID.MatchString(from) { // people with a username may hide their number
		w.User, from = first(w.User, from), ""
	} else if !numberRe.MatchString(from) {
		from = ""
	}
	w.Peer = first(from, w.User)
	shown := from
	switch {
	case from != "":
	case w.Name != "":
		shown = "@" + strings.TrimPrefix(w.Name, "@")
	default:
		shown = "anonymous"
	}
	e.arrive(l, arrival{company: w.Company, trunk: w.Trunk, from: shown, dialed: w.Number, dest: dest, wa: w})
}

func first(l ...string) string {
	for _, s := range l {
		if s != "" {
			return s
		}
	}
	return ""
}

// withWhatsApp marks a call as a WhatsApp call and links it to the chat.
func (e *Engine) withWhatsApp(c *Call, w *WACall) {
	c.wa = w
	if e.WAArrived != nil && w.Conv == 0 && w.Peer != "" {
		e.WAArrived(w)
	}
	id := func(n int64) any {
		if n == 0 {
			return nil
		}
		return n
	}
	var wacid any
	if w.ID != "" {
		wacid = w.ID
	}
	c.mu.Lock()
	c.contact, c.name = w.Contact, first(w.ContactName, w.Name)
	c.mu.Unlock()
	c.Vars["channel"], c.Vars["wa_ref"] = "whatsapp", w.Ref
	if w.Contact != 0 {
		c.Vars["name"], c.Vars["contact_id"] = c.name, fmt.Sprint(w.Contact)
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET via='whatsapp',conversation_id=$2,contact_id=$3,wa_ref=$4 WHERE id=$1", c.ID, id(w.Conv), id(w.Contact), w.Ref)
	if wacid != nil { // Meta's notice can be faster than the call itself; then its row makes way
		e.DB.Sys.Exec(e.ctx, "DELETE FROM calls WHERE company_id=$1 AND wacid=$2 AND id<>$3 AND answered_at IS NULL AND result='not_reached'", c.Company, wacid, c.ID)
		e.DB.Sys.Exec(e.ctx, "UPDATE calls SET wacid=$2 WHERE id=$1", c.ID, wacid)
	}
}

// waChat finds the line and the customer of a conversation, for a call that we start.
func (e *Engine) waChat(company, conv int64) (*WACall, int, error) {
	w := &WACall{Company: company, Conv: conv}
	var on bool
	var max int
	var contact *int64
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT w.id,w.account_id,coalesce(w.trunk_id,0),w.number,w.max_channels,w.enabled AND w.state='on' AND a.enabled,v.peer_id,v.peer_user,v.peer_name,v.contact_id,coalesce(k.name,'')
		FROM conversations v JOIN meta_accounts a ON a.id=v.account_id JOIN wa_lines w ON w.account_id=v.account_id LEFT JOIN contacts k ON k.id=v.contact_id WHERE v.id=$1 AND v.company_id=$2 AND v.kind='dm'`, conv, company).
		Scan(&w.Line, &w.Account, &w.Trunk, &w.Number, &max, &on, &w.Peer, &w.User, &w.Name, &contact, &w.ContactName)
	if err != nil || !on || w.Trunk == 0 {
		return nil, 0, errors.New("WhatsApp calls are not switched on for this number.")
	}
	if contact != nil {
		w.Contact = *contact
	}
	return w, max, nil
}

// startWhatsApp calls a customer over WhatsApp. Whether the customer allows that was checked before; Meta checks again.
func (e *Engine) startWhatsApp(l *Leg, x *Ext, conv int64, source string) {
	w, max, err := e.waChat(x.Company, conv)
	if err != nil {
		e.Hub.ToUser(x.User, "notice", map[string]any{"text": err.Error()})
		e.hangup(l)
		return
	}
	to := w.Peer
	if waID.MatchString(to) {
		to = first("@"+strings.TrimPrefix(w.Name, "@"), "anonymous")
	}
	c, err := e.newCall(x.Company, "outbound", source, x.Number, to)
	if err != nil {
		e.hangup(l)
		return
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET linkedid=$2, agent_id=nullif($3,0) WHERE id=$1", c.ID, l.ID, x.User)
	e.withWhatsApp(c, w)
	c.log(e, "dialed", map[string]any{"by": x.Number, "number": to, "via": "whatsapp"})
	c.mu.Lock()
	c.user, c.agent = x.User, l
	c.mu.Unlock()
	e.ARI.Post(e.ctx, "/channels/"+l.ID+"/ring", nil)
	e.setBusy(x.User, c.ID, true)
	c.setStatus(e, "dialing")
	fail := func(reason string) {
		if l.Alive() {
			e.Hub.ToUser(x.User, "notice", map[string]any{"text": reason})
		}
		e.finish(c, "system")
		e.setBusy(x.User, c.ID, false)
	}
	if e.liveCalls(c.co.ID) > c.co.MaxChannels || e.trunkLoad(w.Trunk) >= max {
		fail("All lines are in use. Try again in a moment.")
		return
	}
	e.Emit(c.Company, "call.started", map[string]any{"id": c.ID, "direction": "outbound", "via": "whatsapp", "from": x.Number, "to": to, "user_id": x.User})
	cust, err := e.dialWhatsApp(l.ctx, c, w, 45)
	if err != nil {
		fail(err.Error())
		return
	}
	c.cust = cust
	if e.connectCaller(c, l) {
		e.routeAfter(c, e.talk(c, party{leg: l, user: x.User, ext: x}, x.Record, ""))
	}
	e.finish(c, "")
}

func (e *Engine) dialWhatsApp(ctx context.Context, c *Call, w *WACall, secs int) (*Leg, error) {
	number := w.Peer
	if !waID.MatchString(number) {
		number = "+" + strings.TrimPrefix(number, "+")
	}
	b, err := e.quote(c.Company, c.Client, w.Trunk, c.module(), "out", strings.TrimPrefix(number, "+"))
	if err != nil {
		c.log(e, "not_allowed", map[string]any{"trunk": w.Trunk, "reason": err.Error()})
		c.mu.Lock()
		c.result = map[bool]string{true: "no_balance", false: "failed"}[errors.Is(err, ErrBalance)]
		c.mu.Unlock()
		return nil, err
	}
	b.call = c.ID
	l := e.originate(origin{endpoint: "PJSIP/" + number + "@" + w.Number, callerID: "+" + w.Number, account: c.Company, timeout: secs, trunk: w.Trunk, bill: b})
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET trunk_id=$2 WHERE id=$1", c.ID, w.Trunk)
	select {
	case <-l.up:
		return l, nil
	case <-ctx.Done():
		e.hangup(l)
		return nil, errHangup
	case <-l.Done():
	}
	cause := int(l.cause.Load())
	c.log(e, "line_failed", map[string]any{"trunk": w.Trunk, "cause": cause, "rang": l.ringing.Load(), "via": "whatsapp"})
	text, res := waCause(cause)
	c.mu.Lock()
	c.result = res
	c.mu.Unlock()
	return nil, errors.New(text)
}

// waCause explains why Meta did not connect a call.
func waCause(cause int) (text, result string) {
	switch cause {
	case 17:
		return "The customer declined the call.", "declined"
	case 0, 16, 18, 19:
		return "The customer did not answer.", "no_answer"
	case 21:
		return "WhatsApp did not connect this call. The customer has to allow calls from you first.", "not_allowed"
	case 1, 28:
		return "This person cannot be reached on WhatsApp.", "bad_number"
	}
	return "The line to WhatsApp is not available. Look at the page WhatsApp calling.", "failed"
}

// WAReady waits a moment after we answered: WhatsApp opens the sound only then, and would cut the first word.
func (l *Leg) settleSound() {
	select {
	case <-time.After(600 * time.Millisecond):
	case <-l.Done():
	}
}

// WAHangup ends what is still running over a line that was switched off.
func (e *Engine) WAHangup(trunk int64) {
	e.mu.Lock()
	ls := []*Leg{}
	for _, l := range e.legs {
		if l.Trunk == trunk {
			ls = append(ls, l)
		}
	}
	e.mu.Unlock()
	for _, l := range ls {
		e.hangup(l)
	}
}

// via says how the outside person reached us.
func (c *Call) via() string {
	if c.web != nil {
		return "web"
	}
	if c.wa != nil {
		return "whatsapp"
	}
	return "phone"
}
