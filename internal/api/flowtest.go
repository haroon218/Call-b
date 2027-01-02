package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/jackc/pgx/v5"
)

// simSetup is who calls in a test, and when.
type simSetup struct {
	Contact    int64             `json:"contact_id"`
	Phone      string            `json:"phone"`
	At         string            `json:"at"`   // 2026-01-05T14:30 in the zone of the company; empty is now
	Open       string            `json:"open"` // open, closed, or empty: what the opening hours say
	Understood map[string]string `json:"understood"`
}

// simIO plays a flow without a phone. The inputs say what the caller does, and how each step ends that nobody can know.
type simIO struct {
	s       *Server
	id      *Ident
	set     *simSetup
	at      time.Time
	phone   string
	country string
	in      []string // a key, several digits, "timeout", "say:words", "port:name" or "leave"
	node    *flow.Node
	Steps   []M
	wait    M // what the test needs to know next
	left    bool
}

var errSimEnd = flow.ErrStop

func (x *simIO) add(kind, text string) { x.Steps = append(x.Steps, M{"kind": kind, "text": text}) }

// next takes the next input. Without one, the screen asks for it and runs the test again.
func (x *simIO) next(kind string, ports ...string) (string, error) {
	if x.left {
		return "", errSimEnd
	}
	if len(x.in) == 0 {
		x.wait = M{"kind": kind, "node": x.node.ID, "ports": ports}
		return "", errSimEnd
	}
	v := x.in[0]
	x.in = x.in[1:]
	if v == "leave" {
		x.left = true
		x.add("left", "")
		return "", errSimEnd
	}
	return v, nil
}

// port asks how a step ends.
func (x *simIO) port(ports ...string) (string, error) {
	v, err := x.next("port", ports...)
	if err != nil {
		return "", err
	}
	p := strings.TrimPrefix(v, "port:")
	if !slices.Contains(ports, p) { // the flow changed since this test was made
		x.wait = M{"kind": "port", "node": x.node.ID, "ports": ports}
		return "", errSimEnd
	}
	return p, nil
}

func (x *simIO) Enter(n *flow.Node) { x.node = n }
func (x *simIO) Play(_ context.Context, p flow.Prompt, _ string) (string, error) {
	t := p.Text
	if p.Audio != 0 {
		t = strings.TrimSpace("[recording] " + t)
	}
	if t != "" {
		x.add("say", t)
	}
	return "", nil
}
func (x *simIO) Digits(_ context.Context, max int, _ time.Duration) (string, error) {
	k, err := x.next("keys")
	if err != nil {
		return "", err
	}
	if k == "timeout" || strings.Contains(k, ":") {
		x.add("key", "")
		return "", nil
	}
	if x.node.Type == "code" || x.node.Settings().Secret {
		x.add("key", strings.Repeat("•", len(k)))
	} else {
		x.add("key", k)
	}
	if k = strings.TrimSuffix(k, "#"); k == "" {
		k = "#"
	}
	return k[:min(len(k), max)], nil
}
func (x *simIO) Listen(ctx context.Context, p flow.Prompt, _ time.Duration) (string, bool, error) {
	x.Play(ctx, p, "")
	k, err := x.next("speech")
	if err != nil {
		return "", false, err
	}
	if said, ok := strings.CutPrefix(k, "say:"); ok {
		x.add("said", said)
		return cutRunes(strings.TrimSpace(said), 1000), false, nil
	}
	if k == "timeout" {
		x.add("key", "")
		return "", false, nil
	}
	x.add("key", k)
	return k, true, nil
}

