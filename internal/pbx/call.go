package pbx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"maps"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/haroon218/call-b/internal/ari"
	"github.com/haroon218/call-b/internal/flow"
)

// Leg is one channel.
type Leg struct {
	ID, Endpoint string
	Trunk        int64
	ctx          context.Context
	cancel       context.CancelFunc
	up           chan struct{}
	upOnce       sync.Once
	digits       chan string
	amd          chan string
	ringing      atomic.Bool
	answered     atomic.Bool
	cause        atomic.Int32
	made         time.Time
	bill         *bill // money, for lines to the outside
	onUp         func()
	upNano       atomic.Int64
	sound        atomic.Pointer[quality]
	to           string      // the phone it was made for
	referred     atomic.Bool // the phone transferred its other side
	said         sync.Map    // variables of a fax
}

func (l *Leg) markUp() {
	l.upOnce.Do(func() {
		if l.onUp != nil {
			l.onUp()
		}
		l.upNano.Store(time.Now().UnixNano())
		l.answered.Store(true)
		close(l.up)
	})
}
func (l *Leg) Done() <-chan struct{} { return l.ctx.Done() }
func (l *Leg) Alive() bool           { return l != nil && l.ctx.Err() == nil }

func stack() string { return string(debug.Stack()) }

func newID(p string) string { b := make([]byte, 9); rand.Read(b); return p + hex.EncodeToString(b) }

func (e *Engine) newLeg(id, endpoint string) *Leg {
	ctx, cancel := context.WithCancel(e.ctx)
	l := &Leg{ID: id, Endpoint: endpoint, ctx: ctx, cancel: cancel, up: make(chan struct{}), digits: make(chan string, 128), amd: make(chan string, 1), made: time.Now()}
	e.mu.Lock()
	e.legs[id] = l
	e.mu.Unlock()
	return l
}

func (e *Engine) dropLeg(l *Leg, cause int) {
	e.mu.Lock()
	delete(e.legs, l.ID)
	e.mu.Unlock()
	l.cause.CompareAndSwap(0, int32(cause))
	l.cancel()
	if l.bill != nil {
		b := l.bill
		go func() { defer safe.Catch(); e.closed(b) }()
	}
	if l.sound.Load() != nil {
		go func() { defer safe.Catch(); e.keepQuality(l) }()
	}
}

// meter counts the time of a leg for billing.
func (e *Engine) meter(l *Leg, b *bill) {
	if b == nil {
		return
	}
	e.mu.Lock()
	l.bill, l.onUp = b, func() { e.opened(b) }
	e.mu.Unlock()
}

func (e *Engine) hangup(l *Leg) {
	if !l.Alive() {
		return
	}
	if err := e.ARI.Delete(e.ctx, "/channels/"+l.ID, Q{"reason_code": "16"}); err != nil {
		e.dropLeg(l, 0) // it was already gone, or never created
	}
}

type Q = ari.Q

type origin struct {
	endpoint string // dial string, for example PJSIP/c3x101
	callerID string
	account  int64
	timeout  int
	trunk    int64
	bill     *bill
	headers  map[string]string
}

// originate starts an outgoing channel. The leg exists before the request, so no event can be missed.
func (e *Engine) originate(o origin) *Leg {
	l := e.newLeg(newID("sy-"), "")
	l.Trunk, l.to = o.trunk, strings.TrimPrefix(o.endpoint, "PJSIP/")
	e.meter(l, o.bill)
	vars := map[string]string{"CHANNEL(accountcode)": fmt.Sprint(o.account)}
	for k, v := range o.headers {
		vars["PJSIP_HEADER(add,"+k+")"] = v
	}
	go func() {
		defer safe.Catch()

		err := e.ARI.Do(e.ctx, "POST", "/channels", Q{"endpoint": o.endpoint, "app": "switchyard", "appArgs": "leg", "callerId": o.callerID, "timeout": fmt.Sprint(o.timeout), "channelId": l.ID},
			map[string]any{"variables": vars}, nil)
		if err != nil {
			slog.Info("originate failed", "endpoint", o.endpoint, "err", err)
			e.dropLeg(l, 20)
		}
	}()
	return l
}

var (
	errHangup = errors.New("caller hung up")
	numberRe  = regexp.MustCompile(`^\+?[0-9]{2,20}$`)
)

// moved carries a new destination out of a flow or a conversation.
type moved struct{ to Dest }

func (moved) Error() string { return "call moved" }

