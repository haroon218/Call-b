package api

import (
	"strings"
	"testing"
	"time"
)

func TestReckon(t *testing.T) {
	for in, want := range map[string]float64{"2+3*4": 14, "(2+3)*4": 20, "-5 + 2": -3, "10/4": 2.5, "round(10/3, 2)": 3.33, "max(1,7,3)-min(4;2)": 5, "17 % 5": 2, "1499.50*2": 2999} {
		if got, err := reckon(in, false); err != nil || got != want {
			t.Errorf("%s = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "2+", "1/0", "(1", "abs(3)", "2 3", "1;drop", strings.Repeat("(", 200) + "1"} {
		if got, err := reckon(in, false); err == nil {
			t.Errorf("%s = %v", in, got)
		}
	}
	if _, err := reckon("( - ) * 2", true); err != nil { // values are not there yet
		t.Error(err)
	}
}

func TestDayIn(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC) // a Wednesday
	for in, want := range map[string]string{"today": "2026-12-30", "Tomorrow!": "2026-12-31", "on Friday": "2027-01-01", "wednesday": "2027-01-06", "5 march": "2027-03-05", "March 5th, 2027": "2027-03-05", "5.3.2027": "2027-03-05", "31/12": "2026-12-31", "2027-02-01": "2027-02-01", "mañana": "2026-12-31", "some day": "", "99.99.2026": ""} {
		if got := dayIn(in, now); got != want {
			t.Errorf("%q = %q, not %q", in, got, want)
		}
	}
}

func TestPickWay(t *testing.T) {
	x := &step{Ways: []autoWay{{ID: "a", Label: "Yes, confirm", Words: []string{"yes", "ok", "haan"}}, {ID: "b", Label: "No, cancel", Words: []string{"no"}}, {ID: "c", Label: "Talk to us"}}}
	for in, want := range map[string]string{"yes, confirm": "a", "YES.": "a", "2": "b", "3": "c", "4": "", "ok do it": "a", "yes and no": "", "I want to talk to us please": "c", "nobody": "", "": ""} {
		got := ""
		if w := x.pickWay(in); w != nil {
			got = w.ID
		}
		if got != want {
			t.Errorf("%q = %q, not %q", in, got, want)
		}
	}
}

func TestCanvasWays(t *testing.T) {
	g := &autoGraph{Nodes: []autoNode{{ID: "start", Type: "start"}, {ID: "loop", Type: "each", Data: step{List: "items"}}, {ID: "tag", Type: "add_tag"}, {ID: "end", Type: "stop"}, {ID: "q", Type: "if"}},
		Edges: []autoEdge{{"start", "ok", "loop"}, {"loop", "item", "q"}, {"q", "yes", "tag"}, {"loop", "ok", "end"}}}
	r := &autoRun{Prog: g.compile(), Vars: map[string]string{"items": `["a","b"]`}}
	r.PC = r.way(r.Prog[0], "")
	seen := []string{}
	for n := 0; r.PC >= 0 && r.PC < len(r.Prog) && n < 50; n++ {
		o := r.Prog[r.PC]
		port := "ok"
		switch o.Step.Type {
		case "each":
			p, err := r.eachStep(o, r.Vars, func(string) {})
			if err != nil {
				t.Fatal(err)
			}
			port = p
		case "if":
			if port = "no"; r.Vars["item.value"] == "a" { // the other way has no line: the next item is on
				port = "yes"
			}
		case "stop":
			port = "-"
		}
		seen = append(seen, o.Path+":"+port)
		r.PC = r.way(o, port)
	}
	if got := strings.Join(seen, " "); got != "loop:item q:yes tag:ok loop:item q:no loop:ok end:-" {
		t.Error(got)
	}
	if r.Vars["_loops"] != "" {
		t.Error("the loop is still open")
	}
}

// Every step has ways out that the page knows, and every one of them can be connected.
func TestEveryStepHasWays(t *testing.T) {
	for _, n := range append(append([]string{}, stepTypes...), canvasSteps...) {
		x := step{action: action{Type: n}, Ways: []autoWay{{ID: "1"}}, OnError: "way"}
		if l := x.ports(); len(l) == 0 && n != "stop" {
			t.Errorf("%s has no way out", n)
		}
	}
}
