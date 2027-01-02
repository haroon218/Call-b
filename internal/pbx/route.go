package pbx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/safe"
)

// fromTrunk handles a call that arrives from outside.
func (e *Engine) fromTrunk(l *Leg, ch *ari.Channel, exten string) {
	if !strings.HasPrefix(l.Endpoint, "t") { // the lines of WhatsApp have the name of their number
		e.fromWhatsApp(l, ch)
		return
	}
	trunk := atoi(strings.TrimPrefix(l.Endpoint, "t"))
	l.Trunk = trunk
	dialed := strings.TrimPrefix(exten, "+")
	var company, dest *int64
	var typ string
	// The number must belong to this trunk, or to another trunk of the same provider.
	err := e.DB.Sys.QueryRow(e.ctx, `SELECT n.company_id,n.dest_type,n.dest_id FROM numbers n JOIN trunks t ON t.id=n.trunk_id JOIN trunks me ON me.id=$2
		WHERE n.number=$1 AND n.company_id IS NOT NULL AND (n.trunk_id=me.id OR t.host=me.host) ORDER BY (n.trunk_id=me.id) DESC LIMIT 1`, dialed, trunk).Scan(&company, &typ, &dest)
	if err != nil {
		e.ARI.Delete(e.ctx, "/channels/"+l.ID, Q{"reason_code": "1"}) // unallocated number
		return
	}
	from := ch.Caller.Number
	if !numberRe.MatchString(from) {
		from = "anonymous"
	}
	d := Dest{Type: typ}
	if dest != nil {
		d.ID = *dest
	}
	e.arrive(l, arrival{company: *company, trunk: trunk, from: from, dialed: dialed, dest: d})
}

// arrival is a call from outside that found its company.
type arrival struct {
	company, trunk int64
	from, dialed   string
	dest           Dest
	wa             *WACall  // came over WhatsApp
	web            *WebCall // came from a website
}

func (e *Engine) arrive(l *Leg, a arrival) {
	reject := func(code string) { e.ARI.Delete(e.ctx, "/channels/"+l.ID, Q{"reason_code": code}) }
	from, dialed := a.from, a.dialed
	co, err := e.company(a.company)
	if err != nil || co.Status == "suspended" {
		reject("21")
		return
	}
	if e.liveCalls(co.ID) >= co.MaxChannels {
		reject("17") // busy
		return
	}
	var b *bill
	if a.web == nil { // a call from the website uses no carrier and costs nothing
		if b, err = e.quote(co.ID, 0, a.trunk, "calls", "in", dialed); err != nil { // an inbound price that the balance cannot pay
			reject("21")
			return
		}
	}
	ban := ""
	if a.web == nil || from != "anonymous" { // who calls from the website has no number to hide
		ban = e.blocked(co, from)
	}
	if ban == "reject" || ban == "busy" {
		reject(map[string]string{"reject": "21", "busy": "17"}[ban])
		return
	}
	if a.dest.Type == "fax" { // a number only for faxes: no call for the team
		line := e.faxLine(co.ID, a.dest.ID)
		if line == nil || !line.on || ban != "" {
			reject("21")
			return
		}
		if b != nil {
			b.module = "fax"
		}
		e.meter(l, b)
		e.takeFax(l, line, from, dialed, 0)
		return
	}
	c, err := e.newCall(co.ID, "inbound", "trunk", from, dialed)
	if err != nil {
		reject("38")
		return
	}
	c.cust = l
	if b != nil {
		b.call = c.ID
		e.meter(l, b)
	}
	e.ARI.Post(e.ctx, "/channels/"+l.ID+"/variable", Q{"variable": "CHANNEL(accountcode)", "value": fmt.Sprint(co.ID)})
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET trunk_id=nullif($2::bigint,0), linkedid=$3 WHERE id=$1", c.ID, a.trunk, l.ID)
	about := map[string]any{"number": dialed, "from": from}
	started := map[string]any{"id": c.ID, "direction": "inbound", "from": from, "to": dialed}
	if a.wa != nil {
		about["via"], started["via"] = "whatsapp", "whatsapp"
	}
	if a.web != nil {
		about["via"], about["page"], about["topic"] = "web", a.web.Page, a.web.Topic
		started["via"], started["page"], started["topic"], started["email"], started["name"] = "web", a.web.Page, a.web.Topic, a.web.Email, a.web.Who
	}
	c.log(e, "arrived", about)
	if a.wa != nil {
		e.withWhatsApp(c, a.wa)
	} else if a.web != nil {
		e.withWeb(c, a.web)
	} else {
		e.matchContact(c)
	}
	e.Emit(co.ID, "call.started", started)
	if ban == "message" {
		c.log(e, "blocked", nil)
		c.mu.Lock()
		c.result = "blocked"
		c.mu.Unlock()
		e.say(c, "", "This number does not take your calls. Goodbye.")
		e.finish(c, "system")
		return
	}
	if a.dest.Type == "" {
		e.answer(c, l)
		e.say(c, "", map[bool]string{true: "Nobody is here for this button yet. Goodbye.", false: "This number is not in use yet. Goodbye."}[a.web != nil])
	}
	e.route(c, a.dest)
}

