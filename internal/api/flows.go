package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// refCheck makes sure that everything a flow points to belongs to this company.
func refCheck(ctx context.Context, tx pgx.Tx, g *flow.Graph) []flow.Problem {
	out := []flow.Problem{}
	for _, n := range g.Nodes {
		var d flow.Data
		json.Unmarshal(n.Data, &d)
		for _, x := range []struct {
			id        int64
			table, is string
		}{{d.Audio, "audio_files", "recording"}, {d.Schedule, "schedules", "schedule"}, {d.Queue, "queues", "queue"}, {d.Extension, "extensions", "extension"}, {d.Group, "ring_groups", "ring group"}, {d.Template, "wa_templates", "template"}, {d.Flow, "flows", "call flow"}, {d.Agent, "ai_agents", "phone agent"}} {
			if x.id == 0 {
				continue
			}
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM "+x.table+" WHERE id=$1", x.id).Scan(&ok); !ok {
				out = append(out, flow.Problem{Node: n.ID, Message: "The " + x.is + " you chose no longer exists."})
			}
		}
	}
	return out
}

func (s *Server) flowCheck(r *http.Request, id *Ident) (any, error) {
	var g flow.Graph
	if err := body(r, &g); err != nil {
		return nil, err
	}
	ps := g.Check()
	err := s.tenant(r, id, func(tx pgx.Tx) error { ps = append(ps, refCheck(r.Context(), tx, &g)...); return nil })
	return M{"problems": ps}, err
}

func (s *Server) flowPublish(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var ver int
	var ps []flow.Problem
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var raw json.RawMessage
		if err := tx.QueryRow(ctx, "SELECT draft FROM flows WHERE id=$1 FOR UPDATE", n).Scan(&raw); err != nil {
			return err
		}
		var g flow.Graph
		if err := json.Unmarshal(raw, &g); err != nil {
			return bad("The flow is not valid.")
		}
		if ps = append(g.Check(), refCheck(ctx, tx, &g)...); len(ps) > 0 {
			return nil
		}
		if err := tx.QueryRow(ctx, "UPDATE flows SET published=draft, version=version+1, published_at=now() WHERE id=$1 RETURNING version", n).Scan(&ver); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO flow_versions(company_id,flow_id,version,graph,user_id) VALUES($1,$2,$3,$4,$5)", id.Company, n, ver, raw, id.User)
		return err
	})
	if err == nil && len(ps) == 0 {
		s.audit(r, id, "published", "flows", n, M{"version": ver})
	}
	return M{"version": ver, "problems": ps}, err
}

func (s *Server) flowVersions(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var out json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, "SELECT v.version,v.graph,v.created_at,(SELECT name FROM users u WHERE u.id=v.user_id) AS by FROM flow_versions v WHERE v.flow_id=$1 ORDER BY v.version DESC LIMIT 30", n)
		return
	})
	return out, err
}

// simIO plays a flow without a phone. Keys and answers come from the request.
type simIO struct {
	s      *Server
	id     *Ident
	keys   []string
	open   bool
	known  bool
	port   string // result of queue, extension and dial steps
	Steps  []M    `json:"steps"`
	waited bool
}

var errSimEnd = errors.New("end")

