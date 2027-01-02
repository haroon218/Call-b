package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
)

// What an AI agent can do with shops and chat services, and which agent answers.

// ── which agent, which product ──

// route follows the rules of the company: words, ads and chat links decide the agent, and what the AI knows about the reason of the chat.
func (s *Server) route(ctx context.Context, a *metaAccount, conv int64, text string, fresh bool) {
	type rule struct {
		ID          int64
		Kind        string
		Words       []string
		Link, Agent *int64
		Item        *int64
		Note        string
		ConvLink    *int64
		Ad          []byte
		Name        string
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT r.id,r.kind,r.words,r.link_id,r.agent_id,r.item_id,r.note,v.link_id,v.context->'ad',r.name FROM ai_routes r JOIN conversations v ON v.id=$2 WHERE r.company_id=$1 AND r.enabled ORDER BY r.position,r.id", a.Company, conv)
	if err != nil {
		slog.Error("routes", "err", err)
		return
	}
	defer rows.Close()
	var hit *rule
	for rows.Next() && hit == nil {
		var r rule
		if rows.Scan(&r.ID, &r.Kind, &r.Words, &r.Link, &r.Agent, &r.Item, &r.Note, &r.ConvLink, &r.Ad, &r.Name) != nil {
			return
		}
		ok := false
		switch r.Kind {
		case "words":
			ok = hasWord(text, r.Words)
		case "link":
			ok = fresh && r.Link != nil && r.ConvLink != nil && *r.Link == *r.ConvLink
		case "ad": // the number of the ad, or words in its title, text or address
			ok = fresh && len(r.Ad) > 0 && hasWord(string(r.Ad), r.Words)
		}
		if ok {
			hit = &r
		}
	}
	rows.Close()
	if hit == nil {
		return
	}
	b, _ := json.Marshal(M{"route": M{"note": hit.Note, "item": hit.Item, "name": hit.Name}})
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE conversations SET context=context||$2,ai_agent_id=coalesce($3,ai_agent_id) WHERE id=$1", conv, b, hit.Agent); err != nil {
		slog.Error("routes", "err", err)
	}
	s.DB.Sys.Exec(ctx, "UPDATE ai_routes SET used=used+1,used_at=now() WHERE id=$1", hit.ID)
}

// hasWord finds whole words, also several in a row.
func hasWord(text string, words []string) bool {
	t := " " + plainText(text) + " "
	return slices.ContainsFunc(words, func(w string) bool { w = plainText(w); return w != "" && strings.Contains(t, " "+w+" ") })
}

// pickAgent keeps the agent of a conversation as long as that agent looks after the account at this hour.
func (s *Server) pickAgent(ctx context.Context, a *metaAccount, conv int64) *agent {
	l := s.agentsFor(ctx, a.Company, a.ID)
	if len(l) == 0 {
		return nil
	}
	var now *int64
	s.DB.Sys.QueryRow(ctx, "SELECT ai_agent_id FROM conversations WHERE id=$1", conv).Scan(&now)
	for i := range l {
		if now != nil && l[i].ID == *now {
			return &l[i]
		}
	}
	return &l[0]
}

// others are the agents that could take over: those of the same number, with something to say about themselves.
func (w *agentWork) others(ctx context.Context) []agent {
	if w.passed || w.g.Kind == "phone" {
		return nil
	}
	var l []agent
	if w.c != nil {
		if t, ok := w.c.context["passed"].(float64); ok && time.Since(time.Unix(int64(t), 0)) < time.Minute {
			return nil // it was just passed on, so somebody has to answer now
		}
		l = w.s.agentsFor(ctx, w.g.Company, w.a.ID)
	} else {
		l, _ = w.s.agents(ctx, "a.company_id=$1 AND a.kind='chat' AND a.enabled AND (a.account_ids && $2::int[] OR a.account_ids='{}' OR $2::int[]='{}') ORDER BY a.id", w.g.Company, w.g.Accounts)
	}
	return slices.DeleteFunc(l, func(x agent) bool { return x.ID == w.g.ID || strings.TrimSpace(x.Topic) == "" })
}

