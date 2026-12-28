package pbx

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Real phones on desks: people sign in at a shared one, use the buttons of the phone, talk through it without ringing, listen to their messages, and see on lamps who is busy.

// deskPhone is a phone that signs in as itself. ext is who sits there, 0 for nobody.
type deskPhone struct {
	id, company, ext int64
	name, endpoint   string
	shared           bool
	nobody           string // what a phone without a person may do
	always           []string
}

func (e *Engine) desk(endpoint string) *deskPhone {
	d := &deskPhone{endpoint: endpoint}
	if e.DB.Sys.QueryRow(e.ctx, "SELECT d.id,d.company_id,coalesce(d.extension_id,0),d.name,d.shared,coalesce(s.nobody,'inside'),coalesce(s.always_numbers,'{}') FROM desk_phones d LEFT JOIN desk_setup s ON s.company_id=d.company_id WHERE d.endpoint_id=$1 AND d.enabled", endpoint).
		Scan(&d.id, &d.company, &d.ext, &d.name, &d.shared, &d.nobody, &d.always) != nil {
		return nil
	}
	return d
}

// guest is the caller at a phone where nobody is signed in. Without a right to call it is nil.
func (e *Engine) guestAt(d *deskPhone, dialed string) *Ext {
	_, in := e.inside(d.company, dialed)
	if !slices.Contains(d.always, dialed) && !(d.nobody == "inside" && (in || parkRe.MatchString(dialed))) {
		return nil
	}
	return &Ext{Company: d.company, Number: "0", Name: d.name, Endpoint: d.endpoint}
}

// tell answers a phone, says one sentence and hangs up.
func (e *Engine) tell(l *Leg, company int64, text string) {
	if e.pickUp(l) {
		e.sayTo(l, company, text)
	}
	e.hangup(l)
}

func (e *Engine) pickUp(l *Leg) bool {
	if l.answered.Load() {
		return l.Alive()
	}
	if e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil) != nil {
		return false
	}
	l.markUp()
	time.Sleep(300 * time.Millisecond)
	return l.Alive()
}

// sayTo speaks to one phone. A key stops it and is returned.
func (e *Engine) sayTo(l *Leg, company int64, text string, keys ...string) string {
	co, err := e.company(company)
	if err != nil {
		return ""
	}
	m, err := e.speech(&Call{Company: company, co: co}, "en", text)
	if err != nil {
		return ""
	}
	k, _ := e.play(l.ctx, l, []string{m}, strings.Join(keys, ""))
	return k
}

const allKeys = "0123456789*#"

// ask says a text and collects digits until the hash key.
func (e *Engine) ask(l *Leg, company int64, text string) string {
	got := e.sayTo(l, company, text, allKeys)
	if got == "#" {
		return ""
	}
	for len(got) < 12 {
		select {
		case d := <-l.digits:
			if d == "#" {
				return got
			}
			got += d
		case <-time.After(6 * time.Second):
			return got
		case <-l.Done():
			return ""
		}
	}
	return got
}

// key waits for one key.
func (e *Engine) key(l *Leg, company int64, text, keys string) string {
	if k := e.sayTo(l, company, text, keys); k != "" {
		return k
	}
	limit := time.After(6 * time.Second)
	for {
		select {
		case d := <-l.digits:
			if strings.Contains(keys, d) {
				return d
			}
		case <-limit:
			return ""
		case <-l.Done():
			return ""
		}
	}
}

// deskSign is *77 and *76 on a shared phone.
func (e *Engine) deskSign(l *Leg, d *deskPhone, dialed string) {
	say := func(t string) { e.tell(l, d.company, t) }
	if !d.shared {
		say("This phone belongs to one person.")
		return
	}
	if strings.HasPrefix(dialed, "*76") {
		if d.ext == 0 {
			say("Nobody is signed in at this phone.")
		} else if e.Sit(d.company, d.id, 0) != nil {
			say("This did not work. Try again.")
		} else {
			say("You are signed out of this phone.")
		}
		return
	}
	if !e.pickUp(l) {
		return
	}
	number := dialed[3:]
	if number == "" {
		number = e.ask(l, d.company, "Enter your extension, then press the hash key.")
	}
	var ext int64
	var name, sealed string
	e.DB.Sys.QueryRow(e.ctx, "SELECT id,name,pin_enc FROM extensions WHERE company_id=$1 AND number=$2 AND enabled", d.company, number).Scan(&ext, &name, &sealed)
	pin := e.ask(l, d.company, "Enter your code, then press the hash key.")
	if !l.Alive() {
		return
	}
	want, _ := e.Box.Open(sealed)
	switch {
	case !e.mayTry(fmt.Sprintf("pin:%d:%s", d.company, number)):
		say("Too many wrong codes. Try again in fifteen minutes.")
	case ext != 0 && want == "":
		say("This extension has no code yet. Choose one in the panel.")
	case ext == 0 || !secure.Equal(want, pin):
		e.wrongTry(fmt.Sprintf("pin:%d:%s", d.company, number))
		say("The extension or the code is wrong.")
	default:
		if err := e.Sit(d.company, d.id, ext); err != nil {
			say("This did not work. Try again.")
			return
		}
		say("Welcome " + plainWords(name) + ". Your calls ring here now.")
	}
}

