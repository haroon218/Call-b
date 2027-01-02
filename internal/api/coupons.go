package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	std "maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Coupons: a code for everybody, an own code for each person (made in the shop at the moment somebody gets it), or a list of codes from elsewhere.

const shopMod = sellMod + "|outreach"

var couponWord = regexp.MustCompile(`\{\{\s*coupon(_\w+)?\s*\}\}`)
var codeShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{2,39}$`)

const couponNums = `(SELECT count(*) FROM coupon_codes c WHERE c.coupon_id=t.id AND c.given_at IS NOT NULL) AS given,(SELECT count(*) FROM coupon_uses u WHERE u.coupon_id=t.id) AS used,(SELECT coalesce(sum(u.amount),0)::float8 FROM coupon_uses u WHERE u.coupon_id=t.id) AS sales,(SELECT count(*) FROM coupon_codes c WHERE t.kind='list' AND c.coupon_id=t.id AND c.given_at IS NULL) AS left`

func couponResources() {
	define(&Resource{Name: "coupons", Module: smsMod, Label: "Coupons", One: "coupon", Table: "coupons", View: "outreach.view|contacts.view", Edit: "outreach.edit", Search: []string{"name", "code"}, Where: "NOT t.for_return", Order: "t.enabled DESC,t.id DESC", Empty: "Give each customer an own code, and see what it sold.",
		Extra: "t.external_id," + couponNums,
		Fields: []Field{f("name", "Name", "text").R().L(), f("kind", "Kind", "enum").E("personal", "shared", "list").D("personal").O().L(), f("shop_id", "Shop", "ref").To("chat_shops").O(), f("code", "Code", "text").O(), f("prefix", "Codes start with", "text").O(),
			f("worth", "Discount", "enum").E("percent", "amount", "shipping", "other").D("percent").O().L(), f("value", "Worth", "num").D(0).B(0, 1e11).O().L(), f("currency", "Currency", "text").O(), f("min_amount", "From an order of", "num").D(0).B(0, 1e11).O(), f("note", "What it gives", "text"),
			f("days", "Good for days", "int").D(0).B(0, 365), f("ends_at", "Ends", "ts").O(), f("once", "Who used one gets no second", "bool").D(true), f("combine", "Together with other discounts", "bool").D(false).O(), f("agents", "Agents may give it", "bool").D(false), f("enabled", "On", "bool").D(true).L(), f("external_id", "Number in the shop", "text").RO(), f("created_at", "Created", "ts").RO()},
		Before: func(h *hook) error {
			if !h.New {
				return nil
			}
			c := coupon{Company: h.ID.Company, Name: h.str("name"), Kind: h.str("kind"), Code: strings.TrimSpace(h.str("code")), Worth: h.str("worth"), Money: strings.ToUpper(h.str("currency")), Note: h.str("note"), Combine: h.str("combine") == "true", Once: h.str("once") == "true"}
			c.Value, _ = strconv.ParseFloat(h.str("value"), 64)
			c.Min, _ = strconv.ParseFloat(h.str("min_amount"), 64)
			h.Vals["code"], h.Vals["currency"] = c.Code, c.Money
			switch {
			case (c.Worth == "percent" || c.Worth == "amount") && c.Value <= 0 || c.Worth == "percent" && c.Value > 100:
				return badField("value", "Say how much it takes off.")
			case c.Worth == "other" && strings.TrimSpace(c.Note) == "":
				return badField("note", "Say what the code gives, for example a free lamp.")
			case c.Money != "" && len(c.Money) != 3:
				return badField("currency", "Use the three letters, for example PKR.")
			case c.Kind == "shared" && !codeShape.MatchString(c.Code):
				return badField("code", "A code has 3 to 40 letters and digits, without spaces.")
			case h.str("prefix") != "" && !regexp.MustCompile(`^[A-Za-z0-9]{1,12}$`).MatchString(h.str("prefix")):
				return badField("prefix", "Use up to 12 letters and digits.")
			}
			if c.Kind != "shared" {
				h.Vals["code"] = ""
			} else {
				var twice bool
				if err := h.Tx.QueryRow(h.R.Context(), "SELECT EXISTS (SELECT 1 FROM coupons WHERE kind='shared' AND lower(code)=lower($1))", c.Code).Scan(&twice); err != nil {
					return err
				} else if twice {
					return badField("code", "There is a coupon with this code already.")
				}
			}
			if c.Kind == "list" {
				h.Vals["shop_id"] = nil
			}
			if v, ok := h.Vals["shop_id"].(string); ok && v != "" {
				if c.Worth == "other" {
					return badField("worth", "A shop can only take something off. For everything else, make the code in the shop yourself and choose no shop here.")
				}
				n, _ := strconv.ParseInt(v, 10, 64)
				l, x, err := h.S.couponShop(h.R.Context(), n)
				if err != nil {
					return badField("shop_id", upper(err.Error())+".")
				}
				if h.Vals["currency"] = first(c.Money, x.Currency); c.Kind == "shared" {
					if v, ok := h.Vals["ends_at"].(string); ok {
						if t, err := time.Parse(time.RFC3339, v); err == nil {
							c.Ends = &t
						}
					}
					ext, err := l.coupon(h.R.Context(), &c, c.Code, c.Ends)
					if err != nil {
						return badField("code", upper(err.Error())+".")
					}
					h.Vals["external_id"] = ext
				}
			}
			return nil
		}})
	define(&Resource{Name: "coupon_codes", Module: smsMod, Label: "Codes", One: "code", Table: "coupon_codes", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, NoDelete: true, Search: []string{"code"}, Order: "t.given_at DESC NULLS LAST,t.id DESC", Empty: "Nobody got a code yet.",
		Extra:  "(SELECT u.number FROM coupon_uses u WHERE u.code_id=t.id ORDER BY u.id LIMIT 1) AS number,(SELECT sum(u.amount)::float8 FROM coupon_uses u WHERE u.code_id=t.id) AS amount",
		Fields: []Field{f("coupon_id", "Coupon", "ref").To("coupons").RO(), f("code", "Code", "text").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("source", "From", "text").RO().L(), f("given_at", "Given", "ts").RO().L(), f("until", "Good until", "ts").RO().L(), f("used_at", "Used", "ts").RO().L()}})
	define(&Resource{Name: "product_waits", Module: smsMod, Label: "Waiting for products", One: "wish", Table: "product_waits", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, Order: "t.id DESC", Empty: "People who want to know when something is back, or cheaper.",
		Extra:  "(SELECT available FROM shop_items i WHERE i.id=t.item_id) AS available,(SELECT url FROM shop_items i WHERE i.id=t.item_id) AS url",
		Fields: []Field{f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("item_id", "Product", "ref").To("shop_items").RO().L(), f("want", "Waits for", "enum").E("stock", "price").RO().L(), f("price", "Price then", "num").RO().L(), f("source", "From", "text").RO().L(), f("created_at", "Since", "ts").RO().L(), f("told_at", "Told", "ts").RO().L()}})
}

type coupon struct {
	ID, Company               int64
	Name, Kind, Code, Prefix  string
	Shop                      *int64
	Worth, Money, Note        string
	Value, Min                float64
	Days                      int
	Ends                      *time.Time
	Once, Combine, Agents, On bool
}

func (s *Server) couponOf(ctx context.Context, company, id int64) (*coupon, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,company_id,name,kind,code,prefix,shop_id,worth,currency,note,value::float8,min_amount::float8,days,ends_at,once,combine,agents,enabled FROM coupons WHERE company_id=$1 AND id=$2", company, id)
	if err != nil {
		return nil, err
	}
	c, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[coupon])
	if db.NotFound(err) {
		return nil, errors.New("this coupon does not exist any more")
	}
	return &c, err
}

// tells is what the code gives, in words for a customer.
func (c *coupon) tells() string {
	switch {
	case c.Note != "":
		return c.Note
	case c.Worth == "percent":
		return strconv.FormatFloat(c.Value, 'f', -1, 64) + "% off"
	case c.Worth == "amount":
		return cash(c.Value, c.Money) + " off"
	case c.Worth == "shipping":
		return "free delivery"
	}
	return ""
}

type givenCode struct {
	Code  string     `json:"code"`
	Until *time.Time `json:"until,omitempty"`
	Gives string     `json:"gives"`
}

var errUsedCode = errors.New("has used this coupon already")

// giveCode gives somebody a code. The same person keeps a code until it is used or too old.
func (s *Server) giveCode(ctx context.Context, company, id, contact int64, source string) (*givenCode, error) {
	return s.makeCode(ctx, company, id, contact, source, false)
}

// freshCode gives a new code every time, also to somebody who has or used one: they paid for it with points.
func (s *Server) freshCode(ctx context.Context, company, id, contact int64, source string) (*givenCode, error) {
	return s.makeCode(ctx, company, id, contact, source, true)
}

func (s *Server) makeCode(ctx context.Context, company, id, contact int64, source string, fresh bool) (*givenCode, error) {
	c, err := s.couponOf(ctx, company, id)
	if err != nil {
		return nil, err
	}
	if !c.On || c.Ends != nil && c.Ends.Before(time.Now()) {
		return nil, fmt.Errorf("the coupon %q is over", c.Name)
	}
	out := &givenCode{Gives: c.tells()}
	var who any
	if contact != 0 {
		who = contact
	}
	if contact != 0 && !fresh {
		m := &s.couponLocks[contact%int64(len(s.couponLocks))] // two messages at the same moment get the same code
		m.Lock()
		defer m.Unlock()
		if c.Once {
			var used bool
			if err := s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM coupon_uses WHERE coupon_id=$1 AND contact_id=$2)", id, contact).Scan(&used); err != nil {
				return nil, err
			} else if used {
				return nil, errUsedCode
			}
		}
		err := s.DB.Sys.QueryRow(ctx, "SELECT code,until FROM coupon_codes WHERE coupon_id=$1 AND contact_id=$2 AND used_at IS NULL AND (until IS NULL OR until>now()+interval '1 hour') ORDER BY id DESC LIMIT 1", id, contact).Scan(&out.Code, &out.Until)
		if err == nil || !db.NotFound(err) {
			return out, err
		}
	}
	if out.Until = c.Ends; c.Days > 0 && c.Kind != "shared" {
		// to the end of the last day, in the time of the company
		var t time.Time
		if err := s.DB.Sys.QueryRow(ctx, "SELECT (date_trunc('day',now() AT TIME ZONE timezone)+make_interval(days=>$2+1)-interval '1 minute') AT TIME ZONE timezone FROM companies WHERE id=$1", company, c.Days).Scan(&t); err != nil {
			return nil, err
		}
		if out.Until == nil || t.Before(*out.Until) {
			out.Until = &t
		}
	}
	ext := ""
	switch c.Kind {
	case "shared":
		out.Code = c.Code
	case "list":
		var left int
		err := s.DB.Sys.QueryRow(ctx, "UPDATE coupon_codes SET contact_id=$2,source=$3,given_at=now(),until=$4 WHERE id=(SELECT id FROM coupon_codes WHERE coupon_id=$1 AND given_at IS NULL ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING code,(SELECT count(*) FROM coupon_codes WHERE coupon_id=$1 AND given_at IS NULL)-1", id, who, source, out.Until).Scan(&out.Code, &left)
		if db.NotFound(err) {
			return nil, fmt.Errorf("the coupon %q has no codes left", c.Name)
		} else if err != nil {
			return nil, err
		}
		if left == 20 || left == 0 {
			s.Hub.ToPerm(company, "outreach.edit", "notice", M{"text": fmt.Sprintf("The coupon %s has %d codes left.", c.Name, left), "link": "/coupons/" + itoa(id), "kind": "error"})
		}
	default:
		for try := 0; ; try++ {
			out.Code = strings.ToUpper(c.Prefix) + randomCode(8)
			if c.Shop == nil {
				break
			}
			l, _, err := s.couponShop(ctx, *c.Shop)
			if err == nil {
				ext, err = l.coupon(ctx, c, out.Code, out.Until)
			}
			if err == nil {
				break
			}
			if !errors.Is(err, errCodeTaken) || try == 3 {
				return nil, err
			}
		}
	}
	if c.Kind != "list" {
		if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO coupon_codes(company_id,coupon_id,code,shared,contact_id,source,given_at,until,external_id) VALUES($1,$2,$3,$4,$5,$6,now(),$7,$8)", company, id, out.Code, c.Kind == "shared", who, source, out.Until, ext); err != nil {
			return nil, err
		}
	}
	s.Emit(company, "coupon.given", M{"contact_id": who, "coupon_id": id, "coupon": c.Name, "code": out.Code, "gives": out.Gives, "until": out.Until, "by": source})
	s.changed("coupons", company)
	return out, nil
}

func randomCode(n int) string {
	const set = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // nothing that looks like something else
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = set[int(b[i])%len(set)]
	}
	return string(b)
}

// fillCoupon puts the code of a person into the values of a message, when the message needs one.
func (s *Server) fillCoupon(ctx context.Context, company, id, contact int64, source string, vars map[string]string, texts ...string) (map[string]string, error) {
	if id == 0 || !slices.ContainsFunc(texts, couponWord.MatchString) {
		return vars, nil
	}
	g, err := s.giveCode(ctx, company, id, contact, source)
	if err != nil {
		return vars, err // the caller may go on without a code
	}
	out := std.Clone(vars)
	if out == nil {
		out = map[string]string{}
	}
	out["coupon"], out["coupon_gives"], out["coupon_until"] = g.Code, g.Gives, s.dayWords(ctx, company, g.Until)
	return out, nil
}

// sampleCoupon shows how a message looks with a code. Nobody gets a code by it.
func (s *Server) sampleCoupon(ctx context.Context, company, id int64, v map[string]string) {
	v["coupon"], v["coupon_gives"], v["coupon_until"] = "TEST-CODE", "10% off", time.Now().AddDate(0, 0, 14).Format("2 January")
	c, err := s.couponOf(ctx, company, id)
	if err != nil {
		return
	}
	v["coupon_gives"], v["coupon_until"] = c.tells(), s.dayWords(ctx, company, c.Ends)
	if t := time.Now().AddDate(0, 0, c.Days); c.Days > 0 && c.Kind != "shared" && (c.Ends == nil || t.Before(*c.Ends)) {
		v["coupon_until"] = s.dayWords(ctx, company, &t)
	}
}

func (s *Server) dayWords(ctx context.Context, company int64, t *time.Time) string {
	if t == nil {
		return ""
	}
	zone := "UTC"
	s.DB.Sys.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&zone)
	if z, err := time.LoadLocation(zone); err == nil {
		return t.In(z).Format("2 January")
	}
	return t.Format("2 January")
}

// ── what the shop does with codes ──

var errCodeTaken = errors.New("the shop has a code like this already")

type couponMaker interface {
	coupon(ctx context.Context, c *coupon, code string, until *time.Time) (ext string, err error)
	couponUses(ctx context.Context, ids []string) (map[string]int, error) // how often each was used, as far as the shop says
}

func (s *Server) couponShop(ctx context.Context, id int64) (couponMaker, *shop, error) {
	x, err := s.shop(ctx, id)
	if err != nil || !x.On {
		return nil, x, errors.New("the shop of this coupon is switched off")
	}
	l, ok := s.link(x).(couponMaker)
	if !ok {
		return nil, x, errors.New("this shop cannot make codes. Use one code for everybody, or a list")
	}
	return l, x, nil
}

func (c shopify) coupon(ctx context.Context, k *coupon, code string, until *time.Time) (string, error) {
	d := M{"title": cutRunes(k.Name+" "+code, 250), "code": code, "startsAt": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), "endsAt": nil, "context": M{"all": "ALL"}, "appliesOncePerCustomer": k.Once || k.Kind == "personal",
		"combinesWith": M{"orderDiscounts": k.Combine, "productDiscounts": k.Combine, "shippingDiscounts": k.Combine || k.Worth != "shipping"}}
	if until != nil {
		d["endsAt"] = until.UTC().Format(time.RFC3339)
	}
	if k.Kind == "personal" {
		d["usageLimit"] = 1
	}
	if k.Min > 0 {
		d["minimumRequirement"] = M{"subtotal": M{"greaterThanOrEqualToSubtotal": fmt.Sprintf("%.2f", k.Min)}}
	}
	type reply struct {
		Node   struct{ ID string } `json:"codeDiscountNode"`
		Errors []struct {
			Code, Message string
		} `json:"userErrors"`
	}
	var out struct {
		Basic *reply `json:"discountCodeBasicCreate"`
		Ship  *reply `json:"discountCodeFreeShippingCreate"`
	}
	const back = "{codeDiscountNode{id} userErrors{code message}}}"
	q := "mutation($d:DiscountCodeBasicInput!){discountCodeBasicCreate(basicCodeDiscount:$d)" + back
	if k.Worth == "shipping" {
		q = "mutation($d:DiscountCodeFreeShippingInput!){discountCodeFreeShippingCreate(freeShippingCodeDiscount:$d)" + back
		delete(d["combinesWith"].(M), "shippingDiscounts") // Shopify never adds two
		d["destination"] = M{"all": true}
	} else {
		worth := M{"percentage": k.Value / 100}
		if k.Worth == "amount" {
			worth = M{"discountAmount": M{"amount": fmt.Sprintf("%.2f", k.Value), "appliesOnEachItem": false}}
		}
		d["customerGets"] = M{"value": worth, "items": M{"all": true}}
	}
	if err := c.gql(ctx, q, M{"d": d}, &out); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "access denied") {
			return "", &shopErr{"Shopify does not allow it. Give the app the right write_discounts", true}
		}
		return "", err
	}
	r := out.Basic
	if r == nil {
		r = out.Ship
	}
	if r == nil {
		return "", &shopErr{"Shopify sent an answer that is not valid", false}
	}
	if len(r.Errors) > 0 {
		if r.Errors[0].Code == "TAKEN" {
			return "", errCodeTaken
		}
		return "", &shopErr{cutRunes("Shopify: "+r.Errors[0].Message, 300), true}
	}
	return r.Node.ID, nil
}

func (c shopify) couponUses(ctx context.Context, ids []string) (map[string]int, error) {
	var out struct {
		Nodes []*struct {
			ID       string
			Discount struct {
				N int `json:"asyncUsageCount"`
			} `json:"codeDiscount"`
		}
	}
	err := c.gql(ctx, "query($i:[ID!]!){nodes(ids:$i){...on DiscountCodeNode{id codeDiscount{...on DiscountCodeBasic{asyncUsageCount} ...on DiscountCodeFreeShipping{asyncUsageCount}}}}}", M{"i": ids}, &out)
	m := map[string]int{}
	for _, n := range out.Nodes {
		if n != nil {
			m[n.ID] = n.Discount.N
		}
	}
	return m, err
}

func (c woo) coupon(ctx context.Context, k *coupon, code string, until *time.Time) (string, error) {
	d := M{"code": code, "description": cutRunes(k.Name, 250), "individual_use": !k.Combine, "discount_type": "percent", "amount": strconv.FormatFloat(k.Value, 'f', -1, 64)}
	switch k.Worth {
	case "amount":
		d["discount_type"] = "fixed_cart"
	case "shipping":
		d["discount_type"], d["amount"], d["free_shipping"] = "fixed_cart", "0", true
	}
	if k.Min > 0 {
		d["minimum_amount"] = fmt.Sprintf("%.2f", k.Min)
	}
	if until != nil {
		d["date_expires_gmt"] = until.UTC().Format("2006-01-02T15:04:05")
	}
	if k.Kind == "personal" {
		d["usage_limit"] = 1
	}
	if k.Kind == "personal" || k.Once {
		d["usage_limit_per_user"] = 1
	}
	var out struct{ ID int64 }
	if _, err := c.call(ctx, "POST", "coupons", d, &out); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return "", errCodeTaken
		}
		return "", err
	}
	return itoa(out.ID), nil
}

func (c woo) couponUses(ctx context.Context, ids []string) (map[string]int, error) {
	m := map[string]int{}
	for l := range slices.Chunk(ids, 100) {
		var out []struct {
			ID int64
			N  int `json:"usage_count"`
		}
		if _, err := c.call(ctx, "GET", "coupons?per_page=100&include="+url.QueryEscape(strings.Join(l, ",")), nil, &out); err != nil {
			return m, err
		}
		for _, x := range out {
			m[itoa(x.ID)] = x.N
		}
	}
	return m, nil
}

func (c shopAPI) coupon(ctx context.Context, k *coupon, code string, until *time.Time) (string, error) {
	var out struct {
		ID anyID `json:"id"`
	}
	n, err := c.call(ctx, "POST", "/coupons", M{"code": code, "type": k.Worth, "value": k.Value, "currency": k.Money, "min_amount": k.Min, "ends_at": until, "once": k.Kind == "personal", "combine": k.Combine}, &out, "coupon-"+code)
	switch {
	case n == 409:
		return "", errCodeTaken
	case n == 404:
		return "", &shopErr{"your shop does not know /coupons yet. It is described in the documentation of the shop connection", true}
	}
	return first(out.ID.String(), code), err
}

// Our own shop connection tells a used code with the order.
func (c shopAPI) couponUses(context.Context, []string) (map[string]int, error) { return nil, nil }

// ── used codes ──

// couponUsed notes that an order used codes. It may hear of the same order several times.
func (s *Server) couponUsed(ctx context.Context, company int64, codes []string, contact *int64, number string, amount float64, cur string) (found int) {
	number = strings.TrimPrefix(strings.TrimSpace(number), "#")
	for _, code := range codes[:min(len(codes), 10)] {
		if code = strings.TrimSpace(code); code == "" || len(code) > 60 {
			continue
		}
		var id, coupon int64
		var row *int64
		var who *int64
		var name string
		err := s.DB.Sys.QueryRow(ctx, `SELECT c.coupon_id,c.id,c.contact_id,k.name FROM coupon_codes c JOIN coupons k ON k.id=c.coupon_id WHERE c.company_id=$1 AND NOT c.shared AND lower(c.code)=lower($2)
			UNION ALL SELECT k.id,(SELECT id FROM coupon_codes c WHERE c.coupon_id=k.id AND c.contact_id=$3 ORDER BY id DESC LIMIT 1),$3::bigint,k.name FROM coupons k WHERE k.company_id=$1 AND k.kind='shared' AND lower(k.code)=lower($2) LIMIT 1`, company, code, contact).Scan(&coupon, &row, &who, &name)
		if err != nil {
			continue
		}
		found++
		if who == nil {
			who = contact
		}
		if row != nil && number != "" { // the shop only said "used" before, now the order is known
			if t, err := s.DB.Sys.Exec(ctx, "UPDATE coupon_uses SET number=$3,amount=$4,currency=$5,contact_id=coalesce(contact_id,$6) WHERE coupon_id=$1 AND code_id=$2 AND number='' AND NOT EXISTS (SELECT 1 FROM coupon_uses WHERE coupon_id=$1 AND number=$3)", coupon, *row, number, amount, cur, who); err == nil && t.RowsAffected() > 0 {
				s.changed("coupons", company)
				continue
			}
		}
		if err := s.DB.Sys.QueryRow(ctx, "INSERT INTO coupon_uses(company_id,coupon_id,code_id,contact_id,number,amount,currency) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING RETURNING id", company, coupon, row, who, number, amount, cur).Scan(&id); err != nil {
			if !db.NotFound(err) {
				slog.Error("coupon", "err", err)
			}
			continue
		}
		if row != nil {
			s.DB.Sys.Exec(ctx, "UPDATE coupon_codes SET used_at=coalesce(used_at,now()) WHERE id=$1", *row)
		}
		s.Emit(company, "coupon.used", M{"contact_id": who, "coupon_id": coupon, "coupon": name, "code": code, "number": number, "amount": amount, "currency": cur})
		s.changed("coupons", company)
	}
	return found
}

// couponTick asks the shops which codes were used, for orders that never reached us.
func (s *Server) couponTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `UPDATE coupon_codes c SET checked_at=now() FROM coupons k WHERE k.id=c.coupon_id AND k.shop_id IS NOT NULL AND c.id IN (
		SELECT id FROM coupon_codes WHERE external_id<>'' AND used_at IS NULL AND given_at>now()-interval '90 days' AND (until IS NULL OR until>now()-interval '1 day') AND coalesce(checked_at,given_at)<now()-interval '30 minutes' ORDER BY checked_at NULLS FIRST LIMIT 400)
		RETURNING k.shop_id,c.company_id,c.contact_id,c.code,c.external_id`)
	if err != nil {
		slog.Error("coupons", "err", err)
		return
	}
	type one struct {
		Shop, Company int64
		Contact       *int64
		Code, Ext     string
	}
	list, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[one])
	by := map[int64][]one{}
	for _, x := range list {
		by[x.Shop] = append(by[x.Shop], x)
	}
	for shop, l := range by {
		k, _, err := s.couponShop(ctx, shop)
		if err != nil {
			continue
		}
		for part := range slices.Chunk(l, 100) {
			ids := make([]string, len(part))
			for i, x := range part {
				ids[i] = x.Ext
			}
			used, err := k.couponUses(ctx, ids)
			if err != nil {
				slog.Warn("used codes", "shop", shop, "err", err)
				break
			}
			for _, x := range part {
				if used[x.Ext] > 0 {
					s.couponUsed(ctx, x.Company, []string{x.Code}, x.Contact, "", 0, "")
				}
			}
		}
	}
}

func (s *Server) couponRoutes() {
	h := s.handle
	const see, edit = "outreach.view", "outreach.edit"
	h("POST /api/coupons/{id}/give", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Contact int64 `json:"contact_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		n := atoi(r.PathValue("id"))
		c, err := s.couponOf(r.Context(), id.Company, n)
		if err != nil {
			return nil, notFound()
		}
		if !c.Agents && id.allow(edit) != nil {
			return nil, forbidden()
		}
		var ok bool // only a contact that this person may see
		if err := s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM contacts WHERE id=$1)", in.Contact).Scan(&ok)
		}); err != nil {
			return nil, err
		} else if !ok {
			return nil, badField("contact_id", "Choose the contact.")
		}
		g, err := s.giveCode(r.Context(), id.Company, n, in.Contact, "by hand")
		if err != nil {
			return nil, bad(upper(err.Error()) + ".")
		}
		return g, nil
	})
	h("GET /api/contacts/{id}/coupons", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		out := M{}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["codes"], err = db.List(r.Context(), tx, "SELECT c.id,c.code,c.given_at,c.until,c.used_at,k.name,k.id AS coupon_id FROM coupon_codes c JOIN coupons k ON k.id=c.coupon_id WHERE c.contact_id=$1 ORDER BY c.id DESC LIMIT 20", atoi(r.PathValue("id"))); err != nil {
				return err
			}
			out["may"], err = db.List(r.Context(), tx, "SELECT id,name FROM coupons WHERE enabled AND (ends_at IS NULL OR ends_at>now()) AND (agents OR $1) ORDER BY name LIMIT 50", id.allow(edit) == nil)
			return err
		})
	})
	h("POST /api/coupons/{id}/codes", edit, func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			Text string `json:"text"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		seen, l := map[string]bool{}, []string{}
		for _, c := range strings.FieldsFunc(in.Text, func(c rune) bool { return strings.ContainsRune(" \t\r\n,;\"", c) }) {
			if k := strings.ToLower(c); codeShape.MatchString(c) && !seen[k] {
				seen[k] = true
				l = append(l, c)
			}
		}
		if len(l) == 0 || len(l) > 100000 {
			return nil, badField("text", "Paste between 1 and 100,000 codes, one in each line.")
		}
		out := M{}
		return out, s.tenant(r, id, func(tx pgx.Tx) error {
			var ok bool
			if tx.QueryRow(r.Context(), "SELECT kind='list' FROM coupons WHERE id=$1", atoi(r.PathValue("id"))).Scan(&ok) != nil {
				return notFound()
			} else if !ok {
				return bad("Only a coupon with a list takes codes.")
			}
			t, err := tx.Exec(r.Context(), "INSERT INTO coupon_codes(company_id,coupon_id,code) SELECT $1,$2,unnest($3::text[]) ON CONFLICT DO NOTHING", id.Company, atoi(r.PathValue("id")), l)
			out["added"], out["known"] = t.RowsAffected(), int64(len(l))-t.RowsAffected()
			return err
		})
	})
	h("GET /api/coupons/{id}/results", see, func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		out, n := M{}, atoi(r.PathValue("id"))
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["sources"], err = db.List(r.Context(), tx, "SELECT coalesce(nullif(c.source,''),'elsewhere') AS source,count(DISTINCT c.id) AS given,count(DISTINCT u.id) AS used,coalesce(sum(u.amount),0)::float8 AS amount FROM coupon_codes c LEFT JOIN coupon_uses u ON u.code_id=c.id WHERE c.coupon_id=$1 AND c.given_at IS NOT NULL GROUP BY 1 ORDER BY 2 DESC", n); err != nil {
				return err
			}
			if out["days"], err = db.List(r.Context(), tx, "SELECT d::date AS day,(SELECT count(*) FROM coupon_codes c WHERE c.coupon_id=$1 AND c.given_at>=d AND c.given_at<d+interval '1 day') AS given,(SELECT count(*) FROM coupon_uses u WHERE u.coupon_id=$1 AND u.at>=d AND u.at<d+interval '1 day') AS used FROM generate_series(current_date-29,current_date,interval '1 day') d ORDER BY 1", n); err != nil {
				return err
			}
			out["orders"], err = db.List(r.Context(), tx, "SELECT u.number,u.amount::float8,u.currency,u.at,u.contact_id,(SELECT name FROM contacts WHERE id=u.contact_id) AS contact,(SELECT code FROM coupon_codes WHERE id=u.code_id) AS code FROM coupon_uses u WHERE u.coupon_id=$1 ORDER BY u.id DESC LIMIT 50", n)
			return err
		})
	})
	s.v1("GET /v1/coupons/{code}", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		return s.couponAsked(r.Context(), k.Company, r.PathValue("code"))
	})
	s.v1("POST /v1/coupons/{code}/use", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Number   string  `json:"number"`
			Amount   float64 `json:"amount"`
			Currency string  `json:"currency"`
			Contact  *int64  `json:"contact_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Number == "" {
			return nil, badField("number", "Send the number of the order.")
		}
		x, err := s.couponAsked(r.Context(), k.Company, r.PathValue("code"))
		if err != nil {
			return nil, err
		}
		var same bool // the same order may be told twice
		s.DB.Sys.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM coupon_uses WHERE coupon_id=$1 AND number=$2)", x["coupon_id"], strings.TrimPrefix(in.Number, "#")).Scan(&same)
		if x["valid"] != true && !same {
			return nil, conflict(x["why"].(string))
		}
		if in.Contact != nil && s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM contacts WHERE id=$1 AND company_id=$2", *in.Contact, k.Company).Scan(in.Contact) != nil {
			return nil, badField("contact_id", "This contact does not exist.")
		}
		s.couponUsed(r.Context(), k.Company, []string{r.PathValue("code")}, in.Contact, in.Number, in.Amount, strings.ToUpper(cutRunes(in.Currency, 3)))
		return M{"used": true}, nil
	})
	s.v1("POST /v1/coupons/give", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Coupon  int64 `json:"coupon_id"`
			Contact int64 `json:"contact_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		var ok bool
		s.DB.Sys.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM contacts WHERE id=$1 AND company_id=$2)", in.Contact, k.Company).Scan(&ok)
		if !ok {
			return nil, badField("contact_id", "This contact does not exist.")
		}
		g, err := s.giveCode(r.Context(), k.Company, in.Coupon, in.Contact, "API")
		if err != nil {
			return nil, bad(upper(err.Error()) + ".")
		}
		return g, nil
	})
	s.v1("POST /v1/waits", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Contact int64  `json:"contact_id"`
			Product string `json:"product_id"`
			Want    string `json:"want"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		var item *int64
		var ok bool
		if err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
			if err = tx.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM contacts WHERE id=$1)", in.Contact).Scan(&ok); err == nil {
				item, _, err = itemOf(r.Context(), tx, k.Company, []string{}, in.Product, "")
			}
			return err
		}); err != nil {
			return nil, err
		}
		if !ok {
			return nil, badField("contact_id", "This contact does not exist.")
		}
		if item == nil {
			return nil, badField("product_id", "No connected shop has this product.")
		}
		return nil, s.waitFor(r.Context(), k.Company, in.Contact, *item, first(in.Want, "stock"), "API")
	})
}

