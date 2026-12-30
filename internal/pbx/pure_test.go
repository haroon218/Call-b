package pbx

import (
	"testing"
	"time"
)

func TestPace(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Pacing
		want int
	}{
		{"progressive: one call per free agent", Pacing{Mode: "progressive", Free: 3, Max: 10}, 3},
		{"progressive counts calls that still ring", Pacing{Mode: "progressive", Free: 3, Ringing: 2, Live: 2, Max: 10}, 1},
		{"nobody free, nothing dialed", Pacing{Mode: "progressive", Max: 10}, 0},
		{"power multiplies", Pacing{Mode: "power", Free: 4, Ratio: 2.5, Max: 50}, 10},
		{"never above the limit", Pacing{Mode: "power", Free: 4, Ratio: 5, Max: 6, Live: 2}, 4},
		{"predictive starts careful", Pacing{Mode: "predictive", Free: 4, Ratio: 3, Max: 50, Cap: 3}, 4},
		{"predictive: half answer, so dial double", Pacing{Mode: "predictive", Free: 4, Ratio: 3, AnswerRate: .5, Max: 50, Cap: 3}, 8},
		{"predictive slows down near the abandon limit", Pacing{Mode: "predictive", Free: 4, Ratio: 3, AnswerRate: .5, Abandoned: 1.5, Max: 50, Cap: 3}, 6},
		{"predictive at the limit is progressive", Pacing{Mode: "predictive", Free: 4, Ratio: 3, AnswerRate: .2, Abandoned: 3, Max: 50, Cap: 3}, 4},
		{"broadcast fills the lines", Pacing{Mode: "broadcast", Live: 3, Max: 10}, 7},
		{"ai: every free line of the AI is one call, less what rings", Pacing{Mode: "ai", Free: 4, Ringing: 1, Live: 3, Max: 10}, 3},
		{"ai: not above the limit of the campaign", Pacing{Mode: "ai", Free: 5, Live: 1, Max: 3}, 2},
		{"ai: more ringing than lines free, nothing dialed", Pacing{Mode: "ai", Free: 1, Ringing: 2, Live: 2, Max: 10}, 0},
		{"preview never dials by itself", Pacing{Mode: "preview", Free: 9, Max: 10}, 0},
	} {
		if got := Pace(c.p); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestHours(t *testing.T) {
	wk := map[string][][2]string{"1": {{"09:00", "17:00"}}, "5": {{"22:00", "06:00"}}}
	at := func(s string) time.Time { v, _ := time.Parse("2006-01-02 15:04", s); return v }
	for s, want := range map[string]bool{"2026-12-21 09:00": true, "2026-12-21 17:00": false, "2026-12-22 10:00": false, "2026-12-25 23:00": true, "2026-12-26 05:59": true, "2026-12-26 06:00": false} {
		if IsOpen(at(s), "UTC", wk, nil) != want {
			t.Errorf("%s: want open=%v", s, want)
		}
	}
	if IsOpen(at("2026-12-21 10:00"), "UTC", wk, []string{"12-21"}) {
		t.Error("closed on a holiday that comes back every year")
	}
	if !IsOpen(at("2026-12-21 04:30"), "Asia/Karachi", wk, nil) {
		t.Error("09:30 in Karachi is open")
	}
	if !InWindow(at("2026-12-21 10:00"), "UTC", "09:00", "20:00", []int32{1}) || InWindow(at("2026-12-22 10:00"), "UTC", "09:00", "20:00", []int32{1}) {
		t.Error("dial window by weekday")
	}
}

func TestScriptGraph(t *testing.T) {
	for _, s := range []Script{{Greeting: "Hi"}, {Greeting: "Hi", Queue: 3}, {Greeting: "Hi", Queue: 3, Keys: []KeyAction{{"1", "confirm", ""}, {"5", "change", "ok"}, {"0", "agent", ""}, {"9", "repeat", ""}}}} {
		if ps := s.Graph().Check(); len(ps) > 0 {
			t.Errorf("%+v", ps)
		}
	}
}

func TestBlocks(t *testing.T) {
	for _, x := range []struct {
		r      Rate
		secs   int
		billed int
		amount float64
	}{
		{Rate{0.06, 0, 60, 60}, 0, 0, 0},
		{Rate{0.06, 0, 60, 60}, 1, 60, 0.06},
		{Rate{0.06, 0, 60, 60}, 60, 60, 0.06},
		{Rate{0.06, 0, 60, 60}, 61, 120, 0.12},
		{Rate{0.06, 0, 30, 6}, 31, 36, 0.036},
		{Rate{0.06, 0, 30, 6}, 36, 36, 0.036},
		{Rate{0.06, 0.01, 30, 6}, 37, 42, 0.052},
		{Rate{2.4, 0, 1, 1}, 17, 17, 0.68},
		{Rate{0, 0.5, 30, 30}, 5, 30, 0.5},
	} {
		if b, a := x.r.Billed(x.secs), x.r.Amount(x.secs); b != x.billed || a != x.amount {
			t.Errorf("%+v for %d s: %d s and %v, want %d and %v", x.r, x.secs, b, a, x.billed, x.amount)
		}
	}
}