// Five wrong codes for one extension close it for a quarter of an hour.
func (e *Engine) mayTry(k string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tries[k] = slices.DeleteFunc(e.tries[k], func(t time.Time) bool { return time.Since(t) > 15*time.Minute })
	return len(e.tries[k]) < 5
}

func (e *Engine) wrongTry(k string) {
	e.mu.Lock()
	e.tries[k] = append(e.tries[k], time.Now())
	e.mu.Unlock()
}

var notWords = regexp.MustCompile(`[^\p{L}\p{M}\p{N} .'-]+`)

func plainWords(s string) string { return notWords.ReplaceAllString(s, " ") }

// Sit puts a person (their extension) at a shared phone, or takes them away with ext 0. A person sits at one shared phone at a time.
func (e *Engine) Sit(company, phone, ext int64) error {
	rows, err := e.DB.Sys.Query(e.ctx, `WITH off AS (UPDATE desk_phones SET extension_id=NULL,signed_at=NULL WHERE company_id=$1 AND shared AND $3::bigint<>0 AND extension_id=$3 AND id<>$2 RETURNING endpoint_id),
		up AS (UPDATE desk_phones SET extension_id=nullif($3::bigint,0),signed_at=CASE WHEN $3::bigint<>0 THEN now() END WHERE company_id=$1 AND shared AND id=$2 AND ($3::bigint=0 OR EXISTS (SELECT 1 FROM extensions x WHERE x.id=$3 AND x.company_id=$1 AND x.enabled)) RETURNING endpoint_id)
		SELECT endpoint_id,true FROM up UNION ALL SELECT endpoint_id,false FROM off`, company, phone, ext)
	if err != nil {
		return err
	}
	changed, done := []string{}, false
	var ep *string
	var up bool
	if _, err = pgx.ForEachRow(rows, []any{&ep, &up}, func() error {
		done = done || up
		if ep != nil {
			changed = append(changed, *ep)
		}
		return nil
	}); err != nil {
		return err
	}
	if !done {
		return errors.New("this phone is not a shared one")
	}
	e.reloadAgents(company)
	for _, ep := range changed { // the name on the display and the own keys
		go func() { defer safe.Catch(); e.Resync(ep, false) }()
	}
	e.touch(company)
	if e.OnDesk != nil {
		e.OnDesk(company)
	}
	return nil
}

// Resync asks a phone to read its setup file again. With restart it starts anew.
func (e *Engine) Resync(endpoint string, restart bool) error {
	_, err := e.AMI.AskAll(e.ctx, "PJSIPNotify", url.Values{"Endpoint": {endpoint}, "Variable": {fmt.Sprintf("Event=check-sync;reboot=%v", restart)}})
	return err
}

// ── the buttons of the phone during a call ──

// hard tells whether someone talks on a real phone, where the keys do what the panel does with buttons.
func (p *party) hard() bool {
	return p.ext != nil && (!p.ext.Web || p.at != "" && p.at != p.ext.Endpoint)
}

// keypad understands what an agent presses during a call: ##number# transfers, *2number# asks a colleague first, *3 makes a conference, *0 goes back to the caller, *7 parks, *1 records, *9 pauses the recording.
type keypad struct {
	buf  string
	late <-chan time.Time
}