// couponAsked says to a shop whether a code is good. For shops that we are not connected with.
func (s *Server) couponAsked(ctx context.Context, company int64, code string) (M, error) {
	var id int64
	var on, once bool
	var kind string
	var given, until, used, ends *time.Time
	err := s.DB.Sys.QueryRow(ctx, `SELECT k.id,k.kind,k.enabled,k.once,k.ends_at,c.given_at,c.until,c.used_at FROM coupon_codes c JOIN coupons k ON k.id=c.coupon_id WHERE c.company_id=$1 AND NOT c.shared AND lower(c.code)=lower($2)
		UNION ALL SELECT id,kind,enabled,once,ends_at,now(),ends_at,NULL FROM coupons WHERE company_id=$1 AND kind='shared' AND lower(code)=lower($2) LIMIT 1`, company, code).Scan(&id, &kind, &on, &once, &ends, &given, &until, &used)
	if db.NotFound(err) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	c, err := s.couponOf(ctx, company, id)
	if err != nil {
		return nil, err
	}
	why, now := "", time.Now()
	switch {
	case !on || ends != nil && ends.Before(now) || until != nil && until.Before(now):
		why = "This code is over."
	case used != nil:
		why = "This code was used already."
	case given == nil:
		why = "Nobody got this code yet."
	}
	return M{"valid": why == "", "why": why, "coupon_id": id, "name": c.Name, "type": c.Worth, "value": c.Value, "currency": c.Money, "min_amount": c.Min, "gives": c.tells(), "until": until, "combine": c.Combine}, nil
}

