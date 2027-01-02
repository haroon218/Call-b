package api

import (
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// The history of a customer: everything that any module did with them, in one list. Each kind asks for the same right as the page it comes
// from, so nobody reads here what is closed for them there.

type histPart struct {
	Kind, Perm string
	// SQL gives id, at, a, b, text, by, n, head and path. The first letters a and b are the state and what belongs to it.
	SQL string
}

func who(col string) string { return "(SELECT u.name FROM users u WHERE u.id=" + col + ")" }

var history = []histPart{
	{"call", "contacts.view", "SELECT c.id,c.started_at AS at,c.direction AS a,c.result AS b,coalesce(nullif(c.notes,''),(SELECT t.summary FROM call_texts t WHERE t.call_id=c.id),'') AS text," + who("c.agent_id") + " AS by,c.talk_seconds::numeric AS n,'' AS head,'' AS path FROM calls c WHERE c.contact_id=$1"},
	{"callback", "callbacks.view", "SELECT c.id,coalesce(c.done_at,c.due_at,c.created_at),c.status,'',c.note," + who("c.user_id") + ",0,'Wants to be called back','/callbacks' FROM callbacks c WHERE c.contact_id=$1"},
	{"note", "contacts.view", "SELECT t.id,t.created_at,'','',t.body," + who("t.user_id") + ",0,'','' FROM notes t WHERE t.contact_id=$1"},
	{"ticket", "tickets.view", "SELECT t.id,t.created_at,t.status,t.priority," + ticketRef + "||' '||t.subject," + who("t.assignee_id") + ",0,'','' FROM tickets t WHERE t.merged_into IS NULL AND t.contact_id=$1"},
	{"email", "contacts.view", "SELECT e.id,coalesce(e.sent_at,CASE WHEN e.status='pending' AND e.attempts=0 THEN e.next_attempt_at END,e.created_at),CASE WHEN e.status='pending' AND e.attempts=0 AND e.next_attempt_at>now() THEN 'waiting' ELSE e.status END,e.subject,left(e.body,600),coalesce(" + who("e.by_user_id") + ",''),0,'','' FROM emails e WHERE e.contact_id=$1 AND e.kind IN ('personal','bulk','automation')"},
	{"email", "contacts.view", "SELECT -m.id,m.at,CASE m.dir WHEN 'in' THEN 'in' ELSE 'sent' END,m.subject,left(m.body,600),CASE m.dir WHEN 'in' THEN '' ELSE coalesce(" + who("m.user_id") + ",'') END,0,'','/emails?contact='||m.contact_id FROM mail_in m WHERE m.contact_id=$1 AND (m.shared OR m.user_id=nullif(current_setting('app.user_id',true),'')::bigint)"},
	{"sms", "contacts.view", "SELECT m.id,m.created_at,m.direction,m.status,m.text," + who("m.user_id") + ",0,'','' FROM sms m WHERE m.contact_id=$1"},
	{"meeting", "contacts.view", "SELECT m.id,m.starts_at,m.kind,m.status,m.title," + who("m.user_id") + ",0,'','' FROM meetings m WHERE m.contact_id=$1"},
	{"visit", roadSee, "SELECT v.id,coalesce(v.in_at,v.day+coalesce(v.at,'12:00'::time)),v.status,v.result,concat_ws(': ',nullif(v.aim,''),nullif(v.notes,''))," + who("v.user_id") + ",0,coalesce((SELECT g.name FROM visit_kinds g WHERE g.id=v.kind_id),'Visit'),'/visits/'||v.id FROM field_visits v WHERE v.contact_id=$1 AND v.status<>'cancelled'"},
	{"project", projSee, "SELECT p.id,p.created_at,p.status,'',p.about," + who("p.lead_id") + ",0,'P-'||p.number||' '||p.name,'/projects/'||p.id FROM projects p WHERE p.contact_id=$1"},
	{"deal", "deals.view", "SELECT d.id,d.created_at,(SELECT name FROM stages s WHERE s.id=d.stage_id),d.currency,d.title," + who("d.owner_id") + ",d.amount,'','' FROM deals d WHERE d.contact_id=$1"},
	{"quote", "deals.view", `SELECT e.id,e.at,CASE WHEN e.kind LIKE 'sent%' THEN 'sent' ELSE e.kind END,'',CASE WHEN e.kind IN ('question','answer','declined') THEN e.note ELSE q.title END,` + who("e.user_id") + `,0,
		'Quote '||coalesce((SELECT u.prefix FROM quote_setup u WHERE u.company_id=q.company_id),'')||q.number||CASE WHEN e.kind='paid' THEN ', '||e.note ELSE '' END,'/quotes/'||q.id FROM quote_events e JOIN quotes q ON q.id=e.quote_id
		WHERE q.contact_id=$1 AND (e.kind LIKE 'sent%' OR e.kind IN ('opened','accepted','declined','paid','expired','question','answer'))`},
	{"document", "papers.view", `SELECT e.id,e.at,e.kind,'',p.title||CASE WHEN e.kind='declined' AND e.note<>'' THEN ': '||e.note ELSE '' END,coalesce(` + who("e.user_id") + `,e.who),0,'Document','/documents/'||p.id FROM paper_log e JOIN papers p ON p.id=e.paper_id
		WHERE NOT p.template AND p.contact_id=$1 AND e.kind IN ('sent','opened','signed','approved','declined','done','expired','cancelled')`},
	{"video", "video.view", "SELECT m.id,m.started_at,'out',CASE WHEN m.ended_at IS NULL THEN 'now' ELSE 'held' END,v.name||CASE WHEN m.summary<>'' THEN ': '||left(m.summary,160) ELSE '' END," + who("m.user_id") + ",m.seconds,'Video','/video-meetings/'||m.id FROM video_meetings m JOIN video_rooms v ON v.id=m.room_id WHERE m.contact_id=$1"},
	{"fax", "fax.view", "SELECT f.id,f.created_at,f.direction,f.status,CASE WHEN f.direction='out' THEN f.title ELSE '' END||CASE WHEN f.problem<>'' THEN ' '||f.problem ELSE '' END," + who("f.user_id") + ",f.pages,'Fax','/faxes/'||f.id FROM faxes f WHERE f.contact_id=$1 AND (f.direction='out' OR f.pages>0)"},
	{"invoice", "bills.view", `SELECT e.id,e.at,CASE WHEN e.kind LIKE 'sent%' THEN 'sent' ELSE e.kind END,b.kind,CASE WHEN e.kind IN ('paid','returned','late','credited') THEN e.note ELSE b.title END,` + who("e.user_id") + `,0,CASE b.kind WHEN 'credit' THEN 'Credit note ' ELSE 'Invoice ' END||b.label,'/customer-invoices/'||b.id FROM bill_events e JOIN bills b ON b.id=e.bill_id WHERE b.contact_id=$1 AND b.status<>'draft' AND e.kind NOT IN ('from_quote','from_plan')`},
	{"task", "contacts.view", "SELECT t.id,coalesce(t.done_at,t.due_at,t.created_at),t.kind,CASE WHEN t.done_at IS NULL THEN 'open' ELSE 'done' END,t.title," + who("t.assignee_id") + ",0,'','' FROM tasks t WHERE t.contact_id=$1"},
	{"order", "orders.view", "SELECT o.id,o.created_at,o.status,o.currency,'Order '||o.number,'',o.amount,'','' FROM orders o WHERE o.kind='order' AND o.contact_id=$1"},
	{"chat_order", "inbox.view", "SELECT o.id,o.created_at,o.status,o.currency,coalesce((SELECT string_agg(concat_ws(' x ',i->>'qty',i->>'name'),', ') FROM jsonb_array_elements(CASE jsonb_typeof(o.items) WHEN 'array' THEN o.items ELSE '[]' END) i),''),coalesce((SELECT g.name FROM ai_agents g WHERE g.id=o.agent_id)," + who("o.user_id") + `),o.amount,
		CASE o.kind WHEN 'order' THEN 'Order in the chat' ELSE coalesce((SELECT v.name FROM chat_services v WHERE v.id=o.service_id),'Request in the chat') END,CASE o.kind WHEN 'order' THEN '/chat-orders' ELSE '/chat-requests' END FROM chat_orders o WHERE o.contact_id=$1`},
	{"payment", "payments.view", "SELECT p.id,coalesce(p.paid_at,p.created_at),p.status,p.currency,p.about," + who("p.user_id") + ",p.amount,'Payment','/payments' FROM payments p WHERE p.contact_id=$1"},
	{"parcel", "parcels.view", "SELECT p.id,coalesce(p.delivered_at,p.changed_at,p.created_at),p.state,'',concat_ws(', ',nullif(p.words,''),nullif(p.place,'')),'',0,'Parcel '||p.number,'/parcels' FROM parcels p WHERE p.contact_id=$1"},
	{"case", "parcels.view", "SELECT k.id,coalesce(k.closed_at,k.answered_at,k.created_at),CASE WHEN k.outcome<>'' THEN k.outcome ELSE k.state END,'',concat_ws(', ',nullif(k.reason,''),nullif(k.words,'')),'',0,'Parcel '||k.number||' could not be handed over','/delivery-problems?open='||k.id FROM parcel_cases k WHERE k.contact_id=$1"},
	{"return", "returns.view", "SELECT r.id,coalesce(r.done_at,r.arrived_at,r.decided_at,r.created_at),r.state,r.currency,concat_ws(', ',r.reason,nullif(r.words,''))," + who("r.user_id") + ",r.amount,'Return R'||r.id||' of order '||r.order_no,'/returns?open='||r.id FROM returns r WHERE r.contact_id=$1"},
	{"form", "contacts.view", "SELECT f.id,f.at,'','','','',0,'Filled in the form '||f.name,'' FROM form_fills f WHERE f.contact_id=$1"},
	{"lead", "ads.view", "SELECT l.id,coalesce(l.filled_at,l.created_at),'','','','',0,'Came from the ad '||coalesce(nullif(l.campaign,''),nullif(l.ad,''),l.form),'/ad-leads' FROM ad_leads l WHERE l.contact_id=$1"},
	{"purchase", "outreach.view", "SELECT v.id,v.at,'',v.currency,coalesce((SELECT string_agg(concat_ws(' x ',i->>'qty',i->>'name'),', ') FROM jsonb_array_elements(CASE jsonb_typeof(v.items) WHEN 'array' THEN v.items ELSE '[]' END) i),''),'',v.amount,'Bought on the website','' FROM site_sales v WHERE v.contact_id=$1"},
	{"campaign", "outreach.view", `SELECT p.id,p.sent_at,CASE WHEN p.replied_at IS NOT NULL THEN 'answered' WHEN p.clicked_at IS NOT NULL THEN 'clicked' WHEN p.opened_at IS NOT NULL THEN 'opened' ELSE p.status END,o.channel,'','',0,o.name,
		CASE WHEN o.kind='step' THEN '/automations/'||o.automation_id ELSE CASE o.channel WHEN 'sms' THEN '/sms-campaigns/' WHEN 'call' THEN '/robo-calls/' ELSE '/email-campaigns/' END||o.id END FROM outreach_people p JOIN outreach o ON o.id=p.outreach_id WHERE p.contact_id=$1 AND p.sent_at IS NOT NULL AND o.channel IN ('email','sms','call')`},
	{"campaign", "meta.edit", "SELECT -p.id,p.sent_at,CASE WHEN p.replied_at IS NOT NULL THEN 'answered' WHEN p.read_at IS NOT NULL THEN 'read' ELSE p.status END,'whatsapp','','',0,b.name,'/broadcasts' FROM wa_recipients p JOIN wa_broadcasts b ON b.id=p.broadcast_id WHERE p.contact_id=$1 AND p.sent_at IS NOT NULL"},
	{"coupon", "outreach.view|meta.edit", "SELECT c.id,coalesce(c.used_at,c.given_at),CASE WHEN c.used_at IS NOT NULL THEN 'used' ELSE 'given' END,'',(SELECT x.name FROM coupons x WHERE x.id=c.coupon_id),'',0,'Coupon '||c.code,'' FROM coupon_codes c WHERE c.contact_id=$1 AND NOT c.shared"},
	{"review", "outreach.view|meta.edit", "SELECT v.id,v.at,v.status,'',v.text,'',v.stars,v.stars||' of 5 stars for '||coalesce(nullif(v.product,''),'the company'),'/reviews' FROM reviews v WHERE v.contact_id=$1"},
	{"survey", "contacts.view", "SELECT a.id,a.done_at,a.mood,coalesce(a.score::text,''),(SELECT v.name FROM surveys v WHERE v.id=a.survey_id)||CASE WHEN a.words<>'' THEN ': '||a.words ELSE '' END,'',0,'','' FROM survey_answers a WHERE a.contact_id=$1 AND a.done_at IS NOT NULL"},
	{"event", "contacts.view", "SELECT e.id,CASE WHEN p.state='coming' THEN e.starts_at ELSE p.created_at END,CASE WHEN p.came_at IS NOT NULL THEN 'came' WHEN p.state='coming' AND e.ends_at<now() THEN 'missed' ELSE p.state END,'',e.name,'',p.guests,'','' FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE p.contact_id=$1"},
	{"reward", "contacts.view", "SELECT v.id,v.at,v.kind,'',CASE WHEN v.points>0 THEN '+' ELSE '' END||v.points||' points'||CASE WHEN v.note<>'' THEN ': '||v.note ELSE '' END,'',0,'','' FROM reward_moves v WHERE v.contact_id=$1 AND v.state='good' AND v.kind IN ('gift','hand','level','friend')"},
	{"consent", "contacts.view", "SELECT c.id,c.at,CASE WHEN c.yes THEN 'yes' ELSE 'no' END,'',CASE WHEN c.detail<>'' THEN c.detail ELSE '' END," + who("c.by_user_id") + ",0,CASE WHEN c.yes THEN 'Agreed to ' ELSE 'No more ' END||coalesce(nullif(c.topic,''),CASE c.way WHEN 'sms' THEN 'SMS' WHEN 'whatsapp' THEN 'WhatsApp' WHEN 'call' THEN 'calls' WHEN 'push' THEN 'notifications' ELSE c.way END),'' FROM consents c WHERE c.contact_id=$1"},
	{"message", "inbox.view", "SELECT m.id,m.created_at,m.direction,(SELECT channel FROM meta_accounts a WHERE a.id=v.account_id),m.body,'',v.id,'','' FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.contact_id=$1 AND m.direction<>'note'"},
}

const histPage = 100

// timeline shows everything that happened with a contact, newest first. ?kind= shows one kind, ?skip= goes on where the last page ended.
func (s *Server) timeline(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	kind, skip := r.URL.Query().Get("kind"), max(0, atoi(r.URL.Query().Get("skip")))
	var all, some []string
	for _, h := range history {
		if id.Can(h.Perm) {
			q := "SELECT '" + h.Kind + "' AS type,x.* FROM (" + h.SQL + ") x(id,at,a,b,text,by,n,head,path)"
			if all = append(all, q); kind == "" || kind == h.Kind {
				some = append(some, q)
			}
		}
	}
	if len(some) == 0 {
		return nil, badField("kind", "There is no such kind of entry.")
	}
	out := M{}
	return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["contact"], err = db.One(ctx, tx, resources["contacts"].selectSQL()+" WHERE t.id=$1", n); err != nil {
			return
		}
		if out["kinds"], err = db.List(ctx, tx, "SELECT type,count(*) AS n FROM ("+strings.Join(all, " UNION ALL ")+") x GROUP BY type ORDER BY n DESC,type", n); err != nil {
			return
		}
		out["items"], err = db.List(ctx, tx, "SELECT * FROM ("+strings.Join(some, " UNION ALL ")+") x ORDER BY at DESC NULLS LAST,type,id DESC LIMIT $2 OFFSET $3", n, histPage, skip)
		out["page"] = histPage
		return
	})
}
