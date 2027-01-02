package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// The company's data for other systems: the API for messages, posts, knowledge and lists, subscriptions to events, and live data addresses for spreadsheets.

// ── what can be read ──

type dataCol struct {
	Name     string `json:"name"`
	sql      string
	kind     string // ts, date, num, money, secs, bool, or empty for words
	Personal bool   `json:"personal"` // names, numbers and what people wrote
	label    string
}
type dataSet struct {
	Key    string    `json:"key"`
	Label  string    `json:"label"`
	About  string    `json:"about"`
	Module string    `json:"module"`
	Cols   []dataCol `json:"columns"`
	from   string
	id, at string
}

func col(name, sql string) dataCol       { return dataCol{Name: name, sql: sql} }
func pers(name, sql string) dataCol      { return dataCol{Name: name, sql: sql, Personal: true} }
func (c dataCol) as(kind string) dataCol { c.kind = kind; return c }
func stamp(name, sql string) dataCol {
	return dataCol{Name: name, sql: sql, kind: "ts"}
}

const (
	accountOf = " JOIN meta_accounts a ON a.id="
	got       = "(SELECT count(*) FROM wa_recipients x WHERE x.broadcast_id=b.id AND x.status IN "
)

var dataSets = []dataSet{
	{"contacts", "Contacts", "Everyone you know, with stage, tags and whether they want offers.", "crm|meta", []dataCol{col("id", "k.id"), pers("name", "k.name"), pers("phone", "k.phone_norm"), pers("email", "k.email"), col("organization", "k.organization"), col("city", "k.city"), col("stage", "k.status"), col("source", "k.source"), col("tags", "array_to_string(k.tags,', ')"), col("score", "k.score"), col("organization_id", "k.org_id"), pers("own_fields", "k.custom"),
		col("offers", "CASE WHEN k.marketing_off_at IS NOT NULL THEN 'no' WHEN k.marketing_on_at IS NOT NULL THEN 'yes' ELSE 'not asked' END"), stamp("created_at", "k.created_at"), stamp("updated_at", "k.updated_at"), col("owner", "(SELECT u.name FROM users u WHERE u.id=k.owner_id)"), col("job_title", "k.job_title"), col("company_industry", "(SELECT o.industry FROM organizations o WHERE o.id=k.org_id)")}, "contacts k", "k.id", "k.created_at"},
	{"conversations", "Conversations", "One row for each conversation, with its rating and who looks after it.", chatMod, []dataCol{col("id", "v.id"), col("channel", "a.channel"), col("account", "a.name"), col("contact_id", "v.contact_id"), pers("name", "v.peer_name"), pers("customer", "v.peer_id"), col("status", "v.status"), col("assignee", "(SELECT u.name FROM users u WHERE u.id=v.assignee_id)"),
		col("labels", "(SELECT string_agg(l.name,', ' ORDER BY l.name) FROM chat_labels l WHERE l.id=ANY(v.labels))"), col("messages_in", "(SELECT count(*) FROM messages m WHERE m.conversation_id=v.id AND m.direction='in')"), col("messages_out", "(SELECT count(*) FROM messages m WHERE m.conversation_id=v.id AND m.direction='out')"), col("rating", "v.rating"), col("from_ad", "v.ad_at IS NOT NULL"),
		stamp("created_at", "v.created_at"), stamp("last_at", "v.last_at"), stamp("closed_at", "v.closed_at")}, "conversations v" + accountOf + "v.account_id AND v.kind='dm'", "v.id", "v.created_at"},
	{"messages", "Messages", "Every message in and out, with its delivery status.", chatMod, []dataCol{col("id", "m.id"), col("conversation_id", "m.conversation_id"), col("channel", "a.channel"), col("direction", "m.direction"), col("kind", "m.kind"), pers("customer", "v.peer_id"), pers("text", "coalesce(nullif(m.body,''),m.heard)"), col("status", "m.status"), col("error", "m.error"),
		col("written_by", "CASE WHEN m.direction='in' THEN 'customer' WHEN m.ai THEN 'ai' WHEN m.user_id IS NULL THEN 'system' ELSE 'person' END"), col("agent", "(SELECT u.name FROM users u WHERE u.id=m.user_id)"), col("price", "m.price_kind"), col("billed", "m.billable"), stamp("created_at", "m.created_at")},
		"messages m JOIN conversations v ON v.id=m.conversation_id AND v.kind='dm' AND m.direction IN ('in','out')" + accountOf + "v.account_id", "m.id", "m.created_at"},
	{"comments", "Comments", "What people wrote under your posts and ads.", "meta", []dataCol{col("id", "m.id"), col("conversation_id", "m.conversation_id"), col("channel", "a.channel"), col("account", "a.name"), col("post_id", "m.media->>'post_id'"), pers("name", "v.peer_name"), pers("text", "m.body"), col("hidden", "m.hidden"), col("deleted", "m.gone"),
		col("answered", "EXISTS (SELECT 1 FROM messages x WHERE x.reply_to=m.id)"), stamp("created_at", "m.created_at")}, "messages m JOIN conversations v ON v.id=m.conversation_id AND v.kind='comment' AND m.direction='in'" + accountOf + "v.account_id", "m.id", "m.created_at"},
	{"leads", "Leads from ads", "Answers to the lead forms in your ads.", mktMod, []dataCol{col("id", "l.id"), col("form", "l.form"), col("campaign", "l.campaign"), col("ad", "l.ad"), col("network", "coalesce((SELECT n.kind FROM networks n WHERE n.id=l.network_id),'meta')"), pers("name", "l.name"), pers("phone", "l.phone"), pers("email", "l.email"), pers("answers", "l.answers"), col("contact_id", "l.contact_id"), col("stage", "(SELECT k.status FROM contacts k WHERE k.id=l.contact_id)"), stamp("filled_at", "l.filled_at")},
		"ad_leads l", "l.id", "l.filled_at"},
	{"ads", "Ad results by day", "One row for each campaign and day: money spent, people reached, leads and sales.", "meta", []dataCol{col("id", "i.id"), col("day", "i.day"), col("account", "a.name"), col("campaign_id", "c.external_id"), col("campaign", "c.name"), col("objective", "c.objective"), col("status", "c.effective_status"), col("currency", "c.currency"), col("spend", "i.spend"),
		col("impressions", "i.impressions"), col("reach", "i.reach"), col("clicks", "i.clicks"), col("leads", "i.leads"), col("messages", "i.messages"), col("purchases", "i.purchases")}, "ad_insights i JOIN ad_campaigns c ON c.id=i.ad_campaign_id" + accountOf + "c.account_id", "i.id", "i.day"},
	{"posts", "Posts", "Published posts with likes, comments, reach and views.", "meta", []dataCol{col("id", "p.id"), col("post_id", "p.external_id"), col("channel", "a.channel"), col("account", "a.name"), col("kind", "p.kind"), col("text", "p.body"), col("link", "p.link"), col("likes", "p.likes"), col("comments", "p.comments"), col("shares", "p.shares"), col("saves", "p.saves"), col("reach", "p.reach"), col("views", "p.views"), stamp("posted_at", "p.posted_at")},
		"social_posts p" + accountOf + "p.account_id AND NOT p.gone", "p.id", "p.posted_at"},
	{"broadcasts", "Broadcasts", "WhatsApp broadcasts with how many were delivered, read and answered.", "meta", []dataCol{col("id", "b.id"), col("name", "b.name"), col("account", "a.name"), col("template", "(SELECT t.name FROM wa_templates t WHERE t.id=b.template_id)"), col("status", "b.status"), col("people", "(SELECT count(*) FROM wa_recipients x WHERE x.broadcast_id=b.id)"),
		col("sent", got+"('sent','delivered','read','replied'))"), col("delivered", got+"('delivered','read','replied'))"), col("read", got+"('read','replied'))"), col("replied", got+"('replied'))"), col("failed", got+"('failed'))"), stamp("started_at", "coalesce(b.started_at,b.send_at)"), stamp("created_at", "b.created_at")}, "wa_broadcasts b" + accountOf + "b.account_id", "b.id", "b.created_at"},
	{"chat_orders", "Orders from chats", "Orders, bookings and requests that customers made in chats.", talkMod, []dataCol{col("id", "o.id"), col("kind", "o.kind"), col("number", "coalesce(nullif(o.external_number,''),'C'||o.id)"), pers("answers", "o.data"), stamp("starts_at", "o.starts_at"), col("delivery", "o.delivery"), col("conversation_id", "o.conversation_id"), col("contact_id", "o.contact_id"), pers("name", "o.name"), pers("phone", "o.phone"), col("items", "o.items"), col("amount", "o.amount"), col("currency", "o.currency"), pers("note", "o.note"), col("status", "o.status"), stamp("created_at", "o.created_at")}, "chat_orders o", "o.id", "o.created_at"},
	{"form_answers", "Answers to forms", "What customers filled in on your WhatsApp forms.", "meta", []dataCol{col("id", "x.id"), col("form", "f.name"), col("conversation_id", "x.conversation_id"), col("contact_id", "x.contact_id"), pers("answers", "x.answers"), stamp("created_at", "x.created_at")}, "chat_form_answers x JOIN chat_forms f ON f.id=x.form_id", "x.id", "x.created_at"},
	{"payments", "Payments", "Payments that customers were asked for, and when the money came.", payMod, []dataCol{col("id", "p.id"), col("status", "p.status"), col("amount", "p.amount"), col("currency", "p.currency"), col("about", "p.about"), pers("name", "p.name"), pers("phone", "p.phone"), col("method", "(SELECT m.name FROM pay_methods m WHERE m.id=p.method_id)"), pers("reference", "p.reference"), col("order_id", "p.order_id"), col("conversation_id", "p.conversation_id"), col("contact_id", "p.contact_id"), stamp("created_at", "p.created_at"), stamp("paid_at", "p.paid_at"), col("asked_by", "coalesce((SELECT x.name FROM users x WHERE x.id=p.user_id),'Automatic')"), col("pay_seconds", "extract(epoch FROM p.paid_at-p.created_at)::bigint").as("secs")}, "payments p", "p.id", "p.created_at"},
	{"event_people", "Event registrations", "Everybody who registered for an event, and who was there.", mktMod, []dataCol{col("id", "p.id"), col("event", "e.name"), col("place", "e.place"), stamp("starts_at", "e.starts_at"), col("state", "p.state"), pers("name", "p.name"), pers("email", "p.email"), pers("phone", "p.phone"), col("guests", "p.guests"), pers("answers", "p.answers"), col("paid", "p.paid"), col("currency", "e.currency"), col("source", "p.source"), col("came", "p.came_at IS NOT NULL").as("bool"), stamp("came_at", "p.came_at"), col("contact_id", "p.contact_id"), stamp("created_at", "p.created_at")}, "mkt_event_people p JOIN mkt_events e ON e.id=p.event_id", "p.id", "p.created_at"},
	{"parcels", "Parcels", "Every parcel, where it is and how long it took.", parcelMod, []dataCol{col("id", "p.id"), col("number", "p.number"), col("courier", "(SELECT c.name FROM couriers c WHERE c.id=p.courier_id)"), col("state", "p.state"), col("words", "p.words"), col("place", "p.place"), pers("name", "p.name"), pers("phone", "p.phone"), col("city", "p.city"), col("order_id", "p.order_id"), col("order_number", "p.order_number"), col("conversation_id", "p.conversation_id"), col("contact_id", "p.contact_id"), stamp("created_at", "p.created_at"), stamp("changed_at", "p.changed_at"), stamp("delivered_at", "p.delivered_at"), col("on_the_way_seconds", "extract(epoch FROM p.delivered_at-p.created_at)::bigint").as("secs")}, "parcels p", "p.id", "p.created_at"},
	{"projects", "Projects", "What happens after the sale, with price, hours and state.", "crm", []dataCol{col("id", "p.id"), col("number", "'P-'||p.number"), pers("name", "p.name"), col("status", "p.status"), col("template", "(SELECT x.name FROM project_templates x WHERE x.id=p.template_id)"), col("contact_id", "p.contact_id"), col("organization_id", "p.organization_id"), col("deal_id", "p.deal_id"), col("lead", "(SELECT u.name FROM users u WHERE u.id=p.lead_id)"), col("starts_on", "p.starts_on").as("date"), col("ends_on", "p.ends_on").as("date"),
		col("steps", "(SELECT count(*) FROM project_steps x WHERE x.project_id=p.id)").as("num"), col("steps_done", "(SELECT count(*) FROM project_steps x WHERE x.project_id=p.id AND x.done_at IS NOT NULL)").as("num"), col("planned_hours", "p.budget_hours").as("num"), col("hours", "(SELECT round(coalesce(sum(x.seconds),0)/3600.0,2) FROM project_hours x WHERE x.project_id=p.id)").as("num"), col("billing", "p.billing"), col("price", "p.price").as("money"), col("currency", "p.currency"), stamp("created_at", "p.created_at"), stamp("done_at", "p.done_at")}, "projects p", "p.id", "p.created_at"},
	{"project_hours", "Hours in projects", "Each piece of time that somebody worked in a project.", "crm", []dataCol{col("id", "h.id"), col("project_id", "h.project_id"), pers("project", "(SELECT p.name FROM projects p WHERE p.id=h.project_id)"), col("person", "h.who"), pers("task", "(SELECT t.title FROM tasks t WHERE t.id=h.task_id)"), stamp("started_at", "h.started_at"), col("hours", "round(h.seconds/3600.0,2)").as("num"), col("billable", "h.billable").as("bool"), col("on_invoice", "h.bill_id IS NOT NULL").as("bool"), pers("note", "h.note")}, "project_hours h JOIN projects p0 ON p0.id=h.project_id AND h.seconds IS NOT NULL", "h.id", "h.started_at"},
	{"parcel_cases", "Delivery problems", "Parcels that could not be handed over, what the customer answered and how it ended.", parcelMod, []dataCol{col("id", "k.id"), col("number", "k.number"), col("order_number", "k.order_no"), col("courier", "(SELECT c.name FROM couriers c WHERE c.id=k.courier_id)"), pers("name", "k.name"), pers("phone", "k.phone"), col("city", "k.city"), col("amount", "k.amount").as("money"), col("currency", "k.currency"), col("tries", "k.tries"), col("reason", "k.reason"), col("words", "k.words"), col("state", "k.state"), col("choice", "k.choice"), col("day", "k.day").as("date"), col("answered_by", "k.by_way"), col("nobody_came", "k.missed").as("bool"), col("outcome", "k.outcome"), col("contact_id", "k.contact_id"), stamp("created_at", "k.created_at"), stamp("answered_at", "k.answered_at"), stamp("closed_at", "k.closed_at")}, "parcel_cases k", "k.id", "k.created_at"},
	{"returns", "Returns", "Goods that customers send back, why, and what they got for them.", parcelMod, []dataCol{col("id", "r.id"), col("number", "'R'||r.id"), col("order_number", "r.order_no"), pers("name", "r.name"), pers("phone", "r.phone"), pers("email", "r.email"), col("city", "r.city"), col("products", "(SELECT string_agg(i->>'name',', ') FROM jsonb_array_elements(r.items) i)"), col("pieces", "(SELECT sum((i->>'qty')::int) FROM jsonb_array_elements(r.items) i)"), col("reason", "r.reason"), col("our_fault", "r.shop_pays").as("bool"), col("wish", "r.wish"), col("state", "r.state"), col("amount", "r.amount").as("money"), col("currency", "r.currency"), col("paid_back", "r.paid_back").as("money"), col("asked_by", "r.source"), col("contact_id", "r.contact_id"), stamp("created_at", "r.created_at"), stamp("decided_at", "r.decided_at"), stamp("arrived_at", "r.arrived_at"), stamp("done_at", "r.done_at")}, "returns r", "r.id", "r.created_at"},
	{"orders", "Orders to confirm", "Orders that we confirm by phone, and what the customer decided.", "robocall", []dataCol{col("id", "o.id"), col("order_id", "o.external_id"), col("number", "o.number"), pers("name", "o.customer_name"), pers("phone", "o.phone"), col("amount", "o.amount"), col("currency", "o.currency"), col("status", "o.status"), col("attempts", "o.attempts"), stamp("decided_at", "o.decided_at"), stamp("created_at", "o.created_at"), col("shop", "coalesce((SELECT x.name FROM stores x WHERE x.id=o.store_id),'API and files')"), col("customer", "(SELECT x.name FROM clients x WHERE x.id=o.client_id)"), col("kind", "o.kind"), col("city", "initcap(o.city)"), col("risk", "o.risk"), col("risk_level", "(SELECT CASE WHEN o.risk>=u.risk_high THEN 'high' WHEN o.risk>=u.risk_mid THEN 'medium' ELSE 'low' END FROM order_setup u WHERE u.company_id=o.company_id)"), col("path", "(SELECT x.name FROM order_paths x WHERE x.id=o.path_id)"), col("decided_by", "o.decided_by"), col("delivery", "o.delivery"), col("address_complete", "o.address_ok").as("bool"), col("offer", "o.offer_state"), col("offer_amount", "o.offer_amount").as("money"), col("paid", "o.paid").as("money")}, "orders o", "o.id", "o.created_at"},
	{"calls", "Calls", "Every call with its result and times.", "calls|dialer", []dataCol{col("id", "c.id"), col("direction", "c.direction"), pers("from", "c.from_number"), pers("to", "c.to_number"), col("via", "c.via"), col("result", "c.result"), col("queue", "(SELECT q.name FROM queues q WHERE q.id=c.queue_id)"), col("agent", "(SELECT u.name FROM users u WHERE u.id=c.agent_id)"), col("outcome", "(SELECT d.name FROM dispositions d WHERE d.id=c.disposition_id)"), col("wait_seconds", "c.wait_seconds"), col("talk_seconds", "c.talk_seconds"), stamp("started_at", "c.started_at"), stamp("ended_at", "c.ended_at"), col("source", "c.source"), col("answered", "c.connected_at IS NOT NULL").as("bool"), col("number", "CASE WHEN c.direction='inbound' THEN c.to_number ELSE c.from_number END"), col("line", "(SELECT x.name FROM trunks x WHERE x.id=c.trunk_id)"), col("campaign", "(SELECT x.name FROM campaigns x WHERE x.id=c.campaign_id)"), col("lead_list", "(SELECT x.name FROM dial_lists x WHERE x.id=c.list_id)"), col("contact_id", "c.contact_id"), col("hold_seconds", "c.hold_seconds"), col("hung_up_by", "c.hangup_by"), col("rating", "c.rating"), col("tags", "array_to_string(c.tags,', ')"), col("cost", "(SELECT sum(x.price) FROM call_charges x WHERE x.call_id=c.id AND x.status='done')").as("money"), col("currency", "(SELECT max(x.currency) FROM call_charges x WHERE x.call_id=c.id AND x.status='done')")}, "calls c", "c.id", "c.started_at"},
	{"call_texts", "What was said in calls", "Calls that were written down, with summary, topic, mood and score.", speechMod, []dataCol{col("id", "t.id"), col("call_id", "t.call_id"), col("contact_id", "c.contact_id"), col("direction", "c.direction"), col("queue", "(SELECT q.name FROM queues q WHERE q.id=t.queue_id)"), col("agent", "(SELECT u.name FROM users u WHERE u.id=t.user_id)"), pers("summary", "t.summary"), col("topic", "t.topic"), pers("reason", "t.reason"), col("result", "t.result"), col("mood", "t.mood"), pers("text", "t.body"),
		col("seconds", "t.seconds"), col("customer_seconds", "t.customer_ms/1000"), col("agent_seconds", "t.agent_ms/1000"), col("silent_seconds", "t.quiet_ms/1000"), col("interruptions", "t.cuts"), col("score", "(SELECT max(r.score) FROM qa_reviews r WHERE r.call_id=t.call_id)"), stamp("started_at", "c.started_at"), stamp("written_at", "t.done_at")}, "call_texts t JOIN calls c ON c.id=t.call_id AND t.state='done'", "t.id", "t.at"},
	{"organizations", "Companies", "The companies your contacts work for.", "crm", []dataCol{col("id", "o.id"), col("name", "o.name"), col("industry", "o.industry"), col("size", "o.size"), col("city", "o.city"), col("website", "o.website"), pers("phone", "o.phone"), pers("email", "o.email"), col("people", "(SELECT count(*) FROM contacts k WHERE k.org_id=o.id)"), pers("own_fields", "o.custom"), stamp("created_at", "o.created_at"), stamp("updated_at", "o.updated_at")}, "organizations o", "o.id", "o.created_at"},
	{"tickets", "Tickets", "Every ticket with its times and its rating.", "crm", []dataCol{col("id", "t.id"), col("number", "t.number"), pers("subject", "t.subject"), col("status", "t.status"), col("priority", "t.priority"), col("source", "t.source"), col("category", "(SELECT k.name FROM ticket_kinds k WHERE k.id=t.kind_id)"), col("team", "(SELECT m.name FROM ticket_teams m WHERE m.id=t.team_id)"), col("person", "(SELECT u.name FROM users u WHERE u.id=t.assignee_id)"), col("contact_id", "t.contact_id"), pers("email", "t.email"), col("tags", "array_to_string(t.tags,', ')"),
		stamp("first_answer_at", "t.first_at"), col("missed", "array_to_string(t.late,', ')"), col("reopened", "t.reopened"), col("rating", "t.rating"), pers("rating_text", "t.rating_text"), pers("own_fields", "t.custom"), stamp("solved_at", "t.resolved_at"), stamp("created_at", "t.created_at"), col("first_answer_seconds", "extract(epoch FROM t.first_at-t.created_at)::int").as("secs"), col("solve_seconds", "extract(epoch FROM t.resolved_at-t.created_at)::int").as("secs"), col("in_time", "t.late='{}'").as("bool"), col("organization", "(SELECT x.name FROM organizations x JOIN contacts k ON k.org_id=x.id WHERE k.id=t.contact_id)")}, "tickets t", "t.id", "t.created_at"},
	{"deals", "Deals", "Your sales pipeline.", "crm", []dataCol{col("id", "d.id"), col("title", "d.title"), col("pipeline", "(SELECT p.name FROM pipelines p WHERE p.id=g.pipeline_id)"), col("stage", "g.name"), col("result", "g.kind"), col("amount", "d.amount"), col("currency", "d.currency"), col("contact_id", "d.contact_id"), col("organization_id", "d.org_id"), col("owner", "(SELECT u.name FROM users u WHERE u.id=d.owner_id)"), col("lost_reason", "(SELECT r.name FROM lost_reasons r WHERE r.id=d.lost_reason_id)"), pers("own_fields", "d.custom"), stamp("created_at", "d.created_at"), stamp("closed_at", "d.closed_at"), col("chance", "g.chance").as("num"), col("likely_amount", "round(d.amount*g.chance/100.0,2)").as("money"), col("organization", "(SELECT x.name FROM organizations x WHERE x.id=d.org_id)"), col("contact_source", "(SELECT x.source FROM contacts x WHERE x.id=d.contact_id)"), col("open_seconds", "extract(epoch FROM coalesce(d.closed_at,now())-d.created_at)::bigint").as("secs"), col("expected_close", "d.expected_close").as("date")}, "deals d JOIN stages g ON g.id=d.stage_id", "d.id", "d.created_at"},
	{"agent_times", "Time of the team", "Each piece of time that a person was available, on a call, in wrap-up or on a break.", "calls|dialer", []dataCol{col("id", "l.id"), col("person", "u.name"), col("role", "(SELECT x.name FROM roles x WHERE x.id=u.role_id)"), col("state", "l.state"), col("reason", "l.reason"), col("seconds", "extract(epoch FROM coalesce(l.ended_at,now())-l.started_at)::int").as("secs"), stamp("started_at", "l.started_at"), stamp("ended_at", "l.ended_at")}, "agent_state_log l JOIN users u ON u.id=l.user_id AND l.state<>'offline'", "l.id", "l.started_at"},
	{"working_hours", "Working hours", "Each time that a person came and went, from the time clock.", "", []dataCol{col("id", "e.id"), col("person", "u.name"), col("number", "(SELECT p.number FROM clock_people p WHERE p.user_id=e.user_id)"), stamp("starts_at", "e.starts_at"), stamp("ends_at", "e.ends_at"), col("minutes", "(extract(epoch FROM e.ends_at-e.starts_at)/60)::int").as("num"), col("break_minutes", "(SELECT coalesce(sum(extract(epoch FROM b.ends_at-b.starts_at)/60),0)::int FROM clock_breaks b WHERE b.entry_id=e.id)").as("num"), col("came", "e.came"), col("forgotten", "e.forgotten").as("bool")}, "clock_entries e JOIN users u ON u.id=e.user_id AND e.ends_at IS NOT NULL", "e.id", "e.starts_at"},
	{"call_scores", "Scores of calls", "Each call that was scored, by a person or by the AI.", "reports", []dataCol{col("id", "r.id"), col("call_id", "r.call_id"), col("agent", "(SELECT x.name FROM users x WHERE x.id=r.agent_id)"), col("scored_by", "CASE WHEN r.by_ai THEN 'AI' ELSE (SELECT x.name FROM users x WHERE x.id=r.reviewer_id) END"), col("scorecard", "(SELECT x.name FROM qa_forms x WHERE x.id=r.form_id)"), col("score", "r.score").as("num"), col("target", "r.target").as("num"), col("reached", "r.score>=r.target").as("bool"), col("fatal", "r.fatal").as("bool"), stamp("created_at", "r.created_at")}, "qa_reviews r", "r.id", "r.created_at"},
	{"ai_calls", "Calls of the AI", "Each call that the AI took or made, and how it ended.", phoneMod, []dataCol{col("id", "a.id"), col("call_id", "a.call_id"), col("agent", "a.agent"), col("direction", "a.direction"), pers("name", "a.name"), pers("phone", "a.phone"), col("seconds", "a.seconds").as("secs"), col("outcome", "a.outcome"), col("reason", "a.reason"), pers("summary", "a.summary"), col("topic", "a.topic"), col("mood", "a.mood"), col("cost", "a.price").as("money"), col("currency", "a.currency"), stamp("started_at", "a.started_at"), stamp("ended_at", "a.ended_at")}, "ai_calls a", "a.id", "a.started_at"},
	{"meetings", "Meetings", "Meetings with customers, and if they took place.", "crm", []dataCol{col("id", "m.id"), pers("title", "m.title"), col("kind", "m.kind"), col("status", "m.status"), col("person", "(SELECT x.name FROM users x WHERE x.id=m.user_id)"), col("booking_page", "(SELECT x.name FROM booking_pages x WHERE x.id=m.page_id)"), col("contact_id", "m.contact_id"), col("deal_id", "m.deal_id"), col("seconds", "extract(epoch FROM m.ends_at-m.starts_at)::int").as("secs"), stamp("starts_at", "m.starts_at"), stamp("ends_at", "m.ends_at"), stamp("created_at", "m.created_at")}, "meetings m", "m.id", "m.starts_at"},
	{"practice", "Practice", "Each practice with an AI customer, and its points.", drillMod, []dataCol{col("id", "t.id"), col("case", "coalesce((SELECT k.name FROM practice_cases k WHERE k.id=t.case_id),t.name)"), col("person", "(SELECT x.name FROM users x WHERE x.id=t.user_id)"), col("way", "t.way"), col("score", "t.score"), col("passed", "t.passed").as("bool"), col("customer_satisfied", "t.happy").as("bool"), col("seconds", "t.seconds"), stamp("started_at", "t.created_at")}, "practice_talks t", "t.id", "t.created_at"},
	{"tasks", "Tasks", "What people had to do, and if it was done in time.", "crm", []dataCol{col("id", "k.id"), pers("title", "k.title"), col("kind", "k.kind"), col("person", "(SELECT x.name FROM users x WHERE x.id=k.assignee_id)"), col("contact_id", "k.contact_id"), col("done", "k.done_at IS NOT NULL").as("bool"), col("late", "k.due_at<coalesce(k.done_at,now())").as("bool"), stamp("due_at", "k.due_at"), stamp("done_at", "k.done_at"), stamp("created_at", "k.created_at")}, "tasks k", "k.id", "k.created_at"},
}

