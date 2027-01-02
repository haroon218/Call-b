package api

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The pages of returns: the list and the settings in the panel, and what customers see.

func returnResources() {
	define(&Resource{Name: "returns", Module: parcelMod, Label: "Returns", One: "return", Table: "returns", View: "returns.view", Edit: "returns.edit", NoCreate: true, NoDelete: true, Search: []string{"order_no", "name", "phone", "email", "tracking"}, Find: []string{"'R'||t.id"}, Order: "t.id DESC", Empty: "When a customer asks to send something back, the request arrives here.",
		Extra: "'R'||t.id AS number,t.code,t.chat_order_id,t.order_id,t.conversation_id,t.items,t.photos,t.tracking,t.carrier,t.why,t.fee,t.send_back,t.shop_pays,t.way,t.reference,t.paid_back::float8 AS paid_back,t.credit,t.coupon_id,t.bill_id,t.new_order_id,t.restocked,t.history,t.decided_at,t.sent_at,t.arrived_at,t.done_at,t.delivered_at,(SELECT x.name FROM return_rules x WHERE x.id=t.rule_id) AS rule,(SELECT b.label FROM bills b WHERE b.id=t.bill_id) AS bill,(SELECT json_agg(json_build_object('token',m.token,'name',m.name)) FROM media_files m WHERE m.id=ANY(t.photos)) AS pictures",
		Marks: map[string]string{"open": "t.state IN ('asked','approved','sent','arrived')", "waits": "t.state IN ('asked','arrived')"},
		Flags: [][2]string{{"open", "Open"}, {"waits", "Waits for us"}},
		Fields: []Field{f("order_no", "Order", "text").RO().L(), f("name", "Customer", "text").RO().L(), f("phone", "Phone", "phone").RO(), f("email", "Email", "email").RO(), f("city", "City", "text").RO(), f("contact_id", "Contact", "ref").To("contacts").RO(), f("reason_id", "Reason", "ref").To("return_reasons").RO(), f("reason", "Reason in words", "text").RO().L(), f("words", "What the customer writes", "text").RO(), f("wish", "Wish", "enum").E("refund", "exchange", "credit", "keep").RO().L(), f("instead", "Wants instead", "text").RO(), f("state", "State", "enum").E(returnStates...).RO().L(), f("amount", "Worth", "num").RO().L(), f("currency", "Currency", "text").RO(), f("whole", "The whole order", "bool").RO(), f("source", "Asked", "enum").E("page", "chat", "person", "api").RO(), f("note", "Note", "long"), f("created_at", "Asked on", "ts").RO().L(),
			f("products", "Products", "text").X("(SELECT string_agg(i->>'name',', ') FROM jsonb_array_elements(t.items) i)").RO(), f("pieces", "Number of pieces", "int").X("(SELECT coalesce(sum((i->>'qty')::int),0)::int FROM jsonb_array_elements(t.items) i)").RO(), f("photo", "Has a photo", "bool").X("(t.photos<>'{}')").RO(),
			f("before", "Returns in the last 12 months", "int").X("(SELECT count(*)::int FROM returns p WHERE p.company_id=t.company_id AND p.id<t.id AND p.created_at>now()-interval '1 year' AND p.state NOT IN ('declined','cancelled') AND (p.contact_id=t.contact_id OR p.phone<>'' AND p.phone=t.phone))").RO(),
			f("bought", "Orders in the last 12 months", "int").X("(SELECT count(*)::int FROM chat_orders o WHERE o.company_id=t.company_id AND o.kind='order' AND o.status<>'cancelled' AND o.created_at>now()-interval '1 year' AND (o.contact_id=t.contact_id OR o.phone<>'' AND o.phone=t.phone))+(SELECT count(*)::int FROM orders o WHERE o.company_id=t.company_id AND o.kind='order' AND o.status<>'cancelled' AND o.created_at>now()-interval '1 year' AND (o.contact_id=t.contact_id OR o.phone<>'' AND o.phone=t.phone) AND NOT EXISTS (SELECT 1 FROM chat_orders c WHERE c.robo_id=o.id))").RO(),
			f("age", "Days since it came", "int").X("extract(day FROM t.created_at-coalesce(t.delivered_at,t.created_at))::int").RO()}})
	define(&Resource{Name: "return_reasons", Module: parcelMod, Label: "Reasons for returns", One: "reason", Table: "return_reasons", View: "returns.view", Edit: "returns.edit", Order: "t.position,t.id", Empty: "Customers choose one of these reasons.",
		Extra:  "(SELECT count(*) FROM returns r WHERE r.reason_id=t.id AND r.created_at>now()-interval '90 days') AS used",
		Fields: []Field{f("name", "Reason", "text").R().L(), f("photo", "Ask for a photo", "bool").D(false).L(), f("shop_pays", "It is our fault", "bool").D(false).L().H("Then nothing is taken off for the way back."), f("days", "Longer time (days)", "int").D(0).B(0, 730).L().H("0: as long as all other returns."), f("ask", "Hint for the customer", "text").H("For example: Please add a photo of the damage."), f("active", "On", "bool").D(true).L(), f("position", "Position", "int").D(0)}})
	define(&Resource{Name: "return_rules", Module: parcelMod, Label: "Return rules", One: "rule", Table: "return_rules", View: "returns.view", Edit: "returns.edit", Order: "t.position,t.id", Empty: "Without rules, a person looks at every return.",
		Extra:  "(SELECT count(*) FROM returns r WHERE r.rule_id=t.id AND r.created_at>now()-interval '30 days') AS used",
		Fields: []Field{f("name", "Name", "text").R().L(), f("conds", "Which returns", "json").D([]any{}), f("act", "What happens", "enum").E("approve", "keep", "decline", "review").D("approve").L(), f("say", "Words for the customer", "long").H("Part of the message as {{reason}}. For a no, say why."), f("active", "On", "bool").D(true).L(), f("position", "Position", "int").D(0)},
		Before: func(h *hook) error {
			if v, ok := h.Vals["conds"].(string); ok {
				_, _, err := returnFilter([]byte(v), "UTC", 1)
				return err
			}
			return nil
		},
		After: func(h *hook) error {
			var bad bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT act='decline' AND trim(say)='' FROM return_rules WHERE id=$1", h.Row).Scan(&bad); err != nil {
				return err
			}
			if bad {
				return badField("say", "Tell the customer why it is not possible.")
			}
			return nil
		}})
	define(&Resource{Name: "return_texts", Module: parcelMod, Label: "Return messages", One: "message", Table: "return_texts", View: "returns.view", Edit: "returns.edit", NoDelete: true, Order: "array_position('{asked,approved,remind,arrived,done,declined}',t.state)",
		Fields: []Field{f("state", "State", "enum").E("asked", "approved", "remind", "arrived", "done", "declined").R().O().L(), f("enabled", "On", "bool").D(false).L(), f("text", "Words", "long").L(), f("template_id", "Template", "ref").To("wa_templates"), f("by_sms", "By SMS", "bool").D(false), f("by_mail", "By email", "bool").D(true)},
		After: func(h *hook) error {
			var bad bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT enabled AND trim(text)='' FROM return_texts WHERE id=$1", h.Row).Scan(&bad); err != nil {
				return err
			}
			if bad {
				return badField("text", "Write the message first.")
			}
			return nil
		}})
}

