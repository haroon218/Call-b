package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

func (e *env) super() string {
	if _, err := e.d.Sys.Exec(context.Background(), "INSERT INTO users(name,email,password_hash,is_super) VALUES('Root',$1,$2,true)", e.tag+"-super@t.test", secure.HashPassword(pass)); err != nil {
		e.t.Fatal(err)
	}
	return e.login(e.tag + "-super@t.test")
}

func TestBilling(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	root, adm := e.super(), e.login(e.tag+"-0@t.test")
	deck := func(kind, cur string) float64 {
		id := e.must(root, "POST", "/api/r/rate_decks", M{"name": e.tag + kind + cur, "kind": kind, "currency": cur})["id"].(float64)
		t.Cleanup(func() { e.d.Sys.Exec(ctx, "DELETE FROM rate_decks WHERE id=$1", int64(id)) })
		return id
	}
	price, cost, pkr := deck("price", "USD"), deck("cost", "USD"), deck("price", "PKR")
	co := fmt.Sprintf("/api/r/companies/%d", e.a)

	// Only the platform handles money.
	for _, p := range [][2]string{{"GET", "/api/r/rate_decks"}, {"GET", "/api/r/rates"}, {"GET", "/api/platform/margin"}, {"POST", fmt.Sprintf("/api/platform/companies/%d/money", e.a)}, {"PUT", "/api/platform/currencies"}} {
		e.deny(403, adm, p[0], p[1], M{"amount": 100})
	}
	e.must(root, "PATCH", co, M{"billing_on": true, "price_deck_id": price, "low_balance": 5})
	e.deny(400, root, "PATCH", co, M{"price_deck_id": cost})
	e.deny(400, root, "PATCH", co, M{"price_deck_id": pkr})

	// A provider's file: longest prefix wins, bad rows name their line.
	imp := fmt.Sprintf("/api/platform/decks/%.0f/import", price)
	m := M{"prefix": "Code", "per_minute": "Rate", "destination": "Name", "first_block": "First", "next_block": "Next"}
	if r := e.must(root, "POST", imp, M{"csv": "Name,Code,Rate,First,Next\nPakistan,92,0.05,60,60\nPakistan mobile,923,$0.08,30,6\n", "map": m}); r["rows"] != 2.0 {
		t.Fatal(r)
	}
	if c, r := e.do(root, "POST", imp, M{"csv": "Name,Code,Rate,First,Next\nA,1,0.01,60,60\nB,2,abc,60,60\n", "map": m}); c != 400 || !strings.Contains(fmt.Sprint(r), "Row 3") {
		t.Error(c, r)
	}
	if r := e.must(root, "POST", "/api/platform/rates/try", M{"deck": price, "number": "+92 300 1234567", "seconds": 37}); r["prefix"] != "923" || r["billed"] != 42.0 || r["amount"] != 0.056 {
		t.Error(r)
	}
	if r := e.must(root, "POST", "/api/platform/rates/try", M{"deck": price, "number": "441234567", "seconds": 37}); r["found"] != false {
		t.Error(r)
	}

	money := fmt.Sprintf("/api/platform/companies/%d/money", e.a)
	for _, bad := range []M{{"amount": 0}, {"amount": -5}, {"amount": 5, "kind": "call"}, {"amount": -5, "kind": "correction"}} {
		e.deny(400, root, "POST", money, bad)
	}
	if r := e.must(root, "POST", money, M{"amount": 10, "reference": "bank 77", "once": "x1"}); r["balance"] != 10.0 {
		t.Error(r)
	}
	e.deny(409, root, "POST", money, M{"amount": 10, "once": "x1"}) // a double click
	e.deny(400, root, "PATCH", co, M{"billing_currency": "PKR"})    // the balance is in use

	// Many calls at the same moment: every one is booked once and the sum is exact.
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 2 { // the second try must change nothing
				pgx.BeginFunc(ctx, e.d.Sys, func(tx pgx.Tx) error {
					_, err := pbx.Post(ctx, tx, pbx.Entry{Company: e.a, Kind: "call", Amount: -0.1, Charge: 1e12 + e.a*1000 + int64(i)})
					return err
				})
			}
		}()
	}
	wg.Wait()
	var bal, sum string
	var n int
	e.d.Sys.QueryRow(ctx, "SELECT balance::text,(SELECT sum(amount)::text FROM ledger WHERE company_id=$1),(SELECT count(*) FROM ledger WHERE company_id=$1) FROM companies WHERE id=$1", e.a).Scan(&bal, &sum, &n)
	if bal != "4.000000" || sum != bal || n != 61 {
		t.Errorf("balance %s, ledger %s in %d entries", bal, sum, n)
	}

	// The company sees its price, never the provider's cost.
	e.d.Sys.Exec(ctx, "INSERT INTO call_charges(company_id,module,direction,number,status,seconds,price,cost,has_cost,cost_base,price_base) VALUES($1,'calls','out','923001','done',60,0.08,0.0333,true,0.0333,0.08)", e.a)
	for _, p := range []string{"/api/billing", "/api/billing/charges"} {
		b, _ := json.Marshal(e.must(adm, "GET", p, nil))
		if strings.Contains(string(b), "cost") || strings.Contains(string(b), "0.0333") {
			t.Errorf("%s shows the cost: %s", p, b)
		}
	}
	if err := e.d.Tenant(ctx, e.a, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, "SELECT cost FROM call_charges"); return err }); err == nil {
		t.Error("the tenant role can read costs")
	}
	if err := e.d.Tenant(ctx, e.a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO ledger(company_id,kind,amount,balance) VALUES($1,'topup',100,100)", e.a)
		return err
	}); err == nil {
		t.Error("the tenant role can write the ledger")
	}
	r := e.must(root, "GET", fmt.Sprintf("/api/platform/margin?company=%d&range=7d", e.a), nil)["totals"].(M)
	if r["calls"] != 1.0 || r["cost"] != 0.0333 || fmt.Sprintf("%.4f", r["profit"]) != "0.0467" {
		t.Error(r)
	}
}