func dataSetOf(key string) *dataSet {
	for i := range dataSets {
		if dataSets[i].Key == key {
			return &dataSets[i]
		}
	}
	return nil
}

// allows says if one of the modules in "a|b" is on. Empty means that it needs none.
func allows(modules []string, need string) bool {
	return need == "" || slices.ContainsFunc(strings.Split(need, "|"), func(m string) bool {
		return !slices.ContainsFunc(strings.Split(m, "+"), func(x string) bool { return !slices.Contains(modules, x) })
	})
}

// dataQuery builds the list. With text set, every column is text, as a spreadsheet wants it.
func (d *dataSet) query(personal, text bool, where, order string) (string, []string) {
	names, cols := []string{}, []string{}
	for _, c := range d.Cols {
		if c.Personal && !personal {
			continue
		}
		sql := c.sql
		if text {
			if sql = "coalesce((" + c.sql + ")::text,'')"; c.kind == "ts" {
				sql = "coalesce(to_char(" + c.sql + ",'YYYY-MM-DD HH24:MI:SS'),'')"
			}
		}
		names, cols = append(names, c.Name), append(cols, sql+` AS "`+c.Name+`"`)
	}
	return "SELECT " + strings.Join(cols, ",") + " FROM " + d.from + " WHERE " + where + " ORDER BY " + order, names
}

