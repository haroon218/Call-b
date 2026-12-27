package api

import (
	"fmt"
	"testing"
)

func TestPageTest(t *testing.T) {
	for _, c := range []struct {
		va, vb, la, lb int
		days           float64
		won            string
	}{
		{500, 500, 20, 60, 8, "b"}, {500, 500, 60, 20, 8, "a"}, {500, 500, 30, 33, 8, ""}, // clear, clear, not clear
		{500, 500, 20, 60, 2, ""}, {90, 400, 1, 80, 9, ""}, // a week, and enough visits
		{500, 500, 30, 33, 61, "a"}, {20, 20, 1, 9, 61, "a"}, {0, 0, 0, 0, 0, ""}, {100, 100, 0, 0, 10, ""},
	} {
		x := pageTest{VA: c.va, VB: c.vb, LA: c.la, LB: c.lb, Days: c.days}
		if won, say := x.verdict(); won != c.won || say == "" {
			t.Errorf("%+v: %q %q, sure %.3f", c, won, say, x.chance())
		}
	}
	for _, share := range []int{5, 50, 80} { // the share is kept, and the same person sees the same version
		n := 0
		for i := range 20000 {
			ip := fmt.Sprintf("10.%d.%d.7", i/250, i%250)
			v := versionFor(9, share, ip, "Mozilla")
			if v != versionFor(9, share, ip, "Mozilla") {
				t.Fatal("not the same version")
			}
			if v == "b" {
				n++
			}
		}
		if got := float64(n) / 200; got < float64(share)-1.5 || got > float64(share)+1.5 {
			t.Errorf("%d percent wanted, %.1f got", share, got)
		}
	}
}
