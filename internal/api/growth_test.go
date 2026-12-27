package api

import (
	"context"
	"strings"
	"testing"
)

// A series whose coupon is over or used stops or goes on, and never breaks off.
func TestSeriesWithoutItsCoupon(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	get := func(into any, q string, args ...any) {
		t.Helper()
		if err := e.d.Sys.QueryRow(ctx, q, args...).Scan(into); err != nil {
			t.Fatal(err)
		}
	}
	var account, contact, coupon, series, person int64
	get(&account, "INSERT INTO meta_accounts(company_id,channel,name,external_id) VALUES($1,'whatsapp','Series',$2) RETURNING id", e.a, "series-"+e.tag)
	get(&contact, "INSERT INTO contacts(company_id,name,phone) VALUES($1,'Ali','923001112299') RETURNING id", e.a)
	get(&coupon, "INSERT INTO coupons(company_id,name,kind,code,value,ends_at) VALUES($1,'Summer','shared','SUMMER',10,now()-interval '1 day') RETURNING id", e.a)
	get(&series, "INSERT INTO sequences(company_id,name,account_id,enabled,from_hour,to_hour) VALUES($1,'Welcome',$2,true,0,24) RETURNING id", e.a, account)
	step := seqStep{action: action{Type: "create_task", Text: "Your code: {{coupon}}", Coupon: coupon}}
	run := func() (status, why string, at int) {
		t.Helper()
		get(&person, "INSERT INTO sequence_people(company_id,sequence_id,contact_id,next_at) VALUES($1,$2,$3,now()+interval '1 hour') RETURNING id", e.a, series, contact)
		q := &sequence{ID: series, Company: e.a, Account: account, Steps: []seqStep{step, {action: action{Type: "stop"}}}, From: 0, To: 24, Zone: "UTC"}
		e.s.stepOne(ctx, q, seqPerson{ID: person, Sequence: series, Contact: contact})
		if err := e.d.Sys.QueryRow(ctx, "SELECT status,why,step FROM sequence_people WHERE id=$1", person).Scan(&status, &why, &at); err != nil {
			t.Fatal(err)
		}
		return
	}
	if s, why, _ := run(); s != "stopped" || !strings.Contains(why, "is over") {
		t.Errorf("a coupon that is over: %s, %q", s, why)
	}
	if _, err := e.d.Sys.Exec(ctx, "UPDATE coupons SET ends_at=NULL,once=true WHERE id=$1", coupon); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Sys.Exec(ctx, "INSERT INTO coupon_uses(company_id,coupon_id,contact_id) VALUES($1,$2,$3)", e.a, coupon, contact); err != nil {
		t.Fatal(err)
	}
	if s, why, at := run(); s != "active" || at != 1 {
		t.Errorf("a coupon used before: %s, %q, step %d", s, why, at)
	}
}
