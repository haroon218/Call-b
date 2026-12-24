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

func TestSpecialDays(t *testing.T) {
	w := map[string][][2]string{}
	for d := '1'; d <= '7'; d++ {
		w[string(d)] = [][2]string{{"09:00", "18:00"}}
	}
	h := New("Asia/Karachi", w, []string{"2026-12-25 # Christmas", "12-24 09:00-13:00 # Half day", "12-30..01-02", "12-31 10:00-12:00", "nonsense"})
	at := func(s string) time.Time { x, _ := time.ParseInLocation("2006-01-02 15:04", s, h.Loc); return x }
	for s, want := range map[string]bool{"2026-12-23 17:00": true, "2026-12-24 12:59": true, "2026-12-24 13:00": false, "2026-12-25 10:00": false, "2027-12-25 10:00": true, "2026-12-30 10:00": false,
		"2027-01-02 10:00": false, "2027-01-03 10:00": true, "2026-12-31 11:00": true, "2026-12-31 13:00": false} {
		if h.Open(at(s)) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
	if got := h.Add(at("2026-12-24 12:00"), 2*time.Hour); !got.Equal(at("2026-12-26 10:00")) {
		t.Errorf("time counts over a half day and a holiday: %v", got)
	}
	now := time.Now()
	for s, want := range map[string]bool{"now open": true, "now closed": false, "now open " + now.Add(time.Minute).UTC().Format(time.RFC3339): true, "now open " + now.Add(-time.Minute).UTC().Format(time.RFC3339): false} {
		if New("UTC", nil, []string{s}).Open(now) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
	for _, s := range []string{"2026-13-01", "12-24 13:00-09:00", "2026-12-25..12-26", "2026-12-26..2026-12-25", "", "now open", "12-24 25:00-26:00"} {
		if _, ok := Parse(s); ok {
			t.Errorf("%q must not pass", s)
		}
	}
}

func TestNext(t *testing.T) {
	h := New("UTC", map[string][][2]string{"4": {{"09:00", "13:00"}, {"13:00", "18:00"}}, "5": {{"22:00", "02:00"}}}, []string{"2026-12-31 # Closed", "now closed"})
	for _, x := range [][2]string{{"2026-12-24T08:00:00Z", "2026-12-24T09:00:00Z"}, {"2026-12-24T10:00:00Z", "2026-12-24T18:00:00Z"}, {"2026-12-26T01:00:00Z", "2026-12-26T02:00:00Z"}, {"2026-12-26T03:00:00Z", "2027-01-01T22:00:00Z"}} {
		at, _ := time.Parse(time.RFC3339, x[0])
		if got := h.Next(at).Format(time.RFC3339); got != x[1] {
			t.Errorf("after %s: %s, want %s", x[0], got, x[1])
		}
	}
	if all := New("UTC", map[string][][2]string{"1": {{"00:00", "24:00"}}, "2": {{"00:00", "24:00"}}, "3": {{"00:00", "24:00"}}, "4": {{"00:00", "24:00"}}, "5": {{"00:00", "24:00"}}, "6": {{"00:00", "24:00"}}, "7": {{"00:00", "24:00"}}}, nil); !all.Next(time.Now()).IsZero() {
		t.Error("always open has no next change")
	}
}