// aboutSales tells the AI why the customer came, what they have not finished, and what they ordered before.
func (s *Server) aboutSales(ctx context.Context, g *agent, c *conv) string {
	b := &strings.Builder{}
	seen := int64(0)
	product := func(i *shopItem, why string) {
		if i.ID != seen {
			s.fresh(ctx, i)
			fmt.Fprintf(b, " %s: %s.", why, strings.ReplaceAll(i.tell(true), "\n", " "))
			seen = i.ID
		}
	}
	// A product that the customer picked from the catalogue in this chat.
	var retailer string
	if s.DB.Sys.QueryRow(ctx, "SELECT media->>'product_id' FROM messages WHERE conversation_id=$1 AND direction='in' AND media ? 'product_id' AND created_at>now()-interval '2 days' ORDER BY id DESC LIMIT 1", c.id).Scan(&retailer) == nil && retailer != "" {
		if i := s.byRetailer(ctx, g.Company, g.shops(ctx, s), retailer); i != nil {
			product(i, "The customer writes about this product of the catalogue")
		} else {
			var name, price string
			if s.DB.Sys.QueryRow(ctx, "SELECT name,price FROM chat_products WHERE company_id=$1 AND retailer_id=$2 LIMIT 1", g.Company, retailer).Scan(&name, &price) == nil {
				fmt.Fprintf(b, " The customer writes about this product of the catalogue: %s, %s.", name, price)
			}
		}
	}
	if r, ok := c.context["route"].(map[string]any); ok {
		if n, _ := r["note"].(string); n != "" {
			fmt.Fprintf(b, " Note from the company about this chat: %s", strings.TrimRight(n, ". ")+".")
		}
		if n, ok := r["item"].(float64); ok {
			if l, err := s.items(ctx, "WHERE i.company_id=$1 AND i.id=$2 AND NOT i.hidden", g.Company, int64(n)); err == nil && len(l) > 0 {
				product(&l[0], "The customer came for this product")
			}
		}
	}
	if ad, ok := c.context["ad"].(map[string]any); ok {
		if t := first(txt(ad["body"])); t != "" && t != txt(ad["headline"]) {
			fmt.Fprintf(b, " Text of that ad: %q.", cutRunes(t, 400))
		}
		if u := first(txt(ad["source_url"]), txt(ad["url"])); u != "" && seen == 0 { // an ad that leads to a product page
			if l, err := s.items(ctx, "WHERE i.company_id=$1 AND i.url<>'' AND split_part(i.url,'?',1)=split_part($2,'?',1) AND NOT i.hidden LIMIT 1", g.Company, u); err == nil && len(l) > 0 {
				product(&l[0], "The ad shows this product")
			}
		}
	}
	if len(g.Services) > 0 {
		if d, err := s.loadDraft(ctx, c.id); err == nil {
			j, _ := json.Marshal(M{"answers": d.Data, "items": d.Items})
			fmt.Fprintf(b, " Not finished yet in this chat, service %d: %s.", d.Service, j)
			if len(d.Missing) > 0 {
				b.WriteString(" Still open: " + strings.Join(d.Missing, "; ") + ".")
			} else if d.Shown != nil {
				b.WriteString(" The customer has the summary and has not confirmed it.")
			}
		} else if m := s.lastAnswers(ctx, g.Company, c); len(m) > 0 {
			j, _ := json.Marshal(m)
			fmt.Fprintf(b, " Details from the last time, ask if they are still right: %s.", j)
		}
		if l, err := s.mine(ctx, c); err == nil && len(l) > 0 && time.Since(l[0].Created) < 7*24*time.Hour {
			fmt.Fprintf(b, " Latest from this customer: %s.", l[0].tell())
		}
	}
	return b.String()
}

func txt(v any) string { t, _ := v.(string); return t }

func (s *Server) mine(ctx context.Context, c *conv) ([]madeOrder, error) {
	return s.chatOrdersBy(ctx, "o.conversation_id IN (SELECT v.id FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.id=$1 OR a.channel IN ('whatsapp','phone','sms') AND (v.company_id,v.peer_id)=(SELECT y.company_id,y.peer_id FROM conversations y JOIN meta_accounts b ON b.id=y.account_id AND b.channel IN ('whatsapp','phone','sms') WHERE y.id=$1)) ORDER BY o.id DESC LIMIT 5", c.id)
}

