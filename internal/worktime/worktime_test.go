package worktime

import (
	"testing"
	"time"
)

var khi, _ = time.LoadLocation("Asia/Karachi")

func at(s string, loc *time.Location) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		panic(err)
	}
	return t
}

func w(a, b string, l ...Break) Work { return Work{at(a, khi), at(b, khi), l} }
func br(a, b string, paid bool, most int) Break {
	return Break{at(a, khi), at(b, khi), paid, most}
}

func TestDay(t *testing.T) {
	r := Rules{Day: 480, Double: 600, DayRate: 150, DoubleRate: 200, WeekRate: 150}
	for _, x := range []struct {
		name string
		r    Rules
		w    Work
		want Sum
	}{
		{"plain", r, w("2026-03-02 09:00", "2026-03-02 17:00"), Sum{Here: 480, Paid: 480, Normal: 480}},
		{"unpaid lunch", r, w("2026-03-02 09:00", "2026-03-02 17:30", br("2026-03-02 13:00", "2026-03-02 13:30", false, 0)), Sum{Here: 510, Rest: 30, Paid: 480, Normal: 480}},
		{"a paid break that is too long", r, w("2026-03-02 09:00", "2026-03-02 17:00", br("2026-03-02 11:00", "2026-03-02 11:25", true, 15)), Sum{Here: 480, Rest: 25, Paid: 470, Normal: 470}},
		{"both steps of overtime", r, w("2026-03-02 08:00", "2026-03-02 19:00"), Sum{Here: 660, Paid: 660, Normal: 480, Over: 120, Double: 60}},
		{"break taken off", Rules{RestAfter: 360, Rest: 30}, w("2026-03-02 09:00", "2026-03-02 16:00", br("2026-03-02 12:00", "2026-03-02 12:10", false, 0)), Sum{Here: 420, Rest: 10, Taken: 20, Paid: 390, Normal: 390}},
		{"short day keeps its time", Rules{RestAfter: 360, Rest: 30}, w("2026-03-02 09:00", "2026-03-02 14:00"), Sum{Here: 300, Paid: 300, Normal: 300}},
		{"night over midnight, with a break in it", Rules{NightFrom: 22 * 60, NightTo: 6 * 60}, w("2026-03-02 20:00", "2026-03-03 04:00", br("2026-03-03 00:00", "2026-03-03 00:30", false, 0)), Sum{Here: 480, Rest: 30, Paid: 450, Normal: 450, Night: 330}},
		{"night that began the day before", Rules{NightFrom: 22 * 60, NightTo: 6 * 60}, w("2026-03-02 05:00", "2026-03-02 13:00"), Sum{Here: 480, Paid: 480, Normal: 480, Night: 60}},
		{"breaks that overlap count once", Rules{}, w("2026-03-02 09:00", "2026-03-02 17:00", br("2026-03-02 12:00", "2026-03-02 13:00", false, 0), br("2026-03-02 12:30", "2026-03-02 13:10", false, 0)), Sum{Here: 480, Rest: 70, Paid: 410, Normal: 410}},
	} {
		_, got := x.r.Weekly([]Work{x.w}, khi, nil)
		if got != x.want {
			t.Errorf("%s: %+v, not %+v", x.name, got, x.want)
		}
	}
}

func TestRound(t *testing.T) {
	in, out := at("2026-03-02 08:53", khi), at("2026-03-02 17:08", khi)
	for how, want := range map[string][2]string{"near": {"09:00", "17:15"}, "person": {"08:45", "17:15"}, "company": {"09:00", "17:00"}} {
		r := Rules{Round: 15, How: how}
		if a, b := r.Clock(in, true, khi).Format("15:04"), r.Clock(out, false, khi).Format("15:04"); a != want[0] || b != want[1] {
			t.Errorf("%s: %s to %s, not %v", how, a, b, want)
		}
	}
	if a := (Rules{Round: 15, How: "company"}).Clock(at("2026-03-02 09:00", khi), true, khi).Format("15:04"); a != "09:00" {
		t.Error("a time on the step stays", a)
	}
}

func TestWeek(t *testing.T) {
	r := Rules{Day: 540, Week: 2400, DayRate: 150, WeekRate: 125, FreeExtra: 100}
	l := []Work{}
	for _, d := range []string{"02", "03", "04", "05", "06"} {
		l = append(l, w("2026-03-"+d+" 09:00", "2026-03-"+d+" 18:30")) // nine and a half hours each
	}
	days, s := r.Weekly(l, khi, map[string]bool{"2026-03-04": true})
	if len(days) != 5 || s.Paid != 2850 || s.Over != 150 || s.Week != 300 || s.Normal != 2400 || s.Free != 570 || days[4].Week != 300 {
		t.Errorf("%+v %+v", s, days)
	}
	if p := r.Pay(s, 600); p != 10*(2400+150*1.5+300*1.25+570) {
		t.Error("pay", p)
	}
	// two stays on one day make one day
	if days, s = (Rules{Day: 480}).Weekly([]Work{w("2026-03-02 14:00", "2026-03-02 20:00"), w("2026-03-02 08:00", "2026-03-02 12:00")}, khi, nil); len(days) != 1 || s.Over != 120 {
		t.Errorf("%+v", days)
	}
}

// When the clocks change, the hours are the real ones.
func TestSummer(t *testing.T) {
	de, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	_, s := Rules{NightFrom: 23 * 60, NightTo: 6 * 60}.Weekly([]Work{{From: at("2026-03-28 22:00", de), To: at("2026-03-29 06:00", de)}}, de, nil)
	if s.Paid != 420 || s.Night != 360 {
		t.Errorf("%+v", s)
	}
}

func TestMonday(t *testing.T) {
	for _, x := range []struct {
		d     string
		first int
		want  string
	}{{"2026-03-08 23:00", 1, "2026-03-02"}, {"2026-03-02 00:00", 1, "2026-03-02"}, {"2026-03-08 01:00", 7, "2026-03-08"}, {"2026-03-05 01:00", 6, "2026-02-28"}} {
		if g := Monday(at(x.d, khi), x.first, khi).Format("2006-01-02"); g != x.want {
			t.Errorf("%s from %d: %s, not %s", x.d, x.first, g, x.want)
		}
	}
}
