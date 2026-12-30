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

// seedAIDial makes a campaign in which the AI agent talks to the people itself, with the answers of the last days.
func seedAIDial(run func(string, ...any), ins func(string, ...any) int64, co, agent int64) {
	camp := ins(`INSERT INTO campaigns(company_id,name,mode,status,queue_id,agent_id,max_channels,timezone,window_start,window_end,days,goal,opening,machine_text,questions,caller_id,recycle,created_at)
		VALUES($1,'Showroom invitation by AI','ai','paused',(SELECT min(id) FROM queues WHERE company_id=$1),$2,5,'Asia/Karachi','10:00','20:00','{1,2,3,4,5,6}',
		'Invite {{name}} to our new showroom in Lahore. It opens on Saturday, from 11 to 8, with 20 percent off sofas on the first day. Find out if they want to come and what they are looking for.',
		'Hello {{name}}, I am Zoya, the digital assistant of {{company}}. We open a new showroom in Lahore on Saturday. Do you have a minute?',
		'Hello {{name}}, this is {{company}}. Our new showroom opens on Saturday at 11. We would be happy to see you there. Goodbye!',
		'[{"name":"Wants to come","kind":"yes_no","need":true,"into":""},{"name":"Looks for","kind":"choice","options":"Sofa, Bed, Dining table, Lamps","need":false,"into":""},{"name":"Budget","kind":"number","need":false,"into":""},{"name":"City","kind":"text","need":false,"into":"city"}]',
		'922135550101','{"busy":15,"no_answer":180,"hung_up":240}',now()-interval '6 days')`, co, agent)
	list := ins("INSERT INTO dial_lists(company_id,campaign_id,name,about,share,position) VALUES($1,$2,'Customers in Lahore','Bought furniture in the last two years',100,1)", co, camp)
	run(`INSERT INTO campaign_contacts(company_id,list_id,name,phone,data,added_at) SELECT $1,$2,(ARRAY['Bushra','Danish','Erum','Fahad','Ghazala','Haris','Iqra','Kashif','Lubna','Moiz','Noreen','Osama'])[1+g%12]||' '||(ARRAY['Ansari','Bhatti','Chaudhry','Durrani','Farooqi','Gill','Hashmi'])[1+g%7],'923335'||lpad((610000+g*37)::text,6,'0'),'{}',now()-interval '6 days' FROM generate_series(1,90) g`, co, list)
	// Three of four were called once. How a talk went follows from the number of the person.
	run(`INSERT INTO calls(company_id,direction,source,status,from_number,to_number,campaign_id,list_id,lead_id,result,started_at,answered_at,ended_at,talk_seconds,hangup_by,disposition_id,notes)
		SELECT $1,'outbound','campaign','ended','922135550101',x.phone,$2,$3,x.id,CASE k.v WHEN 0 THEN 'no_answer' WHEN 1 THEN 'busy' WHEN 2 THEN 'machine' WHEN 3 THEN 'hung_up' ELSE 'ai' END,s.at,CASE WHEN k.v>1 THEN s.at END,s.at+make_interval(secs=>k.secs),CASE WHEN k.v>1 THEN k.secs ELSE 0 END,'customer',
			(SELECT d.id FROM dispositions d WHERE d.company_id=$1 AND d.kind=CASE WHEN k.v IN (4,5,6) THEN 'success' WHEN k.v IN (7,8) THEN 'neutral' WHEN k.v=9 THEN 'callback' WHEN k.v IN (10,11) THEN 'failure' END ORDER BY d.id LIMIT 1),
			CASE WHEN k.v IN (4,5,6) THEN 'Comes on Saturday.' WHEN k.v IN (7,8) THEN 'Wants to look at it later, not on the first day.' WHEN k.v=9 THEN 'Is driving. Asked for another call.' WHEN k.v IN (10,11) THEN 'Lives in another city now.' ELSE '' END
		FROM (SELECT c.*,row_number() OVER (ORDER BY c.id) AS n FROM campaign_contacts c WHERE c.list_id=$3) x CROSS JOIN LATERAL (SELECT ((x.n*7+x.n/12)%12)::int AS v,(38+(x.n*17)%75)::int AS secs) k
		CROSS JOIN LATERAL (SELECT date_trunc('day',now())-make_interval(days=>(1+x.n%5)::int)+make_interval(hours=>(6+x.n%8)::int,mins=>((x.n*13)%60)::int) AS at) s WHERE x.n%4<>0 ORDER BY s.at`, co, camp, list)
	run(`INSERT INTO ai_calls(company_id,call_id,agent_id,agent,phone,name,direction,campaign_id,started_at,ended_at,seconds,outcome,reason,summary,topic,mood,questions,answers,wait_ms,tools,price,currency,replies,result,note)
		SELECT $1,c.id,$2,'Zoya',c.to_number,x.name,'outbound',$3,c.answered_at,c.ended_at,c.talk_seconds,CASE WHEN c.result='hung_up' THEN 'left' WHEN d.kind='neutral' AND c.id%2=0 THEN 'person' ELSE 'done' END,CASE WHEN d.kind='neutral' AND c.id%2=0 THEN 'Asked about delivery of an earlier order' ELSE '' END,c.notes,CASE WHEN c.result='hung_up' THEN '' ELSE 'showroom' END,CASE d.kind WHEN 'success' THEN 'happy' WHEN 'failure' THEN 'neutral' ELSE CASE WHEN c.result='hung_up' THEN '' ELSE 'neutral' END END,
			CASE WHEN c.result='hung_up' THEN 0 ELSE 2+c.id%3 END,CASE WHEN c.result='hung_up' THEN 0 ELSE 3 END,900+(c.id*131)%900,CASE WHEN c.result='hung_up' THEN '{}'::text[] ELSE '{save_result,end_call}'::text[] END,ceil(c.talk_seconds/60.0)*4,'PKR',
			CASE d.kind WHEN 'success' THEN jsonb_build_object('Wants to come',true,'Looks for',(ARRAY['Sofa','Sofa','Bed','Dining table','Lamps'])[1+c.id%5],'Budget',40000+(c.id%9)*15000,'City','Lahore') WHEN 'neutral' THEN jsonb_build_object('Wants to come',false,'Looks for',(ARRAY['Bed','Sofa','Lamps'])[1+c.id%3]) WHEN 'failure' THEN jsonb_build_object('Wants to come',false,'City',(ARRAY['Karachi','Multan'])[1+c.id%2]) ELSE '{}'::jsonb END,coalesce(d.name,''),c.notes
		FROM calls c JOIN campaign_contacts x ON x.id=c.lead_id LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.campaign_id=$3 AND c.result IN ('ai','hung_up') ORDER BY c.id`, co, agent, camp)
	run(`INSERT INTO ai_call_lines(company_id,ai_call_id,at,who,text) SELECT $1,a.id,a.started_at+make_interval(secs=>l.s),l.who,l.t FROM ai_calls a CROSS JOIN LATERAL (VALUES
		(1,1,'ai','Hello '||a.name||', I am Zoya, the digital assistant of Northwind Living. We open a new showroom in Lahore on Saturday. Do you have a minute?'),
		(2,9,'caller',CASE WHEN a.result='' THEN NULL WHEN a.replies->>'Wants to come'='true' THEN 'Yes, that sounds nice. When does it open?' WHEN a.replies='{}' THEN 'I am driving now. Please call me again tomorrow.' ELSE 'Thank you, but not on that day.' END),
		(3,14,'ai',CASE WHEN a.result='' THEN NULL WHEN a.replies->>'Wants to come'='true' THEN 'At eleven, and sofas cost twenty percent less on the first day. What are you looking for?' WHEN a.replies='{}' THEN 'Of course. I call you tomorrow at eleven. Drive safely!' ELSE 'That is no problem. The showroom is open every day. Have a nice day!' END),
		(4,22,'caller',CASE WHEN a.replies->>'Wants to come'='true' THEN 'A '||lower(a.replies->>'Looks for')||'. We come on Saturday.' END),
		(5,27,'ai',CASE WHEN a.replies->>'Wants to come'='true' THEN 'Wonderful. We are happy to see you on Saturday. Goodbye!' END)) l(n,s,who,t) WHERE a.campaign_id=$2 AND l.t IS NOT NULL ORDER BY a.id,l.n`, co, camp)
	run(`UPDATE campaign_contacts x SET calls=1,attempts=1,last_at=c.started_at,last_call_id=c.id,result=CASE c.result WHEN 'ai' THEN 'answered' ELSE c.result END,status=CASE WHEN c.result='ai' AND NOT EXISTS (SELECT 1 FROM dispositions d WHERE d.id=c.disposition_id AND d.kind='callback') THEN 'done' ELSE 'pending' END,next_attempt_at=now()+interval '3 hours' FROM calls c WHERE c.campaign_id=$1 AND c.lead_id=x.id`, camp)
}
