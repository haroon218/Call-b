package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/jackc/pgx/v5"
)

// Marketing: groups of customers, broadcasts, message series, and which of them brought sales.

const recipientStats = `(SELECT json_build_object('total',count(*),'pending',count(*) FILTER (WHERE status='pending'),'later',count(*) FILTER (WHERE status='pending' AND retry_at>now()),'sent',count(*) FILTER (WHERE status NOT IN ('pending','failed','skipped')),'delivered',count(*) FILTER (WHERE status IN ('delivered','read','replied')),
	'read',count(*) FILTER (WHERE status IN ('read','replied')),'clicked',count(clicked_at),'replied',count(*) FILTER (WHERE status='replied'),'failed',count(*) FILTER (WHERE status='failed'),'skipped',count(*) FILTER (WHERE status='skipped')) FROM wa_recipients x WHERE x.%s=t.id) AS stats`

func growthResources() {
	define(&Resource{Name: "segments", Module: "meta|outreach", Label: "Customer groups", One: "customer group", Table: "segments", View: "meta.edit|outreach.view", Edit: "meta.edit|outreach.edit", Search: []string{"name"}, Order: "t.name", Empty: "Describe a group once, for example people who bought twice. It stays up to date by itself.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "What it is for", "text").L(), f("match", "People match", "enum").E("all", "any").D("all"), f("rules", "Rules", "json").D([]any{}), f("created_at", "Created", "ts").RO()},
		Before: func(h *hook) error {
			v, ok := h.Vals["rules"].(string)
			if !ok {
				return nil
			}
			var rules []segRule
			if json.Unmarshal([]byte(v), &rules) != nil || len(rules) == 0 || len(rules) > 20 {
				return badField("rules", "Add between 1 and 20 rules.")
			}
			_, _, err := segmentWhere("all", rules, 1)
			return err
		}})
	define(&Resource{Name: "wa_broadcasts", Module: "meta", Label: "Broadcasts", One: "broadcast", Table: "wa_broadcasts", View: "meta.edit", Edit: "meta.edit", Search: []string{"name"}, Empty: "Send an approved template to many contacts at once.",
		Extra: fmt.Sprintf(recipientStats, "broadcast_id") + `,t.test_until,t.winner,t.started_at,(SELECT json_build_object('id',c.id,'state',c.state,'answer',c.answer,'at',coalesce(c.at,c.asked_at),'by',(SELECT name FROM users u WHERE u.id=coalesce(c.by_id,c.asked_by))) FROM mkt_checks c WHERE c.kind='broadcast' AND c.ref=t.id ORDER BY c.id DESC LIMIT 1) AS approval,(SELECT p.plan_id FROM mkt_parts p WHERE p.kind='broadcast' AND p.ref=t.id::text) AS plan_id,(SELECT p.name FROM mkt_parts y JOIN mkt_plans p ON p.id=y.plan_id WHERE y.kind='broadcast' AND y.ref=t.id::text) AS plan_name,(SELECT count(*) FROM mkt_held h WHERE h.kind='broadcast' AND h.ref=t.id) AS held,(SELECT json_object_agg(variant,y) FROM (SELECT variant,count(*) FILTER (WHERE status NOT IN ('pending','failed','skipped')) AS sent,count(*) FILTER (WHERE status IN ('read','replied')) AS read,count(clicked_at) AS clicked,count(*) FILTER (WHERE status='replied') AS replied FROM wa_recipients x WHERE x.broadcast_id=t.id AND variant<>'' GROUP BY 1) y) AS variants`,
		Fields: []Field{f("name", "Name", "text").R().L(), f("account_id", "WhatsApp account", "ref").To("meta_accounts").R().O().L(), f("template_id", "Template", "ref").To("wa_templates").R().L(), f("variables", "Values", "json").D([]any{}).H("One for each {{number}}. You can use {{name}}, {{phone}}, {{city}} or {{organization}}."),
			f("segment_id", "Customer group", "ref").To("segments"), f("send_at", "Send at", "ts"), f("from_hour", "Send from", "int").D(0).B(0, 23), f("to_hour", "Send until", "int").D(24).B(0, 24), f("quiet_days", "Leave out people who got an offer in the last days", "int").D(0).B(0, 90),
			f("template_b_id", "Second template", "ref").To("wa_templates"), f("variables_b", "Values of the second template", "json").D([]any{}), f("hold_share", "Leave out, to compare (%)", "int").D(0).B(0, 50), f("test_share", "Test with (%)", "int").D(20).B(1, 100), f("test_hours", "Decide after hours", "int").D(4).B(1, 72), f("test_by", "The winner has more", "enum").E("read", "clicked", "replied").D("read"),
			f("topic_id", "Topic", "ref").To("topics").H("People who do not want this topic are left out."), f("status", "Status", "enum").E("draft", "scheduled", "sending", "paused", "finished").RO().L(), f("created_at", "Created", "ts").RO().L()},
		Before: broadcastRules, After: func(h *hook) error { return h.stillFine("broadcast", "wa_broadcasts", "'scheduled','sending'") }})
	define(&Resource{Name: "wa_recipients", Module: "meta", Label: "Recipients", One: "recipient", Table: "wa_recipients", View: "meta.edit", Edit: "meta.edit", NoCreate: true, Search: []string{"name", "phone"}, Order: "t.id", Empty: "Add recipients from your contacts.",
		Fields: []Field{f("broadcast_id", "Broadcast", "ref").To("wa_broadcasts").RO(), f("sequence_id", "Series", "ref").To("sequences").RO(), f("name", "Name", "text").RO().L(), f("phone", "Phone", "phone").RO().L(), f("status", "Status", "enum").E("pending", "sent", "delivered", "read", "replied", "failed", "skipped").RO().L(), f("clicked_at", "Opened the link", "ts").RO().L(), f("error", "Problem", "text").RO().L()}})
	define(&Resource{Name: "sequences", Module: "meta|outreach", Label: "Message series", One: "message series", Table: "sequences", View: "meta.edit|outreach.edit", Edit: "meta.edit|outreach.edit", Search: []string{"name"}, Order: "t.name", Empty: "Messages that follow each other by themselves, for example after a first order.",
		Extra: fmt.Sprintf(recipientStats, "sequence_id") + `,(SELECT json_build_object('active',count(*) FILTER (WHERE status='active'),'done',count(*) FILTER (WHERE status='done'),'stopped',count(*) FILTER (WHERE status='stopped')) FROM sequence_people p WHERE p.sequence_id=t.id) AS people`,
		Fields: []Field{f("name", "Name", "text").R().L(), f("account_id", "WhatsApp number", "ref").To("meta_accounts").L(), f("enabled", "On", "bool").D(false).L(), f("start_on", "Starts", "enum").E("hand", "event", "group").D("hand").L(), f("event", "Event", "text"), f("conditions", "Only if", "json").D([]any{}), f("segment_id", "Customer group", "ref").To("segments"),
			f("stop_on_reply", "Stop when they answer", "bool").D(true), f("stop_on_order", "Stop when they order", "bool").D(true), f("again_days", "Same person again after days", "int").D(0).B(0, 3650), f("from_hour", "Send from", "int").D(9).B(0, 23), f("to_hour", "Send until", "int").D(21).B(0, 24), f("topic_id", "Topic", "ref").To("topics").H("People who do not want this topic leave the series."), f("steps", "Steps", "json").D([]any{}), f("created_at", "Created", "ts").RO()},
		Before: sequenceRules})
	define(&Resource{Name: "sequence_people", Module: "meta|outreach", Label: "People in series", One: "person", Table: "sequence_people", View: "meta.edit|outreach.edit", Edit: "meta.edit|outreach.edit", NoCreate: true, NoDelete: true, Order: "t.id DESC", Empty: "Nobody is in this series yet.",
		Fields: []Field{f("sequence_id", "Series", "ref").To("sequences").RO(), f("contact_id", "Contact", "ref").To("contacts").RO().L(), f("status", "Status", "enum").E("active", "done", "stopped").RO().L(), f("step", "Next step", "int").RO(), f("next_at", "Next", "ts").RO().L(), f("why", "Why it ended", "text").RO().L(), f("started_at", "Started", "ts").RO().L()}})
}

func (s *Server) growthRoutes() {
	h := s.handle
	h("GET /api/segments", "meta.edit|outreach.view", s.segmentList)
	h("POST /api/segments/preview", "meta.edit|outreach.view|settings.edit", s.segmentPreview)
	h("POST /api/segments/{id}/tag", "meta.edit|outreach.edit", s.segmentTag)
	h("POST /api/meta/broadcasts/{id}/recipients", "meta.edit", s.broadcastFill)
	h("GET /api/meta/broadcasts/{id}/estimate", "meta.edit", s.broadcastEstimate)
	h("POST /api/meta/broadcasts/{id}/again", "meta.edit", s.broadcastAgain)
	h("POST /api/meta/broadcasts/{id}/act/{act}", "meta.edit", s.broadcastAct)
	h("POST /api/sequences/{id}/people", "meta.edit|outreach.edit", s.sequenceAdd)
	h("POST /api/sequences/{id}/people/{person}/stop", "meta.edit|outreach.edit", s.sequenceDrop)
}

// ── customer groups ──

type segRule struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
	Label string `json:"label,omitempty"` // what the panel shows for an id
}