// Choose asks the AI once for each sentence. The answer stays with the test.
func (x *simIO) Choose(ctx context.Context, question, said string, options []flow.Option) (int, error) {
	k := x.node.ID + "|" + said
	if was, ok := x.set.Understood[k]; ok {
		return slices.IndexFunc(options, func(o flow.Option) bool { return o.Key == was }), nil
	}
	at, err := x.s.ChooseOption(ctx, x.id.Company, 0, question, said, options)
	if err != nil {
		x.add("note", "The AI did not help: "+err.Error())
		return -1, nil
	}
	if x.set.Understood == nil {
		x.set.Understood = map[string]string{}
	}
	x.set.Understood[k] = ""
	if at >= 0 {
		x.set.Understood[k] = options[at].Key
	}
	return at, nil
}
func (x *simIO) Split(int) (string, error) { return x.port("a", "b") }
func (x *simIO) Open(ctx context.Context, id int64) (bool, error) {
	if x.set.Open != "" {
		return x.set.Open == "open", nil
	}
	var tz string
	var weekly map[string][][2]string
	var days []string
	if x.s.DB.Sys.QueryRow(ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1 AND company_id=$2", id, x.id.Company).Scan(&tz, &weekly, &days) != nil {
		return true, nil
	}
	return hours.New(tz, weekly, days).Open(x.at), nil
}
func (x *simIO) Queue(context.Context, int64, int) (string, error) {
	return x.port("after", "timeout", "full", "empty")
}
func (x *simIO) Extension(context.Context, int64) (string, error) {
	return x.port("after", "no_answer")
}
func (x *simIO) Group(context.Context, int64) (string, error) { return x.port("after", "no_answer") }
func (x *simIO) Dial(context.Context, string, string) (string, error) {
	return x.port("after", "no_answer")
}
func (x *simIO) DialIn(ctx context.Context, n string) (string, error) {
	var name string
	if x.s.DB.Sys.QueryRow(ctx, "SELECT name FROM extensions WHERE company_id=$1 AND number=$2 AND enabled", x.id.Company, n).Scan(&name) != nil {
		return "unknown", nil
	}
	x.add("note", "Rings "+name)
	return x.port("after", "no_answer")
}
func (x *simIO) Owner(ctx context.Context, who string, days int) (string, string, error) {
	user, name := x.s.PBX.InCharge(ctx, x.id.Company, x.set.Contact, x.phone, who, days)
	if user == 0 {
		return "nobody", "", nil
	}
	x.add("note", "Rings "+name)
	p, err := x.port("after", "no_answer")
	return p, name, err
}
func (x *simIO) Load(context.Context, int64) (flow.Load, error) {
	p, err := x.port("free", "wait", "long", "nobody")
	if err != nil {
		return flow.Load{}, err
	}
	long := max(x.node.Settings().Minutes, 5)
	return map[string]flow.Load{"free": {Free: 1, In: 3}, "wait": {In: 3, Waiting: 1, Seconds: 60}, "long": {In: 1, Waiting: 9, Seconds: long*60 + 300}}[p], nil
}
func (x *simIO) AI(context.Context, int64) (string, error) {
	x.add("note", "The AI talks with the caller. Try it under Phone agents.")
	return x.port("person", "done", "fail")
}
func (x *simIO) Fax(context.Context, int64) error {
	x.add("note", "The caller sends the pages of a fax.")
	return errSimEnd
}
func (x *simIO) Person(context.Context, int64) error {
	x.add("note", "Goes to the person set up for the AI agent.")
	return errSimEnd
}
func (x *simIO) Voicemail(ctx context.Context, _ int64, p flow.Prompt) error {
	x.Play(ctx, p, "")
	x.add("note", "The caller leaves a message.")
	return nil
}
func (x *simIO) HTTP(ctx context.Context, m, u string, h []flow.Header, b string) (int, []byte, error) {
	if m != "GET" { // a test must not change anything in other systems
		x.add("note", "Not sent in a test: "+m+" "+u)
		p, err := x.port("ok", "error")
		if err != nil {
			return 0, nil, err
		}
		return map[string]int{"ok": 200, "error": 500}[p], []byte("{}"), nil
	}
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	return x.s.Out.Do(ctx, m, u, h, b)
}
func (x *simIO) Contact(ctx context.Context, create bool, v map[string]string) (bool, error) {
	if x.set.Contact == 0 {
		if create {
			x.add("note", "A new contact would be added.")
		}
		return false, nil
	}
	for k, w := range x.s.ContactVars(ctx, x.id.Company, x.set.Contact) {
		v[k] = w
	}
	return true, nil
}
func (x *simIO) Tag(_ context.Context, t string) error {
	x.add("note", "Would add the tag “"+t+"”.")
	return nil
}
func (x *simIO) Ticket(_ context.Context, subject, _ string, _ int64) error {
	x.add("note", "Would open the ticket “"+subject+"”.")
	return nil
}
func (x *simIO) WhatsApp(_ context.Context, _ int64, vars []string) error {
	x.add("note", "Would send the template by WhatsApp"+map[bool]string{true: ": " + strings.Join(vars, ", ") + ".", false: "."}[len(vars) > 0])
	return nil
}
func (x *simIO) SMS(_ context.Context, to, text string) error {
	x.add("note", "Would send the SMS"+map[bool]string{true: " to " + to}[to != ""]+": "+text)
	return nil
}
func (x *simIO) Order(_ context.Context, st string) error {
	if t := map[string]string{"wish": "The caller said yes. Questions follow.", "address": "The caller would say a new address after a tone.", "offer_said": "The offer would be noted.", "offer_taken": "The product of the offer would be added to the order.", "offer_declined": "The offer would be noted as declined.", "link": "The customer would get the link to the order page."}[st]; t != "" {
		x.add("note", t)
		return nil
	}
	x.add("note", "The order would be “"+strings.ReplaceAll(st, "_", " ")+"”.")
	return nil
}
func (x *simIO) Rate(context.Context, int, int) error { return nil }
func (x *simIO) Callback(ctx context.Context, b flow.Callback) error {
	x.add("note", "Your team would call "+b.Number+" back.")
	return nil
}
func (x *simIO) FindOrder(ctx context.Context, number string, own bool) (map[string]string, error) {
	if !x.id.Can("contacts.view") {
		x.add("note", "You may not see orders, so this test uses none.")
		return nil, nil
	}
	return x.s.FindOrder(ctx, x.id.Company, NormPhone(x.phone, x.country), number, own)
}
func (x *simIO) SaveContact(_ context.Context, f []flow.Save) error {
	l := []string{}
	for _, v := range f {
		l = append(l, v.Var+" = "+v.Path)
	}
	x.add("note", "Would write into the contact: "+strings.Join(l, ", "))
	return nil
}
func (x *simIO) PayLink(_ context.Context, amount float64, cur, about string, _ int) (string, error) {
	if amount <= 0 {
		return "", errors.New("the amount is not above 0")
	}
	x.add("note", fmt.Sprintf("Would make a link to pay %s %.2f.", cur, amount))
	return x.s.payURL(&payment{Code: "test"}), nil
}
func (x *simIO) Workflow(context.Context, int64, map[string]string, time.Duration) (map[string]string, error) {
	return map[string]string{}, nil
}

