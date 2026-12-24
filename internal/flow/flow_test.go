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
func (f *fake) Voicemail(context.Context, int64, Prompt) error       { return nil }
func (f *fake) HTTP(context.Context, string, string, []Header, string) (int, []byte, error) {
	return 200, []byte(`{"customer":{"tier":"gold","orders":[{"id":77}]}}`), nil
}
func (f *fake) Contact(context.Context, bool, map[string]string) (bool, error) { return true, nil }
func (f *fake) Tag(context.Context, string) error                              { return nil }
func (f *fake) Ticket(context.Context, string, string, int64) error            { return nil }
func (f *fake) WhatsApp(context.Context, int64, []string) error                { return errors.New("off") }
func (f *fake) Order(context.Context, string) error                            { return nil }
func (f *fake) LoadFlow(_ context.Context, id int64) (*Graph, error)           { return f.flows[id], nil }
func (f *fake) Wait(context.Context, time.Duration) error                      { return nil }
func (f *fake) Hangup(context.Context) error                                   { return errors.New("hangup") }
func (f *fake) Trace(id, _, port, _ string)                                    { f.path = append(f.path, id+":"+port) }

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