func (k *keypad) press(d string) (op, number string) {
	k.buf += d
	k.late = time.After(5 * time.Second)
	switch b := k.buf; {
	case len(b) == 1:
		if b != "*" && b != "#" {
			k.clear()
		}
		return
	case strings.HasPrefix(b, "##") || strings.HasPrefix(b, "*2"):
		if d == "*" && len(b) > 2 { // a mistake: start again
			k.clear()
		} else if d == "#" && len(b) > 2 {
			return k.end()
		}
		return
	case b == "*1", b == "*3", b == "*0", b == "*7", b == "*9":
		k.clear()
		return map[string]string{"*1": "record", "*3": "conference", "*0": "consult_cancel", "*7": "park", "*9": "rec_pause"}[b], ""
	}
	k.clear()
	if d == "*" || d == "#" {
		k.buf = d
	}
	return
}

// end takes the number as it is, after # or a pause.
func (k *keypad) end() (op, number string) {
	b := k.buf
	k.clear()
	if n := strings.TrimSuffix(b[min(2, len(b)):], "#"); n != "" {
		return map[bool]string{true: "transfer", false: "consult"}[b[0] == '#'], n
	}
	return
}

func (k *keypad) clear() { k.buf, k.late = "", nil }

// target finds where dialed digits lead.
func (e *Engine) target(company int64, n string) Dest {
	if d, ok := e.inside(company, n); ok {
		return d
	}
	return Dest{Type: "number", Number: n}
}

// phoneOp does what the keys asked for. A refusal is spoken to the phone.
func (e *Engine) phoneOp(c *Call, p party, op, number string) {
	m := cmd{op: op, user: p.user}
	var err error
	if op == "rec_pause" { // the same keys end it
		m.dest.How = "keys"
		c.mu.Lock()
		if !c.paused.IsZero() {
			m.op = "rec_resume"
		}
		c.mu.Unlock()
	}
	if number != "" {
		m.dest = e.target(c.Company, number)
		if op == "consult" && m.dest.Type != "extension" && m.dest.Type != "number" {
			err = errors.New("you can only ask a person first")
		} else {
			err = e.checkDest(c.Company, m.dest)
		}
	}
	if err == nil {
		err = e.Command(c, m)
	}
	if err != nil && p.leg.Alive() {
		e.sayTo(p.leg, c.Company, "This did not work. "+plainWords(err.Error())+".")
	}
}

// callOf finds the call of a line, and the line on the other side of it.
func (e *Engine) callOf(l *Leg) (c *Call, other *Leg, agent bool) {
	e.mu.Lock()
	all := make([]*Call, 0, len(e.calls))
	for _, c := range e.calls {
		all = append(all, c)
	}
	e.mu.Unlock()
	for _, c := range all {
		c.mu.Lock()
		a, cust := c.agent, c.cust
		c.mu.Unlock()
		if a == l {
			return c, cust, true
		}
		if cust == l {
			return c, a, false
		}
	}
	return
}

// renew gives a line that goes on in another call a new life. For its old call it is gone.
func (e *Engine) renew(l *Leg) *Leg {
	n := e.newLeg(l.ID, l.Endpoint)
	n.Trunk, n.to = l.Trunk, l.to
	e.mu.Lock()
	n.bill, l.bill = l.bill, nil
	e.mu.Unlock()
	if l.answered.Load() {
		n.markUp()
	}
	l.cancel()
	return n
}

// transferred: a phone used its transfer button. The other side goes on to the number that was dialed.
func (e *Engine) transferred(phone *Leg, number string) {
	c, other, agent := e.callOf(phone)
	if c == nil || other == nil {
		return
	}
	time.Sleep(200 * time.Millisecond) // Asterisk still takes the conversation apart
	d := e.target(c.Company, number)
	err := e.checkDest(c.Company, d)
	if agent {
		c.mu.Lock()
		user := c.user
		c.mu.Unlock()
		if err != nil { // back to the person who tried
			if d = (Dest{Type: "user", ID: user}); user == 0 {
				e.hangup(other)
				return
			}
			e.Hub.ToUser(user, "notice", map[string]any{"text": "The transfer to " + number + " did not work: " + err.Error() + "."})
		}
		e.Command(c, cmd{op: "transfer", user: user, dest: d})
		return
	}
	// The colleague who made the call goes on alone.
	x := e.ext("id=$1", c.starterExt)
	n := e.renew(other)
	if x == nil || err != nil {
		e.tell(n, c.Company, "This number cannot be reached.")
		return
	}
	e.startCall(n, x, number, "manual", func(string) string { return "" })
}