func TestClients(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	a, b := e.login(e.tag+"-0@t.test"), e.login(e.tag+"-1@t.test")
	mk := func(name string) string {
		return fmt.Sprintf("/api/clients/%.0f", e.must(a, "POST", "/api/r/clients", M{"name": name, "balance": 500, "billing_on": true, "per_minute": 2})["id"])
	}
	one, two := mk("Shop one"), mk("Shop two")
	if r := e.must(a, "GET", one, nil)["client"].(M); r["balance"] != 0.0 {
		t.Errorf("a balance was set without a payment: %v", r)
	}
	for _, x := range [][2]string{{"GET", one}, {"POST", one + "/money"}, {"POST", one + "/logins"}, {"POST", one + "/connect"}} {
		e.deny(404, b, x[0], x[1], M{"amount": 5, "kind": "key", "email": "x@y.z"})
	}
	if r := e.must(a, "POST", one+"/money", M{"amount": 250}); r["balance"] != 250.0 {
		t.Error(r)
	}
	k1 := e.must(a, "POST", one+"/connect", M{"kind": "key"})["key"].(string)
	k2 := e.must(a, "POST", two+"/connect", M{"kind": "key"})["key"].(string)
	order := M{"id": "A-1", "phone": "03001234567", "customer_name": "Ali", "amount": 100}
	x, y := e.must(k1, "POST", "/v1/orders", order), e.must(k2, "POST", "/v1/orders", order)
	if x["created"] != true || y["created"] != true || e.must(k1, "POST", "/v1/orders", order)["created"] != false {
		t.Error("two customers may use the same order ID, one customer may not", x, y)
	}
	e.deny(403, k1, "GET", "/v1/contacts", nil)
	e.must(k1, "POST", "/v1/orders", M{"id": "B-9", "phone": "03001234567"})
	e.deny(404, k2, "GET", "/v1/orders/B-9", nil)
	if e.must(k2, "POST", "/v1/orders/B-9/cancel", nil)["stopped"] != false {
		t.Error("a customer stopped the order of another")
	}

	// The portal of a customer.
	e.deny(400, a, "POST", one+"/logins", M{"email": "nope"})
	mail := e.tag + "-shop@t.test"
	uid := e.must(a, "POST", one+"/logins", M{"name": "Owner", "email": mail})["id"].(float64)
	e.d.Sys.Exec(ctx, "UPDATE users SET must_change_password=false,password_hash=$2 WHERE id=$1", int64(uid), secure.HashPassword(pass))
	e.s.idents.Clear()
	p := e.login(mail)
	if n := e.must(p, "GET", "/api/portal/orders", nil)["total"]; n != 2.0 {
		t.Errorf("the portal shows %v orders", n)
	}
	for _, x := range [][2]string{{"GET", "/api/r/orders"}, {"GET", "/api/r/contacts"}, {"GET", "/api/r/shifts"}, {"GET", "/api/home"}, {"GET", "/api/calls"}, {"GET", "/api/search?q=a"}, {"GET", one}, {"GET", "/api/billing"}, {"GET", "/api/desk"}, {"POST", one + "/money"}, {"GET", "/api/lookup/users"}, {"GET", "/api/platform/stats"}, {"GET", "/api/reports/orders"}} {
		if c, o := e.do(p, x[0], x[1], M{"amount": 5}); c != 403 {
			t.Errorf("a customer may use %v: %d %v", x, c, o)
		}
	}
	var other int64
	e.d.Sys.QueryRow(ctx, "SELECT o.id FROM orders o JOIN clients c ON c.id=o.client_id WHERE c.company_id=$1 AND c.name='Shop two'", e.a).Scan(&other)
	e.deny(409, p, "POST", fmt.Sprintf("/api/portal/orders/%d/cancel", other), nil)
	st := e.must(p, "POST", "/api/portal/connect", M{"kind": "store", "platform": "shopify", "name": "My shop", "base_url": "https://my.example.com"})
	if st["public_id"] == nil || st["webhook_secret"] == nil {
		t.Error(st)
	}
	var sid int64
	e.d.Sys.QueryRow(ctx, "SELECT id FROM api_keys WHERE company_id=$1 AND client_id<>(SELECT client_id FROM users WHERE id=$2)", e.a, int64(uid)).Scan(&sid)
	e.deny(404, p, "DELETE", fmt.Sprintf("/api/portal/connect/key/%d", sid), nil)
	if r := e.must(p, "POST", "/api/portal/orders/import", M{"client_id": 999999, "csv": "Order,Phone,Total\nC-1,03001112223,\"1,200\"\nC-2,12,5\n", "map": M{"id": "Order", "phone": "Phone", "amount": "Total"}}); r["added"] != 1.0 || r["skipped"] != 1.0 {
		t.Error(r)
	}
	if n := e.must(a, "GET", "/api/r/users", nil)["total"]; n != 1.0 {
		t.Errorf("customers' sign-ins are listed with the team: %v", n)
	}
	e.must(a, "DELETE", fmt.Sprintf("%s/logins/%.0f", one, uid), nil)
	if c, _ := e.do(p, "GET", "/api/portal", nil); c != 401 {
		t.Errorf("a removed sign-in still works: %d", c)
	}
}

