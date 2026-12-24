package api

import (
	"testing"
	"time"

	"github.com/haroon218/call-b/internal/hours"
)

func TestTicketClock(t *testing.T) {
	at := func(s string) time.Time { x, _ := time.Parse("2006-01-02 15:04", s); return x }
	week := map[string][][2]string{}
	for _, d := range []string{"1", "2", "3", "4", "5"} {
		week[d] = [][2]string{{"09:00", "17:00"}}
	}
	h := hours.New("UTC", week, nil)
	g := &ticketTarget{Hold: true, time: ticketTime{First: 2, Next: 4, Solve: 10}}
	fri := at("2026-12-18 16:00") // a Friday, one hour before the end of the day
	x := &ticket{Status: "open", FirstNeed: true, Created: fri, StatusAt: fri, ClockAt: &fri}
	d, _ := x.clock(g, h, fri)
	if d["first"] != at("2026-12-21 10:00") || d["solve"] != at("2026-12-22 10:00") || len(d) != 2 {
		t.Fatal("over the weekend", d)
	}
	// Answered on Monday at 11, one hour late. Then the customer must answer until Tuesday at 15.
	ans := at("2026-12-21 11:00")
	x.FirstAt, x.Status, x.StatusAt = &ans, "waiting", ans
	if d, _ = x.clock(g, h, ans); len(d) != 0 || x.Worked != 3*3600 || x.ClockAt != nil || len(x.Late) != 1 {
		t.Fatal("waiting", d, x.Worked, x.Late)
	}
	back := at("2026-12-22 15:00")
	x.Status, x.StatusAt, x.AskedAt = "open", back, &back
	if d, _ = x.clock(g, h, back); d["next"] != at("2026-12-23 11:00") || d["solve"] != at("2026-12-23 14:00") {
		t.Fatal("goes on", d)
	}
	// On hold, only the target of the solution stands still.
	x.Status, x.StatusAt = "hold", at("2026-12-22 16:00")
	if d, _ = x.clock(g, h, back); d["next"].IsZero() || len(d) != 1 || x.Worked != 4*3600 {
		t.Fatal("hold", d, x.Worked)
	}
	if d, _ = x.clock(nil, nil, back); len(d) != 0 {
		t.Fatal("no target", d)
	}
}