func qInt(r *http.Request, name string, def, max int64) int64 {
	n, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	if err != nil || n < 0 {
		return def
	}
	return min(n, max)
}

// qTime reads 2026-05-01 or a full time.
func qTime(r *http.Request, name string) (*time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	for _, f := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(f, v); err == nil {
			return &t, nil
		}
	}
	return nil, badField(name, "Write “"+name+"” as 2026-05-01 or 2026-05-01T09:00:00Z.")
}

// nextOf returns the last value of a field when the page is full, to ask for the next page.
func nextOf(rows json.RawMessage, limit int64, field string) any {
	var l []map[string]json.RawMessage
	if json.Unmarshal(rows, &l) != nil || int64(len(l)) < limit || len(l) == 0 {
		return nil
	}
	return l[len(l)-1][field]
}

// ident lets the API use what the panel uses. There is no person behind it.
func (k *apiKey) ident() *Ident { return &Ident{Company: k.Company, Name: "API: " + k.Name, key: true} }

func (s *Server) openRoutes() {
	as := func(fn handler) func(*http.Request, *apiKey) (any, error) {
		return func(r *http.Request, k *apiKey) (any, error) { return fn(r, k.ident()) }
	}
	s.v1("GET /v1/me", "", func(r *http.Request, k *apiKey) (any, error) {
		one, err := db.One(r.Context(), s.DB.Sys, "SELECT name,timezone,coalesce(nullif(settings->>'currency',''),'USD') AS currency,modules FROM companies WHERE id=$1", k.Company)
		return M{"company": one, "key": k.Name, "scopes": k.Scopes}, err
	})

	// ── messages ──
	s.v1("GET /v1/accounts", "messages|posts", func(r *http.Request, k *apiKey) (any, error) {
		out, err := s.v1List(r, k, "accounts", "SELECT id,channel,name,external_id,enabled FROM meta_accounts ORDER BY id")
		if err == nil { // LinkedIn, TikTok, YouTube and Google Business have numbers of their own
			var more M
			if more, err = s.v1List(r, k, "channels", "SELECT id,kind AS channel,name,remote AS external_id,enabled FROM net_channels ORDER BY id"); err == nil {
				out["channels"] = more["channels"]
			}
		}
		return out, err
	})
	s.v1("GET /v1/templates", "messages", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "templates", "SELECT id,account_id,name,language,category,header,body,footer,buttons,status FROM wa_templates WHERE $1='' OR status=upper($1) ORDER BY name,language LIMIT 1000", r.URL.Query().Get("status"))
	})
	s.v1("POST /v1/messages", "messages", s.v1Send)
	s.v1("GET /v1/messages/{id}", "messages", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.v1One(r, k, "message", v1Message+" WHERE m.id=$1 AND m.direction IN ('in','out')", n)
	})
	s.v1("GET /v1/conversations", "messages", func(r *http.Request, k *apiKey) (any, error) {
		q := r.URL.Query()
		since, err := qTime(r, "updated_after")
		if err != nil {
			return nil, err
		}
		before, err := qTime(r, "before")
		if err != nil {
			return nil, err
		}
		n := max(1, qInt(r, "limit", 50, 100))
		out, err := s.v1List(r, k, "conversations", v1Conversation+` WHERE v.kind='dm' AND ($1='' OR a.channel=$1) AND ($2='' OR v.status=$2) AND ($3=0 OR v.contact_id=$3) AND ($4='' OR v.peer_id=$4) AND ($5::timestamptz IS NULL OR v.last_at>$5) AND ($6::timestamptz IS NULL OR v.last_at<$6) ORDER BY v.last_at DESC LIMIT `+itoa(n),
			q.Get("channel"), q.Get("status"), qInt(r, "contact_id", 0, 1<<62), NormPhone(q.Get("phone"), s.countryOf(r.Context(), k.Company)), since, before)
		if err == nil {
			out["next"] = nextOf(out["conversations"].(json.RawMessage), n, "last_at")
		}
		return out, err
	})
	s.v1("GET /v1/conversations/{id}", "messages", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.v1One(r, k, "conversation", v1Conversation+" WHERE v.id=$1", n)
	})
	s.v1("GET /v1/conversations/{id}/messages", "messages", func(r *http.Request, k *apiKey) (any, error) {
		id, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err = s.v1One(r, k, "x", "SELECT id FROM conversations WHERE id=$1", id); err != nil {
			return nil, err
		}
		n := max(1, qInt(r, "limit", 100, 200))
		out, err := s.v1List(r, k, "messages", v1Message+" WHERE m.conversation_id=$1 AND m.id>$2 AND m.direction IN ('in','out') ORDER BY m.id LIMIT "+itoa(n), id, qInt(r, "after", 0, 1<<62))
		if err == nil {
			out["next"] = nextOf(out["messages"].(json.RawMessage), n, "id")
		}
		return out, err
	})
	s.v1("PATCH /v1/conversations/{id}", "messages", s.v1Conversation)

	s.v1("POST /v1/comments/{id}/{act}", "messages", func(r *http.Request, k *apiKey) (any, error) {
		switch r.PathValue("act") {
		case "reply":
			return s.commentReply(r, k.ident())
		case "hide", "show", "delete":
			return s.commentAct(r, k.ident())
		}
		return nil, notFound()
	})

	// ── contacts ──
	s.v1("GET /v1/contacts/{id}", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.v1One(r, k, "contact", "SELECT id,name,phone_norm AS phone,email,organization,job_title,city,address,status,source,tags,custom,score,marketing_off_at IS NULL AS offers_allowed,marketing_on_from AS offers_from,created_at,updated_at FROM contacts WHERE id=$1", n)
	})
	s.v1("POST /v1/contacts/{id}/tags", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		in := struct{ Add, Remove []string }{}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if len(in.Add)+len(in.Remove) == 0 || len(in.Add) > 50 || slices.ContainsFunc(in.Add, func(t string) bool { return strings.TrimSpace(t) == "" || len(t) > 100 }) {
			return nil, badField("add", "Send tags in “add” or “remove”.")
		}
		return s.v1One(r, k, "contact", "UPDATE contacts SET tags=ARRAY(SELECT DISTINCT t FROM unnest(tags||coalesce($2::text[],'{}')) t WHERE NOT t=ANY(coalesce($3::text[],'{}')) ORDER BY t),updated_at=now() WHERE id=$1 RETURNING id,tags", n, in.Add, in.Remove)
	})
	s.v1("POST /v1/contacts/{id}/offers", "contacts", as(s.marketingSet))
	s.v1("GET /v1/contacts/{id}/consent", "contacts", as(s.contactConsent))
	s.v1("PUT /v1/contacts/{id}/consent", "contacts", as(s.contactConsentSet))
	s.v1("GET /v1/topics", "contacts", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "topics", "SELECT id,name,about,chosen_only FROM topics WHERE enabled ORDER BY position,id")
	})
	s.v1("GET /v1/groups", "contacts", as(s.segmentList))
	s.v1("GET /v1/groups/{id}/contacts", "contacts", s.v1Group)
	s.v1("GET /v1/series", "messages", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "series", "SELECT q.id,q.name,q.enabled,q.start_on,jsonb_array_length(q.steps) AS steps,(SELECT count(*) FROM sequence_people p WHERE p.sequence_id=q.id AND p.status='active') AS people FROM sequences q ORDER BY q.name LIMIT 500")
	})
	s.v1("POST /v1/series/{id}/people", "messages", s.v1Join)
	s.v1("DELETE /v1/series/{id}/people/{contact}", "messages", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		who, err := pathID(r, "contact")
		if err != nil {
			return nil, err
		}
		t, err := s.DB.Sys.Exec(r.Context(), "UPDATE sequence_people SET status='stopped',why='Stopped by another system',ended_at=now() WHERE company_id=$1 AND sequence_id=$2 AND contact_id=$3 AND status='active'", k.Company, n, who)
		return M{"stopped": t.RowsAffected() > 0}, err
	})

	// ── posts and files ──
	s.v1("POST /v1/files", "messages|posts|articles", func(r *http.Request, k *apiKey) (any, error) {
		m, err := s.takeFile(r, k.ident(), false)
		if err != nil {
			return nil, err
		}
		return M{"file": M{"id": m.ID, "name": m.Name, "type": m.Mime, "size": m.Size, "url": s.fileURL(m.Token)}}, nil
	})
	s.v1("POST /v1/posts", "posts", as(s.postSave))
	s.v1("GET /v1/posts/{id}", "posts", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.v1One(r, k, "post", "SELECT p.id,p.kind,p.body AS text,p.draft,p.publish_at,(SELECT json_agg(json_build_object('account_id',t.account_id,'channel_id',t.channel_id,'state',t.state,'post_id',t.external_id,'problem',t.problem,'done_at',t.done_at) ORDER BY t.id) FROM post_targets t WHERE t.post_id=p.id) AS targets FROM posts p WHERE p.id=$1", n)
	})
	s.v1("DELETE /v1/posts/{id}", "posts", as(s.postDrop))

	// ── knowledge and AI ──
	s.v1("GET /v1/knowledge", "knowledge", func(r *http.Request, k *apiKey) (any, error) {
		n := max(1, qInt(r, "limit", 100, 200))
		out, err := s.v1List(r, k, "articles", "SELECT id,ref,kind,title,folder,url,enabled,status,updated_at FROM kb_sources WHERE ($1='' OR folder=$1) AND id>$2 ORDER BY id LIMIT "+itoa(n), r.URL.Query().Get("folder"), qInt(r, "after", 0, 1<<62))
		if err == nil {
			out["next"] = nextOf(out["articles"].(json.RawMessage), n, "id")
		}
		return out, err
	})
	s.v1("PUT /v1/knowledge/{ref}", "knowledge", s.v1Learn)
	s.v1("DELETE /v1/knowledge/{ref}", "knowledge", func(r *http.Request, k *apiKey) (any, error) {
		t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM kb_sources WHERE company_id=$1 AND ref=$2 AND ref<>''", k.Company, r.PathValue("ref"))
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		s.changed("kb_sources", k.Company)
		return nil, err
	})
	s.v1("POST /v1/knowledge/search", "knowledge", func(r *http.Request, k *apiKey) (any, error) {
		in := struct {
			Q       string
			Folders []string
			Limit   int
		}{Limit: 5}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Q = strings.TrimSpace(in.Q); in.Q == "" || len(in.Q) > 2000 {
			return nil, badField("q", "Send a question as “q”.")
		}
		if in.Folders == nil {
			in.Folders = []string{}
		}
		hits, err := s.kbSearch(r.Context(), k.Company, in.Folders, in.Q, min(max(in.Limit, 1), 20))
		out := []M{}
		for _, h := range hits {
			out = append(out, M{"source_id": h.Source, "title": h.Title, "url": h.URL, "text": h.Body, "score": h.Score})
		}
		return M{"results": out}, err
	})
	s.v1("POST /v1/ai/answer", "knowledge", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Agent    int64    `json:"agent_id"`
			Messages []aiLine `json:"messages"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Agent == 0 {
			s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM ai_agents WHERE company_id=$1 AND enabled AND kind='chat' ORDER BY id LIMIT 1", k.Company).Scan(&in.Agent)
			if in.Agent == 0 {
				return nil, conflict("No AI agent is turned on. Turn one on under AI agents.")
			}
		}
		return s.aiAsk(r.Context(), k.Company, 0, in.Agent, "api", "This question comes from the company's own website or software.", in.Messages, nil)
	})

	// ── lists ──
	s.v1("GET /v1/data", "data", func(r *http.Request, k *apiKey) (any, error) {
		l := []dataSet{}
		for _, d := range dataSets {
			if allows(k.modules, d.Module) {
				l = append(l, d)
			}
		}
		return M{"data": l}, nil
	})
	s.v1("GET /v1/data/{set}", "data", func(r *http.Request, k *apiKey) (any, error) {
		d := dataSetOf(r.PathValue("set"))
		if d == nil || !allows(k.modules, d.Module) {
			return nil, notFound()
		}
		from, err := qTime(r, "from")
		if err != nil {
			return nil, err
		}
		to, err := qTime(r, "to")
		if err != nil {
			return nil, err
		}
		n := max(1, qInt(r, "limit", 200, 1000))
		sql, _ := d.query(true, false, fmt.Sprintf("%s>$1 AND ($2::timestamptz IS NULL OR %s>=$2) AND ($3::timestamptz IS NULL OR %s<$3)", d.id, d.at, d.at), d.id+" LIMIT "+itoa(n))
		out, err := s.v1List(r, k, "rows", sql, qInt(r, "after", 0, 1<<62), from, to)
		if err == nil {
			out["next"] = nextOf(out["rows"].(json.RawMessage), n, "id")
		}
		return out, err
	})

	// ── events ──
	s.v1("GET /v1/events", "events", func(r *http.Request, k *apiKey) (any, error) { return M{"events": eventsFor(k.modules)}, nil })
	s.v1("GET /v1/hooks", "events", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "hooks", "SELECT id,name,url,events,enabled,created_at FROM webhooks WHERE api_key_id=$1 ORDER BY id", k.ID)
	})
	s.v1("POST /v1/hooks", "events", s.v1Subscribe)
	s.v1("DELETE /v1/hooks/{id}", "events", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		t, err := s.DB.Sys.Exec(r.Context(), "DELETE FROM webhooks WHERE id=$1 AND api_key_id=$2", n, k.ID)
		if err == nil && t.RowsAffected() == 0 {
			err = notFound()
		}
		s.changed("webhooks", k.Company)
		return nil, err
	})

	s.public("GET /v1/openapi.json", func(w http.ResponseWriter, r *http.Request) error {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		writeJSON(w, 200, openAPI(s.Cfg.PublicURL))
		return nil
	})
	s.public("GET /v1/feeds/{file}", s.feedServe)
	h := s.handle
	h("GET /api/open/guide", "api.edit", s.openGuide)
	h("GET /api/feeds/{id}/address", "api.edit", s.feedAddress)
	h("POST /api/feeds/{id}/renew", "api.edit", s.feedRenew)
	h("GET /api/feeds/{id}/preview", "api.edit", s.feedPreview)
}

const (
	v1Message      = "SELECT m.id,m.conversation_id,m.direction,m.kind,coalesce(nullif(m.body,''),m.heard) AS text,m.status,m.error,m.ai,m.media,m.reply_to,(SELECT u.email FROM users u WHERE u.id=m.user_id) AS agent_email,m.created_at FROM messages m"
	v1Conversation = `SELECT v.id,v.kind,a.channel,v.account_id,v.contact_id,v.peer_id AS customer,coalesce(nullif(v.peer_name,''),(SELECT k.name FROM contacts k WHERE k.id=v.contact_id),'') AS name,v.status,(SELECT u.email FROM users u WHERE u.id=v.assignee_id) AS assignee_email,
		ARRAY(SELECT l.name FROM chat_labels l WHERE l.id=ANY(v.labels) ORDER BY l.name) AS labels,v.unread,v.last_text,v.last_at,v.last_inbound_at,v.last_inbound_at+interval '24 hours' AS free_text_until,v.rating,v.ai_state,v.created_at,v.closed_at FROM conversations v JOIN meta_accounts a ON a.id=v.account_id`
)

func (s *Server) v1List(r *http.Request, k *apiKey, name, sql string, args ...any) (M, error) {
	var rows json.RawMessage
	err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) (err error) {
		rows, err = db.List(r.Context(), tx, sql, args...)
		return
	})
	return M{name: rows}, err
}

func (s *Server) v1One(r *http.Request, k *apiKey, name, sql string, args ...any) (any, error) {
	var one json.RawMessage
	err := s.DB.Tenant(r.Context(), k.Company, func(tx pgx.Tx) error {
		if !strings.HasPrefix(sql, "UPDATE") {
			var err error
			one, err = db.One(r.Context(), tx, sql, args...)
			return err
		}
		return tx.QueryRow(r.Context(), "WITH x AS ("+sql+") SELECT row_to_json(x) FROM x", args...).Scan(&one)
	})
	return M{name: one}, err
}

var errWindow = &Err{409, "window", "The customer last wrote more than 24 hours ago. Send an approved WhatsApp template instead.", ""}

// v1Send writes to a customer: a text, buttons, a link, a file or an approved template.
func (s *Server) v1Send(r *http.Request, k *apiKey) (any, error) {
	ctx := r.Context()
	var in struct {
		To           string   `json:"to"`
		Account      int64    `json:"account_id"`
		Conversation int64    `json:"conversation_id"`
		Text         string   `json:"text"`
		Buttons      []string `json:"buttons"`
		LinkText     string   `json:"link_text"`
		LinkURL      string   `json:"link_url"`
		File         int64    `json:"file_id"`
		Template     *struct {
			ID       int64    `json:"id"`
			Name     string   `json:"name"`
			Language string   `json:"language"`
			Values   []string `json:"values"`
		} `json:"template"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Text = strings.TrimSpace(in.Text)
	c, a := &conv{}, (*metaAccount)(nil)
	var err error
	if in.Conversation != 0 {
		if err = s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error { return c.scan(tx.QueryRow(ctx, convRow, in.Conversation)) }); err != nil {
			return nil, badField("conversation_id", "This conversation does not exist.")
		}
		if a, err = s.account(ctx, "a.id=$1 AND a.enabled", c.account); err != nil {
			return nil, conflict("This account is switched off.")
		}
	} else {
		to := NormPhone(in.To, s.countryOf(ctx, k.Company))
		if len(to) < 7 || len(to) > 15 {
			return nil, badField("to", "Send “conversation_id”, or a phone number with the country code as “to”.")
		}
		var tpl int64
		if in.Template != nil {
			tpl = in.Template.ID
		}
		if in.Account != 0 {
			a, err = s.account(ctx, "a.id=$1 AND a.company_id=$2 AND a.enabled AND a.channel='whatsapp'", in.Account, k.Company)
		} else {
			var n int
			if s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM meta_accounts WHERE company_id=$1 AND channel='whatsapp' AND enabled", k.Company).Scan(&n); n > 1 && tpl == 0 {
				return nil, badField("account_id", "You have more than one WhatsApp number. Send “account_id”.")
			}
			a, err = s.account(ctx, "a.company_id=$1 AND a.enabled AND a.channel='whatsapp' AND ($2=0 OR a.id=(SELECT account_id FROM wa_templates WHERE id=$2)) ORDER BY a.id LIMIT 1", k.Company, tpl)
		}
		if err != nil {
			return nil, badField("account_id", "There is no such WhatsApp number, or it is switched off.")
		}
		var id int64
		s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE account_id=$1 AND kind='dm' AND peer_id=$2", a.ID, to).Scan(&id)
		if id != 0 {
			if c, err = s.convByID(ctx, id); err != nil {
				return nil, err
			}
		} else {
			c = &conv{account: a.ID, kind: "dm", peer: to}
		}
	}
	if t := in.Template; t != nil {
		if a.Channel != "whatsapp" || c.kind != "dm" {
			return nil, badField("template", "Templates are for WhatsApp.")
		}
		if t.ID == 0 {
			s.DB.Sys.QueryRow(ctx, "SELECT id FROM wa_templates WHERE account_id=$1 AND name=$2 AND ($3='' OR language=$3) ORDER BY status='APPROVED' DESC,id LIMIT 1", a.ID, t.Name, t.Language).Scan(&t.ID)
		}
		x, err := s.template(ctx, k.Company, t.ID)
		if err != nil || x.Account != a.ID {
			return nil, badField("template", "This template does not exist for this WhatsApp number.")
		}
		if n := TemplateVars(x.Body); len(t.Values) != n {
			return nil, badField("values", fmt.Sprintf("This template needs %d values, in order.", n))
		}
		ext, err := s.sendTpl(ctx, a, x, c.peer, t.Values, nil)
		if err != nil {
			return nil, metaErr(err)
		}
		if err = s.logOut(ctx, a, c.peer, c.name, x.fill(t.Values), "template", ext, s.tplMedia(ctx, x), nil); err != nil {
			return nil, err
		}
		if c.id == 0 { // it is a conversation now
			s.DB.Sys.QueryRow(ctx, "SELECT id FROM conversations WHERE account_id=$1 AND kind='dm' AND peer_id=$2", a.ID, c.peer).Scan(&c.id)
		}
		return s.lastSent(r, k, c.id)
	}
	if in.Text == "" && in.File == 0 || len([]rune(in.Text)) > 4000 {
		return nil, badField("text", "Write a message of at most 4000 characters.")
	}
	if c.kind == "comment" {
		return nil, badField("conversation_id", "This is a comment. Answer it with POST /v1/comments/{id}/reply.")
	}
	if c.id == 0 {
		return nil, errWindow
	}
	if _, err = c.window(a.Channel, false); err != nil {
		e := *errWindow
		if a.Channel != "whatsapp" {
			e.Message = err.Error()
		}
		return nil, &e
	}
	x := content{Text: in.Text, Buttons: in.Buttons}
	if len(in.Buttons) > 0 {
		if err = buttonsOK(in.Buttons); err != nil {
			return nil, err
		}
	}
	if (len(in.Buttons) > 0 || in.LinkURL != "") && (in.Text == "" || len([]rune(in.Text)) > 1000) {
		return nil, badField("text", "Write a message of at most 1000 characters.")
	}
	if in.LinkURL != "" {
		if err = httpURL("link_url", in.LinkURL); err != nil {
			return nil, err
		}
		if t := strings.TrimSpace(in.LinkText); t == "" || len([]rune(t)) > 20 {
			return nil, badField("link_text", "A link needs up to 20 characters for its button.")
		}
		x.Link = [2]string{in.LinkText, in.LinkURL}
	}
	if in.File != 0 {
		if x.File, err = s.fileOf(ctx, k.Company, in.File); err != nil {
			return nil, badField("file_id", "This file does not exist.")
		}
	}
	if err = s.post(ctx, a, c, x, "", nil); err != nil {
		return nil, metaErr(err)
	}
	return s.lastSent(r, k, c.id)
}