func (x *simIO) add(kind, text string) { x.Steps = append(x.Steps, M{"kind": kind, "text": text}) }
func (x *simIO) Play(_ context.Context, p flow.Prompt, keys string) (string, error) {
	t := p.Text
	if p.Audio != 0 {
		t = strings.TrimSpace("[recording] " + t)
	}
	x.add("say", t)
	return "", nil
}
func (x *simIO) Digits(_ context.Context, max int, _ time.Duration) (string, error) {
	if len(x.keys) == 0 {
		x.waited = true
		return "", errSimEnd // the screen asks for the next key and runs again
	}
	k := x.keys[0]
	x.keys = x.keys[1:]
	if k == "timeout" {
		x.add("key", "nothing")
		return "", nil
	}
	x.add("key", k)
	if len(k) > max {
		k = k[:max]
	}
	return k, nil
}
func (x *simIO) Open(context.Context, int64) (bool, error) { return x.open, nil }
func (x *simIO) Queue(_ context.Context, q int64, _ int) (string, error) {
	return x.result("timeout")
}
func (x *simIO) result(fail string) (string, error) {
	if x.port == "fail" {
		return fail, nil
	}
	return "after", nil
}
func (x *simIO) Extension(context.Context, int64) (string, error)     { return x.result("no_answer") }
func (x *simIO) Group(context.Context, int64) (string, error)         { return x.result("no_answer") }
func (x *simIO) Dial(context.Context, string, string) (string, error) { return x.result("no_answer") }
func (x *simIO) AI(context.Context, int64) (string, error) {
	x.add("ai", "The AI talks with the caller. Try it under Phone agents.")
	if x.port == "fail" {
		return "person", nil
	}
	return "done", nil
}
func (x *simIO) Person(context.Context, int64) error                 { return errSimEnd }
func (x *simIO) Voicemail(context.Context, int64, flow.Prompt) error { return nil }
func (x *simIO) HTTP(ctx context.Context, m, u string, h []flow.Header, b string) (int, []byte, error) {
	if m != "GET" { // a test must not change anything in other systems
		return 200, []byte("{}"), nil
	}
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	return x.s.Out.Do(ctx, m, u, h, b)
}
func (x *simIO) Contact(_ context.Context, _ bool, v map[string]string) (bool, error) {
	if x.known {
		v["name"], v["email"], v["stage"] = "Sample Customer", "sample@example.com", "customer"
	}
	return x.known, nil
}
func (x *simIO) Tag(context.Context, string) error                   { return nil }
func (x *simIO) Ticket(context.Context, string, string, int64) error { return nil }
func (x *simIO) WhatsApp(context.Context, int64, []string) error     { return nil }
func (x *simIO) Order(context.Context, string) error                 { return nil }
func (x *simIO) Wait(context.Context, time.Duration) error           { return nil }
func (x *simIO) Hangup(context.Context) error                        { return errSimEnd }
func (x *simIO) Trace(id, typ, port, note string) {
	x.Steps = append(x.Steps, M{"kind": "step", "node": id, "type": typ, "port": port, "text": note})
}
func (x *simIO) LoadFlow(ctx context.Context, id int64) (*flow.Graph, error) {
	var raw json.RawMessage
	err := x.s.DB.Tenant(ctx, x.id.Company, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT coalesce(published,draft) FROM flows WHERE id=$1", id).Scan(&raw)
	})
	var g flow.Graph
	if err == nil {
		err = json.Unmarshal(raw, &g)
	}
	return &g, err
}

func (s *Server) flowSimulate(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Graph  flow.Graph        `json:"graph"`
		Keys   []string          `json:"keys"`
		Open   bool              `json:"open"`
		Known  bool              `json:"known"`
		Result string            `json:"result"`
		Vars   map[string]string `json:"vars"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if ps := in.Graph.Check(); len(ps) > 0 {
		return M{"problems": ps, "steps": []M{}}, nil
	}
	vars := map[string]string{"caller": "923001234567", "phone": "923001234567", "dialed": "922135550100", "call_id": "0"}
	for k, v := range in.Vars {
		vars[k] = v
	}
	io := &simIO{s: s, id: id, keys: in.Keys, open: in.Open, known: in.Known, port: in.Result, Steps: []M{}}
	ctx, stop := context.WithTimeout(r.Context(), 25*time.Second)
	defer stop()
	err := flow.Run(ctx, &in.Graph, io, vars)
	msg := ""
	if err != nil && !errors.Is(err, errSimEnd) {
		msg = err.Error()
	}
	return M{"steps": io.Steps, "vars": vars, "waiting": io.waited, "error": msg, "problems": []any{}}, nil
}

// CompanySettings
func (s *Server) settingsSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Name, Timezone string
		CountryCode    string         `json:"country_code"`
		Settings       map[string]any `json:"settings"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, badField("name", "Name is required.")
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil || in.Timezone == "" {
		return nil, badField("timezone", "Use a time zone such as Asia/Karachi.")
	}
	if c, ok := in.Settings["currency"].(string); ok && c != "" && !regexp.MustCompile("^[A-Z]{3}$").MatchString(c) {
		return nil, badField("currency", "Use the three letters of the currency, such as PKR.")
	}
	st, _ := json.Marshal(in.Settings)
	if in.Settings == nil {
		st = []byte("{}")
	}
	if len(st) > 20000 {
		return nil, bad("The settings are too large.")
	}
	_, err := s.DB.Sys.Exec(r.Context(), "UPDATE companies SET name=$2,timezone=$3,country_code=$4,settings=settings||$5 WHERE id=$1", id.Company, in.Name, in.Timezone, digitsOnly.ReplaceAllString(in.CountryCode, ""), st)
	if err == nil {
		s.audit(r, id, "changed", "settings", id.Company, nil)
		s.changed("companies", id.Company)
	}
	return nil, err
}