// ── people who wait for a product ──

func (s *Server) waitFor(ctx context.Context, company, contact, item int64, want, source string) error {
	if want != "stock" && want != "price" {
		return badField("want", "Wait for stock or price.")
	}
	var name, link string
	err := s.DB.Sys.QueryRow(ctx, "WITH i AS (SELECT id,name,url,price FROM shop_items WHERE id=$3 AND company_id=$1), n AS (INSERT INTO product_waits(company_id,contact_id,item_id,want,price,source) SELECT $1,$2,id,$4,price,$5 FROM i ON CONFLICT DO NOTHING RETURNING id) SELECT name,url FROM i WHERE EXISTS (SELECT 1 FROM n)", company, contact, item, want, source).Scan(&name, &link)
	if db.NotFound(err) { // waits already
		return nil
	} else if err != nil {
		return err
	}
	s.Emit(company, "product.wanted", M{"contact_id": contact, "product": name, "item_id": item, "url": link, "want": want})
	s.changed("product_waits", company)
	return nil
}

// itemTick tells people that something is back or cheaper: those who asked, and known visitors who looked at it.
func (s *Server) itemTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `WITH c AS (UPDATE item_changes SET told_at=now() WHERE id IN (SELECT id FROM item_changes WHERE told_at IS NULL ORDER BY id LIMIT 50 FOR UPDATE SKIP LOCKED) RETURNING *)
		SELECT c.company_id,c.item_id,c.kind,coalesce(c.old_price,0)::float8,i.price::float8,i.currency,i.name,i.url,i.image FROM c JOIN shop_items i ON i.id=c.item_id AND i.available AND NOT i.hidden JOIN companies m ON m.id=c.company_id AND m.status<>'suspended' AND 'outreach'=ANY(m.modules)`)
	if err != nil {
		slog.Error("products", "err", err)
		return
	}
	type change struct {
		Company, Item         int64
		Kind                  string
		Old, Price            float64
		Money, Name, URL, Img string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[change])
	if err != nil {
		slog.Error("products", "err", err)
	}
	for _, c := range list {
		want, looked := "stock", "e.data->>'stock'='false' AND e.at>now()-interval '60 days'"
		if c.Kind == "cheaper" {
			want, looked = "price", "e.at>now()-interval '30 days'"
			if c.Price >= c.Old { // it went up again before we came
				continue
			}
		}
		data := M{"product": c.Name, "item_id": c.Item, "url": c.URL, "image": c.Img, "price": c.Price, "currency": c.Money}
		if c.Kind == "cheaper" {
			data["old_price"], data["percent"] = c.Old, int((c.Old-c.Price)/c.Old*100+.5)
		}
		tell := func(asked, sql string, args ...any) {
			rows, err := s.DB.Sys.Query(ctx, sql, args...)
			if err != nil {
				slog.Error("products", "err", err)
				return
			}
			l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
			for _, k := range l {
				d := std.Clone(data)
				d["contact_id"], d["asked"] = k, asked
				s.Emit(c.Company, "product."+c.Kind, d)
			}
		}
		// First the visitors, who did not ask. Then those who did, who are done with it.
		tell("no", `SELECT DISTINCT v.contact_id FROM site_events e JOIN visitors v ON v.id=e.visitor_id WHERE e.item_id=$1 AND e.kind='product' AND `+looked+` AND v.contact_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM site_sales y WHERE y.contact_id=v.contact_id AND y.at>e.at) AND NOT EXISTS (SELECT 1 FROM product_waits w WHERE w.contact_id=v.contact_id AND w.item_id=$1 AND w.want=$2 AND w.told_at IS NULL) LIMIT 3000`, c.Item, want)
		tell("yes", "UPDATE product_waits SET told_at=now() WHERE item_id=$1 AND want=$2 AND told_at IS NULL AND (want='stock' OR price>$3) RETURNING contact_id", c.Item, want, c.Price)
		s.changed("product_waits", c.Company)
	}
}

