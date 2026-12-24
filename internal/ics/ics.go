// Package ics writes and reads calendar files (RFC 5545), as far as meetings and busy times need it.
package ics

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Event struct {
	UID, Title, Place, Text, URL string
	From, To                     time.Time
	Seq                          int
	Cancelled                    bool
	Host, HostMail               string
	Guest, GuestMail             string
}

func esc(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", "").Replace(s)
}

// param is a name inside a parameter; quotes and line breaks end it.
func param(s string) string {
	return `"` + strings.Map(func(r rune) rune {
		if r == '"' || r < 32 {
			return -1
		}
		return r
	}, s) + `"`
}

// Write makes a calendar. method is "PUBLISH", "REQUEST" (an invitation) or "CANCEL".
func Write(method, name string, l []Event, now time.Time) []byte {
	var b strings.Builder
	w := func(s string) { // no line may be longer than 75 bytes
		for len(s) > 74 {
			n := 74
			for n > 60 && s[n]&0xC0 == 0x80 {
				n--
			}
			b.WriteString(s[:n] + "\r\n ")
			s = s[n:]
		}
		b.WriteString(s + "\r\n")
	}
	const f = "20060102T150405Z"
	w("BEGIN:VCALENDAR")
	w("VERSION:2.0")
	w("PRODID:-//Switchyard//Calendar//EN")
	w("METHOD:" + method)
	if name != "" {
		w("X-WR-CALNAME:" + esc(name))
		w("REFRESH-INTERVAL;VALUE=DURATION:PT15M")
	}
	for _, e := range l {
		w("BEGIN:VEVENT")
		w("UID:" + esc(e.UID))
		w("DTSTAMP:" + now.UTC().Format(f))
		w("DTSTART:" + e.From.UTC().Format(f))
		w("DTEND:" + e.To.UTC().Format(f))
		w("SEQUENCE:" + strconv.Itoa(e.Seq))
		w("SUMMARY:" + esc(e.Title))
		if e.Place != "" {
			w("LOCATION:" + esc(e.Place))
		}
		if e.Text != "" {
			w("DESCRIPTION:" + esc(e.Text))
		}
		if e.URL != "" {
			w("URL:" + e.URL)
		}
		if e.HostMail != "" {
			w("ORGANIZER;CN=" + param(e.Host) + ":mailto:" + e.HostMail)
		}
		if e.GuestMail != "" {
			w("ATTENDEE;CN=" + param(e.Guest) + ";ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED:mailto:" + e.GuestMail)
		}
		w("STATUS:" + map[bool]string{true: "CANCELLED", false: "CONFIRMED"}[e.Cancelled])
		w("END:VEVENT")
	}
	w("END:VCALENDAR")
	return []byte(b.String())
}

type prop struct {
	params map[string]string
	value  string
}

type raw map[string][]prop

func (r raw) one(k string) (prop, bool) {
	if l := r[k]; len(l) > 0 {
		return l[0], true
	}
	return prop{}, false
}

// when reads a date or a time. day says that it had no time.
func when(p prop, home *time.Location) (t time.Time, day, ok bool) {
	v := strings.TrimSpace(p.value)
	if len(v) == 8 {
		t, err := time.ParseInLocation("20060102", v, home)
		return t, true, err == nil
	}
	if strings.HasSuffix(v, "Z") {
		t, err := time.Parse("20060102T150405Z", v)
		return t, false, err == nil
	}
	loc := home
	if z := p.params["TZID"]; z != "" {
		if l, err := time.LoadLocation(z); err == nil {
			loc = l
		} else if l, err := time.LoadLocation(windows[z]); err == nil && windows[z] != "" {
			loc = l
		}
	}
	t, err := time.ParseInLocation("20060102T150405", v, loc)
	return t, false, err == nil
}

// The names that Outlook gives to time zones, for the larger ones.
var windows = map[string]string{"Pakistan Standard Time": "Asia/Karachi", "India Standard Time": "Asia/Kolkata", "Arabian Standard Time": "Asia/Dubai", "Arab Standard Time": "Asia/Riyadh", "GMT Standard Time": "Europe/London", "W. Europe Standard Time": "Europe/Berlin", "Romance Standard Time": "Europe/Paris", "Central Europe Standard Time": "Europe/Budapest", "Eastern Standard Time": "America/New_York", "Central Standard Time": "America/Chicago", "Mountain Standard Time": "America/Denver", "Pacific Standard Time": "America/Los_Angeles", "Singapore Standard Time": "Asia/Singapore", "China Standard Time": "Asia/Shanghai", "Tokyo Standard Time": "Asia/Tokyo", "AUS Eastern Standard Time": "Australia/Sydney", "Turkey Standard Time": "Europe/Istanbul", "Egypt Standard Time": "Africa/Cairo", "South Africa Standard Time": "Africa/Johannesburg", "Bangladesh Standard Time": "Asia/Dhaka"}

