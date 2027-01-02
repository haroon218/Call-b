package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

type fake struct {
	keys  []string
	open  bool
	path  []string
	plays int
	flows map[int64]*Graph
	load  Load
}

func (f *fake) Play(context.Context, Prompt, string) (string, error) { f.plays++; return "", nil }
func (f *fake) Digits(context.Context, int, time.Duration) (string, error) {
	if len(f.keys) == 0 {
		return "", nil
	}
	k := f.keys[0]
	f.keys = f.keys[1:]
	return k, nil
}
func (f *fake) Open(context.Context, int64) (bool, error)         { return f.open, nil }
func (f *fake) Queue(context.Context, int64, int) (string, error) { return "timeout", nil }
func (f *fake) Extension(context.Context, int64) (string, error)  { return "no_answer", nil }
func (f *fake) Group(context.Context, int64) (string, error)      { return "no_answer", nil }
func (f *fake) AI(context.Context, int64) (string, error)         { return "person", nil }
func (f *fake) Person(_ context.Context, id int64) error {
	f.path = append(f.path, fmt.Sprint("person of ", id))
	return nil
}
func (f *fake) Dial(context.Context, string, string) (string, error) { return "after", nil }
func (f *fake) Fax(context.Context, int64) error                     { return nil }
func (f *fake) Voicemail(context.Context, int64, Prompt) error       { return nil }
func (f *fake) HTTP(context.Context, string, string, []Header, string) (int, []byte, error) {
	return 200, []byte(`{"customer":{"tier":"gold","orders":[{"id":77}]}}`), nil
}
func (f *fake) Contact(context.Context, bool, map[string]string) (bool, error) { return true, nil }
func (f *fake) Tag(context.Context, string) error                              { return nil }
func (f *fake) Ticket(context.Context, string, string, int64) error            { return nil }
func (f *fake) SMS(context.Context, string, string) error                      { return errors.New("off") }
func (f *fake) WhatsApp(context.Context, int64, []string) error                { return errors.New("off") }
func (f *fake) Order(context.Context, string) error                            { return nil }
func (f *fake) LoadFlow(_ context.Context, id int64) (*Graph, error)           { return f.flows[id], nil }
func (f *fake) Wait(context.Context, time.Duration) error                      { return nil }
func (f *fake) Hangup(context.Context) error                                   { return errors.New("hangup") }
func (f *fake) Trace(id, _, port, _ string)                                    { f.path = append(f.path, id+":"+port) }

func (f *fake) Enter(*Node) {}
func (f *fake) take() string {
	if len(f.keys) == 0 {
		return ""
	}
	k := f.keys[0]
	f.keys = f.keys[1:]
	return k
}
func (f *fake) Listen(context.Context, Prompt, time.Duration) (string, bool, error) {
	k := f.take()
	return k, len(k) == 1, nil
}
func (f *fake) Choose(_ context.Context, _, said string, os []Option) (int, error) {
	f.path = append(f.path, "AI:"+said)
	return len(os) - 1, nil
}
func (f *fake) Rate(_ context.Context, v, of int) error {
	f.path = append(f.path, fmt.Sprint("rated ", v, "/", of))
	return nil
}
func (f *fake) DialIn(_ context.Context, n string) (string, error) {
	return map[bool]string{true: "after", false: "unknown"}[n == "101"], nil
}
func (f *fake) Owner(context.Context, string, int) (string, string, error) { return "nobody", "", nil }
func (f *fake) Load(context.Context, int64) (Load, error)                  { return f.load, nil }
func (f *fake) Callback(_ context.Context, b Callback) error {
	f.path = append(f.path, "call "+b.Number)
	return nil
}
func (f *fake) FindOrder(context.Context, string, bool) (map[string]string, error) { return nil, nil }
func (f *fake) SaveContact(_ context.Context, l []Save) error {
	f.path = append(f.path, fmt.Sprint("save ", l))
	return nil
}
func (f *fake) PayLink(_ context.Context, a float64, c, _ string, _ int) (string, error) {
	return fmt.Sprint("pay/", a, c), nil
}
func (f *fake) Workflow(context.Context, int64, map[string]string, time.Duration) (map[string]string, error) {
	return map[string]string{"tier": "gold"}, nil
}
func (f *fake) Do(context.Context, json.RawMessage, map[string]string) error {
	return errors.New("no contact")
}