var parkRe = regexp.MustCompile(`^\*?(7[0-9]{2})$`)

// fromExtension handles a call that a colleague starts from a phone or the softphone.
func (e *Engine) fromExtension(l *Leg, ch *ari.Channel, dialed string) {
	x := e.ext("endpoint_id=$1", l.Endpoint)
	if x == nil {
		d := e.desk(l.Endpoint)
		if d == nil {
			e.hangup(l)
			return
		}
		if strings.HasPrefix(dialed, "*77") || strings.HasPrefix(dialed, "*76") {
			e.deskSign(l, d, dialed)
			return
		}
		if d.ext != 0 {
			x = e.ext("id=$1", d.ext)
		}
		if x == nil {
			if x = e.guestAt(d, dialed); x == nil {
				e.tell(l, d.company, "Nobody is signed in at this phone. Dial star seven seven to sign in.")
				return
			}
		}
	}
	// The softphone passes what the call belongs to in SIP headers.
	hdr := func(n string) string {
		var v struct{ Value string }
		e.ARI.Do(e.ctx, "GET", "/channels/"+l.ID+"/variable", Q{"variable": "PJSIP_HEADER(read," + n + ")"}, nil, &v)
		return v.Value
	}
	e.startCall(l, x, dialed, "manual", hdr)
}

