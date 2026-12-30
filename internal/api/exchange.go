package api

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// Exchange rates: the platform takes them from a source once a day or writes them by hand, a company may have its own for some currencies.

type rateFrom struct {
	Kind    string     `json:"kind"`
	URL     string     `json:"url"`
	Hour    int        `json:"hour"`
	Most    float64    `json:"most"`
	Every   bool       `json:"every_code"`
	Tried   *time.Time `json:"tried_at"`
	Done    *time.Time `json:"done_at"`
	Problem string     `json:"problem"`
	Held    []rateHeld `json:"held"`
}
type rateHeld struct {
	Code string  `json:"code"`
	Was  float64 `json:"was"`
	Now  float64 `json:"now"`
}

var rateURLs = map[string]string{"open": "https://open.er-api.com/v6/latest/USD", "ecb": "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml"}

func (s *Server) rateFrom(ctx context.Context) (f rateFrom, err error) {
	var held []byte
	err = s.DB.Sys.QueryRow(ctx, "SELECT kind,url,hour,most::float8,every_code,tried_at,done_at,problem,held FROM rate_source").Scan(&f.Kind, &f.URL, &f.Hour, &f.Most, &f.Every, &f.Tried, &f.Done, &f.Problem, &held)
	if json.Unmarshal(held, &f.Held) != nil || f.Held == nil {
		f.Held = []rateHeld{}
	}
	return
}

// readRates understands the usual answers of such services and gives units for one US dollar.
func readRates(raw []byte) (map[string]float64, error) {
	base, out := "", map[string]float64{}
	if t := strings.TrimSpace(string(raw)); strings.HasPrefix(t, "<") {
		var x struct {
			Rows []struct {
				Code string  `xml:"currency,attr"`
				Rate float64 `xml:"rate,attr"`
			} `xml:"Cube>Cube>Cube"`
		}
		if err := xml.Unmarshal(raw, &x); err != nil {
			return nil, errors.New("the answer is not in the right format")
		}
		base = "EUR"
		for _, r := range x.Rows {
			out[r.Code] = r.Rate
		}
	} else {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, errors.New("the answer is not in the right format")
		}
		for _, k := range []string{"base_code", "base", "source"} {
			if v, ok := m[k].(string); ok && base == "" {
				base = strings.ToUpper(v)
			}
		}
		var l map[string]any
		for _, k := range []string{"rates", "conversion_rates", "quotes", "data"} {
			if v, ok := m[k].(map[string]any); ok && l == nil {
				l = v
			}
		}
		if base == "" {
			base = "USD"
		}
		for k, v := range l {
			if len(k) == 6 {
				k = strings.TrimPrefix(k, base)
			}
			if x, ok := v.(map[string]any); ok {
				if v = x["value"]; v == nil {
					v = x["rate"]
				}
			}
			switch n := v.(type) {
			case float64:
				out[k] = n
			case string:
				out[k], _ = strconv.ParseFloat(n, 64)
			}
		}
	}
	out[base] = 1
	one := out["USD"]
	if !(one > 0) || len(out) < 2 {
		return nil, errors.New("the answer has no rate for the US dollar")
	}
	for k, v := range out {
		if v /= one; !curCode.MatchString(k) || !(v > 0) || v > 1e9 || math.IsInf(v, 0) {
			delete(out, k)
		} else {
			out[k] = math.Round(v*1e6) / 1e6
			if out[k] == 0 {
				delete(out, k)
			}
		}
	}
	return out, nil
}