// Dest is where a call goes next.
type Dest struct {
	Type     string `json:"type"` // flow queue extension user group number park room ai
	ID       int64  `json:"id"`
	Number   string `json:"number"`
	CallerID string `json:"-"`
	Priority int    `json:"-"`
	By       int64  `json:"-"`
	How      string `json:"how,omitempty"` // who asked for a pause of the recording: button, keys, page or api
}

// Call is one conversation from first ring to the end.
type Call struct {
	ID, Company           int64
	Dir, Source           string
	From, To              string
	Vars                  map[string]string
	Started               time.Time
	Campaign, Order, List int64
	facts                 map[string]string // set once, before the call is shown
	Client                int64             // customer of the company, for order calls
	FlowID                int64
	co                    *Company
	cust                  *Leg // the outside party, or the caller of an internal call
	cmds                  chan cmd
	onConnect             func()
	onEnd                 func(c *Call)
	priority              int
	wa                    *WACall       // the call runs over WhatsApp
	web                   *WebCall      // the call came from a website
	keepSince             time.Time     // waiting time to carry into the next queue
	left                  bool          // the agent hung up while the caller stays, for a survey
	starterExt            int64         // the extension that made this call
	intercom              bool          // speak without ringing
	starter               int64         // the colleague who made an internal call into a queue, group or room
	forwards              int           // how often the call was forwarded
	brief                 int64         // the campaign that tells the AI what to do
	heard                 bool          // the person said something to the AI
	aiTimes               int           // how often an AI answered it
	grab                  chan *party   // a colleague takes the call while it rings
	noAgentWithin         time.Duration // campaigns: play a message when no agent is free in time

	mu         sync.Mutex // guards the fields below
	status     string     // ringing ivr ai queued talking held parked ended
	result     string
	contact    int64
	name       string
	queue      int64
	queuedAt   time.Time
	user       int64 // agent
	peerUser   int64 // other colleague on an internal call
	peerName   string
	agent      *Leg
	bridge     string
	connected  time.Time
	talk, hold time.Duration
	heldAt     time.Time
	muted      bool
	recording  bool
	paused     time.Time       // the recording is silent since then
	pauseEnds  time.Time       // and goes on then
	hushed     bool            // people who listen in hear nothing
	taps       map[string]*Leg // channels that listen to the line of the customer, for recordings
	write      int8            // 1: this call will be written down, -1: not
	consult    string          // "", ringing, talking
	consultTo  string
	members    int // people in a conference besides the agent and customer
	slot       int
	ai         string // the name of the AI that talks now
	note       string // what the AI found out, for the person who takes over
	room       int64  // conference room
	roomName   string
	hangupBy   string
	monitors   map[int64]*monitor
	answeredAt time.Time
	pub        map[string]string // copy of Vars for the screens
}

type cmd struct {
	op    string
	dest  Dest
	user  int64
	leg   *Leg
	party *party
	reply chan error
	boss  bool // a supervisor
}

func (e *Engine) newCall(company int64, dir, source, from, to string) (*Call, error) {
	co, err := e.company(company)
	if err != nil {
		return nil, err
	}
	c := &Call{Company: company, Dir: dir, Source: source, From: from, To: to, co: co, Vars: map[string]string{}, Started: time.Now(), cmds: make(chan cmd), grab: make(chan *party), status: "ringing", monitors: map[int64]*monitor{}}
	if err = e.DB.Sys.QueryRow(e.ctx, "INSERT INTO calls(company_id,direction,source,from_number,to_number) VALUES($1,$2,$3,$4,$5) RETURNING id", company, dir, source, from, to).Scan(&c.ID); err != nil {
		return nil, err
	}
	c.Vars["channel"] = "phone"
	c.Vars["call_id"], c.Vars["caller"], c.Vars["dialed"], c.Vars["phone"] = fmt.Sprint(c.ID), from, to, c.Outside()
	e.mu.Lock()
	e.calls[c.ID] = c
	e.dirty[company] = true
	e.mu.Unlock()
	return c, nil
}

// Outside is the number of the customer.
func (c *Call) Outside() string {
	if c.Dir == "inbound" {
		return c.From
	}
	return c.To
}

func (c *Call) log(e *Engine, typ string, detail map[string]any) {
	b, _ := json.Marshal(detail)
	if detail == nil {
		b = []byte("{}")
	}
	if _, err := e.DB.Sys.Exec(e.ctx, "INSERT INTO call_events(company_id,call_id,type,detail) VALUES($1,$2,$3,$4)", c.Company, c.ID, typ, b); err != nil {
		slog.Error("call event", "err", err)
	}
}