func (o *madeOrder) tell() string {
	t := fmt.Sprintf("%s %s from %s", o.SvcName, o.Number(), o.Created.Format("2 Jan 2006"))
	if len(o.Items) > 0 {
		t += ", " + o.fill("{{items}}, {{total}}")
	}
	if o.Starts != nil {
		t += ", for " + o.fill("{{day}} {{time}}")
	}
	t += ", state: " + map[string]string{"new": "received", "accepted": "accepted, being prepared", "sent": "on the way", "done": "completed", "cancelled": "cancelled"}[o.Status]
	switch {
	case o.Paid >= o.Amount-0.005 && o.Paid > 0:
		t += ", paid"
	case o.Paid > 0:
		t += ", " + cash(o.Paid, o.Currency) + " paid, the rest is open"
	case o.PayState == "open":
		t += ", not paid yet, the customer has the link to pay"
	case o.PayState == "check":
		t += ", the customer sent a receipt and the team checks if the money is there"
	case o.PayState == "expired":
		t += ", the time to pay is over"
	}
	if o.Track != "" {
		t += ", tracking number " + o.Track + " " + o.TrackURL
	}
	return t
}

var lastNumber = regexp.MustCompile(`(\d+)$`)

// byRetailer finds the product of a shop that a Meta catalogue calls by its own ID. Shops use their product, option or SKU in it.
func (s *Server) byRetailer(ctx context.Context, company int64, shops []int64, id string) *shopItem {
	tail := id
	if m := lastNumber.FindString(id); m != "" && strings.ContainsAny(id, "_") { // shopify_PK_111_222, wc_post_id_33
		tail = m
	}
	l, err := s.items(ctx, "JOIN chat_shops s ON s.id=i.shop_id AND s.enabled WHERE i.company_id=$1 AND ($2::bigint[]='{}' OR i.shop_id=ANY($2)) AND NOT i.hidden AND (i.external_id IN ($3,$4) OR i.sku<>'' AND i.sku=$3 OR i.variants @> jsonb_build_array(jsonb_build_object('id',$4::text)) OR i.variants @> jsonb_build_array(jsonb_build_object('sku',$3::text))) ORDER BY i.external_id=$3 DESC,i.id LIMIT 1", company, shops, id, tail)
	if err != nil || len(l) == 0 {
		return nil
	}
	return &l[0]
}

func (s *Server) cartDraft(ctx context.Context, a *metaAccount, c *conv, media M, note string) bool {
	g := s.pickAgent(ctx, a, c.id)
	if g == nil || g.Mode != "answer" || len(g.Services) == 0 {
		return false
	}
	var state string
	s.DB.Sys.QueryRow(ctx, "SELECT CASE WHEN ai_state='' AND assignee_id IS NOT NULL THEN 'off' ELSE ai_state END FROM conversations WHERE id=$1", c.id).Scan(&state)
	l, err := s.services(ctx, "s.company_id=$1 AND s.id=ANY($2) AND s.enabled AND s.kind='order' ORDER BY s.id LIMIT 1", g.Company, g.Services)
	if err != nil || len(l) == 0 || state == "off" || state == "handed" {
		return false
	}
	svc, wants := &l[0], []want{}
	b, _ := json.Marshal(media["order"])
	var cart []struct {
		ID  string  `json:"id"`
		Qty float64 `json:"qty"`
	}
	json.Unmarshal(b, &cart)
	for _, x := range cart {
		i := s.byRetailer(ctx, a.Company, svc.Shops, x.ID)
		if i == nil {
			return false
		}
		w := want{Item: i.ID, Qty: int(x.Qty)}
		for _, v := range i.Variants {
			if v.SKU == x.ID && v.SKU != "" || strings.HasSuffix(x.ID, "_"+v.ID) || v.ID == x.ID {
				w.Option = v.ID
			}
		}
		wants = append(wants, w)
	}
	if len(wants) == 0 {
		return false
	}
	d := &draft{Conv: c.id, Data: map[string]string{}}
	if old, e := s.loadDraft(ctx, c.id); e == nil && old.Service == svc.ID {
		d.Data = old.Data
	}
	if note == "<nil>" {
		note = ""
	}
	if err = s.check(ctx, svc, d, map[string]string{"note": note, "phone": waPhone(a, c)}, wants); err == nil {
		err = s.keepDraft(ctx, a.Company, d, g.ID, 0)
	}
	return err == nil
}