func (s *Server) lastSent(r *http.Request, k *apiKey, conv int64) (any, error) {
	return s.v1One(r, k, "message", v1Message+" WHERE m.conversation_id=$1 AND m.direction='out' ORDER BY m.id DESC", conv)
}

// v1Conversation closes, opens, labels or hands over a conversation, by names and emails instead of IDs.
func (s *Server) v1Conversation(r *http.Request, k *apiKey) (any, error) {
	ctx := r.Context()
	var in struct {
		Status   *string   `json:"status"`
		Assignee *string   `json:"assignee_email"`
		Labels   *[]string `json:"labels"`
		Note     string    `json:"note"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if _, err = s.v1One(r, k, "x", "SELECT id FROM conversations WHERE id=$1", n); err != nil {
		return nil, err
	}
	set := M{}
	if in.Status != nil {
		if *in.Status != "open" && *in.Status != "closed" {
			return nil, badField("status", "Choose open or closed.")
		}
		set["status"] = *in.Status
	}
	if in.Assignee != nil {
		set["assignee_id"] = nil
		if *in.Assignee != "" {
			var u int64
			if s.DB.Sys.QueryRow(ctx, "SELECT id FROM users WHERE company_id=$1 AND lower(email)=lower($2) AND status='active' AND client_id IS NULL", k.Company, *in.Assignee).Scan(&u); u == 0 {
				return nil, badField("assignee_email", "Nobody in the team has this email address.")
			}
			set["assignee_id"] = u
		}
	}
	if in.Labels != nil {
		ids := []int64{}
		for _, l := range *in.Labels {
			var x int64
			if s.DB.Sys.QueryRow(ctx, "SELECT id FROM chat_labels WHERE company_id=$1 AND lower(name)=lower($2)", k.Company, l).Scan(&x); x == 0 {
				return nil, badField("labels", "There is no label “"+cutRunes(l, 60)+"”.")
			}
			ids = append(ids, x)
		}
		set["labels"] = ids
	}
	if in.Note = strings.TrimSpace(in.Note); len([]rune(in.Note)) > 4000 {
		return nil, badField("note", "Write a note of at most 4000 characters.")
	}
	if len(set) > 0 {
		b, _ := json.Marshal(set)
		q := r.Clone(ctx)
		q.Body = io.NopCloser(bytes.NewReader(b))
		q.SetPathValue("id", r.PathValue("id"))
		if _, err = s.conversationSet(q, k.ident()); err != nil {
			return nil, err
		}
	}
	if in.Note != "" {
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO messages(company_id,conversation_id,direction,kind,body,status) VALUES($1,$2,'note','note',$3,'')", k.Company, n, in.Note); err != nil {
			return nil, err
		}
		s.Hub.ToPerm(k.Company, "inbox.view", "inbox", M{"id": n})
	}
	return s.v1One(r, k, "conversation", v1Conversation+" WHERE v.id=$1", n)
}

func (s *Server) v1Group(r *http.Request, k *apiKey) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	n, ctx := max(1, qInt(r, "limit", 100, 1000)), r.Context()
	var rows json.RawMessage
	err = s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
		var g segment
		if err := tx.QueryRow(ctx, "SELECT match,rules FROM segments WHERE id=$1", id).Scan(&g.Match, &g.Rules); err != nil {
			return err
		}
		where, args, err := segmentWhere(g.Match, g.Rules, 1)
		if err != nil {
			return err
		}
		args = append(args, qInt(r, "after", 0, 1<<62))
		rows, err = db.List(ctx, tx, fmt.Sprintf("SELECT k.id,k.name,k.phone_norm AS phone,k.email,k.city,k.tags,k.marketing_off_at IS NULL AS offers_allowed FROM contacts k WHERE (%s) AND k.id>$%d ORDER BY k.id LIMIT %d", where, len(args), n), args...)
		return err
	})
	return M{"contacts": rows, "next": nextOf(rows, n, "id")}, err
}

// v1Join starts a message series for a contact, or for a phone number that becomes a contact.
func (s *Server) v1Join(r *http.Request, k *apiKey) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Contact int64             `json:"contact_id"`
		Phone   string            `json:"phone"`
		Name    string            `json:"name"`
		Values  map[string]string `json:"values"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	l := s.sequencesOf(ctx, " AND q.id=$1 AND q.company_id=$2", n, k.Company)
	if len(l) == 0 {
		return nil, &Err{404, "not_found", "This message series does not exist, or it is switched off.", ""}
	}
	if len(in.Values) > 50 {
		return nil, badField("values", "Send at most 50 values.")
	}
	if in.Contact == 0 {
		if in.Contact, _, err = s.lead(ctx, k.Company, "api", leadIn{Name: in.Name, Phone: in.Phone}); err != nil {
			return nil, err
		}
	} else if _, err = s.v1One(r, k, "x", "SELECT id FROM contacts WHERE id=$1", in.Contact); err != nil {
		return nil, badField("contact_id", "This contact does not exist.")
	}
	vars := map[string]string{}
	for key, v := range in.Values {
		vars[cutRunes(key, 60)] = cutRunes(v, 1000)
	}
	ok, err := s.join(ctx, l[0], in.Contact, vars)
	out := M{"contact_id": in.Contact, "started": ok}
	if !ok {
		out["reason"] = "This contact is in the series already, was in it, or wants no offers."
	}
	return out, err
}

// v1Learn keeps an article of the knowledge base in step with another system. ref is the ID over there.
func (s *Server) v1Learn(r *http.Request, k *apiKey) (any, error) {
	ref, ctx := r.PathValue("ref"), r.Context()
	in := struct {
		Title, Text, Folder, URL string
		Enabled                  *bool
	}{}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Title, in.Text = strings.TrimSpace(in.Title), strings.TrimSpace(in.Text)
	switch {
	case len(ref) > 200:
		return nil, badField("ref", "The ID is too long.")
	case in.Title == "" || len([]rune(in.Title)) > 300:
		return nil, badField("title", "Send a title of at most 300 characters.")
	case in.Text == "" || len(in.Text) > 200000:
		return nil, badField("text", "Send the text, at most 200,000 characters.")
	case len(in.Folder) > 100:
		return nil, badField("folder", "The name of the folder is too long.")
	}
	if in.URL != "" {
		if err := httpURL("url", in.URL); err != nil {
			return nil, err
		}
	}
	on := in.Enabled == nil || *in.Enabled
	var id int64
	var fresh bool
	err := s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO kb_sources(company_id,kind,title,content,folder,url,enabled,ref) VALUES($1,'article',$2,$3,$4,$5,$6,$7)
			ON CONFLICT (company_id,ref) WHERE ref<>'' DO UPDATE SET title=excluded.title,content=excluded.content,folder=excluded.folder,url=excluded.url,enabled=excluded.enabled,updated_at=now(),checked_at=now() RETURNING id,(xmax=0)`,
			k.Company, in.Title, in.Text, in.Folder, in.URL, on, ref).Scan(&id, &fresh); err != nil {
			return err
		}
		return s.kbIndex(ctx, tx, id, fresh)
	})
	if err != nil {
		return nil, err
	}
	s.changed("kb_sources", k.Company)
	return M{"id": id, "ref": ref, "created": fresh}, nil
}

// v1Subscribe follows the "REST hooks" pattern that Zapier, n8n and Make use.
func (s *Server) v1Subscribe(r *http.Request, k *apiKey) (any, error) {
	var in struct {
		URL    string   `json:"url"`
		Hook   string   `json:"hookUrl"`
		Target string   `json:"target_url"`
		Event  string   `json:"event"`
		Events []string `json:"events"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.URL = first(in.URL, in.Hook, in.Target)
	if err := httpURL("url", in.URL); err != nil {
		return nil, err
	}
	if in.Event != "" {
		in.Events = append(in.Events, in.Event)
	}
	if len(in.Events) == 0 {
		return nil, badField("events", "Send “event” or “events”. GET /v1/events lists them.")
	}
	for _, e := range in.Events {
		if !slices.Contains(WebhookEvents, e) {
			return nil, badField("events", "Unknown event: "+cutRunes(e, 80))
		}
	}
	slices.Sort(in.Events)
	in.Events = slices.Compact(in.Events)
	secret, ctx := "whsec_"+secure.Token(24), r.Context()
	var id, n int64
	err := s.DB.Tenant(ctx, k.Company, func(tx pgx.Tx) error {
		if tx.QueryRow(ctx, "SELECT count(*) FROM webhooks WHERE api_key_id=$1", k.ID).Scan(&n); n >= 100 {
			return conflict("This key already has 100 subscriptions. Delete some first.")
		}
		return tx.QueryRow(ctx, "INSERT INTO webhooks(company_id,name,url,events,secret_enc,api_key_id) VALUES($1,$2,$3,$4,$5,$6) RETURNING id", k.Company, "API: "+k.Name, in.URL, in.Events, s.Box.Seal(secret), k.ID).Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	s.changed("webhooks", k.Company)
	return M{"id": id, "url": in.URL, "events": in.Events, "secret": secret}, nil
}

// ── live data for spreadsheets ──

func openResources() {
	keys := []string{}
	for _, d := range dataSets {
		keys = append(keys, d.Key)
	}
	define(&Resource{Name: "data_feeds", Label: "Live data", One: "live data address", Table: "data_feeds", View: "api.edit", Edit: "api.edit", Search: []string{"name"}, Order: "t.name", Empty: "Make an address that Google Sheets, Excel or Power BI reads by itself.",
		Extra: "t.reads,t.read_at",
		Fields: []Field{f("name", "Name", "text").R().L(), f("data", "Data", "enum").E(keys...).R().L(), f("days", "Of the last (days)", "int").D(90).B(1, 730).L(),
			f("personal", "With names, numbers and texts", "bool").D(false).L().H("Everyone who has the address can read the data. Leave this off if numbers are enough."), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			if d := dataSetOf(h.str("data")); d != nil && !h.ID.moduleOn(d.Module) {
				return badField("data", "This needs a module that your company does not have.")
			}
			return nil
		},
		After: func(h *hook) error {
			if !h.New {
				return nil
			}
			return h.S.feedToken(h.R.Context(), h.Tx, h.Row)
		}})
}

func (s *Server) feedToken(ctx context.Context, tx pgx.Tx, id int64) error {
	t := secure.Token(24)
	tag, err := tx.Exec(ctx, "UPDATE data_feeds SET token_hash=$2,token_enc=$3 WHERE id=$1", id, secure.SHA(t), s.Box.Seal(t))
	if err == nil && tag.RowsAffected() == 0 {
		err = notFound()
	}
	return err
}

func (s *Server) feedAddress(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var enc string
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT token_enc FROM data_feeds WHERE id=$1", n).Scan(&enc)
	}); err != nil {
		return nil, err
	}
	t, err := s.Box.Open(enc)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(s.Cfg.PublicURL, "/") + "/v1/feeds/" + t
	return M{"csv": base + ".csv", "json": base + ".json"}, nil
}

func (s *Server) feedRenew(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	if err = s.tenant(r, id, func(tx pgx.Tx) error { return s.feedToken(r.Context(), tx, n) }); err != nil {
		return nil, err
	}
	s.audit(r, id, "made a new address for", "data_feeds", n, nil)
	return s.feedAddress(r, id)
}

type feed struct {
	id, company int64
	data        string
	days        int
	personal    bool
}

func (s *Server) feedRows(ctx context.Context, f *feed, limit int, text bool, each func(names []string, row []string) error) (json.RawMessage, error) {
	d := dataSetOf(f.data)
	if d == nil {
		return nil, notFound()
	}
	var out json.RawMessage
	err := s.DB.Tenant(ctx, f.company, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('TimeZone',$1,true)", s.zone(ctx, f.company)); err != nil {
			return err
		}
		sql, names := d.query(f.personal, text, d.at+">=now()-make_interval(days=>$1)", d.at+" DESC,"+d.id+" DESC LIMIT "+strconv.Itoa(limit))
		if !text {
			var err error
			out, err = db.List(ctx, tx, sql, f.days)
			return err
		}
		if err := each(names, nil); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, sql, f.days)
		if err != nil {
			return err
		}
		defer rows.Close()
		v, p := make([]string, len(names)), make([]any, len(names))
		for i := range v {
			p[i] = &v[i]
		}
		for rows.Next() {
			if err := rows.Scan(p...); err != nil {
				return err
			}
			if err := each(nil, v); err != nil {
				return err
			}
		}
		return rows.Err()
	})
	return out, err
}