func (x *simIO) Do(_ context.Context, raw json.RawMessage, vars map[string]string) error {
	var a action
	json.Unmarshal(raw, &a)
	x.add("note", "Would "+strings.ReplaceAll(a.Type, "_", " ")+map[bool]string{true: ": " + flow.Fill(a.Text, vars), false: ""}[a.Text != ""])
	return nil
}
func (x *simIO) Wait(context.Context, time.Duration) error { return nil }
func (x *simIO) Hangup(context.Context) error              { return errSimEnd }
func (x *simIO) Trace(id, typ, port, note string) {
	if port == "" && typ != "hangup" && typ != "goto" { // still waiting here
		return
	}
	x.Steps = append(x.Steps, M{"kind": "step", "node": id, "type": typ, "port": port, "text": note})
}
func (x *simIO) LoadFlow(ctx context.Context, id int64) (*flow.Graph, error) {
	var raw json.RawMessage
	var name string
	err := x.s.DB.Tenant(ctx, x.id.Company, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT coalesce(published,draft),name FROM flows WHERE id=$1", id).Scan(&raw, &name)
	})
	var g flow.Graph
	if err == nil {
		err = json.Unmarshal(raw, &g)
		x.add("note", "Goes on in “"+name+"”.")
	}
	return &g, err
}