// getRates asks the source and saves what it says. Large changes wait for a person.
func (s *Server) getRates(ctx context.Context, f rateFrom) (changed int, err error) {
	defer func() {
		p := ""
		if err != nil {
			p = err.Error()
		}
		s.DB.Sys.Exec(ctx, "UPDATE rate_source SET tried_at=now(),problem=$1,done_at=CASE WHEN $1='' THEN now() ELSE done_at END", p)
	}()
	u := first(rateURLs[f.Kind], f.URL)
	if t := s.Cfg.NetTestHost; t != "" && f.Kind != "own" {
		u = strings.TrimRight(t, "/") + "/rates/" + f.Kind
	}
	code, raw, err := s.Out.Get(ctx, u, 2<<20)
	if err != nil {
		return 0, errors.New("we could not reach " + rateHost(u))
	} else if code != 200 {
		return 0, fmt.Errorf("%s answered with %d", rateHost(u), code)
	}
	l, err := readRates(raw)
	if err != nil {
		return 0, err
	}
	held := []rateHeld{}
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT code,per_base::float8,fixed FROM currencies FOR UPDATE")
		if err != nil {
			return err
		}
		type row struct {
			Code  string
			Rate  float64
			Fixed bool
		}
		have, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, h := range have {
			known[h.Code] = true
			now, ok := l[h.Code]
			if !ok || h.Fixed || h.Code == "USD" {
				continue
			}
			if d := math.Abs(now/h.Rate-1) * 100; d > f.Most {
				held = append(held, rateHeld{h.Code, h.Rate, now})
				continue
			}
			if _, err = tx.Exec(ctx, "UPDATE currencies SET per_base=$2,source=$3,updated_at=now() WHERE code=$1", h.Code, now, f.Kind); err != nil {
				return err
			}
			changed++
		}
		if f.Every {
			for c, v := range l {
				if !known[c] {
					if _, err = tx.Exec(ctx, "INSERT INTO currencies(code,per_base,source) VALUES($1,$2,$3)", c, v, f.Kind); err != nil {
						return err
					}
					changed++
				}
			}
		}
		_, err = tx.Exec(ctx, "UPDATE rate_source SET held=$1::text::jsonb", mustJSON(held))
		return err
	})
	return
}

func rateHost(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return "the address"
}

// rateTick asks once a day, and again after a while when it did not work.
func (s *Server) rateTick(ctx context.Context) {
	var go_ bool
	if s.DB.Sys.QueryRow(ctx, `UPDATE rate_source SET tried_at=now() WHERE kind<>'hand' AND (tried_at IS NULL OR tried_at<now()-interval '20 minutes')
		AND (done_at IS NULL OR done_at<date_trunc('day',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'+make_interval(hours=>hour)) AND (done_at IS NULL OR extract(hour FROM now() AT TIME ZONE 'UTC')>=hour OR done_at<now()-interval '26 hours') RETURNING true`).Scan(&go_) != nil {
		return
	}
	f, err := s.rateFrom(ctx)
	if err == nil {
		_, err = s.getRates(ctx, f)
	}
	if err != nil {
		slog.Error("exchange rates", "err", err)
	}
}

