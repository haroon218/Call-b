package api

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
		{"outreach", "robo-calls", "Marketing/Campaigns"}, {"outreach", "trunks", "Marketing/Lines"}, {"outreach", "contacts", "Marketing/People"}, {"outreach crm", "contacts", "Sales/"}, {"outreach", "segments", "Marketing/People"}, {"outreach", "points", "Marketing/People"}, {"crm", "points", "Sales/Setup"}, {"crm", "customer-value", "Sales/Customers"}, {"robocall", "customer-value", "Orders/Customers"}, {"robocall", "points", ""}, {"crm", "r-customer-value", "Sales/Reports"}, {"outreach crm", "points", "Marketing/People"}, {"outreach", "broadcasts", ""}, {"outreach", "events", "Marketing/Events"}, {"meta", "event-door", "Marketing/Events"}, {"crm", "events", ""}, {"outreach", "r-events", "Marketing/Reports"}, {"outreach", "payments", "Orders/Payments"}, {"webchat", "inbox", "Messages/"}, {"webchat", "web-chats", "Messages/Website"}, {"webchat", "wa-numbers", ""}, {"webchat", "r-webchat", "Messages/Reports"}, {"outreach", "inbox", "Messages/"}, {"outreach", "web-chats", ""}, {"meta", "web-chats", ""},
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

// Every report can go out as a file and by email.
func TestReportShapes(t *testing.T) {
	for _, m := range Menu {
		if k, ok := strings.CutPrefix(m.Path, "/reports/"); ok && !strings.Contains(k, "/") && repShapes[k] == nil {
			t.Errorf("the report %s (%s) has no shape", k, m.Label)
		}
		if k, ok := strings.CutPrefix(m.Path, "/reports/"); ok && !strings.Contains(k, "/") && reportModule[k] == "" {
			t.Errorf("the report %s belongs to no module", k)
		}
	}
}

// A kind that nobody knows is not written and nobody hears of it: the text of an event was lost that way.
func TestFieldKinds(t *testing.T) {
	known := []string{"text", "long", "phone", "email", "enum", "secret", "ts", "date", "time", "int", "num", "ref", "bool", "json", "tags", "ints", "refs", "virtual"}
	for k, r := range resources {
		for _, f := range r.Fields {
			if !slices.Contains(known, f.Kind) {
				t.Errorf("%s.%s has the unknown kind %q", k, f.Name, f.Kind)
			}
		}
	}
}

// A notice that we send leads to a page that exists.
func TestNoticePages(t *testing.T) {
	pages := map[string]bool{}
	for _, m := range Menu {
		pages[m.Path] = true
	}
	files, _ := filepath.Glob("*.go")
	link, n := regexp.MustCompile(`tellPeople\(.*"(/[a-z][a-z0-9-]*)`), 0
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, l := range strings.Split(string(b), "\n") {
			if m := link.FindStringSubmatch(l); m != nil {
				if n++; !pages[m[1]] {
					t.Errorf("%s: there is no page %s", f, m[1])
				}
			}
		}
	}
	if n < 15 {
		t.Errorf("only %d notices found", n)
	}
}
