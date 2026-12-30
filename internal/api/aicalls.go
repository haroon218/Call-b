package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// phoneMod is what a company needs so that its AI can take calls: the AI, and one module with phone lines.
const phoneMod = "ai+calls|ai+telephony|ai+flows|ai+dialer|ai+robocall"

// sellMod: products, orders and bookings, in the chats of Meta or on the phone.
const sellMod = talkMod + "|" + phoneMod

func aiCallResources() {
	base := resources["ai_agents"]
	base.Where = "t.kind='chat'"
	keep := []Field{}
	for _, n := range []string{"name", "enabled", "about", "instructions", "never", "tone", "language", "intro", "folders", "works", "schedule_id", "can_orders", "can_parcels", "can_details", "can_tags", "tags", "can_ticket", "can_deal", "handover_text", "handover_when", "model_id", "voice", "shop_ids", "service_ids", "can_actions", "action_ids"} {
		keep = append(keep, base.Fields[slices.IndexFunc(base.Fields, func(x Field) bool { return x.Name == n })])
	}
	for i := range keep {
		if keep[i].Name == "handover_text" {
			keep[i].Default = "I connect you with a colleague now. One moment, please."
		}
	}
	define(&Resource{Name: "phone_agents", Label: "Phone agents", One: "phone agent", Table: "ai_agents", Module: phoneMod, View: "ai.edit|aicalls.view|telephony.view|queues.view|orders.view", Edit: "ai.edit", Order: "t.name", Where: "t.kind='phone'", Empty: "A phone agent answers calls with a natural voice. It helps the caller, takes orders and bookings, and connects them with a person when needed.",
		Extra: "(SELECT count(*) FROM ai_calls r WHERE r.agent_id=t.id AND r.started_at>now()-interval '30 days') AS calls_30d,(SELECT count(*) FROM ai_calls r WHERE r.agent_id=t.id AND r.outcome='person' AND r.started_at>now()-interval '30 days') AS person_30d,(SELECT count(*) FROM ai_calls r WHERE r.agent_id=t.id AND r.ended_at IS NULL) AS live,(SELECT string_agg(n.number,', ' ORDER BY n.number) FROM numbers n WHERE n.dest_type='ai' AND n.dest_id=t.id) AS numbers",
		Fields: append(keep, f("kind", "Kind", "text").RO(), f("number", "Internal number", "text").L().H("2 to 6 digits, for example 700. Colleagues dial it, for example to try the agent."),
			f("pace", "Waits for the caller", "enum").E("quick", "normal", "patient").D("normal"), f("interrupt", "The caller may interrupt", "bool").D(true), f("max_minutes", "Longest call (minutes)", "int").D(10).B(1, 60), f("max_calls", "Calls at the same time", "int").D(5).B(1, 200),
			f("person_type", "A person means", "enum").E("queue", "group", "extension", "flow", "number").D("queue"), f("person_id", "Person", "int"), f("person_number", "Phone number", "phone"),
			f("filler", "While it looks something up", "text").D("One moment, please."), f("quiet_text", "When the caller says nothing", "text").D("Are you still there?"), f("bye_text", "Before it hangs up", "text").D("I cannot hear you, so I will hang up now. Goodbye."),
			f("check_caller", "Who may hear about earlier orders", "enum").E("number", "ask").D("number"), f("record", "Record the calls", "bool").D(true)),
		Before: func(h *hook) error {
			if h.New {
				h.Vals["kind"] = "phone"
			}
			if err := base.Before(h); err != nil {
				return err
			}
			if v, ok := h.Vals["number"].(string); ok && v != "" {
				if err := numberFree(h, "ai_agents", v); err != nil {
					return err
				}
			} else if ok {
				h.Vals["number"] = nil
			}
			h.together("ai_agents", "person_type", "person_id", "person_number")
			t := h.str("person_type")
			if t == "number" {
				n := cleanNumber(h.str("person_number"))
				if n == "" || h.S.PBX != nil && h.S.PBX.CheckForward(h.ID.Company, 0, n) != nil {
					return badField("person_number", "This number cannot be called.")
				}
				h.Vals["person_number"], h.Vals["person_id"] = n, nil
			} else if tbl := map[string]string{"queue": "queues", "extension": "extensions", "flow": "flows", "group": "ring_groups"}[t]; tbl != "" && h.str("person_id") != "" {
				var there bool
				if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM "+tbl+" WHERE id=$1::text::bigint", h.str("person_id")).Scan(&there); !there {
					return badField("person_id", "Choose who takes the caller.")
				}
			}
			return nil
		},
		Remove: func(h *hook) error {
			var where string
			h.Tx.QueryRow(h.R.Context(), "SELECT 'The number '||number FROM numbers WHERE dest_type='ai' AND dest_id=$1 UNION ALL SELECT 'The ring group '||name FROM ring_groups WHERE else_type='ai' AND else_id=$1 UNION ALL SELECT 'The WhatsApp number '||a.name FROM wa_lines l JOIN meta_accounts a ON a.id=l.account_id WHERE l.dest_type='ai' AND l.dest_id=$1 LIMIT 1", h.Row).Scan(&where)
			if where != "" {
				return conflict(where + " leads to this agent. Send it somewhere else first.")
			}
			return nil
		}})
	define(&Resource{Name: "ai_calls", Label: "AI calls", One: "call", Table: "ai_calls", Module: phoneMod, View: "aicalls.view", Edit: "ai.edit", NoCreate: true, NoDelete: true, Search: []string{"phone", "name", "summary", "topic"}, Order: "t.id DESC", Empty: "Every call that the AI answers or makes appears here, with everything that was said.",
		Extra: "t.reason,t.summary,t.wait_ms,t.price::float8,t.currency,t.live,(SELECT coalesce(nullif(o.external_number,''),'C'||o.id) FROM chat_orders o WHERE o.call_id=t.call_id ORDER BY o.id DESC LIMIT 1) AS order_number",
		Fields: []Field{f("call_id", "Call", "int").RO(), f("name", "Name", "text").RO().L(), f("phone", "Phone", "phone").RO().L(), f("agent_id", "Agent", "ref").To("phone_agents").RO(), f("agent", "Agent", "text").RO().L(), f("direction", "Direction", "enum").E("inbound", "outbound", "internal").RO(), f("task", "About", "text").RO().L(), f("topic", "Subject", "text").RO().L(),
			f("outcome", "Result", "enum").E("done", "person", "left", "fail").RO().L(), f("mood", "Mood", "enum").E("happy", "neutral", "unhappy").RO().L(), f("seconds", "Length", "num").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO(), f("conversation_id", "Conversation", "int").RO(), f("started_at", "Started", "ts").RO().L(), f("ended_at", "Ended", "ts").RO()}})
}