func (s *Server) feedPreview(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	f := &feed{id: n, company: id.Company}
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT data,days,personal FROM data_feeds WHERE id=$1", n).Scan(&f.data, &f.days, &f.personal)
	}); err != nil {
		return nil, err
	}
	names, rows := []string{}, [][]string{}
	_, err = s.feedRows(r.Context(), f, 20, true, func(h, row []string) error {
		if row == nil {
			names = h
		} else {
			rows = append(rows, slices.Clone(row))
		}
		return nil
	})
	return M{"columns": names, "rows": rows}, err
}

var feedFile = regexp.MustCompile(`^([A-Za-z0-9_-]{20,64})\.(csv|json)$`)

func (s *Server) feedServe(w http.ResponseWriter, r *http.Request) error {
	m, ctx := feedFile.FindStringSubmatch(r.PathValue("file")), r.Context()
	gone := &Err{404, "not_found", "This address does not exist or is switched off.", ""}
	if m == nil {
		return gone
	}
	var f feed
	var modules []string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT f.id,f.company_id,f.data,f.days,f.personal,c.modules FROM data_feeds f JOIN companies c ON c.id=f.company_id AND c.status<>'suspended' AND NOT (c.status='trial' AND coalesce(c.trial_ends_at<now(),false)) WHERE f.token_hash=$1 AND f.enabled", secure.SHA(m[1])).
		Scan(&f.id, &f.company, &f.data, &f.days, &f.personal, &modules); err != nil {
		if !s.limits.ok("badkey:"+s.ip(r), 30, time.Minute) {
			return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
		}
		return gone
	}
	if d := dataSetOf(f.data); d == nil || !allows(modules, d.Module) {
		return gone
	}
	if !s.limits.ok("feed:"+itoa(f.id), 30, time.Minute) {
		w.Header().Set("Retry-After", "60")
		return &Err{429, "slow_down", "Too many requests. At most 30 a minute.", ""}
	}
	s.DB.Sys.Exec(ctx, "UPDATE data_feeds SET reads=reads+1,read_at=now() WHERE id=$1", f.id)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	const most = 50000
	if m[2] == "json" {
		rows, err := s.feedRows(ctx, &f, most, false, nil)
		if err == nil {
			writeJSON(w, 200, rows)
		}
		return err
	}
	var cw *csv.Writer
	_, err := s.feedRows(ctx, &f, most, true, func(names, row []string) error {
		if cw == nil {
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `inline; filename="`+f.data+`.csv"`)
			cw = csv.NewWriter(w)
			return cw.Write(names)
		}
		for i := range row {
			row[i] = csvSafe(row[i])
		}
		return cw.Write(row)
	})
	if cw != nil {
		cw.Flush()
		if err != nil { // the list is cut: better a broken transfer than half a table
			panic(http.ErrAbortHandler)
		}
		return nil
	}
	return err
}