// startCall connects the phone l of extension x with whatever was dialed: a parked call, a colleague, a queue or a number outside.
func (e *Engine) startCall(l *Leg, x *Ext, dialed, source string, hdr func(string) string) {
	if chat := atoi(hdr("X-Chat")); chat != 0 { // from a chat: the call goes over WhatsApp
		e.startWhatsApp(l, x, chat, source)
		return
	}
	if m := parkRe.FindStringSubmatch(dialed); m != nil {
		slot := int(atoi(m[1]))
		e.mu.Lock()
		p := e.parked[x.Company][slot]
		e.mu.Unlock()
		if p != nil {
			e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil)
			l.markUp()
			if e.Command(p, cmd{op: "pickup", leg: l, user: x.User, party: &party{leg: l, user: x.User, ext: x, at: l.Endpoint}}) != nil {
				e.hangup(l)
			}
			return
		}
	}
	if n, ok := strings.CutPrefix(dialed, "*78"); ok && atoi(n) > 0 { // a practice call, made ready in the panel
		e.startInside(l, x, "practice", "Practice", Dest{Type: "practice", ID: atoi(n)})
		return
	}
	if e.code(l, x, dialed) {
		return
	}
	number, intercom := strings.CutPrefix(dialed, "*74") // speak without ringing
	if intercom {
		dialed = number
	}
	if short, ok := strings.CutPrefix(dialed, "*"); ok { // a short code from the phone book
		var n string
		if e.DB.Sys.QueryRow(e.ctx, "SELECT phone FROM phonebook WHERE company_id=$1 AND code=$2", x.Company, short).Scan(&n) == nil {
			dialed = n
		}
	}
	var other *Ext
	var in Dest // a queue, a group or a forwarded colleague
	if d, ok := e.inside(x.Company, dialed); ok {
		if d.Type == "extension" {
			other = e.destExt(x.Company, d)
		} else {
			in = d
		}
	}
	if other != nil && other.ID != x.ID {
		if to, why := e.away(other); to != "" || why == "busy" || why == "offline" {
			in, other = Dest{Type: "extension", ID: other.ID}, nil
		}
	}
	if in.Type != "" {
		e.startInside(l, x, source, dialed, in)
		return
	}
	dir := "outbound"
	if other != nil {
		dir = "internal"
	}
	c, err := e.newCall(x.Company, dir, source, x.Number, dialed)
	if err != nil {
		e.hangup(l)
		return
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET linkedid=$2, agent_id=nullif($3,0) WHERE id=$1", c.ID, l.ID, x.User)
	c.log(e, "dialed", map[string]any{"by": x.Number, "number": dialed})
	me := party{leg: l, user: x.User, ext: x, at: l.Endpoint}
	c.starterExt, c.intercom = x.ID, intercom && other != nil && other.Intercom
	c.mu.Lock()
	c.user, c.agent = x.User, l
	c.mu.Unlock()
	e.ARI.Post(e.ctx, "/channels/"+l.ID+"/ring", nil)
	fail := func(reason string) {
		if l.Alive() {
			e.Hub.ToUser(x.User, "notice", map[string]any{"text": reason})
		}
		e.finish(c, "system")
		e.setBusy(x.User, c.ID, false)
	}
	if other != nil {
		if other.ID == x.ID {
			fail("That is your own extension.")
			return
		}
		c.mu.Lock()
		c.name, c.peerUser, c.peerName = x.Name, other.User, other.Name
		c.mu.Unlock()
		e.setBusy(x.User, c.ID, true)
		e.setRinging(other.User, c.ID)
		c.setStatus(e, "dialing")
		p := e.ring(l.ctx, c, []*party{{user: other.User, ext: other}}, other.Ring)
		if p == nil {
			if l.Alive() && other.OnNoAnswer != "" {
				c.cust = l
				c.mu.Lock()
				c.agent, c.user, c.peerUser, c.peerName = nil, 0, 0, ""
				c.mu.Unlock()
				e.setBusy(other.User, c.ID, false)
				port, err := e.forward(c, other, other.OnNoAnswer, "no_answer")
				if err != nil || port == "after" {
					e.routeAfter(c, err)
					e.finish(c, "")
					e.setBusy(x.User, c.ID, false)
					return
				}
			}
			if l.Alive() && other.Voicemail {
				c.cust = l
				c.mu.Lock()
				c.agent = nil
				c.mu.Unlock()
				e.voicemail(c, other, flow.Prompt{})
			}
			e.setBusy(other.User, c.ID, false)
			fail(other.Name + " did not answer.")
			return
		}
		if p.ext != nil && p.ext.ID != other.ID { // a colleague took the call
			e.setBusy(other.User, c.ID, false)
			other = p.ext
			c.mu.Lock()
			c.peerUser, c.peerName = other.User, other.Name
			c.mu.Unlock()
		}
		c.cust = p.leg
		if e.connectCaller(c, l) {
			e.setBusy(other.User, c.ID, true)
			e.routeAfter(c, e.talk(c, me, x.Record, ""))
			e.setBusy(other.User, c.ID, false)
		}
		e.finish(c, "")
		return
	}

	co := c.co
	if !numberRe.MatchString(dialed) || len(dialed) < 3 {
		fail("“" + dialed + "” is not a number that can be called.")
		return
	}
	if e.liveCalls(co.ID) > co.MaxChannels {
		fail("All lines of your plan are in use.")
		return
	}
	c.Campaign, c.Order = atoi(hdr("X-Campaign")), atoi(hdr("X-Order"))
	e.attachPreview(c, x.User)
	e.matchContact(c)
	e.setBusy(x.User, c.ID, true)
	c.setStatus(e, "dialing")
	e.Emit(co.ID, "call.started", map[string]any{"id": c.ID, "direction": "outbound", "from": x.Number, "to": dialed, "user_id": x.User})
	cust, err := e.dialOut(l.ctx, c, dialed, "", 45)
	if err != nil {
		fail(err.Error())
		return
	}
	c.cust = cust
	if e.connectCaller(c, l) {
		e.routeAfter(c, e.talk(c, me, x.Record, ""))
	}
	e.finish(c, "")
}

// connectCaller answers the phone that started the call, after the other side has answered.
func (e *Engine) connectCaller(c *Call, l *Leg) bool {
	if err := e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil); err != nil || !l.Alive() {
		c.by("agent")
		return false
	}
	l.markUp()
	e.ARI.Delete(e.ctx, "/channels/"+l.ID+"/ring", nil)
	c.mu.Lock()
	c.answeredAt = time.Now()
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET answered_at=now() WHERE id=$1", c.ID)
	go func() { defer safe.Catch(); e.noteSecure(c, c.cust) }()
	e.Emit(c.Company, "call.answered", map[string]any{"id": c.ID, "from": c.From, "to": c.To})
	return true
}

type line struct {
	trunk          int64
	number, caller string
	max            int
}