func (b *soldOrder) shown(u *returnSetup) M {
	l := []M{}
	for i, x := range b.Lines {
		l = append(l, M{"line": i, "name": x.Name, "sku": x.SKU, "image": x.Image, "quantity": x.Qty, "left": x.Left, "price": x.Price, "blocked": u.blocked(x.Name)})
	}
	return M{"order": b.No, "name": b.Name, "phone": b.Phone, "email": b.Email, "amount": b.Amount, "currency": b.Currency, "contact_id": deref(b.Contact), "delivered_at": b.Delivered, "created_at": b.Created, "state": b.State, "status": b.Status, "items": l}
}

func (s *Server) returnRoutes() {
	h := s.handle
	mine := func(r *http.Request, id *Ident) (*sentBack, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		return s.returnBy(r.Context(), "r.id=$1 AND r.company_id=$2", n, id.Company)
	}
	// step is one thing that a person does with a return.
	step := func(path, said string, f func(r *http.Request, id *Ident, x *sentBack) error) {
		h("POST /api/returns/{id}/"+path, "returns.edit", func(r *http.Request, id *Ident) (any, error) {
			x, err := mine(r, id)
			if err != nil {
				return nil, err
			}
			if err = f(r, id, x); err != nil {
				return nil, err
			}
			s.audit(r, id, said, "returns", x.ID, M{"number": x.no(), "state": x.State})
			return M{"state": x.State, "number": x.no(), "credit": x.Credit, "new_order_id": x.NewOrder}, nil
		})
	}
	h("GET /api/return-setup", "returns.view", func(r *http.Request, id *Ident) (any, error) {
		u, err := s.returnSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		return M{"setup": u, "page": s.returnPage(id.Company, u, "")}, nil
	})
	h("PUT /api/return-setup", "returns.edit", s.returnSetupSave)
	h("GET /api/returns/order", "returns.view", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		b, err := s.boughtBy(r.Context(), id.Company, r.URL.Query().Get("number"))
		if err != nil {
			var e *Err
			if errors.As(err, &e) && e.Status == 404 {
				return nil, badField("number", "There is no order with this number.")
			}
			return nil, err
		}
		u, err := s.returnSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		l, err := s.returnReasons(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		out := b.shown(u)
		out["late"] = b.late(u.longest(l))
		return out, nil
	})
	h("POST /api/returns", "returns.view", func(r *http.Request, id *Ident) (any, error) {
		if !id.moduleOn(parcelMod) {
			return nil, forbidden()
		}
		var in struct {
			returnAsk
			Order string `json:"order"`
			Conv  int64  `json:"conversation_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		b, err := s.boughtBy(r.Context(), id.Company, in.Order)
		if err != nil {
			return nil, err
		}
		if in.Conv != 0 {
			var ok bool
			if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM conversations WHERE id=$1 AND company_id=$2", in.Conv, id.Company).Scan(&ok); !ok {
				return nil, badField("conversation_id", "This chat does not exist.")
			}
			in.returnAsk.Conv = in.Conv
		}
		in.Source, in.User, in.Who = "person", id.User, id.Name
		x, err := s.makeReturn(r.Context(), b, in.returnAsk)
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "asked for a return", "returns", x.ID, M{"number": x.no(), "order": x.OrderNo})
		return M{"id": x.ID, "number": x.no(), "state": x.State}, nil
	})
	step("decide", "decided a return", func(r *http.Request, id *Ident, x *sentBack) error {
		var in struct{ Act, Why string }
		if err := body(r, &in); err != nil {
			return err
		}
		if in.Act == "decline" && strings.TrimSpace(in.Why) == "" {
			return badField("why", "Tell the customer why it is not possible.")
		}
		return s.decideReturn(r.Context(), x, in.Act, in.Why, id.User, id.Name)
	})
	step("sent", "noted that goods come back", func(r *http.Request, id *Ident, x *sentBack) error {
		var in struct{ Tracking, Carrier string }
		if err := body(r, &in); err != nil {
			return err
		}
		return s.sendReturn(r.Context(), x, in.Tracking, in.Carrier, id.Name)
	})
	step("arrived", "took goods back", func(r *http.Request, id *Ident, x *sentBack) error {
		var in struct {
			Restock bool
			Note    string
		}
		if err := body(r, &in); err != nil {
			return err
		}
		return s.arriveReturn(r.Context(), x, in.Restock, in.Note, id.Name)
	})
	step("finish", "finished a return", func(r *http.Request, id *Ident, x *sentBack) error {
		var in returnEnd
		if err := body(r, &in); err != nil {
			return err
		}
		return s.endReturn(r.Context(), x, in, id.User, id.Name)
	})
	step("cancel", "cancelled a return", func(r *http.Request, id *Ident, x *sentBack) error {
		var in struct{ Why string }
		if err := body(r, &in); err != nil {
			return err
		}
		return s.cancelReturn(r.Context(), x, in.Why, id.Name)
	})
	// The invoices that can get a credit note for this return.
	h("GET /api/returns/{id}/bills", "returns.edit", func(r *http.Request, id *Ident) (any, error) {
		x, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		if x.Contact == nil || !id.moduleOn("crm") || !id.Can("bills.edit") {
			return []M{}, nil
		}
		rows, err := s.DB.Sys.Query(r.Context(), "SELECT id,label,title,(total-credited)::float8,currency FROM bills WHERE company_id=$1 AND contact_id=$2 AND kind='invoice' AND status IN ('open','paid') AND total>credited AND currency=$3 ORDER BY id DESC LIMIT 20", id.Company, *x.Contact, x.Currency)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(r pgx.CollectableRow) (M, error) {
			var n int64
			var label, title, cur string
			var left float64
			err := r.Scan(&n, &label, &title, &left, &cur)
			return M{"id": n, "label": label, "title": title, "left": left, "currency": cur}, err
		})
	})

	s.v1("POST /v1/returns", "parcels", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			returnAsk
			Order  string `json:"order"`
			Reason string `json:"reason"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		b, err := s.boughtBy(r.Context(), k.Company, in.Order)
		if err != nil {
			return nil, err
		}
		l, err := s.returnReasons(r.Context(), k.Company)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for _, x := range l {
			names = append(names, x.Name)
			if strings.EqualFold(x.Name, strings.TrimSpace(in.Reason)) {
				in.returnAsk.Reason = x.ID
			}
		}
		if in.returnAsk.Reason == 0 {
			return nil, badField("reason", "Use one of: "+strings.Join(names, ", ")+".")
		}
		if len(in.Lines) == 0 { // everything that is left
			for i, x := range b.Lines {
				in.Lines = append(in.Lines, backLine{i, x.Left})
			}
		}
		in.Source, in.Who = "api", k.Name
		x, err := s.makeReturn(r.Context(), b, in.returnAsk)
		if err != nil {
			return nil, err
		}
		return s.returnData(x), nil
	})
	s.v1("GET /v1/returns/{number}", "parcels", func(r *http.Request, k *apiKey) (any, error) {
		x, err := s.returnBy(r.Context(), "r.company_id=$1 AND 'R'||r.id=upper($2)", k.Company, r.PathValue("number"))
		if err != nil {
			return nil, err
		}
		return s.returnData(x), nil
	})
	s.v1("POST /v1/returns/{number}/arrived", "parcels", func(r *http.Request, k *apiKey) (any, error) {
		x, err := s.returnBy(r.Context(), "r.company_id=$1 AND 'R'||r.id=upper($2)", k.Company, r.PathValue("number"))
		if err != nil {
			return nil, err
		}
		var in struct {
			Restock bool   `json:"restock"`
			Note    string `json:"note"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if err = s.arriveReturn(r.Context(), x, in.Restock, in.Note, k.Name); err != nil {
			return nil, err
		}
		return s.returnData(x), nil
	})
	s.returnPages()
}

func (s *Server) returnSetupSave(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	u, err := s.returnSetup(ctx, id.Company)
	if err != nil {
		return nil, err
	}
	code := u.Code
	if err = body(r, u); err != nil {
		return nil, err
	}
	u.Code = code
	for _, c := range []struct {
		field     string
		v, lo, hi float64
	}{{"days", float64(u.Days), 1, 730}, {"credit_extra", u.Extra, 0, 100}, {"credit_days", float64(u.CreditOK), 0, 3650}, {"keep_off", u.Keep, 0, 100}, {"fee", u.Fee, 0, 1e9}, {"send_days", float64(u.SendDays), 0, 180}} {
		if !(c.v >= c.lo && c.v <= c.hi) {
			return nil, badField(c.field, fmt.Sprintf("Enter a number from %g to %g.", c.lo, c.hi))
		}
	}
	u.Wishes = slices.DeleteFunc(slices.Clone(returnWishes), func(w string) bool { return !slices.Contains(u.Wishes, w) })
	if len(u.Wishes) == 0 {
		return nil, badField("wishes", "Offer at least one thing: money, another product or a credit.")
	}
	l := []string{}
	for _, x := range u.Excluded {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(l, x) {
			l = append(l, x)
		}
	}
	if u.Excluded = l; len(l) > 500 || len([]rune(u.Address)) > 500 || len([]rune(u.How)) > 2000 || len([]rune(u.PageText)) > 1000 {
		return nil, bad("One of the texts is too long.")
	}
	if u.On && strings.TrimSpace(u.Address) == "" {
		return nil, badField("address", "Write where the customers send the goods.")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		if u.Owner != nil {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM users WHERE id=$1", *u.Owner).Scan(&ok); !ok {
				return badField("owner_id", "This person does not exist.")
			}
		}
		set, args := []string{}, []any{id.Company}
		for i, c := range strings.Split(returnSetupCols, ",") {
			set, args = append(set, fmt.Sprintf("%s=$%d", c, i+2)), append(args, u.all()[i])
		}
		_, err := tx.Exec(ctx, "UPDATE return_setup SET "+strings.Join(set, ",")+" WHERE company_id=$1", args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "return_setup", "", nil)
	return M{"setup": u, "page": s.returnPage(id.Company, u, "")}, nil
}

// ── what customers see ──

var returnHTML = template.Must(template.New("returnpage.html").Funcs(template.FuncMap{"upto": func(n int) []int {
	l := []int{}
	for i := 0; i <= n; i++ {
		l = append(l, i)
	}
	return l
}}).ParseFS(parcelFiles, "returnpage.html"))

func (s *Server) returnPages() {
	shop := func(f func(w http.ResponseWriter, r *http.Request, company int64, u *returnSetup) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			company, u, err := s.returnSetupBy(r.Context(), "code=$1 AND EXISTS(SELECT 1 FROM companies k WHERE k.id=company_id AND k.status<>'suspended')", r.PathValue("code"))
			if err != nil || !u.On {
				http.Error(w, "This page does not exist.", 404)
				return nil
			}
			return f(w, r, company, u)
		}
	}
	s.public("GET /send-back/{code}", shop(func(w http.ResponseWriter, r *http.Request, company int64, u *returnSetup) error {
		no := r.URL.Query().Get("order")
		if no != "" {
			if b, err := s.boughtBy(r.Context(), company, no); err == nil && s.signedIn(r, b) {
				return s.returnForm(w, r, company, u, b, returnAsk{}, "", nil)
			}
		}
		return s.returnStart(w, r, company, no, "", "", 200)
	}))
	s.public("POST /send-back/{code}", shop(func(w http.ResponseWriter, r *http.Request, company int64, u *returnSetup) error {
		if !s.limits.ok("sendback:"+s.ip(r), 30, 10*time.Minute) {
			return s.returnStart(w, r, company, "", "", "Too many tries. Wait a few minutes.", 429)
		}
		r.Body = http.MaxBytesReader(w, r.Body, 62<<20)
		if err := r.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			return s.returnStart(w, r, company, "", "", "The photos are too large. Use at most 6 photos with 10 MB each.", 413)
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		g := r.PostForm.Get
		no, proof := g("order"), g("proof")
		b, err := s.boughtBy(r.Context(), company, no)
		if err != nil || !s.signedIn(r, b) && !b.theirs(proof, s.countryOf(r.Context(), company)) {
			return s.returnStart(w, r, company, no, proof, "We found no order with this number for this phone number or email address.", 404)
		}
		if g("act") != "send" {
			return s.returnForm(w, r, company, u, b, returnAsk{}, proof, nil)
		}
		in := returnAsk{Reason: atoi(g("reason")), Words: g("words"), Wish: g("wish"), Instead: g("instead"), Source: "page"}
		for i := range b.Lines {
			in.Lines = append(in.Lines, backLine{i, int(atoi(g("q" + strconv.Itoa(i))))})
		}
		if r.MultipartForm != nil {
			l := r.MultipartForm.File["photo"]
			if len(l) > 6 {
				return s.returnForm(w, r, company, u, b, in, proof, badField("photo", "At most 6 photos."))
			}
			in.Photos, err = s.takePhotos(r.Context(), company, l)
		}
		var x *sentBack
		if err == nil {
			x, err = s.makeReturn(r.Context(), b, in)
		}
		if err != nil {
			s.dropPhotos(r, company, in.Photos)
			var e *Err
			if !errors.As(err, &e) {
				return err
			}
			return s.returnForm(w, r, company, u, b, in, proof, e)
		}
		http.Redirect(w, r, "/send-back/r/"+x.Code, http.StatusSeeOther)
		return nil
	}))
	open := func(f func(w http.ResponseWriter, r *http.Request, x *sentBack) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			x, err := s.returnBy(r.Context(), "r.code=$1 AND EXISTS(SELECT 1 FROM companies k WHERE k.id=r.company_id AND k.status<>'suspended')", r.PathValue("code"))
			if err != nil {
				http.Error(w, "This link does not exist.", 404)
				return nil
			}
			return f(w, r, x)
		}
	}
	s.public("GET /send-back/r/{code}", open(func(w http.ResponseWriter, r *http.Request, x *sentBack) error { return s.returnShow(w, r, x, "") }))
	s.public("POST /send-back/r/{code}", open(func(w http.ResponseWriter, r *http.Request, x *sentBack) error {
		if !s.limits.ok("return:"+x.Code, 20, 10*time.Minute) {
			return s.returnShow(w, r, x, "Too many tries. Wait a few minutes.")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if r.ParseForm() != nil {
			return s.returnShow(w, r, x, "The form could not be read. Try again.")
		}
		err := error(conflict("This is not possible any more."))
		switch act := r.PostForm.Get("act"); {
		case act == "sent":
			err = s.sendReturn(r.Context(), x, r.PostForm.Get("tracking"), r.PostForm.Get("carrier"), "")
		case act == "cancel" && (x.State == "asked" || x.State == "approved"):
			err = s.cancelReturn(r.Context(), x, "The customer changed their mind.", "")
		}
		var e *Err
		if errors.As(err, &e) {
			return s.returnShow(w, r, x, e.Message)
		} else if err != nil {
			return err
		}
		if x.State == "sent" {
			s.returnNotice(r.Context(), x, "sent the goods of return "+x.no()+".")
		}
		http.Redirect(w, r, "/send-back/r/"+x.Code, http.StatusSeeOther)
		return nil
	}))
}

func (s *Server) dropPhotos(r *http.Request, company int64, ids []int64) {
	if len(ids) == 0 {
		return
	}
	rows, err := s.DB.Sys.Query(r.Context(), "DELETE FROM media_files WHERE company_id=$1 AND id=ANY($2) RETURNING token", company, ids)
	if err != nil {
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, t := range l {
		os.Remove(s.mediaPath(t))
	}
}

// signedIn: a customer in the portal does not have to prove that the order is theirs.
func (s *Server) signedIn(r *http.Request, b *soldOrder) bool {
	if b.Contact == nil {
		return false
	}
	_, g := s.acctOf(r, b.Company)
	return g != nil && slices.Contains(g.IDs, *b.Contact)
}

func (s *Server) returnRender(w http.ResponseWriter, r *http.Request, company int64, d M, status int) error {
	l := s.brand(r.Context(), company)
	d["Shop"], d["Look"] = l.Customer, l.page()
	d["My"], _ = s.acctOf(r, company)
	pageHead(w)
	w.WriteHeader(status)
	return returnHTML.Execute(w, d)
}

func (s *Server) returnStart(w http.ResponseWriter, r *http.Request, company int64, no, proof, problem string, status int) error {
	u, err := s.returnSetup(r.Context(), company)
	if err != nil {
		return err
	}
	if _, g := s.acctOf(r, company); g != nil && proof == "" {
		proof = first(g.Email, plus(g.Phone))
	}
	return s.returnRender(w, r, company, M{"Page": "start", "No": no, "Proof": proof, "Bad": problem, "Text": u.PageText, "Days": counted(u.Days, "day")}, status)
}

func (s *Server) returnForm(w http.ResponseWriter, r *http.Request, company int64, u *returnSetup, b *soldOrder, in returnAsk, proof string, problem *Err) error {
	l, err := s.returnReasons(r.Context(), company)
	if err != nil {
		return err
	}
	d, status := M{"Page": "form", "B": b, "Proof": proof, "In": in, "Reasons": l, "U": u, "Late": b.late(u.longest(l))}, 200
	lines := []M{}
	for i, x := range b.Lines {
		q := 0
		for _, y := range in.Lines {
			if y.Line == i {
				q = y.Qty
			}
		}
		if problem == nil && len(b.Lines) == 1 {
			q = x.Left
		}
		lines = append(lines, M{"I": i, "Name": x.Name, "Left": x.Left, "Q": q, "Price": map[bool]string{true: cash(x.Price, b.Currency)}[x.Price > 0], "No": u.blocked(x.Name)})
	}
	wishes := []M{}
	for _, x := range u.Wishes {
		m := M{"K": x, "L": map[string]string{"refund": "My money back", "exchange": "Another product", "credit": "A credit for the shop"}[x]}
		switch {
		case x == "credit" && u.Extra > 0:
			m["Sub"] = strconv.FormatFloat(u.Extra, 'f', -1, 64) + "% more than the price"
		case x == "refund" && u.Fee > 0:
			m["Sub"] = cash(u.Fee, b.Currency) + " are taken off for the way back, unless it was our fault"
		}
		wishes = append(wishes, m)
	}
	if u.Keep > 0 {
		wishes = append(wishes, M{"K": "keep", "L": "Keep it and get " + strconv.FormatFloat(u.Keep, 'f', -1, 64) + "% back", "Sub": "You do not have to send anything"})
	}
	d["Lines"], d["Wishes"] = lines, wishes
	if problem != nil {
		d["Bad"], status = problem.Message, problem.Status
	}
	return s.returnRender(w, r, company, d, status)
}

func (s *Server) returnShow(w http.ResponseWriter, r *http.Request, x *sentBack, problem string) error {
	u, err := s.returnSetup(r.Context(), x.Company)
	if err != nil {
		return err
	}
	d := M{"Page": "state", "R": x, "No": x.no(), "U": u, "Bad": problem, "Result": x.result(), "Amount": cash(x.Amount-x.Fee, x.Currency), "Wish": map[string]string{"refund": "Money back", "exchange": "Another product", "credit": "A credit for the shop", "keep": "Keep the goods, part of the price back"}[x.Wish]}
	d["Say"] = map[string]string{"asked": "We have your request and look at it. We write to you soon.", "approved": "You can send the goods back.", "sent": "Your goods are on the way to us.", "arrived": "Your goods have arrived. We finish it in the next days.", "done": "This return is finished.", "declined": "We cannot take these goods back.", "cancelled": "This return was cancelled."}[x.State]
	if x.State == "arrived" && !x.SendBack {
		d["Say"] = "You can keep the goods. Your money comes back in the next days."
	}
	if x.State == "approved" && u.SendDays > 0 {
		d["Until"] = x.Decided.AddDate(0, 0, u.SendDays).In(s.loc(r.Context(), x.Company)).Format("2 January 2006")
	}
	return s.returnRender(w, r, x.Company, d, map[bool]int{true: 409, false: 200}[problem != ""])
}

func returnReport(sp span, one, list query) {
	const in = "r.created_at>=$1 AND r.created_at<$2"
	const sums = "count(*) AS n,count(*) FILTER (WHERE r.state='done') AS done,count(*) FILTER (WHERE r.state='declined') AS declined,count(*) FILTER (WHERE r.state='done' AND (r.wish IN ('exchange','credit','keep'))) AS kept"
	one("totals", "SELECT "+sums+",count(*) FILTER (WHERE r.state IN ('asked','approved','sent','arrived')) AS open,coalesce(avg(extract(epoch FROM r.done_at-r.created_at)/86400) FILTER (WHERE r.state='done'),0)::float8 AS days,(SELECT count(*) FROM chat_orders o WHERE o.kind='order' AND o.status<>'cancelled' AND o.created_at>=$1 AND o.created_at<$2)+(SELECT count(*) FROM orders o WHERE o.kind='order' AND o.status<>'cancelled' AND o.created_at>=$1 AND o.created_at<$2 AND NOT EXISTS (SELECT 1 FROM chat_orders c WHERE c.robo_id=o.id)) AS orders FROM returns r WHERE "+in, sp.from, sp.to)
	list("money", "SELECT r.currency AS name,coalesce(sum(r.amount),0)::float8 AS asked,coalesce(sum(r.paid_back),0)::float8 AS paid,coalesce(sum(r.amount) FILTER (WHERE r.state='done' AND r.wish IN ('exchange','credit')),0)::float8 AS kept FROM returns r WHERE r.currency<>'' AND "+in+" GROUP BY 1 ORDER BY asked DESC LIMIT 6", sp.from, sp.to)
	list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,count(r.id) AS n FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN returns r ON (r.created_at AT TIME ZONE $3)::date=d::date AND "+in+" GROUP BY d ORDER BY d", sp.from, sp.to, sp.tz)
	list("reasons", "SELECT r.reason AS name,"+sums+" FROM returns r WHERE "+in+" GROUP BY 1 ORDER BY n DESC", sp.from, sp.to)
	list("products", "SELECT i->>'name' AS name,sum((i->>'qty')::int)::int AS pieces,count(DISTINCT r.id) AS n,mode() WITHIN GROUP (ORDER BY r.reason) AS reason FROM returns r,jsonb_array_elements(r.items) i WHERE "+in+" AND r.state NOT IN ('cancelled') GROUP BY 1 ORDER BY pieces DESC,name LIMIT 15", sp.from, sp.to)
	list("wishes", "SELECT r.wish AS name,"+sums+" FROM returns r WHERE "+in+" GROUP BY 1 ORDER BY n DESC", sp.from, sp.to)
	list("cities", "SELECT initcap(r.city) AS name,"+sums+" FROM returns r WHERE r.city<>'' AND "+in+" GROUP BY 1 ORDER BY n DESC LIMIT 12", sp.from, sp.to)
}