func TestReports(t *testing.T) {
	e := setup(t)
	a := e.login(e.tag + "-0@t.test")
	for kind := range reportModule {
		for _, r := range []string{"today", "30d"} {
			e.must(a, "GET", "/api/reports/"+kind+"?range="+r, nil)
		}
	}
	e.deny(404, a, "GET", "/api/reports/nope", nil)
	e.d.Sys.Exec(context.Background(), "UPDATE companies SET modules=array_remove(modules,'robocall') WHERE id=$1", e.a)
	e.s.idents.Clear()
	e.deny(403, a, "GET", "/api/reports/orders", nil)
	// Every page in the sidebar belongs to a permission and a path of its own.
	seen := map[string]bool{}
	for _, m := range Menu {
		if seen[m.Key] || seen[m.Path] || m.Perm != "" && permModule[strings.Split(m.Perm, "|")[0]] == "" {
			t.Errorf("menu entry %s is wrong", m.Key)
		}
		seen[m.Key], seen[m.Path] = true, true
	}
}

func TestForwarding(t *testing.T) {
	e := setup(t)
	a := e.login(e.tag + "-0@t.test")
	e.deny(404, a, "PUT", "/api/desk/forwarding", M{"dnd": true})
	x := e.must(a, "POST", "/api/r/extensions", M{"number": "201", "name": "One", "user_id": e.must(a, "GET", "/api/me", nil)["id"]})["id"]
	e.must(a, "PUT", "/api/desk/forwarding", M{"dnd": true, "fwd_busy": "+92 300 1234567", "enabled": false, "number": "999"})
	r := e.must(a, "GET", fmt.Sprintf("/api/r/extensions/%.0f", x), nil)
	if r["dnd"] != true || r["fwd_busy"] != "+923001234567" || r["enabled"] != true || r["number"] != "201" {
		t.Error(r)
	}
	g := e.must(a, "POST", "/api/r/ring_groups", M{"name": "Front desk", "number": "600"})["id"]
	e.must(a, "POST", "/api/r/ring_group_members", M{"group_id": g, "extension_id": x})
	e.deny(400, a, "POST", "/api/r/ring_groups", M{"name": "Again", "number": "201"})
	e.deny(400, a, "POST", "/api/r/ring_groups", M{"name": "Lost", "else_type": "queue", "else_id": 1})
	for in, want := range map[string]string{"0300 1234567": "923001234567", "92300*": "92300*", "Anonymous": "anonymous"} {
		if r := e.must(a, "POST", "/api/r/blocked_numbers", M{"phone": in}); r["phone"] != want {
			t.Errorf("%s became %v", in, r["phone"])
		}
	}
	e.deny(400, a, "POST", "/api/r/callbacks", M{"phone": "03001234567"})
	e.must(a, "POST", "/api/r/callbacks", M{"phone": "03001234567", "user_id": e.must(a, "GET", "/api/me", nil)["id"], "due_at": "2030-01-01T10:00:00Z"})
	e.deny(400, a, "POST", "/api/r/phonebook", M{"name": "Taxi", "phone": "03001234567", "code": "72"})
	e.must(a, "POST", "/api/r/phonebook", M{"name": "Taxi", "phone": "03001234567", "code": "21"})
	e.must(a, "GET", "/api/missed", nil)
}