const (
	// Every sale we know of: orders sent in chats, orders of the shops, and won deals.
	salesSQL = `(SELECT company_id,contact_id,created_at AS at,amount,currency FROM chat_orders WHERE status<>'cancelled' AND kind='order' UNION ALL SELECT o.company_id,o.contact_id,o.created_at,o.amount,o.currency FROM orders o WHERE kind='order' AND status<>'cancelled' AND NOT EXISTS (SELECT 1 FROM chat_orders c WHERE c.robo_id=o.id)
		UNION ALL SELECT d.company_id,d.contact_id,coalesce(d.closed_at,d.created_at),d.amount,d.currency FROM deals d JOIN stages g ON g.id=d.stage_id WHERE g.kind='won' UNION ALL SELECT company_id,contact_id,at,amount,currency FROM site_sales WHERE order_id IS NULL
		UNION ALL SELECT b.company_id,b.contact_id,b.sent_at,b.total-b.credited,b.currency FROM bills b WHERE b.kind='invoice' AND b.status IN ('open','paid') AND b.deal_id IS NULL AND b.total>b.credited
		UNION ALL SELECT q.company_id,q.contact_id,coalesce(q.answered_at,q.updated_at),q.value,q.currency FROM quotes q WHERE q.status='accepted' AND q.deal_id IS NULL AND NOT EXISTS (SELECT 1 FROM bills b WHERE b.quote_id=q.id AND b.status IN ('open','paid')))`
	recipientHas = "EXISTS (SELECT 1 FROM wa_recipients x WHERE x.contact_id=k.id AND x.broadcast_id=%s AND %s)"
)

// segmentWhere turns the rules into a condition on contacts k. The values are placeholders that start at $from.
func segmentWhere(match string, rules []segRule, from int) (string, []any, error) {
	parts, args := []string{}, []any{}
	add := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(from+len(args)-1) }
	for i, r := range rules {
		wrong := badField("rules", fmt.Sprintf("Rule %d is not complete.", i+1))
		text := strings.TrimSpace(fmt.Sprint(r.Value))
		if r.Value == nil {
			text = ""
		}
		num := func() (string, bool) {
			n, err := strconv.ParseFloat(text, 64)
			if err != nil || n < 0 || n > 1e12 {
				return "", false
			}
			return add(n) + "::numeric", true
		}
		whole := func() (string, bool) {
			n, err := strconv.ParseInt(text, 10, 64)
			if err != nil || n < 0 {
				return "", false
			}
			return add(n) + "::bigint", true
		}
		not := r.Op == "not"
		sql, ok := "", true
		switch r.Field {
		case "tag":
			sql, ok = add(text)+"::text=ANY(k.tags)", text != ""
		case "city", "organization", "source", "stage":
			col := map[string]string{"stage": "status"}[r.Field]
			col = "k." + first(col, r.Field)
			if ok = text != ""; r.Op == "has" {
				sql = "position(lower(" + add(text) + "::text) IN lower(" + col + "))>0"
			} else {
				sql = "lower(" + col + ")=lower(" + add(text) + "::text)"
			}
		case "owner":
			var n string
			n, ok = whole()
			sql = "coalesce(k.owner_id,0)=" + n
		case "score":
			var n string
			n, ok = num()
			sql = "k.score" + map[bool]string{true: "<", false: ">="}[r.Op == "less"] + n
		case "level":
			ok = slices.Contains([]string{"hot", "warm", "cold"}, text)
			sql = "coalesce((SELECT x.level FROM contact_scores x WHERE x.contact_id=k.id),'cold')=" + add(text) + "::text"
		case "value":
			ok = slices.Contains(valueStages, text)
			sql = "EXISTS (SELECT 1 FROM contact_value x WHERE x.contact_id=k.id AND x.stage=" + add(text) + "::text)"
		case "spent", "orders":
			var n string
			n, ok = num()
			sql = "coalesce((SELECT " + map[string]string{"spent": "sum(" + atHome("y") + ")", "orders": "count(*)"}[r.Field] + " FROM " + salesSQL + " y WHERE y.contact_id=k.id),0)" + map[bool]string{true: "<", false: ">="}[r.Op == "less"] + n
		case "created", "wrote", "ordered", "called":
			var n string
			if n, ok = whole(); !ok {
				break
			}
			since := "now()-make_interval(days=>least(" + n + ",36500)::int)"
			sql = map[string]string{"created": "k.created_at>" + since, "wrote": "EXISTS (SELECT 1 FROM conversations v WHERE v.contact_id=k.id AND v.last_inbound_at>" + since + ")",
				"ordered": "EXISTS (SELECT 1 FROM " + salesSQL + " y WHERE y.contact_id=k.id AND y.at>" + since + ")", "called": "EXISTS (SELECT 1 FROM calls c WHERE c.contact_id=k.id AND c.started_at>" + since + ")"}[r.Field]
			not = r.Op == "before"
		case "got_mail", "opened_mail", "clicked_mail":
			var n string
			if n, ok = whole(); !ok {
				break
			}
			sql = "EXISTS (SELECT 1 FROM outreach_people x JOIN outreach xo ON xo.id=x.outreach_id AND xo.channel='email' WHERE x.contact_id=k.id AND x.turn NOT LIKE 'test%' AND x." + map[string]string{"got_mail": "sent_at", "opened_mail": "opened_at", "clicked_mail": "clicked_at"}[r.Field] + ">now()-make_interval(days=>least(" + n + ",36500)::int))"
			not = r.Op == "before"
		case "channel":
			ok = slices.Contains([]string{"whatsapp", "facebook", "instagram", "telegram", "line", "viber", "web", "own"}, text)
			sql = "EXISTS (SELECT 1 FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.contact_id=k.id AND a.channel=" + add(text) + "::text)"
		case "offers":
			sql = map[string]string{"yes": "k.marketing_on_at IS NOT NULL", "off": "k.marketing_off_at IS NOT NULL", "open": "(k.marketing_on_at IS NULL AND k.marketing_off_at IS NULL)"}[text]
			ok = sql != ""
		case "said_yes":
			sql = map[string]string{"email": "(k.email_on_at IS NOT NULL AND k.email_off_at IS NULL)", "sms": "(k.sms_on_at IS NOT NULL AND k.sms_off_at IS NULL)", "whatsapp": "(k.marketing_on_at IS NOT NULL AND k.marketing_off_at IS NULL)", "push": "EXISTS (SELECT 1 FROM push_people x WHERE x.contact_id=k.id AND x.status='on')", "telegram": "EXISTS (SELECT 1 FROM " + appFrom + " WHERE v.contact_id=k.id AND " + (&outreach{}).appOn() + ")"}[text]
			ok, not = sql != "", r.Op == "not"
		case "topic":
			var n string
			if n, ok = whole(); ok {
				sql = "EXISTS (SELECT 1 FROM topics t LEFT JOIN topic_choices tc ON tc.topic_id=t.id AND tc.contact_id=k.id WHERE t.id=" + n + " AND t.company_id=k.company_id AND coalesce(tc.yes,NOT t.chosen_only))"
				not = r.Op == "not"
			}
		case "visited", "looked", "cart_left":
			var n string
			if n, ok = whole(); !ok {
				break
			}
			since := ">now()-make_interval(days=>least(" + n + ",36500)::int)"
			sql = map[string]string{"visited": "EXISTS (SELECT 1 FROM visitors x WHERE x.contact_id=k.id AND x.last_at" + since + ")", "looked": "EXISTS (SELECT 1 FROM site_events x JOIN visitors v ON v.id=x.visitor_id WHERE v.contact_id=k.id AND x.kind='product' AND x.at" + since + ")",
				"cart_left": "EXISTS (SELECT 1 FROM carts x WHERE x.contact_id=k.id AND x.status='left' AND x.pieces>0 AND x.left_at" + since + ")"}[r.Field]
			not = r.Op == "before"
		case "saw_page", "saw_product":
			ok, not = text != "", r.Op == "not"
			p := add(text)
			sql = "EXISTS (SELECT 1 FROM site_events x JOIN visitors v ON v.id=x.visitor_id WHERE v.contact_id=k.id AND x.kind=" + map[string]string{"saw_page": "'page' AND position(lower(" + p + "::text) IN lower(x.path))>0", "saw_product": "'product' AND position(lower(" + p + "::text) IN lower(x.name))>0"}[r.Field] + ")"
		case "ad":
			sql = "EXISTS (SELECT 1 FROM conversations v WHERE v.contact_id=k.id AND v.ad_at IS NOT NULL)"
			not = text == "no"
		case "broadcast":
			var n string
			n, ok = whole()
			cond := map[string]string{"got": "x.sent_at IS NOT NULL", "read": "x.read_at IS NOT NULL", "unread": "x.sent_at IS NOT NULL AND x.read_at IS NULL", "clicked": "x.clicked_at IS NOT NULL", "unclicked": "x.sent_at IS NOT NULL AND x.clicked_at IS NULL", "replied": "x.replied_at IS NOT NULL", "quiet": "x.sent_at IS NOT NULL AND x.replied_at IS NULL", "not": "x.sent_at IS NOT NULL"}[r.Op]
			ok = ok && cond != ""
			sql = fmt.Sprintf(recipientHas, n, cond)
		case "feedback": // the last answer that they gave
			cond := map[string]string{"good": "a.mood='good'", "mid": "a.mood='mid'", "bad": "a.mood='bad'", "any": "true", "none": "true"}[r.Op]
			which := ""
			if n, err := strconv.ParseInt(text, 10, 64); err == nil && n > 0 {
				which = " AND a.survey_id=" + add(n) + "::bigint"
			}
			ok, not = cond != "", r.Op == "none"
			sql = "coalesce((SELECT " + cond + " FROM survey_answers a WHERE a.contact_id=k.id AND a.done_at IS NOT NULL" + which + " ORDER BY a.done_at DESC LIMIT 1),false)"
		case "event":
			cond := map[string]string{"any": "x.state<>'cancelled'", "came": "x.came_at IS NOT NULL", "missed": "x.state='coming' AND x.came_at IS NULL AND e.ends_at<now()", "waits": "x.state='waiting'", "none": "x.state<>'cancelled'"}[r.Op]
			which := ""
			if n, err := strconv.ParseInt(text, 10, 64); err == nil && n > 0 {
				which = " AND e.id=" + add(n) + "::bigint"
			}
			ok, not = cond != "", r.Op == "none"
			sql = "EXISTS (SELECT 1 FROM mkt_event_people x JOIN mkt_events e ON e.id=x.event_id WHERE x.contact_id=k.id AND " + cond + which + ")"
		case "reward_points", "reward_friends":
			var n string
			n, ok = num()
			sql = "coalesce((SELECT " + map[string]string{"reward_points": "x.balance", "reward_friends": "(SELECT count(*) FROM reward_friends f WHERE f.contact_id=k.id AND f.state='good')"}[r.Field] + " FROM reward_members x WHERE x.contact_id=k.id),0)" + map[bool]string{true: "<", false: ">="}[r.Op == "less"] + n
		case "reward_level":
			var n string
			n, ok = whole()
			sql = "EXISTS (SELECT 1 FROM reward_members x WHERE x.contact_id=k.id AND x.level_id=" + n + ")"
		case "review":
			cond := map[string]string{"any": "true", "good": "x.stars>=4", "bad": "x.stars<=2", "none": "true"}[r.Op]
			ok, not = cond != "", r.Op == "none"
			sql = "EXISTS (SELECT 1 FROM reviews x WHERE x.contact_id=k.id AND " + cond + ")"
		case "area":
			if text == "0" {
				sql = "k.area_id IS NULL"
				break
			}
			var n string
			n, ok = whole()
			sql = "coalesce(k.area_id,0)=" + n
		case "was_visited":
			var n string
			n, ok = whole()
			sql, not = "EXISTS (SELECT 1 FROM field_visits x WHERE x.contact_id=k.id AND x.status='done' AND x.day>current_date-least("+n+",36500)::int)", r.Op == "before"
		case "journey":
			sql, ok = journeyRule(r.Op, text, add)
		case "form", "link", "label", "sequence":
			var n string
			n, ok = whole()
			sql = map[string]string{"form": "EXISTS (SELECT 1 FROM chat_form_answers x WHERE x.contact_id=k.id AND x.form_id=" + n + ")", "link": "EXISTS (SELECT 1 FROM conversations v WHERE v.contact_id=k.id AND v.link_id=" + n + ")",
				"label": "EXISTS (SELECT 1 FROM conversations v WHERE v.contact_id=k.id AND " + n + "::int=ANY(v.labels))", "sequence": "EXISTS (SELECT 1 FROM sequence_people x WHERE x.contact_id=k.id AND x.sequence_id=" + n + ")"}[r.Field]
		default:
			ok = false
		}
		if !ok {
			return "", nil, wrong
		}
		if not {
			sql = "NOT (" + sql + ")"
		}
		parts = append(parts, "("+sql+")")
	}
	if len(parts) == 0 {
		return "true", nil, nil
	}
	return "(" + strings.Join(parts, map[string]string{"any": " OR "}[match]+map[bool]string{true: " AND "}[match != "any"]) + ")", args, nil
}

