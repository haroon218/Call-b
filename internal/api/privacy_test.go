package api

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestEveryTableOfAPerson fails when a table that knows contacts is missing in the copy and the deletion.
func TestEveryTableOfAPerson(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	rows, err := e.d.Sys.Query(ctx, "SELECT DISTINCT table_name FROM information_schema.columns c JOIN information_schema.tables b USING(table_schema,table_name) WHERE table_schema='public' AND column_name='contact_id' AND b.table_type='BASE TABLE'")
	if err != nil {
		t.Fatal(err)
	}
	l, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(l) < 30 {
		t.Fatal(err, len(l))
	}
	have := map[string]bool{}
	for _, x := range dataParts {
		for _, y := range strings.Fields(x.Tables) {
			have[y] = true
		}
	}
	for _, x := range l {
		if !have[x] {
			t.Errorf("%s has a contact_id, and no part of privacydata.go looks after it", x)
		}
	}
}

// TestErasePerson runs every statement about people that have a little of everything, and takes it all back.
func TestErasePerson(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	undo := errors.New("undo")
	err := pgx.BeginFunc(ctx, e.d.Sys, func(tx pgx.Tx) error {
		var phone string
		var id int64
		if err := tx.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,email) VALUES($1,'Test Person','+923009990001','923009990001','test.person@example.com') RETURNING id,phone_norm", e.a).Scan(&id, &phone); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO deals(company_id,title,contact_id,stage_id) SELECT $1,'Test Person wants a sofa',$2,id FROM stages WHERE company_id=$1 LIMIT 1", e.a, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO orders(company_id,external_id,number,customer_name,phone,contact_id,status,amount) VALUES($1,'T-old','T-old','Test Person',$2,$3,'confirmed',10),($1,'T-new','T-new','Test Person',$2,NULL,'confirmed',20)", e.a, phone, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE orders SET created_at=now()-interval '8 years' WHERE number='T-old' AND company_id=$1", e.a); err != nil {
			return err
		}
		p := &person{Company: e.a, IDs: []int64{id}, Phones: phoneForms(phone, "92"), Emails: []string{"test.person@example.com"}, Rows: []int64{}}
		for _, x := range dataParts {
			q, args := p.sql("SELECT row_to_json(x)::text FROM (SELECT " + x.Cols + " FROM " + x.From + " ORDER BY " + x.Order + ") x")
			rows, err := tx.Query(ctx, q, args...)
			if err == nil {
				_, err = pgx.CollectRows(rows, pgx.RowTo[string])
			}
			if err != nil {
				t.Errorf("copy of %s: %v", x.Key, err)
				return err
			}
		}
		if _, _, err := e.s.waits(ctx, tx, p); err != nil {
			return err
		}
		var proof int64
		if err := tx.QueryRow(ctx, "INSERT INTO erasures(company_id,marks) VALUES($1,$2) RETURNING id", e.a, e.s.marks(p)).Scan(&proof); err != nil {
			return err
		}
		res, err := e.s.erase(ctx, tx, p, true, 7, proof)
		if err != nil {
			return err
		}
		if res.Gone["profile"] != int64(1) || res.Blanked["deals"] != int64(1) || res.Blanked["orders"] != int64(1) || res.Kept["orders"] != 1 {
			t.Errorf("gone %v blanked %v kept %v", res.Gone, res.Blanked, res.Kept)
		}
		var left, later int
		if err := tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM orders WHERE company_id=$1 AND customer_name='Test Person'),(SELECT count(*) FROM erased_later WHERE erasure_id=$2)", e.a, proof).Scan(&left, &later); err != nil {
			return err
		}
		if left != 1 || later != 1 {
			t.Errorf("%d orders with the name and %d for later, want one of each", left, later)
		}
		for _, k := range keepRules { // every rule is a statement that works
			if _, err := tx.Exec(ctx, "SELECT count(*) FROM ("+k.what+") x", e.a, 7000); err != nil {
				t.Errorf("%s: %v", k.Key, err)
				return err
			}
			for _, q := range append(k.drop, k.files) {
				if q != "" {
					if _, err := tx.Exec(ctx, q, []int64{-1}); err != nil {
						t.Errorf("%s: %v", k.Key, err)
						return err
					}
				}
			}
		}
		return undo
	})
	if !errors.Is(err, undo) {
		t.Fatal(err)
	}
}

// TestKeepLive runs the nightly deletion on the development database. tests/privacy.py asks for it.
func TestKeepLive(t *testing.T) {
	if os.Getenv("KEEP_LIVE") == "" {
		t.Skip("only from tests/privacy.py")
	}
	e := setup(t)
	e.s.keepSweep(context.Background())
}