// joined: a phone brought its two calls together. Whoever it asked takes its place in the first call.
func (e *Engine) joined(one, two *Leg) {
	c1, first, agent := e.callOf(one)
	c2, second, _ := e.callOf(two)
	if c1 == nil || c2 == nil || first == nil || second == nil {
		return
	}
	var who *Ext
	c2.mu.Lock()
	peer, user := c2.peerUser, c2.user
	if two == c2.cust {
		peer = user
	}
	c2.mu.Unlock()
	if peer != 0 {
		who = e.ext("company_id=$1 AND user_id=$2", c2.Company, peer)
	}
	x := &party{leg: e.renew(second), user: peer, ext: who}
	if agent {
		if err := e.Command(c1, cmd{op: "replace", party: x}); err != nil {
			slog.Info("transfer from a phone", "err", err)
			e.hangup(x.leg)
		}
		return
	}
	// The first caller was a colleague: the two of them talk in a call of their own.
	c1.mu.Lock()
	a := c1.user
	c1.mu.Unlock()
	from := e.ext("company_id=$1 AND user_id=$2", c1.Company, a)
	l := e.renew(first)
	c, err := e.newCall(c1.Company, "internal", "manual", cmp.Or(extNumber(from), c1.From), cmp.Or(extNumber(who), c2.To))
	if err != nil {
		e.hangup(l)
		e.hangup(x.leg)
		return
	}
	c.cust = x.leg
	c.mu.Lock()
	c.peerUser, c.answeredAt = peer, time.Now()
	c.mu.Unlock()
	e.setBusy(peer, c.ID, true)
	e.routeAfter(c, e.talk(c, party{leg: l, user: a, ext: from}, false, ""))
	e.setBusy(peer, c.ID, false)
	e.finish(c, "")
}

// ── speaking through a phone without ringing, and paging ──

// auto are the headers that make a phone answer by itself. Makers want different ones, so all are sent. Polycom looks for one word.
func (e *Engine) auto(endpoint string) map[string]string {
	h := map[string]string{"X-Auto-Answer": "1", "Call-Info": "<sip:switchyard>;answer-after=0", "Alert-Info": "<http://switchyard>;info=alert-autoanswer;delay=0"}
	var brand string
	if strings.Contains(endpoint, "d") {
		e.DB.Sys.QueryRow(e.ctx, "SELECT brand FROM desk_phones WHERE endpoint_id=$1", strings.TrimPrefix(endpoint, "PJSIP/")).Scan(&brand)
	}
	if brand == "poly" {
		h["Alert-Info"] = "answer"
	}
	return h
}

func with(h map[string]string, k, v string) map[string]string { h[k] = v; return h }

type pageGroup struct {
	id, company  int64
	name, number string
	back, tone   bool
	who          []int64
	secs         int
	ends         []pageEnd
}

type pageEnd struct {
	user     int64
	endpoint string
}

// pageGroup reads a paging group with every phone of it that is connected.
func (e *Engine) pageGroup(where string, args ...any) *pageGroup {
	g := &pageGroup{}
	var exts, phones []int64
	if e.DB.Sys.QueryRow(e.ctx, "SELECT id,company_id,name,number,talk_back,tone,who,max_seconds,extensions,phones FROM page_groups WHERE enabled AND "+where, args...).Scan(&g.id, &g.company, &g.name, &g.number, &g.back, &g.tone, &g.who, &g.secs, &exts, &phones) != nil {
		return nil
	}
	rows, err := e.DB.Sys.Query(e.ctx, `SELECT DISTINCT ON (p.endpoint) coalesce(x.user_id,0),p.endpoint FROM ps_contacts p LEFT JOIN desk_phones d ON d.endpoint_id=p.endpoint AND d.company_id=$1 AND d.enabled
		LEFT JOIN extensions x ON x.company_id=$1 AND x.enabled AND (x.endpoint_id=p.endpoint OR x.id=d.extension_id)
		WHERE p.expiration_time>extract(epoch FROM now()) AND (x.id=ANY($2) OR d.id=ANY($3)) AND NOT coalesce(x.dnd,false) ORDER BY p.endpoint LIMIT 200`, g.company, exts, phones)
	if err != nil {
		return g
	}
	var p pageEnd
	pgx.ForEachRow(rows, []any{&p.user, &p.endpoint}, func() error { g.ends = append(g.ends, p); return nil })
	return g
}

