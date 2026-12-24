// Package hours answers questions about opening hours.
package hours

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Hours are the weekly times of a company. Weekly maps "1" (Monday) to "7" to lists of [from, to]; Holidays are special days, see Special.
type Hours struct {
	Loc      *time.Location
	Weekly   map[string][][2]string
	Holidays []string
}

// Zone reads a time zone; an unknown one becomes UTC.
func Zone(tz string) *time.Location {
	if l, err := time.LoadLocation(tz); err == nil {
		return l
	}
	return time.UTC
}

func New(tz string, weekly map[string][][2]string, holidays []string) *Hours {
	return &Hours{Zone(tz), weekly, holidays}
}

func weekday(t time.Time) string { return fmt.Sprint((int(t.Weekday())+6)%7 + 1) }

// Special is one line of the special days: "2026-12-25", every year "12-25", several days "12-24..12-26", other times "12-24 09:00-13:00,14:00-16:00", and a name after " # ".
// "now open 2026-12-24T18:00:00Z" and "now closed" are what someone switched by hand, until then or until they switch back.
type Special struct {
	From, To string // 2026-12-25 or 12-25
	Times    [][2]string
	Name     string
}

var specialRe = regexp.MustCompile(`^((?:\d{4}-)?\d\d-\d\d)(?:\.\.((?:\d{4}-)?\d\d-\d\d))?(?: (\d\d:\d\d-\d\d:\d\d(?:,\d\d:\d\d-\d\d:\d\d)*))?(?: # (.+))?$`)

// Parse reads a special day.
func Parse(s string) (x Special, ok bool) {
	m := specialRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return
	}
	x = Special{From: m[1], To: m[2], Name: m[4]}
	if x.To == "" {
		x.To = x.From
	}
	if len(x.From) != len(x.To) || len(x.From) == 10 && x.From > x.To {
		return
	}
	for _, d := range []string{x.From, x.To} {
		if len(d) == 5 {
			d = "2028-" + d // a leap year, so 29 February counts
		}
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return
		}
	}
	if m[3] != "" {
		for _, t := range strings.Split(m[3], ",") {
			a, b, _ := strings.Cut(t, "-")
			for _, v := range []string{a, b} {
				if _, err := time.Parse("15:04", v); err != nil && v != "24:00" {
					return
				}
			}
			if a >= b {
				return
			}
			x.Times = append(x.Times, [2]string{a, b})
		}
	}
	return x, true
}

// On tells whether the day belongs to it.
func (x Special) On(t time.Time) bool {
	d := t.Format("2006-01-02")
	if len(x.From) == 5 {
		if d = d[5:]; x.From > x.To { // over the new year
			return d >= x.From || d <= x.To
		}
	}
	return d >= x.From && d <= x.To
}

// Day gives the opening times of a day. special says that they are not the usual ones. A single day wins over a stretch of days.
func (h *Hours) Day(t time.Time) (times [][2]string, special bool) {
	for _, one := range []bool{true, false} {
		for _, s := range h.Holidays {
			if x, ok := Parse(s); ok && (x.From == x.To) == one && x.On(t) {
				return x.Times, true
			}
		}
	}
	return h.Weekly[weekday(t)], false
}

// Holiday says that it is closed the whole day, although it may be open on such a weekday.
func (h *Hours) Holiday(t time.Time) bool {
	times, special := h.Day(t.In(h.Loc))
	return special && len(times) == 0
}

// forced is what someone switched by hand.
func (h *Hours) forced(t time.Time) (open, is bool) {
	for _, s := range h.Holidays {
		f := strings.Fields(s)
		if len(f) < 2 || f[0] != "now" {
			continue
		}
		if len(f) > 2 {
			if until, err := time.Parse(time.RFC3339, f[2]); err != nil || !t.Before(until) {
				continue
			}
		} else if d := time.Until(t); d > time.Hour { // without an end it says nothing about later
			continue
		}
		return f[1] == "open", true
	}
	return
}