// waPhone is the number of a person when we know for sure that it is theirs: the one they write or call from, or one that the website vouches for.
func waPhone(a *metaAccount, c *conv) string {
	if a != nil && c != nil && (a.Channel == "web" || a.Channel == "telegram" || a.Channel == "own") {
		p, _ := c.context["proved"].(map[string]any)
		return txt(p["phone"])
	}
	if a == nil || c == nil || a.Channel != "whatsapp" && a.Channel != "phone" && a.Channel != "sms" || waUser.MatchString(c.peer) || strings.HasPrefix(c.peer, "call-") {
		return ""
	}
	return c.peer
}

// ── the instructions ──

// sells says whether products and orders are part of what the company has: in the chats of Meta and on the phone.
func (g *agent) sells() bool {
	return g.Kind == "phone" || slices.Contains(g.Modules, "meta") || slices.Contains(g.Modules, webMod) || slices.Contains(g.Modules, appsMod)
}

func (g *agent) steps() int {
	if len(g.Services)+len(g.Shops) > 0 {
		return 12
	}
	return 0
}

// shops are the shops an agent may talk about: its own, and those of its services.
func (g *agent) shops(ctx context.Context, s *Server) []int64 {
	var l []int64
	s.DB.Sys.QueryRow(ctx, "SELECT coalesce(array_agg(DISTINCT x),'{}') FROM (SELECT unnest($1::bigint[]) x UNION SELECT unnest(shop_ids)::bigint FROM chat_services WHERE company_id=$2 AND id=ANY($3) AND enabled) y JOIN chat_shops s ON s.id=y.x AND s.enabled AND s.company_id=$2", g.Shops, g.Company, g.Services).Scan(&l)
	return l
}

// jobs says what the agent does here besides answering. It is the same for every conversation.
func (s *Server) jobs(ctx context.Context, g *agent) string {
	if !g.sells() {
		return ""
	}
	b := &strings.Builder{}
	shops := g.shops(ctx, s)
	if len(shops) > 0 {
		b.WriteString("\n\n# Products\n- Use find_products for everything about products, prices, sizes, colours and stock. Its answer is what the shop says at this moment. It wins over the knowledge base and over what was said earlier.\n- If you are not sure which product the customer means, look first at why the chat began, then name two or three that fit and ask. Never guess.\n- If something is not in stock, say so and offer something similar.")
		if l, err := s.shops(ctx, "s.id=ANY($1) ORDER BY s.id", shops); err == nil {
			for _, x := range l {
				fmt.Fprintf(b, "\n- Delivery from %s: %s.", x.Name, x.Delivery.words(x.Currency))
			}
		}
	}
	if len(g.Services) > 0 {
		l, err := s.services(ctx, "s.company_id=$1 AND s.id=ANY($2) AND s.enabled ORDER BY s.id", g.Company, g.Services)
		if err == nil && len(l) > 0 {
			b.WriteString("\n\n# What customers can do here")
			for _, x := range l {
				fmt.Fprintf(b, "\n- %s, with %s. %s", x.Name, x.tool(), x.About)
			}
			b.WriteString(`
- Use the tool as soon as the customer says the first detail, and again with every new or changed detail. It remembers, checks everything, and tells you what is still missing.
- Ask for one or two missing details at a time, in your own words. Never ask for something that you know already. Never fill in something that the customer did not say.
` + map[bool]string{false: "- When nothing is missing, the customer gets a summary with a button to confirm, sent by the system right after your message. Only pressing that button completes it.", true: "- When nothing is missing, the tool gives you a summary. Say it in short words and ask if it is right. Only after the caller clearly said yes, call confirm_request. Only that completes it."}[g.Kind == "phone"] + ` Never say that something is ordered or booked before the system says so.
- If the customer only asks something, answer first. Do not push.`)
		}
	} else if len(shops) > 0 {
		b.WriteString("\n- You cannot take orders. " + map[bool]string{false: "For buying, give the address of the product.", true: "For buying, offer a colleague."}[g.Kind == "phone"])
	}
	return b.String()
}

func (svc *service) tool() string { return fmt.Sprintf("%s_%d", svc.Kind, svc.ID) }

// ── the tools ──

