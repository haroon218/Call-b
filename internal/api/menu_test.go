package api

import (
	"strings"
	"testing"
)

// Every company sees each page once, in groups that stay together, and lines where its calls are.
func TestMenuFor(t *testing.T) {
	at := func(l []MenuItem, k string) string {
		for _, m := range l {
			if m.Key == k {
				return m.Group + "/" + m.Part
			}
		}
		return ""
	}
	for _, c := range []struct{ mods, key, want string }{
		{"calls telephony flows", "trunks", "Call centre/Lines"}, {"calls telephony flows", "flows", "Call centre/Call flows"}, {"calls telephony flows", "r-lines", "Call centre/Reports"},
		{"telephony flows", "trunks", "Phone system/Lines"}, {"telephony flows", "queues", ""}, {"flows", "flows", "Phone system/Call flows"}, {"flows", "trunks", ""},
		{"dialer", "trunks", "Auto dialer/Lines"}, {"dialer", "queues", "Auto dialer/Queues"}, {"dialer", "extensions", "Auto dialer/Phones"}, {"dialer", "flows", ""},
		{"robocall", "trunks", "Orders/Lines"}, {"robocall", "numbers", "Orders/Lines"}, {"robocall", "extensions", ""}, {"robocall", "calls", "Orders/Calls"}, {"robocall", "r-lines", "Orders/Reports"},
		{"crm", "trunks", ""}, {"crm", "hours", "Settings/Company"}, {"crm", "payments", "Orders/Payments"}, {"meta", "chat-orders", "Messages/Selling in chats"}, {"meta ai", "chat-orders", "AI/Selling in chats"},
		{"meta calls telephony flows", "wa-calls", "Messages/WhatsApp calls"}, {"meta", "wa-calls", ""}, {"reports", "calls", "Call centre/Live"},
		{"outreach", "robo-calls", "Marketing/Campaigns"}, {"outreach", "trunks", "Marketing/Lines"}, {"outreach", "contacts", "Marketing/People"}, {"outreach crm", "contacts", "Sales/"}, {"outreach", "segments", "Marketing/People"}, {"outreach", "points", "Marketing/People"}, {"crm", "points", "Sales/Setup"}, {"crm", "customer-value", "Sales/Customers"}, {"robocall", "customer-value", "Orders/Customers"}, {"robocall", "points", ""}, {"crm", "r-customer-value", "Sales/Reports"}, {"outreach crm", "points", "Marketing/People"}, {"outreach", "broadcasts", ""},
	} {
		mods := map[string]bool{}
		for _, m := range strings.Fields(c.mods) {
			mods[m] = true
		}
		l := (&Ident{Company: 1, Modules: mods}).menuFor()
		if got := at(l, c.key); got != c.want {
			t.Errorf("%s: %s is in %q, want %q", c.mods, c.key, got, c.want)
		}
		seen, last := map[string]bool{}, map[string]string{}
		for i, m := range l {
			if seen["k"+m.Key] {
				t.Errorf("%s: %s twice", c.mods, m.Key)
			}
			seen["k"+m.Key] = true
			if i > 0 && l[i-1].Group != m.Group && seen["g"+m.Group] {
				t.Errorf("%s: the group %s is torn apart", c.mods, m.Group)
			}
			if last[m.Group] == "Reports" && m.Part != "Reports" {
				t.Errorf("%s: %s comes after the reports of %s", c.mods, m.Key, m.Group)
			}
			seen["g"+m.Group], last[m.Group] = true, m.Part
		}
	}
	l := arrange([]MenuItem{{Key: "a", Group: "x"}, {Key: "b", Group: "x"}, {Key: "c", Group: "y"}, {Key: "new", Group: "x"}}, []string{"c", "b", "a"}, func(m MenuItem) bool { return true })
	if l[0].Key != "b" || l[1].Key != "a" || l[2].Key != "new" || l[3].Key != "c" {
		t.Errorf("order of the role: %v", l)
	}
}
