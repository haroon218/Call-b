package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Rich templates, customer forms (WhatsApp Flows), and the catalogue with orders from chats.

func richResources() {
	t := resources["wa_templates"]
	t.Extra += ",t.handles,(SELECT token FROM media_files m WHERE m.id=t.header_file) AS header_token,(SELECT count(*) FROM messages m WHERE m.company_id=t.company_id AND m.kind='template' AND m.media->>'template'=t.id::text) AS uses"
	t.Fields = append(t.Fields, f("header_kind", "Header is", "enum").E("text", "image", "video", "document").D("text"), f("header_file", "Header file", "ref").To("media_files"), f("offer", "Limited offer", "json").D(M{}), f("cards", "Cards", "json").D([]any{}))
	old := t.Before
	t.Before = func(h *hook) error {
		if err := old(h); err != nil {
			return err
		}
		return templateRules(h)
	}
	define(&Resource{Name: "chat_forms", Module: "meta", Label: "Customer forms", One: "form", Table: "chat_forms", View: "inbox.view", Edit: "meta.edit", Search: []string{"name"}, Order: "t.id DESC", Empty: "Forms that open inside WhatsApp, for bookings, leads or feedback.",
		Extra: "t.external_id,t.problems,(SELECT count(*) FROM chat_form_answers x WHERE x.form_id=t.id) AS answers",
		Fields: []Field{f("name", "Name", "text").R().L(), f("account_id", "WhatsApp account", "ref").To("meta_accounts").R().O().L(), f("category", "Purpose", "enum").E("LEAD_GENERATION", "APPOINTMENT_BOOKING", "SIGN_UP", "CONTACT_US", "CUSTOMER_SUPPORT", "SURVEY", "OTHER").D("LEAD_GENERATION").L(),
			f("pages", "Pages", "json").D([]any{}), f("invite", "Message with the form", "long"), f("button", "Button", "text").D("Open form"), f("thanks", "Answer after the form", "long"), f("status", "Status", "text").RO().L()},
		Before: func(h *hook) error {
			if !h.New {
				var st string
				h.Tx.QueryRow(h.R.Context(), "SELECT status FROM chat_forms WHERE id=$1", h.Row).Scan(&st)
				if _, ok := h.Vals["pages"]; ok && st != "draft" {
					return conflict("Meta does not allow changes to a published form. Make a copy instead.")
				}
			}
			if v := h.str("button"); len([]rune(v)) > 20 {
				return badField("button", "Use at most 20 characters.")
			}
			if _, ok := h.Vals["pages"]; ok {
				var p []formPage
				if json.Unmarshal([]byte(h.str("pages")), &p) != nil {
					return badField("pages", "The pages cannot be read.")
				}
				return formOK(p)
			}
			return nil
		}})
	define(&Resource{Name: "chat_form_answers", Module: "meta", Label: "Form answers", One: "answer", Table: "chat_form_answers", View: "inbox.view", Edit: "meta.edit", NoCreate: true, Order: "t.id DESC", Empty: "Answers show up here as soon as a customer sends the form.",
		Extra:  "t.conversation_id",
		Fields: []Field{f("form_id", "Form", "ref").To("chat_forms").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("answers", "Answers", "json").RO().L(), f("created_at", "Sent", "ts").RO().L()}})
	define(&Resource{Name: "chat_products", Module: "meta", Label: "Products for chats", One: "product", Table: "chat_products", View: "inbox.view", Edit: "meta.edit", NoCreate: true, NoDelete: true, Search: []string{"name", "retailer_id", "description"}, Order: "t.name", Empty: "Connect your Meta catalogue to send products in chats.",
		Extra:  "t.image,t.url,t.description",
		Fields: []Field{f("name", "Name", "text").RO().L(), f("retailer_id", "Product ID", "text").RO().L(), f("price", "Price", "text").RO().L(), f("available", "In stock", "bool").RO().L(), f("account_id", "WhatsApp account", "ref").To("meta_accounts").RO().L()}})
	define(&Resource{Name: "chat_orders", Module: sellMod, Label: "Orders from chats", One: "order", Table: "chat_orders", View: "inbox.view", Edit: "inbox.reply", NoCreate: true, NoDelete: true, Search: []string{"name", "phone", "external_number", "external_id"}, Order: "t.created_at DESC", Empty: "When a customer orders in a chat, the order arrives here.",
		Extra:  "t.conversation_id,t.contact_id,t.items,t.note,t.data,t.delivery,t.push,t.push_error,t.push_at,t.external_url,t.tracking,t.tracking_url,t.starts_at,t.cancelled_by,t.robo_id,t.paid,(SELECT p.status FROM payments p WHERE p.order_id=t.id ORDER BY p.id DESC LIMIT 1) AS pay_state,coalesce(nullif(t.external_number,''),'C'||t.id) AS number,(SELECT status FROM orders o WHERE o.id=t.robo_id) AS call,(SELECT g.name FROM ai_agents g WHERE g.id=t.agent_id) AS agent,(SELECT u.name FROM users u WHERE u.id=t.user_id) AS person,(SELECT s.fields FROM chat_services s WHERE s.id=t.service_id) AS fields",
		Fields: []Field{f("name", "Customer", "text").RO().L(), f("phone", "Phone", "phone").RO().L(), f("amount", "Amount", "num").RO().L(), f("currency", "Currency", "text").RO().L(), f("status", "Status", "enum").E(orderStates...).R().L(), f("kind", "Kind", "enum").E("order", "booking", "lead", "request").RO(), f("service_id", "Service", "ref").To("chat_services").RO().L(), f("shop_id", "Shop", "ref").To("chat_shops").RO().L(), f("push", "In the shop", "text").RO(), f("created_at", "Ordered", "ts").RO().L()},
		Before: func(h *hook) error {
			var push string
			if h.str("status") == "cancelled" && h.Tx.QueryRow(h.R.Context(), "SELECT push FROM chat_orders WHERE id=$1", h.Row).Scan(&push) == nil && push != "" {
				return bad("The shop has this order too. Cancel it on the page “Orders from chats”.")
			}
			return nil
		},
		Done: func(h *hook) error {
			if h.str("status") != "" {
				if o, err := h.S.chatOrderByID(h.R.Context(), h.Row); err == nil {
					h.S.moved(h.R.Context(), o, "team")
				}
			}
			return nil
		}})
	resources["ai_agents"].Fields = append(resources["ai_agents"].Fields, f("can_products", "Show products from the catalogue", "bool").D(true))
	r := resources["chat_rules"]
	r.Fields = append(r.Fields, f("form_id", "Form", "ref").To("chat_forms"))
}