func graph(t *testing.T, s string) *Graph {
	g := &Graph{}
	if err := json.Unmarshal([]byte(s), g); err != nil {
		t.Fatal(err)
	}
	return g
}

const menu = `{"nodes":[{"id":"s","type":"start"},{"id":"m","type":"menu","data":{"text":"Hi","tries":2,"options":[{"key":"1","label":"a"},{"key":"2","label":"b"}]}},
	{"id":"w","type":"http","data":{"method":"GET","url":"https://x.test/{{phone}}","save":[{"var":"tier","path":"customer.tier"},{"var":"order","path":"customer.orders.0.id"}]}},
	{"id":"c","type":"condition","data":{"var":"tier","op":"eq","value":"GOLD"}},{"id":"q","type":"queue","data":{"queue_id":4}},{"id":"h","type":"hangup"}],
	"edges":[{"from":"s","port":"next","to":"m"},{"from":"m","port":"key:1","to":"w"},{"from":"m","port":"key:2","to":"h"},{"from":"m","port":"none","to":"h"},{"from":"w","port":"ok","to":"c"},{"from":"w","port":"error","to":"h"},{"from":"c","port":"yes","to":"q"},{"from":"c","port":"no","to":"h"},{"from":"q","port":"timeout","to":"h"}]}`

func TestRun(t *testing.T) {
	g := graph(t, menu)
	if ps := g.Check(); len(ps) > 0 {
		t.Fatalf("valid flow has problems: %+v", ps)
	}
	f, vars := &fake{keys: []string{"7", "1"}}, map[string]string{"phone": "92300"}
	Run(context.Background(), g, f, vars)
	if want := []string{"s:next", "m:key:1", "w:ok", "c:yes", "q:timeout", "h:"}; !slices.Equal(f.path, want) {
		t.Errorf("path %v, want %v", f.path, want)
	}
	if vars["order"] != "77" {
		t.Errorf("value from the web request: %q", vars["order"])
	}
	f = &fake{}
	Run(context.Background(), g, f, map[string]string{})
	if !slices.Contains(f.path, "m:none") {
		t.Errorf("no key pressed: %v", f.path)
	}
}

func TestLoopStops(t *testing.T) {
	g := graph(t, `{"nodes":[{"id":"s","type":"start"},{"id":"a","type":"set","data":{"var":"x","value":"1"}},{"id":"b","type":"set","data":{"var":"x","value":"2"}}],"edges":[{"from":"s","port":"next","to":"a"},{"from":"a","port":"next","to":"b"},{"from":"b","port":"next","to":"a"}]}`)
	if err := Run(context.Background(), g, &fake{}, map[string]string{}); !errors.Is(err, ErrLoop) {
		t.Errorf("got %v", err)
	}
	self := graph(t, `{"nodes":[{"id":"s","type":"start"},{"id":"g","type":"goto","data":{"flow_id":1}}],"edges":[{"from":"s","port":"next","to":"g"}]}`)
	if err := Run(context.Background(), self, &fake{flows: map[int64]*Graph{1: self}}, map[string]string{}); !errors.Is(err, ErrLoop) {
		t.Errorf("a flow that calls itself: got %v", err)
	}
}

