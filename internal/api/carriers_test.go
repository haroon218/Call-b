package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

func TestNumberList(t *testing.T) {
	for in, want := range map[string]string{
		"+92 21 3555 0100":                       "922135550100",
		"922135550100-922135550103":              "922135550100 922135550101 922135550102 922135550103",
		"922135550199-201\n922135550100":         "922135550199 922135550200 922135550201 922135550100",
		"+92-21-3555-0100, (021) 3555 0101":      "922135550100 02135550101",
		"0211111-0211113, 0211112; 922135550100": "0211111 0211112 0211113 922135550100",
	} {
		got, err := numberList(in)
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "abc", "12", "922135550100-922135559999", "922135550105-922135550100"} {
		if got, err := numberList(in); err == nil {
			t.Errorf("%q was accepted: %v", in, got[:min(3, len(got))])
		}
	}
}

func TestCarriers(t *testing.T) {
	e := setup(t)
	e.s.PBX = pbx.New(e.s.Cfg, e.d, hub.New(), e.s.Box)
	boss, a, b := e.super(), e.login(e.tag+"-0@t.test"), e.login(e.tag+"-1@t.test")
	id := func(m map[string]any) int64 { return int64(m["id"].(float64)) }
	c1 := id(e.must(boss, "POST", "/api/r/shared_trunks", M{"name": "One " + e.tag, "host": "one.invalid", "mode": "ip", "everyone": false, "number_format": "national", "country_code": "92"}))
	c2 := id(e.must(boss, "POST", "/api/r/shared_trunks", M{"name": "Two " + e.tag, "host": "two.invalid", "mode": "ip", "everyone": false, "number_format": "plus", "tech_prefix": "77#"}))
	rules := []int64{}
	t.Cleanup(func() {
		for _, r := range rules {
			e.must(boss, "DELETE", fmt.Sprintf("/api/r/prefixes/%d", r), nil)
		}
		for _, c := range []int64{c1, c2} {
			e.d.Sys.Exec(context.Background(), "DELETE FROM numbers WHERE trunk_id=$1", c)
			e.must(boss, "DELETE", fmt.Sprintf("/api/r/shared_trunks/%d", c), nil)
		}
	})
	rule := func(in M) { rules = append(rules, id(e.must(boss, "POST", "/api/r/prefixes", in))) }
	way := func(tok, number string) string { // the numbers as they are sent, or the reason
		out := []string{}
		for _, x := range e.must(tok, "POST", "/api/telephony/health/route", M{"number": number})["steps"].([]any) {
			m := x.(map[string]any)
			if strings.Contains(m["trunk"].(string), e.tag) {
				s := m["trunk"].(string)[:3] + " " + m["send"].(string)
				if strings.Contains(m["reason"].(string), "not allowed") {
					s = "barred"
				}
				out = append(out, s)
			}
		}
		return strings.Join(out, ", ")
	}
	want := func(tok, number, w string) {
		t.Helper()
		if g := way(tok, number); g != w {
			t.Errorf("%s goes %q, want %q", number, g, w)
		}
	}
	want(a, "03001234567", "")
	allow := fmt.Sprintf("/api/platform/carriers/%d/companies", c1)
	e.must(boss, "PUT", allow, M{"everyone": false, "companies": []int64{e.a}})
	e.must(boss, "PUT", fmt.Sprintf("/api/platform/carriers/%d/companies", c2), M{"everyone": false, "companies": []int64{e.a, e.b}})
	sees := func(tok string) string {
		n := []string{}
		for _, r := range e.must(tok, "GET", "/api/r/trunks", nil)["rows"].([]any) {
			if s := r.(map[string]any)["name"].(string); strings.Contains(s, e.tag) {
				n = append(n, s[:3])
			}
		}
		return strings.Join(n, " ")
	}
	if g := sees(a) + "|" + sees(b); g != "One Two|Two" {
		t.Error("companies see", g)
	}
	want(a, "+92 300 1234567", "One 03001234567, Two 77#+923001234567")
	want(b, "+92 300 1234567", "Two 77#+923001234567")
	want(a, "0044 20 7946 0000", "One 00442079460000, Two 77#+442079460000")
	// the first digits choose the carrier, also when people dial without the country code
	rule(M{"prefix": "+92300", "name": "Mobilink", "action": "route", "trunk_id": c2, "strip_digits": 2, "prepend": "0"})
	want(a, "03001234567", "Two 77#03001234567")
	want(a, "03211234567", "One 03211234567, Two 77#+923211234567")
	// closed for everyone, open for one company
	rule(M{"prefix": "0092 900", "name": "Premium", "action": "block"})
	want(a, "09001234567", "barred, barred")
	rule(M{"prefix": "92900", "action": "allow", "company_id": e.a})
	want(a, "09001234567", "One 09001234567, Two 77#+929001234567")
	want(b, "09001234567", "barred")
	// an own route is stronger
	e.must(a, "POST", "/api/r/outbound_routes", M{"name": "All", "trunk_id": c1, "prefix": "92"})
	want(a, "03001234567", "One 03001234567")
	// numbers
	r := e.must(boss, "POST", "/api/platform/numbers/add", M{"numbers": "9299900" + "01-03", "trunk_id": c1, "company_id": e.a})
	if r["added"] != 3.0 {
		t.Error(r)
	}
	if r = e.must(boss, "POST", "/api/platform/numbers/add", M{"numbers": "929990001\n929990009", "trunk_id": c1}); r["added"] != 1.0 || r["known"] != 1.0 {
		t.Error(r)
	}
	d := e.must(boss, "GET", fmt.Sprintf("/api/platform/carriers/%d", c1), nil)
	if len(d["numbers"].([]any)) != 4 {
		t.Error(d["numbers"])
	}
	first := id(d["numbers"].([]any)[0].(map[string]any))
	e.must(boss, "POST", "/api/platform/numbers/assign", M{"ids": []int64{first}, "company_id": e.b})
	if n := e.must(b, "GET", "/api/r/numbers", nil)["rows"].([]any); len(n) != 1 {
		t.Error("company b has", n)
	}
	// a company cannot help itself
	e.deny(403, a, "GET", fmt.Sprintf("/api/platform/carriers/%d", c1), nil)
	e.deny(403, a, "PUT", allow, M{"everyone": true})
	for _, x := range []string{"prefixes", "shared_trunks"} {
		if c, _ := e.do(a, "GET", "/api/r/"+x, nil); c != 404 && c != 403 {
			t.Errorf("a company reads %s: %d", x, c)
		}
	}
	for _, q := range []string{"INSERT INTO trunk_companies(trunk_id,company_id) VALUES($1,$2)", "INSERT INTO prefixes(trunk_id,company_id,action) VALUES($1,$2,'route')"} {
		if err := e.d.Tenant(context.Background(), e.b, func(tx pgx.Tx) error { _, err := tx.Exec(context.Background(), q, c1, e.b); return err }); err == nil {
			t.Error("the tenant role may write:", q)
		}
	}
	e.deny(400, boss, "POST", "/api/r/prefixes", M{"prefix": "92", "action": "route"})
	e.deny(400, boss, "POST", "/api/r/shared_trunks", M{"name": "x", "host": "x.invalid", "mode": "ip", "number_format": "national"})
}