type segment struct {
	ID          int64
	Name, Match string
	Rules       []segRule
}

func readSegment(ctx context.Context, tx pgx.Tx, id int64) (g segment, err error) {
	err = tx.QueryRow(ctx, "SELECT id,name,match,rules FROM segments WHERE id=$1", id).Scan(&g.ID, &g.Name, &g.Match, &g.Rules)
	return
}

// People who can get an offer on WhatsApp: a number, no "no" to offers, not on the do-not-call list.
const reachable = "length(k.phone_norm) BETWEEN 7 AND 15 AND k.marketing_off_at IS NULL AND NOT EXISTS (SELECT 1 FROM dnc d WHERE d.phone=k.phone_norm)"

// segReach counts the people of a group, and how many can be reached in each way.
type segReach struct {
	People int `json:"people"`
	Reach  int `json:"reach"`
	Email  int `json:"email"`
	SMS    int `json:"sms"`
	Call   int `json:"call"`
	Push   int `json:"push"`
}

func (s *Server) segmentCount(ctx context.Context, tx pgx.Tx, g segment) (n segReach, err error) {
	where, args, err := segmentWhere(g.Match, g.Rules, 1)
	if err != nil {
		return n, err
	}
	_, mails := addressOf("email")
	_, texts := addressOf("sms")
	_, calls := addressOf("call")
	err = tx.QueryRow(ctx, "SELECT count(*),count(DISTINCT k.phone_norm) FILTER (WHERE "+reachable+"),count(DISTINCT lower(trim(k.email))) FILTER (WHERE "+mails+"),count(DISTINCT k.phone_norm) FILTER (WHERE "+texts+"),count(DISTINCT k.phone_norm) FILTER (WHERE "+calls+"),count(*) FILTER (WHERE EXISTS (SELECT 1 FROM push_people x WHERE x.contact_id=k.id AND x.status='on')) FROM contacts k WHERE "+where, args...).Scan(&n.People, &n.Reach, &n.Email, &n.SMS, &n.Call, &n.Push)
	return
}

func (s *Server) segmentList(r *http.Request, id *Ident) (any, error) {
	out := []M{}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), "SELECT id,name,match,rules,about,(SELECT count(*) FROM wa_broadcasts b WHERE b.segment_id=t.id),(SELECT count(*) FROM sequences q WHERE q.segment_id=t.id),(SELECT count(*) FROM outreach o WHERE o.segment_id=t.id) FROM segments t ORDER BY name LIMIT 200")
		if err != nil {
			return err
		}
		type row struct {
			segment
			about            string
			broadcasts, uses int
			camps            int
		}
		list, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (g row, err error) {
			err = x.Scan(&g.ID, &g.Name, &g.Match, &g.Rules, &g.about, &g.broadcasts, &g.uses, &g.camps)
			return
		})
		if err != nil {
			return err
		}
		for _, g := range list {
			n, err := s.segmentCount(r.Context(), tx, g.segment)
			if err != nil {
				return err
			}
			out = append(out, M{"id": g.ID, "name": g.Name, "about": g.about, "match": g.Match, "rules": g.Rules, "people": n.People, "reach": n.Reach, "email": n.Email, "sms": n.SMS, "call": n.Call, "push": n.Push, "campaigns": g.camps, "broadcasts": g.broadcasts, "sequences": g.uses})
		}
		return nil
	})
	return M{"rows": out}, err
}

func (s *Server) segmentPreview(r *http.Request, id *Ident) (any, error) {
	var in segment
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Rules) > 20 {
		return nil, badField("rules", "Add between 1 and 20 rules.")
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		n, err := s.segmentCount(r.Context(), tx, in)
		if err != nil {
			return err
		}
		where, args, _ := segmentWhere(in.Match, in.Rules, 1)
		rows, err := db.List(r.Context(), tx, "SELECT k.id,k.name,k.phone,k.city,"+reachable+" AS reachable FROM contacts k WHERE "+where+" ORDER BY k.id DESC LIMIT 100", args...)
		out["people"], out["reach"], out["email"], out["sms"], out["call"], out["push"], out["rows"] = n.People, n.Reach, n.Email, n.SMS, n.Call, n.Push, rows
		return err
	})
}

func (s *Server) segmentTag(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Tag string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Tag = strings.TrimSpace(in.Tag); in.Tag == "" || len(in.Tag) > 60 {
		return nil, badField("tag", "Write a tag of at most 60 characters.")
	}
	var done int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		g, err := readSegment(r.Context(), tx, n)
		if err != nil {
			return err
		}
		where, args, err := segmentWhere(g.Match, g.Rules, 2)
		if err != nil {
			return err
		}
		t, err := tx.Exec(r.Context(), "UPDATE contacts k SET tags=array_append(k.tags,$1::text) WHERE NOT $1::text=ANY(k.tags) AND "+where, append([]any{in.Tag}, args...)...)
		done = t.RowsAffected()
		return err
	})
	if err == nil {
		s.audit(r, id, "tagged", "segments", n, M{"tag": in.Tag, "people": done})
	}
	return M{"changed": done}, err
}

// ── broadcasts ──

func broadcastRules(h *hook) error {
	ctx := h.R.Context()
	if !h.New {
		var st string
		if err := h.Tx.QueryRow(ctx, "SELECT status FROM wa_broadcasts WHERE id=$1", h.Row).Scan(&st); err != nil {
			return err
		}
		if st == "sending" || st == "finished" {
			for k := range h.Vals {
				if k != "name" {
					return conflict("This broadcast is on its way. Pause it to change it, or create a new one.")
				}
			}
		}
	}
	// The values as they will be saved.
	now := func(k string) (n int64) {
		if v, ok := h.Vals[k]; ok {
			n, _ = strconv.ParseInt(fmt.Sprint(v), 10, 64)
		} else if !h.New {
			h.Tx.QueryRow(ctx, "SELECT coalesce("+k+",0)::bigint FROM wa_broadcasts WHERE id=$1", h.Row).Scan(&n)
		}
		return
	}
	acc := now("account_id")
	for _, k := range []string{"template_id", "template_b_id"} {
		if t := now(k); t != 0 {
			var ok bool
			if h.Tx.QueryRow(ctx, "SELECT account_id=$2 FROM wa_templates WHERE id=$1", t, acc).Scan(&ok); !ok {
				return badField(k, "Choose a template of the same WhatsApp account.")
			}
		}
	}
	if b := now("template_b_id"); b != 0 && b == now("template_id") {
		return badField("template_b_id", "Choose a different template to compare with.")
	}
	return nil
}

