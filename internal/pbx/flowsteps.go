package pbx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/voice"
)

// Office is the part of a call flow that has nothing to do with the phone line: the AI, the CRM, orders and payments.
type Office interface {
	// LeadFilter turns the conditions of a campaign into SQL on campaign_contacts t. The first argument is number from.
	LeadFilter(ctx context.Context, company int64, conds json.RawMessage, from int) (string, []any, error)
	HearCaller(ctx context.Context, company, call int64, wav []byte) (string, error)
	ChooseOption(ctx context.Context, company, call int64, question, said string, options []flow.Option) (int, error)
	FindOrder(ctx context.Context, company int64, phone, number string, own bool) (map[string]string, error)
	ContactVars(ctx context.Context, company, contact int64) map[string]string
	SaveContact(ctx context.Context, company, contact int64, fields []flow.Save) error
	PayLink(ctx context.Context, company, contact int64, phone, name string, amount float64, currency, about string, minutes int) (string, error)
	SendSMS(ctx context.Context, company, contact int64, phone, text, source string) error
	FlowAction(ctx context.Context, company, contact int64, action json.RawMessage, vars map[string]string) error
	FlowWorkflow(ctx context.Context, company, contact, call, id int64, vars map[string]string, wait time.Duration) (map[string]string, error)
}

var errNoOffice = errors.New("this is not set up")

func (x *callIO) who() (contact int64, name string) {
	x.c.mu.Lock()
	defer x.c.mu.Unlock()
	return x.c.contact, x.c.name
}

func (x *callIO) Enter(n *flow.Node) {
	x.e.Hub.ToPerm(x.c.Company, "flows.view", "flow_step", map[string]any{"flow_id": x.flow, "call_id": x.c.ID, "node": n.ID})
}

func (x *callIO) Listen(ctx context.Context, p flow.Prompt, wait time.Duration) (string, bool, error) {
	const keys = "0123456789*#"
	k, err := x.Play(ctx, p, keys)
	if err != nil || k != "" {
		return k, k != "", err
	}
	said, key, err := x.listen(ctx, wait)
	if err != nil && !errors.Is(err, errHangup) && ctx.Err() == nil { // without the AI the keys still work
		x.c.log(x.e, "error", map[string]any{"message": err.Error()})
		if k, err = x.Digits(ctx, 1, wait); err != nil || k != "" {
			return k, k != "", err
		}
		return "", false, nil
	}
	return said, key, err
}

func (x *callIO) listen(ctx context.Context, wait time.Duration) (string, bool, error) {
	e, c := x.e, x.c
	if e.Office == nil {
		return "", false, errNoOffice
	}
	snd, leg, err := e.sound(c)
	if err != nil {
		return "", false, err
	}
	defer snd.Close()
	defer e.hangup(leg)
	bridge := newID("sy-")
	if err = e.ARI.Do(e.ctx, "POST", "/bridges/"+bridge, Q{"type": "mixing", "name": "sy-" + fmt.Sprint(c.ID)}, nil, nil); err != nil {
		return "", false, err
	}
	defer e.ARI.Delete(e.ctx, "/bridges/"+bridge, nil)
	if err = e.ARI.Post(e.ctx, "/bridges/"+bridge+"/addChannel", Q{"channel": c.cust.ID + "," + leg.ID}); err != nil {
		if !c.cust.Alive() {
			return "", false, errHangup
		}
		return "", false, err
	}
	defer func() {
		if c.cust.Alive() {
			e.ARI.Post(e.ctx, "/bridges/"+bridge+"/removeChannel", Q{"channel": c.cust.ID})
		}
	}()
	ear := &voice.Ear{Rate: snd.Rate, Pause: 1100 * time.Millisecond}
	limit := time.NewTimer(wait)
	defer limit.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", false, errHangup
		case <-c.cust.Done():
			return "", false, errHangup
		case <-leg.Done():
			return "", false, errors.New("the sound broke off")
		case d := <-c.cust.digits:
			return d, true, nil
		case <-limit.C:
			if !ear.Speaking() {
				return "", false, nil
			}
		case f := <-snd.In:
			if ear.Hear(f, false) != voice.Ends {
				continue
			}
			hc, stop := context.WithTimeout(ctx, 20*time.Second)
			defer stop()
			said, err := e.Office.HearCaller(hc, c.Company, c.ID, voice.WAV(voice.Double(ear.Take()), 16000))
			if ctx.Err() != nil {
				return "", false, errHangup
			}
			return said, false, err
		}
	}
}

