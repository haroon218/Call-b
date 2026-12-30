// Package commission works out what people earn from sales. It knows nothing of the database: items go in, amounts come out.
package commission

import (
	"math"
	"slices"
	"time"
)

// Step is a rate that counts from a sum, a number, or a percentage of the goal.
type Step struct {
	From float64 `json:"from"`
	Rate float64 `json:"rate"`
}

// Rules are the numbers of a plan.
type Rules struct {
	Percent bool    // a percentage of the amount, else a fixed amount for each item
	Rate    float64 // without steps, and below the first one
	Steps   []Step
	By      string  // what the steps count: amount, count, goal
	Whole   bool    // the step that was reached counts for everything in the period, not only for what is above it
	Goal    float64 // for By "goal": the goal of one person in the period
	Money   bool    // the items have amounts; else the goal counts items
	Every   string  // the steps start again every month, quarter or year
	Most    float64 // the most that one person gets in the period, 0: no limit
}

// Item is one thing that counts: a won deal, a paid invoice, a call.
type Item struct {
	At     time.Time // in the time zone of the company
	Amount float64   // in the currency of the company
	Share  float64   // 1, or less when several people share it
}

// Line is what one item brings.
type Line struct {
	Base float64 // the part of the amount that counts for the person
	Rate float64 // the rate, or what several rates come to
	Pay  float64
	Cut  bool // the limit was reached
}

// Period is the first day of the month, quarter or year of a time.
func Period(t time.Time, every string) time.Time {
	m := t.Month()
	switch every {
	case "quarter":
		m = (m-1)/3*3 + 1
	case "year":
		m = 1
	}
	return time.Date(t.Year(), m, 1, 0, 0, 0, 0, t.Location())
}

// Round is to cents, half up, also for numbers like 1.005 that a computer keeps a little too small.
func Round(v float64) float64 {
	if v < 0 {
		return -Round(-v)
	}
	return math.Floor(v*100+0.5+1e-7) / 100
}

func (r *Rules) steps() []Step {
	l := slices.Clone(r.Steps)
	if r.By == "goal" {
		for i := range l {
			l[i].From = l[i].From / 100 * r.Goal
		}
	}
	slices.SortFunc(l, func(a, b Step) int {
		switch {
		case a.From < b.From:
			return -1
		case a.From > b.From:
			return 1
		}
		return 0
	})
	return l
}

func (r *Rules) byMoney() bool { return r.By == "amount" || r.By == "goal" && r.Money }

// at is the rate when the sum of the period is v.
func at(l []Step, base, v float64) float64 {
	for _, s := range l {
		if v < s.From {
			break
		}
		base = s.Rate
	}
	return base
}

// Reached is where somebody stands: the sum that the steps count, the rate now, and the next step. Goal steps are given as sums.
func (r *Rules) Reached(items []Item) (sum, rate float64, next *Step) {
	for _, x := range items {
		sum += r.weight(x)
	}
	l := r.steps()
	for i := range l {
		if l[i].From > sum+1e-9 {
			next = &l[i]
			break
		}
	}
	return Round(sum), at(l, r.Rate, sum+1e-9), next
}

func (r *Rules) weight(x Item) float64 {
	if r.byMoney() {
		return x.Amount * x.Share
	}
	return x.Share
}

// Pay works out the items of one person. They must be in the order of their time; the lines come in the same order.
func (r *Rules) Pay(items []Item) []Line {
	out := make([]Line, len(items))
	steps := r.steps()
	for i := 0; i < len(items); {
		p := Period(items[i].At, r.Every)
		j := i
		for j < len(items) && Period(items[j].At, r.Every).Equal(p) {
			j++
		}
		r.period(items[i:j], out[i:j], steps)
		i = j
	}
	return out
}

func (r *Rules) period(items []Item, out []Line, steps []Step) {
	total := 0.0
	for _, x := range items {
		total += r.weight(x)
	}
	sum, paid := 0.0, 0.0
	for i, x := range items {
		w, l := r.weight(x), &out[i]
		l.Base = Round(x.Amount * x.Share)
		switch {
		case len(steps) == 0:
			l.Rate = r.Rate
		case r.Whole:
			l.Rate = at(steps, r.Rate, total+1e-9)
		default:
			l.Rate = r.mean(steps, sum, w)
		}
		sum += w
		if r.Percent {
			l.Pay = Round(x.Amount * x.Share * l.Rate / 100)
		} else {
			l.Pay = Round(x.Share * l.Rate)
		}
		if r.Most > 0 && paid+l.Pay > r.Most {
			l.Pay, l.Cut = Round(max(0, r.Most-paid)), true
		}
		paid += l.Pay
	}
}

// mean is the rate of an item that begins at sum and is w large: each part has the rate of the step where it lies.
// Steps that count items look at the end of the item: with a step from 10, the tenth deal has the new rate.
func (r *Rules) mean(steps []Step, sum, w float64) float64 {
	if !r.byMoney() || w <= 0 {
		return at(steps, r.Rate, sum+w+1e-9)
	}
	rate, from, end, all := r.Rate, sum, sum+w, 0.0
	for _, s := range steps {
		if s.From >= end {
			break
		}
		if s.From > from {
			all += (s.From - from) * rate
			from = s.From
		}
		rate = s.Rate
	}
	return (all + (end-from)*rate) / w
}
