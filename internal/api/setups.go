package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Ready setups: an AI agent with its chat services for common kinds of companies. Everything they make can be changed in the panel.

type readySetup struct {
	Key, Name, About, Icon string
	Kind                   string // of the service, empty for none
	Needs                  string // shop, hours or nothing
	Service, When, Done    string
	Fields                 []serviceField
	Work, Never            string
	Extra                  M // other columns of the service
	Ticket                 bool
}

func ask(key, label, kind string, must bool, options ...string) serviceField {
	key = cmp.Or(key, fieldKey(label, 0))
	if options == nil {
		options = []string{}
	}
	return serviceField{Key: key, Label: label, Kind: kind, Required: must, Options: options}
}

func (x serviceField) when(label, is string) serviceField {
	x.If, x.Is = fieldKey(label, 0), is
	return x
}

var setups = []readySetup{
	{Key: "info", Name: "Only answer questions", Icon: "book", About: "Answers from your knowledge base, day and night. Everything else goes to your team.", Work: "Answer questions about the company. When a customer wants to buy, book or complain, hand over to a colleague."},
	{Key: "shop", Name: "Online shop", Icon: "bag", Kind: "order", Needs: "shop", About: "Finds products with live price and stock, takes the order in the chat and puts it into your shop.", Service: "Order", When: "Use it when the customer wants to buy something.",
		Fields: []serviceField{ask("name", "Name", "text", true), ask("phone", "Phone", "phone", true), ask("address", "Address", "text", true), ask("city", "City", "text", true), ask("payment", "Payment", "choice", false, "Cash on delivery"), ask("note", "Note", "text", false)},
		Work:   "Help the customer to find the right product. Ask about size, colour or use when it matters. Suggest at most one thing that goes with it.", Never: "Never promise a discount or a delivery date that is not written down.",
		Extra: M{"cancel_minutes": 60, "remind_minutes": 60, "remind_text": "Hi {{name}}, your order is almost done. Shall I finish it for you?", "updates": []M{{"status": "sent", "text": "Good news, {{name}}! Your order {{number}} is on its way. {{tracking}} {{tracking_url}}"}, {"status": "done", "text": "Your order {{number}} was delivered. Is everything as you hoped?"}, {"status": "cancelled", "text": "Your order {{number}} was cancelled. Write to us if you have a question."}}}},
	{Key: "advice", Name: "Shop without orders", Icon: "tag", Needs: "shop", About: "Knows your products with price and stock, gives advice and sends people to your website to buy.", Work: "Help the customer to find the right product and give them its address to buy it on the website."},
	{Key: "food", Name: "Restaurant or food delivery", Icon: "store", Kind: "order", Needs: "shop", About: "Takes orders from your menu, asks for the address and the kitchen notes.", Service: "Food order", When: "Use it when the customer wants food or drinks.",
		Fields: []serviceField{ask("name", "Name", "text", true), ask("phone", "Phone", "phone", true), ask("", "Delivery or pick-up", "choice", true, "Delivery", "Pick-up"), ask("address", "Address", "text", true).when("Delivery or pick-up", "Delivery"), ask("city", "Area", "text", true).when("Delivery or pick-up", "Delivery"), ask("note", "Notes for the kitchen", "text", false)},
		Work:   "Take orders quickly. Mention allergies only when the menu says something about them, otherwise hand over.", Extra: M{"cancel_minutes": 5, "updates": []M{{"status": "accepted", "text": "The kitchen has your order {{number}}."}, {"status": "sent", "text": "Your order {{number}} is on its way."}}}},
	{Key: "booking", Name: "Appointments", Icon: "calendar", Kind: "booking", Needs: "hours", About: "For clinics, salons, workshops and showrooms. Offers free times and books them.", Service: "Appointment", When: "Use it when the customer wants to come, or wants an appointment.",
		Fields: []serviceField{ask("name", "Name", "text", true), ask("phone", "Phone", "phone", true), ask("day", "Day", "date", true), ask("time", "Time", "time", true), ask("", "What for", "text", true), ask("note", "Note", "text", false)},
		Work:   "Help people to find a time that suits them. Look at the free times before you offer one.", Never: "Never give medical, legal or financial advice.", Extra: M{"cancel_minutes": 43200, "updates": []M{{"status": "cancelled", "text": "Your appointment on {{day}} at {{time}} was cancelled. Write to us to find another time."}}}},
	{Key: "leads", Name: "Leads for a sales team", Icon: "target", Kind: "lead", About: "For property, schools, travel, insurance and services. Asks the right questions and gives your team a ready lead.", Service: "Offer request", When: "Use it when the customer is interested in an offer, a visit or a price that needs a colleague.",
		Fields: []serviceField{ask("name", "Name", "text", true), ask("phone", "Phone", "phone", true), ask("", "Interested in", "text", true), ask("", "Budget", "text", false), ask("", "When", "text", false), ask("", "Best time to call", "text", false)},
		Work:   "Answer questions first. Then find out what the customer needs, one question at a time.", Never: "Never name a price that is not written down.", Extra: M{"make_deal": true, "confirm": false, "done_text": "Thank you, {{name}}. A colleague will call you."}},
	{Key: "support", Name: "Customer service", Icon: "ticket", Kind: "request", About: "Solves common problems from the knowledge base, and opens a ticket with all details for the rest.", Service: "Report a problem", When: "Use it when the knowledge base does not solve the problem.",
		Fields: []serviceField{ask("name", "Name", "text", true), ask("", "What happened", "text", true), ask("", "Order or customer number", "text", false), ask("phone", "Phone", "phone", false)}, Ticket: true,
		Work: "Try to solve the problem with the knowledge base first. If that does not help, take down the details.", Never: "Never promise money back.", Extra: M{"make_ticket": true, "confirm": false, "done_text": "Thank you, {{name}}. We are looking into it. Your number is {{number}}."}},
	{Key: "own", Name: "Something else", Icon: "gear", Kind: "request", About: "Begin with one simple request and change the questions to what you need.", Service: "Request", When: "Say here when the AI should use this.", Fields: []serviceField{ask("name", "Name", "text", true), ask("", "What do you need", "text", true)}, Work: "Answer questions and take down requests."},
}