func (x *callIO) Choose(ctx context.Context, question, said string, options []flow.Option) (int, error) {
	if x.e.Office == nil {
		return -1, errNoOffice
	}
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	at, err := x.e.Office.ChooseOption(ctx, x.c.Company, x.c.ID, question, said, options)
	if err != nil {
		x.c.log(x.e, "error", map[string]any{"message": err.Error()})
	}
	return at, err
}

func (x *callIO) Rate(ctx context.Context, value, of int) error {
	x.e.DB.Sys.Exec(ctx, "UPDATE calls SET rating=$2,rating_of=$3 WHERE id=$1", x.c.ID, value, of)
	x.e.Emit(x.c.Company, "call.rated", map[string]any{"id": x.c.ID, "from": x.c.From, "to": x.c.To, "direction": x.c.Dir, "rating": value, "of": of})
	return nil
}

func (x *callIO) DialIn(ctx context.Context, number string) (string, error) {
	var id int64
	if x.e.DB.Sys.QueryRow(ctx, "SELECT id FROM extensions WHERE company_id=$1 AND number=$2 AND enabled", x.c.Company, number).Scan(&id) != nil {
		return "unknown", nil
	}
	return x.Extension(ctx, id)
}

// InCharge finds the person who looks after somebody, or who spoke to them last.
func (e *Engine) InCharge(ctx context.Context, company, contact int64, phone, who string, days int) (user int64, name string) {
	if who != "last" && contact != 0 {
		e.DB.Sys.QueryRow(ctx, "SELECT u.id,u.name FROM contacts c JOIN users u ON u.id=c.owner_id AND u.status='active' WHERE c.id=$1", contact).Scan(&user, &name)
	}
	if user == 0 && (who == "last" || who == "both") {
		e.DB.Sys.QueryRow(ctx, `SELECT u.id,u.name FROM calls c JOIN users u ON u.id=c.agent_id AND u.status='active' WHERE c.company_id=$1 AND c.connected_at IS NOT NULL AND c.started_at>now()-make_interval(days=>$4)
			AND (c.contact_id=nullif($2,0) OR CASE WHEN c.direction='inbound' THEN c.from_number ELSE c.to_number END=$3) ORDER BY c.id DESC LIMIT 1`, company, contact, phone, days).Scan(&user, &name)
	}
	return
}

func (x *callIO) Owner(ctx context.Context, who string, days int) (string, string, error) {
	contact, _ := x.who()
	user, name := x.e.InCharge(ctx, x.c.Company, contact, x.c.Outside(), who, days)
	if user == 0 {
		return "nobody", "", nil
	}
	ext := x.e.destExt(x.c.Company, Dest{Type: "user", ID: user})
	if ext == nil {
		return "nobody", name + " has no phone", nil
	}
	x.c.Vars["owner"] = name
	port, err := x.e.toExtension(x.c, ext)
	return port, name, err
}

// QueueLoad says how busy a queue is now.
func (e *Engine) QueueLoad(ctx context.Context, company, id int64) (l flow.Load, err error) {
	q := e.queue(id)
	if q == nil || q.Company != company || !q.Enabled {
		return l, errors.New("this queue is closed")
	}
	e.loadMembers(q)
	e.mu.Lock()
	l.Waiting, l.Free = len(q.waiting), len(e.candidates(q, nil, false))
	for u := range q.members {
		if a := e.agents[u]; a != nil && !q.out[u] && a.State != "offline" {
			l.In++
		}
	}
	wrap := q.Wrapup
	e.mu.Unlock()
	if l.In == 0 || l.Free > l.Waiting {
		return
	}
	talk := 0
	if e.DB.Sys.QueryRow(ctx, "SELECT coalesce(avg(talk_seconds),0)::int FROM calls WHERE company_id=$1 AND queue_id=$2 AND connected_at IS NOT NULL AND started_at>now()-interval '7 days' HAVING count(*)>4", company, id).Scan(&talk) != nil || talk == 0 {
		talk = 180
	}
	l.Seconds = (l.Waiting + 1) * (talk + wrap) / l.In
	return
}

func (x *callIO) Load(ctx context.Context, id int64) (flow.Load, error) {
	return x.e.QueueLoad(ctx, x.c.Company, id)
}