func (s *Server) broadcastFill(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Tag, Stage, Phones string
		Segment            int64 `json:"segment_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	var added int64
	erased := []string{}
	cc := s.countryOf(r.Context(), id.Company)
	asked, err := s.erasedBefore(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var st string
		if err := tx.QueryRow(ctx, "SELECT status FROM wa_broadcasts WHERE id=$1", n).Scan(&st); err != nil {
			return err
		}
		if st == "finished" {
			return conflict("This broadcast is finished. Create a new one.")
		}
		if in.Phones != "" {
			for _, p := range regexp.MustCompile(`[\n,;]+`).Split(in.Phones, 20000) {
				if p = NormPhone(p, cc); len(p) >= 7 && len(p) <= 15 {
					if asked(p, "") {
						erased = append(erased, s.mark(id.Company, p))
						continue
					}
					tag, err := tx.Exec(ctx, "INSERT INTO wa_recipients(company_id,broadcast_id,phone,contact_id,name) SELECT $1,$2,$3,(SELECT id FROM contacts WHERE phone_norm=$3 LIMIT 1),coalesce((SELECT name FROM contacts WHERE phone_norm=$3 LIMIT 1),'') WHERE NOT EXISTS (SELECT 1 FROM dnc WHERE phone=$3) AND NOT EXISTS (SELECT 1 FROM contacts WHERE phone_norm=$3 AND (marketing_off_at IS NOT NULL OR NOT wants(contacts,'whatsapp',(SELECT topic_id FROM wa_broadcasts WHERE id=$2)))) ON CONFLICT DO NOTHING", id.Company, n, p)
					if err != nil {
						return err
					}
					added += tag.RowsAffected()
				}
			}
			return nil
		}
		g := segment{Match: "all"}
		if in.Segment != 0 {
			if g, err = readSegment(ctx, tx, in.Segment); err != nil {
				return err
			}
		}
		if in.Tag != "" {
			g.Rules = append(g.Rules, segRule{Field: "tag", Op: "is", Value: in.Tag})
		}
		if in.Stage != "" {
			g.Rules = append(g.Rules, segRule{Field: "stage", Op: "is", Value: in.Stage})
		}
		added, err = fillFrom(ctx, tx, id.Company, n, g)
		return err
	})
	if err == nil {
		s.cameBack(r.Context(), id.Company, erased)
	}
	return M{"added": added, "erased": len(erased)}, err
}

// wantsCast looks at the choice of a contact k for the topic of a broadcast.
func wantsCast(broadcast string) string {
	return " AND wants(k,'whatsapp',(SELECT topic_id FROM wa_broadcasts WHERE id=" + broadcast + "))"
}

// fillFrom adds everyone of a group who may get offers.
func fillFrom(ctx context.Context, tx pgx.Tx, company, broadcast int64, g segment) (int64, error) {
	where, args, err := segmentWhere(g.Match, g.Rules, 3)
	if err != nil {
		return 0, err
	}
	var hold int
	if err = tx.QueryRow(ctx, "SELECT hold_share FROM wa_broadcasts WHERE id=$1", broadcast).Scan(&hold); err != nil {
		return 0, err
	}
	if hold > 0 { // some get nothing, to compare
		if _, err = tx.Exec(ctx, "INSERT INTO mkt_held(company_id,kind,ref,contact_id) SELECT $1::bigint,'broadcast',$2::bigint,k.id FROM contacts k WHERE k.company_id=$1 AND "+reachable+wantsCast("$2")+" AND "+where+" AND in_share(k.id,'broadcast'||$2::bigint,"+strconv.Itoa(hold)+") AND NOT EXISTS (SELECT 1 FROM wa_recipients r WHERE r.broadcast_id=$2 AND r.contact_id=k.id) ON CONFLICT DO NOTHING", append([]any{company, broadcast}, args...)...); err != nil {
			return 0, err
		}
		where += " AND NOT EXISTS (SELECT 1 FROM mkt_held h WHERE h.kind='broadcast' AND h.ref=$2 AND h.contact_id=k.id)"
	}
	tag, err := tx.Exec(ctx, "INSERT INTO wa_recipients(company_id,broadcast_id,phone,contact_id,name) SELECT DISTINCT ON (k.phone_norm) $1::bigint,$2::bigint,k.phone_norm,k.id,k.name FROM contacts k WHERE k.company_id=$1 AND "+reachable+wantsCast("$2")+" AND "+where+" ORDER BY k.phone_norm,k.id ON CONFLICT DO NOTHING", append([]any{company, broadcast}, args...)...)
	return tag.RowsAffected(), err
}

// fillGroup adds the group of a broadcast at the moment it starts, so new members get it too.
func fillGroup(ctx context.Context, tx pgx.Tx, company, broadcast int64) error {
	var seg *int64
	if err := tx.QueryRow(ctx, "SELECT segment_id FROM wa_broadcasts WHERE id=$1", broadcast).Scan(&seg); err != nil || seg == nil {
		return err
	}
	g, err := readSegment(ctx, tx, *seg)
	if err == nil {
		_, err = fillFrom(ctx, tx, company, broadcast, g)
	}
	return err
}

// broadcastEstimate says how many people get it and what Meta will charge, with the prices of the company.
func (s *Server) broadcastEstimate(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var people, soon int
	var rate float64
	var cat, cur string
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var seg *int64
		var quiet int
		if err := tx.QueryRow(ctx, "SELECT b.segment_id,b.quiet_days,lower(t.category),coalesce((a.rates->>lower(t.category))::float8,0),a.rate_currency FROM wa_broadcasts b JOIN wa_templates t ON t.id=b.template_id JOIN meta_accounts a ON a.id=b.account_id WHERE b.id=$1", n).Scan(&seg, &quiet, &cat, &rate, &cur); err != nil {
			return err
		}
		where, args := "false", []any{}
		if seg != nil {
			g, err := readSegment(ctx, tx, *seg)
			if err != nil {
				return err
			}
			if where, args, err = segmentWhere(g.Match, g.Rules, 3); err != nil {
				return err
			}
		}
		if cat != "marketing" {
			quiet = 0
		}
		return tx.QueryRow(ctx, "WITH p AS (SELECT phone FROM wa_recipients WHERE broadcast_id=$1 AND status='pending' UNION SELECT k.phone_norm FROM contacts k WHERE "+reachable+wantsCast("$1")+" AND "+where+" AND NOT EXISTS (SELECT 1 FROM wa_recipients x WHERE x.broadcast_id=$1 AND x.phone=k.phone_norm)) SELECT count(*),count(*) FILTER (WHERE "+gotOffer("p.phone", "$1", "$2")+") FROM p", append([]any{n, quiet}, args...)...).Scan(&people, &soon)
	})
	return M{"people": people, "left_out": soon, "category": cat, "rate": rate, "currency": cur, "cost": float64(people-soon) * rate}, err
}

// gotOffer is true when the phone got another marketing message within the last days.
func gotOffer(phone, broadcast, days string) string {
	return "EXISTS (SELECT 1 FROM wa_recipients q WHERE q.phone=" + phone + " AND q.broadcast_id IS DISTINCT FROM " + broadcast + " AND q.sent_at>now()-make_interval(days=>" + days + "::int))"
}

// broadcastAgain makes a new draft for a part of the people of an old broadcast.
func (s *Server) broadcastAgain(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Who string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	who := map[string][2]string{"unread": {"x.sent_at IS NOT NULL AND x.read_at IS NULL", "not read"}, "read": {"x.read_at IS NOT NULL AND x.replied_at IS NULL", "read, no answer"}, "clicked": {"x.clicked_at IS NOT NULL", "opened the link"}, "unclicked": {"x.read_at IS NOT NULL AND x.clicked_at IS NULL", "read, link not opened"}, "replied": {"x.replied_at IS NOT NULL", "answered"}, "failed": {"x.status='failed'", "not reached"}}[in.Who]
	if who[0] == "" {
		return nil, badField("who", "Choose who gets the next message.")
	}
	var made, people int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := tx.QueryRow(ctx, "INSERT INTO wa_broadcasts(company_id,name,account_id,template_id,variables,from_hour,to_hour) SELECT company_id,left(name,100)||' ('||$2||')',account_id,template_id,variables,from_hour,to_hour FROM wa_broadcasts WHERE id=$1 RETURNING id", n, who[1]).Scan(&made); err != nil {
			return err
		}
		t, err := tx.Exec(ctx, "INSERT INTO wa_recipients(company_id,broadcast_id,phone,contact_id,name) SELECT x.company_id,$2,x.phone,x.contact_id,x.name FROM wa_recipients x LEFT JOIN contacts k ON k.id=x.contact_id WHERE x.broadcast_id=$1 AND k.marketing_off_at IS NULL AND NOT EXISTS (SELECT 1 FROM dnc d WHERE d.phone=x.phone) AND "+who[0], n, made)
		if people = t.RowsAffected(); err == nil && people == 0 {
			err = conflict("There is nobody in this part.")
		}
		return err
	})
	return M{"id": made, "people": people}, err
}

// castBegin sends a broadcast at its time or at once.
func (s *Server) castBegin(ctx context.Context, tx pgx.Tx, company, n int64) error {
	var st, tplA, tplB string
	var same bool
	var at *time.Time
	if err := tx.QueryRow(ctx, "SELECT b.status,t.status,coalesce(u.status,'APPROVED'),t.account_id=b.account_id,b.send_at FROM wa_broadcasts b JOIN wa_templates t ON t.id=b.template_id LEFT JOIN wa_templates u ON u.id=b.template_b_id WHERE b.id=$1", n).Scan(&st, &tplA, &tplB, &same, &at); err != nil {
		return err
	}
	switch {
	case st == "sending" || st == "finished":
		return conflict("This broadcast was sent already.")
	case tplA != "APPROVED" || tplB != "APPROVED":
		return conflict("Meta has not approved this template yet.")
	case !same:
		return conflict("The template belongs to another WhatsApp account.")
	}
	if err := fillGroup(ctx, tx, company, n); err != nil {
		return err
	}
	var waiting int
	if tx.QueryRow(ctx, "SELECT count(*) FROM wa_recipients WHERE broadcast_id=$1 AND status='pending'", n).Scan(&waiting); waiting == 0 {
		return conflict("Add recipients first.")
	}
	st = "sending"
	if at != nil && at.After(time.Now()) {
		st = "scheduled"
	}
	_, err := tx.Exec(ctx, "UPDATE wa_broadcasts SET status=$2,started_at=CASE WHEN $2='sending' THEN coalesce(started_at,now()) ELSE started_at END WHERE id=$1", n, st)
	return err
}

func (s *Server) broadcastAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	act := r.PathValue("act")
	if act == "send" {
		if wait, err := s.askFirst(r, id, "broadcast", n); err != nil || wait {
			return M{"waiting": wait}, err
		}
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		switch act {
		case "send":
			return s.castBegin(ctx, tx, id.Company, n)
		case "pause":
			_, err := tx.Exec(ctx, "UPDATE wa_broadcasts SET status='paused' WHERE id=$1 AND status IN ('sending','scheduled')", n)
			return err
		}
		return notFound()
	})
	if err == nil {
		s.audit(r, id, act, "wa_broadcasts", n, nil)
	}
	return nil, err
}

// openHours says whether messages may go out now. The same hour twice means the whole day.
func openHours(now time.Time, from, to int) bool {
	h := now.Hour()
	if from%24 == to%24 {
		return true
	}
	if from < to {
		return h >= from && h < to
	}
	return h >= from || h < to
}

// tryLater puts a message that WhatsApp held back for this person into the queue again, a day later and at most three times.
func (s *Server) tryLater(ctx context.Context, company int64, ext, why string) {
	var b int64
	if s.DB.Sys.QueryRow(ctx, "UPDATE wa_recipients SET status='pending',error=$3,external_id=NULL,sent_at=NULL,tries=tries+1,retry_at=now()+interval '25 hours',updated_at=now() WHERE company_id=$1 AND external_id=$2 AND broadcast_id IS NOT NULL AND tries<2 AND status='sent' RETURNING broadcast_id", company, ext, why).Scan(&b) == nil {
		s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts SET status='sending' WHERE id=$1 AND status='finished'", b)
	}
}

// clicked marks the message whose link was opened.
func (s *Server) clicked(ctx context.Context, code string) {
	var company int64
	var phone, link string
	var contact *int64
	if s.DB.Sys.QueryRow(ctx, "SELECT l.company_id,l.phone,l.url,(SELECT id FROM contacts k WHERE k.company_id=l.company_id AND k.phone_norm=l.phone LIMIT 1) FROM short_links l WHERE l.code=$1", code).Scan(&company, &phone, &link, &contact) != nil {
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE wa_recipients r SET clicked_at=coalesce(r.clicked_at,now()),read_at=coalesce(r.read_at,now()) FROM short_links l WHERE l.code=$1 AND l.external_id<>'' AND r.external_id=l.external_id AND r.company_id=l.company_id", code)
	s.Emit(company, "link.clicked", M{"contact_id": contact, "phone": phone, "url": link})
}

type castJob struct {
	ID, Company, Template int64
	Vars                  []string
	TemplateB             *int64
	VarsB                 []string
	Share, Hours          int
	By, Winner            string
	Until                 *time.Time
	From, To, Quiet       int
	Zone                  string
}

func (s *Server) broadcastTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,company_id FROM wa_broadcasts WHERE status='scheduled' AND send_at<=now()")
	if err != nil {
		return
	}
	due, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ ID, Company int64 }])
	for _, d := range due {
		if err := s.DB.Tenant(ctx, d.Company, func(tx pgx.Tx) error {
			if err := fillGroup(ctx, tx, d.Company, d.ID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE wa_broadcasts SET status='sending',started_at=coalesce(started_at,now()) WHERE id=$1", d.ID)
			return err
		}); err != nil {
			slog.Error("broadcast start", "id", d.ID, "err", err)
			s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts SET status='paused' WHERE id=$1", d.ID)
		}
	}
	rows, err = s.DB.Sys.Query(ctx, "SELECT b.id,b.company_id,b.template_id,b.variables,b.template_b_id,b.variables_b,b.test_share,b.test_hours,b.test_by,b.winner,b.test_until,b.from_hour,b.to_hour,b.quiet_days,c.timezone FROM wa_broadcasts b JOIN companies c ON c.id=b.company_id AND c.status<>'suspended' WHERE b.status='sending'")
	if err != nil {
		return
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[castJob])
	if err != nil {
		slog.Error("broadcasts", "err", err)
		return
	}
	for _, j := range jobs {
		s.cast(ctx, j)
	}
}

// split chooses who gets which template, and the winner once the test is over. It returns false while the rest waits for the winner.
func (s *Server) split(ctx context.Context, j *castJob) bool {
	if j.TemplateB == nil || j.Winner != "" {
		return true
	}
	var none, testing, rest int
	if s.DB.Sys.QueryRow(ctx, "SELECT count(*) FILTER (WHERE variant<>''),count(*) FILTER (WHERE variant<>'' AND status='pending' AND (retry_at IS NULL OR retry_at<=now())),count(*) FILTER (WHERE variant='' AND status='pending') FROM wa_recipients WHERE broadcast_id=$1", j.ID).Scan(&none, &testing, &rest) != nil {
		return false
	}
	if none == 0 {
		s.DB.Sys.Exec(ctx, "UPDATE wa_recipients r SET variant=CASE WHEN o.n%2=0 THEN 'b' ELSE 'a' END FROM (SELECT id,row_number() OVER (ORDER BY random()) AS n,count(*) OVER () AS t FROM wa_recipients WHERE broadcast_id=$1 AND status='pending') o WHERE o.id=r.id AND o.n<=greatest(2,ceil(o.t*$2::numeric/100))", j.ID, j.Share)
		return true
	}
	if testing > 0 {
		return true
	}
	if rest == 0 { // everyone was in the test: nothing left to decide
		return true
	}
	if j.Until == nil {
		s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts SET test_until=now()+make_interval(hours=>$2) WHERE id=$1", j.ID, j.Hours)
		s.Hub.ToPerm(j.Company, "meta.edit", "broadcast", M{"id": j.ID})
		return false
	}
	if time.Now().Before(*j.Until) {
		return false
	}
	col := map[string]string{"read": "read_at", "clicked": "clicked_at", "replied": "replied_at"}[j.By]
	s.DB.Sys.QueryRow(ctx, "SELECT variant FROM wa_recipients WHERE broadcast_id=$1 AND variant<>'' GROUP BY variant ORDER BY count("+col+")::float8/greatest(1,count(sent_at)) DESC,variant LIMIT 1", j.ID).Scan(&j.Winner)
	j.Winner = first(j.Winner, "a")
	s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts SET winner=$2 WHERE id=$1", j.ID, j.Winner)
	s.DB.Sys.Exec(ctx, "UPDATE wa_recipients SET variant=$2 WHERE broadcast_id=$1 AND variant='' AND status='pending'", j.ID, j.Winner)
	return true
}

func (s *Server) cast(ctx context.Context, j castJob) {
	pause := func(why string) {
		s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts SET status='paused' WHERE id=$1", j.ID)
		s.Hub.ToPerm(j.Company, "meta.edit", "notice", M{"text": "Broadcast paused: " + why, "kind": "error"})
	}
	if zone, err := time.LoadLocation(j.Zone); err == nil && !openHours(time.Now().In(zone), j.From, j.To) {
		return
	}
	if !s.split(ctx, &j) {
		return
	}
	tpls := map[string]*tpl{}
	for v, id := range map[string]*int64{"": &j.Template, "a": &j.Template, "b": j.TemplateB} {
		if id == nil {
			continue
		}
		t, err := s.template(ctx, j.Company, *id)
		if err != nil || t.Status != "APPROVED" {
			pause("the template is not approved")
			return
		}
		tpls[v] = t
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", tpls[""].Account)
	if err != nil {
		pause("the WhatsApp account is switched off")
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE wa_recipients r SET status='skipped',error='Got enough offers lately.' WHERE r.id = ANY(ARRAY(SELECT x.id FROM wa_recipients x WHERE x.broadcast_id=$1 AND x.status='pending' AND (x.retry_at IS NULL OR x.retry_at<=now()) AND ($2 OR x.variant<>'') ORDER BY x.id LIMIT 60)) AND r.contact_id IS NOT NULL AND NOT may_touch(r.company_id,r.contact_id)", j.ID, j.TemplateB == nil)
	s.DB.Sys.Exec(ctx, "UPDATE wa_recipients r SET status='skipped',error='Does not want this now.' FROM contacts k,wa_broadcasts b WHERE k.id=r.contact_id AND b.id=r.broadcast_id AND b.id=$1 AND r.status='pending' AND (r.retry_at IS NULL OR r.retry_at<=now()) AND NOT wants(k,'whatsapp',b.topic_id)", j.ID)
	rows, err := s.DB.Sys.Query(ctx, "SELECT r.id,r.phone,r.name,coalesce(k.email,''),coalesce(k.city,''),coalesce(k.organization,''),r.variant FROM wa_recipients r LEFT JOIN contacts k ON k.id=r.contact_id WHERE r.broadcast_id=$1 AND r.status='pending' AND (r.retry_at IS NULL OR r.retry_at<=now()) AND ($2 OR r.variant<>'') ORDER BY r.id LIMIT 60", j.ID, j.TemplateB == nil)
	if err != nil {
		return
	}
	type person struct {
		ID                                      int64
		Phone, Name, Email, City, Orga, Variant string
	}
	ps, err := pgx.CollectRows(rows, pgx.RowToStructByPos[person])
	if err != nil {
		return
	}
	if len(ps) == 0 {
		if tag, _ := s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts b SET status='finished' WHERE id=$1 AND status='sending' AND NOT EXISTS (SELECT 1 FROM wa_recipients r WHERE r.broadcast_id=b.id AND r.status='pending')", j.ID); tag.RowsAffected() > 0 {
			s.Hub.ToPerm(j.Company, "meta.edit", "broadcast", M{"id": j.ID})
		}
		return
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	slow, sem := "", make(chan struct{}, 10)
	for _, p := range ps {
		sem <- struct{}{}
		mu.Lock()
		halt := slow != ""
		mu.Unlock()
		if halt {
			<-sem
			break
		}
		wg.Go(func() {
			defer safe.Catch()

			defer func() { <-sem }()
			end := func(status, why string) {
				s.DB.Sys.Exec(ctx, "UPDATE wa_recipients SET status=$2,error=$3,updated_at=now() WHERE id=$1", p.ID, status, why)
			}
			t, values := tpls[p.Variant], j.Vars
			if p.Variant == "b" {
				values = j.VarsB
			}
			if j.Quiet > 0 && t.Category == "MARKETING" {
				var had bool
				if s.DB.Sys.QueryRow(ctx, "SELECT "+gotOffer("$1", "$2::bigint", "$3")+" AND true", p.Phone, j.ID, j.Quiet).Scan(&had); had {
					end("skipped", fmt.Sprintf("Got another message in the last %d days.", j.Quiet))
					return
				}
			}
			vars := []string{}
			for _, v := range values {
				vars = append(vars, flow.Fill(v, map[string]string{"name": p.Name, "phone": p.Phone, "email": p.Email, "city": p.City, "organization": p.Orga}))
			}
			ext, err := s.sendTpl(ctx, a, t, p.Phone, vars, nil)
			var g *graphErr
			if errors.As(err, &g) && g.limited() {
				mu.Lock()
				slow = g.Error()
				mu.Unlock()
				return // still pending: goes out later
			}
			if errors.Is(err, errOptedOut) {
				end("skipped", "Does not want offers.")
				return
			}
			if err != nil {
				end("failed", err.Error())
				return
			}
			s.DB.Sys.Exec(ctx, "UPDATE wa_recipients SET status='sent',external_id=$2,error='',sent_at=now(),updated_at=now() WHERE id=$1", p.ID, ext)
			if err := s.logOut(ctx, a, p.Phone, p.Name, t.fill(vars), "template", ext, s.tplMedia(ctx, t), nil); err != nil {
				slog.Error("broadcast log", "err", err)
			}
		})
	}
	wg.Wait()
	if slow != "" {
		s.DB.Sys.Exec(ctx, "UPDATE wa_broadcasts SET status='scheduled',send_at=now()+interval '5 minutes' WHERE id=$1 AND status='sending'", j.ID)
		s.Hub.ToPerm(j.Company, "meta.edit", "notice", M{"text": "Broadcast waits 5 minutes. " + slow})
	}
	s.Hub.ToPerm(j.Company, "meta.edit", "broadcast", M{"id": j.ID})
}

// ── message series ──

type seqStep struct {
	Wait int    `json:"wait"`
	Unit string `json:"unit"` // minutes, hours or days
	Only string `json:"only"` // who goes on: "", read, unread, clicked, unclicked, by the last message
	action
}

func (x seqStep) delay() time.Duration {
	return time.Duration(x.Wait) * map[string]time.Duration{"minutes": time.Minute, "hours": time.Hour, "days": 24 * time.Hour}[x.Unit]
}

var seqActions = append([]string{"text", "stop"}, slices.DeleteFunc(slices.Clone(automationActions), func(a string) bool { return a == "start_sequence" || a == "team_chat" })...)

func sequenceRules(h *hook) error {
	ctx := h.R.Context()
	if v, ok := h.Vals["steps"].(string); ok {
		var steps []seqStep
		if json.Unmarshal([]byte(v), &steps) != nil || len(steps) == 0 || len(steps) > 30 {
			return badField("steps", "Add between 1 and 30 steps.")
		}
		for i, x := range steps {
			no := func(why string) error { return badField("steps", fmt.Sprintf("Step %d: %s", i+1, why)) }
			switch {
			case !slices.Contains(seqActions, x.Type):
				return no("choose what happens.")
			case !slices.Contains([]string{"minutes", "hours", "days"}, x.Unit) || x.Wait < 0 || x.delay() > 366*24*time.Hour:
				return no("wait at most one year.")
			case !slices.Contains([]string{"", "read", "unread", "clicked", "unclicked"}, x.Only):
				return no("unknown condition.")
			case (x.Type == "send_template" || x.Type == "text") && !h.ID.moduleOn("meta"):
				return no("WhatsApp is not part of your plan.")
			case (x.Type == "send_sms" || x.Type == "send_push" || x.Type == "robo_call") && !h.ID.moduleOn(smsMod):
				return no("SMS, notifications and robo calls are not part of your plan.")
			case x.Type == "send_telegram" && !h.ID.moduleOn(appsMod):
				return no("Telegram is not part of your plan.")
			case x.Type == "send_template" && x.Template == 0:
				return no("choose a template.")
			case x.mailProblem() != nil:
				return no(x.mailProblem().Error())
			case x.Type == "text" && (strings.TrimSpace(x.Text) == "" || len([]rune(x.Text)) > 1000):
				return no("write a text of at most 1000 characters.")
			}
			if couponWord.MatchString(x.Text+x.Subject+strings.Join(x.Vars, " ")) && x.Coupon == 0 {
				return no("choose the coupon for {{coupon}}.")
			}
			if x.Coupon != 0 {
				var ok bool
				if h.Tx.QueryRow(ctx, "SELECT true FROM coupons WHERE id=$1", x.Coupon).Scan(&ok) != nil {
					return no("this coupon does not exist any more.")
				}
			}
			if x.Type == "send_document" {
				var ok bool
				if x.Paper == 0 || h.Tx.QueryRow(ctx, "SELECT true FROM papers WHERE id=$1 AND template", x.Paper).Scan(&ok) != nil {
					return no("choose a document template.")
				}
				if !slices.Contains([]string{"", "email", "sms", "chat"}, x.Way) {
					return no("choose how the document goes out.")
				}
			}
			if x.Type == "send_template" {
				var ok bool
				acc, given := h.Vals["account_id"]
				if !given {
					h.Tx.QueryRow(ctx, "SELECT account_id FROM sequences WHERE id=$1", h.Row).Scan(&acc)
				}
				if h.Tx.QueryRow(ctx, "SELECT account_id=$2::text::bigint FROM wa_templates WHERE id=$1", x.Template, fmt.Sprint(acc)).Scan(&ok); !ok {
					return no("choose a template of the same WhatsApp number.")
				}
			}
		}
	}
	if on, ok := h.Vals["start_on"]; ok && on == "event" {
		if e := h.str("event"); e != "" && !slices.Contains(WebhookEvents, e) && e != "deal.won" && e != "deal.lost" || h.New && e == "" {
			return badField("event", "Choose the event that starts the series.")
		}
	} else if ok && on == "group" && h.New && h.Vals["segment_id"] == nil {
		return badField("segment_id", "Choose the customer group.")
	}
	return nil
}

type sequence struct {
	ID, Company, Account int64
	Steps                []seqStep
	Again                int
	Conds                []struct{ Field, Op, Value string }
	From, To             int
	Zone, Event          string
}

const seqCols = "SELECT q.id,q.company_id,coalesce(q.account_id,0),q.steps,q.again_days,q.conditions,q.from_hour,q.to_hour,c.timezone,q.event FROM sequences q JOIN companies c ON c.id=q.company_id AND c.status<>'suspended' WHERE q.enabled"

func (s *Server) sequencesOf(ctx context.Context, where string, args ...any) []sequence {
	rows, err := s.DB.Sys.Query(ctx, seqCols+where, args...)
	if err == nil {
		var l []sequence
		if l, err = pgx.CollectRows(rows, pgx.RowToStructByPos[sequence]); err == nil {
			return l
		}
	}
	slog.Error("series", "err", err)
	return nil
}

// Nobody is in the same series twice at a time, and again only after the days that were set.
const enrollSQL = ` AND (k.phone_norm<>'' OR k.email<>'') AND k.marketing_off_at IS NULL AND NOT EXISTS (SELECT 1 FROM sequence_people x WHERE x.sequence_id=$1 AND x.contact_id=k.id AND (x.status='active' OR $4::int=0 OR x.started_at>now()-make_interval(days=>$4::int)))`

func (s *Server) join(ctx context.Context, q sequence, contact int64, vars map[string]string) (bool, error) {
	if len(q.Steps) == 0 {
		return false, nil
	}
	b, _ := json.Marshal(vars)
	t, err := s.DB.Sys.Exec(ctx, "INSERT INTO sequence_people(company_id,sequence_id,contact_id,next_at,vars) SELECT $2::bigint,$1::bigint,k.id,now()+make_interval(secs=>$3::float8),$6::jsonb FROM contacts k WHERE k.company_id=$2 AND k.id=$5"+enrollSQL+" ON CONFLICT DO NOTHING", q.ID, q.Company, q.Steps[0].delay().Seconds(), q.Again, contact, b)
	return t.RowsAffected() > 0, err
}

func (s *Server) enroll(ctx context.Context, company, id, contact int64, vars map[string]string) error {
	l := s.sequencesOf(ctx, " AND q.id=$1 AND q.company_id=$2", id, company)
	if len(l) == 0 {
		return errors.New("this message series is switched off")
	}
	_, err := s.join(ctx, l[0], contact, vars)
	return err
}

// sequenceEvent stops and starts series when something happens to a contact.
func (s *Server) sequenceEvent(ctx context.Context, company, contact int64, event string, vars map[string]string) {
	stop := func(where, why string) {
		s.DB.Sys.Exec(ctx, "UPDATE sequence_people p SET status='stopped',why=$3,ended_at=now() FROM sequences q WHERE q.id=p.sequence_id AND p.company_id=$1 AND p.contact_id=$2 AND p.status='active'"+where, company, contact, why)
	}
	switch event {
	case "message.received", "sms.received", "email.received", "robo_call.answered":
		stop(" AND q.stop_on_reply", "They answered")
	case "chat.order", "order.confirmed", "deal.won":
		stop(" AND q.stop_on_order", "They ordered")
	case "contact.opted_out": // the other ways go on when only one of them was closed
		if ch := vars["channel"]; ch != "email" && ch != "sms" {
			stop("", "They want no offers")
		}
	}
	for _, q := range s.sequencesOf(ctx, " AND q.company_id=$1 AND q.start_on='event' AND q.event=$2", company, event) {
		if !slices.ContainsFunc(q.Conds, func(c struct{ Field, Op, Value string }) bool { return !flow.Compare(vars[c.Field], c.Op, c.Value) }) {
			if _, err := s.join(ctx, q, contact, vars); err != nil {
				slog.Error("series start", "err", err)
			}
		}
	}
}

// groupTick starts series for people who came into a customer group.
func (s *Server) groupTick(ctx context.Context) {
	for _, q := range s.sequencesOf(ctx, " AND q.start_on='group' AND q.segment_id IS NOT NULL") {
		if len(q.Steps) == 0 {
			continue
		}
		if err := s.DB.Tenant(ctx, q.Company, func(tx pgx.Tx) error {
			var seg int64
			if err := tx.QueryRow(ctx, "SELECT segment_id FROM sequences WHERE id=$1", q.ID).Scan(&seg); err != nil {
				return err
			}
			g, err := readSegment(ctx, tx, seg)
			if err != nil {
				return err
			}
			where, args, err := segmentWhere(g.Match, g.Rules, 5)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO sequence_people(company_id,sequence_id,contact_id,next_at) SELECT $2::bigint,$1::bigint,k.id,now()+make_interval(secs=>$3::float8) FROM contacts k WHERE k.company_id=$2 AND "+where+enrollSQL+" LIMIT 5000 ON CONFLICT DO NOTHING", append([]any{q.ID, q.Company, q.Steps[0].delay().Seconds(), q.Again}, args...)...)
			return err
		}); err != nil {
			slog.Error("series group", "id", q.ID, "err", err)
		}
	}
}

func (s *Server) sequenceAdd(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Contacts []int64 `json:"contact_ids"`
		Segment  int64   `json:"segment_id"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Contacts) > 1000 {
		return nil, badField("contact_ids", "Add at most 1000 people at once.")
	}
	l := s.sequencesOf(r.Context(), " AND q.id=$1 AND q.company_id=$2", n, id.Company)
	if len(l) == 0 {
		return nil, conflict("Switch the series on first.")
	}
	q := l[0]
	var added int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		where, args := "k.id=ANY($5)", []any{in.Contacts}
		if in.Segment != 0 {
			g, err := readSegment(r.Context(), tx, in.Segment)
			if err != nil {
				return err
			}
			if where, args, err = segmentWhere(g.Match, g.Rules, 5); err != nil {
				return err
			}
		}
		t, err := tx.Exec(r.Context(), "INSERT INTO sequence_people(company_id,sequence_id,contact_id,next_at) SELECT $2::bigint,$1::bigint,k.id,now()+make_interval(secs=>$3::float8) FROM contacts k WHERE k.company_id=$2 AND "+where+enrollSQL+" ON CONFLICT DO NOTHING", append([]any{q.ID, q.Company, q.Steps[0].delay().Seconds(), q.Again}, args...)...)
		added = t.RowsAffected()
		return err
	})
	return M{"added": added}, err
}

