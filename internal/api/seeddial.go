package api

import "fmt"

// seedDial makes a campaign with three lead lists, people in several countries, and calls of the last days.
func seedDial(run func(string, ...any), ins func(string, ...any) int64, co, queue int64, agents []int64) {
	camp := ins(`INSERT INTO campaigns(company_id,name,mode,status,queue_id,max_channels,timezone,window_start,window_end,days,script,callers,caller_max,mix,alt_mode,max_per_day,fresh_share,recycle,tries,created_at)
		VALUES($1,'Spring collection','progressive','paused',$2,10,'Asia/Karachi','10:00','20:00','{1,2,3,4,5,6}','Hello {{name}}, this is Northwind Living. The spring collection is here…','{922135550101,922135550100}',400,'share','next',3,60,'{"busy":15,"no_answer":180}','{"machine":2}',now()-interval '12 days')`, co, queue)
	for i, l := range []struct {
		name, about    string
		share, people  int
		first, reached int // the share of answered calls, in percent
	}{{"Website visitors", "Left their number on the website", 60, 140, 1000, 58}, {"Customers of last year", "Bought something in the last 12 months", 30, 90, 3000, 46}, {"Trade fair", "Visiting cards from the fair", 10, 60, 5000, 27}} {
		list := ins(`INSERT INTO dial_lists(company_id,campaign_id,name,about,share,position,columns,script) VALUES($1,$2,$3,$4,$5,$6,'[{"name":"City","kind":"text"},{"name":"Budget","kind":"number"}]',$7)`, co, camp, l.name, l.about, l.share, i+1, []string{"", "Hello {{name}}, thank you for your last order. As a customer you see the spring collection first…", ""}[i])
		run(`INSERT INTO campaign_contacts(company_id,list_id,name,phone,alts,data,added_at) SELECT $1,$2,(ARRAY['Adeel','Sana','Omar','Nadia','Faisal','Hira','Kamran','Maria','Tariq','Rabia','Junaid','Amna'])[1+g%12]||' '||(ARRAY['Khan','Malik','Sheikh','Butt','Raza','Qureshi','Siddiqui'])[1+g%7],
			CASE WHEN g%11=3 THEN '971505'||lpad(($3+g)::text,6,'0') WHEN g%11=7 THEN '447700'||lpad(($3+g)::text,6,'9') WHEN g%17=5 THEN '1212555'||lpad(($3+g)::text,4,'0') ELSE '92302'||lpad(($3*10+g)::text,7,'0') END,
			CASE WHEN g%4=0 THEN ARRAY['9242'||lpad(($3*10+g)::text,8,'3')] ELSE '{}'::text[] END,jsonb_build_object('City',(ARRAY['Lahore','Karachi','Islamabad','Multan','Dubai'])[1+g%5],'Budget',(20+g%9*15)::text),now()-interval '11 days' FROM generate_series(1,$4::int) g`, co, list, l.first, l.people)
		// Four of five were called, some of them more than once.
		run(fmt.Sprintf(`INSERT INTO calls(company_id,direction,source,status,from_number,to_number,campaign_id,list_id,lead_id,result,agent_id,started_at,answered_at,connected_at,ended_at,talk_seconds,hangup_by,disposition_id)
			SELECT $1,'outbound','campaign','ended',CASE WHEN x.id%%3=0 THEN '922135550100' ELSE '922135550101' END,x.phone,$2,$3,x.id,r.res,CASE WHEN r.res='answered' THEN ($4::bigint[])[1+(x.id+n)%%cardinality($4::bigint[])] END,s.at,CASE WHEN r.res IN ('answered','abandoned','machine') THEN s.at+interval '11 seconds' END,CASE WHEN r.res='answered' THEN s.at+interval '12 seconds' END,s.at+make_interval(secs=>CASE WHEN r.res='answered' THEN 12+t.talk ELSE 24 END),CASE WHEN r.res='answered' THEN t.talk ELSE 0 END,'customer',
				CASE WHEN r.res='answered' THEN (SELECT id FROM dispositions d WHERE d.company_id=$1 AND d.kind=CASE WHEN h.v<%d THEN 'success' WHEN h.v<60 THEN 'neutral' ELSE 'failure' END ORDER BY id LIMIT 1) END
			FROM campaign_contacts x CROSS JOIN generate_series(1,1+(x.id%%3)::int) n
			CROSS JOIN LATERAL (SELECT ('x'||substr(md5(x.id::text||n),1,6))::bit(24)::int%%100 AS v) h
			CROSS JOIN LATERAL (SELECT CASE WHEN (h.v*7+n*13)%%100<%d-n*6 THEN 'answered' WHEN h.v<30 THEN 'busy' WHEN h.v<36 THEN 'machine' WHEN h.v=37 THEN 'abandoned' ELSE 'no_answer' END AS res) r
			CROSS JOIN LATERAL (SELECT 30+h.v*4 AS talk) t
			CROSS JOIN LATERAL (SELECT date_trunc('day',now())-make_interval(days=>greatest(1,8-n*2-(x.id%%2)::int))+make_interval(hours=>5+(h.v*3)%%9,mins=>h.v%%60) AS at) s
			WHERE x.list_id=$3 AND x.id%%5<>0`, []int{26, 38, 12}[i], l.reached), co, camp, list, agents)
	}
	// Nobody is called after a conversation.
	run("DELETE FROM calls c WHERE c.campaign_id=$1 AND EXISTS (SELECT 1 FROM calls b WHERE b.lead_id=c.lead_id AND b.result='answered' AND b.started_at<c.started_at)", camp)
	run(`UPDATE campaign_contacts x SET calls=y.n,attempts=y.n,last_at=y.at,last_call_id=y.id,result=y.result,status=CASE WHEN y.result='answered' THEN 'done' WHEN y.n>=3 THEN 'failed' ELSE 'pending' END,next_attempt_at=now()+interval '2 hours'
		FROM (SELECT DISTINCT ON (lead_id) lead_id,id,result,started_at AS at,count(*) OVER (PARTITION BY lead_id) AS n FROM calls WHERE campaign_id=$1 ORDER BY lead_id,started_at DESC) y WHERE y.lead_id=x.id`, camp)
}