func (w *agentWork) sales(ctx context.Context) []ai.Tool {
	s, g := w.s, w.g
	l := []ai.Tool{}
	if g.sells() {
		if shops := g.shops(ctx, s); len(shops) > 0 {
			l = append(l, ai.Tool{Name: "find_products", About: "Searches the products of the shop. Gives name, id, price, options and stock as they are now, with the address of the product.", Props: M{"query": str("words for the product as the shop would write them, for example: black cotton shirt. Translate into the language of the shop. Empty shows some products.")}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
				var q struct{ Query string }
				json.Unmarshal(in, &q)
				items, err := s.searchItems(ctx, g.Company, shops, q.Query, 6)
				if err != nil {
					return nil, errors.New("the products cannot be read at the moment")
				}
				if len(items) == 0 {
					return text("The shop has nothing like that. Try other words once."), nil
				}
				live := s.freshen(ctx, items)
				t := []string{}
				for i := range items {
					t = append(t, items[i].tell(len(items) < 4 || i == 0))
				}
				if !live {
					t = append(t, "The shop did not answer, so these prices and stock can be out of date. Say so.")
				}
				return text(strings.Join(t, "\n\n")), nil
			}}, ai.Tool{Name: "show_pictures", About: "Sends the customer pictures of up to 3 products, with name and price.", Props: M{"ids": M{"type": "array", "items": M{"type": "integer"}, "description": "ids from find_products"}}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
				var q struct{ IDs []int64 }
				json.Unmarshal(in, &q)
				items, err := s.items(ctx, "WHERE i.company_id=$1 AND i.id=ANY($2) AND i.shop_id=ANY($3) AND i.image LIKE 'https://%' AND NOT i.hidden ORDER BY array_position($2,i.id) LIMIT 3", g.Company, q.IDs, shops)
				if err != nil || len(items) == 0 {
					return text("There is no picture. Describe the product instead."), nil
				}
				if w.dry || w.c == nil {
					return text("The customer now sees the pictures."), nil
				}
				if w.shown {
					return text("The customer has the pictures already."), nil
				}
				a, c := w.a, w.c
				if a.Channel == "phone" {
					if a, c, err = s.written(ctx, g.Company, c.peer); err != nil {
						return text("The caller has no open chat, so there is no way to send pictures. Describe the product in a few words."), nil
					}
				}
				for _, i := range items {
					cap := i.Name + "\n" + cash(i.Price, i.Money)
					if err = s.sendPicture(ctx, a, c, i.Image, cap); err != nil {
						slog.Warn("product picture", "err", err)
						return text("The pictures could not be sent. Describe the product instead."), nil
					}
				}
				w.shown, w.spoke = true, true
				return text("The customer now sees the pictures with name and price. Do not repeat them."), nil
			}})
		}
		if len(g.Services) > 0 {
			if svcs, err := s.services(ctx, "s.company_id=$1 AND s.id=ANY($2) AND s.enabled ORDER BY s.id", g.Company, g.Services); err == nil {
				l = append(l, w.serve(svcs)...)
			}
		}
	}
	l = append(l, w.trackTool(ctx)...)
	l = append(l, w.caseTool(ctx)...)
	l = append(l, w.returnTools(ctx)...)
	if o := w.others(ctx); len(o) > 0 {
		names, about := []string{}, []string{}
		for _, x := range o {
			names, about = append(names, x.Name), append(about, x.Name+": "+strings.TrimSpace(x.Topic))
		}
		me := ""
		if g.Topic != "" {
			me = "You are responsible for: " + strings.TrimSpace(g.Topic) + ". "
		}
		l = append(l, ai.Tool{Name: "pass_to", About: me + "Use this when the customer wants something that another assistant of the company is responsible for. That assistant answers the same message, so write nothing yourself. If it is not clear what the customer wants, ask first. The others: " + strings.Join(about, " | "), Props: M{"assistant": M{"type": "string", "enum": names}}, Run: func(_ context.Context, in json.RawMessage) ([]ai.Part, error) {
			var q struct{ Assistant string }
			json.Unmarshal(in, &q)
			for _, x := range o {
				if x.Name == q.Assistant {
					w.pass = x.ID
					return text("Done. " + x.Name + " answers now. Finish without a message."), nil
				}
			}
			return nil, errors.New("there is no such assistant")
		}})
	}
	return l
}