func (s *Server) richRoutes() {
	h := s.handle
	h("POST /api/meta/forms/{id}/publish", "meta.edit", s.formPublish)
	h("POST /api/meta/forms/{id}/copy", "meta.edit", s.formCopy)
	h("PUT /api/meta/accounts/{id}/catalog", "meta.edit", s.catalogSet)
	h("POST /api/meta/accounts/{id}/catalog/sync", "meta.edit", s.catalogSync)
}

// ── templates ──

func templateRules(h *hook) error {
	if strings.Contains(h.str("header"), "{{") {
		return badField("header", "The header cannot have values that change.")
	}
	js := func(k string, v any) bool {
		x, ok := h.Vals[k].(string)
		return ok && json.Unmarshal([]byte(x), v) == nil
	}
	var b []tplButton
	if js("buttons", &b) {
		n := map[string]int{}
		for _, x := range b {
			n[x.Type]++
			if x.Type != "COPY_CODE" && (strings.TrimSpace(x.Text) == "" || len([]rune(x.Text)) > 25) {
				return badField("buttons", "Each button needs a text of at most 25 characters.")
			}
			switch x.Type {
			case "URL":
				if !strings.HasPrefix(x.URL, "https://") && !strings.HasPrefix(x.URL, "http://") {
					return badField("buttons", "The address of a button starts with https://.")
				}
			case "PHONE_NUMBER":
				if x.Phone == "" {
					return badField("buttons", "Enter the phone number of the button.")
				}
			case "COPY_CODE":
				if len(x.Code) == 0 || len(x.Code) > 15 {
					return badField("buttons", "A coupon code has 1 to 15 characters.")
				}
			case "FLOW":
				if x.Form == 0 {
					return badField("buttons", "Choose the form that the button opens.")
				}
			case "VOICE_CALL":
				if x.Mins != 0 && (x.Mins < 1 || x.Mins > 43200) {
					return badField("buttons", "A call button works for 1 minute to 30 days.")
				}
			case "CALL_PERMISSION":
				if len(b) > 1 {
					return badField("buttons", "A template that asks for permission to call has no other buttons.")
				}
			case "QUICK_REPLY", "CATALOG":
			default:
				return badField("buttons", "This kind of button does not exist.")
			}
		}
		if len(b) > 10 || n["URL"] > 2 || n["PHONE_NUMBER"] > 1 || n["COPY_CODE"] > 1 || n["FLOW"] > 1 || n["VOICE_CALL"] > 1 {
			return badField("buttons", "Meta allows 10 buttons, with at most 2 links, 1 phone number, 1 coupon code, 1 WhatsApp call and 1 form.")
		}
	}
	if k := h.str("header_kind"); k != "" && k != "text" && (h.New || h.Vals["header_file"] != nil) && h.Vals["header_file"] == nil {
		return badField("header_file", "Choose a file for the header. Meta wants to see an example.")
	}
	var o tplOffer
	if js("offer", &o) && o.Text != "" {
		if len([]rune(o.Text)) > 16 {
			return badField("offer", "The offer has at most 16 characters.")
		}
		if o.Hours < 1 || o.Hours > 24*30 {
			return badField("offer", "An offer lasts between 1 hour and 30 days.")
		}
		if h.New && h.str("category") != "MARKETING" {
			return badField("category", "A limited offer is a marketing message.")
		}
		if h.str("footer") != "" {
			return badField("footer", "A limited offer has no footer.")
		}
	}
	var c []tplCard
	if js("cards", &c) && len(c) > 0 {
		if len(c) < 2 || len(c) > 10 {
			return badField("cards", "Use 2 to 10 cards.")
		}
		for _, x := range c {
			if x.File == 0 || len([]rune(x.Text)) > 160 || x.Button == "" || len([]rune(x.Button)) > 25 || !strings.HasPrefix(x.URL, "https://") {
				return badField("cards", "Each card needs a picture, a button of at most 25 characters and an address that starts with https://.")
			}
		}
	}
	return nil
}