// page opens every free phone of the group. speak talks to them all until it returns.
func (e *Engine) page(c *Call, g *pageGroup, by string, skip string, speak func(bridge string, up func() int)) (reached int, err error) {
	bridge := newID("sy-")
	if err = e.ARI.Do(e.ctx, "POST", "/bridges/"+bridge, Q{"type": "mixing", "name": "sy-page"}, nil, nil); err != nil {
		return
	}
	legs, people := []*Leg{}, []int64{}
	up := make(chan struct{}, len(g.ends)+1)
	defer func() {
		for _, l := range legs {
			e.hangup(l)
		}
		for _, u := range people {
			e.release(u, c.ID)
		}
		e.ARI.Delete(e.ctx, "/bridges/"+bridge, nil)
	}()
	seen := map[int64]bool{}
	for _, p := range g.ends {
		if p.endpoint == skip {
			continue
		}
		if p.user != 0 && !seen[p.user] { // people who talk are left in peace
			if !e.reserve(p.user, c.ID) {
				continue
			}
			seen[p.user] = true
			people = append(people, p.user)
		}
		l := e.originate(origin{endpoint: "PJSIP/" + p.endpoint, callerID: fmt.Sprintf(`"%s" <%s>`, safeName(g.name+": "+by), cmp.Or(g.number, "0")), account: c.Company, timeout: 12, headers: with(e.auto(p.endpoint), "X-Page", "1")})
		legs = append(legs, l)
		go func() {
			defer safe.Catch()

			select {
			case <-l.up:
				if !g.back {
					e.ARI.Post(e.ctx, "/channels/"+l.ID+"/mute", Q{"direction": "in"})
				}
				e.ARI.Post(e.ctx, "/bridges/"+bridge+"/addChannel", Q{"channel": l.ID})
				up <- struct{}{}
			case <-l.Done():
			}
		}()
	}
	if len(legs) == 0 {
		return 0, errors.New("no phone of this group is free now")
	}
	first := time.After(6 * time.Second)
	select {
	case <-up:
		up <- struct{}{}
	case <-first:
		return 0, errors.New("no phone of this group answered")
	}
	time.Sleep(1200 * time.Millisecond) // most of them answer at the same moment
	c.mu.Lock()
	c.connected, c.answeredAt = time.Now(), time.Now()
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET answered_at=now(),connected_at=now() WHERE id=$1", c.ID)
	begin := time.Now()
	speak(bridge, func() int { return len(up) })
	c.mu.Lock()
	c.talk = time.Since(begin)
	c.mu.Unlock()
	reached = len(up)
	c.log(e, "paged", map[string]any{"group": g.name, "phones": reached})
	return
}

// pageFrom is *75 and the number of a group.
func (e *Engine) pageFrom(l *Leg, x *Ext, number string) {
	g := e.pageGroup("company_id=$1 AND number=$2", x.Company, number)
	if g == nil || number == "" {
		e.tell(l, x.Company, "There is no paging group with this number.")
		return
	}
	if len(g.who) > 0 && !slices.Contains(g.who, x.User) {
		e.tell(l, x.Company, "You may not speak to this group.")
		return
	}
	c, err := e.newCall(x.Company, "internal", "page", x.Number, g.name)
	if err != nil {
		e.hangup(l)
		return
	}
	c.cust = l
	c.mu.Lock()
	c.name, c.user = x.Name, x.User
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET agent_id=nullif($2,0) WHERE id=$1", c.ID, x.User)
	e.setBusy(x.User, c.ID, true)
	defer func() { e.setBusy(x.User, c.ID, false); e.finish(c, "") }()
	e.ARI.Post(e.ctx, "/channels/"+l.ID+"/ring", nil)
	if _, err = e.page(c, g, x.Name, l.Endpoint, func(bridge string, _ func() int) {
		if !e.pickUp(l) {
			return
		}
		e.ARI.Delete(e.ctx, "/channels/"+l.ID+"/ring", nil)
		if g.tone {
			e.playIn(e.ctx, bridge, "sound:beep")
		}
		e.play(l.ctx, l, []string{"sound:beep"}, "")
		e.ARI.Post(e.ctx, "/bridges/"+bridge+"/addChannel", Q{"channel": l.ID})
		select {
		case <-l.Done():
		case m := <-c.cmds:
			m.reply <- nil
		case <-time.After(time.Duration(g.secs) * time.Second):
		}
	}); err != nil && l.Alive() {
		e.tell(l, x.Company, plainWords(err.Error())+".")
	}
}