func (s *Server) exchangeRoutes() {
	h := s.handle
	list := func(ctx context.Context) (any, error) {
		f, err := s.rateFrom(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := db.List(ctx, s.DB.Sys, `SELECT c.code,c.per_base::float8 AS per_base,c.fixed,c.source,c.updated_at,(SELECT d.per_base::float8 FROM currency_days d WHERE d.code=c.code AND d.day<=current_date-30 ORDER BY d.day DESC LIMIT 1) AS before,
			(SELECT count(*) FROM companies m WHERE m.billing_currency=c.code OR m.settings->>'currency'=c.code) AS companies FROM currencies c ORDER BY c.code`)
		return M{"from": f, "rows": rows}, err
	}
	h("GET /api/platform/currencies", "super", func(r *http.Request, id *Ident) (any, error) { return list(r.Context()) })
	h("PUT /api/platform/currencies", "super", s.currencySave)
	h("PUT /api/platform/rate-source", "super", func(r *http.Request, id *Ident) (any, error) {
		var in rateFrom
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.URL = strings.TrimSpace(in.URL)
		switch u, err := url.Parse(in.URL); {
		case in.Kind != "hand" && in.Kind != "open" && in.Kind != "ecb" && in.Kind != "own":
			return nil, badField("kind", "Choose where the rates come from.")
		case in.Kind == "own" && (err != nil || u.Host == "" || u.Scheme != "https" && s.Cfg.NetTestHost == ""):
			return nil, badField("url", "Write the whole address, with https.")
		case in.Hour < 0 || in.Hour > 23:
			return nil, badField("hour", "Choose an hour of the day.")
		case !(in.Most >= 1 && in.Most <= 500):
			return nil, badField("most", "Enter a number from 1 to 500.")
		}
		if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE rate_source SET kind=$1,url=$2,hour=$3,most=$4,every_code=$5,tried_at=NULL,done_at=NULL,problem='',held='[]'", in.Kind, in.URL, in.Hour, in.Most, in.Every); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "rate_source", "", M{"kind": in.Kind})
		return list(r.Context())
	})
	h("POST /api/platform/rate-source/get", "super", func(r *http.Request, id *Ident) (any, error) {
		f, err := s.rateFrom(r.Context())
		if err != nil {
			return nil, err
		}
		if f.Kind == "hand" {
			return nil, bad("Choose where the rates come from first.")
		}
		if _, err = s.getRates(r.Context(), f); err != nil {
			return nil, bad("It did not work: " + err.Error() + ".")
		}
		return list(r.Context())
	})
	h("GET /api/currencies", "self", s.currencyCodes)
	h("GET /api/company-rates", "settings.edit", s.companyRates)
	h("PUT /api/company-rates", "settings.edit", s.companyRateSave)
	h("GET /api/company-rates/{code}/days", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		return db.List(r.Context(), s.DB.Sys, "SELECT a.day::text AS t,(b.per_base/a.per_base)::float8 AS rate FROM currency_days a JOIN currency_days b ON b.day=a.day AND b.code=home_currency($1) WHERE a.code=$2 AND a.day>current_date-90 ORDER BY a.day", id.Company, r.PathValue("code"))
	})
}