type tplOffer struct {
	Text  string `json:"text"`
	Hours int    `json:"hours"`
}
type tplCard struct {
	File   int64  `json:"file_id"`
	Token  string `json:"token,omitempty"`
	Text   string `json:"text"`
	Button string `json:"button"`
	URL    string `json:"url"`
}

// handle_ uploads a file for Meta's review and returns its handle.
func (s *Server) handle_(ctx context.Context, a *metaAccount, f *mediaFile) (string, error) {
	var app string
	s.DB.Sys.QueryRow(ctx, "SELECT app_id FROM meta_accounts WHERE id=$1", a.ID).Scan(&app)
	if app == "" {
		var x struct{ ID string }
		if err := s.g(ctx, a.Token, "GET", "app", url.Values{"fields": {"id"}}, nil, &x); err != nil {
			return "", err
		}
		app = x.ID
		s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET app_id=$2 WHERE id=$1", a.ID, app)
	}
	var up struct{ ID string }
	if err := s.g(ctx, a.Token, "POST", app+"/uploads", url.Values{"file_name": {f.Name}, "file_length": {fmt.Sprint(f.Size)}, "file_type": {f.Mime}}, nil, &up); err != nil {
		return "", err
	}
	b, err := os.Open(s.mediaPath(f.Token))
	if err != nil {
		return "", errors.New("the file is no longer here")
	}
	defer b.Close()
	var out struct{ H string }
	err = s.g(ctx, a.Token, "POST", up.ID, nil, &upload{body: b, typ: "application/octet-stream", offset: true, size: f.Size}, &out)
	return out.H, err
}

// review makes the parts of a template for Meta's review.
func (s *Server) review(ctx context.Context, a *metaAccount, t *tpl) ([]M, error) {
	out := []M{}
	handle := func(file int64) (string, error) {
		f, err := s.fileOf(ctx, a.Company, file)
		if err != nil {
			return "", badField("header_file", "Choose the file again.")
		}
		return s.handle_(ctx, a, f)
	}
	if t.HeaderKind != "text" {
		if t.File == nil {
			return nil, badField("header_file", "Choose a file for the header.")
		}
		h, err := handle(*t.File)
		if err != nil {
			return nil, err
		}
		out = append(out, M{"type": "HEADER", "format": strings.ToUpper(t.HeaderKind), "example": M{"header_handle": []string{h}}})
	} else if t.Header != "" {
		out = append(out, M{"type": "HEADER", "format": "TEXT", "text": t.Header})
	}
	if t.Offer.Text != "" {
		out = append(out, M{"type": "LIMITED_TIME_OFFER", "limited_time_offer": M{"text": t.Offer.Text, "has_expiration": true}})
	}
	b := M{"type": "BODY", "text": t.Body}
	if len(t.Examples) > 0 {
		b["example"] = M{"body_text": [][]string{t.Examples}}
	}
	out = append(out, b)
	if t.Footer != "" && t.Offer.Text == "" {
		out = append(out, M{"type": "FOOTER", "text": t.Footer})
	}
	if len(t.Buttons) == 1 && t.Buttons[0].Type == "CALL_PERMISSION" {
		out = append(out, M{"type": "call_permission_request"})
	} else if len(t.Buttons) > 0 {
		l := []M{}
		for _, x := range t.Buttons {
			m := M{"type": x.Type, "text": x.Text}
			switch x.Type {
			case "URL":
				m["url"] = x.URL
				if x.Track {
					m["url"], m["example"] = s.fileLink("{{1}}"), []string{s.fileLink("abc234def")}
				}
			case "VOICE_CALL":
				if x.Mins > 0 {
					m["ttl_minutes"] = x.Mins
				}
			case "PHONE_NUMBER":
				m["phone_number"] = x.Phone
			case "COPY_CODE":
				m = M{"type": "COPY_CODE", "example": x.Code}
			case "FLOW":
				var ext string
				if s.DB.Sys.QueryRow(ctx, "SELECT external_id FROM chat_forms WHERE id=$1 AND company_id=$2 AND status='published'", x.Form, a.Company).Scan(&ext) != nil {
					return nil, badField("buttons", "Publish the form first.")
				}
				m["flow_id"], m["flow_action"], m["navigate_screen"] = ext, "navigate", "PAGE_A"
			}
			l = append(l, m)
		}
		out = append(out, M{"type": "BUTTONS", "buttons": l})
	}
	if len(t.Cards) > 0 {
		l := []M{}
		for _, c := range t.Cards {
			h, err := handle(c.File)
			if err != nil {
				return nil, err
			}
			p := []M{{"type": "HEADER", "format": "IMAGE", "example": M{"header_handle": []string{h}}}}
			if c.Text != "" {
				p = append(p, M{"type": "BODY", "text": c.Text})
			}
			l = append(l, M{"components": append(p, M{"type": "BUTTONS", "buttons": []M{{"type": "URL", "text": c.Button, "url": c.URL}}})})
		}
		out = append(out, M{"type": "CAROUSEL", "cards": l})
	}
	return out, nil
}

