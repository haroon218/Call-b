// Package worktime turns the times when people came and went into paid minutes: rounding, breaks, overtime, nights and holidays.
package worktime

import (
	"math"
	"slices"
	"time"
)

// Break is a part of the work when somebody rested. An open one has no end.
type Break struct {
	From, To time.Time
	Paid     bool
	Most     int // minutes that are paid at most; 0 is all of them
}

// Work is one stay at work. It belongs to the day on which it began, also when it ends after midnight.
type Work struct {
	From, To time.Time
	Breaks   []Break
}

type Rules struct {
	Round                 int    // minutes: 0, 5, 6, 10, 15 or 30
	How                   string // near, person or company: who gains from rounding
	RestAfter, Rest       int    // after so many minutes of work, at least so many minutes of unpaid break are taken off
	Day, Double, Week     int    // minutes after which overtime begins; 0 is never
	DayRate, DoubleRate   int    // percent of the pay
	WeekRate              int
	NightFrom, NightTo    int // minutes of the day; the same is no night
	NightExtra, FreeExtra int // percent on top
}

// Sum holds minutes. Normal, Over and Double add up to Paid; Night and Free are parts of them.
type Sum struct {
	Here   int `json:"here"`   // from coming to going
	Rest   int `json:"rest"`   // breaks, paid or not
	Taken  int `json:"taken"`  // taken off because the break was too short
	Paid   int `json:"paid"`   // what counts
	Normal int `json:"normal"` //
	Over   int `json:"over"`   // overtime of the day
	Double int `json:"double"` // the second step of it
	Week   int `json:"week"`   // overtime of the week
	Night  int `json:"night"`
	Free   int `json:"free"` // on holidays
}

func (s *Sum) Add(o Sum) {
	s.Here += o.Here
	s.Rest += o.Rest
	s.Taken += o.Taken
	s.Paid += o.Paid
	s.Normal += o.Normal
	s.Over += o.Over
	s.Double += o.Double
	s.Week += o.Week
	s.Night += o.Night
	s.Free += o.Free
}

// Pay says what the time costs at a price per hour.
func (r Rules) Pay(s Sum, hour float64) float64 {
	p := func(min, percent int) float64 { return float64(min) * float64(percent) / 100 }
	m := p(s.Normal, 100) + p(s.Over, r.DayRate) + p(s.Double, r.DoubleRate) + p(s.Week, r.WeekRate) + p(s.Night, r.NightExtra) + p(s.Free, r.FreeExtra)
	return math.Round(m*hour/60*100) / 100
}

type Day struct {
	Day string `json:"day"`
	Sum
}

// Clock rounds a time of coming or going to the steps of the day in loc.
func (r Rules) Clock(t time.Time, in bool, loc *time.Location) time.Time {
	l := t.In(loc)
	t = l.Truncate(time.Second).Add(-time.Duration(l.Second()) * time.Second)
	if r.Round <= 1 {
		return t
	}
	over := time.Duration((l.Hour()*60+l.Minute())%r.Round) * time.Minute
	down, up := t.Add(-over), t.Add(-over)
	if over > 0 {
		up = up.Add(time.Duration(r.Round) * time.Minute)
	}
	switch {
	case r.How == "person" && in, r.How == "company" && !in:
		return down
	case r.How == "person", r.How == "company":
		return up
	}
	if over*2 >= time.Duration(r.Round)*time.Minute {
		return up
	}
	return down
}

type piece struct{ a, b time.Time }

func mins(a, b time.Time) int {
	if !b.After(a) {
		return 0
	}
	return int(b.Sub(a).Minutes() + 0.5)
}

// one counts a stay without overtime.
func (r Rules) one(w Work, loc *time.Location) (s Sum) {
	from, to := r.Clock(w.From, true, loc), r.Clock(w.To, false, loc)
	if !to.After(from) {
		return
	}
	s.Here = mins(from, to)
	l := slices.Clone(w.Breaks)
	slices.SortFunc(l, func(x, y Break) int { return x.From.Compare(y.From) })
	paid, at, unpaid := []piece{}, from, 0
	for _, b := range l {
		x, y := b.From, b.To
		if x.Before(at) {
			x = at
		}
		if y.After(to) {
			y = to
		}
		if !y.After(x) {
			continue
		}
		s.Rest += mins(x, y)
		free := x // from here on nobody pays for it
		if b.Paid {
			if free = y; b.Most > 0 && b.From.Add(time.Duration(b.Most)*time.Minute).Before(y) {
				if free = b.From.Add(time.Duration(b.Most) * time.Minute); free.Before(x) {
					free = x
				}
			}
		}
		paid = append(paid, piece{at, free})
		unpaid += mins(free, y)
		at = y
	}
	paid = append(paid, piece{at, to})
	s.Paid = max(0, s.Here-unpaid)
	if r.Rest > 0 && r.RestAfter > 0 && s.Paid+unpaid > r.RestAfter && unpaid < r.Rest {
		s.Taken = min(r.Rest-unpaid, s.Paid)
		s.Paid -= s.Taken
	}
	if r.NightFrom != r.NightTo {
		long := r.NightTo - r.NightFrom
		if long < 0 {
			long += 1440
		}
		d := from.In(loc)
		for i := -1; ; i++ {
			a := time.Date(d.Year(), d.Month(), d.Day()+i, 0, r.NightFrom, 0, 0, loc)
			if a.After(to) {
				break
			}
			b := time.Date(a.Year(), a.Month(), a.Day(), a.Hour(), a.Minute()+long, 0, 0, loc)
			for _, p := range paid {
				x, y := p.a, p.b
				if x.Before(a) {
					x = a
				}
				if y.After(b) {
					y = b
				}
				s.Night += mins(x, y)
			}
		}
		s.Night = min(s.Night, s.Paid)
	}
	return
}

// Week counts the stays of one person in one week. free says which days are holidays.
func (r Rules) Weekly(l []Work, loc *time.Location, free map[string]bool) (days []Day, all Sum) {
	l = slices.Clone(l)
	slices.SortFunc(l, func(x, y Work) int { return x.From.Compare(y.From) })
	for _, w := range l {
		k := w.From.In(loc).Format("2006-01-02")
		if len(days) == 0 || days[len(days)-1].Day != k {
			days = append(days, Day{Day: k})
		}
		days[len(days)-1].Add(r.one(w, loc))
	}
	left := r.Week // normal minutes that still fit into the week
	for i := range days {
		d := &days[i]
		if d.Normal = d.Paid; r.Day > 0 && d.Normal > r.Day {
			d.Over, d.Normal = d.Normal-r.Day, r.Day
		}
		if r.Double > r.Day && r.Day > 0 && d.Over > r.Double-r.Day {
			d.Double, d.Over = d.Over-(r.Double-r.Day), r.Double-r.Day
		}
		if r.Week > 0 {
			if d.Normal > left {
				d.Week, d.Normal = d.Normal-left, left
			}
			left -= d.Normal
		}
		if free[d.Day] {
			d.Free = d.Paid
		}
		all.Add(d.Sum)
	}
	return
}

// Monday is the first day of the week that t belongs to, when weeks begin on first (1 is Monday, 7 Sunday).
func Monday(t time.Time, first int, loc *time.Location) time.Time {
	t = t.In(loc)
	back := (int(t.Weekday()) - first%7 + 7) % 7
	return time.Date(t.Year(), t.Month(), t.Day()-back, 0, 0, 0, 0, loc)
}
