// Package staff works out how many people a team needs, and proposes who works when.
package staff

import (
	"math"
	"slices"
	"time"
)

// Slot is the step of all plans.
const Slot = 30 * time.Minute

// Slots in a day.
const Day = 48

// waits is the chance that a caller has to wait (Erlang C): a is the work in hours of talk per hour, n the people.
func waits(a float64, n int) float64 {
	if a <= 0 {
		return 0
	}
	if float64(n) <= a {
		return 1
	}
	b := 1.0
	for k := 1; k <= n; k++ {
		b = a * b / (float64(k) + a*b)
	}
	return b / (1 - a/float64(n)*(1-b))
}

// InTime is the share of calls that n people answer within the given seconds. calls come in one slot and keep somebody busy for aht seconds.
func InTime(calls, aht float64, n int, within float64) float64 {
	a := calls * aht / Slot.Seconds()
	if a <= 0 {
		return 1
	}
	if float64(n) <= a {
		return 0
	}
	return 1 - waits(a, n)*math.Exp(-(float64(n)-a)*within/aht)
}

// People is the fewest that answer goal (0 to 1) of the calls in time, and are busy for at most busy (0 to 1) of theirs.
func People(calls, aht, within, goal, busy float64) int {
	a := calls * aht / Slot.Seconds()
	if calls < 0.05 || a <= 0 {
		return 0
	}
	for n := max(1, int(math.Floor(a))); ; n++ {
		if a/float64(n) <= busy && InTime(calls, aht, n, within) >= goal {
			return n
		}
	}
}

// Week is what happened in one week of the past, for each slot from Monday on. Slots that did not count are below zero.
type Week [7 * Day]float64

// Usual is the usual week. weeks[0] is the latest; an older week counts less. The slots next to it smooth the noise of a single half hour.
func Usual(weeks []Week) (out Week) {
	var raw Week
	for i := range raw {
		sum, all, w := 0.0, 0.0, 1.0
		for _, k := range weeks {
			if k[i] >= 0 {
				sum += w * k[i]
				all += w
			}
			w *= 0.85
		}
		if all > 0 {
			raw[i] = sum / all
		}
	}
	for d := range 7 {
		for s := range Day {
			i := d*Day + s
			if s == 0 || s == Day-1 || raw[i] == 0 { // closed stays closed
				out[i] = raw[i]
				continue
			}
			out[i] = (raw[i-1] + 2*raw[i] + raw[i+1]) / 4
		}
	}
	return
}

// Off says how far a forecast was from what happened, from 0 (right) up.
func Off(said, was []float64) float64 {
	d, n := 0.0, 0.0
	for i := range said {
		if was[i] < 0 {
			continue
		}
		d += math.Abs(said[i] - was[i])
		n += was[i]
	}
	if n == 0 {
		return 0
	}
	return d / n
}

type Span struct{ From, To time.Time }

func (s Span) over(o Span) bool         { return s.From.Before(o.To) && o.From.Before(s.To) }
func (s Span) hours() float64           { return s.To.Sub(s.From).Hours() }
func (s Span) pad(d time.Duration) Span { return Span{s.From.Add(-d), s.To.Add(d)} }

// Kind is a shift that people may work: from and to in minutes after midnight, with times when they take no calls.
type Kind struct {
	ID       int64
	From, To int
	Parts    []Part
	Days     []int // 1 Monday to 7; empty is every day
}
type Part struct {
	Name    string `json:"name"`
	After   int    `json:"after"`
	Minutes int    `json:"minutes"`
}

// Person can be planned. Away are times without work, Has are shifts that are there already.
type Person struct {
	ID   int64
	Away []Span
	Has  []Span
	last int64
}

type Shift struct {
	Person int64 // nobody yet: 0
	Kind   int64
	Span
}

type Rules struct {
	WeekHours float64
	Rest      time.Duration
	Days      int  // most days in a week
	Open      bool // make shifts that nobody has yet
}