func (s *Server) fileLink(code string) string { return s.Cfg.PublicURL + "/l/" + code }

// params fills the parts of a template that are not text. links are the tracked links it made.
func (s *Server) params(ctx context.Context, a *metaAccount, t *tpl, to string) (out []M, links []string, err error) {
	out = []M{}
	pic := func(file *int64, kind string) (M, error) {
		if file != nil {
			if f, err := s.fileOf(ctx, a.Company, *file); err == nil {
				m := M{"link": f.URL}
				if kind == "document" {
					m["filename"] = f.Name
				}
				return M{"type": "header", "parameters": []M{{"type": kind, kind: m}}}, nil
			}
		}
		return nil, bad("This template needs a file. Open the template and choose one.")
	}
	if t.HeaderKind != "text" {
		h, err := pic(t.File, t.HeaderKind)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, h)
	}
	if t.Offer.Text != "" {
		out = append(out, M{"type": "limited_time_offer", "parameters": []M{{"type": "limited_time_offer", "limited_time_offer": M{"expiration_time_ms": time.Now().Add(time.Duration(t.Offer.Hours) * time.Hour).UnixMilli()}}}})
	}
	for i, b := range t.Buttons {
		add := func(sub string, p M) {
			out = append(out, M{"type": "button", "sub_type": sub, "index": fmt.Sprint(i), "parameters": []M{p}})
		}
		switch {
		case b.Type == "COPY_CODE":
			add("copy_code", M{"type": "coupon_code", "coupon_code": b.Code})
		case b.Type == "FLOW":
			add("flow", M{"type": "action", "action": M{"flow_token": fmt.Sprintf("form:%d", b.Form)}})
		case b.Type == "URL" && b.Track:
			code := shortCode()
			if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO short_links(company_id,kind,code,name,account_id,url,phone) VALUES($1,'message',$2,$3,$4,$5,$6)", a.Company, code, t.Name, a.ID, b.URL, to); err != nil {
				return nil, nil, err
			}
			links = append(links, code)
			add("url", M{"type": "text", "text": code})
		}
	}
	if len(t.Cards) > 0 {
		l := []M{}
		for i, c := range t.Cards {
			h, err := pic(&c.File, "image")
			if err != nil {
				return nil, nil, err
			}
			l = append(l, M{"card_index": i, "components": []M{h}})
		}
		out = append(out, M{"type": "carousel", "cards": l})
	}
	return
}

// ── forms ──

type formField struct {
	Label   string   `json:"label"`
	Kind    string   `json:"kind"` // text, long, number, email, phone, date, choice, one, many, agree, info
	Need    bool     `json:"required"`
	Options []string `json:"options"`
	Save    string   `json:"save"` // name, email, city, organization, phone, or empty
}
type formPage struct {
	Title  string      `json:"title"`
	Text   string      `json:"text"`
	Fields []formField `json:"fields"`
}

func formOK(p []formPage) error {
	if len(p) == 0 || len(p) > 8 {
		return badField("pages", "Use 1 to 8 pages.")
	}
	asks := 0
	for i, x := range p {
		if strings.TrimSpace(x.Title) == "" || len([]rune(x.Title)) > 30 {
			return badField("pages", fmt.Sprintf("Page %d needs a title of at most 30 characters.", i+1))
		}
		if len(x.Fields) == 0 || len(x.Fields) > 15 {
			return badField("pages", fmt.Sprintf("Page %d needs 1 to 15 questions.", i+1))
		}
		for _, f := range x.Fields {
			max := 20
			if f.Kind == "agree" {
				max = 120
			}
			if strings.TrimSpace(f.Label) == "" || len([]rune(f.Label)) > max {
				return badField("pages", fmt.Sprintf("“%s” is not a good question. WhatsApp allows %d characters.", f.Label, max))
			}
			if slices.Contains([]string{"choice", "one", "many"}, f.Kind) {
				if len(f.Options) == 0 || len(f.Options) > 20 || slices.ContainsFunc(f.Options, func(o string) bool { return len([]rune(o)) > 30 || strings.TrimSpace(o) == "" }) {
					return badField("pages", fmt.Sprintf("“%s” needs 1 to 20 answers of at most 30 characters.", f.Label))
				}
			} else if !slices.Contains([]string{"text", "long", "number", "email", "phone", "date", "agree"}, f.Kind) {
				return badField("pages", "Choose the kind of each question.")
			}
			asks++
		}
	}
	return nil
}