// playIn plays sounds to everyone in a bridge and waits until the end.
func (e *Engine) playIn(ctx context.Context, bridge string, media ...string) {
	id := newID("pb-")
	ch := e.expect(id)
	defer e.unexpect(id)
	if e.ARI.Post(ctx, "/bridges/"+bridge+"/play", Q{"media": strings.Join(media, ","), "playbackId": id}) != nil {
		return
	}
	select {
	case <-ch:
	case <-ctx.Done():
	case <-time.After(5 * time.Minute):
	}
}

// PageSay speaks a text or plays a recording on all phones of a group. It returns after the end with the number of phones that heard it.
func (e *Engine) PageSay(company, group, user int64, by, lang, text string, audio int64) (int, error) {
	if !e.Online() {
		return 0, ErrOffline
	}
	g := e.pageGroup("company_id=$1 AND id=$2", company, group)
	if g == nil {
		return 0, errors.New("this paging group is off or was deleted")
	}
	c, err := e.newCall(company, "internal", "page", cmp.Or(by, "0"), g.name)
	if err != nil {
		return 0, err
	}
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET agent_id=nullif($2,0) WHERE id=$1", c.ID, user)
	defer e.finish(c, "")
	media := []string{}
	if g.tone {
		media = append(media, "sound:beep")
	}
	if m := e.audio(company, audio); audio != 0 && m != "" {
		media = append(media, m)
	}
	if text = strings.TrimSpace(text); text != "" {
		m, err := e.speech(c, lang, text)
		if err != nil {
			return 0, errors.New("this text could not be spoken, check the language")
		}
		media = append(media, m)
	}
	if text == "" && audio == 0 {
		return 0, errors.New("write what to say or choose a recording")
	}
	return e.page(c, g, cmp.Or(by, "Announcement"), "", func(bridge string, _ func() int) {
		ctx, stop := context.WithTimeout(e.ctx, time.Duration(g.secs)*time.Second)
		defer stop()
		e.playIn(ctx, bridge, media...)
		time.Sleep(400 * time.Millisecond)
	})
}

// pageTimes plays announcements at their time of day, such as the bell for a break, and signs people out of shared phones in the evening.
func (e *Engine) deskLoop() {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
		if !e.Online() {
			continue
		}
		rows, err := e.DB.Sys.Query(e.ctx, `UPDATE page_times t SET last_on=(now() AT TIME ZONE c.timezone)::date FROM companies c WHERE c.id=t.company_id AND c.status IN ('active','trial') AND t.enabled AND extract(isodow FROM now() AT TIME ZONE c.timezone)::int=ANY(t.days)
			AND (now() AT TIME ZONE c.timezone)::time BETWEEN t.at AND t.at+interval '2 minutes' AND t.last_on IS DISTINCT FROM (now() AT TIME ZONE c.timezone)::date RETURNING t.company_id,t.group_id,t.name,t.say,t.lang,coalesce(t.audio_id,0),coalesce(t.schedule_id,0)`)
		if err == nil {
			var co, g, audio, sch int64
			var name, say, lang string
			pgx.ForEachRow(rows, []any{&co, &g, &name, &say, &lang, &audio, &sch}, func() error {
				co, g, audio, sch, name, say, lang := co, g, audio, sch, name, say, lang
				go e.guard(func() {
					if open, known := e.openNow(co, sch); known && !open {
						return
					}
					if _, err := e.PageSay(co, g, 0, name, lang, say, audio); err != nil {
						slog.Info("announcement", "company", co, "name", name, "err", err)
					}
				})
				return nil
			})
		}
		rows, err = e.DB.Sys.Query(e.ctx, `SELECT d.company_id,d.id FROM desk_phones d JOIN desk_setup s ON s.company_id=d.company_id JOIN companies c ON c.id=d.company_id
			WHERE d.shared AND d.extension_id IS NOT NULL AND s.sign_out_at IS NOT NULL AND date_trunc('minute',now() AT TIME ZONE c.timezone)::time=date_trunc('minute','2000-01-01'::date+s.sign_out_at)::time AND d.signed_at<now()-interval '2 minutes'`)
		if err != nil {
			continue
		}
		type seat struct{ co, id int64 }
		out, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x seat, err error) { err = r.Scan(&x.co, &x.id); return })
		for _, x := range out {
			e.Sit(x.co, x.id, 0)
		}
	}
}