func duration(s string) time.Duration {
	s, neg := strings.CutPrefix(strings.TrimPrefix(s, "+"), "-")
	s = strings.TrimPrefix(s, "P")
	var d time.Duration
	n := 0
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			n = n*10 + int(c-'0')
			if n > 1e6 {
				return 0
			}
			continue
		case c == 'W':
			d += time.Duration(n) * 7 * 24 * time.Hour
		case c == 'D':
			d += time.Duration(n) * 24 * time.Hour
		case c == 'H':
			d += time.Duration(n) * time.Hour
		case c == 'M':
			d += time.Duration(n) * time.Minute
		case c == 'S':
			d += time.Duration(n) * time.Second
		}
		n = 0
	}
	if neg {
		return -d
	}
	return d
}

func unesc(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\\`, `\`).Replace(s)
}

// Busy reads a calendar and gives the times between from and to at which its owner is busy. Repeated events are written out.
func Busy(b []byte, home *time.Location, from, to time.Time) ([]Event, error) {
	text := strings.ReplaceAll(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n ", "")
	text = strings.ReplaceAll(text, "\n\t", "")
	if !strings.Contains(text, "BEGIN:VCALENDAR") {
		return nil, fmt.Errorf("this address does not give a calendar")
	}
	out, all := []Event{}, []raw{}
	var cur raw
	depth := 0 // alarms inside an event have times of their own
	for _, l := range strings.Split(text, "\n") {
		switch {
		case l == "BEGIN:VEVENT":
			cur, depth = raw{}, 0
		case l == "END:VEVENT":
			if cur != nil {
				all = append(all, cur)
			}
			cur = nil
		case cur != nil && strings.HasPrefix(l, "BEGIN:"):
			depth++
		case cur != nil && strings.HasPrefix(l, "END:"):
			depth--
		case cur != nil && depth == 0:
			quoted, at := false, -1
			for i, c := range l {
				if c == '"' {
					quoted = !quoted
				} else if c == ':' && !quoted {
					at = i
					break
				}
			}
			if at < 0 {
				continue
			}
			head := strings.Split(l[:at], ";")
			p := prop{map[string]string{}, l[at+1:]}
			for _, x := range head[1:] {
				k, v, _ := strings.Cut(x, "=")
				p.params[strings.ToUpper(k)] = strings.Trim(v, `"`)
			}
			k := strings.ToUpper(head[0])
			cur[k] = append(cur[k], p)
		}
	}
	moved := map[string]map[int64]bool{} // single dates of a series that have an event of their own
	for _, e := range all {
		if r, ok := e.one("RECURRENCE-ID"); ok {
			if t, _, ok := when(r, home); ok {
				u, _ := e.one("UID")
				if moved[u.value] == nil {
					moved[u.value] = map[int64]bool{}
				}
				moved[u.value][t.Unix()] = true
			}
		}
	}
	for _, e := range all {
		if s, _ := e.one("STATUS"); s.value == "CANCELLED" {
			continue
		}
		if s, _ := e.one("TRANSP"); s.value == "TRANSPARENT" {
			continue
		}
		p, ok := e.one("DTSTART")
		if !ok {
			continue
		}
		start, day, ok := when(p, home)
		if !ok {
			continue
		}
		length := time.Duration(0)
		if x, has := e.one("DTEND"); has {
			if end, _, ok := when(x, home); ok {
				length = end.Sub(start)
			}
		} else if x, has := e.one("DURATION"); has {
			length = duration(x.value)
		} else if day {
			length = 24 * time.Hour
		}
		if length <= 0 {
			continue
		}
		title, _ := e.one("SUMMARY")
		uid, _ := e.one("UID")
		add := func(t time.Time) {
			if t.Add(length).After(from) && t.Before(to) && len(out) < 5000 {
				out = append(out, Event{UID: uid.value, Title: unesc(title.value), From: t, To: t.Add(length)})
			}
		}
		rule, repeats := e.one("RRULE")
		_, single := e.one("RECURRENCE-ID")
		if !repeats || single {
			add(start)
			continue
		}
		skip := map[int64]bool{}
		for _, x := range e["EXDATE"] {
			for _, v := range strings.Split(x.value, ",") {
				if t, _, ok := when(prop{x.params, v}, home); ok {
					skip[t.Unix()] = true
				}
			}
		}
		for _, t := range repeat(rule.value, start, home, to) {
			if !skip[t.Unix()] && !moved[uid.value][t.Unix()] {
				add(t)
			}
		}
	}
	slices.SortFunc(out, func(a, b Event) int { return a.From.Compare(b.From) })
	return out, nil
}

var days = map[string]time.Weekday{"SU": 0, "MO": 1, "TU": 2, "WE": 3, "TH": 4, "FR": 5, "SA": 6}

