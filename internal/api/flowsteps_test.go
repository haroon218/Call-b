package api

import "testing"

// A step of a call flow is offered when the company has the module of the list that it points to.
func TestStepOn(t *testing.T) {
	who := func(mods ...string) *Ident {
		id := &Ident{Modules: map[string]bool{}}
		for _, m := range mods {
			id.Modules[m] = true
		}
		return id
	}
	all := who("crm", "calls", "telephony", "flows", "dialer", "robocall", "meta", "ai", "reports")
	for typ, res := range stepNeeds {
		if resources[res] == nil {
			t.Errorf("%s points to an unknown list %s", typ, res)
		}
		if !all.stepOn(typ) {
			t.Errorf("%s is hidden from a company with every module", typ)
		}
	}
	for _, c := range []struct {
		id  *Ident
		typ string
		on  bool
	}{{who("flows"), "say", true}, {who("flows"), "hours", true}, {who("flows"), "extension", true}, {who("flows"), "queue", false}, {who("flows"), "ticket", false}, {who("flows"), "order", false},
		{who("flows", "calls"), "queue", true}, {who("flows", "calls"), "ai", false}, {who("flows", "calls", "ai"), "ai", true}, {who("flows", "crm"), "ticket", true}, {who("flows", "robocall"), "order", true}} {
		if got := c.id.stepOn(c.typ); got != c.on {
			t.Errorf("%v: step %s offered %v, want %v", c.id.Modules, c.typ, got, c.on)
		}
	}
}