func TestCheckFinds(t *testing.T) {
	for name, s := range map[string]string{
		"no start":     `{"nodes":[{"id":"h","type":"hangup"}]}`,
		"unknown type": `{"nodes":[{"id":"s","type":"start"},{"id":"z","type":"zap"}],"edges":[{"from":"s","port":"next","to":"z"}]}`,
		"empty menu":   `{"nodes":[{"id":"s","type":"start"},{"id":"m","type":"menu","data":{"text":"x"}}],"edges":[{"from":"s","port":"next","to":"m"}]}`,
		"lost line":    `{"nodes":[{"id":"s","type":"start"}],"edges":[{"from":"s","port":"next","to":"gone"}]}`,
		"no agent":     `{"nodes":[{"id":"s","type":"start"},{"id":"a","type":"ai"}],"edges":[{"from":"s","port":"next","to":"a"}]}`,
		"no queue":     `{"nodes":[{"id":"s","type":"start"},{"id":"q","type":"queue"}],"edges":[{"from":"s","port":"next","to":"q"}]}`,
	} {
		if len(graph(t, s).Check()) == 0 {
			t.Errorf("%s was not found", name)
		}
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, op, b string
		want     bool
	}{{"10", "gt", "9", true}, {"abc", "contains", "B", true}, {"", "empty", "", true}, {"x", "set", "", true}, {"5.0", "eq", "5", true}, {"a", "ne", "b", true}, {"92300", "starts", "92", true}, {"a", "bogus", "a", false}} {
		if Compare(c.a, c.op, c.b) != c.want {
			t.Errorf("%q %s %q", c.a, c.op, c.b)
		}
	}
}

// one runs a single step and says how it ended.
func one(t *testing.T, f *fake, vars map[string]string, typ, data string) string {
	t.Helper()
	g := graph(t, `{"nodes":[{"id":"s","type":"start"},{"id":"x","type":"`+typ+`","data":`+data+`}],"edges":[{"from":"s","port":"next","to":"x"}]}`)
	f.path = nil
	if err := Run(context.Background(), g, f, vars); err != nil {
		t.Fatalf("%s: %v", typ, err)
	}
	return f.path[len(f.path)-1]
}

func TestSteps(t *testing.T) {
	v := map[string]string{"phone": "923001", "pin": "2468", "n": "4"}
	ans := `{"text":"What do you need?","var":"need","tries":2,"options":[{"key":"1","label":"Sales","say":"buy, new order"},{"key":"2","label":"Support","say":"broken, repair"}]}`
	for _, c := range []struct {
		keys            []string
		typ, data, want string
	}{
		{[]string{"I want to BUY a sofa."}, "listen", ans, "x:key:1"},
		{[]string{"2"}, "listen", ans, "x:key:2"},
		{[]string{"something else"}, "listen", ans, "x:key:2"}, // the AI chooses
		{nil, "listen", ans, "x:none"},
		{[]string{"9"}, "listen", ans, "x:other"},
		{[]string{"Blue Street 5"}, "listen", `{"text":"Address?","var":"address"}`, "x:ok"},
		{[]string{"1111", "2468"}, "code", `{"text":"PIN","value":"{{pin}}"}`, "x:ok"},
		{[]string{"1", "2", "3", "2468"}, "code", `{"text":"PIN","value":"{{pin}}"}`, "x:wrong"},
		{[]string{"2468"}, "code", `{"text":"PIN","value":"{{nothing}}"}`, "x:wrong"},
		{[]string{"4"}, "rating", `{"text":"Rate"}`, "x:good"},
		{[]string{"3"}, "rating", `{"text":"Rate"}`, "x:bad"},
		{[]string{"9", "0"}, "rating", `{"text":"Rate"}`, "x:none"},
		{[]string{"999", "101"}, "directory", `{"text":"Extension"}`, "x:after"},
		{[]string{"999"}, "directory", `{"text":"Extension"}`, "x:none"},
		{nil, "callback", `{"queue_id":1}`, "x:next"},
		{nil, "callback", `{"queue_id":1,"number":"{{nothing}}"}`, "x:error"},
		{nil, "find_order", `{}`, "x:none"},
		{nil, "pay", `{"amount":"{{n}}","currency":"PKR"}`, "x:next"},
		{nil, "crm", `{"action":{"type":"add_tag"}}`, "x:error"},
		{nil, "condition", `{"var":"n","op":"gt","value":"3","more":[{"var":"pin","op":"eq","value":"1"}]}`, "x:no"},
		{nil, "condition", `{"var":"n","op":"gt","value":"3","any":true,"more":[{"var":"pin","op":"eq","value":"1"}]}`, "x:yes"},
	} {
		if got := one(t, &fake{keys: c.keys}, v, c.typ, c.data); got != c.want {
			t.Errorf("%s %v %s: %s, want %s", c.typ, c.keys, c.data, got, c.want)
		}
	}
	if v["pay_link"] != "pay/4PKR" || v["address"] != "Blue Street 5" {
		t.Errorf("values: %v", v)
	}
	for l, want := range map[Load]string{{}: "nobody", {In: 2, Free: 1}: "free", {In: 2, Waiting: 1, Seconds: 90}: "wait", {In: 2, Waiting: 9, Seconds: 301}: "long"} {
		if got := one(t, &fake{load: l}, v, "load", `{"queue_id":1,"minutes":5}`); got != "x:"+want {
			t.Errorf("%+v: %s, want %s", l, got, want)
		}
	}
	for _, c := range [][3]string{{"add", "3", "7"}, {"multiply", "{{n}}", "49"}, {"digits", "+92 (300) 1", "923001"}, {"length", "سلام", "4"}, {"", "x", "x"}} {
		if one(t, &fake{}, v, "set", `{"var":"n","op":"`+c[0]+`","value":"`+c[1]+`"}`); v["n"] != c[2] {
			t.Errorf("%s %s: %q, want %q", c[0], c[1], v["n"], c[2])
		}
		if c[0] == "multiply" {
			v["n"] = "4"
		}
		if c[0] == "add" {
			v["n"] = "7"
		}
	}
}