// Cover adds what one shift gives to each slot, counted from start.
func Cover(have []float64, start time.Time, sp Span, parts []Part) {
	add := func(a, b time.Time, by float64) {
		for i := max(0, int(a.Sub(start)/Slot)); i < len(have); i++ {
			from := start.Add(time.Duration(i) * Slot)
			if !from.Before(b) {
				break
			}
			x, y := from, from.Add(Slot)
			if a.After(x) {
				x = a
			}
			if b.Before(y) {
				y = b
			}
			if y.After(x) {
				have[i] += by * float64(y.Sub(x)) / float64(Slot)
			}
		}
	}
	add(sp.From, sp.To, 1)
	for _, p := range parts {
		a := sp.From.Add(time.Duration(p.After) * time.Minute)
		b := a.Add(time.Duration(p.Minutes) * time.Minute)
		if a.Before(sp.From) || !a.Before(sp.To) {
			continue
		}
		if b.After(sp.To) {
			b = sp.To
		}
		add(a, b, -1)
	}
}

// Propose fills the gaps between need and have with shifts. start is midnight of the first day in loc. short counts shifts for which nobody was free.
func Propose(need, have []float64, start time.Time, loc *time.Location, kinds []Kind, people []Person, r Rules) (out []Shift, short int) {
	have, people = slices.Clone(have), slices.Clone(people)
	first := start.In(loc)
	for d := 0; d*Day < len(need); d++ {
		day := time.Date(first.Year(), first.Month(), first.Day()+d, 0, 0, 0, 0, loc)
		wd := (int(day.Weekday())+6)%7 + 1
		stuck := map[int64]bool{}
		for range 200 {
			best, gain, at := -1, 0.0, Span{}
			var gives []float64
			for i, k := range kinds {
				if stuck[k.ID] || len(k.Days) > 0 && !slices.Contains(k.Days, wd) {
					continue
				}
				sp := Span{time.Date(day.Year(), day.Month(), day.Day(), 0, k.From, 0, 0, loc), time.Date(day.Year(), day.Month(), day.Day(), 0, k.To, 0, 0, loc)}
				c := make([]float64, len(need))
				Cover(c, start, sp, k.Parts)
				g, all := 0.0, 0.0
				for j, x := range c {
					all += x
					g += min(x, max(0, need[j]-have[j]))
				}
				if all > 0 && g/all >= 0.4 && g > gain+0.01 { // at least two hours in five are needed
					best, gain, at, gives = i, g, sp, c
				}
			}
			if best < 0 {
				break
			}
			k := kinds[best]
			who := pick(people, at, k.ID, r)
			if who == nil {
				short++
				if !r.Open {
					stuck[k.ID] = true
					continue
				}
				out = append(out, Shift{0, k.ID, at})
			} else {
				who.Has, who.last = append(who.Has, at), k.ID
				out = append(out, Shift{who.ID, k.ID, at})
			}
			for j, x := range gives {
				have[j] += x
			}
		}
	}
	return
}

// pick finds who has the fewest hours in the week around the shift, and prefers the same kind of shift as the day before.
func pick(people []Person, at Span, kind int64, r Rules) *Person {
	var best *Person
	low := math.Inf(1)
	monday := at.From.AddDate(0, 0, -(int(at.From.Weekday())+6)%7)
	week := Span{time.Date(monday.Year(), monday.Month(), monday.Day(), 0, 0, 0, 0, at.From.Location()), time.Date(monday.Year(), monday.Month(), monday.Day()+7, 0, 0, 0, 0, at.From.Location())}
	for i := range people {
		p := &people[i]
		if slices.ContainsFunc(p.Away, at.over) || slices.ContainsFunc(p.Has, at.pad(r.Rest).over) {
			continue
		}
		hours, days := at.hours(), map[string]bool{at.From.Format("0102"): true}
		for _, h := range p.Has {
			if !h.From.Before(week.From) && h.From.Before(week.To) {
				hours += h.hours()
				days[h.From.In(at.From.Location()).Format("0102")] = true
			}
		}
		if hours > r.WeekHours || r.Days > 0 && len(days) > r.Days {
			continue
		}
		if p.last != 0 && p.last != kind {
			hours += 3
		}
		if hours < low {
			best, low = p, hours
		}
	}
	return best
}