func (s *Server) sequenceDrop(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "person")
	if err != nil {
		return nil, err
	}
	return nil, s.tenant(r, id, func(tx pgx.Tx) error {
		t, err := tx.Exec(r.Context(), "UPDATE sequence_people SET status='stopped',why='Stopped by your team',ended_at=now() WHERE id=$1 AND status='active'", n)
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
}

type seqPerson struct {
	ID, Sequence, Contact int64
	Step                  int
	Vars                  map[string]string
}

func (s *Server) sequenceTick(ctx context.Context) {
	// A claimed person comes back after 5 minutes when the program stops in between.
	rows, err := s.DB.Sys.Query(ctx, "UPDATE sequence_people SET next_at=now()+interval '5 minutes' WHERE id = ANY(ARRAY(SELECT p.id FROM sequence_people p JOIN sequences q ON q.id=p.sequence_id AND q.enabled JOIN companies c ON c.id=p.company_id AND c.status<>'suspended' WHERE p.status='active' AND p.next_at<=now() ORDER BY p.next_at LIMIT 60 FOR UPDATE OF p SKIP LOCKED)) RETURNING id,sequence_id,contact_id,step,vars")
	if err != nil {
		slog.Error("series", "err", err)
		return
	}
	people, err := pgx.CollectRows(rows, pgx.RowToStructByPos[seqPerson])
	if err != nil || len(people) == 0 {
		return
	}
	known := map[int64]*sequence{}
	sem := make(chan struct{}, 10)
	var wg sync.WaitGroup
	for _, p := range people {
		q, ok := known[p.Sequence]
		if !ok {
			if l := s.sequencesOf(ctx, " AND q.id=$1", p.Sequence); len(l) > 0 {
				q = &l[0]
			}
			known[p.Sequence] = q
		}
		if q == nil {
			continue
		}
		sem <- struct{}{}
		wg.Go(func() { defer safe.Catch(); defer func() { <-sem }(); s.stepOne(ctx, q, p) })
	}
	wg.Wait()
	for _, q := range known {
		if q != nil {
			s.Hub.ToPerm(q.Company, "meta.edit", "sequence", M{"id": q.ID})
		}
	}
}

func (s *Server) stepOne(ctx context.Context, q *sequence, p seqPerson) {
	later := func(d time.Duration) {
		s.DB.Sys.Exec(ctx, "UPDATE sequence_people SET next_at=now()+make_interval(secs=>$2) WHERE id=$1 AND status='active'", p.ID, d.Seconds())
	}
	end := func(status, why string) {
		s.DB.Sys.Exec(ctx, "UPDATE sequence_people SET status=$2,why=$3,ended_at=now() WHERE id=$1 AND status='active'", p.ID, status, why)
	}
	if p.Step >= len(q.Steps) {
		end("done", "")
		return
	}
	x := q.Steps[p.Step]
	writes := slices.Contains([]string{"send_template", "text", "send_sms", "send_push", "send_telegram", "send_email"}, x.Type)
	if zone, err := time.LoadLocation(q.Zone); writes && err == nil && !openHours(time.Now().In(zone), q.From, q.To) {
		later(10 * time.Minute)
		return
	}
	// Who asked to be told gets that message, whatever they said about offers. Only our own shop can start this.
	asked := p.Vars["asked"] == "yes" && (q.Event == "product.back" || q.Event == "product.cheaper")
	goes := true
	if !asked && (writes || x.Type == "robo_call") {
		var may bool
		if s.DB.Sys.QueryRow(ctx, "SELECT may_touch($1,$2)", q.Company, p.Contact).Scan(&may) == nil && !may { // enough offers for now: the series waits
			later(6 * time.Hour)
			return
		}
	}
	if way := map[string]string{"send_template": "whatsapp", "text": "whatsapp", "send_sms": "sms", "send_push": "push", "send_telegram": "telegram", "send_email": "email", "robo_call": "call"}[x.Type]; way != "" && !asked {
		var wants, topic, waits, off bool
		if s.DB.Sys.QueryRow(ctx, "SELECT wants(k,$2,q.topic_id),wants(k,'',q.topic_id) OR coalesce(k.paused_until>now(),false),(coalesce(k.paused_until>now(),false) OR $2=ANY(k.unsure)) AND p.started_at>now()-interval '100 days',CASE $2 WHEN 'email' THEN k.email_off_at IS NOT NULL WHEN 'sms' THEN k.sms_off_at IS NOT NULL ELSE false END FROM sequence_people p JOIN sequences q ON q.id=p.sequence_id JOIN contacts k ON k.id=p.contact_id WHERE p.id=$1", p.ID, way).Scan(&wants, &topic, &waits, &off) == nil && (!wants || off) {
			switch {
			case topic && waits && !off: // a break, or the address is not confirmed yet
				later(6 * time.Hour)
				return
			case !topic:
				end("stopped", "They do not want this topic")
				return
			}
			goes = false // this way is closed, the next step may use another one
		}
	}
	if goes && x.Only != "" {
		cond := map[string]string{"read": "read_at IS NOT NULL", "unread": "read_at IS NULL", "clicked": "clicked_at IS NOT NULL", "unclicked": "clicked_at IS NULL"}[x.Only]
		goes = false
		s.DB.Sys.QueryRow(ctx, "SELECT "+cond+" FROM wa_recipients WHERE sequence_id=$1 AND contact_id=$2 ORDER BY id DESC LIMIT 1", q.ID, p.Contact).Scan(&goes)
	}
	if goes {
		data, _ := json.Marshal(M{"contact_id": p.Contact})
		vars, contact := s.eventVars(ctx, q.Company, data)
		if contact == 0 {
			end("stopped", "The contact was deleted")
			return
		}
		for k, v := range p.Vars { // what the event said, for example the order number
			if vars[k] == "" {
				vars[k] = v
			}
		}
		var err error
		if vars, err = s.fillCoupon(ctx, q.Company, x.Coupon, contact, "series", vars, append([]string{x.Text, x.Subject}, x.Vars...)...); errors.Is(err, errUsedCode) {
			x.Type, err = "", nil // the next step may still fit
		}
		x.Coupon = 0
		vars["_series"] = itoa(q.ID)
		vars = s.fillSurveys(ctx, q.Company, contact, "series", vars, append([]string{x.Text, x.Subject}, x.Vars...)...)
		vars = s.fillRewards(ctx, q.Company, contact, vars, append([]string{x.Text, x.Subject}, x.Vars...)...)
		var down *shopErr
		if errors.As(err, &down) && !down.final { // the shop does not answer now
			later(15 * time.Minute)
			return
		} else if err != nil {
			x.Type = "wait"
		}
		switch x.Type {
		case "", "wait":
		case "stop":
			end("done", "")
			return
		case "send_template":
			err = s.sequenceSend(ctx, q, p, x, vars)
		case "text":
			err = s.sequenceText(ctx, q, contact, flow.Fill(x.Text, vars))
		default:
			err = s.runAction(ctx, q.Company, contact, x.action, vars)
		}
		var g *graphErr
		switch {
		case errors.As(err, &g) && g.limited():
			later(5 * time.Minute)
			return
		case errors.Is(err, errNoPush) || errors.Is(err, errNoApp): // the next step may use another way
		case errors.Is(err, errOptedOut):
			end("stopped", "They want no offers")
			return
		case err != nil:
			end("stopped", fmt.Sprintf("Step %d: %s", p.Step+1, err))
			return
		}
		if err == nil {
			s.touched(ctx, q.Company, contact, q.ID, x.Type)
		}
	}
	if p.Step++; p.Step >= len(q.Steps) {
		end("done", "")
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE sequence_people SET step=$2,next_at=now()+make_interval(secs=>$3) WHERE id=$1 AND status='active'", p.ID, p.Step, q.Steps[p.Step].delay().Seconds())
}

func (s *Server) sequenceSend(ctx context.Context, q *sequence, p seqPerson, x seqStep, vars map[string]string) error {
	t, err := s.template(ctx, q.Company, x.Template)
	if err != nil {
		return errors.New("this template no longer exists")
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", t.Account)
	if err != nil {
		return errors.New("the WhatsApp account is switched off")
	}
	vs := []string{}
	for _, v := range x.Vars {
		vs = append(vs, flow.Fill(v, vars))
	}
	ext, err := s.sendTpl(ctx, a, t, vars["phone"], vs, nil)
	if err != nil {
		return err
	}
	s.DB.Sys.Exec(ctx, "INSERT INTO wa_recipients(company_id,sequence_id,step,phone,contact_id,name,status,external_id,sent_at) VALUES($1,$2,$3,$4,$5,$6,'sent',$7,now())", q.Company, q.ID, p.Step, vars["phone"], p.Contact, vars["name"], ext)
	return s.logOut(ctx, a, vars["phone"], vars["name"], t.fill(vs), "template", ext, s.tplMedia(ctx, t), nil)
}

// sequenceText writes a normal text. Meta allows that for 24 hours after the customer wrote; otherwise the step is left out.
func (s *Server) sequenceText(ctx context.Context, q *sequence, contact int64, text string) error {
	a, err := s.account(ctx, "a.id=$1 AND a.enabled", q.Account)
	if err != nil {
		return errors.New("the WhatsApp account is switched off")
	}
	var conv int64
	if s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE account_id=$1 AND contact_id=$2 AND kind='dm' AND NOT blocked AND last_inbound_at>now()-interval '24 hours' ORDER BY last_inbound_at DESC LIMIT 1", a.ID, contact).Scan(&conv) != nil {
		return nil
	}
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return err
	}
	return s.post(ctx, a, c, content{Text: text}, "", nil)
}

// ── what brought sales ──

// Each sale counts for the last message, link or ad that reached the person in the days before it that the company set.
const salesFrom = `sales AS (SELECT y.*,t.kind,t.ref FROM ` + salesSQL + ` y LEFT JOIN LATERAL (
	SELECT kind,ref FROM (SELECT CASE WHEN broadcast_id IS NULL THEN 'series' ELSE 'broadcast' END AS kind,coalesce(broadcast_id,sequence_id)::text AS ref,sent_at AS at FROM wa_recipients r WHERE r.contact_id=y.contact_id AND sent_at<=y.at AND sent_at>y.at-(SELECT credit_days())
		UNION ALL SELECT 'campaign',outreach_id::text,sent_at FROM outreach_people r WHERE r.contact_id=y.contact_id AND status IN ('sent','delivered','answered') AND sent_at<=y.at AND sent_at>y.at-(SELECT credit_days())
		UNION ALL SELECT 'link',link_id::text,link_at FROM conversations v WHERE v.contact_id=y.contact_id AND link_id IS NOT NULL AND link_at<=y.at AND link_at>y.at-(SELECT credit_days())
		UNION ALL SELECT 'ad',coalesce(nullif(context->'ad'->>'source_id',''),'?'),ad_at FROM conversations v WHERE v.contact_id=y.contact_id AND ad_at<=y.at AND ad_at>y.at-(SELECT credit_days())) z ORDER BY at DESC LIMIT 1) t ON true WHERE y.at>=$1 AND y.at<$2)`

// money adds amounts in the currency of the company.
func money(where string) string {
	return "coalesce(sum(" + inCur("amount", "currency", "$3") + ") FILTER (WHERE " + where + "),0)::float8"
}

// inCur is an amount in another currency: “to” is a parameter or a piece of SQL. An amount without a currency stays as it is.
func inCur(amount, cur, to string) string {
	return "CASE WHEN " + cur + " IN (" + to + "::text,'') THEN " + amount + " ELSE " + amount + "*money_rate(" + cur + "," + to + "::text)::numeric END"
}

// atHome is the amount of a row in the currency of its company.
func atHome(t string) string {
	return inCur(t+".amount", t+".currency", "home_currency("+t+".company_id)")
}

func marketingReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const in = "sent_at>=$1 AND sent_at<$2"
	const sums = "count(sent_at) AS sent,count(*) FILTER (WHERE status IN ('delivered','read','replied')) AS delivered,count(read_at) AS read,count(clicked_at) AS clicked,count(replied_at) AS replied"
	one("totals", "SELECT "+sums+",(SELECT count(*) FROM contacts WHERE marketing_off_at>=$1 AND marketing_off_at<$2) AS stopped,$3::text AS currency FROM wa_recipients WHERE "+in, sp.from, sp.to, sp.cur)
	one("money", "WITH "+salesFrom+" SELECT count(*) AS all_orders,count(kind) AS orders,"+money("true")+" AS all_amount,"+money("kind IS NOT NULL")+" AS amount FROM sales", sp.from, sp.to, sp.cur)
	list("series", grid("count(x.id) AS sent,count(x.read_at) AS read,count(x.replied_at) AS replied", "wa_recipients", "sent_at", ""), sp.from, sp.to, sp.tz)
	list("rows", "WITH "+salesFrom+`, sold AS (SELECT kind,ref,count(*) AS orders,`+money("true")+` AS amount FROM sales WHERE kind IS NOT NULL GROUP BY 1,2),
		went AS (SELECT CASE WHEN broadcast_id IS NULL THEN 'series' ELSE 'broadcast' END AS kind,coalesce(broadcast_id,sequence_id)::text AS ref,`+sums+` FROM wa_recipients WHERE `+in+` GROUP BY 1,2
			UNION ALL SELECT 'campaign',outreach_id::text,count(sent_at),count(*) FILTER (WHERE status IN ('delivered','answered')),count(opened_at),count(clicked_at),count(replied_at) FROM outreach_people WHERE sent_at>=$1 AND sent_at<$2 AND turn NOT LIKE 'test%' GROUP BY 2
			UNION ALL SELECT 'link',link_id::text,count(*),count(*),count(*),count(*),count(*) FROM conversations WHERE link_id IS NOT NULL AND link_at>=$1 AND link_at<$2 GROUP BY 2
			UNION ALL SELECT 'ad',coalesce(nullif(context->'ad'->>'source_id',''),'?'),count(*),count(*),count(*),count(*),count(*) FROM conversations WHERE ad_at>=$1 AND ad_at<$2 GROUP BY 2)
		SELECT kind,ref,CASE kind WHEN 'broadcast' THEN (SELECT name FROM wa_broadcasts WHERE id::text=ref) WHEN 'series' THEN (SELECT name FROM sequences WHERE id::text=ref) WHEN 'campaign' THEN (SELECT name FROM outreach WHERE id::text=ref) WHEN 'link' THEN (SELECT name FROM short_links WHERE id::text=ref) ELSE coalesce((SELECT nullif(context->'ad'->>'headline','') FROM conversations v WHERE v.context->'ad'->>'source_id'=ref LIMIT 1),'Ad '||ref) END AS name,
		coalesce(sent,0) AS people,coalesce(delivered,0) AS delivered,coalesce(read,0) AS read,coalesce(clicked,0) AS clicked,coalesce(replied,0) AS replied,coalesce(orders,0) AS orders,coalesce(amount,0) AS amount FROM went FULL JOIN sold USING (kind,ref) ORDER BY amount DESC,people DESC LIMIT 100`, sp.from, sp.to, sp.cur)
	list("hours", "SELECT extract(hour FROM sent_at AT TIME ZONE $3)::int AS hour,count(*) AS tries,count(read_at) FILTER (WHERE read_at<sent_at+interval '3 hours') AS people FROM wa_recipients WHERE "+in+" GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	list("problems", "SELECT error AS name,count(*) AS n FROM wa_recipients WHERE status IN ('failed','skipped') AND error<>'' AND updated_at>=$1 AND updated_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
}