func (s *Server) currencySave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Code    string   `json:"code"`
		PerBase *float64 `json:"per_base"`
		Fixed   *bool    `json:"fixed"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if !curCode.MatchString(in.Code) {
		return nil, badField("code", "Use the three letters of the currency, such as PKR.")
	}
	ctx := r.Context()
	if v := in.PerBase; v != nil {
		if !(*v > 0) || *v > 1e9 {
			return nil, badField("per_base", "Enter how much one US dollar is worth.")
		}
		if in.Code == "USD" && *v != 1 {
			return nil, badField("per_base", "The US dollar is the base currency and stays 1.")
		}
		if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO currencies(code,per_base) VALUES($1,$2) ON CONFLICT (code) DO UPDATE SET per_base=excluded.per_base,source='hand',updated_at=now()", in.Code, *v); err != nil {
			return nil, err
		}
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE rate_source SET held=coalesce((SELECT jsonb_agg(x) FROM jsonb_array_elements(held) x WHERE x->>'code'<>$1),'[]')", in.Code); err != nil {
			return nil, err
		}
	}
	if in.Fixed != nil {
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE currencies SET fixed=$2 WHERE code=$1", in.Code, *in.Fixed); err != nil {
			return nil, err
		}
	}
	s.audit(r, id, "changed", "currencies", in.Code, M{"per_base": in.PerBase, "fixed": in.Fixed})
	return nil, nil
}

// currencyCodes is what a list of currencies offers: the own one first, then what the company uses, then the others.
func (s *Server) currencyCodes(r *http.Request, id *Ident) (out any, err error) {
	if id.Company == 0 {
		return db.List(r.Context(), s.DB.Sys, "SELECT code,code='USD' AS home,(1/per_base)::float8 AS rate FROM currencies ORDER BY code<>'USD',code")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		out, err = db.List(r.Context(), tx, `SELECT x.code,(x.code=home_currency($1)) AS home,money_rate(x.code,home_currency($1)) AS rate FROM (SELECT code FROM currencies UNION SELECT code FROM company_rates UNION SELECT home_currency($1)) x
			ORDER BY x.code<>home_currency($1),NOT EXISTS (SELECT 1 FROM company_rates c WHERE c.code=x.code),x.code`, id.Company)
		return err
	})
	return
}

// Where a company has amounts in other currencies.
const currencyUse = `(SELECT currency,'deals' AS what FROM deals UNION ALL SELECT currency,'quotes' FROM quotes UNION ALL SELECT currency,'invoices' FROM bills UNION ALL SELECT currency,'products' FROM products UNION ALL SELECT currency,'orders' FROM orders
	UNION ALL SELECT currency,'orders' FROM chat_orders UNION ALL SELECT currency,'payments' FROM payments UNION ALL SELECT currency,'price lists' FROM price_lists)`

func (s *Server) companyRates(r *http.Request, id *Ident) (any, error) {
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		var home string
		if err = tx.QueryRow(ctx, "SELECT home_currency($1)", id.Company).Scan(&home); err != nil {
			return err
		}
		out["home"] = home
		out["rows"], err = db.List(ctx, tx, `WITH u AS (SELECT currency AS code,what,count(*) AS n FROM `+currencyUse+` x WHERE currency NOT IN ('',$1) GROUP BY 1,2), h AS (SELECT per_base FROM currencies WHERE code=$1)
			SELECT x.code,money_rate(x.code,$1) AS rate,o.rate::float8 AS own,o.updated_at AS own_at,(SELECT name FROM users WHERE id=o.user_id) AS own_by,((SELECT per_base FROM h)/c.per_base)::float8 AS given,c.updated_at,c.source,
				coalesce((SELECT jsonb_agg(jsonb_build_object('what',u.what,'n',u.n) ORDER BY u.n DESC) FROM u WHERE u.code=x.code),'[]') AS used,
				((SELECT d.per_base FROM currency_days d WHERE d.code=$1 AND d.day<=current_date-30 ORDER BY d.day DESC LIMIT 1)/(SELECT d.per_base FROM currency_days d WHERE d.code=x.code AND d.day<=current_date-30 ORDER BY d.day DESC LIMIT 1))::float8 AS before
			FROM (SELECT code FROM currencies UNION SELECT code FROM company_rates UNION SELECT code FROM u) x LEFT JOIN currencies c ON c.code=x.code LEFT JOIN company_rates o ON o.code=x.code AND o.home=$1 WHERE x.code<>$1
			ORDER BY NOT EXISTS (SELECT 1 FROM u WHERE u.code=x.code),o.rate IS NULL,x.code`, home)
		return err
	})
	return out, err
}

func (s *Server) companyRateSave(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Code string   `json:"code"`
		Rate *float64 `json:"rate"` // nothing: the rate of the platform again
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	if !curCode.MatchString(in.Code) {
		return nil, badField("code", "Use the three letters of the currency, such as USD.")
	}
	if in.Rate != nil && (!(*in.Rate > 1e-9) || *in.Rate > 1e12) {
		return nil, badField("rate", "Enter how much one unit is worth.")
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var home string
		if err := tx.QueryRow(ctx, "SELECT home_currency($1)", id.Company).Scan(&home); err != nil {
			return err
		}
		if home == in.Code {
			return badField("code", "This is the currency of your company.")
		}
		if in.Rate == nil {
			_, err := tx.Exec(ctx, "DELETE FROM company_rates WHERE code=$1", in.Code)
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO company_rates(company_id,code,home,rate,user_id) VALUES($1,$2,$3,$4,$5) ON CONFLICT (company_id,code) DO UPDATE SET home=excluded.home,rate=excluded.rate,user_id=excluded.user_id,updated_at=now()", id.Company, in.Code, home, *in.Rate, null(id.User))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "exchange rate", in.Code, M{"rate": in.Rate})
	// What was worked out with the old rate is worked out again.
	go func(co int64) {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
		defer stop()
		if err := s.commRun(ctx, co); err != nil {
			slog.Error("commissions after a new rate", "company", co, "err", err)
		}
	}(id.Company)
	return nil, nil
}

// asCompany lets the rates of a company count in work that is not done for a person.
func asCompany(ctx context.Context, tx pgx.Tx, company int64) error {
	_, err := tx.Exec(ctx, "SELECT set_config('app.company_id',$1,true)", itoa(company))
	return err
}