func (w *agentWork) serve(svcs []service) []ai.Tool {
	s, g := w.s, w.g
	l := []ai.Tool{}
	cancel := false
	for i := range svcs {
		svc := &svcs[i]
		cancel = cancel || svc.CancelMinutes > 0
		p := M{}
		for _, x := range svc.Fields {
			t := first(x.Help, x.Label) + map[string]string{"date": ", as YYYY-MM-DD", "time": ", as HH:MM in 24 hours", "yesno": ", yes or no", "phone": ", with country code if known", "choice": ", one of: " + strings.Join(x.Options, " | ")}[x.Kind]
			p["f_"+x.Key] = str(x.Label + ": " + t + map[bool]string{true: " (required)", false: " (not required)"}[x.Required] + map[bool]string{true: " (only when “" + svc.label(x.If) + "” is “" + x.Is + "”)"}[x.If != ""] + ". Empty if the customer has not said it")
		}
		if svc.Kind == "order" {
			p["items"] = M{"type": "array", "description": "everything the customer wants, also what was said before. Empty keeps what is remembered.", "items": M{"type": "object", "additionalProperties": false, "required": []string{"item_id", "option", "quantity"}, "properties": M{"item_id": M{"type": "integer", "description": "id from find_products"}, "option": str("option from find_products, or empty when there are none"), "quantity": M{"type": "integer"}}}}
		}
		l = append(l, ai.Tool{Name: svc.tool(), About: svc.Name + ". " + svc.About, Props: p, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) { return w.fill(ctx, svc, in) }})
		if svc.Kind == "booking" {
			l = append(l, ai.Tool{Name: "free_times_" + itoa(svc.ID), About: "Shows the free times of a day for: " + svc.Name, Props: M{"day": str("the day as YYYY-MM-DD")}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
				var q struct{ Day string }
				json.Unmarshal(in, &q)
				free, why := s.slots(ctx, svc, q.Day)
				if why != "" {
					return text(why), nil
				}
				t := []string{}
				for _, x := range free {
					t = append(t, x.at.Format("15:04"))
				}
				if len(t) == 0 {
					return text("Nothing is free on " + q.Day + ". Look at the next days."), nil
				}
				return text("Free on " + q.Day + ": " + strings.Join(t, ", ") + ". Offer two or three that fit, not all."), nil
			}})
		}
	}
	if len(svcs) == 0 {
		return l
	}
	if slices.ContainsFunc(svcs, func(x service) bool { return x.Pay != "no" }) {
		l = append(l, w.payTool(svcs))
	}
	l = append(l, ai.Tool{Name: "my_requests", About: "Shows what this customer ordered, booked or asked for in this chat, with the state and tracking as they are now.", Props: M{}, Run: func(ctx context.Context, _ json.RawMessage) ([]ai.Part, error) {
		if w.c == nil {
			return text("Test order C1042 from yesterday, 2 × Cushion, state: on the way."), nil
		}
		o, err := s.mine(ctx, w.c)
		if err != nil {
			return nil, errors.New("this cannot be read at the moment")
		}
		if len(o) == 0 {
			return text("This customer has nothing from this chat."), nil
		}
		t := []string{}
		for i := range o {
			if i < 3 && o[i].Status != "cancelled" && o[i].Status != "done" {
				s.look(ctx, &o[i])
				if o[i].PayState == "open" {
					s.lookAt(ctx, "payment_id IN (SELECT id FROM payments WHERE order_id=$1)", o[i].ID)
					if x, err := s.chatOrderByID(ctx, o[i].ID); err == nil {
						o[i] = *x
					}
				}
			}
			t = append(t, o[i].tell())
		}
		return text(strings.Join(t, "\n")), nil
	}})
	if cancel {
		l = append(l, ai.Tool{Name: "cancel_request", About: "Cancels an order or booking of this customer. Only after the customer clearly said that they want to cancel it.", Props: M{"number": str("the number from my_requests"), "reason": str("why, in English, or empty")}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
			var q struct{ Number, Reason string }
			json.Unmarshal(in, &q)
			if w.dry || w.c == nil {
				return text(dryNote), nil
			}
			o, err := s.mine(ctx, w.c)
			if err != nil {
				return nil, errors.New("this cannot be read at the moment")
			}
			n := slices.IndexFunc(o, func(x madeOrder) bool { return sameNumber(x.Number(), q.Number) })
			if n < 0 {
				return text("There is no such number in this chat. Use my_requests."), nil
			}
			x := &o[n]
			s.look(ctx, x)
			mins := 0
			if k := slices.IndexFunc(svcs, func(v service) bool { return x.Service != nil && v.ID == *x.Service }); k >= 0 {
				mins = svcs[k].CancelMinutes
			}
			switch {
			case x.Status == "cancelled":
				return text("It is cancelled already."), nil
			case x.Status == "sent" || x.Status == "done":
				return text("It is too late, the state is: " + x.tell() + ". Offer a colleague."), nil
			case time.Since(x.Created) > time.Duration(mins)*time.Minute || x.Starts != nil && x.Starts.Before(time.Now()):
				return text("The time to cancel it here is over. Hand over to a colleague."), nil
			}
			if err = s.cancelOrder(ctx, x, "customer"); err != nil {
				return text("It could not be cancelled: " + err.Error() + ". Hand over to a colleague."), nil
			}
			s.Hub.ToPerm(g.Company, "inbox.reply", "notice", M{"text": first(x.Name, w.c.peer) + " cancelled " + x.Number() + ". " + q.Reason, "conversation_id": w.c.id})
			return text("Cancelled. Tell the customer."), nil
		}})
	}
	return l
}

