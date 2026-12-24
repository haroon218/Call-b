package staff

import (
	"math"
	"testing"
	"time"
)

// Known values: 100 calls in half an hour of 180 seconds are 10 Erlang; 14 people answer 88.8% within 20 seconds.
func TestInTime(t *testing.T) {
	if p := waits(10, 14); math.Abs(p-0.1741) > 0.001 {
		t.Error("waits", p)
	}
	if v := InTime(100, 180, 14, 20); math.Abs(v-0.888) > 0.002 {
		t.Error("in time", v)
	}
	if n := People(100, 180, 20, 0.8, 1); n != 14 {
		t.Error("people", n)
	}
	if n := People(100, 180, 20, 0.8, 0.7); n != 15 { // 10/14 is busier than allowed
		t.Error("less busy", n)
	}
	if People(0, 180, 20, 0.8, 0.8) != 0 || People(0.2, 180, 20, 0.8, 0.85) != 1 || InTime(10, 180, 1, 20) != 0 {
		t.Error("edges")
	}
	for calls := 1.0; calls < 400; calls += 13 { // more calls never need fewer people, and the answer is always the fewest
		n := People(calls, 240, 20, 0.8, 0.9)
		if n < People(calls-1, 240, 20, 0.8, 0.9) || InTime(calls, 240, n, 20) < 0.8 || (InTime(calls, 240, n-1, 20) >= 0.8 && calls*240/1800/float64(n-1) <= 0.9) {
			t.Fatal(calls, n)
		}
	}
}

func TestUsual(t *testing.T) {
	var a, b Week
	for i := range a {
		a[i], b[i] = 0, 0
	}
	for s := 18; s < 34; s++ {
		a[s], b[s] = 10, 20
	}
	u := Usual([]Week{a, b})
	want := (10 + 0.85*20) / 1.85
	if math.Abs(u[25]-want) > 1e-9 || u[10] != 0 || u[17] != 0 || u[18] >= want {
		t.Error(u[25], u[17], u[18], want)
	}
	for i := range Day { // a holiday does not count
		b[i] = -1
	}
	if u = Usual([]Week{a, b}); u[25] != 10 {
		t.Error("holiday", u[25])
	}
	if o := Off([]float64{8, 12, 5}, []float64{10, 10, -1}); o != 0.2 {
		t.Error("off", o)
	}
}

func TestPropose(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Berlin")
	start := time.Date(2026, 3, 23, 0, 0, 0, 0, loc) // the clocks change on Sunday of this week
	need := make([]float64, 7*Day)
	for d := range 5 {
		for s := 16; s < 44; s++ {
			need[d*Day+s] = 2
		}
	}
	kinds := []Kind{{ID: 1, From: 8 * 60, To: 16 * 60, Parts: []Part{{"Lunch", 240, 30}}}, {ID: 2, From: 14 * 60, To: 22 * 60}}
	people := []Person{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4, Away: []Span{{start.AddDate(0, 0, 2), start.AddDate(0, 0, 3)}}}, {ID: 5}}
	rules := Rules{WeekHours: 40, Rest: 10 * time.Hour, Days: 5}
	out, short := Propose(need, make([]float64, len(need)), start, loc, kinds, people, rules)
	if short != 0 || len(out) != 20 {
		t.Fatal("shifts", len(out), short)
	}
	have, hours := make([]float64, len(need)), map[int64]float64{}
	for i, s := range out {
		k := kinds[s.Kind-1]
		Cover(have, start, s.Span, k.Parts)
		hours[s.Person] += s.hours()
		if s.Person == 4 && s.From.In(loc).Day() == 25 {
			t.Error("planned on the day off")
		}
		for _, o := range out[:i] {
			if o.Person == s.Person && o.pad(rules.Rest).over(s.Span) {
				t.Error("no rest", o, s)
			}
		}
	}
	for i, n := range need {
		if n > 0 && have[i] < n && i%Day != 24 { // lunch is the only gap
			t.Error("gap", i/Day, float64(i%Day)/2, have[i])
		}
	}
	for p, h := range hours {
		if h > 40 || h < 24 {
			t.Error("not fair", p, h)
		}
	}
	// Nobody left: with open shifts the plan is still full.
	if out, short = Propose(need, make([]float64, len(need)), start, loc, kinds, people[:1], rules); short == 0 || len(out) > 5 {
		t.Error("one person", len(out), short)
	}
	rules.Open = true
	if out, short = Propose(need, make([]float64, len(need)), start, loc, kinds, people[:1], rules); len(out) != 20 || short != len(out)-5 {
		t.Error("open", len(out), short)
	}
	// Sunday when the clocks change: nine in the morning is nine on the clock.
	need = make([]float64, 7*Day)
	for i := 6*Day + 16; i < 6*Day+30; i++ {
		need[i] = 1
	}
	if out, _ = Propose(need, make([]float64, len(need)), start, loc, kinds[:1], people, rules); len(out) != 1 || out[0].From.In(loc).Hour() != 8 {
		t.Error("clocks", out)
	}
}
