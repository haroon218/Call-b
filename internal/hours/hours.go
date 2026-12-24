// Package hours answers questions about opening hours.
package hours

import (
	"fmt"
	"time"
)

// Hours are the weekly times of a company. Weekly maps "1" (Monday) to "7" to lists of [from, to]; Holidays are days like 2026-12-25 or, for every year, 12-25.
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

func (h *Hours) Holiday(t time.Time) bool {
	t = t.In(h.Loc)
	for _, d := range h.Holidays {
		if d == t.Format("2006-01-02") || d == t.Format("01-02") {
			return true
		}
	}
	return false
}

func (h *Hours) Open(t time.Time) bool {
	t = t.In(h.Loc)
	if h.Holiday(t) {
		return false
	}
	hm := t.Format("15:04")
	for _, r := range h.Weekly[weekday(t)] {
		if r[0] <= r[1] && hm >= r[0] && hm < r[1] || r[0] > r[1] && hm >= r[0] {
			return true
		}
	}
	for _, r := range h.Weekly[weekday(t.AddDate(0, 0, -1))] { // a night shift that began yesterday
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
		if h.Holiday(d) {
			continue
		}
		at := func(hm string, more int) (t time.Time, ok bool) {
			var H, M int
			if n, _ := fmt.Sscanf(hm, "%d:%d", &H, &M); n != 2 {
				return t, false
			}
			return time.Date(d.Year(), d.Month(), d.Day()+more, H, M, 0, 0, h.Loc), true
		}
		day := []Span{}
		for _, r := range h.Weekly[weekday(d)] {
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