// lookTick tells automations about known people who looked at something and left without a cart.
func (s *Server) lookTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `WITH v AS (UPDATE visits v SET told_at=now() FROM sites t,visitors w,companies m WHERE t.id=v.site_id AND w.id=v.visitor_id AND m.id=v.company_id AND m.status<>'suspended' AND v.told_at IS NULL AND w.contact_id IS NOT NULL
			AND v.last_at>now()-interval '1 day' AND v.last_at<now()-make_interval(mins=>t.cart_minutes) AND EXISTS (SELECT 1 FROM site_events e WHERE e.visit_id=v.id AND e.kind='product')
			AND NOT EXISTS (SELECT 1 FROM carts c WHERE c.contact_id=w.contact_id AND c.pieces>0 AND c.updated_at>v.started_at) AND NOT EXISTS (SELECT 1 FROM site_sales y WHERE y.contact_id=w.contact_id AND y.at>v.started_at) RETURNING v.id,v.company_id,w.contact_id,t.name,t.domains[1] AS host)
		SELECT v.company_id,v.contact_id,v.name,p.name,p.item_id,p.amount::float8,p.currency,'https://'||ltrim(v.host,'*.')||p.path,coalesce(p.data->>'img',''),coalesce(p.data->>'stock','')<>'false',(SELECT string_agg(DISTINCT e.name,', ') FROM site_events e WHERE e.visit_id=v.id AND e.kind='product') FROM v JOIN LATERAL (SELECT * FROM site_events e WHERE e.visit_id=v.id AND e.kind='product' ORDER BY e.id DESC LIMIT 1) p ON true`)
	if err != nil {
		slog.Error("visits", "err", err)
		return
	}
	var company, contact int64
	var site, product, cur, link, img, all string
	var item *int64
	var price *float64
	var stock bool
	if _, err := pgx.ForEachRow(rows, []any{&company, &contact, &site, &product, &item, &price, &cur, &link, &img, &stock, &all}, func() error {
		s.Emit(company, "site.product_left", M{"contact_id": contact, "site": site, "product": product, "products": all, "item_id": item, "price": price, "currency": cur, "url": link, "image": img, "available": stock})
		return nil
	}); err != nil {
		slog.Error("visits", "err", err)
	}
}
