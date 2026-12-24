package hours

import (
	"testing"
	"time"
)

func TestHours(t *testing.T) {
	h := New("Asia/Karachi", map[string][][2]string{"1": {{"14:00", "18:00"}, {"09:00", "13:00"}}, "2": {{"09:00", "18:00"}}, "5": {{"22:00", "02:00"}}}, []string{"2026-12-29"})
	at := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, h.Loc)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for s, want := range map[string]bool{"2026-12-28 09:00": true, "2026-12-28 13:00": false, "2026-12-28 14:30": true, "2026-12-29 10:00": false, "2026-12-26 01:59": true, "2026-12-26 02:00": false} {
		if h.Open(at(s)) != want {
			t.Errorf("open at %s: not %v", s, want)
		}
	}
	for _, c := range []struct {
		from string
		d    time.Duration
		want string
	}{{"2026-12-28 09:00", time.Hour, "2026-12-28 10:00"}, {"2026-12-28 12:30", time.Hour, "2026-12-28 14:30"}, {"2026-12-27 12:00", 30 * time.Minute, "2026-12-28 09:30"},
		{"2026-12-28 17:30", time.Hour, "2027-01-01 22:30"}, {"2026-12-26 01:30", time.Hour, "2026-12-28 09:30"}} {
		if g := h.Add(at(c.from), c.d); !g.Equal(at(c.want)) {
			t.Errorf("%s + %s = %s, want %s", c.from, c.d, g, c.want)
		}
	}
	if d := h.Between(at("2026-12-28 12:00"), at("2027-01-01 23:00")); d != 6*time.Hour {
		t.Errorf("between: %s", d)
	}
	if d := (*Hours)(nil).Add(at("2026-12-28 09:00"), time.Hour); !d.Equal(at("2026-12-28 10:00")) {
		t.Error("without hours, all time counts")
	}
}
