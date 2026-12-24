package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The requests that the known payment services get, and what we read from their answers.
func TestPayServices(t *testing.T) {
	e := setup(t)
	s := e.s
	var path, auth, body, reply string
	x := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, auth, body = r.Method+" "+r.URL.Path, r.Header.Get("Authorization"), string(b)
		w.Write([]byte(reply))
	}))
	defer x.Close()
	was := payKinds
	payKinds = append([]payKind{}, was...)
	defer func() { payKinds = was }()
	for i := range payKinds {
		for _, h := range []string{"https://api.stripe.com", "https://api.razorpay.com", "https://api.paystack.co"} {
			payKinds[i].recipe.URL = strings.Replace(payKinds[i].recipe.URL, h, x.URL, 1)
			payKinds[i].recipe.CheckURL = strings.Replace(payKinds[i].recipe.CheckURL, h, x.URL, 1)
		}
	}
	for _, c := range []struct {
		kind, cred, cur, made, path, auth, state, look string
		want, not                                      []string
		amount                                         float64
	}{
		{"stripe", "sk_x", "USD", `{"id":"cs_1","url":"https://checkout.stripe.com/c/1"}`, "POST /v1/checkout/sessions", "Bearer sk_x", `{"payment_status":"paid","status":"complete","amount_total":1950}`, "GET /v1/checkout/sessions/cs_1",
			[]string{"mode=payment", "line_items%5B0%5D%5Bprice_data%5D%5Bunit_amount%5D=1950", "%5Bcurrency%5D=usd", "%5Bname%5D=Blue+%26+%22red%22"}, []string{"customer_email"}, 19.5},
		{"razorpay", "rzp:sec", "INR", `{"id":"plink_1","short_url":"https://rzp.io/i/1"}`, "POST /v1/payment_links", "Basic cnpwOnNlYw==", `{"status":"paid","amount_paid":1950}`, "GET /v1/payment_links/plink_1",
			[]string{`"amount":1950`, `"currency":"INR"`, `"contact":"+923005551000"`, `"description":"Blue \u0026 \"red\""`}, []string{"email\":\""}, 19.5},
		{"paystack", "sk_p", "NGN", `{"status":true,"data":{"reference":"r1","authorization_url":"https://checkout.paystack.com/1"}}`, "POST /transaction/initialize", "Bearer sk_p", `{"data":{"status":"success","amount":1950}}`, "GET /transaction/verify/r1",
			[]string{`"amount":1950`, `"currency":"NGN"`, `"reference":"abc-`}, nil, 19.5},
	} {
		enc := s.Box.Seal(c.cred)
		m := &payMethod{Kind: c.kind, Enc: enc, CompanyName: "Shop", Hook: "h"}
		reply = c.made
		id, link, err := s.makeLink(context.Background(), m, &payment{Code: "abc", Amount: 19.5, Currency: c.cur, About: `Blue & "red"`, Phone: "923005551000"})
		if err != nil || id == "" || !strings.HasPrefix(link, "https://") || path != c.path || auth != c.auth {
			t.Fatal(c.kind, id, link, err, path, auth)
		}
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: no %s in %s", c.kind, w, body)
			}
		}
		for _, w := range c.not {
			if strings.Contains(body, w) {
				t.Errorf("%s: %s in %s", c.kind, w, body)
			}
		}
		reply = c.state
		state, amount, err := s.linkState(context.Background(), m, id, "abc", c.cur)
		if err != nil || state != "paid" || amount == nil || *amount != c.amount || path != c.look {
			t.Error(c.kind, state, amount, err, path)
		}
		for _, r := range []string{`{}`, `{"status":"open","payment_status":"unpaid","data":{"status":"abandoned"}}`} {
			if reply = r; true {
				if state, _, _ = s.linkState(context.Background(), m, id, "abc", c.cur); state != "" {
					t.Error(c.kind, r, state)
				}
			}
		}
	}
	for cur, want := range map[string]string{"USD": "123450", "JPY": "1235", "KWD": "1234500"} {
		if r := (&recipe{Small: true}); r.amount(map[bool]float64{true: 1235, false: 1234.5}[cur == "JPY"], cur) != want {
			t.Error(cur)
		}
	}
}
