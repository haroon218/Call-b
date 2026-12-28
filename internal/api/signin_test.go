package api

import (
	"testing"
	"time"
)

func TestRuleOver(t *testing.T) {
	now := time.Now()
	r := &signRule{Idle: 30, MaxDays: 7}
	for _, c := range []struct {
		start, last time.Duration
		over        bool
	}{{time.Hour, time.Minute, false}, {time.Hour, 50 * time.Minute, true}, {8 * 24 * time.Hour, time.Minute, true}, {6 * 24 * time.Hour, time.Minute, false}} {
		if got := r.over(now.Add(-c.start), now.Add(-c.last)); got != c.over {
			t.Errorf("started %v ago, seen %v ago: %v", c.start, c.last, got)
		}
	}
	var none *signRule
	if none.over(now.Add(-900*24*time.Hour), now.Add(-900*24*time.Hour)) {
		t.Error("without rules nothing ends")
	}
}

func TestNetOf(t *testing.T) {
	for in, want := range map[string]string{"203.0.113.7": "203.0.113.7/32", " 10.1.2.3/8 ": "10.0.0.0/8", "2001:db8::1": "2001:db8::1/128", "2001:db8::/32": "2001:db8::/32", "0.0.0.0/0": "", "::/0": "", "office": "", "10.0.0.0/33": "", "": ""} {
		if got, err := netOf(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestDeviceName(t *testing.T) {
	for in, want := range map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36 Edg/140.0": "Edge on Windows",
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Mobile Safari/537.36":     "Chrome on Android",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15": "Safari on Mac",
		"curl/8.5.0": "Another program", "": "Another program",
	} {
		if got := deviceName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestAddressOf(t *testing.T) {
	yes := func(e string) *wayPerson { return &wayPerson{Email: e, Verified: true} }
	for i, c := range []struct {
		w    signWay
		p    *wayPerson
		want string
	}{
		{signWay{Kind: "google"}, yes("a@gmail.com"), "a@gmail.com"},
		{signWay{Kind: "google"}, yes("a@example.com"), ""},
		{signWay{Kind: "google"}, &wayPerson{Email: "a@example.com", Verified: "true", Hosted: "example.com"}, "a@example.com"},
		{signWay{Kind: "google"}, &wayPerson{Email: "a@gmail.com"}, ""},
		{signWay{Kind: "microsoft"}, yes("a@example.com"), ""},
		{signWay{Kind: "microsoft", Company: 3}, &wayPerson{Login: "A@Example.com"}, "a@example.com"},
		{signWay{Kind: "oidc", Company: 3}, &wayPerson{Email: "a@example.com"}, ""},
		{signWay{Kind: "oidc", Company: 3, TrustEmail: true}, &wayPerson{Email: "a@example.com"}, "a@example.com"},
		{signWay{Kind: "oidc", TrustEmail: true}, yes("a@example.com"), ""},
		{signWay{Kind: "oidc", Company: 3, Domains: []string{"b.com"}}, yes("a@example.com"), ""},
		{signWay{Kind: "oidc", Company: 3}, yes("no address"), ""},
	} {
		if got := c.w.addressOf(c.p); got != c.want {
			t.Errorf("%d: %q, want %q", i, got, c.want)
		}
	}
}