func (h *Hours) Open(t time.Time) bool {
	t = t.In(h.Loc)
	if open, is := h.forced(t); is {
		return open
	}
	today, special := h.Day(t)
	if special && len(today) == 0 {
		return false
	}
	hm := t.Format("15:04")
	for _, r := range today {
		if r[0] <= r[1] && hm >= r[0] && hm < r[1] || r[0] > r[1] && hm >= r[0] {
			return true
		}
	}
	before, _ := h.Day(t.AddDate(0, 0, -1))
	for _, r := range before { // a night shift that began yesterday
		if r[0] > r[1] && hm < r[1] {
			return true
		}
	}
	return false
}

// Span is a stretch of time.
type Span struct{ From, To time.Time }

// Spans are the open times that begin on the days from a to b, in order.
func (h *Hours) Spans(a, b time.Time) []Span {
	out := []Span{}
	a, b = a.In(h.Loc), b.In(h.Loc)
	for d := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, h.Loc); !d.After(b); d = d.AddDate(0, 0, 1) {
		at := func(hm string, more int) (t time.Time, ok bool) {
			var H, M int
			if n, _ := fmt.Sscanf(hm, "%d:%d", &H, &M); n != 2 {
				return t, false
			}
			return time.Date(d.Year(), d.Month(), d.Day()+more, H, M, 0, 0, h.Loc), true
		}
		day := []Span{}
		times, _ := h.Day(d)
		for _, r := range times {
			from, ok1 := at(r[0], 0)
			next := 0
			if r[1] < r[0] {
				next = 1
			}
			to, ok2 := at(r[1], next)
			if r[1] == "23:59" { // open until midnight
				to = to.Add(time.Minute)
			}
			if ok1 && ok2 && to.After(from) {
				day = append(day, Span{from, to})
			}
		}
		for i := range day { // people may enter the afternoon first
			for j := i; j > 0 && day[j].From.Before(day[j-1].From); j-- {
				day[j], day[j-1] = day[j-1], day[j]
			}
		}
		out = append(out, day...)
	}
	return out
}

// Next is when it opens or closes the next time after t, by the plan and without what someone switched by hand. Zero: not within 40 days.
func (h *Hours) Next(t time.Time) time.Time {
	plan := &Hours{Loc: h.Loc, Weekly: h.Weekly}
	for _, s := range h.Holidays {
		if !strings.HasPrefix(s, "now ") {
			plan.Holidays = append(plan.Holidays, s)
		}
	}
	open, spans := plan.Open(t), plan.Spans(t.AddDate(0, 0, -1), t.AddDate(0, 0, 40))
	for i, s := range spans {
		if !open && s.From.After(t) {
			return s.From
		}
		if open && !s.From.After(t) && s.To.After(t) {
			end := s.To
			for _, n := range spans[i+1:] { // the next stretch may begin right where this one ends
				if n.From.After(end) {
					return end
				}
				if n.To.After(end) {
					end = n.To
				}
			}
			return time.Time{}
		}
	}
	return time.Time{}
}

// Add moves t on by d, and counts only open time. Without any open time within 60 days it counts all time.
func (h *Hours) Add(t time.Time, d time.Duration) time.Time {
	if h == nil || len(h.Weekly) == 0 {
		return t.Add(d)
	}
	left, last := d, t
	for _, s := range h.Spans(t.AddDate(0, 0, -1), t.AddDate(0, 0, 60)) {
		if s.From.Before(last) { // before now, or inside the span before
			s.From = last
		}
		if n := s.To.Sub(s.From); n <= 0 {
			continue
		} else if n >= left {
			return s.From.Add(left)
		} else {
			left -= n
		}
		last = s.To
	}
	return t.Add(d)
}

// Between is the open time from a to b.
func (h *Hours) Between(a, b time.Time) (d time.Duration) {
	if h == nil || len(h.Weekly) == 0 {
		return b.Sub(a)
	}
	last := a
	for _, s := range h.Spans(a.AddDate(0, 0, -1), b) {
		if s.From.Before(last) {
			s.From = last
		}
		if s.To.After(b) {
			s.To = b
		}
		if s.To.After(s.From) {
			d += s.To.Sub(s.From)
			last = s.To
		}
	}
	return
}