func (e *Engine) openNow(company, schedule int64) (open, known bool) {
	var tz string
	var weekly map[string][][2]string
	var days []string
	if schedule == 0 || e.DB.Sys.QueryRow(e.ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1 AND company_id=$2", schedule, company).Scan(&tz, &weekly, &days) != nil {
		return false, false
	}
	return hours.New(tz, weekly, days).Open(time.Now()), true
}

// switchHours is *71 and the code of opening hours: closed now, or open now, until someone dials it again.
func (e *Engine) switchHours(l *Leg, x *Ext, code string) {
	var id int64
	var forced bool
	if code == "" || e.DB.Sys.QueryRow(e.ctx, "SELECT id,forced<>'' AND (forced_until IS NULL OR forced_until>now()) FROM schedules WHERE company_id=$1 AND code=$2", x.Company, code).Scan(&id, &forced) != nil {
		e.tell(l, x.Company, "There are no opening hours with this code.")
		return
	}
	to, say := "", "The normal opening hours count again."
	if !forced {
		if open, _ := e.openNow(x.Company, id); open {
			to, say = "closed", "Closed now, until you dial this code again."
		} else {
			to, say = "open", "Open now, until you dial this code again."
		}
	}
	if _, err := e.DB.Sys.Exec(e.ctx, "UPDATE schedules SET forced=$2,forced_until=NULL WHERE id=$1", id, to); err != nil {
		say = "This did not work. Try again."
	}
	e.DB.Sys.Exec(e.ctx, "INSERT INTO audit_logs(company_id,user_id,action,entity,entity_id,detail) VALUES($1,nullif($2,0),'switched_hours','schedules',$3::text,jsonb_build_object('to',$4::text,'phone',$5::text))", x.Company, x.User, fmt.Sprint(id), cmp.Or(to, "normal"), x.Number)
	e.tell(l, x.Company, say)
}

// ── messages on the phone ──

// listen is *97: the new messages first, then the older ones. *97 and an extension asks for the code of that extension.
func (e *Engine) listen(l *Leg, x *Ext, number string) {
	if number != "" && number != x.Number {
		o := e.ext("company_id=$1 AND number=$2", x.Company, number)
		if !e.pickUp(l) {
			return
		}
		var sealed string
		if o != nil {
			e.DB.Sys.QueryRow(e.ctx, "SELECT pin_enc FROM extensions WHERE id=$1", o.ID).Scan(&sealed)
		}
		want, _ := e.Box.Open(sealed)
		k := fmt.Sprintf("pin:%d:%s", x.Company, number)
		pin := e.ask(l, x.Company, "Enter the code of this extension, then press the hash key.")
		if !e.mayTry(k) || o == nil || !secure.Equal(want, pin) {
			e.wrongTry(k)
			e.tell(l, x.Company, "The extension or the code is wrong.")
			return
		}
		x = o
	}
	if x.ID == 0 || !e.pickUp(l) {
		e.tell(l, x.Company, "Nobody is signed in at this phone.")
		return
	}
	type msg struct {
		id         int64
		path, from string
		at         time.Time
		fresh      bool
	}
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT r.id,r.path,c.from_number,r.created_at,r.heard_at IS NULL FROM recordings r JOIN calls c ON c.id=r.call_id WHERE r.kind='voicemail' AND r.extension_id=$1 ORDER BY r.heard_at IS NOT NULL,r.id DESC LIMIT 50", x.ID)
	if err != nil {
		e.hangup(l)
		return
	}
	all, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (m msg, err error) {
		err = r.Scan(&m.id, &m.path, &m.from, &m.at, &m.fresh)
		return
	})
	fresh := 0
	for _, m := range all {
		if m.fresh {
			fresh++
		}
	}
	if len(all) == 0 {
		e.tell(l, x.Company, "You have no messages.")
		return
	}
	e.sayTo(l, x.Company, fmt.Sprintf("You have %d new and %d old messages. During a message press 1 to hear it again, 2 to delete it, 3 to call back, or hash for the next one.", fresh, len(all)-fresh), allKeys)
	co, _ := e.company(x.Company)
	zone := time.UTC
	if co != nil {
		zone = co.Zone()
	}
	for _, m := range all {
		if !l.Alive() {
			return
		}
		intro := fmt.Sprintf("From %s, %s.", strings.Join(strings.Split(m.from, ""), " "), m.at.In(zone).Format("2 January, 15:04"))
		for again := true; again && l.Alive(); {
			again = false
			k := e.sayTo(l, x.Company, intro, "123#")
			if k == "" {
				k, err = e.play(l.ctx, l, []string{"recording:" + strings.TrimSuffix(m.path, ".wav")}, "123#")
				if err == nil {
					e.DB.Sys.Exec(e.ctx, "UPDATE recordings SET heard_at=coalesce(heard_at,now()) WHERE id=$1", m.id)
				}
			}
			if k == "" {
				k = e.key(l, x.Company, "Press 1 to hear it again, 2 to delete it, 3 to call back, or hash for the next one.", "123#")
			}
			switch k {
			case "1":
				again = true
			case "2":
				e.DB.Sys.Exec(e.ctx, "DELETE FROM recordings WHERE id=$1", m.id)
				os.Remove(filepath.Join(e.Cfg.RecordingsDir, filepath.Clean("/"+m.path)))
				e.sayTo(l, x.Company, "Deleted.", "#")
			case "3":
				e.startCall(l, x, m.from, "manual", func(string) string { return "" })
				return
			}
		}
	}
	e.tell(l, x.Company, "That was the last message.")
}