func pageID(i int) string { return "PAGE_" + string(rune('A'+i)) }

// flowJSON is the form in Meta's language.
func flowJSON(pages []formPage, button string) string {
	screens := []M{}
	all := M{}
	n := 0
	for i, p := range pages {
		kids := []M{}
		if p.Text != "" {
			kids = append(kids, M{"type": "TextBody", "text": p.Text})
		}
		for _, f := range p.Fields {
			name := fmt.Sprintf("q%d", n)
			n++
			m := M{"name": name, "label": f.Label, "required": f.Need}
			opts := []M{}
			for k, o := range f.Options {
				opts = append(opts, M{"id": fmt.Sprintf("%d_%s", k, o), "title": o})
			}
			switch f.Kind {
			case "long":
				m["type"] = "TextArea"
			case "date":
				m["type"] = "DatePicker"
			case "choice":
				m["type"], m["data-source"] = "Dropdown", opts
			case "one":
				m["type"], m["data-source"] = "RadioButtonsGroup", opts
			case "many":
				m["type"], m["data-source"] = "CheckboxGroup", opts
			case "agree":
				m["type"] = "OptIn"
			default:
				m["type"], m["input-type"] = "TextInput", f.Kind
			}
			kids = append(kids, m)
			all[name] = fmt.Sprintf("${screen.%s.form.%s}", pageID(i), name)
		}
		last := i == len(pages)-1
		do := M{"name": "navigate", "next": M{"type": "screen", "name": pageID(i + 1)}, "payload": M{}}
		if last {
			do = M{"name": "complete", "payload": all}
		}
		kids = append(kids, M{"type": "Footer", "label": map[bool]string{true: "Send", false: "Next"}[last], "on-click-action": do})
		x := M{"id": pageID(i), "title": p.Title, "layout": M{"type": "SingleColumnLayout", "children": []M{{"type": "Form", "name": "form", "children": kids}}}}
		if last {
			x["terminal"], x["success"] = true, true
		}
		screens = append(screens, x)
	}
	b, _ := json.Marshal(M{"version": "7.3", "screens": screens})
	return string(b)
}

type chatForm struct {
	ID, Account                              int64
	External, Name, Category, Invite, Button string
	Thanks, Status                           string
	Pages                                    []formPage
}

func (s *Server) form(ctx context.Context, company, id int64) (*chatForm, error) {
	x := &chatForm{}
	return x, s.DB.Sys.QueryRow(ctx, "SELECT id,account_id,external_id,name,category,invite,button,thanks,status,pages FROM chat_forms WHERE id=$1 AND company_id=$2", id, company).Scan(&x.ID, &x.Account, &x.External, &x.Name, &x.Category, &x.Invite, &x.Button, &x.Thanks, &x.Status, &x.Pages)
}

func (s *Server) formPublish(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	x, err := s.form(r.Context(), id.Company, n)
	if err != nil {
		return nil, err
	}
	if x.Status != "draft" {
		return nil, conflict("This form is published already.")
	}
	if err = formOK(x.Pages); err != nil {
		return nil, err
	}
	a, err := s.account(r.Context(), "a.id=$1 AND a.enabled", x.Account)
	if err != nil {
		return nil, conflict("This WhatsApp account is switched off.")
	}
	var out struct {
		ID     string
		Errors []struct {
			Error, Message string
		} `json:"validation_errors"`
	}
	if err = s.g(r.Context(), a.Token, "POST", a.WABA+"/flows", nil, M{"name": fmt.Sprintf("%s %d %d", x.Name, x.ID, time.Now().Unix()), "categories": []string{x.Category}, "flow_json": flowJSON(x.Pages, x.Button), "publish": true}, &out); err != nil {
		return nil, metaErr(err)
	}
	if len(out.Errors) > 0 {
		p := []string{}
		for _, e := range out.Errors {
			p = append(p, e.Message)
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE chat_forms SET problems=$2 WHERE id=$1", n, strings.Join(p, " "))
		return nil, bad("Meta did not accept the form. " + strings.Join(p, " "))
	}
	_, err = s.DB.Sys.Exec(r.Context(), "UPDATE chat_forms SET external_id=$2,status='published',problems='' WHERE id=$1", n, out.ID)
	s.audit(r, id, "published", "chat_forms", n, nil)
	s.changed("chat_forms", id.Company)
	return nil, err
}

func (s *Server) formCopy(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var made int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "INSERT INTO chat_forms(company_id,account_id,name,category,pages,invite,button,thanks) SELECT company_id,account_id,left(name,60)||' copy '||to_char(now(),'YYMMDD-HH24MISS'),category,pages,invite,button,thanks FROM chat_forms WHERE id=$1 RETURNING id", n).Scan(&made)
	})
	return M{"id": made}, err
}