// hoursOf reads opening hours with everything that is special.
func (e *Engine) hoursOf(ctx context.Context, company, id int64) *hours.Hours {
	var tz string
	var weekly map[string][][2]string
	var days []string
	if e.DB.Sys.QueryRow(ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1 AND company_id=$2", id, company).Scan(&tz, &weekly, &days) != nil {
		return nil
	}
	return hours.New(tz, weekly, days)
}

func (x *callIO) Callback(ctx context.Context, b flow.Callback) error {
	q := x.e.queue(b.Queue)
	if q == nil || q.Company != x.c.Company {
		return errors.New("this queue no longer exists")
	}
	at := time.Now().Add(time.Duration(b.Minutes) * time.Minute)
	if b.Schedule != 0 {
		if h := x.e.hoursOf(ctx, x.c.Company, b.Schedule); h != nil && !h.Open(at) {
			at = h.Next(at)
		}
	}
	contact, _ := x.who()
	phone := Norm(b.Number, x.c.co.Country)
	x.e.DB.Sys.Exec(ctx, "DELETE FROM callbacks WHERE company_id=$1 AND phone=$2 AND status='pending' AND user_id IS NULL", x.c.Company, phone)
	if _, err := x.e.DB.Sys.Exec(ctx, "INSERT INTO callbacks(company_id,queue_id,phone,contact_id,call_id,due_at,note) VALUES($1,$2,$3,nullif($4,0),$5,$6,left($7,500))", x.c.Company, b.Queue, phone, contact, x.c.ID, at, b.Note); err != nil {
		return err
	}
	x.c.log(x.e, "callback_requested", map[string]any{"phone": phone, "at": at.UTC().Format(time.RFC3339)})
	return nil
}

func (x *callIO) FindOrder(ctx context.Context, number string, own bool) (map[string]string, error) {
	if x.e.Office == nil {
		return nil, nil
	}
	got, err := x.e.Office.FindOrder(ctx, x.c.Company, Norm(x.c.Caller(), x.c.co.Country), number, own)
	if err != nil {
		slog.Error("order for a call flow", "err", err)
	}
	return got, nil
}

func (x *callIO) SaveContact(ctx context.Context, f []flow.Save) error {
	id, _ := x.who()
	if id == 0 {
		return errors.New("the caller is not among the contacts. Use “Find contact” before")
	}
	if x.e.Office == nil {
		return errNoOffice
	}
	return x.e.Office.SaveContact(ctx, x.c.Company, id, f)
}

func (x *callIO) PayLink(ctx context.Context, amount float64, currency, about string, minutes int) (string, error) {
	if x.e.Office == nil {
		return "", errNoOffice
	}
	id, name := x.who()
	return x.e.Office.PayLink(ctx, x.c.Company, id, x.c.Outside(), name, amount, currency, about, minutes)
}

func (x *callIO) Do(ctx context.Context, action json.RawMessage, vars map[string]string) error {
	if x.e.Office == nil {
		return errNoOffice
	}
	id, _ := x.who()
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	return x.e.Office.FlowAction(ctx, x.c.Company, id, action, vars)
}

func (x *callIO) Workflow(ctx context.Context, n int64, vars map[string]string, wait time.Duration) (map[string]string, error) {
	if x.e.Office == nil {
		return nil, errNoOffice
	}
	id, _ := x.who()
	return x.e.Office.FlowWorkflow(ctx, x.c.Company, id, x.c.ID, n, vars, wait)
}

// FlowStart gives a flow the time and the values that all flows of the company share.
func (e *Engine) FlowStart(ctx context.Context, company int64, at time.Time, vars map[string]string) {
	var tz string
	e.DB.Sys.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&tz)
	flow.Clock(at.In(hours.Zone(tz)), vars)
	rows, err := e.DB.Sys.Query(ctx, "SELECT name,value FROM flow_values WHERE company_id=$1", company)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			vars["shared."+k] = v
		}
	}
}

// afterLeaving runs what a flow does for callers who hang up before talking to anybody.
func (e *Engine) afterLeaving(c *Call, g *flow.Graph) {
	c.mu.Lock()
	talked := !c.connected.IsZero()
	c.mu.Unlock()
	if talked || c.cust.Alive() || !g.HasAfter() {
		return
	}
	vars := maps.Clone(c.Vars)
	go e.guard(func() {
		ctx, stop := context.WithTimeout(e.ctx, 2*time.Minute)
		defer stop()
		if err := flow.After(ctx, g, &callIO{e: e, c: c, flow: c.FlowID, gone: true}, vars); err != nil && ctx.Err() == nil {
			c.log(e, "error", map[string]any{"message": err.Error()})
		}
	})
}