// fill is what happens when the AI passes on what the customer said.
func (w *agentWork) fill(ctx context.Context, svc *service, in json.RawMessage) ([]ai.Part, error) {
	s := w.s
	var raw map[string]json.RawMessage
	if json.Unmarshal(in, &raw) != nil {
		return nil, errors.New("this is not valid")
	}
	given := map[string]string{}
	for k, v := range raw {
		if k, ok := strings.CutPrefix(k, "f_"); ok {
			var t string
			json.Unmarshal(v, &t)
			given[k] = t
		}
	}
	var wants []want
	if v, ok := raw["items"]; ok {
		if json.Unmarshal(v, &wants) != nil {
			return nil, errors.New("the items are not valid")
		}
		if len(wants) == 0 {
			wants = nil
		}
	}
	d := &draft{Data: map[string]string{}}
	if w.c != nil {
		if old, err := s.loadDraft(ctx, w.c.id); err == nil && old.Service == svc.ID {
			d = old
		}
		d.Conv = w.c.id
		if given["phone"] == "" && d.Data["phone"] == "" {
			given["phone"] = waPhone(w.a, w.c) // the number they write from
		}
	} else if w.mem != nil && w.mem.Service == svc.ID {
		d = w.mem
	}
	if err := s.check(ctx, svc, d, given, wants); err != nil {
		slog.Error("chat service", "err", err)
		return nil, errors.New("this cannot be checked at the moment")
	}
	if !w.dry && w.c != nil {
		if err := s.keepDraft(ctx, w.g.Company, d, w.g.ID, 0); err != nil {
			slog.Error("chat service", "err", err)
			return nil, errors.New("this could not be saved")
		}
	}
	w.mem = d
	w.ask, w.asked, w.card = nil, nil, ""
	if !d.ready() {
		j, _ := json.Marshal(M{"answers": d.Data, "items": d.Items})
		t := "Remembered: " + string(j)
		if len(d.Problems) > 0 {
			t += "\nProblems: " + strings.Join(d.Problems, " ")
		}
		if len(d.Missing) > 0 {
			t += "\nStill missing: " + strings.Join(d.Missing, ", ") + ". Ask for it."
		}
		return text(t), nil
	}
	w.card = svc.summary(d)
	if w.g.Kind == "phone" {
		return w.aloud(ctx, svc, d)
	}
	w.ask, w.asked = d, svc
	if svc.Confirm {
		return text("Everything is there. Right after your message the customer sees this with a button to confirm:\n" + w.card + "\nWrite at most one short sentence and do not repeat the summary."), nil
	}
	return text("Everything is there. It is saved right after your message, and the customer gets a confirmation. Write at most one short sentence."), nil
}

// after sends the summary, or completes a service that needs no confirmation.
func (w *agentWork) after(ctx context.Context) error {
	if w.ask == nil || w.dry || w.c == nil {
		return nil
	}
	if w.asked.Confirm {
		return w.s.askConfirm(ctx, w.a, w.c, w.asked, w.ask, nil)
	}
	_, again, err := w.s.finish(ctx, w.a, w.c, w.asked, w.ask, "ai", 0)
	if err == nil && again && !w.ask.ready() {
		err = errors.New(cmp.Or(strings.Join(w.ask.Problems, " "), "something is missing"))
	}
	return err
}