// invite is the message that opens the form.
func (x *chatForm) message(text string) M {
	return M{"type": "interactive", "interactive": M{"type": "flow", "body": M{"text": first(text, x.Invite, x.Name)}, "action": M{"name": "flow", "parameters": M{"flow_message_version": "3", "flow_token": fmt.Sprintf("form:%d", x.ID), "flow_id": x.External, "flow_cta": first(x.Button, "Open form"), "flow_action": "navigate", "flow_action_payload": M{"screen": pageID(0)}}}}}
}

// answered keeps what a customer wrote into a form. It returns the text for the inbox.
func (s *Server) answered(ctx context.Context, a *metaAccount, raw string) (text string, form *chatForm, answers M) {
	var in M
	json.Unmarshal([]byte(raw), &in)
	tok, _ := in["flow_token"].(string)
	m := regexp.MustCompile(`^form:([0-9]+)$`).FindStringSubmatch(tok)
	if m == nil {
		return "Form answered", nil, in
	}
	x, err := s.form(ctx, a.Company, atoi(m[1]))
	if err != nil {
		return "Form answered", nil, in
	}
	answers = M{}
	lines := []string{x.Name}
	n := 0
	clean := func(v any) string {
		t := fmt.Sprint(v)
		if b, ok := v.(bool); ok {
			t = map[bool]string{true: "Yes", false: "No"}[b]
		}
		return cutRunes(strings.TrimSpace(t), 2000)
	}
	for _, p := range x.Pages {
		for _, f := range p.Fields {
			v := in[fmt.Sprintf("q%d", n)]
			n++
			t := ""
			opt := regexp.MustCompile(`^[0-9]+_`)
			switch y := v.(type) {
			case nil:
				continue
			case []any:
				l := []string{}
				for _, o := range y {
					l = append(l, opt.ReplaceAllString(clean(o), ""))
				}
				t = strings.Join(l, ", ")
			default:
				if t = clean(y); f.Kind == "choice" || f.Kind == "one" {
					t = opt.ReplaceAllString(t, "")
				}
			}
			if t != "" {
				answers[f.Label] = t
				lines = append(lines, f.Label+": "+t)
			}
		}
	}
	return strings.Join(lines, "\n"), x, answers
}

func (s *Server) keepAnswers(ctx context.Context, a *metaAccount, conv int64, x *chatForm, answers M) {
	var contact *int64
	s.DB.Sys.QueryRow(ctx, "SELECT contact_id FROM conversations WHERE id=$1", conv).Scan(&contact)
	b, _ := json.Marshal(answers)
	if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO chat_form_answers(company_id,form_id,conversation_id,contact_id,answers) VALUES($1,$2,$3,$4,$5)", a.Company, x.ID, conv, contact, b); err != nil {
		slog.Error("form answer", "err", err)
	}
	if contact != nil {
		for _, p := range x.Pages {
			for _, f := range p.Fields {
				v, _ := answers[f.Label].(string)
				if v != "" && slices.Contains([]string{"name", "email", "city", "organization", "address"}, f.Save) {
					s.DB.Sys.Exec(ctx, "UPDATE contacts SET "+f.Save+"=$2,updated_at=now() WHERE id=$1", *contact, v)
				} else if v != "" {
					j, _ := json.Marshal(importCustom(must(s.customFields(ctx, s.DB.Sys, a.Company)), "contacts", M{f.Label: v}))
					s.DB.Sys.Exec(ctx, "UPDATE contacts SET custom=custom||$2,updated_at=now() WHERE id=$1", *contact, j)
				}
			}
		}
	}
	s.changed("chat_form_answers", a.Company)
	s.Emit(a.Company, "form.answered", M{"form": x.Name, "form_id": x.ID, "conversation_id": conv, "contact_id": contact, "answers": answers})
}

// ── catalogue ──

