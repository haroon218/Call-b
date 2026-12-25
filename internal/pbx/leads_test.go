package pbx

import (
	"reflect"
	"testing"
	"time"
)

func TestAfter(t *testing.T) {
	c := func(alt string) *campaign {
		return &campaign{Attempts: 2, Retry: 60, Alt: alt, Recycle: map[string]int{"busy": 10}, Tries: map[string]int{"machine": 1}}
	}
	// run calls a person with these results and writes down which number was called, and how it went on.
	run := func(c *campaign, l *lead, results ...string) (got []string) {
		for _, r := range results {
			l.begin(c)
			n := l.number()
			st, wait := l.after(c, r)
			got = append(got, n+" "+st+" "+time.Duration(int64(wait)*int64(time.Minute)).String())
			if st != "pending" {
				break
			}
		}
		return
	}
	p := func() *lead { return &lead{phone: "1", alts: []string{"2", "3"}} }
	for _, x := range []struct {
		name    string
		alt     string
		results []string
		want    []string
	}{
		{"only the first number", "off", []string{"no_answer", "no_answer"}, []string{"1 pending 1h0m0s", "1 failed 1h0m0s"}},
		{"busy waits less", "off", []string{"busy", "answered"}, []string{"1 pending 10m0s", "1 done 1h0m0s"}},
		{"the others right after", "next", []string{"no_answer", "busy", "no_answer", "no_answer", "no_answer", "no_answer"}, []string{"1 pending 0s", "2 pending 0s", "3 pending 1h0m0s", "1 pending 0s", "2 pending 0s", "3 failed 1h0m0s"}},
		{"the others at the end", "after", []string{"no_answer", "no_answer", "no_answer", "answered"}, []string{"1 pending 1h0m0s", "1 pending 1h0m0s", "2 pending 1h0m0s", "2 done 1h0m0s"}},
		{"a machine only once", "after", []string{"machine", "machine", "machine"}, []string{"1 pending 1h0m0s", "2 pending 1h0m0s", "3 failed 1h0m0s"}},
		{"a wrong number goes away", "next", []string{"bad_number", "no_answer", "no_answer", "answered"}, []string{"1 pending 0s", "2 pending 0s", "3 pending 1h0m0s", "2 done 1h0m0s"}},
		{"a wrong number without others", "off", []string{"bad_number"}, []string{"1 failed 1h0m0s"}},
		{"nobody free: call again soon", "next", []string{"abandoned"}, []string{"1 pending 30m0s"}},
	} {
		if got := run(c(x.alt), p(), x.results...); !reflect.DeepEqual(got, x.want) {
			t.Errorf("%s:\n got %v\nwant %v", x.name, got, x.want)
		}
	}
	l := p()
	l.begin(c("off"))
	if l.after(c("off"), "no_balance"); l.attempts != 0 || l.calls != 0 {
		t.Error("a call that never left is not a try")
	}
}

func TestSplit(t *testing.T) {
	done, total := map[int64]int{}, map[int64]int{}
	for range 100 { // one call at a time
		for id, n := range split(1, map[int64]int{1: 70, 2: 30, 3: 0}, done) {
			done[id] += n
			total[id] += n
		}
	}
	if total[1] != 70 || total[2] != 30 || total[3] != 0 {
		t.Errorf("shares are %v", total)
	}
	if got := split(10, map[int64]int{1: 50, 2: 50}, map[int64]int{1: 4}); got[1] != 3 || got[2] != 7 {
		t.Errorf("the one behind catches up: %v", got)
	}
	if len(split(5, nil, nil)) != 0 {
		t.Error("nothing to share")
	}
}

func TestVerdict(t *testing.T) {
	now := time.Date(2027, 3, 1, 23, 30, 0, 0, time.UTC) // 2 March in Karachi
	c := &campaign{TZ: "UTC", PerDay: 2}
	rules := []*rule{{Name: "Everywhere", Week: 7}, {Name: "Pakistan", Prefixes: []string{"92"}, Day: 1}}
	for _, x := range []struct {
		f    facts
		want string
	}{{facts{number: "923", blocked: true}, "dnc"}, {facts{number: "923", talking: true}, "talking"}, {facts{number: "1212", mine: 2}, "day"}, {facts{number: "1212", mine: 1, day: 5}, ""}, {facts{number: "923", day: 1}, "day"}, {facts{number: "1212", week: 7}, "week"}, {facts{number: "923"}, ""}} {
		if got, _ := c.verdict(x.f, rules, now); got != x.want {
			t.Errorf("%+v: %q, want %q", x.f, got, x.want)
		}
	}
	if _, until := c.verdict(facts{number: "923", day: 1, zone: "Asia/Karachi"}, rules, now); until.UTC().Format("02 15:04") != "02 19:00" {
		t.Errorf("the next day begins at midnight of the customer, not %s", until.UTC())
	}
}

func TestRule(t *testing.T) {
	r := &rule{Prefixes: []string{"1"}, Days: []int32{1, 2, 3, 4, 5}, From: "08:00", To: "21:00", Off: []string{"12-25"}}
	at := func(s string) time.Time { x, _ := time.Parse("2006-01-02 15:04", s); return x }
	for _, x := range []struct {
		at, zone string
		want     bool
	}{{"2027-01-04 14:00", "America/New_York", true}, {"2027-01-04 14:00", "America/Los_Angeles", false}, {"2027-01-04 14:00", "America/New_York|America/Los_Angeles", false}, {"2027-01-04 14:00", "", true}, {"2027-01-03 18:00", "America/New_York", false}, {"2028-12-25 18:00", "America/New_York", false}} {
		if got := r.open(at(x.at), x.zone, "UTC"); got != x.want {
			t.Errorf("%s in %q: %v", x.at, x.zone, got)
		}
	}
	if !r.fits("1212") || r.fits("44") {
		t.Error("prefixes")
	}
}

func TestNearest(t *testing.T) {
	if got := nearest([]string{"922135550100", "+12125550100", "13105550100"}, "12129990000"); got != "+12125550100" {
		t.Error(got)
	}
}