// KnowCaller names a caller who was found while the phone rings already.
func (e *Engine) KnowCaller(call, contact int64) {
	e.mu.Lock()
	c := e.calls[call]
	ask := []int64{}
	for u, a := range e.agents {
		if a.ringing == call {
			ask = append(ask, u)
		}
	}
	e.mu.Unlock()
	var name string
	if c == nil || e.DB.Sys.QueryRow(e.ctx, "SELECT name FROM contacts WHERE id=$1", contact).Scan(&name) != nil {
		return
	}
	c.mu.Lock()
	c.contact, c.name = contact, name
	c.mu.Unlock()
	for _, u := range ask {
		v := e.view(c)
		v.Status = "ringing"
		e.Hub.ToUser(u, "call", v)
	}
	e.show(c)
}

// matchContact links the call to the CRM.
func (e *Engine) matchContact(c *Call) {
	phone := Norm(c.Outside(), c.co.Country)
	if len(phone) < 5 {
		return
	}
	var id int64
	var name string
	if e.DB.Sys.QueryRow(e.ctx, "SELECT id,name FROM contacts WHERE id=find_contact($1,$2)", c.Company, phone).Scan(&id, &name) == nil {
		c.mu.Lock()
		c.contact, c.name = id, name
		c.mu.Unlock()
		c.Vars["name"], c.Vars["contact_id"] = name, fmt.Sprint(id)
		e.DB.Sys.Exec(e.ctx, "UPDATE calls SET contact_id=$2 WHERE id=$1", c.ID, id)
	}
}

var nonDigit = regexp.MustCompile(`[^0-9]`)

// Norm makes phone numbers comparable. It follows the same rules as the contact list.
func Norm(raw, country string) string {
	raw = strings.TrimSpace(raw)
	d := nonDigit.ReplaceAllString(raw, "")
	switch {
	case strings.HasPrefix(raw, "+"):
		return d
	case strings.HasPrefix(d, "00"):
		return d[2:]
	case strings.HasPrefix(d, "0") && country != "" && len(d) >= 7:
		return country + d[1:]
	}
	return d
}

// publish makes the current values visible on the agent's screen. Only the call's own goroutine may use Vars directly.
func (c *Call) publish() {
	m := map[string]string{}
	maps.Copy(m, flow.Shown(c.Vars))
	c.mu.Lock()
	c.pub = m
	c.mu.Unlock()
}

func (c *Call) setStatus(e *Engine, s string) {
	c.publish()
	c.mu.Lock()
	c.status = s
	c.mu.Unlock()
	e.DB.Sys.Exec(e.ctx, "UPDATE calls SET status=$2 WHERE id=$1", c.ID, s)
	e.show(c)
}

// View is what the browser sees of a call.
type View struct {
	ID        int64             `json:"id"`
	Dir       string            `json:"direction"`
	Source    string            `json:"source"`
	From      string            `json:"from"`
	To        string            `json:"to"`
	Phone     string            `json:"phone"`
	Name      string            `json:"name"`
	Contact   int64             `json:"contact_id"`
	Status    string            `json:"status"`
	Queue     int64             `json:"queue_id"`
	QueueName string            `json:"queue"`
	User      int64             `json:"user_id"`
	UserName  string            `json:"user"`
	Campaign  int64             `json:"campaign_id"`
	List      int64             `json:"list_id"`
	Facts     map[string]string `json:"facts,omitempty"` // what the lead list says about the person
	Order     int64             `json:"order_id"`
	Started   time.Time         `json:"started"`
	Queued    *time.Time        `json:"queued,omitempty"`
	Connected *time.Time        `json:"connected,omitempty"`
	Consult   string            `json:"consult"`
	ConsultTo string            `json:"consult_to"`
	Members   int               `json:"members"`
	Recording bool              `json:"recording"`
	Paused    *time.Time        `json:"paused,omitempty"` // the recording is silent
	PauseEnds *time.Time        `json:"pause_ends,omitempty"`
	Slot      int               `json:"slot,omitempty"`
	Room      int64             `json:"room_id,omitempty"`
	RoomName  string            `json:"room,omitempty"`
	Monitors  []int64           `json:"monitors"`
	Vars      map[string]string `json:"vars"`
	Via       string            `json:"via"` // phone, whatsapp or web
	Web       *WebCall          `json:"web,omitempty"`
	Chat      int64             `json:"conversation_id,omitempty"`
	AI        string            `json:"ai,omitempty"`   // the AI that talks with the caller now
	Note      string            `json:"note,omitempty"` // what the AI found out before
}