func (s *Server) catalogSet(r *http.Request, id *Ident) (any, error) {
	a, err := s.waAccount(r, id)
	if err != nil {
		return nil, err
	}
	var in struct {
		Catalog string `json:"catalog_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Catalog != "" && !regexp.MustCompile(`^[0-9]{3,30}$`).MatchString(in.Catalog) {
		return nil, badField("catalog_id", "The ID has digits only. You find it in Commerce Manager.")
	}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE meta_accounts SET catalog_id=$2 WHERE id=$1", a.ID, in.Catalog)
		return err
	}); err != nil || in.Catalog == "" {
		return M{"products": 0}, err
	}
	return s.catalogSync(r, id)
}

func (s *Server) catalogSync(r *http.Request, id *Ident) (any, error) {
	a, err := s.waAccount(r, id)
	if err != nil {
		return nil, err
	}
	n, err := s.syncCatalog(r.Context(), a)
	s.changed("chat_products", id.Company)
	return M{"products": n}, metaErr(err)
}

func (s *Server) syncCatalog(ctx context.Context, a *metaAccount) (n int, err error) {
	var cat string
	if err = s.DB.Sys.QueryRow(ctx, "SELECT catalog_id FROM meta_accounts WHERE id=$1", a.ID).Scan(&cat); err != nil {
		return
	}
	if cat == "" {
		return 0, bad("Enter the ID of your catalogue first.")
	}
	start := time.Now()
	err = s.pages(ctx, a.Token, cat+"/products", url.Values{"limit": {"200"}, "fields": {"retailer_id,name,description,price,availability,image_url,url"}}, func(raw json.RawMessage) error {
		var p struct {
			Retailer                                    string `json:"retailer_id"`
			Name, Description, Price, Availability, URL string
			Image                                       string `json:"image_url"`
		}
		if json.Unmarshal(raw, &p) != nil || p.Retailer == "" {
			return nil
		}
		n++
		_, err := s.DB.Sys.Exec(ctx, `INSERT INTO chat_products(company_id,account_id,retailer_id,name,description,price,available,image,url,synced_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (account_id,retailer_id) DO UPDATE SET name=excluded.name,description=excluded.description,price=excluded.price,available=excluded.available,image=excluded.image,url=excluded.url,synced_at=excluded.synced_at`,
			a.Company, a.ID, p.Retailer, p.Name, cutRunes(p.Description, 2000), p.Price, p.Availability == "" || strings.EqualFold(p.Availability, "in stock") || strings.EqualFold(p.Availability, "available for order"), p.Image, p.URL, start)
		return err
	})
	if err == nil {
		s.DB.Sys.Exec(ctx, "DELETE FROM chat_products WHERE account_id=$1 AND synced_at<$2", a.ID, start)
		s.DB.Sys.Exec(ctx, "UPDATE meta_accounts SET catalog_at=now() WHERE id=$1", a.ID)
	}
	return
}

type product struct {
	ID                                        int64
	Account                                   int64
	Retailer, Name, Descr, Price, Image, Link string
}

func (s *Server) products(ctx context.Context, company int64, ids []int64) ([]product, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,account_id,retailer_id,name,description,price,image,url FROM chat_products WHERE company_id=$1 AND id=ANY($2) ORDER BY array_position($2,id)", company, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[product])
}

// productMessage shows products. WhatsApp reads them from the catalogue, the other channels get pictures with a link.
func (s *Server) productMessage(ctx context.Context, a *metaAccount, text string, l []product) (M, error) {
	if a.Channel != "whatsapp" {
		e := []M{}
		for _, p := range l[:min(len(l), 10)] {
			m := M{"title": cutRunes(p.Name, 80), "subtitle": cutRunes(p.Price, 80)}
			if strings.HasPrefix(p.Image, "https://") {
				m["image_url"] = p.Image
			}
			if strings.HasPrefix(p.Link, "https://") {
				m["buttons"] = []M{{"type": "web_url", "title": "Open", "url": p.Link}}
			}
			e = append(e, m)
		}
		return M{"attachment": M{"type": "template", "payload": M{"template_type": "generic", "elements": e}}}, nil
	}
	var cat string
	s.DB.Sys.QueryRow(ctx, "SELECT catalog_id FROM meta_accounts WHERE id=$1", a.ID).Scan(&cat)
	l = slices.DeleteFunc(slices.Clone(l), func(p product) bool { return p.Account != a.ID })
	if cat == "" || len(l) == 0 {
		return nil, bad("This WhatsApp number has no catalogue with these products.")
	}
	if len(l) == 1 {
		return M{"type": "interactive", "interactive": M{"type": "product", "body": M{"text": first(text, l[0].Name)}, "action": M{"catalog_id": cat, "product_retailer_id": l[0].Retailer}}}, nil
	}
	items := []M{}
	for _, p := range l[:min(len(l), 30)] {
		items = append(items, M{"product_retailer_id": p.Retailer})
	}
	return M{"type": "interactive", "interactive": M{"type": "product_list", "header": M{"type": "text", "text": "Our products"}, "body": M{"text": first(text, "Have a look at these.")}, "action": M{"catalog_id": cat, "sections": []M{{"title": "Products", "product_items": items}}}}}, nil
}

func (s *Server) sendProducts(ctx context.Context, a *metaAccount, c *conv, text string, ids []int64, user any) error {
	l, err := s.products(ctx, a.Company, ids)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return badField("product_ids", "Choose at least one product.")
	}
	m, err := s.productMessage(ctx, a, text, l)
	if err != nil {
		return err
	}
	ext, err := s.say(ctx, a, c, m, user != nil)
	if err != nil {
		return err
	}
	show := []M{}
	for _, p := range l {
		show = append(show, M{"name": p.Name, "price": p.Price, "image": p.Image})
	}
	return s.addMessage(ctx, a.Company, c.id, "out", "products", first(text, "Products"), ext, M{"products": show}, user)
}

type cartItem struct {
	Retailer string          `json:"product_retailer_id"`
	Quantity json.RawMessage `json:"quantity"`
	Price    json.RawMessage `json:"item_price"`
	Currency string          `json:"currency"`
}

func rawNum(b json.RawMessage) float64 {
	v, _ := strconv.ParseFloat(strings.Trim(string(b), `"`), 64)
	return v
}

// cart turns the order of a customer into text and rows.
func (s *Server) cart(ctx context.Context, a *metaAccount, items []cartItem) (text string, rows []M, amount float64, currency string) {
	lines := []string{"Order"}
	for _, i := range items[:min(len(items), 100)] {
		name := i.Retailer
		s.DB.Sys.QueryRow(ctx, "SELECT name FROM chat_products WHERE account_id=$1 AND retailer_id=$2", a.ID, i.Retailer).Scan(&name)
		q, p := rawNum(i.Quantity), rawNum(i.Price)
		rows = append(rows, M{"id": i.Retailer, "name": name, "qty": q, "price": p})
		amount += q * p
		currency = first(i.Currency, currency)
		lines = append(lines, fmt.Sprintf("%g × %s", q, name))
	}
	lines = append(lines, fmt.Sprintf("Total: %s %.2f", currency, amount))
	return strings.Join(lines, "\n"), rows, amount, currency
}

// keepOrder takes a cart from WhatsApp. When an agent can sell these products, the cart becomes a draft and the agent asks for the rest.
func (s *Server) keepOrder(ctx context.Context, a *metaAccount, conv int64, media M, note string) (goOn bool) {
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return
	}
	if s.cartDraft(ctx, a, c, media, note) {
		return true
	}
	items, _ := json.Marshal(media["order"])
	phone := c.peer
	if waUser.MatchString(phone) {
		phone = ""
	}
	var id int64
	if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO chat_orders(company_id,conversation_id,contact_id,name,phone,items,amount,currency,note) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id", a.Company, conv, c.contact, c.name, phone, items, media["amount"], media["currency"], note).Scan(&id); err != nil {
		slog.Error("order from chat", "err", err)
		return
	}
	s.changed("chat_orders", a.Company)
	s.Hub.ToPerm(a.Company, "inbox.reply", "notice", M{"text": fmt.Sprintf("%s ordered for %v %.2f.", first(c.name, c.peer), media["currency"], media["amount"]), "conversation_id": conv})
	s.Emit(a.Company, "chat.order", M{"order_id": id, "conversation_id": conv, "contact_id": c.contact, "name": c.name, "phone": phone, "items": media["order"], "amount": media["amount"], "currency": media["currency"], "note": note})
	return false
}