func TestLeaving(t *testing.T) {
	g := graph(t, `{"nodes":[{"id":"s","type":"start"},{"id":"q","type":"queue","data":{"queue_id":1}},{"id":"r","type":"repeat","data":{"tries":2}},{"id":"c","type":"callback","data":{"queue_id":1}},{"id":"y","type":"say","data":{"text":"never"}}],
		"edges":[{"from":"s","port":"next","to":"r"},{"from":"r","port":"again","to":"q"},{"from":"q","port":"timeout","to":"r"},{"from":"s","port":"left","to":"c"},{"from":"c","port":"next","to":"y"}]}`)
	f, v := &fake{}, map[string]string{"phone": "923001"}
	if err := Run(context.Background(), g, f, v); err != nil {
		t.Fatal(err)
	}
	if want := []string{"s:next", "r:again", "q:timeout", "r:again", "q:timeout", "r:done"}; !slices.Equal(f.path, want) {
		t.Errorf("rounds: %v", f.path)
	}
	f.path = nil
	After(context.Background(), g, f, v)
	if want := []string{"call 923001", "c:next"}; !slices.Equal(f.path, want) || f.plays != 0 {
		t.Errorf("after the caller left: %v, %d plays", f.path, f.plays)
	}
}

func TestSecretsAndForms(t *testing.T) {
	v := map[string]string{"_lang": "ur", "total": "1250.00", "order": "1042", "day": "2026-01-05", "name": "Rabia Sheikh"}
	one(t, &fake{keys: []string{"4417"}}, v, "input", `{"var":"card","secret":true}`)
	if s := Shown(v); s["card"] != "" || s["_lang"] != "" || s["order"] != "1042" {
		t.Errorf("shown: %v", s)
	}
	if got := masked("card = 4417", v); got != "card = ••••" {
		t.Error(got)
	}
	if got, want := Fill("{{name|first}} {{ order | digits }} {{total|money}} {{day|date}} {{none}}", v), "Rabia 1 0 4 2 1250 Monday, 5 January "; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
