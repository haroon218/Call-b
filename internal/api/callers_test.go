package api

import (
	"testing"

	"github.com/haroon218/call-b/internal/pbx"
)

func TestTiredNumbers(t *testing.T) {
	c := &callerRules{MinCalls: 50, Low: 10, Fall: 40, Short: 50}
	for _, x := range []struct {
		name string
		n    callerCount
		want string
	}{
		{"too few calls", callerCount{Calls: 49}, ""},
		{"nobody answers", callerCount{Calls: 50, People: 4}, "low"},
		{"just enough", callerCount{Calls: 50, People: 5}, ""},
		{"much worse than before", callerCount{Calls: 100, People: 20, BeforeCalls: 100, BeforePeople: 40}, "fall"},
		{"a little worse", callerCount{Calls: 100, People: 25, BeforeCalls: 100, BeforePeople: 40}, ""},
		{"before says nothing yet", callerCount{Calls: 100, People: 20, BeforeCalls: 20, BeforePeople: 20}, ""},
		{"hang up at once", callerCount{Calls: 100, People: 40, Short: 20}, "short"},
		{"too few to say that they hang up", callerCount{Calls: 100, People: 19, Short: 19}, ""},
	} {
		if got := c.tired(&x.n); got != x.want {
			t.Errorf("%s: got %q, want %q", x.name, got, x.want)
		}
	}
	if (&callerRules{MinCalls: 10}).tired(&callerCount{Calls: 100}) != "" {
		t.Error("a rule of 0 does not count")
	}
	for _, x := range [][4]int{{0, 30, 200, 30}, {1, 30, 200, 60}, {6, 30, 200, 200}, {13, 30, 0, 420}, {14, 30, 0, 0}, {20, 30, 200, 200}, {-1, 30, 200, 200}, {0, 300, 200, 200}} {
		if got := pbx.WarmLimit(x[0], x[1], x[2]); got != x[3] {
			t.Errorf("day %d: got %d, want %d", x[0], got, x[3])
		}
	}
}