// simulate runs a flow with these inputs.
func (s *Server) simulate(ctx context.Context, id *Ident, g *flow.Graph, set *simSetup, in []string) (*simIO, map[string]string, string) {
	x := &simIO{s: s, id: id, set: set, in: in, at: time.Now(), phone: "923001234567", Steps: []M{}}
	var tz string
	s.DB.Sys.QueryRow(ctx, "SELECT timezone,country_code FROM companies WHERE id=$1", id.Company).Scan(&tz, &x.country)
	zone := hours.Zone(tz)
	if t, err := time.ParseInLocation("2006-01-02T15:04", set.At, zone); err == nil {
		x.at = t
	}
	if !id.Can("contacts.view") { // a test does not show what this person may not see
		set.Contact, set.Phone = 0, ""
	}
	vars := map[string]string{"channel": "phone", "call_id": "0", "_test": "1"}
	name := ""
	if set.Contact != 0 {
		var phone string
		if s.DB.Sys.QueryRow(ctx, "SELECT name,phone_norm FROM contacts WHERE id=$1 AND company_id=$2", set.Contact, id.Company).Scan(&name, &phone) != nil {
			set.Contact = 0
		} else {
			x.phone, vars["name"], vars["contact_id"] = first(phone, x.phone), name, itoa(set.Contact)
		}
	} else if d := digitsOnly.ReplaceAllString(set.Phone, ""); d != "" {
		x.phone = d
	}
	vars["caller"], vars["phone"], vars["dialed"] = x.phone, x.phone, "100"
	s.DB.Sys.QueryRow(ctx, "SELECT number FROM numbers WHERE company_id=$1 ORDER BY id LIMIT 1", id.Company).Scan(&name)
	vars["dialed"] = first(name, "100")
	s.PBX.FlowStart(ctx, id.Company, x.at, vars)
	err := flow.Run(ctx, g, x, vars)
	if x.left {
		x.wait, x.in = nil, nil
		if e := flow.After(ctx, g, x, vars); e != nil && !errors.Is(e, errSimEnd) {
			err = e
		}
	}
	msg := ""
	if err != nil && !errors.Is(err, errSimEnd) {
		msg = upper(err.Error()) + "."
	}
	return x, flow.Shown(vars), msg
}

// way is the path of a test: every step and how it ended.
func (x *simIO) way() []string {
	out := []string{}
	for _, st := range x.Steps {
		if st["kind"] == "step" {
			out = append(out, fmt.Sprint(st["node"], ":", st["port"]))
		} else if st["kind"] == "left" {
			out = append(out, ":left")
		}
	}
	return out
}