// ── AI answers for other software ──

type aiLine struct {
	Me   bool   `json:"me"` // the customer
	Text string `json:"text"`
}

func (s *Server) aiAsk(ctx context.Context, company, user, agent int64, purpose, about string, lines []aiLine, mem *draft) (any, error) {
	if len(lines) == 0 || len(lines) > 60 || !lines[len(lines)-1].Me {
		return nil, badField("text", "Write a message.")
	}
	l, err := s.agents(ctx, "a.id=$1 AND a.company_id=$2", agent, company)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, notFound()
	}
	turns := []ai.Turn{}
	for _, m := range lines {
		if strings.TrimSpace(m.Text) != "" {
			turns = addTurn(turns, m.Me, ai.Part{Text: cutRunes(m.Text, 4000)})
		}
	}
	if len(turns) == 0 {
		return nil, badField("text", "Write a message.")
	}
	g := &l[0]
	if mem != nil {
		mem.Conv = 0
		j, _ := json.Marshal(M{"answers": mem.Data, "items": mem.Items})
		about += fmt.Sprintf(" Not finished yet in this chat, service %d: %s.", mem.Service, cutRunes(string(j), 4000))
	}
	if turns, err = s.ground(ctx, g, turns, about); err != nil {
		return nil, bad(upper(err.Error()) + ".")
	}
	w := &agentWork{s: s, g: g, dry: true, mem: mem}
	res, err := s.aiRun(ctx, aiJob{company: company, agent: agent, user: user, purpose: purpose, outcome: func(*ai.Result) string { return w.outcome() }}, ai.Request{System: g.system("") + s.jobs(ctx, g), Turns: turns, Tools: w.tools(ctx), MaxSteps: g.steps()})
	if err == nil && w.pass != 0 { // the other agent answers, and passes nobody on
		if l, e := s.agents(ctx, "a.id=$1 AND a.company_id=$2", w.pass, company); e == nil && len(l) > 0 {
			steps := w.steps
			g = &l[0]
			w = &agentWork{s: s, g: g, dry: true, passed: true, steps: steps, mem: mem}
			res, err = s.aiRun(ctx, aiJob{company: company, agent: g.ID, user: user, purpose: purpose, outcome: func(*ai.Result) string { return w.outcome() }}, ai.Request{System: g.system("") + s.jobs(ctx, g), Turns: turns, Tools: w.tools(ctx), MaxSteps: g.steps()})
		}
	}
	if err != nil {
		return nil, aiErr(err)
	}
	if w.steps == nil {
		w.steps = []aiStep{}
	}
	return M{"text": res.Text, "sources": w.cited(res.Sources), "steps": w.steps, "handed": w.why, "summary": w.summary, "card": w.card, "draft": w.mem, "agent": g.Name}, nil
}