// repeat writes out the dates of a rule up to end.
func repeat(rule string, start time.Time, home *time.Location, end time.Time) []time.Time {
	r := map[string]string{}
	for _, x := range strings.Split(strings.ToUpper(rule), ";") {
		k, v, _ := strings.Cut(x, "=")
		r[k] = v
	}
	step, _ := strconv.Atoi(r["INTERVAL"])
	step = min(max(step, 1), 1000)
	count, _ := strconv.Atoi(r["COUNT"])
	if u, day, ok := when(prop{value: r["UNTIL"]}, home); ok {
		if day {
			u = u.AddDate(0, 0, 1).Add(-time.Second)
		}
		if u.Before(end) {
			end = u
		}
	}
	type wd struct {
		n   int
		day time.Weekday
	}
	by := []wd{}
	for _, x := range strings.Split(r["BYDAY"], ",") {
		if len(x) >= 2 {
			if d, ok := days[x[len(x)-2:]]; ok {
				n, _ := strconv.Atoi(x[:len(x)-2])
				by = append(by, wd{n, d})
			}
		}
	}
	nums := func(k string) (l []int) {
		for _, x := range strings.Split(r[k], ",") {
			if n, err := strconv.Atoi(x); err == nil {
				l = append(l, n)
			}
		}
		return
	}
	monthDays, months := nums("BYMONTHDAY"), nums("BYMONTH")
	loc := start.Location()
	at := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, start.Hour(), start.Minute(), start.Second(), 0, loc)
	}
	inMonth := func(y int, m time.Month) (l []time.Time) {
		last := time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
		switch {
		case len(monthDays) > 0:
			for _, d := range monthDays {
				if d < 0 {
					d += last + 1
				}
				if d >= 1 && d <= last {
					l = append(l, at(y, m, d))
				}
			}
		case len(by) > 0:
			for _, b := range by {
				hits := []time.Time{}
				for d := 1; d <= last; d++ {
					if t := at(y, m, d); t.Weekday() == b.day {
						hits = append(hits, t)
					}
				}
				switch {
				case b.n == 0:
					l = append(l, hits...)
				case b.n > 0 && b.n <= len(hits):
					l = append(l, hits[b.n-1])
				case b.n < 0 && -b.n <= len(hits):
					l = append(l, hits[len(hits)+b.n])
				}
			}
			if p := nums("BYSETPOS"); len(p) == 1 {
				slices.SortFunc(l, time.Time.Compare)
				switch n := p[0]; {
				case n > 0 && n <= len(l):
					l = l[n-1 : n]
				case n < 0 && -n <= len(l):
					l = l[len(l)+n : len(l)+n+1]
				default:
					l = nil
				}
			}
		default:
			if start.Day() <= last {
				l = append(l, at(y, m, start.Day()))
			}
		}
		slices.SortFunc(l, time.Time.Compare)
		return
	}
	out := []time.Time{}
	for i := 0; i < 20000; i += 1 {
		set := []time.Time{}
		var first time.Time
		switch r["FREQ"] {
		case "DAILY":
			first = at(start.Year(), start.Month(), start.Day()+i*step)
			if len(by) == 0 || slices.ContainsFunc(by, func(b wd) bool { return b.day == first.Weekday() }) {
				set = append(set, first)
			}
		case "WEEKLY":
			monday := start.Day() - (int(start.Weekday())+6)%7
			first = at(start.Year(), start.Month(), monday+i*step*7)
			if len(by) == 0 {
				set = append(set, at(start.Year(), start.Month(), start.Day()+i*step*7))
			}
			for d := range 7 {
				t := at(start.Year(), start.Month(), monday+i*step*7+d)
				if slices.ContainsFunc(by, func(b wd) bool { return b.day == t.Weekday() }) {
					set = append(set, t)
				}
			}
		case "MONTHLY":
			first = time.Date(start.Year(), start.Month()+time.Month(i*step), 1, 0, 0, 0, 0, loc)
			set = inMonth(first.Year(), first.Month())
		case "YEARLY":
			first = time.Date(start.Year()+i*step, 1, 1, 0, 0, 0, 0, loc)
			if len(months) == 0 {
				set = inMonth(first.Year(), start.Month())
			}
			for _, m := range months {
				if m >= 1 && m <= 12 {
					set = append(set, inMonth(first.Year(), time.Month(m))...)
				}
			}
		default:
			return []time.Time{start}
		}
		if first.After(end) {
			break
		}
		for _, t := range set {
			if t.Before(start) || len(months) > 0 && !slices.Contains(months, int(t.Month())) {
				continue
			}
			if t.After(end) || count > 0 && len(out) >= count {
				return out
			}
			out = append(out, t)
		}
	}
	return out
}
