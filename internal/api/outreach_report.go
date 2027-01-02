package api

// outreachReport counts emails, texts or robo calls of campaigns, and what customers bought in the 7 days after one.
func outreachReport(kind string, sp span, one, list query, grid func(cols, table, at, where string) string) {
	channel := map[string]string{"email": "email", "sms": "sms", "robo": "call", "push": "push", "telegram": "telegram"}[kind]
	of := " x.outreach_id IN (SELECT id FROM outreach WHERE channel='" + channel + "') AND x.turn NOT LIKE 'test%'"
	in := of + " AND x.sent_at>=$1 AND x.sent_at<$2"
	all := of + " AND (x.sent_at>=$1 AND x.sent_at<$2 OR x.sent_at IS NULL AND x.returned_at>=$1 AND x.returned_at<$2)" // with emails that were refused at once
	const sums = `count(x.sent_at) AS sent,count(*) FILTER (WHERE x.status IN ('delivered','answered')) AS delivered,count(x.opened_at) AS opened,count(x.clicked_at) AS clicked,count(x.replied_at) AS replied,count(x.stopped_at) AS stopped,count(x.returned_at) AS returned,count(x.spam_at) AS spam,count(*) FILTER (WHERE x.status='failed') AS failed,
		count(*) FILTER (WHERE x.status='no_answer') AS no_answer,count(*) FILTER (WHERE x.choice='yes') AS yes,count(*) FILTER (WHERE x.choice='no') AS no,count(*) FILTER (WHERE x.choice='agent') AS agent,count(*) FILTER (WHERE x.choice='sms') AS texted,count(*) FILTER (WHERE x.choice='machine') AS machine`
	one("totals", "SELECT "+sums+",$3::text AS currency FROM outreach_people x WHERE"+all, sp.from, sp.to, sp.cur)
	good := map[string]string{"email": "x.opened_at", "sms": "coalesce(x.clicked_at,x.replied_at)", "push": "x.clicked_at", "telegram": "coalesce(x.clicked_at,x.replied_at)", "robo": "CASE WHEN x.status='answered' THEN x.id END"}[kind]
	list("series", grid("count(x.id) AS sent,count("+good+") AS good", "outreach_people", "sent_at", " AND"+of), sp.from, sp.to, sp.tz)
	list("hours", "SELECT extract(hour FROM x.sent_at AT TIME ZONE $3)::int AS hour,count(*) AS tries,count("+good+") AS people FROM outreach_people x WHERE"+in+" GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	list("problems", "SELECT x.error AS name,count(*) AS n FROM outreach_people x WHERE x.status IN ('failed','skipped') AND x.error<>'' AND"+of+" AND coalesce(x.sent_at,x.next_at)>=$1 AND coalesce(x.sent_at,x.next_at)<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	list("rows", "WITH "+salesFrom+",sold AS (SELECT ref::bigint AS id,count(*) AS orders,"+money("true")+" AS amount FROM sales WHERE kind='campaign' GROUP BY 1) SELECT o.id,o.name,o.kind,g.*,coalesce(d.orders,0) AS orders,coalesce(d.amount,0) AS amount FROM outreach o JOIN LATERAL (SELECT "+sums+" FROM outreach_people x WHERE x.outreach_id=o.id AND"+all+") g ON g.sent+g.returned>0 LEFT JOIN sold d ON d.id=o.id WHERE o.channel='"+channel+"' ORDER BY g.sent DESC LIMIT 100", sp.from, sp.to, sp.cur)
	switch kind {
	case "email":
		list("links", "SELECT l.url AS name,sum(l.people)::int AS n FROM outreach_links l JOIN outreach o ON o.id=l.outreach_id AND o.channel='email' WHERE EXISTS (SELECT 1 FROM outreach_people x WHERE x.outreach_id=o.id AND x.sent_at>=$1 AND x.sent_at<$2) AND l.people>0 GROUP BY 1 ORDER BY 2 DESC LIMIT 10", sp.from, sp.to)
	case "sms":
		one("texts", "SELECT count(*) FILTER (WHERE direction='out') AS sent,coalesce(sum(parts) FILTER (WHERE direction='out' AND status<>'failed'),0) AS parts,count(*) FILTER (WHERE direction='in') AS received,count(*) FILTER (WHERE status='failed') AS failed,coalesce(sum(price),0)::float8 AS price,count(*) FILTER (WHERE way='rcs' AND direction='out' AND status<>'failed') AS rcs,count(*) FILTER (WHERE way='rcs' AND direction='out' AND read_at IS NOT NULL) AS seen,count(*) FILTER (WHERE fell<>'') AS fell FROM sms WHERE created_at>=$1 AND created_at<$2", sp.from, sp.to)
		list("sources", "SELECT source AS name,count(*) AS n FROM sms WHERE direction='out' AND created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("fell", "SELECT fell AS name,count(*) AS n FROM sms WHERE fell<>'' AND created_at>=$1 AND created_at<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	case "push":
		one("subs", "SELECT count(*) FILTER (WHERE created_at>=$1 AND created_at<$2) AS came,count(*) FILTER (WHERE status<>'on' AND ended_at>=$1 AND ended_at<$2) AS lost,count(*) FILTER (WHERE status='on') AS people,count(*) FILTER (WHERE status='on' AND contact_id IS NOT NULL) AS known FROM push_people WHERE user_id IS NULL", sp.from, sp.to)
		list("sources", "SELECT source AS name,count(*) AS n,count(shown_at) AS shown,count(clicked_at) AS clicked FROM pushes WHERE source<>'test' AND sent_at>=$1 AND sent_at<$2 GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
		list("browsers", "SELECT browser||' on a '||device AS name,count(*) AS n FROM push_people WHERE status='on' AND user_id IS NULL AND created_at<$2 AND $1<$2 GROUP BY 1 ORDER BY 2 DESC LIMIT 8", sp.from, sp.to)
	case "telegram":
		one("subs", "SELECT count(*) FILTER (WHERE p.first_at>=$1 AND p.first_at<$2) AS came,count(*) FILTER (WHERE p.gone_at>=$1 AND p.gone_at<$2) AS lost,count(*) FILTER (WHERE p.gone_at IS NULL AND p.offers) AS people,count(*) FILTER (WHERE p.gone_at IS NULL AND p.offers AND v.contact_id IS NOT NULL) AS known FROM "+appFrom+" WHERE t.kind IN ('telegram','line','viber') AND v.peer_id NOT LIKE 'biz-%'", sp.from, sp.to)
		list("links", "SELECT l.url AS name,sum(l.people)::int AS n FROM outreach_links l JOIN outreach o ON o.id=l.outreach_id AND o.channel='telegram' WHERE EXISTS (SELECT 1 FROM outreach_people x WHERE x.outreach_id=o.id AND x.sent_at>=$1 AND x.sent_at<$2) AND l.people>0 GROUP BY 1 ORDER BY 2 DESC LIMIT 10", sp.from, sp.to)
	case "robo":
		list("keys", "SELECT coalesce(nullif(k.v->>'label',''),x.choice) AS name,count(*) AS n FROM outreach_people x JOIN outreach o ON o.id=x.outreach_id LEFT JOIN LATERAL (SELECT v FROM jsonb_array_elements(CASE jsonb_typeof(o.content->'keys') WHEN 'array' THEN o.content->'keys' ELSE '[]' END) v WHERE v->>'key'=x.pressed LIMIT 1) k ON true WHERE x.pressed<>'' AND"+in+" GROUP BY 1 ORDER BY 2 DESC LIMIT 10", sp.from, sp.to)
		one("calls", "SELECT count(*) AS calls,coalesce(sum(extract(epoch FROM ended_at-answered_at)),0)::int AS seconds,(SELECT coalesce(sum(h.price),0)::float8 FROM call_charges h JOIN calls k ON k.id=h.call_id WHERE k.source='robo' AND k.started_at>=$1 AND k.started_at<$2) AS price FROM calls WHERE source='robo' AND started_at>=$1 AND started_at<$2", sp.from, sp.to)
	}
}