// findProducts is the search that the AI uses.
func (s *Server) findProducts(ctx context.Context, company, account int64, q string) ([]product, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT id,account_id,retailer_id,name,description,price,image,url FROM chat_products, LATERAL (SELECT count(*) AS n FROM unnest(regexp_split_to_array(lower($2),'\W+')) w WHERE length(w)>2 AND (lower(name) LIKE '%'||w||'%' OR lower(description) LIKE '%'||w||'%')) x
		WHERE company_id=$1 AND available AND ($3=0 OR account_id=$3) AND x.n>0 ORDER BY x.n DESC,name LIMIT 8`, company, q, account)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[product])
}

func (s *Server) sendForm(ctx context.Context, a *metaAccount, c *conv, form int64, text string, user any) error {
	x, err := s.form(ctx, a.Company, form)
	if err != nil || x.Status != "published" || x.Account != a.ID {
		return badField("form_id", "Choose a published form of this WhatsApp number.")
	}
	ext, err := s.say(ctx, a, c, x.message(text), user != nil)
	if err != nil {
		return err
	}
	return s.addMessage(ctx, a.Company, c.id, "out", "text", first(text, x.Invite, x.Name), ext, M{"buttons": []string{first(x.Button, "Open form")}, "form": x.Name}, user)
}

// formDone keeps the answers of a form once, and thanks the customer.
func (s *Server) formDone(ctx context.Context, a *metaAccount, peer, ext string, x *chatForm, answers M) {
	var conv int64
	if s.DB.Sys.QueryRow(ctx, "UPDATE messages m SET media=m.media||'{\"done\":true}' FROM conversations v WHERE v.id=m.conversation_id AND m.company_id=$1 AND m.external_id=$2 AND v.peer_id=$3 AND NOT m.media ? 'done' RETURNING v.id", a.Company, ext, peer).Scan(&conv) != nil {
		return // Meta repeats events
	}
	s.keepAnswers(ctx, a, conv, x, answers)
	if x.Thanks != "" {
		if c, err := s.convByID(ctx, conv); err == nil {
			if err = s.post(ctx, a, c, content{Text: fillName(x.Thanks, c.name)}, "", nil); err != nil {
				slog.Warn("form thanks", "err", err)
			}
		}
	}
}