// ── chat tools ──

// chatText says an event in one sentence, for Slack, Discord and Teams.
func chatText(event string, data json.RawMessage) string {
	var d map[string]any
	json.Unmarshal(data, &d)
	v := func(keys ...string) string {
		for _, k := range keys {
			if x := d[k]; x != nil && fmt.Sprint(x) != "" && fmt.Sprint(x) != "0" {
				if f, ok := x.(float64); ok {
					return strconv.FormatFloat(f, 'f', -1, 64)
				}
				return cutRunes(fmt.Sprint(x), 600)
			}
		}
		return ""
	}
	who := first(v("name", "customer_name"), v("phone", "from", "to"), "Someone")
	if p := v("phone"); p != "" && p != who {
		who += " (" + p + ")"
	}
	money := strings.TrimSpace(v("amount") + " " + v("currency"))
	switch event {
	case "message.received":
		return who + " wrote on " + v("channel") + ": " + v("text")
	case "message.sent":
		return "Sent to " + v("to") + ": " + v("text")
	case "message.status":
		return "Message " + v("message_id") + " is " + v("status") + ". " + v("error")
	case "lead.received":
		return strings.TrimSpace("New lead: " + who + " " + v("email") + map[bool]string{true: ", from " + v("campaign")}[v("campaign") != ""])
	case "lead.assigned":
		return who + " is now with " + v("user") + "."
	case "lead.late":
		return "Nobody has called " + who + " yet."
	case "ticket.created":
		return "New ticket " + v("number") + ": " + v("subject")
	case "ticket.replied":
		return who + " wrote in " + v("number") + ": " + v("text")
	case "ticket.answered":
		return v("by") + " answered " + v("number") + ", " + v("subject")
	case "ticket.late":
		return "Late: " + v("number") + ", " + v("subject")
	case "ticket.resolved":
		return "Solved: " + v("number") + ", " + v("subject")
	case "ticket.rated":
		return who + " gave " + v("rating") + " of 5 for " + v("number") + ". " + v("text")
	case "meeting.booked":
		return "New meeting with " + who + ", " + v("when")
	case "meeting.moved":
		return "New time for the meeting with " + who + ", " + v("when")
	case "meeting.cancelled":
		return "Cancelled: the meeting with " + who + ", " + v("when")
	case "meeting.soon":
		return "Soon: meeting with " + who + ", " + v("when")
	case "contact.created":
		return "New contact: " + who + ", from " + v("source")
	case "conversation.handed_over":
		return who + " needs a person. " + v("summary", "reason")
	case "conversation.rated":
		return "A customer gave " + v("rating") + " of 5."
	case "chat.order":
		return who + " ordered for " + money + "."
	case "message.heard":
		return "A voice message says: " + v("text")
	case "parcel.moved":
		return "Parcel " + v("number") + " of " + who + ": " + parcelSays[v("state")] + ". " + v("words")
	case "payment.paid":
		return who + " paid " + money + ". " + v("about")
	case "invoice.sent":
		return "Invoice " + v("number") + " went to " + who + ": " + money + "."
	case "invoice.opened":
		return who + " opened the invoice " + v("number") + "."
	case "invoice.paid":
		return "Invoice " + v("number") + " of " + who + " is paid."
	case "invoice.late":
		return "Invoice " + v("number") + " of " + who + " is late. " + v("left") + " " + v("currency") + " is open."
	case "payment.check":
		return who + " sent a receipt for " + money + ". " + v("about")
	case "payment.expired":
		return who + " did not pay " + money + ". " + v("about")
	case "chat.request":
		return who + " sent “" + v("service") + "”."
	case "chat.order_failed":
		return "Order " + v("number") + " of " + who + " is not in the shop. " + v("problem")
	case "post.published":
		return "Published on " + v("channel") + ": " + v("text")
	case "post.failed":
		return "A post on " + v("channel") + " was not published: " + v("problem")
	case "ads.rule":
		return "Ad rule “" + v("rule") + "” on “" + v("campaign") + "”: " + v("text")
	case "call.ended":
		return "Call from " + v("from") + " to " + v("to") + " ended: " + v("result") + ", " + first(v("talk_seconds"), "0") + " seconds."
	case "call.written":
		return "Call with " + first(v("name"), v("phone")) + " (" + first(v("agent"), "no agent") + "): " + first(v("summary"), v("topic"))
	case "balance.low", "balance.empty":
		return "Your balance is " + strings.TrimPrefix(event, "balance.") + ": " + first(v("balance"), "0") + " " + v("currency")
	}
	if strings.HasPrefix(event, "order.") {
		return "Order " + v("number", "id") + " of " + who + ", " + money + ": " + strings.ReplaceAll(strings.TrimPrefix(event, "order."), "_", " ")
	}
	parts := []string{}
	for _, k := range []string{"title", "name", "phone", "form", "url", "status", "rating", "text", "amount"} {
		if x := v(k); x != "" {
			parts = append(parts, x)
		}
	}
	return upper(strings.NewReplacer(".", " ", "_", " ").Replace(event)) + ": " + strings.Join(parts, ", ")
}

func chatBody(format, event string, data json.RawMessage) any {
	t := strings.TrimSpace(chatText(event, data))
	switch format {
	case "slack": // escaped, so that a customer cannot call everybody in the channel
		return M{"text": strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(t)}
	case "discord":
		return M{"content": cutRunes(t, 1900), "allowed_mentions": M{"parse": []string{}}}
	default:
		return M{"type": "message", "attachments": []M{{"contentType": "application/vnd.microsoft.card.adaptive", "content": M{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.4", "body": []M{{"type": "TextBlock", "text": t, "wrap": true}}}}}}
	}
}
