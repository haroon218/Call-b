package api

import (
	"context"
	"crypto/rand"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"math"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// One-time codes: a shop asks for one, we read it out in a call or send it on WhatsApp, and the shop asks if what the buyer typed is right.

type codeAsk struct {
	Phone string `json:"phone"`
	Order string `json:"order_id"`
	Way   string `json:"way"`
	Lang  string `json:"language"`
}

func (s *Server) newCode(ctx context.Context, company, client int64, in codeAsk) (M, error) {
	phone := NormPhone(in.Phone, s.countryOf(ctx, company))
	if len(phone) < 7 || len(phone) > 15 {
		return nil, badField("phone", "Send a full phone number.")
	}
	if len(in.Order) > 200 || len(in.Lang) > 10 {
		return nil, bad("One of the values is too long.")
	}
	u, err := s.orderSetup(ctx, company)
	if err != nil {
		return nil, err
	}
	way := first(in.Way, u.First)
	if way != "call" && way != "whatsapp" {
		return nil, badField("way", "Use call or whatsapp.")
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(int64(math.Pow10(u.Digits))))
	code := fmt.Sprintf("%0*d", u.Digits, n)
	var id int64
	public := secure.Token(16)
	err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7392,hashtext($1))", fmt.Sprint(company, "/", phone)); err != nil {
			return err
		}
		var day int
		var last *time.Time
		if err := tx.QueryRow(ctx, "SELECT count(*),max(created_at) FROM order_codes WHERE phone=$1 AND created_at>now()-interval '1 day'", phone).Scan(&day, &last); err != nil {
			return err
		}
		if last != nil && time.Since(*last) < 30*time.Second {
			return &Err{429, "slow_down", "A code was sent to this number just now. Wait half a minute.", "phone"}
		}
		if day >= u.DayMax {
			return &Err{429, "too_many", "This number got as many codes as allowed in a day.", "phone"}
		}
		if _, err := tx.Exec(ctx, "UPDATE order_codes SET status='expired' WHERE phone=$1 AND client_id IS NOT DISTINCT FROM $2::bigint AND status='sent'", phone, null(client)); err != nil { // only the newest one counts
			return err
		}
		return tx.QueryRow(ctx, "INSERT INTO order_codes(company_id,client_id,public_id,phone,code_enc,order_ref,way,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,now()+make_interval(mins=>$8)) RETURNING id", company, null(client), public, phone, s.Box.Seal(code), in.Order, way, u.Minutes).Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	if way == "whatsapp" {
		if err = s.codeMessage(ctx, company, u, phone, code); err != nil { // the call reaches everybody
			slog.Info("code on WhatsApp", "code", id, "err", err)
			way = "call"
			s.DB.Sys.Exec(ctx, "UPDATE order_codes SET way='call',problem=$2 WHERE id=$1", id, cutRunes("WhatsApp: "+err.Error(), 300))
		}
	}
	if way == "call" {
		go func() { defer safe.Catch(); s.codeCall(company, client, id, u, phone, code, in.Lang) }()
	}
	return M{"id": public, "way": way, "digits": u.Digits, "expires_in": u.Minutes * 60}, nil
}

func (s *Server) codeMessage(ctx context.Context, company int64, u *orderSetup, phone, code string) error {
	if u.Template == nil {
		return fmt.Errorf("no template is chosen")
	}
	t, err := s.template(ctx, company, *u.Template)
	if err != nil {
		return err
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", t.Account)
	if err != nil {
		return fmt.Errorf("the WhatsApp account is switched off")
	}
	_, err = s.sendTpl(ctx, a, t, phone, []string{code}, nil) // it does not go to the inbox: nobody should read it
	return err
}

func (s *Server) codeCall(company, client, id int64, u *orderSetup, phone, code, lang string) {
	fail := func(why string) {
		s.DB.Sys.Exec(context.Background(), "UPDATE order_codes SET status='failed',problem=$2 WHERE id=$1 AND status='sent'", id, cutRunes(why, 300))
		s.changed("order_codes", company)
	}
	if s.PBX == nil {
		fail("the phone system does not run")
		return
	}
	ctx := context.Background()
	var shop string
	caller := u.Caller
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(k.name,c.name),coalesce(nullif(k.caller_id,''),$3) FROM companies c LEFT JOIN clients k ON k.id=$2 WHERE c.id=$1", company, client, caller).Scan(&shop, &caller)
	text := first(u.CodeText, "Hello. This is {{store}}. Your code is {{code}}. Once more: {{code}}.")
	text = codeWord.ReplaceAllString(strings.ReplaceAll(text, "{{store}}", shop), strings.Join(strings.Split(code, ""), ", "))
	result, err := s.PBX.SayTo(company, client, phone, caller, "code", flow.Prompt{Text: text, Lang: first(lang, u.CodeLang)}, func(call int64) {
		s.DB.Sys.Exec(ctx, "UPDATE order_codes SET call_id=$2 WHERE id=$1", id, call)
	})
	switch {
	case err != nil:
		fail(err.Error())
	case result != "ivr" && result != "answered":
		fail(map[string]string{"busy": "The number was busy.", "no_answer": "Nobody answered.", "no_balance": "The balance is used up."}[result] + map[bool]string{true: "The call did not work."}[result != "busy" && result != "no_answer" && result != "no_balance"])
	}
	s.changed("order_codes", company)
}

func (s *Server) checkCode(ctx context.Context, company, client int64, public, typed string) (M, error) {
	u, err := s.orderSetup(ctx, company)
	if err != nil {
		return nil, err
	}
	var id int64
	var enc, status, ref, phone string
	var tries int
	var over bool
	// The try is counted before the code is compared, so that many requests at once cannot guess.
	err = s.DB.Sys.QueryRow(ctx, "UPDATE order_codes SET tries=tries+1 WHERE public_id=$1 AND company_id=$2 AND client_id IS NOT DISTINCT FROM $3::bigint RETURNING id,code_enc,status,order_ref,phone,tries,expires_at<now()", public, company, null(client)).Scan(&id, &enc, &status, &ref, &phone, &tries, &over)
	if err != nil {
		return nil, err
	}
	left := max(0, u.Tries-tries)
	no := func(why string) (M, error) { return M{"ok": false, "why": why, "tries_left": left}, nil }
	switch {
	case status == "right":
		return M{"ok": true}, nil
	case status == "wrong" || tries > u.Tries:
		s.DB.Sys.Exec(ctx, "UPDATE order_codes SET status='wrong' WHERE id=$1 AND status IN ('sent','failed')", id)
		return no("too_many_tries")
	case status == "expired" || over:
		return no("expired")
	}
	code, err := s.Box.Open(enc)
	if err != nil {
		return nil, err
	}
	if !secure.Equal(code, digitsOnly.ReplaceAllString(typed, "")) {
		if left == 0 {
			s.DB.Sys.Exec(ctx, "UPDATE order_codes SET status='wrong' WHERE id=$1", id)
		}
		s.changed("order_codes", company)
		return no("wrong_code")
	}
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE order_codes SET status='right',right_at=now(),code_enc='' WHERE id=$1", id); err != nil {
		return nil, err
	}
	s.changed("order_codes", company)
	// An order that came before the code is looked at again.
	var order int64
	if s.DB.Sys.QueryRow(ctx, "SELECT id FROM orders WHERE company_id=$1 AND phone=$2 AND client_id IS NOT DISTINCT FROM $3::bigint AND kind='order' AND ($4='' OR external_id=$4 OR number=$4) AND status IN ('pending','review') AND attempts=0 AND created_at>now()-interval '1 day' ORDER BY id DESC LIMIT 1", company, phone, null(client), ref).Scan(&order) == nil {
		s.rejudge(ctx, company, order)
	}
	return M{"ok": true}, nil
}

