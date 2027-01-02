package api

// Every module has its own reports. A report can be opened when the module is on and the role may see reports.
var reportModule = map[string]string{
	"speech": speechMod, "calls": "calls", "queues": "calls", "web-calls": "calls", "agents": "calls", "attendance": "calls|dialer", "hours": Core, "commissions": commMods, "dialer": "dialer", "lists": "dialer", "callers": callersMod, "ai-campaigns": "ai+dialer", "orders": "robocall", "customers": "robocall", "risk": "robocall", "offers": "robocall",
	"practice": drillMod, "journeys": journeyMods, "visits": "crm", "projects": "crm", "chat-flows": chatMod, "email": smsMod, "website": smsMod, "credit": mktMod, "feedback": mktMod, "events": mktMod, "blog": mktMod, "help": helpMod, "search": mktMod, "rewards": mktMod, "customer-value": pointMod + "|robocall", "sms": smsMod, "push": smsMod, "telegram": smsMod, "robo": smsMod, "sales": "crm", "leads": "crm", "meetings": "crm", "quotes": "crm", "documents": "crm", "faxes": faxMod, "video": videoMod, "products": "crm", "invoices": "crm", "tickets": "crm", "messages": chatMod, "website-chat": webMod, "chat-apps": appsMod, "chat-sales": sellMod, "payments": payMod, "parcels": parcelMod, "delivery-problems": parcelMod, "customer-returns": parcelMod, "whatsapp": "meta", "whatsapp-calls": "meta+calls", "marketing": "meta", "ads": "meta", "posts": "meta", "ai": "ai", "ai-calls": phoneMod, "lines": lineMods, "flows": "flows",
}

type query func(key, sql string, args ...any)

// gridOf makes one row for each hour or day, also when nothing happened.
func gridOf(sp span) func(cols, table, at, where string) string {
	fm := sp.form()
	return func(cols, table, at, where string) string {
		return "SELECT to_char(g,'" + fm + "') AS t," + cols + " FROM generate_series($1::timestamptz AT TIME ZONE $3,($2::timestamptz AT TIME ZONE $3)-interval '1 minute',interval '1 " + sp.step + "') g LEFT JOIN " + table + " x ON x." + at + ">=(g AT TIME ZONE $3) AND x." + at + "<((g+interval '1 " + sp.step + "') AT TIME ZONE $3) AND x." + at + "<$2" + where + " GROUP BY g ORDER BY g"
	}
}