func (s *Server) aiCallRoutes() {
	h := s.handle
	h("GET /api/ai-calls/live", "aicalls.view", s.aiCallsLive)
	h("GET /api/ai-calls/{id}", "aicalls.view", s.aiCallGet)
	h("GET /api/phone-agents/state", "ai.edit|aicalls.view", s.phoneState)
}

// aiCallsLive lists the calls of this moment with the last words.
func (s *Server) aiCallsLive(r *http.Request, id *Ident) (any, error) {
	var out json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, "SELECT t.id,t.call_id,t.agent,t.agent_id,t.name,t.phone,t.direction,t.task,t.started_at,t.contact_id,(SELECT coalesce(json_agg(x ORDER BY x.id),'[]') FROM (SELECT id,at,who,text,cut FROM ai_call_lines l WHERE l.ai_call_id=t.id AND who IN ('caller','ai') ORDER BY id DESC LIMIT 4) x) AS lines FROM ai_calls t WHERE t.ended_at IS NULL ORDER BY t.id")
		return
	})
	return out, err
}

func (s *Server) aiCallGet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx, out := r.Context(), M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["call"], err = db.One(ctx, tx, `SELECT t.id,t.call_id,t.agent,t.agent_id,t.name,t.phone,t.direction,t.task,t.started_at,t.ended_at,t.seconds,t.outcome,t.reason,t.summary,t.topic,t.mood,t.questions,t.answers,t.cuts,t.wait_ms,t.tools,t.live,t.price::float8,t.currency,t.contact_id,t.replies,t.result AS decided,t.note,t.campaign_id,(SELECT name FROM campaigns k WHERE k.id=t.campaign_id) AS campaign,c.status,c.result,c.via,c.order_id,(SELECT name FROM users u WHERE u.id=c.agent_id) AS person,c.talk_seconds
			FROM ai_calls t JOIN calls c ON c.id=t.call_id WHERE t.id=$1`, n); err != nil {
			return
		}
		if out["lines"], err = db.List(ctx, tx, "SELECT id,at,who,text,cut,ms FROM ai_call_lines WHERE ai_call_id=$1 ORDER BY id", n); err != nil {
			return
		}
		if id.Can("recordings.listen") {
			if out["recordings"], err = db.List(ctx, tx, "SELECT r.id,r.seconds FROM recordings r JOIN ai_calls t ON t.call_id=r.call_id WHERE t.id=$1 ORDER BY r.id", n); err != nil {
				return
			}
		}
		out["orders"], err = db.List(ctx, tx, "SELECT o.id,o.kind,coalesce(nullif(o.external_number,''),'C'||o.id) AS number,o.amount::float8,o.currency,o.status,o.items,o.starts_at,s.name AS service FROM chat_orders o LEFT JOIN chat_services s ON s.id=o.service_id JOIN ai_calls t ON t.call_id=o.call_id WHERE t.id=$1 ORDER BY o.id", n)
		return
	})
	return out, err
}