func (e *Engine) view(c *Call) View {
	e.mu.Lock()
	qn := ""
	c.mu.Lock()
	if q := e.queues[c.queue]; q != nil {
		qn = q.Name
	}
	un := ""
	if a := e.agents[c.user]; a != nil {
		un = a.Name
	}
	v := View{ID: c.ID, Dir: c.Dir, Source: c.Source, From: c.From, To: c.To, Phone: c.Outside(), Name: c.name, Contact: c.contact, Status: c.status, Queue: c.queue, QueueName: qn, User: c.user, UserName: un,
		Campaign: c.Campaign, List: c.List, Facts: c.facts, Order: c.Order, Started: c.Started, Consult: c.consult, ConsultTo: c.consultTo, Members: c.members, Recording: c.recording, Slot: c.slot, Room: c.room, RoomName: c.roomName, Monitors: []int64{}, Vars: c.pub, Via: "phone", AI: c.ai, Note: c.note}
	if c.wa != nil {
		v.Via, v.Chat = "whatsapp", c.wa.Conv
	}
	if c.web != nil {
		v.Via, v.Web, v.Chat = "web", c.web, c.web.Conv
	}
	if !c.queuedAt.IsZero() {
		t := c.queuedAt
		v.Queued = &t
	}
	if !c.connected.IsZero() {
		t := c.connected
		v.Connected = &t
	}
	if !c.paused.IsZero() {
		t, u := c.paused, c.pauseEnds
		v.Paused, v.PauseEnds = &t, &u
	}
	for u := range c.monitors {
		v.Monitors = append(v.Monitors, u)
	}
	c.mu.Unlock()
	e.mu.Unlock()
	return v
}

// show pushes the call to the people on it and refreshes the live floor.
func (e *Engine) show(c *Call) {
	c.mu.Lock()
	user, peer, ended := c.user, c.peerUser, c.status == "ended"
	if c.left { // the agent is done with this call, only the caller is still on it
		user = 0
	}
	c.mu.Unlock()
	e.touch(c.Company)
	if ended {
		return
	}
	for _, u := range []int64{user, peer} {
		if u != 0 {
			e.Hub.ToUser(u, "call", e.viewFor(c, u))
		}
	}
}

// viewFor is the call as one of the people on it sees it.
func (e *Engine) viewFor(c *Call, user int64) View {
	v := e.view(c)
	c.mu.Lock()
	peer, name := c.peerUser, c.peerName
	c.mu.Unlock()
	switch {
	case peer != 0 && user == peer && user != v.User:
		v.Name, v.Phone, v.Consult = v.UserName, v.From, "peer"
		if v.Status == "dialing" {
			v.Status = "ringing"
		}
	case peer != 0 && user == v.User:
		v.Name = name
	case v.User != 0 && user != v.User: // asked into a colleague's call
		v.Status, v.Consult, v.ConsultTo = "talking", "guest", v.UserName
	}
	return v
}