func (s *Server) setupRoutes() {
	h := s.handle
	h("GET /api/ai/setups", "ai.edit", func(r *http.Request, id *Ident) (any, error) {
		out := []M{}
		for _, x := range setups {
			if x.Kind == "" && x.Needs == "" || id.moduleOn(talkMod) {
				out = append(out, M{"key": x.Key, "name": x.Name, "about": x.About, "icon": x.Icon, "kind": x.Kind, "needs": x.Needs})
			}
		}
		return out, nil
	})
	h("POST /api/ai/setups/{key}", "ai.edit", s.setupMake)
	h("GET /api/ai/agents/{id}/check", "ai.edit", s.agentCheck)
}

func (s *Server) setupMake(r *http.Request, id *Ident) (any, error) {
	var x *readySetup
	for i := range setups {
		if setups[i].Key == r.PathValue("key") {
			x = &setups[i]
		}
	}
	if x == nil {
		return nil, notFound()
	}
	var in struct {
		Name     string  `json:"name"`
		About    string  `json:"about"`
		Shop     int64   `json:"shop_id"`
		Schedule int64   `json:"schedule_id"`
		Accounts []int64 `json:"account_ids"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
		return nil, badField("name", "Give the agent a name. Customers see it.")
	}
	if (x.Kind != "" || x.Needs != "") && (!id.moduleOn(talkMod) || !id.Can("meta.edit")) {
		return nil, forbidden()
	}
	if in.Accounts == nil {
		in.Accounts = []int64{}
	}
	ctx, out := r.Context(), M{}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		free := func(table, name string) (string, error) { // a name that is not taken
			for n := 1; ; n++ {
				t := name
				if n > 1 {
					t = fmt.Sprintf("%s %d", name, n)
				}
				var taken bool
				if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE lower(name)=lower($1))", t).Scan(&taken); err != nil || !taken {
					return t, err
				}
			}
		}
		if len(in.Accounts) > 0 {
			var n int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM meta_accounts WHERE id=ANY($1) AND channel<>'ads'", in.Accounts).Scan(&n); err != nil || n != len(in.Accounts) {
				return badField("account_ids", "Choose connected accounts.")
			}
		}
		shops, services := []int64{}, []int64{}
		if x.Needs == "shop" {
			if in.Shop == 0 {
				name, err := free("chat_shops", "Our products")
				if err != nil {
					return err
				}
				if err = tx.QueryRow(ctx, "INSERT INTO chat_shops(company_id,name,platform,currency,sync_state) SELECT $1,$2,'list',$3,'ready' RETURNING id", id.Company, name, s.currencyOf(ctx, id.Company)).Scan(&in.Shop); err != nil {
					return err
				}
				out["new_shop"] = in.Shop
			}
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM chat_shops WHERE id=$1", in.Shop).Scan(&ok); !ok {
				return badField("shop_id", "Choose a shop.")
			}
			shops = append(shops, in.Shop)
		}
		if x.Needs == "hours" {
			if in.Schedule == 0 {
				name, err := free("schedules", "Times for appointments")
				if err != nil {
					return err
				}
				w := M{}
				for d := 1; d <= 6; d++ {
					w[fmt.Sprint(d)] = [][]string{{"10:00", "18:00"}}
				}
				b, _ := json.Marshal(w)
				if err = tx.QueryRow(ctx, "INSERT INTO schedules(company_id,name,timezone,weekly) VALUES($1,$2,$3,$4) RETURNING id", id.Company, name, s.zoneOf(ctx, id.Company), b).Scan(&in.Schedule); err != nil {
					return err
				}
				out["new_schedule"] = in.Schedule
			}
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM schedules WHERE id=$1", in.Schedule).Scan(&ok); !ok {
				return badField("schedule_id", "Choose the opening hours.")
			}
		}
		if x.Kind != "" {
			name, err := free("chat_services", x.Service)
			if err != nil {
				return err
			}
			b, _ := json.Marshal(x.Fields)
			var n int64
			if err = tx.QueryRow(ctx, "INSERT INTO chat_services(company_id,name,kind,about,fields,shop_ids,schedule_id,done_text) VALUES($1,$2,$3,$4,$5,$6,$7,'') RETURNING id", id.Company, name, x.Kind, x.When, b, shops, null(in.Schedule)).Scan(&n); err != nil {
				return err
			}
			for k, v := range x.Extra { // names are from this file only
				val, kind := v, ""
				if k == "updates" {
					j, _ := json.Marshal(v)
					val, kind = string(j), "::jsonb"
				}
				if _, err = tx.Exec(ctx, "UPDATE chat_services SET "+k+"=$2"+kind+" WHERE id=$1", n, val); err != nil {
					return err
				}
			}
			services = append(services, n)
			out["service"] = n
		}
		name, err := free("ai_agents", in.Name)
		if err != nil {
			return err
		}
		var n int64
		err = tx.QueryRow(ctx, "INSERT INTO ai_agents(company_id,name,enabled,about,instructions,never,topic,account_ids,shop_ids,service_ids,can_products) VALUES($1,$2,false,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id", id.Company, name, cutRunes(in.About, 5000), x.Work, x.Never, x.Name, in.Accounts, shops, services, x.Needs != "shop").Scan(&n)
		out["agent"] = n
		return err
	})
	if err != nil {
		return nil, err
	}
	n, _ := out["agent"].(int64)
	s.audit(r, id, "created from a setup", "ai_agents", n, M{"setup": x.Key})
	for _, t := range []string{"ai_agents", "chat_services", "chat_shops"} {
		s.changed(t, id.Company)
	}
	return out, nil
}

// agentCheck says what is still missing before an agent can work well.
func (s *Server) agentCheck(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	l, err := s.agents(ctx, "a.id=$1 AND a.company_id=$2", n, id.Company)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, notFound()
	}
	g, out := &l[0], []M{}
	add := func(ok bool, good, wrong, path string) {
		out = append(out, M{"ok": ok, "text": map[bool]string{true: good, false: wrong}[ok], "path": path})
	}
	_, gate := s.aiGate(ctx, id.Company, 0)
	add(gate == nil, "The AI is ready", "The AI is not ready"+map[bool]string{true: ": " + fmt.Sprint(gate)}[gate != nil], "")
	var on bool
	var accounts, know int
	if err = s.DB.Sys.QueryRow(ctx, `SELECT a.enabled,(SELECT count(*) FROM meta_accounts m WHERE m.company_id=a.company_id AND m.enabled AND m.channel NOT IN ('ads','phone') AND (a.account_ids='{}' OR m.id=ANY(a.account_ids))),
		(SELECT count(*) FROM kb_sources k WHERE k.company_id=a.company_id AND k.enabled AND k.status='ready' AND (a.folders='{}' OR k.folder=ANY(a.folders))) FROM ai_agents a WHERE a.id=$1`, n).Scan(&on, &accounts, &know); err != nil {
		return nil, err
	}
	if id.moduleOn(talkMod) {
		add(accounts > 0, "Answers on "+count(accounts, "account"), "No WhatsApp, Messenger or Instagram account is connected", "/accounts")
	}
	add(know > 0, "Knows "+count(know, "article"), "The knowledge base has nothing for this agent", "/ai/knowledge")
	ids := g.shops(ctx, s)
	rows, err := s.DB.Sys.Query(ctx, "SELECT s.name,s.platform,s.sync_error,(SELECT count(*) FROM shop_items i WHERE i.shop_id=s.id AND NOT i.hidden) FROM chat_shops s WHERE s.id=ANY($1)", ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, platform, problem string
		var items int
		if err = rows.Scan(&name, &platform, &problem, &items); err != nil {
			return nil, err
		}
		if problem != "" {
			add(false, "", name+": "+problem, "/chat-shops")
		} else {
			add(items > 0, name+" has "+count(items, "product"), name+" has no products yet", map[bool]string{true: "/shop-products", false: "/chat-shops"}[platform == "list"])
		}
	}
	if len(g.Services) > 0 {
		svcs, err := s.services(ctx, "s.company_id=$1 AND s.id=ANY($2)", id.Company, g.Services)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for _, x := range svcs {
			names = append(names, x.Name)
		}
		add(len(svcs) > 0, "Customers can: "+strings.Join(names, ", "), "The chosen chat services are gone", "/chat-services")
	}
	if others := s.agentsSharing(ctx, g); len(others) > 0 {
		add(strings.TrimSpace(g.Topic) != "", "Shares its number with "+strings.Join(others, ", "), "Shares its number with "+strings.Join(others, ", ")+". Write what this agent is for, so chats reach the right one", "/ai/agents")
	}
	add(on, "Switched on", "Not switched on yet", "/ai/agents")
	return out, rows.Err()
}

func (s *Server) agentsSharing(ctx context.Context, g *agent) []string {
	out := []string{}
	l, err := s.agents(ctx, "a.company_id=$1 AND a.kind='chat' AND a.enabled AND a.id<>$2 AND (a.account_ids && $3::int[] OR a.account_ids='{}' OR $3::int[]='{}') ORDER BY a.id", g.Company, g.ID, g.Accounts)
	if err == nil {
		for _, x := range l {
			out = append(out, x.Name)
		}
	}
	return out
}

func (s *Server) currencyOf(ctx context.Context, company int64) (cur string) {
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=$1", company).Scan(&cur)
	return
}

func (s *Server) zoneOf(ctx context.Context, company int64) (tz string) {
	s.DB.Sys.QueryRow(ctx, "SELECT timezone FROM companies WHERE id=$1", company).Scan(&tz)
	return
}

func chatSalesReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = "o.created_at>=$1 AND o.created_at<$2"
	const good = "o.status<>'cancelled'"
	one("totals", `SELECT count(*) FILTER (WHERE o.kind='order' AND `+good+`) AS orders,count(*) FILTER (WHERE o.kind='order' AND o.status='cancelled') AS cancelled,coalesce(sum(`+inCur("o.amount", "o.currency", "$3")+`) FILTER (WHERE o.kind='order' AND `+good+`),0)::float8 AS amount,$3::text AS currency,count(*) FILTER (WHERE o.kind='booking' AND `+good+`) AS bookings,count(*) FILTER (WHERE o.kind IN ('lead','request') AND `+good+`) AS requests,
		count(*) FILTER (WHERE o.agent_id IS NOT NULL AND o.user_id IS NULL) AS by_ai,count(*) FILTER (WHERE o.user_id IS NOT NULL) AS by_person,count(*) FILTER (WHERE o.push='failed') AS failed,(SELECT count(*) FROM chat_drafts d WHERE d.updated_at>=$1 AND d.updated_at<$2) AS unfinished,(SELECT coalesce(sum(`+inCur("d.amount", "d.currency", "$3")+`),0)::float8 FROM chat_drafts d WHERE d.updated_at>=$1 AND d.updated_at<$2) AS left_amount,
		(SELECT count(DISTINCT conversation_id) FROM messages WHERE direction='in' AND created_at>=$1 AND created_at<$2) AS chats FROM chat_orders o WHERE `+in, sp.from, sp.to, sp.cur)
	list("series", grid("count(x.id) FILTER (WHERE x.kind='order') AS orders,count(x.id) FILTER (WHERE x.kind<>'order') AS requests", "chat_orders", "created_at", " AND x.status<>'cancelled'"), sp.from, sp.to, sp.tz)
	list("products", "SELECT coalesce(nullif(i->>'name',''),i->>'id') AS name,sum(coalesce((i->>'qty')::numeric,1))::int AS n FROM chat_orders o,jsonb_array_elements(o.items) i WHERE "+good+" AND "+in+" GROUP BY 1 ORDER BY 2 DESC LIMIT 10", sp.from, sp.to)
	list("services", "SELECT coalesce(s.name,CASE WHEN o.data='{}' THEN 'Cart from WhatsApp' ELSE 'Deleted service' END) AS name,count(*) FILTER (WHERE "+good+") AS done,count(*) FILTER (WHERE o.status='cancelled') AS cancelled,coalesce(sum("+atHome("o")+") FILTER (WHERE "+good+"),0)::float8 AS amount,max(home_currency(o.company_id)) AS currency FROM chat_orders o LEFT JOIN chat_services s ON s.id=o.service_id WHERE "+in+" GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("sellers", "SELECT coalesce(u.name,g.name,'Customers alone') AS name,u.id IS NULL AND g.id IS NOT NULL AS ai,count(*) AS n,coalesce(sum("+atHome("o")+"),0)::float8 AS amount,max(home_currency(o.company_id)) AS currency FROM chat_orders o LEFT JOIN users u ON u.id=o.user_id LEFT JOIN ai_agents g ON g.id=o.agent_id WHERE "+good+" AND "+in+" GROUP BY 1,2 ORDER BY 3 DESC LIMIT 20", sp.from, sp.to)
	list("missing", "SELECT m AS name,count(*) AS n FROM chat_drafts d,unnest(d.missing) m WHERE d.updated_at>=$1 AND d.updated_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	list("problems", "SELECT left(o.push_error,160) AS name,count(*) AS n FROM chat_orders o WHERE o.push_error<>'' AND "+in+" GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
}

func count[T int | int64](n T, one string) string {
	return fmt.Sprint(n, " ", one) + map[bool]string{true: "s"}[n != 1]
}
