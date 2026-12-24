package api

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/haroon218/call-b/internal/flow"
)

var automationActions = []string{"add_tag", "set_stage", "create_task", "create_deal", "create_ticket", "add_to_campaign", "send_template", "notify", "add_score", "start_sequence", "send_email"}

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
			return nil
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
		Extra:  "t.public_id, t.submissions",
		Fields: []Field{f("name", "Name", "text").R().L(), f("fields", "Fields", "json").D([]any{"name", "phone", "email"}), f("tag", "Add tag", "text"), f("owner_id", "Owner", "ref").To("users").L(), f("campaign_id", "Call at once in", "ref").To("campaigns").L(), f("redirect_url", "Then open", "text"), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error { return httpURL("redirect_url", h.str("redirect_url")) }})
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
		Fields: []Field{f("name", "Name", "text").R().L(), f("criteria", "Questions", "json").D([]any{}).H("Each question has a label and the most points it can give."), f("active", "In use", "bool").D(true).L()}})
	define(&Resource{Name: "qa_reviews", Module: "reports", Label: "Reviews", One: "review", Table: "qa_reviews", View: "calls.view", Edit: "recordings.listen", Empty: "No calls scored yet.",
		Fields: []Field{f("call_id", "Call", "int").R().O().L(), f("form_id", "Scorecard", "ref").To("qa_forms").R().O().L(), f("agent_id", "Agent", "ref").To("users").RO().L(), f("reviewer_id", "Reviewer", "ref").To("users").RO().L(), f("scores", "Points", "json").D(map[string]any{}), f("score", "Score (%)", "num").RO().L(), f("comment", "Comment", "long"), f("created_at", "Scored", "ts").RO().L()},
		After: func(h *hook) error {
			ctx := h.R.Context()
			var crit []struct {
				Label string  `json:"label"`
				Max   float64 `json:"max"`
			}
			var scores map[string]float64
			var agent *int64
			if err := h.Tx.QueryRow(ctx, "SELECT q.criteria,r.scores,(SELECT agent_id FROM calls c WHERE c.id=r.call_id) FROM qa_reviews r JOIN qa_forms q ON q.id=r.form_id WHERE r.id=$1", h.Row).Scan(&crit, &scores, &agent); err != nil {
				return badField("scores", "The points are not in the right format.")
			}
			got, all := 0.0, 0.0
			for i, c := range crit {
				got += min(max(scores[strconv.Itoa(i)], 0), c.Max)
				all += c.Max
			}
			if all == 0 {
				return badField("form_id", "This scorecard has no questions.")
			}
			_, err := h.Tx.Exec(ctx, "UPDATE qa_reviews SET score=round($2::numeric,2), agent_id=$3, reviewer_id=$4 WHERE id=$1", h.Row, 100*got/all, agent, h.ID.User)
			return err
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
	define(&Resource{Name: "shifts", Label: "Shifts", One: "shift", Table: "shifts", View: "", Edit: "floor.control", Order: "t.starts_at DESC", Empty: "Plan who works when.",
		Before: func(h *hook) error {
			a, e1 := time.Parse(time.RFC3339, h.str("starts_at"))
			b, e2 := time.Parse(time.RFC3339, h.str("ends_at"))
			if e1 == nil && e2 == nil && !b.After(a) {
				return badField("ends_at", "The end must be after the start.")
			}
			return nil
		},
		Extra:  `(SELECT round(100*least(1,coalesce(sum(extract(epoch FROM least(coalesce(l.ended_at,now()),t.ends_at)-greatest(l.started_at,t.starts_at))),0)/greatest(1,extract(epoch FROM least(now(),t.ends_at)-t.starts_at)))) FROM agent_state_log l WHERE l.user_id=t.user_id AND l.state NOT IN ('offline','break') AND l.started_at<t.ends_at AND coalesce(l.ended_at,now())>t.starts_at AND t.starts_at<now()) AS adherence`,
		Fields: []Field{f("user_id", "Person", "ref").To("users").R().L(), f("starts_at", "Starts", "ts").R().L(), f("ends_at", "Ends", "ts").R().L(), f("adherence", "Worked so far (%)", "virtual").RO().L(), f("note", "Note", "text").L()}})

	// Columns added after the first version of a table.
	add := func(res string, fs ...Field) { resources[res].Fields = append(resources[res].Fields, fs...) }
	add("contacts", f("score", "Score", "int").D(0).B(-1000, 1000).L())
	add("campaigns", f("recycle", "Wait by result (minutes)", "json").D(map[string]any{}).H("For example busy after 10, no_answer after 120."), f("machine_audio_id", "Message for answering machines", "ref").To("audio_files").When("amd=true"), f("local_presence", "Use the caller ID closest to the customer's number", "bool").D(false),
		f("agent_wait_seconds", "Wait for an agent (seconds)", "int").D(10).B(1, 60).When("mode=progressive|power|predictive").H("Then the person hears that nobody is free. The United States ask for 2 seconds: agents must answer at once."))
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
			h.S.Emit(h.ID.Company, "deal."+kind, ev)
		}
		return nil
	}
	resources["contacts"].Done = func(h *hook) error {
		if h.New {
			h.S.Emit(h.ID.Company, "contact.created", M{"id": h.Row, "contact_id": h.Row, "name": h.str("name"), "phone": h.str("phone"), "source": h.str("source")})
		}
		return nil
	}
}