// finish closes the call once. It always runs last.
func (e *Engine) finish(c *Call, by string) {
	c.mu.Lock()
	if c.status == "ended" {
		c.mu.Unlock()
		return
	}
	c.status = "ended"
	if c.hangupBy == "" {
		c.hangupBy = by
	}
	if c.result == "" {
		switch {
		case !c.connected.IsZero():
			c.result = "answered"
		case !c.queuedAt.IsZero():
			c.result = "abandoned"
		case !c.answeredAt.IsZero():
			c.result = "ivr"
		default:
			c.result = "no_answer"
		}
	}
	agent, bridge, user, peer, mons := c.agent, c.bridge, c.user, c.peerUser, c.monitors
	c.monitors = map[int64]*monitor{}
	cause := 0
	if c.cust != nil {
		cause = int(c.cust.cause.Load())
	}
	vars, _ := json.Marshal(flow.Shown(c.Vars))
	res, hb, talk, hold := c.result, c.hangupBy, int(c.talk.Seconds()), int(c.hold.Seconds())
	c.mu.Unlock()
	time.AfterFunc(8*time.Second, func() { // the recordings are stored by then
		defer safe.Catch()
		c.mu.Lock()
		taps := c.taps
		c.taps = nil
		c.mu.Unlock()
		for _, l := range taps {
			e.hangup(l)
		}
	})
	for _, m := range mons {
		e.hangup(m.leg)
	}
	e.hangup(agent)
	if c.cust != nil {
		e.hangup(c.cust)
	}
	if bridge != "" {
		e.ARI.Delete(e.ctx, "/bridges/"+bridge, nil)
	}
	linked := ""
	if c.cust != nil {
		linked = c.cust.ID
		if c.Dir != "inbound" && agent != nil && !strings.HasPrefix(agent.ID, "sy-") {
			linked = agent.ID
		}
	}
	if _, err := e.DB.Sys.Exec(e.ctx, `UPDATE calls SET status='ended', result=$2, ended_at=now(), hangup_by=$3, hangup_cause=$4, talk_seconds=$5, hold_seconds=$6, variables=$7, linkedid=$8,
		wait_seconds=CASE WHEN queued_at IS NULL THEN 0 ELSE greatest(0,extract(epoch FROM coalesce(connected_at,now())-queued_at)::int) END WHERE id=$1`, c.ID, res, hb, cause, talk, hold, vars, linked); err != nil {
		slog.Error("finish call", "err", err)
	}
	c.log(e, "ended", map[string]any{"by": hb, "result": res})
	e.mu.Lock()
	delete(e.calls, c.ID)
	e.dirty[c.Company] = true
	e.mu.Unlock()
	for _, u := range []int64{user, peer} {
		if u != 0 {
			e.Hub.ToUser(u, "call_end", map[string]any{"id": c.ID, "result": res})
		}
	}
	if c.onEnd != nil {
		c.onEnd(c)
	}
	if c.Dir == "outbound" && res == "answered" { // whoever was promised a call has had it now
		e.DB.Sys.Exec(e.ctx, "UPDATE callbacks SET status='done', done_at=now() WHERE company_id=$1 AND phone=ANY($2) AND status='pending' AND due_at<now()+interval '1 hour'", c.Company, []string{c.To, Norm(c.To, c.co.Country)})
	}
	out := map[string]any{"id": c.ID, "direction": c.Dir, "from": c.From, "to": c.To, "result": res, "talk_seconds": talk, "user_id": user, "campaign_id": c.Campaign, "order_id": c.Order}
	if c.wa != nil {
		out["via"], out["conversation_id"] = "whatsapp", c.wa.Conv
		if e.WAEnded != nil {
			e.WAEnded(c.ID, c.wa, c.Dir, res, talk, user)
		}
	}
	if c.web != nil {
		out["via"], out["page"], out["topic"] = "web", c.web.Page, c.web.Topic
		if c.web.Conv != 0 {
			out["conversation_id"] = c.web.Conv
			if e.WebEnded != nil {
				e.WebEnded(c.ID, c.web, c.Company, res, talk, user)
			}
		}
	}
	e.Emit(c.Company, "call.ended", out)
}

func (e *Engine) answer(c *Call, l *Leg) error {
	if l.answered.Load() {
		return nil
	}
	if err := e.ARI.Post(e.ctx, "/channels/"+l.ID+"/answer", nil); err != nil {
		return errHangup
	}
	l.markUp()
	c.mu.Lock()
	first := c.answeredAt.IsZero()
	if first {
		c.answeredAt = time.Now()
	}
	c.mu.Unlock()
	if c.wa != nil && l == c.cust {
		l.settleSound()
	}
	if first {
		e.DB.Sys.Exec(e.ctx, "UPDATE calls SET answered_at=now() WHERE id=$1", c.ID)
		go func() { defer safe.Catch(); e.noteSecure(c, l) }()
		e.Emit(c.Company, "call.answered", map[string]any{"id": c.ID, "from": c.From, "to": c.To})
	}
	return nil
}

// play plays media on a leg. With keys set, one of those keys stops it and is returned.
func (e *Engine) play(ctx context.Context, l *Leg, media []string, keys string) (string, error) {
	if keys != "" { // the caller may already have pressed something
		select {
		case d := <-l.digits:
			if strings.Contains(keys, d) {
				return d, nil
			}
		default:
		}
	}
	id := newID("pb-")
	ch := e.expect(id)
	defer e.unexpect(id)
	if err := e.ARI.Post(e.ctx, "/channels/"+l.ID+"/play", Q{"media": strings.Join(media, ","), "playbackId": id}); err != nil {
		if !l.Alive() || ari.Gone(err) {
			return "", errHangup
		}
		return "", err
	}
	stop := func() { e.ARI.Delete(e.ctx, "/playbacks/"+id, nil) }
	limit := time.After(15 * time.Minute)
	for {
		select {
		case <-ch:
			return "", nil
		case <-l.Done():
			return "", errHangup
		case <-ctx.Done():
			stop()
			return "", ctx.Err()
		case <-limit:
			stop()
			return "", nil
		case d := <-l.digits:
			if strings.Contains(keys, d) {
				stop()
				return d, nil
			}
		}
	}
}

func (e *Engine) moh(l *Leg, class string, on bool) {
	if !l.Alive() {
		return
	}
	if on {
		e.ARI.Post(e.ctx, "/channels/"+l.ID+"/moh", Q{"mohClass": class})
	} else {
		e.ARI.Delete(e.ctx, "/channels/"+l.ID+"/moh", nil)
	}
}
