package api

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/haroon218/call-b/internal/flow"
)

var sharedName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,40}$`)

var automationActions = []string{"add_tag", "set_stage", "create_task", "create_deal", "create_ticket", "add_to_campaign", "send_template", "notify", "add_score", "give_points", "start_sequence", "send_email", "send_sms", "send_push", "robo_call"}

func moreResources() {
	define(&Resource{Name: "flows", Label: "Call flows", One: "call flow", Table: "flows", View: "flows.view", Edit: "flows.edit", Search: []string{"name", "description"}, Order: "t.name", Empty: "Draw what happens when someone calls.",
		Extra:  "t.published IS NOT NULL AND t.published=t.draft AS up_to_date, (SELECT count(*) FROM numbers n WHERE n.dest_type='flow' AND n.dest_id=t.id) AS numbers",
		Fields: []Field{f("name", "Name", "text").R().L(), f("description", "Description", "text").L(), f("draft", "Draft", "json").D(map[string]any{"nodes": []any{map[string]any{"id": "start", "type": "start", "x": 80, "y": 200}}, "edges": []any{}}), f("version", "Version", "int").RO().L(), f("published_at", "Published", "ts").RO().L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["draft"].(string); ok {
				var g flow.Graph
				if json.Unmarshal([]byte(v), &g) != nil || len(g.Nodes) > 300 {
					return badField("draft", "The flow is not valid.")
				}
			}
			return nil
		},
		After: func(h *hook) error {
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE flows SET updated_at=now() WHERE id=$1", h.Row)
			return err
		},
		Remove: func(h *hook) error {
			var n int
			h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM numbers WHERE dest_type='flow' AND dest_id=$1", h.Row).Scan(&n)
			if n > 0 {
				return conflict("A phone number still leads to this call flow. Change the number first.")
			}
			var kind, name, link string
			if h.Tx.QueryRow(h.R.Context(), flowUsers+" LIMIT 1", h.Row).Scan(&kind, &name, &link) == nil {
				return conflict(kind + " “" + name + "” still uses this call flow. Change it first.")
			}
			return nil
		}})
	define(&Resource{Name: "flow_values", Label: "Shared values", One: "shared value", Table: "flow_values", View: "flows.view", Edit: "flows.edit", Search: []string{"name", "value", "note"}, Order: "t.name", Empty: "Write a text once and use it in all call flows, for example the delivery time.",
		Fields: []Field{f("name", "Name", "text").R().L().H("Letters, digits and _. In a call flow you write {{shared.name}}."), f("value", "Value", "long").L(), f("note", "Note", "text").L().H("Only for your team."), f("updated_at", "Changed", "ts").RO().L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["name"].(string); ok && !sharedName.MatchString(v) {
				return badField("name", "Use letters, digits and _, and begin with a letter.")
			}
			return nil
		},
		After: func(h *hook) error {
			_, err := h.Tx.Exec(h.R.Context(), "UPDATE flow_values SET updated_at=now() WHERE id=$1", h.Row)
			return err
		}})
	define(&Resource{Name: "products", Label: "Products", One: "product", Table: "products", View: "deals.view", Edit: "deals.edit", Search: []string{"name", "sku"}, Order: "t.name", Empty: "Add what you sell to use it in quotes.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("sku", "SKU", "text").L(), f("price", "Price", "num").D(0).B(0, 1e12).L(), f("currency", "Currency", "text").D("USD").L(), f("description", "Description", "long"), f("active", "For sale", "bool").D(true).L()}})
	define(&Resource{Name: "quotes", Label: "Quotes", One: "quote", Table: "quotes", View: "deals.view", Edit: "deals.edit", Search: []string{"title"}, Empty: "Create a quote from your products.",
		Extra:  "t.number, t.total, (SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone",
		Fields: []Field{f("title", "Title", "text").R().L(), f("contact_id", "Contact", "ref").To("contacts").L(), f("deal_id", "Deal", "ref").To("deals").L(), f("items", "Items", "json").D([]any{}), f("discount", "Discount (%)", "num").D(0).B(0, 100), f("tax", "Tax (%)", "num").D(0).B(0, 100), f("currency", "Currency", "text").D("USD"), f("status", "Status", "enum").E("draft", "sent", "accepted", "declined").D("draft").L(), f("valid_until", "Valid until", "date").L(), f("notes", "Notes", "long"), f("created_at", "Created", "ts").RO()},
		After: func(h *hook) error {
			ctx := h.R.Context()
			var raw json.RawMessage
			var disc, tax float64
			if err := h.Tx.QueryRow(ctx, "SELECT items,discount::float8,tax::float8 FROM quotes WHERE id=$1", h.Row).Scan(&raw, &disc, &tax); err != nil {
				return err
			}
			var items []struct {
				Name  string  `json:"name"`
				Qty   float64 `json:"qty"`
				Price float64 `json:"price"`
			}
			if json.Unmarshal(raw, &items) != nil {
				return badField("items", "The items are not in the right format.")
			}
			sum := 0.0
			for _, i := range items {
				if i.Name == "" || i.Qty <= 0 || i.Price < 0 {
					return badField("items", "Each item needs a name, a quantity and a price.")
				}
				sum += i.Qty * i.Price
			}
			_, err := h.Tx.Exec(ctx, "UPDATE quotes SET total=round($2::numeric,2), number=CASE WHEN number=0 THEN (SELECT coalesce(max(number),1000)+1 FROM quotes) ELSE number END WHERE id=$1", h.Row, sum*(1-disc/100)*(1+tax/100))
			return err
		}})
	define(&Resource{Name: "targets", Label: "Targets", One: "target", Table: "targets", View: "", Edit: "settings.edit", Order: "t.id", Empty: "Set a goal for a person or the whole team.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("user_id", "Person", "ref").To("users").L().H("Empty: the whole team."), f("metric", "Measure", "enum").E("won_amount", "won_deals", "calls", "talk_minutes", "orders_confirmed").D("won_amount").L(), f("period", "Every", "enum").E("day", "week", "month").D("month").L(), f("goal", "Goal", "num").R().B(0.01, 1e12).L()}})
	define(&Resource{Name: "web_forms", Label: "Web forms", One: "web form", Table: "web_forms", View: "contacts.view", Edit: "api.edit", Order: "t.name", Empty: "Put a form on your website. Each entry becomes a contact.",
		Extra: "t.public_id, t.submissions",
		Fields: []Field{f("name", "Name", "text").R().L(), f("fields", "Fields", "json").D([]any{"name", "phone", "email"}), f("tag", "Add tag", "text"), f("owner_id", "Owner", "ref").To("users").L(), f("campaign_id", "Call at once in", "ref").To("campaigns").L(), f("redirect_url", "Then open", "text"),
			f("ask", "Words next to a box for offers", "long").H("For example: Yes, send me offers by email. Empty: the form does not ask."), f("ask_ways", "The box counts for", "tags").D([]string{"email"}), f("topic_id", "Topic they choose with it", "ref").To("topics"), f("confirm", "Confirm the email address first", "bool").D(false).H("We send an email with a button. Campaigns start when it was pressed."), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			var l []string
			if json.Unmarshal([]byte(h.str("ask_ways")), &l); slices.ContainsFunc(l, func(w string) bool { return !slices.Contains(askWays, w) }) {
				return badField("ask_ways", "Choose email, sms or whatsapp.")
			}
			return httpURL("redirect_url", h.str("redirect_url"))
		}})
	define(&Resource{Name: "automations", Label: "Automations", One: "automation", Table: "automations", View: "api.edit", Edit: "api.edit", Order: "t.name", Empty: "When something happens, do the next step by itself.",
		Extra:  "t.runs, t.last_run_at, t.last_error",
		Fields: []Field{f("name", "Name", "text").R().L(), f("event", "When", "enum").E(slices.DeleteFunc(slices.Clone(WebhookEvents), func(e string) bool { return slices.Contains(loud, e) })...).R().L(), f("conditions", "Only if", "json").D([]any{}), f("actions", "Do", "json").D([]any{}), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["actions"].(string); ok {
				var as []action
				if json.Unmarshal([]byte(v), &as) != nil || len(as) == 0 || len(as) > 10 {
					return badField("actions", "Add between 1 and 10 steps.")
				}
				for _, a := range as {
					if !slices.Contains(automationActions, a.Type) {
						return badField("actions", "Unknown step: "+a.Type)
					}
					if err := a.mailProblem(); err != nil {
						return badField("actions", err.Error())
					}
				}
			}
			return nil
		}})
	define(&Resource{Name: "qa_forms", Module: "reports", Label: "Scorecards", One: "scorecard", Table: "qa_forms", View: "calls.view", Edit: "settings.edit", Order: "t.name", Empty: "List what a good call needs, then score calls with it.",
		Extra: "(SELECT count(*) FROM qa_reviews r WHERE r.form_id=t.id AND r.created_at>now()-interval '30 days') AS month,(SELECT round(avg(r.score),1)::float8 FROM qa_reviews r WHERE r.form_id=t.id AND r.created_at>now()-interval '30 days') AS average",
		Fields: []Field{f("name", "Name", "text").R().L(), f("criteria", "Questions", "json").D([]any{}).H("Say in a few words how to judge a question. People and the AI then give the same points."), f("target", "Good from (%)", "int").D(80).B(0, 100).L(), f("active", "In use", "bool").D(true).L(),
			f("auto", "The AI scores calls with it", "bool").L().H("Every call that is written down gets a score right away. People can correct it, and agents can say why it is wrong."),
			f("share", "Share of the calls (%)", "int").D(100).B(1, 100).When("auto=true").H("The AI takes this many of the calls at random."), f("queues", "Only these queues", "ints").To("queues").When("auto=true").H("Leave empty for all calls."),
			f("directions", "Only these calls", "tags").When("auto=true"), f("min_seconds", "At least this long (seconds)", "int").D(30).B(0, 3600).When("auto=true"),
			f("people", "Tell when a call is not good", "ints").To("users").H("They hear about every call below the target, and when an agent does not agree with a score."),
			f("month", "Scores in 30 days", "virtual").RO().L(), f("average", "Average (%)", "virtual").RO().L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["criteria"].(string); ok {
				var l []criterion
				if json.Unmarshal([]byte(v), &l) != nil {
					return badField("criteria", "The questions are not in the right format.")
				}
				if len(l) == 0 || len(l) > 40 {
					return badField("criteria", "Add between one and 40 questions.")
				}
				for i := range l {
					l[i].Label, l[i].Help = cutRunes(strings.TrimSpace(l[i].Label), 200), cutRunes(strings.TrimSpace(l[i].Help), 600)
					if l[i].Label == "" {
						return badField("criteria", "Every question needs a text.")
					}
					if l[i].Max < 1 || l[i].Max > 1000 {
						return badField("criteria", "Every question needs between 1 and 1000 points.")
					}
				}
				b, _ := json.Marshal(l)
				h.Vals["criteria"] = string(b)
			} else if h.New {
				return badField("criteria", "Add at least one question.")
			}
			return knownDirections(h)
		}})
	define(&Resource{Name: "qa_reviews", Module: "reports", Label: "Reviews", One: "review", Table: "qa_reviews", View: "calls.view", Edit: "recordings.listen", Order: "t.created_at DESC", Empty: "No calls scored yet.",
		Extra: "(SELECT coalesce((SELECT k.name FROM contacts k WHERE k.id=c.contact_id),CASE c.direction WHEN 'outbound' THEN c.to_number ELSE c.from_number END) FROM calls c WHERE c.id=t.call_id) AS contact",
		Marks: map[string]string{"check": "t.state<>'done'", "disputed": "t.state='disputed'", "low": "t.score<t.target", "failed": "t.fatal", "changed": "t.ai_score IS NOT NULL AND t.ai_score<>t.score"},
		Fields: []Field{f("call_id", "Call", "int").R().O().L(), f("form_id", "Scorecard", "ref").To("qa_forms").R().O().L(), f("agent_id", "Agent", "ref").To("users").RO().L(), f("score", "Score (%)", "num").RO().L(), f("state", "State", "enum").E("open", "done", "disputed").RO().L(), f("reviewer_id", "Checked by", "ref").To("users").RO().L(),
			f("scores", "Points", "json").D(map[string]any{}), f("by_ai", "From the AI", "bool").RO(), f("ai_score", "Score of the AI (%)", "num").RO(), f("fatal", "Failed a question that must not fail", "bool").RO(), f("target", "Good from (%)", "int").RO(),
			f("comment", "Comment", "long"), f("dispute", "What the agent says", "long").RO(), f("answer", "Answer to the agent", "long"), f("created_at", "Scored", "ts").RO().L()},
		After: func(h *hook) error {
			ctx := h.R.Context()
			var crit []criterion
			var scores map[string]*float64
			var agent *int64
			var target int
			var state string
			if err := h.Tx.QueryRow(ctx, "SELECT CASE WHEN $2 THEN q.criteria ELSE coalesce(r.criteria,q.criteria) END,r.scores,coalesce((SELECT t.user_id FROM call_texts t WHERE t.call_id=r.call_id),(SELECT agent_id FROM calls c WHERE c.id=r.call_id)),CASE WHEN $2 THEN q.target ELSE r.target END,r.state FROM qa_reviews r JOIN qa_forms q ON q.id=r.form_id WHERE r.id=$1", h.Row, h.New).Scan(&crit, &scores, &agent, &target, &state); err != nil {
				return badField("scores", "The points are not in the right format.")
			}
			score, fatal, ok := scoreOf(crit, scores)
			if !ok {
				return badField("scores", "Give points for at least one question.")
			}
			if state == "disputed" && h.str("answer") == "" {
				return badField("answer", "The agent does not agree. Write an answer.")
			}
			if state == "disputed" && agent != nil {
				h.Out["tell"] = *agent
			}
			_, err := h.Tx.Exec(ctx, "UPDATE qa_reviews SET score=round($2::numeric,2),fatal=$3,agent_id=$4,reviewer_id=$5,criteria=$6,target=$7,state='done' WHERE id=$1", h.Row, score, fatal, agent, h.ID.User, crit, target)
			return err
		},
		Done: func(h *hook) error {
			if u, ok := h.Out["tell"].(int64); ok {
				var call int64
				h.S.DB.Sys.QueryRow(h.R.Context(), "SELECT call_id FROM qa_reviews WHERE id=$1", h.Row).Scan(&call)
				h.S.tellCall(h.R.Context(), h.ID.Company, u, call, h.ID.Name+" answered you about a score")
				delete(h.Out, "tell")
			}
			return nil
		},
		Before: func(h *hook) error {
			if v := h.str("call_id"); v != "" { // checked under row-level security
				var ok bool
				if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM calls WHERE id=$1::text::bigint", v).Scan(&ok); !ok {
					return badField("call_id", "That call does not exist.")
				}
			}
			return nil
		}})
	define(&Resource{Name: "call_words", Module: speechMod, Label: "Words in calls", One: "word group", Table: "call_words", View: "calls.view", Edit: "settings.edit", Order: "t.name", Empty: "Add words such as “cancel” or “refund”, and see each call in which they were said.",
		Extra: "(SELECT count(*) FROM call_hits h WHERE h.word_id=t.id AND h.at>now()-interval '30 days') AS month,(SELECT max(h.at) FROM call_hits h WHERE h.word_id=t.id) AS last_at",
		Fields: []Field{f("name", "Name", "text").R().L().H("For example: wants to cancel"), f("words", "Words", "tags").R().L().H("One of them is enough. Whole words and short sentences, in every spelling and language that your customers use."),
			f("mode", "Mark a call when", "enum").E("said", "missing").D("said").L(), f("side", "Who says it", "enum").E("any", "customer", "agent").D("any").L(),
			f("queues", "Only these queues", "ints").To("queues"), f("directions", "Only these calls", "tags"), f("tag", "Tag the call", "text").H("The tag is set on every call that is marked."), f("people", "Tell", "ints").To("users").H("They hear about each call right away."), f("active", "In use", "bool").D(true).L(), f("month", "Calls in 30 days", "virtual").RO().L(), f("last_at", "Last time", "virtual").RO()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["words"].(string); ok {
				var l []string
				json.Unmarshal([]byte(v), &l)
				if len(l) == 0 || len(l) > 100 {
					return badField("words", "Add between one and 100 words.")
				}
				for _, w := range l {
					if plainText(w) == "" || len(w) > 200 {
						return badField("words", "“"+cutRunes(w, 30)+"” is not a word.")
					}
				}
			}
			return knownDirections(h)
		}})

	// Columns added after the first version of a table.
	add := func(res string, fs ...Field) { resources[res].Fields = append(resources[res].Fields, fs...) }
	add("contacts", f("score", "Points", "int").D(0).B(-1000, 1000).L())
	add("robocall_templates", f("wa_template_id", "WhatsApp when nobody answers", "ref").To("wa_templates"))
	resources["deals"].Done = func(h *hook) error {
		if h.Vals["stage_id"] == nil {
			return nil
		}
		var kind, title, reason string
		var amount float64
		var contact *int64
		if h.S.DB.Sys.QueryRow(h.R.Context(), "SELECT s.kind,d.title,d.amount::float8,d.contact_id,coalesce((SELECT name FROM lost_reasons r WHERE r.id=d.lost_reason_id),'') FROM deals d JOIN stages s ON s.id=d.stage_id WHERE d.id=$1", h.Row).Scan(&kind, &title, &amount, &contact, &reason) == nil && kind != "open" {
			ev := M{"id": h.Row, "title": title, "amount": amount, "contact_id": contact}
			if reason != "" {
				ev["reason"] = reason
			}
			h.emit("deal."+kind, ev)
		}
		return nil
	}
	resources["contacts"].Done = func(h *hook) error {
		if h.New {
			h.emit("contact.created", M{"id": h.Row, "contact_id": h.Row, "name": h.str("name"), "phone": h.str("phone"), "source": h.str("source")})
		}
		return nil
	}
}

func knownDirections(h *hook) error {
	var l []string
	json.Unmarshal([]byte(h.str("directions")), &l)
	for _, d := range l {
		if !slices.Contains([]string{"inbound", "outbound", "internal"}, d) {
			return badField("directions", "Choose from the list.")
		}
	}
	return nil
}