// phoneState says what is still missing before the AI can take calls.
func (s *Server) phoneState(r *http.Request, id *Ident) (any, error) {
	ctx, out := r.Context(), []M{}
	add := func(key string, err error) error {
		m := M{"key": key, "ok": err == nil}
		if err != nil {
			e := aiErr(err)
			m["why"] = e.Error()
		}
		out = append(out, m)
		return nil
	}
	_, err := s.aiGate(ctx, id.Company, 0, 1)
	add("think", err)
	for _, job := range []string{"hear", "speak"} {
		_, err = s.voiceGate(ctx, id.Company, job, 1)
		add(job, err)
	}
	price, currency, left := s.phonePrice(ctx, id.Company)
	if price > 0 {
		var err error
		if left < price {
			err = conflict("The balance is used up. Top it up, or callers go straight to a person.")
		}
		add("balance", err)
	}
	return M{"checks": out, "price": price, "currency": currency}, nil
}

// aiCallsBroken closes calls that were running when the program stopped.
func (s *Server) aiCallsBroken(ctx context.Context) {
	s.DB.Sys.Exec(ctx, "UPDATE ai_calls SET ended_at=now(),outcome='fail',reason='The system was restarted during the call.' WHERE ended_at IS NULL")
}

func aiCallsReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = " t.started_at>=$1 AND t.started_at<$2 AND t.ended_at IS NOT NULL "
	one("totals", "SELECT count(*) AS calls,count(*) FILTER (WHERE outcome='done') AS done,count(*) FILTER (WHERE outcome='person') AS person,count(*) FILTER (WHERE outcome='left') AS left_calls,count(*) FILTER (WHERE outcome='fail') AS failed,round(coalesce(sum(seconds),0)/60.0)::int AS minutes,coalesce(avg(seconds),0)::int AS avg_seconds,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY wait_ms) FILTER (WHERE wait_ms>0),0)::int AS wait_ms,coalesce(sum(price),0)::float8 AS price,coalesce(max(currency),'') AS currency,(SELECT count(*) FROM chat_orders o WHERE o.call_id IS NOT NULL AND o.created_at>=$1 AND o.created_at<$2) AS orders FROM ai_calls t WHERE"+in, sp.from, sp.to)
	list("series", grid("count(x.id) FILTER (WHERE x.outcome='done') AS done,count(x.id) FILTER (WHERE x.outcome='person') AS person,count(x.id) FILTER (WHERE x.outcome IN ('left','fail')) AS other", "ai_calls", "started_at", " AND x.ended_at IS NOT NULL"), sp.from, sp.to, sp.tz)
	list("rows", "SELECT coalesce(nullif(t.agent,''),'Deleted') AS name,count(*) AS calls,count(*) FILTER (WHERE outcome='done') AS done,count(*) FILTER (WHERE outcome='person') AS person,coalesce(avg(seconds),0)::int AS avg_seconds,coalesce(avg(wait_ms) FILTER (WHERE wait_ms>0),0)::int AS wait_ms,count(*) FILTER (WHERE mood='unhappy') AS unhappy,sum(price)::float8 AS price FROM ai_calls t WHERE"+in+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("topics", "SELECT topic AS name,count(*) AS n FROM ai_calls t WHERE topic<>'' AND"+in+"GROUP BY 1 ORDER BY 2 DESC,1 LIMIT 10", sp.from, sp.to)
	list("moods", "SELECT mood AS name,count(*) AS n FROM ai_calls t WHERE mood<>'' AND"+in+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("reasons", "SELECT reason AS name,count(*) AS n FROM ai_calls t WHERE outcome='person' AND reason<>'' AND"+in+"GROUP BY 1 ORDER BY 2 DESC,1 LIMIT 10", sp.from, sp.to)
	list("hours", "SELECT extract(hour FROM started_at AT TIME ZONE $3)::int AS hour,count(*) AS n FROM ai_calls t WHERE"+in+"GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	list("sales", "SELECT coalesce(s.name,'Deleted') AS name,count(*) AS n,coalesce(sum("+atHome("o")+"),0)::float8 AS amount,max(home_currency(o.company_id)) AS currency FROM chat_orders o LEFT JOIN chat_services s ON s.id=o.service_id WHERE o.call_id IS NOT NULL AND o.created_at>=$1 AND o.created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
}
