package api

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func dd(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

// Periods keep the day of the month on which they began, also after a short month, and going forth and back meets again.
func TestPeriods(t *testing.T) {
	for _, c := range []struct {
		from, cycle string
		day         int
		want        string
	}{
		{"2027-01-31", "month", 31, "2027-02-28"}, {"2027-02-28", "month", 31, "2027-03-31"}, {"2028-01-30", "month", 30, "2028-02-29"},
		{"2026-12-15", "month", 15, "2027-01-15"}, {"2028-02-29", "year", 29, "2029-02-28"}, {"2026-06-30", "year", 30, "2027-06-30"},
	} {
		if got := after(dd(c.from), c.cycle, c.day).Format("2006-01-02"); got != c.want {
			t.Errorf("after %s, %s: %s, want %s", c.from, c.cycle, got, c.want)
		}
	}
	for day := 1; day <= 31; day++ {
		d := after(dd("2026-12-01"), "month", day)
		for i := 0; i < 40; i++ {
			n := after(d, "month", day)
			if !n.After(d) || days(d, n) < 28 || days(d, n) > 31 || !before(n, "month", day).Equal(d) {
				t.Fatalf("day %d: %s then %s, back %s", day, d, n, before(n, "month", day))
			}
			d = n
		}
	}
}

// The sum before the tax and the tax are the total, to the cent, whether the prices have the tax in them or not.
func TestTax(t *testing.T) {
	for _, c := range []struct {
		sum, rate, sub, tax, total float64
		included                   bool
	}{{100, 15, 100, 15, 115, false}, {115, 15, 100, 15, 115, true}, {49.99, 7.5, 49.99, 3.75, 53.74, false}, {10, 0, 10, 0, 10, true}, {0, 20, 0, 0, 0, false}} {
		if a, b, d := taxed([]billLine{{"x", 1, c.sum, c.sum}}, c.rate, c.included); a != c.sub || b != c.tax || d != c.total {
			t.Errorf("%v: %v %v %v", c, a, b, d)
		}
	}
	for i := 1; i < 5000; i++ {
		v := float64(i) / 100
		for _, r := range []float64{5, 7.7, 19, 25} {
			for _, in := range []bool{true, false} {
				if a, b, d := taxed([]billLine{{"x", 1, v, v}}, r, in); round2(a+b) != d || in && d != v {
					t.Fatalf("%v at %v%%: %v + %v is not %v", v, r, a, b, d)
				}
			}
		}
	}
}

func TestPlanLines(t *testing.T) {
	own, until := 40.0, dd("2027-03-01")
	p := &plan{Name: "Growth", Month: 100, Year: 1000, User: 10, Channel: 5, MaxUsers: 5, MaxChannels: 5}
	x := &sub{plan: p, Cycle: "month", Users: 7, Channels: 6}
	if got := sumOf(x.lines(dd("2027-01-01"), dd("2027-02-01"))); got != 125 {
		t.Errorf("month: %v", got)
	}
	x.Cycle = "year"
	if got := sumOf(x.lines(dd("2027-01-01"), dd("2028-01-01"))); got != 1000+240+60 {
		t.Errorf("year: %v", got)
	}
	x.Cycle, x.Own, x.Discount, x.DiscountUntil = "month", &own, 10, &until
	if got := sumOf(x.lines(dd("2027-02-01"), dd("2027-03-01"))); got != 58.5 {
		t.Errorf("own price and discount: %v", got)
	}
	if got := sumOf(x.lines(dd("2027-04-01"), dd("2027-05-01"))); got != 65 {
		t.Errorf("after the discount: %v", got)
	}
	x.Users, x.Channels = 2, 1 // fewer than the plan has costs the same
	if u, c := x.extra(); u != 0 || c != 0 {
		t.Errorf("extra: %d %d", u, c)
	}
}

func shine(hex string) float64 {
	l := 0.0
	for i, w := range []float64{.2126, .7152, .0722} {
		n, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		l += w * pow24(float64(n)/255)
	}
	return l
}

// Every colour that a company chooses stays readable: white on it in the light look, dark on it in the dark one.
func TestBrandColours(t *testing.T) {
	for _, c := range []string{"#ffff00", "#000000", "#ffffff", "#1f4fd1", "#b3261e", "#808080", "#00ffff"} {
		b := &look{Accent: c}
		if l := shine(b.onLight()); 1.05/(l+.05) < 4.4 {
			t.Errorf("%s on white: %s", c, b.onLight())
		}
		if l := shine(b.onDark()); (l+.05)/(shine("#10131c")+.05) < 4.4 {
			t.Errorf("%s in the dark: %s", c, b.onDark())
		}
	}
}

// A closed company reaches its plan and its invoices, and nothing else.
func TestClosed(t *testing.T) {
	for p := range openAnyway {
		if !strings.HasPrefix(p, "invoices.") && p != "self" && p != "" && p != helpPerm { // who is closed may still ask why
			t.Errorf("%s is open for closed companies", p)
		}
	}
}

func pow24(c float64) float64 {
	if c <= .04045 {
		return c / 12.92
	}
	return math.Pow((c+.055)/1.055, 2.4)
}