// lines finds the trunks for a number, best first.
func (e *Engine) lines(company int64, number, caller string) []line {
	bare := strings.TrimPrefix(number, "+")
	country := ""
	if co, err := e.company(company); err == nil {
		country = co.Country
	}
	full := Norm(number, country)
	const may = " t.enabled AND t.kind='sip' AND (t.company_id=$1 OR t.company_id IS NULL AND (t.everyone OR EXISTS (SELECT 1 FROM trunk_companies tc WHERE tc.trunk_id=t.id AND tc.company_id=$1))) "
	const how = ",t.max_channels,t.number_format,t.country_code,t.tech_prefix"
	out := []line{}
	// from is the number that the rule was written for: as dialed, or with the country code.
	run := func(sql string, args ...any) {
		rows, err := e.DB.Sys.Query(e.ctx, sql, args...)
		if err != nil {
			slog.Error("routes", "err", err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var l line
			var strip int
			var pre, format, land, tech, from string
			if err := rows.Scan(&l.trunk, &strip, &pre, &l.caller, &l.max, &format, &land, &tech, &from); err != nil {
				slog.Error("routes", "err", err)
				return
			}
			if strip >= len(from) || slices.ContainsFunc(out, func(x line) bool { return x.trunk == l.trunk }) {
				continue
			}
			l.number = pre + from[strip:]
			if strip == 0 && pre == "" { // the rule leaves the number alone, so the carrier decides how it looks
				l.number = shape(number, full, format, land)
			}
			l.number = tech + l.number
			out = append(out, l)
		}
	}
	run(`SELECT t.id,r.strip_digits,r.prepend,coalesce(nullif($4,''),nullif(r.caller_id,''),t.caller_id)`+how+`,CASE WHEN $2 LIKE ltrim(r.prefix,'+')||'%' THEN $2 ELSE $3 END FROM outbound_routes r JOIN trunks t ON t.id=r.trunk_id
		WHERE r.company_id=$1 AND r.enabled AND `+may+` AND ($2 LIKE ltrim(r.prefix,'+')||'%' OR $3 LIKE ltrim(r.prefix,'+')||'%') ORDER BY r.priority, length(r.prefix) DESC, r.id`, company, bare, full, caller)
	if len(out) == 0 { // no own routes: what the platform says for these digits, then the company's own trunk, else a shared one
		var own bool
		e.DB.Sys.QueryRow(e.ctx, "SELECT EXISTS (SELECT 1 FROM outbound_routes WHERE company_id=$1 AND enabled)", company).Scan(&own)
		if !own {
			run(`SELECT t.id,p.strip_digits,p.prepend,coalesce(nullif($3,''),t.caller_id)`+how+`,$2::text FROM prefixes p JOIN trunks t ON t.id=p.trunk_id
				WHERE p.action='route' AND p.enabled AND (p.company_id=$1 OR p.company_id IS NULL) AND $2 LIKE p.prefix||'%' AND `+may+` ORDER BY length(p.prefix) DESC, p.company_id NULLS LAST, p.priority, p.id`, company, full, caller)
			if len(out) == 0 {
				run(`SELECT t.id,0,'',coalesce(nullif($3,''),t.caller_id)`+how+`,$2::text FROM trunks t WHERE `+may+` ORDER BY t.company_id NULLS LAST, t.id LIMIT 3`, company, bare, caller)
			}
		}
	}
	for i := range out {
		if out[i].caller == "" {
			e.DB.Sys.QueryRow(e.ctx, "SELECT number FROM numbers WHERE company_id=$1 ORDER BY (trunk_id=$2) DESC, id LIMIT 1", company, out[i].trunk).Scan(&out[i].caller)
		}
	}
	return out
}

// shape writes a number the way a carrier wants it. land is the country code of the carrier, for national numbers.
func shape(dialed, full, format, land string) string {
	switch format {
	case "plus":
		return "+" + full
	case "digits":
		return full
	case "double_zero":
		return "00" + full
	case "national":
		if land != "" && strings.HasPrefix(full, land) {
			return "0" + full[len(land):]
		}
		return "00" + full
	}
	return dialed
}

// ErrClosed is for a company that the platform has closed.
var ErrClosed = errors.New("Calls are closed for your company at the moment. Ask an administrator of your company.")

// Numbers that stay open for everybody, also when a company is closed.
var emergencies = map[string]bool{"112": true, "911": true, "999": true, "000": true, "110": true, "15": true, "115": true, "1122": true, "16": true, "997": true, "998": true, "100": true, "101": true, "102": true, "108": true}

func emergency(number string) bool { return emergencies[strings.TrimPrefix(number, "+")] }

// ErrBarred is a destination that the platform has closed.
var ErrBarred = errors.New("Calls to this destination are not allowed. Ask your provider to open it.")

// barred says whether the platform forbids this number. full has the country code.
func (e *Engine) barred(company int64, full string) bool {
	var action string
	e.DB.Sys.QueryRow(e.ctx, "SELECT action FROM prefixes WHERE action<>'route' AND enabled AND (company_id=$1 OR company_id IS NULL) AND $2 LIKE prefix||'%' ORDER BY length(prefix) DESC, company_id NULLS LAST, action LIMIT 1", company, full).Scan(&action)
	return action == "block"
}

func (e *Engine) trunkLoad(id int64) (n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range e.legs {
		if l.Trunk == id {
			n++
		}
	}
	return
}

// dialOut calls an outside number and tries the next trunk when a line fails. It returns the answered leg.
func (e *Engine) dialOut(ctx context.Context, c *Call, number, caller string, secs int) (*Leg, error) {
	ls := e.lines(c.Company, number, caller)
	if len(ls) == 0 {
		return nil, errors.New("There is no trunk or route for this number.")
	}
	last := errors.New("All lines are busy. Try again in a moment.")
	for _, ln := range ls {
		if e.trunkLoad(ln.trunk) >= ln.max {
			continue
		}
		b, err := e.quote(c.Company, c.Client, ln.trunk, c.module(), "out", number)
		if err != nil {
			c.log(e, "not_allowed", map[string]any{"trunk": ln.trunk, "reason": err.Error()})
			c.mu.Lock()
			c.result = map[bool]string{true: "no_balance", false: "failed"}[errors.Is(err, ErrBalance)]
			c.mu.Unlock()
			last = err
			continue
		}
		b.call = c.ID
		l := e.originate(origin{endpoint: fmt.Sprintf("PJSIP/%s@t%d", ln.number, ln.trunk), callerID: ln.caller, account: c.Company, timeout: secs, trunk: ln.trunk, bill: b})
		e.DB.Sys.Exec(e.ctx, "UPDATE calls SET trunk_id=$2, linkedid=CASE WHEN linkedid='' THEN $3 ELSE linkedid END WHERE id=$1", c.ID, ln.trunk, l.ID)
		select {
		case <-l.up:
			return l, nil
		case <-ctx.Done():
			e.hangup(l)
			return nil, errHangup
		case <-l.Done():
		}
		cause := int(l.cause.Load())
		c.log(e, "line_failed", map[string]any{"trunk": ln.trunk, "cause": cause, "rang": l.ringing.Load()})
		reason, retry := causeText(cause)
		last = errors.New(reason)
		c.mu.Lock()
		c.result = causeResult(cause)
		c.mu.Unlock()
		if !retry || l.ringing.Load() {
			break
		}
	}
	return nil, last
}

// causeText explains a Q.850 cause. retry says that another trunk may work.
func causeText(cause int) (string, bool) {
	switch cause {
	case 17:
		return "The line is busy.", false
	case 18, 19, 16, 0:
		return "Nobody answered.", false
	case 21:
		return "The call was declined.", false
	case 1, 28:
		return "This number does not exist.", false
	case 34, 38, 41, 42, 44, 27, 20, 3, 58:
		return "The phone line is not available.", true
	}
	return fmt.Sprintf("The call could not be connected (code %d).", cause), true
}

func causeResult(cause int) string {
	switch cause {
	case 17:
		return "busy"
	case 21:
		return "declined"
	case 1, 28:
		return "bad_number"
	case 16, 18, 19, 0:
		return "no_answer"
	}
	return "failed"
}

// route sends the call from destination to destination until it ends.
func (e *Engine) route(c *Call, d Dest) {
	for hops := 0; d.Type != "" && c.cust.Alive() && hops < 50; hops++ {
		err := e.step(c, d)
		var m moved
		if errors.As(err, &m) {
			d = m.to
			continue
		}
		if err != nil && !errors.Is(err, errHangup) && !errors.Is(err, context.Canceled) {
			c.log(e, "error", map[string]any{"message": err.Error()})
		}
		break
	}
	e.finish(c, map[bool]string{true: "system", false: "customer"}[c.cust.Alive()])
}

// routeAfter continues a call after a conversation, for example after a blind transfer.
func (e *Engine) routeAfter(c *Call, err error) {
	var m moved
	if errors.As(err, &m) {
		e.route(c, m.to)
	}
}

func (e *Engine) step(c *Call, d Dest) error {
	switch d.Type {
	case "flow":
		return e.runFlow(c, d.ID)
	case "queue":
		port, err := e.toQueue(c, d.ID, d.Priority)
		if err == nil && port != "after" {
			if q := e.queue(d.ID); q != nil && q.ElseAI != 0 && c.aiTimes == 0 && e.checkDest(c.Company, Dest{Type: "ai", ID: q.ElseAI}) == nil {
				return moved{Dest{Type: "ai", ID: q.ElseAI}}
			}
			e.say(c, "", "All our agents are busy. Please call again later. Goodbye.")
		}
		return err
	case "extension", "user":
		x := e.destExt(c.Company, d)
		if x == nil {
			return errors.New("extension not found")
		}
		port, err := e.toExtension(c, x)
		if err == nil && port == "no_answer" {
			return e.mailbox(c, x)
		}
		return err
	case "group":
		port, err := e.toGroup(c, d.ID, true)
		if err == nil && port == "no_answer" {
			e.say(c, "", "Nobody is available. Please call again later. Goodbye.")
		}
		return err
	case "number":
		_, err := e.toNumber(c, d.Number, d.CallerID)
		return err
	case "park":
		return e.park(c, d.By)
	case "room":
		return e.toRoom(c, d.ID)
	case "fax":
		return e.toFax(c, d.ID)
	case "practice": // the AI plays a customer
		port, err := e.toAI(c, -d.ID)
		if err == nil && port == "fail" {
			e.say(c, "", "The practice call cannot go on. The panel says why. Goodbye.")
		}
		return err
	case "ai":
		port, err := e.toAI(c, d.ID)
		if err == nil && port != "done" {
			return e.toPerson(c, d.ID)
		}
		return err
	}
	return nil
}

func (e *Engine) destExt(company int64, d Dest) *Ext {
	switch {
	case d.Type == "user":
		return e.ext("company_id=$1 AND user_id=$2", company, d.ID)
	case d.ID != 0:
		return e.ext("company_id=$1 AND id=$2", company, d.ID)
	}
	return e.ext("company_id=$1 AND number=$2", company, d.Number)
}

// reach starts ringing someone for a consultation.
func (e *Engine) reach(c *Call, d Dest, callerID string) (*party, error) {
	if d.Type == "number" {
		if !numberRe.MatchString(d.Number) {
			return nil, errors.New("that is not a valid number")
		}
		ls := e.lines(c.Company, d.Number, "")
		if len(ls) == 0 {
			return nil, errors.New("there is no trunk or route for this number")
		}
		b, err := e.quote(c.Company, c.Client, ls[0].trunk, c.module(), "out", d.Number)
		if err != nil {
			return nil, err
		}
		b.call = c.ID
		return &party{leg: e.originate(origin{endpoint: fmt.Sprintf("PJSIP/%s@t%d", ls[0].number, ls[0].trunk), callerID: ls[0].caller, account: c.Company, timeout: 45, trunk: ls[0].trunk, bill: b})}, nil
	}
	x := e.destExt(c.Company, d)
	if x == nil {
		return nil, errors.New("this person has no extension")
	}
	if !e.connected(x) {
		return nil, fmt.Errorf("%s has no phone connected", x.Name)
	}
	if x.User != 0 {
		if a := e.agent(x.User); a != nil {
			e.mu.Lock()
			busy := a.call != 0 || a.ringing != 0
			e.mu.Unlock()
			if busy {
				return nil, fmt.Errorf("%s is on another call", x.Name)
			}
		}
	}
	return &party{user: x.User, ext: x, at: strings.TrimPrefix(e.line(x), "PJSIP/"), leg: e.originate(origin{endpoint: e.line(x), callerID: callerID, account: c.Company, timeout: x.Ring, headers: map[string]string{"X-Call-Id": fmt.Sprint(c.ID)}})}, nil
}

func (e *Engine) toQueue(c *Call, id int64, priority int) (string, error) {
	q := e.queue(id)
	if q == nil || q.Company != c.Company {
		return "", errors.New("queue not found")
	}
	e.loadMembers(q)
	c.co, _ = e.company(c.Company)
	begin := time.Now()
	p, port, err := e.waitInQueue(c, q, priority+c.priority, c.noAgentWithin)
	if err != nil {
		return "", err
	}
	if p == nil {
		if c.noAgentWithin > 0 {
			c.mu.Lock()
			c.result = "abandoned"
			c.mu.Unlock()
		}
		return port, nil
	}
	c.log(e, "agent_answered", map[string]any{"user_id": p.user, "waited": int(time.Since(begin).Seconds())})
	if p.in != nil {
		defer func() { e.endNative(p, c.cust.Alive()) }()
	}
	return "after", e.talk(c, *p, q.Record, q.MOH)
}

// ringExtension rings the phone of one person, and their mobile when they asked for that.
func (e *Engine) ringExtension(c *Call, x *Ext) (string, error) {
	if x.User != 0 {
		if a := e.agent(x.User); a != nil {
			e.mu.Lock()
			busy := a.call != 0 || a.ringing != 0
			if !busy {
				a.ringing = c.ID
				e.settle(a)
			}
			e.mu.Unlock()
			if busy {
				return "no_answer", nil
			}
			defer func() {
				e.mu.Lock()
				if a.ringing == c.ID {
					a.ringing = 0
					e.settle(a)
				}
				e.mu.Unlock()
			}()
		}
		v := e.view(c)
		v.Status = "ringing"
		e.Hub.ToUser(x.User, "call", v)
	}
	if c.cust.answered.Load() {
		e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
		defer e.ARI.Delete(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	} else {
		e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	}
	ps := []*party{{user: x.User, ext: x}}
	if m := e.mobile(c, x); m != nil {
		ps = append(ps, m)
	}
	p := e.ring(c.cust.ctx, c, ps, x.Ring)
	if !c.cust.Alive() {
		c.by("customer")
		return "", errHangup
	}
	if p == nil {
		c.log(e, "missed", map[string]any{"extension": x.Number})
		if x.User != 0 {
			e.Hub.ToUser(x.User, "call_end", map[string]any{"id": c.ID, "result": "missed"})
		}
		return "no_answer", nil
	}
	if err := e.answer(c, c.cust); err != nil {
		e.hangup(p.leg)
		return "", err
	}
	if c.cust.answered.Load() {
		e.ARI.Delete(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	}
	return "after", e.talk(c, *p, x.Record, "")
}

func (e *Engine) toNumber(c *Call, number, caller string) (string, error) {
	if !numberRe.MatchString(number) {
		return "no_answer", nil
	}
	e.ARI.Post(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	l, err := e.dialOut(c.cust.ctx, c, number, caller, 45)
	if err != nil {
		if errors.Is(err, errHangup) {
			return "", err
		}
		return "no_answer", nil
	}
	c.mu.Lock()
	c.result = ""
	c.mu.Unlock()
	if err = e.answer(c, c.cust); err != nil {
		e.hangup(l)
		return "", err
	}
	e.ARI.Delete(e.ctx, "/channels/"+c.cust.ID+"/ring", nil)
	return "after", e.talk(c, party{leg: l}, true, "")
}

// park keeps the caller on hold in a numbered slot until a colleague picks up.
func (e *Engine) park(c *Call, by int64) error {
	e.mu.Lock()
	m := e.parked[c.Company]
	if m == nil {
		m = map[int]*Call{}
		e.parked[c.Company] = m
	}
	slot := 0
	for s := 701; s < 800; s++ {
		if m[s] == nil {
			slot = s
			m[s] = c
			break
		}
	}
	e.mu.Unlock()
	if slot == 0 {
		return moved{Dest{Type: "user", ID: by}}
	}
	free := sync.OnceFunc(func() {
		e.mu.Lock()
		delete(m, slot)
		e.dirty[c.Company] = true
		e.mu.Unlock()
		c.mu.Lock()
		c.slot = 0
		c.mu.Unlock()
	})
	defer free()
	c.mu.Lock()
	c.slot, c.user = slot, 0
	c.mu.Unlock()
	c.log(e, "parked", map[string]any{"slot": slot, "by": by})
	e.moh(c.cust, e.holdMusic(c.Company), true)
	c.setStatus(e, "parked")
	e.Hub.ToUser(by, "notice", map[string]any{"text": fmt.Sprintf("Call parked on %d.", slot)})
	back := time.After(3 * time.Minute)
	for {
		select {
		case <-c.cust.Done():
			c.by("customer")
			return errHangup
		case <-back:
			e.moh(c.cust, "", false)
			c.log(e, "park_timeout", nil)
			return moved{Dest{Type: "user", ID: by}}
		case m := <-c.cmds:
			switch m.op {
			case "pickup":
				m.reply <- nil
				e.moh(c.cust, "", false)
				if m.leg == nil {
					return moved{Dest{Type: "user", ID: m.user}}
				}
				free()
				p := party{leg: m.leg, user: m.user}
				if m.party != nil {
					p = *m.party
				}
				return e.talk(c, p, true, "")
			case "transfer":
				m.reply <- nil
				e.moh(c.cust, "", false)
				return moved{m.dest}
			default:
				m.reply <- errors.New("this call is parked")
			}
		}
	}
}

// outbound is a call that the system starts itself: campaigns, robo calls, callbacks and API calls.
type outbound struct {
	company         int64
	number, source  string
	caller          string
	ring            int
	campaign, order int64
	lead, list      int64
	client          int64
	contact         int64
	vars            map[string]string
	amd             bool
	machine         *flow.Prompt // said to an answering machine
	dest            Dest
	prepare         func(*Call)
	then            func(*Call) error // instead of dest
}

// dialCustomer calls a customer and routes the call when they answer. It returns when the call is over.
func (e *Engine) dialCustomer(o outbound) (*Call, error) {
	if !numberRe.MatchString(o.number) {
		return nil, errors.New("bad number")
	}
	wanted := o.caller
	if automatic(o.source) {
		o.caller, _ = e.CallerFor(o.company, o.caller, o.number)
		e.usedCaller(o.company, o.caller)
	}
	c, err := e.newCall(o.company, "outbound", o.source, o.caller, o.number)
	if err != nil {
		return nil, err
	}
	if wanted != "" && bareCaller(wanted) != bareCaller(o.caller) {
		c.log(e, "other_caller", map[string]any{"wanted": wanted, "number": o.caller})
	}
	c.Campaign, c.Order, c.Client, c.List = o.campaign, o.order, o.client, o.list
	for k, v := range o.vars {
		c.Vars[k] = v
	}
	if o.lead != 0 {
		c.facts = listed(o.vars)
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET campaign_id=nullif($2,0), order_id=nullif($3,0), contact_id=nullif($4,0), lead_id=nullif($5,0), list_id=nullif($6,0) WHERE id=$1", c.ID, o.campaign, o.order, o.contact, o.lead, o.list)
	if o.contact != 0 {
		c.contact, c.name = o.contact, o.vars["name"]
	} else {
		e.matchContact(c)
	}
	if c.name == "" {
		c.name = c.Vars["name"]
	}
	if o.prepare != nil {
		o.prepare(c)
	}
	e.Emit(c.Company, "call.started", map[string]any{"id": c.ID, "direction": "outbound", "to": o.number, "source": o.source, "campaign_id": o.campaign, "order_id": o.order})
	c.setStatus(e, "dialing")
	l, err := e.dialOut(e.ctx, c, o.number, o.caller, o.ring)
	if err != nil {
		e.finish(c, "customer")
		return c, err
	}
	c.cust = l
	c.mu.Lock()
	c.answeredAt, c.result = time.Now(), ""
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET answered_at=now() WHERE id=$1", c.ID)
	go func() { defer safe.Catch(); e.noteSecure(c, l) }()
	if o.amd && e.machine(c, l) {
		c.mu.Lock()
		c.result = "machine"
		c.mu.Unlock()
		if m := e.audio(c.Company, atoi(c.Vars["_machine_audio"])); m != "" && l.Alive() {
			time.Sleep(1500 * time.Millisecond) // let the beep pass
			e.play(l.ctx, l, []string{m}, "")
			c.log(e, "voicemail_drop", nil)
		} else if o.machine != nil && l.Alive() {
			time.Sleep(1500 * time.Millisecond)
			(&callIO{e: e, c: c}).Play(l.ctx, *o.machine, "")
			c.log(e, "voicemail_drop", nil)
		}
		e.finish(c, "system")
		return c, nil
	}
	if o.then != nil {
		err := o.then(c)
		var m moved
		if errors.As(err, &m) {
			e.route(c, m.to)
			return c, nil
		}
		e.finish(c, map[bool]string{true: "system", false: "customer"}[l.Alive()])
		return c, nil
	}
	e.route(c, o.dest)
	return c, nil
}

// machine runs Asterisk's answering machine detection.
func (e *Engine) machine(c *Call, l *Leg) bool {
	if e.ARI.Post(e.ctx, "/channels/"+l.ID+"/continue", Q{"context": "amd", "extension": "s", "priority": "1"}) != nil {
		return false
	}
	select {
	case r := <-l.amd:
		c.log(e, "machine_check", map[string]any{"result": r})
		return r == "MACHINE"
	case <-l.Done():
	case <-time.After(12 * time.Second):
	}
	return false
}

func (e *Engine) runFlow(c *Call, id int64) error {
	g, err := e.loadFlow(c.Company, id)
	if err != nil {
		return err
	}
	c.FlowID = id
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET flow_id=$2 WHERE id=$1", c.ID, id)
	return e.playFlow(c, g)
}

func (e *Engine) playFlow(c *Call, g *flow.Graph) error {
	if err := e.answer(c, c.cust); err != nil {
		return err
	}
	c.setStatus(e, "ivr")
	e.FlowStart(e.ctx, c.Company, time.Now(), c.Vars)
	err := flow.Run(c.cust.ctx, g, &callIO{e: e, c: c, flow: c.FlowID}, c.Vars)
	e.afterLeaving(c, g)
	return err
}

func (e *Engine) loadFlow(company, id int64) (*flow.Graph, error) {
	var raw json.RawMessage
	if err := e.DB.Sys.QueryRow(e.ctx, "SELECT coalesce(published,'null') FROM flows WHERE id=$1 AND company_id=$2", id, company).Scan(&raw); err != nil {
		return nil, errors.New("call flow not found")
	}
	var g *flow.Graph
	if json.Unmarshal(raw, &g) != nil || g == nil {
		return nil, errors.New("this call flow is not published")
	}
	return g, nil
}