func (s *Server) flowSimulate(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Graph  flow.Graph `json:"graph"`
		Setup  simSetup   `json:"setup"`
		Inputs []string   `json:"inputs"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Inputs) > 200 {
		return nil, bad("This test is too long.")
	}
	if ps := in.Graph.Check(); len(ps) > 0 {
		return M{"problems": ps, "steps": []M{}}, nil
	}
	ctx, stop := context.WithTimeout(r.Context(), 40*time.Second)
	defer stop()
	x, vars, msg := s.simulate(ctx, id, &in.Graph, &in.Setup, in.Inputs)
	return M{"steps": x.Steps, "vars": vars, "wait": x.wait, "error": msg, "problems": []any{}, "path": x.way(), "understood": in.Setup.Understood, "at": x.at.Format("2006-01-02T15:04")}, nil
}

type flowTest struct {
	ID     int64           `json:"id"`
	Name   string          `json:"name"`
	Setup  simSetup        `json:"setup"`
	Inputs []string        `json:"inputs"`
	Path   []string        `json:"path"`
	Made   time.Time       `json:"created_at"`
	Result map[string]any  `json:"result,omitempty"`
	Raw    json.RawMessage `json:"-"`
}

func (s *Server) flowTests(ctx context.Context, id *Ident, n int64) ([]flowTest, error) {
	out := []flowTest{}
	err := s.DB.Tenant(ctx, id.Company, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT id,name,setup,inputs,path,created_at FROM flow_tests WHERE flow_id=$1 ORDER BY id LIMIT 60", n)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t flowTest
			if err = rows.Scan(&t.ID, &t.Name, &t.Setup, &t.Inputs, &t.Path, &t.Made); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Server) flowTestList(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.flowTests(r.Context(), id, n)
}

func (s *Server) flowTestSave(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in flowTest
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Name = cutRunes(strings.TrimSpace(in.Name), 120); in.Name == "" {
		return nil, badField("name", "Give this test a name.")
	}
	if len(in.Path) == 0 || len(in.Path) > 600 || len(in.Inputs) > 200 {
		return nil, bad("Make a test call first.")
	}
	var made int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var c int
		if err := tx.QueryRow(r.Context(), "SELECT (SELECT count(*) FROM flow_tests WHERE flow_id=f.id) FROM flows f WHERE id=$1", n).Scan(&c); err != nil {
			return err
		}
		if c >= 60 {
			return conflict("A call flow can have at most 60 tests.")
		}
		set, _ := json.Marshal(in.Setup)
		ins, _ := json.Marshal(append([]string{}, in.Inputs...))
		path, _ := json.Marshal(in.Path)
		return tx.QueryRow(r.Context(), "INSERT INTO flow_tests(company_id,flow_id,name,setup,inputs,path) VALUES($1,$2,$3,$4,$5,$6) RETURNING id", id.Company, n, in.Name, set, ins, path).Scan(&made)
	})
	return M{"id": made, "name": in.Name}, err
}

func (s *Server) flowTestDrop(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), "DELETE FROM flow_tests WHERE id=$1", n)
		if err == nil && tag.RowsAffected() == 0 {
			return notFound()
		}
		return err
	})
}

// runTests plays every kept test on this graph, and says where one goes another way than before.
func (s *Server) runTests(ctx context.Context, id *Ident, flowID int64, g *flow.Graph) ([]flowTest, int, error) {
	l, err := s.flowTests(ctx, id, flowID)
	if err != nil {
		return nil, 0, err
	}
	names := map[string]string{}
	for _, n := range g.Nodes {
		names[n.ID] = n.Name
		if n.Name == "" {
			if sp := flow.SpecOf(n.Type); sp != nil {
				names[n.ID] = sp.Label
			}
		}
	}
	bad := 0
	for i := range l {
		t := &l[i]
		x, _, msg := s.simulate(ctx, id, g, &t.Setup, t.Inputs)
		got := x.way()
		t.Result = M{"ok": msg == "" && slices.Equal(got, t.Path)}
		if t.Result["ok"] == true {
			continue
		}
		bad++
		at := 0
		for at < len(got) && at < len(t.Path) && got[at] == t.Path[at] {
			at++
		}
		say := func(l []string) string {
			if at >= len(l) {
				return "the call ends"
			}
			node, port, _ := strings.Cut(l[at], ":")
			if node == "" {
				return "the caller hangs up"
			}
			return "“" + first(names[node], "a deleted step") + "”" + map[bool]string{true: " (" + strings.ReplaceAll(strings.Replace(port, "key:", "key ", 1), "_", " ") + ")", false: ""}[port != "" && port != "next"]
		}
		if msg == "" {
			msg = "Before: " + say(t.Path) + ". Now: " + say(got) + "."
		}
		t.Result["why"] = msg
		if at < len(got) {
			t.Result["node"], _, _ = strings.Cut(got[at], ":")
		}
	}
	return l, bad, nil
}

func (s *Server) flowTestRun(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var g flow.Graph
	if err = body(r, &g); err != nil {
		return nil, err
	}
	if ps := g.Check(); len(ps) > 0 {
		return M{"problems": ps}, nil
	}
	ctx, stop := context.WithTimeout(r.Context(), 60*time.Second)
	defer stop()
	l, bad, err := s.runTests(ctx, id, n, &g)
	return M{"tests": l, "failed": bad, "problems": []any{}}, err
}

// flowTraffic counts which way real calls went.
func (s *Server) flowTraffic(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	days := max(1, min(180, int(atoi(first(r.URL.Query().Get("days"), "7")))))
	out := M{"days": days}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["steps"], err = db.List(r.Context(), tx, `SELECT detail->>'node' AS node,coalesce(detail->>'port','') AS port,count(DISTINCT call_id) AS calls FROM call_events
			WHERE type='step' AND detail->>'flow'=$1::text AND at>now()-make_interval(days=>$2) GROUP BY 1,2`, itoa(n), days); err != nil {
			return
		}
		out["totals"], err = db.One(r.Context(), tx, "SELECT count(*) AS calls,count(connected_at) AS reached FROM calls WHERE flow_id=$1 AND started_at>now()-make_interval(days=>$2)", n, days)
		return
	})
	return out, err
}

const flowUsers = `SELECT 'Number' AS kind,coalesce(nullif(label,''),number) AS name,'/numbers' AS link FROM numbers WHERE dest_type='flow' AND dest_id=$1
	UNION ALL SELECT 'Campaign',name,'/campaigns' FROM campaigns WHERE flow_id=$1 UNION ALL SELECT 'Call script',name,'/call-scripts' FROM robocall_templates WHERE flow_id=$1
	UNION ALL SELECT 'Call flow',f.name,'/flows/'||f.id FROM flows f WHERE f.id<>$1 AND EXISTS(SELECT 1 FROM jsonb_array_elements(coalesce(f.published,f.draft)->'nodes') n WHERE n->>'type'='goto' AND n->'data'->>'flow_id'=$1::text)`

func (s *Server) flowUses(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) { out, err = db.List(r.Context(), tx, flowUsers+" LIMIT 100", n); return })
	return out, err
}
