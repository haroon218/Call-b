// Package flow runs the call flows that are drawn on the canvas.
package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}
type Node struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Name string          `json:"name,omitempty"`
	X    float64         `json:"x"`
	Y    float64         `json:"y"`
	Data json.RawMessage `json:"data,omitempty"`
}
type Edge struct {
	From string `json:"from"`
	Port string `json:"port"`
	To   string `json:"to"`
}

// Prompt is something the caller hears: a recording, or text to speak.
type Prompt struct {
	Text  string `json:"text,omitempty"`
	Lang  string `json:"lang,omitempty"`
	Audio int64  `json:"audio_id,omitempty"`
}

func (p Prompt) Empty() bool { return p.Audio == 0 && strings.TrimSpace(p.Text) == "" }

type Option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Say   string `json:"say,omitempty"`
}
type Header struct{ Name, Value string }
type Save struct {
	Var  string `json:"var"`
	Path string `json:"path"`
}

// Data is the union of all node settings.
type Data struct {
	Prompt
	Timeout    int      `json:"timeout"`
	Tries      int      `json:"tries"`
	Options    []Option `json:"options"`
	Var        string   `json:"var"`
	Max        int      `json:"max_digits"`
	Op         string   `json:"op"`
	Value      string   `json:"value"`
	Cases      []string `json:"cases"`
	Schedule   int64    `json:"schedule_id"`
	Queue      int64    `json:"queue_id"`
	Priority   int      `json:"priority"`
	Extension  int64    `json:"extension_id"`
	Group      int64    `json:"group_id"`
	Number     string   `json:"number"`
	CallerID   string   `json:"caller_id"`
	Method     string   `json:"method"`
	URL        string   `json:"url"`
	Headers    []Header `json:"headers"`
	Body       string   `json:"body"`
	Save       []Save   `json:"save"`
	Create     bool     `json:"create"`
	Tag        string   `json:"tag"`
	Subject    string   `json:"subject"`
	Template   int64    `json:"template_id"`
	Vars       []string `json:"vars"`
	Percent    int      `json:"percent"`
	Status     string   `json:"status"`
	Flow       int64    `json:"flow_id"`
	Agent      int64    `json:"agent_id"`
	Seconds    int      `json:"seconds"`
	TicketKind int64    `json:"ticket_kind_id"`
}

// IO is what a flow can do to a call. The engine implements it for real calls, the simulator for tests.
type IO interface {
	// Play plays a prompt. With keys set, the first of those keys stops it and is returned.
	Play(ctx context.Context, p Prompt, keys string) (string, error)
	// Digits waits for up to max keys. "#" ends early.
	Digits(ctx context.Context, max int, timeout time.Duration) (string, error)
	Open(ctx context.Context, schedule int64) (bool, error)
	Queue(ctx context.Context, queue int64, priority int) (port string, err error)
	Extension(ctx context.Context, ext int64) (port string, err error)
	Group(ctx context.Context, group int64) (port string, err error)
	// AI lets an agent of the AI talk to the caller: done, person or fail. Person goes where that agent sends callers.
	AI(ctx context.Context, agent int64) (port string, err error)
	Person(ctx context.Context, agent int64) error
	Dial(ctx context.Context, number, callerID string) (port string, err error)
	Voicemail(ctx context.Context, ext int64, p Prompt) error
	HTTP(ctx context.Context, method, url string, headers []Header, body string) (status int, reply []byte, err error)
	Contact(ctx context.Context, create bool, vars map[string]string) (known bool, err error)
	Tag(ctx context.Context, tag string) error
	Ticket(ctx context.Context, subject, body string, kind int64) error
	WhatsApp(ctx context.Context, template int64, vars []string) error
	Order(ctx context.Context, status string) error
	LoadFlow(ctx context.Context, id int64) (*Graph, error)
	Wait(ctx context.Context, d time.Duration) error
	Hangup(ctx context.Context) error
	Trace(nodeID, nodeType, port, note string)
}