// rejudge looks at an order once more when something new is known, before anybody was called.
func (s *Server) rejudge(ctx context.Context, company, order int64) {
	var v *verdict
	err := s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, "UPDATE orders SET status='pending',path_id=NULL,offer_id=NULL,decided_by='' WHERE id=$1 AND status IN ('pending','review') AND attempts=0", order)
		if err != nil || t.RowsAffected() == 0 {
			return err
		}
		v, err = s.judge(ctx, tx, company, order)
		return err
	})
	if err != nil {
		slog.Warn("order looked at again", "order", order, "err", err)
	} else if v != nil && v.Act != "call" {
		s.orderDone(order, "rule")
	}
}

func (s *Server) codeRoutes() {
	s.handle("POST /api/order-codes/try", "orders.edit", func(r *http.Request, id *Ident) (any, error) { // what a buyer gets, on your own phone
		var in struct{ Phone, Way string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		return s.newCode(r.Context(), id.Company, 0, codeAsk{Phone: in.Phone, Way: in.Way, Order: "Test"})
	})
	s.handle("POST /api/order-codes/try/{id}", "orders.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Code string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		return s.checkCode(r.Context(), id.Company, 0, r.PathValue("id"), in.Code)
	})
	s.v1("POST /v1/codes", "orders", func(r *http.Request, k *apiKey) (any, error) {
		var in codeAsk
		if err := body(r, &in); err != nil {
			return nil, err
		}
		return s.newCode(r.Context(), k.Company, k.Client, in)
	})
	s.v1("POST /v1/codes/{id}/check", "orders", func(r *http.Request, k *apiKey) (any, error) {
		var in struct{ Code string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		return s.checkCode(r.Context(), k.Company, k.Client, r.PathValue("id"), in.Code)
	})
	s.v1("POST /v1/orders/{id}/delivery", "orders", func(r *http.Request, k *apiKey) (any, error) {
		var in struct{ State, Note string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		st := deliveryWords[strings.ToLower(in.State)]
		if st == "" {
			return nil, badField("state", "Use sent, failed, delivered or returned.")
		}
		order, err := s.orderByNumber(r.Context(), k.Company, k.Client, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		changed, err := s.delivered(r.Context(), k.Company, order, st, in.Note)
		return M{"changed": changed}, err
	})
	s.v1("GET /v1/buyers/{phone}", "orders", func(r *http.Request, k *apiKey) (any, error) { // to decide in the checkout if cash on delivery is offered
		phone := NormPhone(r.PathValue("phone"), s.countryOf(r.Context(), k.Company))
		u, err := s.orderSetup(r.Context(), k.Company)
		if err != nil {
			return nil, err
		}
		one, err := db.One(r.Context(), s.DB.Sys, `SELECT $2::text AS phone,count(*)::int AS orders,count(*) FILTER (WHERE status='confirmed')::int AS confirmed,count(*) FILTER (WHERE status='cancelled')::int AS cancelled,count(*) FILTER (WHERE delivery='delivered')::int AS delivered,count(*) FILTER (WHERE delivery='returned')::int AS returned,
			EXISTS(SELECT 1 FROM blocked_buyers b WHERE b.company_id=$1 AND b.phone=$2 AND (b.until IS NULL OR b.until>=company_day(b.company_id))) AS blocked FROM orders WHERE company_id=$1 AND phone=$2 AND kind='order' AND external_id NOT LIKE 'test-%' AND ($3::bigint=0 OR $4 OR client_id=$3)`, k.Company, phone, k.Client, u.Across)
		return M{"buyer": one}, err
	})
}
