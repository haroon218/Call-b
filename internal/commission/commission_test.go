package commission

import (
	"math"
	"testing"
	"time"
)

func day(m, d int) time.Time { return time.Date(2026, time.Month(m), d, 12, 0, 0, 0, time.UTC) }

func TestPay(t *testing.T) {
	money := func(l ...float64) (out []Item) {
		for i, v := range l {
			out = append(out, Item{day(3, i+1), v, 1})
		}
		return
	}
	steps := []Step{{100000, 7}, {200000, 10}}
	for _, c := range []struct {
		name  string
		r     Rules
		items []Item
		want  []float64
	}{
		{"a percentage", Rules{Percent: true, Rate: 5, Every: "month"}, money(1000, 333.33), []float64{50, 16.67}},
		{"a fixed amount", Rules{Rate: 200, Every: "month"}, money(1000, 9), []float64{200, 200}},
		{"two people share", Rules{Percent: true, Rate: 5, Every: "month"}, []Item{{day(3, 1), 1000, .6}, {day(3, 2), 1000, .4}}, []float64{30, 20}},
		{"a deal that crosses a step has both rates", Rules{Percent: true, Rate: 5, Steps: steps, By: "amount", Money: true, Every: "month"}, money(80000, 40000), []float64{4000, 1000 + 1400}},
		{"a deal over all steps", Rules{Percent: true, Rate: 5, Steps: steps, By: "amount", Money: true, Every: "month"}, money(300000), []float64{5000 + 7000 + 10000}},
		{"the reached step counts for everything", Rules{Percent: true, Rate: 5, Steps: steps, By: "amount", Whole: true, Money: true, Every: "month"}, money(80000, 40000), []float64{5600, 2800}},
		{"exactly on the step", Rules{Percent: true, Rate: 5, Steps: steps, By: "amount", Whole: true, Money: true, Every: "month"}, money(100000), []float64{7000}},
		{"steps by number: the third has the new rate", Rules{Rate: 100, Steps: []Step{{3, 150}}, By: "count", Every: "month"}, money(0, 0, 0, 0), []float64{100, 100, 150, 150}},
		{"steps by goal", Rules{Percent: true, Rate: 2, Steps: []Step{{50, 4}, {100, 8}}, By: "goal", Goal: 10000, Money: true, Every: "month"}, money(5000, 5000, 1000), []float64{100, 200, 80}},
		{"a goal of calls", Rules{Rate: 10, Steps: []Step{{100, 20}}, By: "goal", Goal: 2, Every: "month"}, money(0, 0, 0), []float64{10, 20, 20}},
		{"steps start again next month", Rules{Rate: 1, Steps: []Step{{2, 5}}, By: "count", Every: "month"}, []Item{{day(3, 1), 0, 1}, {day(3, 2), 0, 1}, {day(4, 1), 0, 1}}, []float64{1, 5, 1}},
		{"or go on for the quarter", Rules{Rate: 1, Steps: []Step{{2, 5}}, By: "count", Every: "quarter"}, []Item{{day(1, 1), 0, 1}, {day(3, 2), 0, 1}, {day(4, 1), 0, 1}}, []float64{1, 5, 1}},
		{"the limit of a person", Rules{Percent: true, Rate: 10, Most: 150, Every: "month"}, money(1000, 1000, 1000), []float64{100, 50, 0}},
		{"steps in any order", Rules{Percent: true, Rate: 5, Steps: []Step{{200000, 10}, {100000, 7}}, By: "amount", Money: true, Every: "month"}, money(300000), []float64{22000}},
		{"a refund", Rules{Percent: true, Rate: 5, Every: "month"}, money(-100.1), []float64{-5.01}},
	} {
		got := c.r.Pay(c.items)
		for i, w := range c.want {
			if math.Abs(got[i].Pay-w) > 1e-9 {
				t.Errorf("%s: item %d got %v, want %v", c.name, i, got[i].Pay, w)
			}
		}
	}
}

func TestReached(t *testing.T) {
	r := Rules{Percent: true, Rate: 5, Steps: []Step{{50, 7}, {100, 10}}, By: "goal", Goal: 1000, Money: true, Every: "month"}
	sum, rate, next := r.Reached([]Item{{day(1, 1), 600, 1}})
	if sum != 600 || rate != 7 || next == nil || next.From != 1000 || next.Rate != 10 {
		t.Error(sum, rate, next)
	}
	if _, rate, next = r.Reached([]Item{{day(1, 1), 1000, 1}}); rate != 10 || next != nil {
		t.Error(rate, next)
	}
}

func TestRound(t *testing.T) {
	for v, want := range map[float64]float64{1.005: 1.01, 2.675: 2.68, -1.005: -1.01, 0.004: 0, 1234567.895: 1234567.9} {
		if got := Round(v); math.Abs(got-want) > 1e-9 {
			t.Error(v, got, want)
		}
	}
}

func TestPeriod(t *testing.T) {
	if p := Period(day(8, 9), "quarter"); p.Month() != 7 || p.Day() != 1 {
		t.Error(p)
	}
	if p := Period(day(8, 9), "year"); p.Month() != 1 {
		t.Error(p)
	}
	if p := Period(day(8, 9), "month"); p.Month() != 8 {
		t.Error(p)
	}
}