// recordGreeting is *98: what callers hear before they leave a message.
func (e *Engine) recordGreeting(l *Leg, x *Ext) {
	if x.ID == 0 || !e.pickUp(l) {
		e.tell(l, x.Company, "Nobody is signed in at this phone.")
		return
	}
	for range 5 {
		e.sayTo(l, x.Company, "Speak your greeting after the tone, then press the hash key.")
		name := fmt.Sprintf("c%d/greetings/%d-%d", x.Company, x.ID, time.Now().UnixMilli())
		ch := e.expect("rec:" + name)
		if e.ARI.Post(e.ctx, "/channels/"+l.ID+"/record", Q{"name": name, "format": "wav", "maxDurationSeconds": "120", "maxSilenceSeconds": "8", "beep": "true", "terminateOn": "#", "ifExists": "overwrite"}) != nil {
			e.unexpect("rec:" + name)
			e.hangup(l)
			return
		}
		secs := 0
		select {
		case ev := <-ch:
			secs = ev.Recording.Duration
		case <-time.After(3 * time.Minute):
		}
		e.unexpect("rec:" + name)
		src := filepath.Join(e.Cfg.RecordingsDir, name+".wav")
		if secs < 1 || !l.Alive() {
			os.Remove(src)
			if !l.Alive() {
				return
			}
			continue
		}
		e.play(l.ctx, l, []string{"recording:" + name}, allKeys)
		k := e.key(l, x.Company, "Press 1 to keep it, or 2 to speak again.", "12")
		if k == "2" {
			os.Remove(src)
			continue
		}
		if k == "1" && e.SetGreeting != nil && e.SetGreeting(x.Company, x.ID, src) == nil {
			e.tell(l, x.Company, "Saved. Callers hear it from now on.")
		} else {
			e.tell(l, x.Company, "Nothing was changed.")
		}
		os.Remove(src)
		return
	}
	e.hangup(l)
}

// ringingNear finds a call that rings at someone of the same queue or ring group.
func (e *Engine) ringingNear(x *Ext) *Call {
	rows, err := e.DB.Sys.Query(e.ctx, "SELECT DISTINCT o.user_id FROM ring_group_members a JOIN ring_group_members b ON b.group_id=a.group_id JOIN extensions o ON o.id=b.extension_id WHERE a.extension_id=$1 AND o.user_id IS NOT NULL", x.ID)
	if err != nil {
		return nil
	}
	near, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, q := range e.queues {
		if _, ok := q.members[x.User]; ok && x.User != 0 && q.Company == x.Company {
			for u := range q.members {
				near = append(near, u)
			}
		}
	}
	var best *Call
	for _, u := range near {
		if a := e.agents[u]; a != nil && a.ringing != 0 && u != x.User {
			if c := e.calls[a.ringing]; c != nil && (best == nil || c.ID < best.ID) { // the one that rings longest
				best = c
			}
		}
	}
	return best
}