// sendPicture shows a picture that lies on another server.
func (s *Server) sendPicture(ctx context.Context, a *metaAccount, c *conv, link, caption string) error {
	var m M
	if a.Channel == "whatsapp" {
		m = M{"type": "image", "image": M{"link": link, "caption": cutRunes(caption, 1000)}}
	} else {
		name, price, _ := strings.Cut(caption, "\n")
		m = M{"attachment": M{"type": "template", "payload": M{"template_type": "generic", "elements": []M{{"title": cutRunes(name, 78), "subtitle": cutRunes(price, 78), "image_url": link}}}}}
	}
	ext, err := s.say(ctx, a, c, m, false)
	if err != nil {
		return err
	}
	if err = s.addMessage(ctx, a.Company, c.id, "out", "products", caption, ext, M{"products": []M{{"name": strings.SplitN(caption, "\n", 2)[0], "price": caption[strings.LastIndex(caption, "\n")+1:], "image": link}}}, nil); err == nil {
		s.DB.Sys.Exec(ctx, "UPDATE messages SET ai=true WHERE company_id=$1 AND external_id=$2", a.Company, ext)
	}
	return err
}

func (svc *service) label(key string) string {
	for _, x := range svc.Fields {
		if x.Key == key {
			return x.Label
		}
	}
	return key
}

// payTool sends a payment link again, or for an order that has none. The amount always comes from the order.
func (w *agentWork) payTool(svcs []service) ai.Tool {
	s := w.s
	return ai.Tool{Name: "payment_link", About: "Sends the customer the link to pay for an order or booking from this chat: when they ask how to pay, lost the link, or now want to pay in advance. A payment only counts when my_requests says that it is paid, whatever the customer writes.", Props: M{"number": str("the number from my_requests, or empty for the latest")}, Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
		var q struct{ Number string }
		json.Unmarshal(in, &q)
		if w.dry || w.c == nil {
			return text(dryNote), nil
		}
		l, err := s.mine(ctx, w.c)
		if err != nil {
			return nil, errors.New("this cannot be read at the moment")
		}
		n := slices.IndexFunc(l, func(x madeOrder) bool {
			return x.Status != "cancelled" && (q.Number == "" && x.Amount-x.Paid > 0.005 || sameNumber(x.Number(), q.Number))
		})
		if n < 0 {
			return text("There is no open order with that number in this chat. Use my_requests."), nil
		}
		o := &l[n]
		k := slices.IndexFunc(svcs, func(v service) bool { return o.Service != nil && v.ID == *o.Service })
		if k < 0 || svcs[k].Pay == "no" {
			return text("This one cannot be paid from a link."), nil
		}
		if svcs[k].due(o) <= 0 {
			return text("It is paid already: " + o.tell()), nil
		}
		p, err := s.paymentBy(ctx, "p.order_id=$1 AND p.status IN ('open','check') ORDER BY p.id DESC LIMIT 1", o.ID)
		if err == nil && p.Status == "check" {
			return text("The customer already sent a receipt. The team checks if the money is there."), nil
		}
		if db.NotFound(err) {
			p, err = s.askFor(ctx, &svcs[k], o, 0)
		}
		if err == nil {
			err = s.sendPay(ctx, p, "Please pay "+p.sum()+" for "+o.Number()+" here.", nil)
		}
		if err != nil {
			slog.Warn("payment link", "order", o.ID, "err", err)
			if e := (*Err)(nil); errors.As(err, &e) && w.g.Kind == "phone" {
				return text(e.Message + " Offer a colleague, or another way to pay."), nil
			}
			return text("The link could not be made. Hand over to a colleague."), nil
		}
		w.spoke = true
		return text("The customer now has the link to pay " + p.sum() + ". Do not write a link or an account number yourself."), nil
	}}
}

// sameNumber compares numbers of orders the way people say them: without a #, and without the zeros some shops put in front.
func sameNumber(a, b string) bool {
	cut := func(v string) string { return strings.TrimLeft(strings.TrimSpace(v), "#0") }
	return cut(a) != "" && strings.EqualFold(cut(a), cut(b))
}