// Spec describes a node type for the canvas.
type Spec struct {
	Type  string   `json:"type"`
	Label string   `json:"label"`
	Group string   `json:"group"`
	Hint  string   `json:"hint"`
	Ports []string `json:"ports"` // "*" = made from the node's options
}

var Specs = []Spec{
	{"start", "Call arrives", "Start", "Every call begins here.", []string{"next"}},
	{"say", "Say or play", "Talk", "Speak text or play a recording.", []string{"next"}},
	{"menu", "Key menu", "Talk", "Ask the caller to press a key.", []string{"*", "none"}},
	{"input", "Ask for digits", "Talk", "Collect an order or account number.", []string{"ok", "none"}},
	{"voicemail", "Voicemail", "Talk", "Record a message.", []string{"next"}},
	{"queue", "Queue", "Connect", "Wait for the next free agent.", []string{"after", "timeout", "full"}},
	{"extension", "Extension", "Connect", "Ring one person.", []string{"after", "no_answer"}},
	{"group", "Ring group", "Connect", "Ring several people.", []string{"after", "no_answer"}},
	{"ai", "AI agent", "Connect", "The AI talks with the caller, takes orders and answers questions.", []string{"person", "done", "fail"}},
	{"dial", "Outside number", "Connect", "Forward the call to another number.", []string{"after", "no_answer"}},
	{"hours", "Opening hours", "Decide", "Different paths when open or closed.", []string{"open", "closed"}},
	{"condition", "If", "Decide", "Compare a value.", []string{"yes", "no"}},
	{"switch", "Switch", "Decide", "One path for each value.", []string{"*", "other"}},
	{"split", "Split", "Decide", "Send a share of calls each way.", []string{"a", "b"}},
	{"goto", "Go to flow", "Decide", "Continue in another call flow.", []string{}},
	{"contact", "Find contact", "Data", "Look up the caller in the CRM.", []string{"known", "new"}},
	{"set", "Set value", "Data", "Store a value for later steps.", []string{"next"}},
	{"http", "Web request", "Data", "Call an API and use its answer.", []string{"ok", "error"}},
	{"tag", "Tag contact", "Data", "Add a tag to the caller's contact.", []string{"next"}},
	{"ticket", "Open ticket", "Data", "Create a support ticket.", []string{"next"}},
	{"whatsapp", "Send WhatsApp", "Data", "Send an approved template to the caller.", []string{"next", "error"}},
	{"order", "Order result", "Data", "Confirm or cancel the order of this call.", []string{"next"}},
	{"wait", "Wait", "End", "Pause for some seconds.", []string{"next"}},
	{"hangup", "Hang up", "End", "End the call.", []string{}},
}

func SpecOf(t string) *Spec {
	for i := range Specs {
		if Specs[i].Type == t {
			return &Specs[i]
		}
	}
	return nil
}

func (n *Node) data() (d Data) {
	if len(n.Data) > 0 {
		json.Unmarshal(n.Data, &d)
	}
	return
}

// Ports lists the outputs of a node, including those made from its options.
func (n *Node) Ports() []string {
	s := SpecOf(n.Type)
	if s == nil {
		return nil
	}
	out := []string{}
	d := n.data()
	for _, p := range s.Ports {
		if p != "*" {
			out = append(out, p)
			continue
		}
		if n.Type == "menu" {
			for _, o := range d.Options {
				out = append(out, "key:"+o.Key)
			}
		} else {
			for _, c := range d.Cases {
				out = append(out, "is:"+c)
			}
		}
	}
	return out
}

type Problem struct {
	Node    string `json:"node"`
	Message string `json:"message"`
}

var varRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,40}$`)

// Check finds everything that would stop a flow from working.
func (g *Graph) Check() []Problem {
	out := []Problem{}
	add := func(id, m string) { out = append(out, Problem{id, m}) }
	byID := map[string]*Node{}
	starts := 0
	if len(g.Nodes) > 300 {
		add("", "A flow can have at most 300 steps.")
		return out
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if byID[n.ID] != nil || n.ID == "" {
			add(n.ID, "Two steps have the same ID.")
		}
		byID[n.ID] = n
		if n.Type == "start" {
			starts++
		}
	}
	if starts != 1 {
		add("", "A flow needs exactly one “Call arrives” step.")
	}
	next := map[string]map[string]string{}
	for _, e := range g.Edges {
		if byID[e.From] == nil || byID[e.To] == nil {
			add(e.From, "A line leads to a step that no longer exists.")
			continue
		}
		if next[e.From] == nil {
			next[e.From] = map[string]string{}
		}
		if next[e.From][e.Port] != "" {
			add(e.From, "One output has two lines. Keep one.")
		}
		next[e.From][e.Port] = e.To
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if SpecOf(n.Type) == nil {
			add(n.ID, "Unknown step type "+n.Type+".")
			continue
		}
		d := n.data()
		if n.Type == "start" && next[n.ID]["next"] == "" {
			add(n.ID, "Connect this to the first step.")
		}
		switch n.Type {
		case "say":
			if d.Empty() {
				add(n.ID, "Write what to say or choose a recording.")
			}
		case "menu":
			if d.Empty() {
				add(n.ID, "Write what to say or choose a recording.")
			}
			if len(d.Options) == 0 {
				add(n.ID, "Add at least one key.")
			}
			seen := map[string]bool{}
			for _, o := range d.Options {
				if len(o.Key) != 1 || !strings.Contains("0123456789*#", o.Key) || seen[o.Key] {
					add(n.ID, "Use each key once: 0 to 9, * or #.")
				}
				seen[o.Key] = true
				if next[n.ID]["key:"+o.Key] == "" {
					add(n.ID, "Key "+o.Key+" leads nowhere.")
				}
			}
		case "input", "set":
			if !varRe.MatchString(d.Var) {
				add(n.ID, "Give the value a name with letters, digits and _.")
			}
		case "condition", "switch":
			if d.Var == "" {
				add(n.ID, "Choose the value to compare.")
			}
		case "hours":
			if d.Schedule == 0 {
				add(n.ID, "Choose opening hours.")
			}
		case "queue":
			if d.Queue == 0 {
				add(n.ID, "Choose a queue.")
			}
		case "extension":
			if d.Extension == 0 {
				add(n.ID, "Choose an extension.")
			}
		case "group":
			if d.Group == 0 {
				add(n.ID, "Choose a ring group.")
			}
		case "ai":
			if d.Agent == 0 {
				add(n.ID, "Choose a phone agent.")
			}
		case "dial":
			if d.Number == "" {
				add(n.ID, "Enter the number to call.")
			}
		case "http":
			if !strings.HasPrefix(d.URL, "http://") && !strings.HasPrefix(d.URL, "https://") {
				add(n.ID, "Enter an address that starts with https://")
			}
		case "whatsapp":
			if d.Template == 0 {
				add(n.ID, "Choose a template.")
			}
		case "goto":
			if d.Flow == 0 {
				add(n.ID, "Choose a call flow.")
			}
		}
	}
	return out
}

// Fill replaces {{name}} with values.
func Fill(s string, vars map[string]string) string {
	return fillRe.ReplaceAllStringFunc(s, func(m string) string { return vars[strings.TrimSpace(m[2:len(m)-2])] })
}

var fillRe = regexp.MustCompile(`\{\{\s*[A-Za-z0-9_.]+\s*\}\}`)

var ErrLoop = errors.New("this flow runs in a loop without waiting for the caller")

const maxSteps = 500

// Run walks the graph until it ends. It returns nil at a normal end, or the error of IO (hangup, transfer).
func Run(ctx context.Context, g *Graph, io IO, vars map[string]string) error {
	steps := 0
	return run(ctx, g, io, vars, &steps)
}

func run(ctx context.Context, g *Graph, io IO, vars map[string]string, steps *int) error {
	byID := map[string]*Node{}
	var cur *Node
	for i := range g.Nodes {
		byID[g.Nodes[i].ID] = &g.Nodes[i]
		if g.Nodes[i].Type == "start" {
			cur = &g.Nodes[i]
		}
	}
	for cur != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		if *steps++; *steps > maxSteps {
			return ErrLoop
		}
		if cur.Type == "goto" {
			next, err := io.LoadFlow(ctx, cur.data().Flow)
			io.Trace(cur.ID, cur.Type, "", "")
			if err != nil {
				return err
			}
			return run(ctx, next, io, vars, steps)
		}
		port, note, err := step(ctx, cur, io, vars)
		io.Trace(cur.ID, cur.Type, port, note)
		if err != nil {
			return err
		}
		to := ""
		for _, e := range g.Edges {
			if e.From == cur.ID && e.Port == port {
				to = e.To
				break
			}
		}
		if to == "" && cur.Type == "ai" && port != "done" { // the caller is never left alone
			return io.Person(ctx, cur.data().Agent)
		}
		cur = byID[to]
	}
	return nil
}

func or(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}

func (d Data) prompt(vars map[string]string) Prompt {
	p := d.Prompt
	p.Text = Fill(p.Text, vars)
	return p
}

func step(ctx context.Context, n *Node, io IO, vars map[string]string) (port, note string, err error) {
	d := n.data()
	switch n.Type {
	case "start":
		return "next", "", nil
	case "say":
		_, err = io.Play(ctx, d.prompt(vars), "")
		return "next", d.prompt(vars).Text, err
	case "menu":
		keys := ""
		for _, o := range d.Options {
			keys += o.Key
		}
		for range or(d.Tries, 2) {
			k, err := io.Play(ctx, d.prompt(vars), "0123456789*#")
			if err != nil {
				return "", "", err
			}
			if k == "" {
				if k, err = io.Digits(ctx, 1, time.Duration(or(d.Timeout, 5))*time.Second); err != nil {
					return "", "", err
				}
			}
			if k != "" && strings.Contains(keys, k) {
				vars["last_key"] = k
				return "key:" + k, "pressed " + k, nil
			}
		}
		return "none", "no valid key", nil
	case "input":
		for range or(d.Tries, 2) {
			first := ""
			if !d.prompt(vars).Empty() {
				if first, err = io.Play(ctx, d.prompt(vars), "0123456789"); err != nil {
					return "", "", err
				}
			}
			rest := ""
			if len(first) < or(d.Max, 10) {
				if rest, err = io.Digits(ctx, or(d.Max, 10)-len(first), time.Duration(or(d.Timeout, 5))*time.Second); err != nil {
					return "", "", err
				}
			}
			if v := first + rest; v != "" {
				vars[d.Var] = v
				return "ok", d.Var + " = " + v, nil
			}
		}
		return "none", "nothing entered", nil
	case "voicemail":
		return "next", "", io.Voicemail(ctx, d.Extension, d.prompt(vars))
	case "queue":
		port, err = io.Queue(ctx, d.Queue, d.Priority)
		return port, "", err
	case "extension":
		port, err = io.Extension(ctx, d.Extension)
		return port, "", err
	case "group":
		port, err = io.Group(ctx, d.Group)
		return port, "", err
	case "ai":
		port, err = io.AI(ctx, d.Agent)
		return port, "", err
	case "dial":
		num := Fill(d.Number, vars)
		port, err = io.Dial(ctx, num, d.CallerID)
		return port, num, err
	case "hours":
		open, err := io.Open(ctx, d.Schedule)
		if open {
			return "open", "", err
		}
		return "closed", "", err
	case "condition":
		v := vars[d.Var]
		if Compare(v, d.Op, Fill(d.Value, vars)) {
			return "yes", d.Var + " = " + v, nil
		}
		return "no", d.Var + " = " + v, nil
	case "switch":
		for _, c := range d.Cases {
			if vars[d.Var] == c {
				return "is:" + c, d.Var + " = " + c, nil
			}
		}
		return "other", d.Var + " = " + vars[d.Var], nil
	case "split":
		if rand.IntN(100) < d.Percent {
			return "a", "", nil
		}
		return "b", "", nil
	case "contact":
		known, err := io.Contact(ctx, d.Create, vars)
		if known {
			return "known", vars["name"], err
		}
		return "new", "", err
	case "set":
		vars[d.Var] = Fill(d.Value, vars)
		return "next", d.Var + " = " + vars[d.Var], nil
	case "http":
		hs := make([]Header, len(d.Headers))
		for i, h := range d.Headers {
			hs[i] = Header{h.Name, Fill(h.Value, vars)}
		}
		m := d.Method
		if m == "" {
			m = "GET"
		}
		code, reply, err := io.HTTP(ctx, m, Fill(d.URL, vars), hs, fillJSON(d.Body, vars))
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		vars["http_status"] = strconv.Itoa(code)
		if err != nil || code < 200 || code > 299 {
			if err != nil {
				return "error", err.Error(), nil
			}
			return "error", fmt.Sprintf("status %d", code), nil
		}
		var doc any
		json.Unmarshal(reply, &doc)
		for _, s := range d.Save {
			if varRe.MatchString(s.Var) {
				vars[s.Var] = Pick(doc, s.Path)
			}
		}
		return "ok", fmt.Sprintf("status %d", code), nil
	case "tag":
		return "next", d.Tag, io.Tag(ctx, Fill(d.Tag, vars))
	case "ticket":
		return "next", d.Subject, io.Ticket(ctx, Fill(d.Subject, vars), Fill(d.Body, vars), d.TicketKind)
	case "whatsapp":
		vs := make([]string, len(d.Vars))
		for i, v := range d.Vars {
			vs[i] = Fill(v, vars)
		}
		if err := io.WhatsApp(ctx, d.Template, vs); err != nil {
			return "error", err.Error(), nil
		}
		return "next", "", nil
	case "order":
		return "next", d.Status, io.Order(ctx, d.Status)
	case "wait":
		return "next", "", io.Wait(ctx, time.Duration(min(or(d.Seconds, 1), 120))*time.Second)
	case "hangup":
		return "", "", io.Hangup(ctx)
	}
	return "", "", errors.New("unknown step " + n.Type)
}

// fillJSON fills values into a JSON body so that quotes in a value cannot break it.
func fillJSON(s string, vars map[string]string) string {
	if t := strings.TrimSpace(s); !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
		return Fill(s, vars)
	}
	safe := map[string]string{}
	for k, v := range vars {
		b, _ := json.Marshal(v)
		safe[k] = string(b[1 : len(b)-1])
	}
	return Fill(s, safe)
}

// Compare compares as numbers when both sides are numbers.
func Compare(a, op, b string) bool {
	x, e1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	y, e2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	num := e1 == nil && e2 == nil
	switch op {
	case "", "eq":
		return num && x == y || strings.EqualFold(a, b)
	case "ne":
		return !Compare(a, "eq", b)
	case "gt":
		return num && x > y || !num && a > b
	case "lt":
		return num && x < y || !num && a < b
	case "contains":
		return strings.Contains(strings.ToLower(a), strings.ToLower(b))
	case "starts":
		return strings.HasPrefix(strings.ToLower(a), strings.ToLower(b))
	case "empty":
		return a == ""
	case "set":
		return a != ""
	}
	return false
}

// Pick reads "customer.orders.0.id" from a JSON document.
func Pick(doc any, path string) string {
	for _, k := range strings.Split(path, ".") {
		if k == "" {
			continue
		}
		switch x := doc.(type) {
		case map[string]any:
			doc = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if i < 0 { // -1 is the last one
				i += len(x)
			}
			if err != nil || i < 0 || i >= len(x) {
				return ""
			}
			doc = x[i]
		default:
			return ""
		}
	}
	switch x := doc.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, _ := json.Marshal(doc)
	return string(b)
}