func moduleReport(kind string, out M, sp span, one, list query, calls func(cols string) string) {
	const w = " c.started_at>=$1 AND c.started_at<$2 "
	fm, grid := sp.form(), gridOf(sp)
	switch kind {
	case "dialer":
		const sums = "count(*) AS attempts,count(*) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai')) AS people,count(c.connected_at) AS connected,count(*) FILTER (WHERE c.result='abandoned') AS abandoned,count(*) FILTER (WHERE c.result='machine') AS machines,count(*) FILTER (WHERE d.kind='success') AS wins,coalesce(sum(c.talk_seconds),0) AS talk"
		const from = " FROM calls c LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.campaign_id IS NOT NULL AND c.ended_at IS NOT NULL AND" + w
		one("totals", "SELECT "+sums+from, sp.from, sp.to)
		list("series", grid("count(x.id) FILTER (WHERE x.result IN ('answered','abandoned','ivr','ai')) AS people,count(x.id) FILTER (WHERE x.result NOT IN ('answered','abandoned','ivr','ai')) AS missed", "calls", "started_at", " AND x.campaign_id IS NOT NULL AND x.ended_at IS NOT NULL"), sp.from, sp.to, sp.tz)
		list("rows", "SELECT k.id,k.name,k.mode,k.status,y.*,(SELECT count(*) FROM campaign_contacts z WHERE z.campaign_id=k.id AND z.status='pending') AS left FROM campaigns k JOIN LATERAL (SELECT "+sums+from+" AND c.campaign_id=k.id) y ON y.attempts>0 ORDER BY y.attempts DESC", sp.from, sp.to)
		list("results", "SELECT c.result,count(*) AS n"+from+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("agents", "SELECT u.name,count(*) AS calls,coalesce(sum(c.talk_seconds),0) AS talk,count(*) FILTER (WHERE d.kind='success') AS wins FROM calls c JOIN users u ON u.id=c.agent_id LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.campaign_id IS NOT NULL AND c.connected_at IS NOT NULL AND"+w+"GROUP BY 1 ORDER BY 4 DESC,2 DESC", sp.from, sp.to)
		// The best hour to call: how many of the tries reach a person.
		list("hours", "SELECT extract(hour FROM c.started_at AT TIME ZONE $3)::int AS hour,count(*) AS tries,count(*) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai')) AS people"+from+"GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	case "lists":
		const ran = "count(*) AS calls,count(DISTINCT c.lead_id) AS called,count(DISTINCT c.lead_id) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai')) AS reached,count(c.connected_at) AS talks,count(*) FILTER (WHERE d.kind='success') AS wins,coalesce(sum(c.talk_seconds),0) AS talk,coalesce(sum((SELECT sum(g.price) FROM call_charges g WHERE g.call_id=c.id AND g.status='done')),0)::float8 AS cost"
		const lists = " FROM calls c LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.campaign_id IS NOT NULL AND c.ended_at IS NOT NULL AND" + w
		one("totals", "SELECT "+ran+",(SELECT max(g.currency) FROM call_charges g WHERE g.status='done') AS currency"+lists, sp.from, sp.to)
		list("series", grid("count(DISTINCT x.lead_id) FILTER (WHERE x.result IN ('answered','abandoned','ivr','ai')) AS reached,count(DISTINCT x.lead_id) FILTER (WHERE x.result NOT IN ('answered','abandoned','ivr','ai')) AS missed", "calls", "started_at", " AND x.campaign_id IS NOT NULL AND x.ended_at IS NOT NULL"), sp.from, sp.to, sp.tz)
		list("rows", "SELECT l.id,l.name,l.active,(SELECT k.name FROM campaigns k WHERE k.id=l.campaign_id) AS campaign,y.*,(SELECT count(*) FROM campaign_contacts z WHERE z.list_id=l.id) AS people,(SELECT count(*) FROM campaign_contacts z WHERE z.list_id=l.id AND z.status='pending' AND z.campaign_id IS NOT NULL) AS left FROM dial_lists l JOIN LATERAL (SELECT "+ran+lists+"AND c.list_id=l.id) y ON y.calls>0 ORDER BY y.wins DESC,y.calls DESC LIMIT 200", sp.from, sp.to)
		// How much one more try still brings.
		list("tries", "SELECT least(n,8)::int AS try,count(*) AS calls,count(*) FILTER (WHERE result IN ('answered','abandoned','ivr','ai')) AS people,count(*) FILTER (WHERE win) AS wins FROM (SELECT c.result,c.started_at,d.kind='success' AS win,row_number() OVER (PARTITION BY c.lead_id ORDER BY c.id) AS n FROM calls c LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.lead_id IS NOT NULL AND c.ended_at IS NOT NULL) x WHERE started_at>=$1 AND started_at<$2 GROUP BY 1 ORDER BY 1", sp.from, sp.to)
	case "ai-campaigns":
		const talks = "count(a.id) AS calls,count(a.id) FILTER (WHERE a.questions>0) AS talks,count(a.id) FILTER (WHERE a.questions=0) AS quiet,count(a.id) FILTER (WHERE d.kind='success') AS wins,count(a.id) FILTER (WHERE a.outcome='person') AS person,count(a.id) FILTER (WHERE d.kind='callback') AS later,count(a.id) FILTER (WHERE d.kind='dnc') AS never,coalesce(avg(a.seconds) FILTER (WHERE a.questions>0),0)::int AS seconds,coalesce(sum(a.price),0)::float8 AS price"
		const from = " FROM ai_calls a JOIN calls c ON c.id=a.call_id LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE a.campaign_id IS NOT NULL AND a.ended_at IS NOT NULL AND a.started_at>=$1 AND a.started_at<$2 "
		one("totals", "SELECT "+talks+",max(a.currency) AS currency,(SELECT count(*) FROM calls c JOIN campaigns k ON k.id=c.campaign_id WHERE k.mode='ai' AND c.ended_at IS NOT NULL AND"+w+") AS dialled"+from, sp.from, sp.to)
		list("series", grid("count(x.id) FILTER (WHERE x.questions>0) AS talks,count(x.id) FILTER (WHERE x.questions=0) AS quiet", "ai_calls", "started_at", " AND x.campaign_id IS NOT NULL AND x.ended_at IS NOT NULL"), sp.from, sp.to, sp.tz)
		list("rows", "SELECT k.id,k.name,k.status,(SELECT g.name FROM ai_agents g WHERE g.id=k.agent_id) AS agent,y.*,(SELECT count(*) FROM calls c WHERE c.campaign_id=k.id AND c.ended_at IS NOT NULL AND"+w+") AS dialled,(SELECT count(*) FROM campaign_contacts z WHERE z.campaign_id=k.id AND z.status='pending') AS left FROM campaigns k JOIN LATERAL (SELECT "+talks+from+" AND a.campaign_id=k.id) y ON y.calls>0 ORDER BY y.calls DESC,k.name", sp.from, sp.to)
		list("results", "SELECT a.result AS name,count(*) AS n"+from+"AND a.result<>'' GROUP BY 1 ORDER BY 2 DESC,1 LIMIT 20", sp.from, sp.to)
		list("hours", "SELECT extract(hour FROM a.started_at AT TIME ZONE $3)::int AS hour,count(*) AS tries,count(*) FILTER (WHERE a.questions>0) AS people"+from+"GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	case "projects":
		projectReport(out, sp, one, list)
	case "visits":
		visitReport(out, sp, one, list)
	case "callers":
		// Phone companies mark numbers that call much and are hung up on. The share of answered calls falls then.
		const rang = "count(*) AS calls,count(*) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai')) AS people,count(*) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai') AND c.ended_at-c.answered_at<interval '6 seconds') AS short,count(*) FILTER (WHERE c.result='failed') AS failed"
		const out = " FROM calls c WHERE c.direction='outbound' AND c.source IN ('campaign','order','robo') AND c.ended_at IS NOT NULL AND c.from_number<>'' AND" + w
		one("totals", "SELECT count(DISTINCT c.from_number) AS numbers,"+rang+out, sp.from, sp.to)
		list("series", grid("count(x.id) FILTER (WHERE x.result IN ('answered','abandoned','ivr','ai')) AS people,count(x.id) FILTER (WHERE x.result NOT IN ('answered','abandoned','ivr','ai')) AS missed", "calls", "started_at", " AND x.source IN ('campaign','order','robo') AND x.direction='outbound' AND x.ended_at IS NOT NULL"), sp.from, sp.to, sp.tz)
		list("rows", "SELECT y.*,b.calls AS calls_before,b.people AS people_before,(y.days_used>0 AND y.calls/y.days_used>=150) AS much,(b.calls>=30 AND y.calls>=30 AND y.people::float8/y.calls<0.7*b.people::float8/b.calls) AS fell FROM (SELECT c.from_number AS number,count(DISTINCT (c.started_at AT TIME ZONE $3)::date) AS days_used,"+rang+out+"GROUP BY 1) y LEFT JOIN LATERAL (SELECT count(*) AS calls,count(*) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai')) AS people FROM calls c WHERE c.direction='outbound' AND c.source IN ('campaign','order','robo') AND c.from_number=y.number AND c.started_at>=$1::timestamptz-($2::timestamptz-$1::timestamptz) AND c.started_at<$1) b ON true ORDER BY y.calls DESC LIMIT 300", sp.from, sp.to, sp.tz)
		list("rests", "SELECT r.number,(SELECT n.label FROM numbers n WHERE n.number=r.number AND n.company_id=r.company_id) AS label,r.began_at,coalesce(r.ended_at,r.until) AS until,r.ended_at IS NULL AS now,r.why,r.calls,r.rate,r.rate_before,r.short FROM caller_rests r WHERE r.began_at<$2 AND coalesce(r.ended_at,r.until)>=$1 ORDER BY r.began_at DESC LIMIT 100", sp.from, sp.to)
	case "orders":
		orderReport(out, sp, one, list, 0)
		list("stores", "SELECT coalesce(s.name,'API and files') AS name,"+orderSums+" FROM orders o LEFT JOIN stores s ON s.id=o.store_id WHERE o.kind='order' AND o.created_at>=$1 AND o.created_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 50", sp.from, sp.to)
		list("ways", "SELECT decided_by AS name,count(*) AS n FROM orders WHERE kind='order' AND status IN ('confirmed','cancelled') AND decided_by<>'' AND created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("tries", "SELECT attempts AS name,count(*) AS n FROM orders WHERE kind='order' AND status IN ('confirmed','cancelled') AND attempts>0 AND created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 1 LIMIT 10", sp.from, sp.to)
		list("hours", "SELECT extract(hour FROM c.started_at AT TIME ZONE $3)::int AS hour,count(*) AS tries,count(c.answered_at) AS people FROM calls c WHERE c.source='order' AND"+w+"GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	case "risk":
		const o = " FROM orders o WHERE o.kind='order' AND o.external_id NOT LIKE 'test-%' AND o.created_at>=$1 AND o.created_at<$2 "
		const ends = "count(*) AS orders,count(*) FILTER (WHERE o.delivery='delivered') AS delivered,count(*) FILTER (WHERE o.delivery='returned') AS returned"
		one("totals", "SELECT "+ends+",count(*) FILTER (WHERE o.status='cancelled') AS cancelled,coalesce(sum(o.amount) FILTER (WHERE o.delivery='returned'),0)::float8 AS lost,coalesce(sum(o.amount) FILTER (WHERE o.status='cancelled'),0)::float8 AS stopped,count(*) FILTER (WHERE o.decided_by='rule' AND o.status='cancelled') AS by_rule,count(*) FILTER (WHERE NOT o.address_ok) AS bad_address,count(*) FILTER (WHERE o.old_address<>'') AS new_address,mode() WITHIN GROUP (ORDER BY o.currency) AS currency,(SELECT count(*) FROM blocked_buyers) AS blocked"+o, sp.from, sp.to)
		list("series", grid("count(x.id) FILTER (WHERE x.delivery='delivered') AS delivered,count(x.id) FILTER (WHERE x.delivery='returned') AS returned", "orders", "created_at", " AND x.kind='order' AND x.external_id NOT LIKE 'test-%'"), sp.from, sp.to, sp.tz)
		list("levels", "SELECT CASE WHEN o.risk>=u.risk_high THEN 'high' WHEN o.risk>=u.risk_mid THEN 'medium' ELSE 'low' END AS name,"+ends+",count(*) FILTER (WHERE o.status='confirmed') AS confirmed,count(*) FILTER (WHERE o.status='cancelled') AS cancelled FROM orders o JOIN order_setup u ON u.company_id=o.company_id WHERE o.kind='order' AND o.external_id NOT LIKE 'test-%' AND o.created_at>=$1 AND o.created_at<$2 GROUP BY 1,u.risk_high,u.risk_mid ORDER BY min(o.risk) DESC", sp.from, sp.to)
		list("signs", "SELECT w->>'name' AS name,"+ends+" FROM orders o,jsonb_array_elements(o.risk_why) w WHERE o.kind='order' AND o.external_id NOT LIKE 'test-%' AND o.created_at>=$1 AND o.created_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 50", sp.from, sp.to)
		list("cities", "SELECT initcap(o.city) AS name,"+ends+",coalesce(sum(o.amount) FILTER (WHERE o.delivery='returned'),0)::float8 AS lost"+o+"AND o.city<>'' GROUP BY 1 ORDER BY returned DESC,orders DESC LIMIT 30", sp.from, sp.to)
		list("products", "SELECT i->>'name' AS name,"+ends+" FROM orders o,jsonb_array_elements(CASE WHEN jsonb_typeof(o.items)='array' THEN o.items ELSE '[]' END) i WHERE o.kind='order' AND o.external_id NOT LIKE 'test-%' AND o.created_at>=$1 AND o.created_at<$2 GROUP BY 1 HAVING count(*) FILTER (WHERE o.delivery='returned')>0 ORDER BY returned DESC,orders LIMIT 20", sp.from, sp.to)
		one("again", "SELECT count(*) AS calls,count(*) FILTER (WHERE status='confirmed') AS yes,count(*) FILTER (WHERE status='cancelled') AS no FROM orders WHERE kind='undelivered' AND created_at>=$1 AND created_at<$2", sp.from, sp.to)
		one("codes", "SELECT count(*) AS n,count(*) FILTER (WHERE status='right') AS good,count(*) FILTER (WHERE way='call') AS calls FROM order_codes WHERE created_at>=$1 AND created_at<$2", sp.from, sp.to)
	case "offers":
		const o = " FROM orders o WHERE o.kind='order' AND o.created_at>=$1 AND o.created_at<$2 "
		one("totals", "SELECT count(*) FILTER (WHERE o.offer_state<>'') AS said,count(*) FILTER (WHERE o.offer_state='taken') AS taken,coalesce(sum(o.offer_amount) FILTER (WHERE o.offer_state='taken'),0)::float8 AS amount,count(*) FILTER (WHERE o.status='confirmed') AS confirmed,count(*) FILTER (WHERE o.paid>0) AS paid,coalesce(sum(o.paid),0)::float8 AS paid_amount,mode() WITHIN GROUP (ORDER BY o.currency) AS currency"+o, sp.from, sp.to)
		list("series", grid("coalesce(sum(x.offer_amount) FILTER (WHERE x.offer_state='taken'),0)::float8 AS offers", "orders", "created_at", " AND x.kind='order'"), sp.from, sp.to, sp.tz)
		list("rows", "SELECT f.id,f.name,f.item,f.active,f.price::float8,y.* FROM order_offers f JOIN LATERAL (SELECT count(*) AS said,count(*) FILTER (WHERE o.offer_state='taken') AS taken,coalesce(sum(o.offer_amount) FILTER (WHERE o.offer_state='taken'),0)::float8 AS amount"+o+"AND o.offer_id=f.id AND o.offer_state<>'') y ON true ORDER BY y.amount DESC,f.position LIMIT 100", sp.from, sp.to)
	case "customers":
		one("totals", "SELECT "+orderSums+" FROM orders WHERE kind='order' AND client_id IS NOT NULL AND created_at>=$1 AND created_at<$2", sp.from, sp.to)
		list("rows", "SELECT k.id,k.name,k.status,k.billing_on,k.balance::float8,k.low_balance::float8,y.*,z.* FROM clients k CROSS JOIN LATERAL (SELECT "+orderSums+" FROM orders WHERE kind='order' AND client_id=k.id AND created_at>=$1 AND created_at<$2) y CROSS JOIN LATERAL (SELECT count(*) AS calls,coalesce(sum(client_billed_seconds),0) AS billed,coalesce(sum(client_price),0)::float8 AS price,coalesce(sum(price),0)::float8 AS paid FROM call_charges WHERE client_id=k.id AND status='done' AND started_at>=$1 AND started_at<$2) z ORDER BY y.orders DESC,k.name LIMIT 500", sp.from, sp.to)
	case "tickets":
		const made, done, own = " t.created_at>=$1 AND t.created_at<$2 ", " t.resolved_at>=$1 AND t.resolved_at<$2 ", " FROM tickets t WHERE t.merged_into IS NULL "
		// Kept: the targets that a ticket had and that were not missed.
		const sums = "count(*) FILTER (WHERE" + made + ") AS opened,count(*) FILTER (WHERE" + done + ") AS solved,count(*) FILTER (WHERE t.status<>'resolved') AS open,(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM t.first_at-t.created_at)) FILTER (WHERE" + made + "AND t.first_need AND t.first_at IS NOT NULL))::int AS first_seconds,(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM t.resolved_at-t.created_at)) FILTER (WHERE" + done + "))::int AS solve_seconds," +
			"count(*) FILTER (WHERE" + made + "AND t.target_id IS NOT NULL) AS aimed,count(*) FILTER (WHERE" + made + "AND t.target_id IS NOT NULL AND t.late='{}') AS kept,count(*) FILTER (WHERE" + made + "AND t.reopened>0) AS reopened,count(t.rating) FILTER (WHERE t.rated_at>=$1 AND t.rated_at<$2) AS rated,(avg(t.rating) FILTER (WHERE t.rated_at>=$1 AND t.rated_at<$2))::float8 AS rating"
		one("totals", "SELECT "+sums+",count(*) FILTER (WHERE t.status<>'resolved' AND "+ticketDue+"<now()) AS late,count(*) FILTER (WHERE t.status='open' AND t.assignee_id IS NULL) AS nobody"+own, sp.from, sp.to)
		list("series", "SELECT to_char(g,'"+fm+"') AS t,(SELECT count(*) FROM tickets WHERE merged_into IS NULL AND created_at>=(g AT TIME ZONE $3) AND created_at<((g+interval '1 "+sp.step+"') AT TIME ZONE $3)) AS opened,(SELECT count(*) FROM tickets WHERE merged_into IS NULL AND resolved_at>=(g AT TIME ZONE $3) AND resolved_at<((g+interval '1 "+sp.step+"') AT TIME ZONE $3)) AS solved FROM generate_series($1::timestamptz AT TIME ZONE $3,($2::timestamptz AT TIME ZONE $3)-interval '1 minute',interval '1 "+sp.step+"') g ORDER BY g", sp.from, sp.to, sp.tz)
		list("priorities", "SELECT t.priority AS name,count(*) AS n"+own+"AND t.status<>'resolved' GROUP BY 1 ORDER BY 2 DESC")
		list("ages", "SELECT CASE WHEN a<1 THEN 'Today' WHEN a<3 THEN '1 to 3 days' WHEN a<7 THEN '3 to 7 days' WHEN a<30 THEN '1 to 4 weeks' ELSE 'Older' END AS name,count(*) AS n FROM (SELECT extract(epoch FROM now()-t.created_at)/86400 AS a"+own+"AND t.status<>'resolved') x GROUP BY 1 ORDER BY min(a)")
		list("sources", "SELECT t.source AS name,count(*) AS n"+own+"AND"+made+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("missed", "SELECT x AS name,count(*) AS n FROM tickets t,unnest(t.late) x WHERE t.merged_into IS NULL AND"+made+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("ratings", "SELECT g AS name,(SELECT count(*) FROM tickets t WHERE t.rating=g AND t.rated_at>=$1 AND t.rated_at<$2) AS n FROM generate_series(1,5) g ORDER BY 1 DESC", sp.from, sp.to)
		busy := "HAVING count(*) FILTER (WHERE" + made + "OR" + done + "OR t.status<>'resolved')>0 ORDER BY 2 DESC,1 LIMIT 200"
		list("kinds", "SELECT coalesce((SELECT k.name FROM ticket_kinds k WHERE k.id=t.kind_id),'No category') AS name,"+sums+own+"GROUP BY 1 "+busy, sp.from, sp.to)
		list("teams", "SELECT coalesce((SELECT m.name FROM ticket_teams m WHERE m.id=t.team_id),'No team') AS name,"+sums+own+"GROUP BY 1 "+busy, sp.from, sp.to)
		list("rows", "SELECT coalesce((SELECT u.name FROM users u WHERE u.id=t.assignee_id),'Nobody yet') AS name,"+sums+own+"GROUP BY 1 "+busy, sp.from, sp.to)
		list("said", "SELECT t.id,"+ticketRef+" AS ref,t.subject,t.rating,t.rating_text AS text,t.rated_at AS at,(SELECT u.name FROM users u WHERE u.id=t.assignee_id) AS person"+own+"AND t.rated_at>=$1 AND t.rated_at<$2 AND t.rating_text<>'' ORDER BY t.rated_at DESC LIMIT 20", sp.from, sp.to)
		{ // time that people wrote down
			const spent = " FROM ticket_times x JOIN tickets t ON t.id=x.ticket_id WHERE x.seconds IS NOT NULL AND x.started_at>=$1 AND x.started_at<$2 "
			const time = "sum(x.seconds)::bigint AS seconds,coalesce(sum(x.seconds) FILTER (WHERE x.billable),0)::bigint AS billable,coalesce(sum(x.seconds) FILTER (WHERE x.bill_id IS NOT NULL),0)::bigint AS billed,count(DISTINCT x.ticket_id) AS tickets"
			one("time", "SELECT coalesce(sum(x.seconds),0)::bigint AS seconds,coalesce(sum(x.seconds) FILTER (WHERE x.billable),0)::bigint AS billable,coalesce(sum(x.seconds) FILTER (WHERE x.bill_id IS NOT NULL),0)::bigint AS billed,count(DISTINCT x.ticket_id) AS tickets"+spent, sp.from, sp.to)
			list("time_people", "SELECT coalesce((SELECT u.name FROM users u WHERE u.id=x.user_id),x.who) AS name,"+time+spent+"GROUP BY 1 ORDER BY 2 DESC LIMIT 200", sp.from, sp.to)
			list("time_kinds", "SELECT coalesce((SELECT k.name FROM ticket_kinds k WHERE k.id=t.kind_id),'No category') AS name,"+time+spent+"GROUP BY 1 ORDER BY 2 DESC LIMIT 200", sp.from, sp.to)
			list("time_customers", "SELECT coalesce((SELECT coalesce(nullif(k.organization,''),nullif(k.name,''),k.phone) FROM contacts k WHERE k.id=t.contact_id),nullif(t.email,''),'Not known') AS name,"+time+spent+"GROUP BY 1 ORDER BY 2 DESC LIMIT 50", sp.from, sp.to)
		}
	case "ai":
		const in = " at>=$1 AND at<$2 "
		// A conversation is solved by the AI when it was not handed over and nobody of the team wrote in it.
		one("totals", `SELECT count(*) FILTER (WHERE error='' AND purpose NOT IN ('hear','speak','call')) AS answers,round(coalesce(sum(seconds),0)/60,1)::float8 AS minutes,count(*) FILTER (WHERE error<>'') AS failed,count(DISTINCT conversation_id) FILTER (WHERE purpose='answer' AND error='') AS conversations,count(DISTINCT conversation_id) FILTER (WHERE purpose='answer' AND outcome='handed') AS handed,
			(SELECT count(*) FROM (SELECT conversation_id AS cid,bool_or(outcome='handed') AS h FROM ai_runs WHERE purpose='answer' AND error='' AND`+in+`AND conversation_id IS NOT NULL GROUP BY 1) y WHERE NOT h AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id=y.cid AND m.direction='out' AND m.user_id IS NOT NULL AND m.created_at>=$1 AND m.created_at<$2)) AS solved,
			coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY ms) FILTER (WHERE purpose='answer' AND error=''),0)::int AS ms,coalesce(sum(price),0)::float8 AS price,coalesce(max(currency),'') AS currency FROM ai_runs WHERE`+in, sp.from, sp.to)
		list("series", grid("count(x.id) FILTER (WHERE x.outcome<>'handed') AS answers,count(x.id) FILTER (WHERE x.outcome='handed') AS handed", "ai_runs", "at", " AND x.error='' AND x.purpose NOT IN ('hear','speak','call')"), sp.from, sp.to, sp.tz)
		list("uses", "SELECT purpose AS name,count(*) AS n FROM ai_runs WHERE error='' AND"+in+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("rows", "SELECT coalesce(g.name,'No agent') AS name,count(*) AS answers,count(DISTINCT r.conversation_id) AS conversations,count(*) FILTER (WHERE r.outcome='handed') AS handed FROM ai_runs r LEFT JOIN ai_agents g ON g.id=r.agent_id WHERE r.purpose IN ('answer','draft') AND r.error='' AND r.at>=$1 AND r.at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("questions", "SELECT question AS name,times AS n FROM ai_questions WHERE status='open' AND last_at>=$1 AND last_at<$2 ORDER BY times DESC LIMIT 8", sp.from, sp.to)
	case "flows":
		flowReport(out, sp, one, list, grid)
	case "speech":
		speechReport(sp, one, list, grid)
	case "ai-calls":
		aiCallsReport(sp, one, list, grid)
	case "customer-value":
		customersReport(sp, one, list)
	case "web-calls":
		lineReport(sp, one, list, grid)
	case "chat-flows":
		chatFlowReport(sp, one, list, grid)
	case "chat-apps":
		appReport(sp, one, list, grid)
	case "website-chat":
		webReport(sp, one, list, grid)
	case "website":
		siteReport(sp, one, list, grid)
	case "email", "sms", "robo", "push", "telegram":
		outreachReport(kind, sp, one, list, grid)
	case "posts":
		postsReport(sp, one, list, grid)
	case "ads":
		adsReport(sp, one, list, grid)
	case "rewards":
		rewardReport(sp, one, list, grid)
	case "search":
		searchReport(sp, one, list)
	case "help":
		helpReport(sp, one, list)
	case "blog":
		blogReport(sp, one, list)
	case "events":
		eventReport(sp, one, list, grid)
	case "feedback":
		feedbackReport(sp, one, list, grid)
	case "marketing":
		marketingReport(sp, one, list, grid)
	case "messages":
		one("totals", "SELECT count(*) FILTER (WHERE direction='in') AS received,count(*) FILTER (WHERE direction='out') AS sent,count(*) FILTER (WHERE direction='out' AND status='failed') AS failed,count(DISTINCT conversation_id) AS conversations FROM messages WHERE created_at>=$1 AND created_at<$2", sp.from, sp.to)
		list("series", grid("count(x.id) FILTER (WHERE x.direction='in') AS received,count(x.id) FILTER (WHERE x.direction='out') AS sent", "messages", "created_at", ""), sp.from, sp.to, sp.tz)
		list("channels", "SELECT a.channel AS name,count(*) AS n FROM messages m JOIN conversations v ON v.id=m.conversation_id JOIN meta_accounts a ON a.id=v.account_id WHERE m.created_at>=$1 AND m.created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("rows", "SELECT u.name,count(*) AS sent,count(DISTINCT m.conversation_id) AS conversations FROM messages m JOIN users u ON u.id=m.user_id WHERE m.direction='out' AND m.created_at>=$1 AND m.created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		// How long people waited for the first reply.
		one("speed", "SELECT coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY s),0)::int AS median FROM (SELECT extract(epoch FROM (SELECT min(o.created_at) FROM messages o WHERE o.conversation_id=m.conversation_id AND o.direction='out' AND o.user_id IS NOT NULL AND o.created_at>m.created_at)-m.created_at) AS s FROM messages m WHERE m.direction='in' AND m.created_at>=$1 AND m.created_at<$2 AND NOT EXISTS (SELECT 1 FROM messages p WHERE p.conversation_id=m.conversation_id AND p.id=(SELECT max(id) FROM messages q WHERE q.conversation_id=m.conversation_id AND q.id<m.id) AND p.direction='in')) y WHERE s IS NOT NULL", sp.from, sp.to)
		// Each rating belongs to the person who looked after the conversation, or who wrote last.
		list("ratings", "SELECT g AS name,count(v.id) AS n FROM generate_series(5,1,-1) g LEFT JOIN conversations v ON v.rating=g AND v.rated_at>=$1 AND v.rated_at<$2 GROUP BY 1 ORDER BY 1 DESC", sp.from, sp.to)
		list("rated", "SELECT coalesce(u.name,'AI or automatic') AS name,round(avg(v.rating),1)::float8 AS stars,count(*) AS n FROM conversations v LEFT JOIN users u ON u.id=coalesce(v.assignee_id,(SELECT m.user_id FROM messages m WHERE m.conversation_id=v.id AND m.user_id IS NOT NULL AND m.created_at<=v.rated_at ORDER BY m.id DESC LIMIT 1)) WHERE v.rating IS NOT NULL AND v.rated_at>=$1 AND v.rated_at<$2 GROUP BY 1 ORDER BY 2 DESC,3 DESC LIMIT 20", sp.from, sp.to)
		list("rules", "SELECT r.name,r.kind,count(*) AS n,count(DISTINCT x.conversation_id) AS conversations FROM chat_rule_runs x JOIN chat_rules r ON r.id=x.rule_id WHERE x.at>=$1 AND x.at<$2 GROUP BY r.id ORDER BY 3 DESC LIMIT 10", sp.from, sp.to)
		list("writers", "SELECT CASE WHEN ai THEN 'AI' WHEN user_id IS NOT NULL THEN 'People' ELSE 'Automatic' END AS name,count(*) AS n FROM messages WHERE direction='out' AND created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("hours", "SELECT extract(hour FROM created_at AT TIME ZONE $3)::int AS hour,count(*) AS n FROM messages WHERE direction='in' AND created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	case "chat-sales":
		chatSalesReport(sp, one, list, grid)
	case "whatsapp":
		whatsappReport(sp, one, list)
	case "whatsapp-calls":
		waCallReport(sp, one, list)
	case "parcels":
		parcelReport(sp, one, list)
	case "delivery-problems":
		caseReport(sp, one, list)
	case "practice":
		drillReport(sp, one, list)
	case "customer-returns":
		returnReport(sp, one, list)
	case "leads":
		leadReport(sp, one, list, grid)
	case "meetings":
		meetingReport(sp, one, list, grid)
	case "quotes":
		quoteReport(sp, one, list, grid)
	case "video":
		videoReport(sp, one, list, grid)
	case "faxes":
		faxReport(sp, one, list, grid)
	case "documents":
		paperReport(sp, one, list, grid)
	case "invoices":
		billReport(sp, one, list)
	case "payments":
		const in = "p.created_at>=$1 AND p.created_at<$2"
		one("totals", "SELECT count(*) AS asked,count(*) FILTER (WHERE status IN ('paid','returned')) AS paid,count(*) FILTER (WHERE opened_at IS NOT NULL) AS opened,count(*) FILTER (WHERE status='check') AS checking,count(*) FILTER (WHERE status='open') AS open,count(*) FILTER (WHERE status='expired') AS expired,coalesce(sum("+inCur("amount", "currency", "$3")+") FILTER (WHERE status='paid'),0)::float8 AS amount,coalesce(sum("+inCur("amount", "currency", "$3")+") FILTER (WHERE status IN ('open','check')),0)::float8 AS waiting,coalesce(sum("+inCur("amount", "currency", "$3")+") FILTER (WHERE status='returned'),0)::float8 AS returned,coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM paid_at-created_at)/60) FILTER (WHERE paid_at IS NOT NULL),0)::float8 AS minutes,$3::text AS currency FROM payments p WHERE "+in, sp.from, sp.to, sp.cur)
		list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,count(p.id) FILTER (WHERE p.status IN ('paid','returned')) AS paid,count(p.id) FILTER (WHERE p.status NOT IN ('paid','returned')) AS unpaid FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN payments p ON (p.created_at AT TIME ZONE $3)::date=d::date AND "+in+" GROUP BY d ORDER BY d", sp.from, sp.to, sp.tz)
		list("methods", "SELECT coalesce(m.name,nullif(p.by_hand,''),'Deleted') AS name,p.currency,count(*) AS n,sum(p.amount)::float8 AS amount FROM payments p LEFT JOIN pay_methods m ON m.id=p.method_id WHERE p.status='paid' AND p.paid_at>=$1 AND p.paid_at<$2 GROUP BY 1,2 ORDER BY amount DESC", sp.from, sp.to)
		list("people", "SELECT coalesce(u.name,'Automatic') AS name,count(*) AS asked,count(*) FILTER (WHERE p.status IN ('paid','returned')) AS paid,coalesce(sum("+inCur("p.amount", "p.currency", "$3")+") FILTER (WHERE p.status='paid'),0)::float8 AS amount FROM payments p LEFT JOIN users u ON u.id=p.user_id WHERE "+in+" GROUP BY 1 ORDER BY asked DESC", sp.from, sp.to, sp.cur)
	case "lines":
		one("totals", "SELECT count(*) AS calls,count(*) FILTER (WHERE direction='inbound') AS inbound,count(*) FILTER (WHERE direction='outbound') AS outbound,count(*) FILTER (WHERE direction='outbound' AND answered_at IS NOT NULL) AS out_answered,count(*) FILTER (WHERE direction='outbound' AND result IN ('failed','bad_number')) AS out_failed FROM calls c WHERE direction<>'internal' AND"+w, sp.from, sp.to)
		list("series", calls("count(c.id) FILTER (WHERE c.direction='inbound') AS inbound,count(c.id) FILTER (WHERE c.direction='outbound') AS outbound"), sp.from, sp.to, sp.tz)
		list("rows", "SELECT coalesce(t.name,'No line') AS name,count(*) AS calls,count(*) FILTER (WHERE c.direction='inbound') AS inbound,count(*) FILTER (WHERE c.direction='outbound') AS outbound,count(*) FILTER (WHERE c.direction='outbound' AND c.answered_at IS NOT NULL) AS out_answered,count(*) FILTER (WHERE c.direction='outbound' AND c.result='failed') AS failed,coalesce(avg(c.talk_seconds) FILTER (WHERE c.talk_seconds>0),0)::int AS avg_talk,coalesce(sum(c.talk_seconds),0) AS talk FROM calls c LEFT JOIN trunks t ON t.id=c.trunk_id WHERE c.direction<>'internal' AND"+w+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("numbers", "SELECT c.to_number AS number,coalesce(max(n.label),'') AS label,count(*) AS calls,count(c.connected_at) AS answered,count(*) FILTER (WHERE c.result='abandoned') AS abandoned FROM calls c LEFT JOIN numbers n ON n.number=c.to_number WHERE c.direction='inbound' AND"+w+"GROUP BY 1 ORDER BY 3 DESC LIMIT 100", sp.from, sp.to)
	case "attendance":
		list("rows", `SELECT u.id,u.name,min(l.started_at) FILTER (WHERE l.state<>'offline') AS first_at,count(DISTINCT (l.started_at AT TIME ZONE $3)::date) FILTER (WHERE l.state<>'offline') AS days,
			coalesce(sum(secs) FILTER (WHERE l.state<>'offline'),0)::int AS signed_in,coalesce(sum(secs) FILTER (WHERE l.state IN ('on_call','ringing')),0)::int AS talk,coalesce(sum(secs) FILTER (WHERE l.state='available'),0)::int AS free,coalesce(sum(secs) FILTER (WHERE l.state='wrapup'),0)::int AS wrapup,coalesce(sum(secs) FILTER (WHERE l.state='break'),0)::int AS break,
			(SELECT coalesce(sum(extract(epoch FROM least(s.ends_at,$2)-greatest(s.starts_at,$1))),0)::int FROM shifts s WHERE NOT s.draft AND s.user_id=u.id AND s.starts_at<$2 AND s.ends_at>$1) AS planned,
			(SELECT count(*) FROM shifts s WHERE NOT s.draft AND s.user_id=u.id AND s.starts_at>=$1 AND s.starts_at<least($2,now()-coalesce((SELECT p.late_min FROM plan_setup p WHERE p.company_id=u.company_id),5)*interval '1 minute')) AS shifts,
			(SELECT count(*) FROM shifts s CROSS JOIN LATERAL (SELECT min(g.started_at) AS at FROM agent_state_log g WHERE g.user_id=s.user_id AND g.state<>'offline' AND g.started_at<s.ends_at AND coalesce(g.ended_at,now())>s.starts_at) g WHERE NOT s.draft AND s.user_id=u.id AND s.starts_at>=$1 AND s.starts_at<least($2,now()) AND g.at>s.starts_at+coalesce((SELECT p.late_min FROM plan_setup p WHERE p.company_id=u.company_id),5)*interval '1 minute') AS late,
			(SELECT count(*) FROM shifts s WHERE NOT s.draft AND s.user_id=u.id AND s.starts_at>=$1 AND s.ends_at<least($2,now()) AND NOT EXISTS (SELECT 1 FROM agent_state_log g WHERE g.user_id=s.user_id AND g.state<>'offline' AND g.started_at<s.ends_at AND coalesce(g.ended_at,now())>s.starts_at)) AS missed,
			(SELECT coalesce(sum(l.days),0)::float8 FROM leaves l WHERE l.user_id=u.id AND l.state='approved' AND l.starts_at>=$1 AND l.starts_at<$2) AS leave_days
			FROM users u LEFT JOIN LATERAL (SELECT state,started_at,extract(epoch FROM least(coalesce(ended_at,now()),$2)-greatest(started_at,$1)) AS secs FROM agent_state_log WHERE user_id=u.id AND started_at<$2 AND coalesce(ended_at,now())>$1) l ON true WHERE u.status='active' AND u.client_id IS NULL GROUP BY u.id ORDER BY signed_in DESC,u.name`, sp.from, sp.to, sp.tz)
		list("breaks", "SELECT coalesce(nullif(reason,''),'Break') AS name,sum(extract(epoch FROM least(coalesce(ended_at,now()),$2)-greatest(started_at,$1)))::int/60 AS n FROM agent_state_log WHERE state='break' AND started_at<$2 AND coalesce(ended_at,now())>$1 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	}
}
