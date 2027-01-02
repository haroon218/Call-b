package api

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Everything the platform knows about one person, table by table: how to count it, how to copy it and how it goes.
// TestEveryTableOfAPerson checks that a new table with a contact_id cannot be forgotten here.

// dataPart is one kind of data. In its SQL :co is the company, :ids the contacts, :ph their phone numbers and :em their email addresses.
type dataPart struct {
	Key, Label, Group string
	From, Cols, Order string
	How               string   // gone: deleted. blank: names and words are taken out, the figures stay. stop: lists that keep the person away
	Money             bool     // the law may ask to keep it for some years
	Erase             []string // :rows are the rows that may go now, for parts about money
	Tables            string   // which tables this covers
}

const theirs = "t.company_id=:co AND t.contact_id=ANY(:ids)"

const (
	paperParts = "t.title,t.does,t.status,t.fills,t.sent_at,t.done_at,t.hash,t.final_hash,CASE WHEN t.final_token<>'' OR t.token<>'' THEN 'files/document-'||t.id||'.pdf' END AS file,(SELECT jsonb_agg(jsonb_build_object('name',x.name,'role',x.part,'status',x.status,'opened_at',x.first_at,'seconds',x.seconds,'done_at',x.done_at,'ip',x.ip,'device',x.device,'answers',x.answers) ORDER BY x.n) FROM paper_people x WHERE x.paper_id=t.id AND x.contact_id=ANY(:ids)) AS parts,t.created_at"
	inPapers   = "t.company_id=:co AND t.contact_id=ANY(:ids) AND NOT coalesce(p.contact_id=ANY(:ids),false)" // the document belongs to somebody else
)

// by also finds rows without a contact, by the number or the address in them.
func by(where string) string {
	return "t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.contact_id IS NULL AND (" + where + "))"
}

var faxesOf = by("t.number=ANY(:ph)")

// filesOf are the files on the person, and on their deals and records.
const filesOf = "t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.deal_id IN (SELECT id FROM deals WHERE contact_id=ANY(:ids)) OR t.record_id IN (SELECT id FROM records WHERE contact_id=ANY(:ids)))"

// binOf are things in the recycle bin that are the person, belong to the person or carry the number or the address.
const binOf = "t.company_id=:co AND EXISTS (SELECT 1 FROM bin_rows b WHERE b.bin_id=t.id AND (b.tab='contacts' AND b.was->>'id' IN (SELECT i::text FROM unnest(:ids::bigint[]) i) OR b.was->>'contact_id' IN (SELECT i::text FROM unnest(:ids::bigint[]) i) OR b.was->>'phone_norm'=ANY(:ph) OR b.was->>'phone'=ANY(:ph) OR lower(b.was->>'email')=ANY(:em)))"

const (
	talkOf       = "t.company_id=:co AND t.link_id IS NOT NULL AND (t.link_res='contacts' AND t.link_id=ANY(:ids) OR t.link_res='deals' AND t.link_id IN (SELECT id FROM deals WHERE contact_id=ANY(:ids)) OR t.link_res='tickets' AND t.link_id IN (SELECT id FROM tickets WHERE contact_id=ANY(:ids)) OR t.link_res='calls' AND t.link_id IN (SELECT id FROM calls WHERE contact_id=ANY(:ids)) OR t.link_res='conversations' AND t.link_id IN (SELECT id FROM conversations WHERE contact_id=ANY(:ids)) OR t.link_res='orders' AND t.link_id IN (SELECT id FROM orders WHERE contact_id=ANY(:ids)) OR t.link_res='chat_orders' AND t.link_id IN (SELECT id FROM chat_orders WHERE contact_id=ANY(:ids)) OR t.link_res='quotes' AND t.link_id IN (SELECT id FROM quotes WHERE contact_id=ANY(:ids)) OR t.link_res='bills' AND t.link_id IN (SELECT id FROM bills WHERE contact_id=ANY(:ids)))"
	callsOf      = "t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.contact_id IS NULL AND (t.direction='inbound' AND t.from_number=ANY(:ph) OR t.direction='outbound' AND t.to_number=ANY(:ph)))"
	webCallsOf   = "t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.contact_id IS NULL AND (t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)))"
	chatsOf      = "c.company_id=:co AND (c.contact_id=ANY(:ids) OR c.contact_id IS NULL AND (c.peer_id=ANY(:ph) OR EXISTS (SELECT 1 FROM web_people w WHERE w.conversation_id=c.id AND (lower(w.email)=ANY(:em) OR w.phone=ANY(:ph))) OR EXISTS (SELECT 1 FROM chat_app_people w WHERE w.conversation_id=c.id AND (lower(w.email)=ANY(:em) OR w.phone=ANY(:ph)))))"
	ticketsOf    = "t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.contact_id IS NULL AND lower(t.email)=ANY(:em))"
	commissionOf = "t.company_id=:co AND (t.what='deal_won' AND t.ref_id IN (SELECT id FROM deals WHERE contact_id=ANY(:ids)) OR t.what='bill_sent' AND t.ref_id IN (SELECT id FROM bills WHERE contact_id=ANY(:ids)) OR t.what='bill_paid' AND t.ref_id IN (SELECT p.id FROM payments p JOIN bills b ON b.id=p.bill_id WHERE b.contact_id=ANY(:ids)) OR t.what LIKE 'order%' AND t.ref_id IN (SELECT id FROM orders WHERE company_id=:co AND (contact_id=ANY(:ids) OR phone=ANY(:ph) OR lower(email)=ANY(:em))) OR t.what='chat_sale' AND t.ref_id IN (SELECT id FROM chat_orders WHERE company_id=:co AND (contact_id=ANY(:ids) OR phone=ANY(:ph))) OR t.what='call_success' AND t.ref_id IN (SELECT id FROM calls WHERE company_id=:co AND (contact_id=ANY(:ids) OR from_number=ANY(:ph) OR to_number=ANY(:ph))) OR t.what='meeting_held' AND t.ref_id IN (SELECT id FROM meetings WHERE contact_id=ANY(:ids)))"
	stranger     = "'Deleted person'"
)

var dataParts = []dataPart{
	{Key: "talk", Label: "Messages of the team about the person", Group: "Your team", From: "talk_messages t WHERE " + talkOf, Cols: "t.at,t.link_title AS about", Order: "t.id", How: "blank", Tables: "talk_messages",
		Erase: []string{"UPDATE talk_messages t SET body='',link_title='Deleted person',link_res='',link_id=NULL,file_name='',token=NULL,deleted_at=coalesce(t.deleted_at,now()) WHERE " + talkOf}},
	{Key: "commission", Label: "Commission of the team for sales to the person", Group: "Your team", From: "comm_lines t WHERE " + commissionOf, Cols: "t.at,t.about", Order: "t.id", How: "blank",
		Erase: []string{"UPDATE comm_lines t SET about=" + stranger + ",question='',answer='' WHERE " + commissionOf}},
	{Key: "bin", Label: "In the recycle bin", Group: "Customers", From: "bin t WHERE " + binOf, Cols: "t.at AS deleted_at,t.title", Order: "t.id", How: "gone", Tables: "bin", Erase: []string{"DELETE FROM bin t WHERE " + binOf}},
	{Key: "profile", Label: "Contact", Group: "Customers", From: "contacts t WHERE t.company_id=:co AND t.id=ANY(:ids)", Order: "t.id", Tables: "contacts portal_people portal_keys portal_sessions journey_people contact_scores contact_value contact_points lead_log lead_waiting touches topic_choices sequence_people mkt_held blog_leads product_waits",
		Cols: "t.name,t.phone,t.alt_phone AS second_phone,t.email,t.organization AS company,t.job_title,t.address,t.city,t.status,t.source,t.tags,t.custom AS own_fields,t.score,t.lat AS latitude,t.lng AS longitude,(SELECT a.name FROM areas a WHERE a.id=t.area_id) AS area,t.created_at,t.updated_at,(SELECT jsonb_agg(p.name||': '||CASE WHEN c.yes THEN 'yes' ELSE 'no' END) FROM topic_choices c JOIN topics p ON p.id=c.topic_id WHERE c.contact_id=t.id) AS interests", How: "gone",
		Erase: []string{"UPDATE crm_pairs p SET base='{}' WHERE p.company_id=:co AND p.entity='contacts' AND p.row_id=ANY(:ids)", "DELETE FROM portal_sessions t WHERE t.company_id=:co AND (t.address=ANY(:em) OR t.address=ANY(:ph) OR t.way='contact' AND t.address=ANY(:ids::bigint[]::text[]))", "DELETE FROM portal_keys t WHERE t.company_id=:co AND (t.address=ANY(:em) OR t.address=ANY(:ph) OR t.contact_id=ANY(:ids))", "DELETE FROM contacts t WHERE t.company_id=:co AND t.id=ANY(:ids)"}},
	{Key: "notes", Label: "Notes about the person", Group: "Customers", From: "notes t WHERE " + theirs, Cols: "t.created_at,t.body AS note", Order: "t.id", How: "gone", Tables: "notes", Erase: []string{"DELETE FROM notes t WHERE " + theirs}},
	{Key: "tasks", Label: "Tasks", Group: "Customers", From: "tasks t WHERE " + theirs, Cols: "t.title,t.kind,t.due_at,t.done_at,t.notes", Order: "t.id", How: "gone", Tables: "tasks", Erase: []string{"DELETE FROM tasks t WHERE " + theirs}},
	{Key: "meetings", Label: "Meetings and bookings", Group: "Customers", From: "meetings t WHERE " + by("lower(t.guest->>'email')=ANY(:em) OR t.guest->>'phone'=ANY(:ph)"), Cols: "t.title,t.starts_at,t.ends_at,t.place,t.status,t.guest AS written_in_the_form,t.notes", Order: "t.starts_at", How: "gone", Tables: "meetings",
		Erase: []string{"DELETE FROM meetings t WHERE " + by("lower(t.guest->>'email')=ANY(:em) OR t.guest->>'phone'=ANY(:ph)")}},
	{Key: "projects", Label: "Projects", Group: "Customers", From: "projects t WHERE " + theirs, Cols: "'P-'||t.number AS number,t.name,t.about,t.status,t.starts_on,t.ends_on,(SELECT jsonb_agg(jsonb_build_object('step',x.name,'done_at',x.done_at) ORDER BY x.position,x.id) FROM project_steps x WHERE x.project_id=t.id) AS steps", Order: "t.id", How: "blank", Tables: "projects",
		Erase: []string{"UPDATE tasks k SET notes='' FROM projects t WHERE k.project_id=t.id AND " + theirs, "UPDATE projects t SET name=" + stranger + ",about='',shown=false,contact_id=NULL WHERE " + theirs}},
	{Key: "visits", Label: "Visits by your team", Group: "Customers", From: "field_visits t WHERE " + theirs, Cols: "t.day,t.at,t.status,t.aim,t.result,t.notes,t.in_at AS arrived_at,t.out_at AS left_at,t.in_lat AS latitude,t.in_lng AS longitude,(SELECT jsonb_object_agg(p->>'label',t.answers->(p->>'id')) FROM jsonb_array_elements(coalesce(t.steps,'[]')) p WHERE t.answers ? (p->>'id')) AS answers", Order: "t.id", How: "gone", Tables: "field_visits",
		Erase: []string{"DELETE FROM field_visits t WHERE " + theirs}},
	{Key: "files", Label: "Files about the person", Group: "Customers", From: "record_files t WHERE " + filesOf, Cols: "t.at,t.name,t.kind,t.note,t.ends_on,'files/kept-'||t.id||'-'||t.name AS file", Order: "t.id", How: "gone", Tables: "record_files", Erase: []string{"DELETE FROM record_files t WHERE " + filesOf}},
	{Key: "deals", Label: "Deals", Group: "Customers", From: "deals t WHERE " + theirs, Cols: "t.title,t.amount,t.currency,(SELECT s.name FROM stages s WHERE s.id=t.stage_id) AS stage,t.notes,t.custom AS own_fields,t.created_at,t.closed_at", Order: "t.id", How: "blank", Tables: "deals",
		Erase: []string{"UPDATE crm_pairs p SET base='{}' FROM deals t WHERE p.company_id=:co AND p.entity='deals' AND p.row_id=t.id AND " + theirs, "UPDATE deals t SET title=" + stranger + ",notes='',lost_note='',custom='{}',contact_id=NULL WHERE " + theirs}},
	{Key: "quotes", Label: "Quotes", Group: "Customers", From: "quotes t WHERE " + theirs, Cols: "t.number,t.title,t.items,t.total,t.currency,t.status,t.to_email,t.sent_at,t.opened_at,t.answered_at,t.signer,t.signer_role,t.signer_ip,t.signer_device,t.reason,t.reason_note,t.notes,(SELECT jsonb_agg(jsonb_build_object('at',e.at,'kind',e.kind,'text',e.note) ORDER BY e.id) FROM quote_events e WHERE e.quote_id=t.id AND e.kind IN ('question','answer')) AS questions,t.created_at", Order: "t.id", How: "blank", Tables: "quotes",
		Erase: []string{"DELETE FROM quote_versions v USING quotes t WHERE v.quote_id=t.id AND " + theirs, "UPDATE quote_events e SET who=CASE WHEN e.user_id IS NULL THEN '' ELSE e.who END,note='' FROM quotes t WHERE e.quote_id=t.id AND " + theirs,
			"UPDATE quotes t SET title=" + stranger + ",notes='',intro='',reason_note='',to_email='',signer=CASE WHEN signer<>'' THEN " + stranger + " ELSE '' END,signer_role='',signer_ip='',signer_device='',signature=NULL,seal='',doc=CASE WHEN doc IS NOT NULL THEN (doc-'intro')||jsonb_build_object('title'," + stranger + ",'to',jsonb_build_object('name'," + stranger + ")) END,contact_id=NULL WHERE " + theirs}},
	{Key: "bills", Label: "Invoices", Group: "Customers", From: "bills t WHERE " + theirs, Cols: "t.kind,t.label AS number,t.title,t.items,t.total,t.currency,t.paid,t.credited,t.status,t.date,t.due,t.to_email,t.sent_at,t.opened_at,t.notes,t.created_at", Order: "t.id", How: "blank", Tables: "bills",
		Erase: []string{"UPDATE bill_events e SET who=CASE WHEN e.user_id IS NULL THEN '' ELSE e.who END,note='' FROM bills t WHERE e.bill_id=t.id AND " + theirs, "DELETE FROM bills t WHERE t.status='draft' AND " + theirs,
			"UPDATE bills t SET title='',notes='',intro='',ref='',to_email='',remind=false,doc=CASE WHEN doc IS NOT NULL THEN (doc-'intro'-'ref')||jsonb_build_object('title','','to',jsonb_build_object('name'," + stranger + ")) END,contact_id=NULL WHERE " + theirs}},
	{Key: "bill_plans", Label: "Repeating invoices", Group: "Customers", From: "bill_plans t WHERE " + theirs, Cols: "t.title,t.every,t.items,t.total,t.currency,t.next_on,t.status,t.notes,t.created_at", Order: "t.id", How: "gone", Tables: "bill_plans", Erase: []string{"DELETE FROM bill_plans t WHERE " + theirs}},
	{Key: "records", Label: "Records of your own types", Group: "Customers", From: "records t WHERE " + theirs, Cols: "(SELECT y.name FROM record_types y WHERE y.id=t.type_id) AS kind,t.number,t.title,t.step,t.custom AS fields,t.created_at", Order: "t.id", How: "gone", Tables: "records", Erase: []string{"DELETE FROM records t WHERE " + theirs}},

	{Key: "calls", Label: "Calls", Group: "Calls", From: "calls t WHERE " + callsOf, Cols: "t.started_at,t.direction,t.from_number,t.to_number,t.talk_seconds AS seconds,t.result,t.notes,t.variables AS details,(SELECT x.summary FROM call_texts x WHERE x.call_id=t.id) AS summary,(SELECT nullif(x.replies,'{}') FROM ai_calls x WHERE x.call_id=t.id LIMIT 1) AS answers,(SELECT jsonb_agg(CASE l.who WHEN 'customer' THEN 'You: ' ELSE 'We: ' END||l.body ORDER BY l.at,l.id) FROM call_lines l WHERE l.call_id=t.id) AS text", Order: "t.id", How: "blank", Tables: "calls ai_calls",
		Erase: []string{
			"DELETE FROM call_lines l USING calls t WHERE l.call_id=t.id AND " + callsOf, "DELETE FROM call_texts l USING calls t WHERE l.call_id=t.id AND " + callsOf, "DELETE FROM call_hits l USING calls t WHERE l.call_id=t.id AND " + callsOf,
			"DELETE FROM ai_calls t WHERE " + by("t.phone=ANY(:ph)"), "DELETE FROM ai_calls l USING calls t WHERE l.call_id=t.id AND " + callsOf, "DELETE FROM call_events l USING calls t WHERE l.call_id=t.id AND " + callsOf,
			"UPDATE qa_reviews l SET comment='',evidence='{}',dispute='',answer='' FROM calls t WHERE l.call_id=t.id AND " + callsOf, "UPDATE call_charges l SET number='' FROM calls t WHERE l.call_id=t.id AND " + callsOf,
			"UPDATE queue_log l SET data2='',data='' FROM calls t WHERE t.linkedid<>'' AND l.callid=t.linkedid AND l.event='ENTERQUEUE' AND " + callsOf, "DELETE FROM cdr l USING calls t WHERE t.linkedid<>'' AND l.linkedid=t.linkedid AND " + callsOf, "DELETE FROM cel l USING calls t WHERE t.linkedid<>'' AND l.linkedid=t.linkedid AND " + callsOf,
			"DELETE FROM cdr l WHERE cardinality(:ph::text[])>0 AND (l.src=ANY(:ph) OR l.dst=ANY(:ph)) AND EXISTS (SELECT 1 FROM calls t WHERE t.linkedid=l.linkedid AND t.company_id=:co)",
			"UPDATE calls t SET from_number=CASE WHEN t.direction='inbound' THEN '' ELSE t.from_number END,to_number=CASE WHEN t.direction='outbound' THEN '' ELSE t.to_number END,notes='',variables='{}',wa_ref='',contact_id=NULL WHERE " + callsOf}},
	{Key: "web_calls", Label: "Calls over the website", Group: "Calls", From: "web_calls t WHERE " + webCallsOf, Cols: "t.created_at,t.name,t.phone,t.email,t.topic,t.page,t.device,t.browser", Order: "t.id", How: "blank", Tables: "web_calls",
		Erase: []string{"UPDATE web_calls t SET name='',phone='',email='',ip='',contact_id=NULL WHERE " + webCallsOf}},
	{Key: "recordings", Label: "Recordings and voicemails", Group: "Calls", From: "recordings r JOIN calls t ON t.id=r.call_id WHERE " + callsOf, Cols: "r.created_at,r.kind,r.seconds,r.words AS text,r.gist AS in_short,'files/recording-'||r.id||'.wav' AS file", Order: "r.id", How: "gone",
		Erase: []string{"DELETE FROM recordings r USING calls t WHERE t.id=r.call_id AND " + callsOf}},
	{Key: "callbacks", Label: "Callbacks they asked for", Group: "Calls", From: "callbacks t WHERE " + by("t.phone=ANY(:ph)"), Cols: "t.phone,t.status,t.note,t.due_at,t.created_at", Order: "t.id", How: "gone", Tables: "callbacks", Erase: []string{"DELETE FROM callbacks t WHERE " + by("t.phone=ANY(:ph)")}},
	{Key: "phonebook", Label: "Company phone book", Group: "Calls", From: "phonebook t WHERE t.company_id=:co AND t.phone=ANY(:ph)", Cols: "t.name,t.phone,t.note", Order: "t.id", How: "gone", Erase: []string{"DELETE FROM phonebook t WHERE t.company_id=:co AND t.phone=ANY(:ph)"}},

	{Key: "chats", Label: "Chat messages and comments", Group: "Messages", From: "messages t JOIN conversations c ON c.id=t.conversation_id WHERE " + chatsOf, Cols: "t.created_at,c.kind AS place,(SELECT a.channel FROM meta_accounts a WHERE a.id=c.account_id) AS channel,CASE t.direction WHEN 'in' THEN 'You' ELSE 'We' END AS who,t.body AS text,nullif(t.heard,'') AS voice_message_as_text,CASE WHEN t.media->>'file'<>'' THEN 'files/chat-'||t.id||'-'||coalesce(t.media->>'name','file') END AS file", Order: "t.id", How: "gone", Tables: "conversations web_people chat_app_people chat_form_answers",
		Erase: []string{"DELETE FROM ai_questions l USING conversations c WHERE l.conversation_id=c.id AND " + chatsOf, "DELETE FROM chat_form_answers l USING conversations c WHERE l.conversation_id=c.id AND " + chatsOf, "DELETE FROM chat_form_answers t WHERE " + theirs,
			"DELETE FROM conversations c WHERE " + chatsOf, "DELETE FROM wa_permissions t WHERE t.company_id=:co AND t.peer=ANY(:ph)"}},
	{Key: "emails", Label: "Emails", Group: "Messages", From: "emails t WHERE t.user_id IS NULL AND " + by("lower(t.to_email)=ANY(:em)"), Cols: "t.created_at,t.to_email AS to,t.subject,t.body AS text,t.status", Order: "t.id", How: "gone", Tables: "emails", Erase: []string{"DELETE FROM emails t WHERE t.user_id IS NULL AND " + by("lower(t.to_email)=ANY(:em)"),
		// Notices to colleagues name the person too.
		"UPDATE emails t SET subject='About a person who was deleted',body='',html='',button='',link_enc='' WHERE t.company_id=:co AND EXISTS (SELECT 1 FROM (SELECT lower(name) AS w FROM contacts WHERE id=ANY(:ids) AND length(name)>4 UNION SELECT unnest(:em::text[]) UNION SELECT unnest(:ph::text[])) x WHERE w<>'' AND strpos(lower(t.subject||' '||t.body),w)>0)",
		// So do answers about the numbers.
		"DELETE FROM data_answers t WHERE t.company_id=:co AND EXISTS (SELECT 1 FROM (SELECT lower(name) AS w FROM contacts WHERE id=ANY(:ids) AND length(name)>4 UNION SELECT unnest(:em::text[]) UNION SELECT unnest(:ph::text[])) x WHERE w<>'' AND strpos(lower(t.question||' '||t.answer||' '||t.reports::text),w)>0)"}},
	{Key: "mail_in", Label: "Emails in mailboxes of colleagues", Group: "Messages", From: "mail_in t WHERE " + by("lower(t.address)=ANY(:em)"), Cols: "t.at,CASE t.dir WHEN 'in' THEN 'You' ELSE 'We' END AS who,t.address AS from_address,t.subject,t.body AS text", Order: "t.id", How: "gone", Tables: "mail_in", Erase: []string{"DELETE FROM mail_in t WHERE " + by("lower(t.address)=ANY(:em)")}},
	{Key: "sms", Label: "SMS", Group: "Messages", From: "sms t WHERE " + by("t.phone=ANY(:ph)"), Cols: "t.created_at,CASE t.direction WHEN 'in' THEN 'You' ELSE 'We' END AS who,t.way,t.phone,t.text,t.status,t.read_at", Order: "t.id", How: "gone", Tables: "sms", Erase: []string{"DELETE FROM sms t WHERE " + by("t.phone=ANY(:ph)"), "DELETE FROM rcs_phones t WHERE t.company_id=:co AND t.phone=ANY(:ph)"}},
	{Key: "push", Label: "Browser messages", Group: "Messages", From: "pushes t WHERE " + theirs, Cols: "t.created_at,t.title,t.text,t.status", Order: "t.id", How: "gone", Tables: "pushes push_people",
		Erase: []string{"DELETE FROM pushes t WHERE " + theirs, "DELETE FROM push_people t WHERE t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.visitor_id IN (SELECT v.id FROM visitors v WHERE v.company_id=:co AND v.contact_id=ANY(:ids)))"}},
	{Key: "video", Label: "Video meetings", Group: "Messages", From: "video_people t JOIN video_meetings m ON m.id=t.meeting_id JOIN video_rooms v ON v.id=t.room_id WHERE " + theirs + " AND t.kind<>'screen'", Cols: "t.joined_at,t.left_at,v.name AS room,t.name,t.device,t.browser,t.stars,m.summary,(SELECT jsonb_agg(jsonb_build_object('at',c.at,'text',c.text) ORDER BY c.id) FROM video_chat c WHERE c.person_id=t.id) AS wrote", Order: "t.id", How: "gone", Tables: "video_people video_meetings video_chat video_rooms",
		Erase: []string{"DELETE FROM video_chat x USING video_people t WHERE x.person_id=t.id AND " + theirs, "DELETE FROM video_meetings t WHERE " + theirs, "UPDATE video_people t SET name='Deleted',ip='',device='',browser='' WHERE " + theirs, "DELETE FROM video_rooms t WHERE t.kind<>'room' AND " + theirs}},
	{Key: "faxes", Label: "Faxes", Group: "Messages", From: "faxes t WHERE " + faxesOf, Cols: "t.created_at,CASE t.direction WHEN 'in' THEN 'You' ELSE 'We' END AS who,t.number,t.title,t.pages,t.status,CASE WHEN t.file_id IS NOT NULL THEN 'files/fax-'||t.id||'.pdf' END AS file", Order: "t.id", How: "gone", Tables: "faxes", Erase: []string{"DELETE FROM faxes t WHERE " + faxesOf}},
	{Key: "tickets", Label: "Support tickets", Group: "Support", From: "tickets t WHERE " + ticketsOf, Cols: "t.number,t.subject,t.body AS text,t.status,t.created_at,t.resolved_at,t.custom AS own_fields,(SELECT jsonb_agg(CASE i.kind WHEN 'in' THEN 'You: ' ELSE 'We: ' END||i.body ORDER BY i.id) FROM ticket_items i WHERE i.ticket_id=t.id AND i.kind IN ('in','out')) AS messages,t.rating,t.rating_text", Order: "t.id", How: "gone", Tables: "tickets ticket_times", Erase: []string{"DELETE FROM tickets t WHERE " + ticketsOf}},

	{Key: "papers", Label: "Signed documents", Group: "Customers", From: "papers t WHERE NOT t.template AND t.status='done' AND " + theirs, Cols: paperParts, Order: "t.id", How: "gone", Money: true, Tables: "papers", Erase: []string{"DELETE FROM papers t WHERE t.company_id=:co AND t.id=ANY(:rows)"}},
	{Key: "papers_open", Label: "Documents that are not signed", Group: "Customers", From: "papers t WHERE NOT t.template AND t.status<>'done' AND " + theirs, Cols: paperParts, Order: "t.id", How: "gone", Tables: "papers", Erase: []string{"DELETE FROM papers t WHERE NOT t.template AND t.status<>'done' AND " + theirs}},
	{Key: "paper_people", Label: "Part in documents of others", Group: "Customers", From: "paper_people t JOIN papers p ON p.id=t.paper_id WHERE " + inPapers, Cols: "p.title,t.part AS role,t.does,t.name,t.email,t.phone,t.status,t.sent_at,t.first_at,t.last_at,t.opens,t.seconds,t.answers,t.done_at,t.ip,t.device,t.reason", Order: "t.id", How: "blank", Tables: "paper_people",
		Erase: []string{"UPDATE paper_log e SET who='',note='',ip='' FROM paper_people t JOIN papers p ON p.id=t.paper_id WHERE e.person_id=t.id AND " + inPapers,
			"UPDATE paper_looks e SET device='' FROM paper_people t JOIN papers p ON p.id=t.paper_id WHERE e.person_id=t.id AND " + inPapers,
			"UPDATE paper_people t SET name=" + stranger + ",email='',phone='',answers='{}',signature=NULL,initials=NULL,ip='',device='',reason='',code=replace(gen_random_uuid()::text,'-',''),contact_id=NULL FROM papers p WHERE p.id=t.paper_id AND " + inPapers}},
	{Key: "orders", Label: "Orders to confirm", Group: "Orders and money", From: "orders t WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), Cols: "t.number,t.customer_name AS name,t.phone,t.email,t.address,t.city,t.items,t.amount,t.currency,t.status,t.note,t.risk,t.created_at,t.decided_at", Order: "t.id", How: "blank", Money: true, Tables: "orders",
		Erase: []string{"UPDATE orders t SET customer_name=" + stranger + ",phone='',email='',address='',old_address='',city='',note='',delivery_note='',variables='{}',contact_id=NULL,link=NULL,status=CASE WHEN t.status IN ('pending','calling','review','agent','change_requested') THEN 'cancelled' ELSE t.status END,decided_by=CASE WHEN t.status IN ('pending','calling','review','agent','change_requested') THEN 'privacy' ELSE t.decided_by END WHERE t.company_id=:co AND t.id=ANY(:rows)"}},
	{Key: "chat_orders", Label: "Orders and bookings from chats", Group: "Orders and money", From: "chat_orders t WHERE " + by("t.phone=ANY(:ph)"), Cols: "t.id AS number,t.kind,t.name,t.phone,t.items,t.data AS answers,t.amount,t.currency,t.status,t.note,t.starts_at,t.created_at", Order: "t.id", How: "blank", Money: true, Tables: "chat_orders",
		Erase: []string{"UPDATE chat_orders t SET name=" + stranger + ",phone='',note='',data='{}',push_error='',tracking='',tracking_url='',contact_id=NULL,push=CASE WHEN t.push IN ('held','waiting','sending') THEN 'failed' ELSE t.push END,status=CASE WHEN t.status='new' THEN 'cancelled' ELSE t.status END WHERE t.company_id=:co AND t.id=ANY(:rows)"}},
	{Key: "payments", Label: "Payments", Group: "Orders and money", From: "payments t WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), Cols: "t.about,t.name,t.phone,t.email,t.amount,t.currency,t.status,t.reference,t.paid_at,t.created_at", Order: "t.id", How: "blank", Money: true, Tables: "payments",
		Erase: []string{"UPDATE payments t SET name='',phone='',email='',contact_id=NULL,status=CASE WHEN t.status IN ('open','check') THEN 'cancelled' ELSE t.status END WHERE t.company_id=:co AND t.id=ANY(:rows)"}},
	{Key: "parcels", Label: "Parcels", Group: "Orders and money", From: "parcels t WHERE " + by("t.phone=ANY(:ph)"), Cols: "t.number,t.order_number,t.name,t.phone,t.city,t.state,t.delivered_at,t.created_at", Order: "t.id", How: "blank", Tables: "parcels", Erase: []string{"UPDATE parcels t SET name='',phone='',city='',words='',place='',history='[]',url='',look_at=NULL,contact_id=NULL WHERE " + by("t.phone=ANY(:ph)")}},
	{Key: "parcel_cases", Label: "Delivery problems", Group: "Orders and money", From: "parcel_cases t WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), Cols: "t.number,t.order_no,t.name,t.phone,t.email,t.address,t.city,t.reason,t.choice,t.day,t.new_address,t.new_city,t.new_phone,t.note,t.outcome,t.created_at", Order: "t.id", How: "blank", Tables: "parcel_cases", Erase: []string{"UPDATE parcel_cases t SET name='',phone='',email='',address='',new_address='',new_city='',new_phone='',note='',words='',history='[]',contact_id=NULL,next_at=NULL,state='done',outcome=CASE WHEN outcome='' THEN 'closed' ELSE outcome END WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)")}},
	{Key: "returns", Label: "Returns", Group: "Orders and money", From: "returns t WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), Cols: "'R'||t.id AS number,t.order_no,t.name,t.phone,t.email,t.city,t.items,t.reason,t.words,t.wish,t.instead,t.state,t.amount,t.currency,t.paid_back,t.way,t.reference,t.credit,t.created_at,t.done_at", Order: "t.id", How: "blank", Tables: "returns", Erase: []string{"UPDATE returns t SET name='',phone='',email='',city='',words='',instead='',note='',reference='',photos='{}',history='[]',contact_id=NULL WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)")}},
	{Key: "codes", Label: "One-time codes", Group: "Orders and money", From: "order_codes t WHERE t.company_id=:co AND t.phone=ANY(:ph)", Cols: "t.phone,t.order_ref AS order,t.status,t.created_at", Order: "t.id", How: "gone", Erase: []string{"DELETE FROM order_codes t WHERE t.company_id=:co AND t.phone=ANY(:ph)"}},

	{Key: "consent", Label: "What they agreed to", Group: "Marketing", From: "consents t WHERE " + theirs, Cols: "t.at,t.way,t.topic,t.yes,t.source,t.detail,t.words,t.ip,t.agent AS browser", Order: "t.id", How: "gone", Tables: "consents", Erase: []string{"DELETE FROM consents t WHERE " + theirs}},
	{Key: "campaigns", Label: "Marketing campaigns", Group: "Marketing", From: "outreach_people t WHERE " + by("t.address=ANY(:ph) OR lower(t.address)=ANY(:em)"), Cols: "(SELECT o.name FROM outreach o WHERE o.id=t.outreach_id) AS campaign,t.address,t.name,t.status,t.sent_at,t.opened_at,t.clicked_at", Order: "t.id", How: "blank", Tables: "outreach_people",
		Erase: []string{"UPDATE outreach_people t SET name='',address='erased-'||t.id,vars='{}',contact_id=NULL,status=CASE WHEN t.status IN ('pending','working') THEN 'skipped' ELSE t.status END WHERE " + by("t.address=ANY(:ph) OR lower(t.address)=ANY(:em)")}},
	{Key: "broadcasts", Label: "WhatsApp campaigns", Group: "Marketing", From: "wa_recipients t WHERE " + by("t.phone=ANY(:ph)"), Cols: "(SELECT b.name FROM wa_broadcasts b WHERE b.id=t.broadcast_id) AS campaign,t.phone,t.name,t.status,t.sent_at,t.read_at", Order: "t.id", How: "blank", Tables: "wa_recipients",
		Erase: []string{"UPDATE wa_recipients t SET name='',phone='erased-'||t.id,contact_id=NULL,status=CASE WHEN t.status='pending' THEN 'skipped' ELSE t.status END WHERE " + by("t.phone=ANY(:ph)")}},
	{Key: "dialer", Label: "Calling campaigns and lists", Group: "Marketing", From: "campaign_contacts t WHERE " + by("t.phone=ANY(:ph)"), Cols: "(SELECT c.name FROM campaigns c WHERE c.id=t.campaign_id) AS campaign,t.name,t.phone,t.alts AS other_numbers,t.data AS details,t.status,t.last_at", Order: "t.id", How: "blank", Tables: "campaign_contacts",
		Erase: []string{"UPDATE campaign_contacts t SET name='',phone='erased-'||t.id,alts='{}',data='{}',contact_id=NULL,status=CASE WHEN t.status IN ('pending','dialing') THEN 'done' ELSE t.status END,result=CASE WHEN t.status IN ('pending','dialing') THEN 'erased' ELSE t.result END WHERE " + by("t.phone=ANY(:ph)")}},
	{Key: "leads", Label: "Leads from ads", Group: "Marketing", From: "ad_leads t WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), Cols: "t.form,t.campaign,t.name,t.phone,t.email,t.answers,t.filled_at", Order: "t.id", How: "blank", Tables: "ad_leads ad_results",
		Erase: []string{"UPDATE ad_leads t SET name='',phone='',email='',answers='{}',click='',contact_id=NULL WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), "UPDATE ad_results t SET who='{}',contact_id=NULL WHERE " + theirs}},
	{Key: "forms", Label: "Forms they filled in", Group: "Marketing", From: "form_fills t WHERE " + theirs, Cols: "t.at,t.name AS form", Order: "t.id", How: "gone", Tables: "form_fills", Erase: []string{"DELETE FROM form_fills t WHERE " + theirs}},
	{Key: "surveys", Label: "Answers to surveys", Group: "Marketing", From: "survey_answers t WHERE " + theirs, Cols: "(SELECT s.name FROM surveys s WHERE s.id=t.survey_id) AS survey,t.done_at,t.score,t.answers,t.words", Order: "t.id", How: "gone", Tables: "survey_answers", Erase: []string{"DELETE FROM survey_answers t WHERE " + theirs}},
	{Key: "reviews", Label: "Reviews", Group: "Marketing", From: "reviews t WHERE " + theirs, Cols: "t.at,t.product,t.stars,t.text,t.name", Order: "t.id", How: "gone", Tables: "reviews", Erase: []string{"DELETE FROM reviews t WHERE " + theirs}},
	{Key: "events", Label: "Events they came to", Group: "Marketing", From: "mkt_event_people t WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)"), Cols: "(SELECT e.name FROM mkt_events e WHERE e.id=t.event_id) AS event,t.name,t.email,t.phone,t.guests,t.answers,t.state,t.came_at", Order: "t.id", How: "blank", Tables: "mkt_event_people",
		Erase: []string{"UPDATE mkt_event_people t SET name=" + stranger + ",email='',phone='',answers='{}',note='',contact_id=NULL WHERE " + by("t.phone=ANY(:ph) OR lower(t.email)=ANY(:em)")}},
	{Key: "loyalty", Label: "Loyalty points", Group: "Marketing", From: "reward_moves t WHERE " + theirs, Cols: "t.at,t.kind,t.act AS what,t.points,t.note", Order: "t.id", How: "gone", Tables: "reward_moves reward_members reward_friends", Erase: []string{"DELETE FROM reward_moves t WHERE " + theirs, "DELETE FROM reward_members t WHERE " + theirs, "DELETE FROM reward_friends t WHERE t.company_id=:co AND (t.contact_id=ANY(:ids) OR t.friend_id=ANY(:ids))"}},
	{Key: "coupons", Label: "Coupons", Group: "Marketing", From: "coupon_codes t WHERE " + theirs, Cols: "t.code,t.given_at,t.until,t.used_at", Order: "t.id", How: "blank", Tables: "coupon_codes coupon_uses", Erase: []string{"UPDATE coupon_codes t SET contact_id=NULL WHERE " + theirs, "UPDATE coupon_uses t SET contact_id=NULL WHERE " + theirs}},
	{Key: "website", Label: "Visits to your website", Group: "Website", From: "visits t JOIN visitors v ON v.id=t.visitor_id WHERE v.company_id=:co AND v.contact_id=ANY(:ids)", Cols: "t.started_at,t.pages,t.seconds,t.source,t.campaign,t.landing AS first_page,t.device,v.browser,(SELECT jsonb_agg(to_char(e.at,'HH24:MI')||' '||e.kind||' '||coalesce(nullif(e.name,''),e.path) ORDER BY e.id) FROM site_events e WHERE e.visit_id=t.id) AS what", Order: "t.id", How: "gone", Tables: "visitors carts",
		Erase: []string{"DELETE FROM carts t WHERE " + theirs, "DELETE FROM visitors v WHERE v.company_id=:co AND v.contact_id=ANY(:ids)"}},
	{Key: "purchases", Label: "Purchases on your website", Group: "Website", From: "site_sales t WHERE " + theirs, Cols: "t.at,t.number,t.amount,t.currency,t.items", Order: "t.id", How: "blank", Tables: "site_sales", Erase: []string{"UPDATE site_sales t SET contact_id=NULL WHERE " + theirs}},
	{Key: "automations", Label: "Automation log", Group: "Other", From: "automation_runs t WHERE " + theirs, Cols: "t.started_at,t.event,t.title,t.status", Order: "t.id", How: "gone", Tables: "automation_runs", Erase: []string{"DELETE FROM automation_runs t WHERE " + theirs}},
	{Key: "stops", Label: "Lists that keep them away: do not call, blocked", Group: "Other", How: "stop", Order: "t.list",
		From:  "(SELECT company_id,'Do not call' AS list,phone AS what,reason FROM dnc WHERE company_id=:co AND phone=ANY(:ph) UNION ALL SELECT company_id,'No emails',address,why FROM mail_blocked WHERE company_id=:co AND address=ANY(:em) UNION ALL SELECT company_id,'Blocked caller',phone,reason FROM blocked_numbers WHERE company_id=:co AND phone=ANY(:ph) UNION ALL SELECT company_id,'Orders refused',phone,reason FROM blocked_buyers WHERE company_id=:co AND phone=ANY(:ph)) t WHERE true",
		Cols:  "t.list,t.what,t.reason",
		Erase: []string{"DELETE FROM dnc t WHERE t.company_id=:co AND t.phone=ANY(:ph)", "DELETE FROM mail_blocked t WHERE t.company_id=:co AND t.address=ANY(:em)", "DELETE FROM blocked_numbers t WHERE t.company_id=:co AND t.phone=ANY(:ph)", "DELETE FROM blocked_buyers t WHERE t.company_id=:co AND t.phone=ANY(:ph)"}},
}

// alsoErase cleans what only passes through: queues to other software, the log, and copies of answers.
var alsoErase = []string{
	"DELETE FROM webhook_deliveries t WHERE t.company_id=:co AND (t.payload::text LIKE ANY(:like) OR t.payload->>'contact_id'=ANY(:ids::text[]) OR t.payload->>'record'='contacts' AND t.payload->>'id'=ANY(:ids::text[]) OR t.payload::text ~* :named)", "DELETE FROM api_replies t WHERE t.company_id=:co AND t.reply::text LIKE ANY(:like)",
	"UPDATE crm_log t SET label='' WHERE t.company_id=:co AND t.entity='contacts' AND t.row_id=ANY(:ids)", "DELETE FROM crm_queue t WHERE t.company_id=:co AND t.entity='contacts' AND t.row_id=ANY(:ids)",
	"UPDATE list_imports t SET rest='',problems='[]' WHERE t.company_id=:co AND (t.rest LIKE ANY(:like) OR t.problems::text LIKE ANY(:like))", // lines that stayed out of a list
	"UPDATE audit_logs t SET detail='{\"erased\":true}' WHERE t.company_id=:co AND (t.entity='contacts' AND t.entity_id=ANY(:ids::text[]) AND t.detail::text<>'{}' OR t.detail::text LIKE ANY(:like))",
	"DELETE FROM notices t WHERE t.company_id=:co AND (t.text ~* :named OR t.text LIKE ANY(:like))",
	"DELETE FROM record_feed t WHERE t.company_id=:co AND (t.at=now() OR t.entity='contacts' AND t.row_id=ANY(:ids) OR t.title ~* :named)", // nobody hears the old name once more because it is deleted
}

// person is who a request is about.
type person struct {
	Company int64
	IDs     []int64
	Phones  []string // in every form in which a number may be written down
	Emails  []string // small letters
	Rows    []int64
	Names   []string // for logs that keep only the name
}

func (p *person) none() bool { return len(p.IDs) == 0 && len(p.Phones) == 0 && len(p.Emails) == 0 }

var namedArg = regexp.MustCompile(`:(co|ids|ph|em|rows|like|named)\b`)

// sql fills in the names. A number of the database driver exists only for what the statement uses.
func (p *person) sql(q string) (string, []any) {
	args, at := []any{}, map[string]string{}
	q = namedArg.ReplaceAllStringFunc(q, func(k string) string {
		if at[k] == "" {
			var v any
			switch k {
			case ":co":
				v = p.Company
			case ":ids":
				v = p.IDs
			case ":ph":
				v = p.Phones
			case ":em":
				v = p.Emails
			case ":rows":
				v = p.Rows
			case ":named": // as whole words: Ali is not in quality. Nothing else is found when there is no name.
				l := []string{}
				for _, x := range p.Names {
					if x = strings.TrimSpace(x); len([]rune(x)) >= 3 {
						l = append(l, regexp.QuoteMeta(x))
					}
				}
				if v = "$^x"; len(l) > 0 {
					v = "(^|[^[:alnum:]])(" + strings.Join(l, "|") + ")($|[^[:alnum:]])"
				}
			case ":like":
				l := []string{}
				for _, x := range append(append([]string{}, p.Phones...), p.Emails...) {
					if len(x) >= 7 && !strings.HasPrefix(x, "+") {
						l = append(l, "%"+strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(x)+"%")
					}
				}
				v = l
			}
			args = append(args, v)
			at[k] = fmt.Sprintf("$%d", len(args))
		}
		return at[k]
	})
	// The company and the lists need a type where the statement does not tell it.
	return regexp.MustCompile(`(\$\d+)::text\[\]`).ReplaceAllStringFunc(q, func(x string) string {
		n := strings.TrimSuffix(x, "::text[]")
		if n == at[":ids"] {
			return "ARRAY(SELECT i::text FROM unnest(" + n + "::bigint[]) i)"
		}
		return x
	}), args
}

func (p *person) exec(ctx context.Context, tx pgx.Tx, q string) (int64, error) {
	q, args := p.sql(q)
	tag, err := tx.Exec(ctx, q, args...)
	if err != nil {
		return 0, fmt.Errorf("%w in %.90s", err, q)
	}
	return tag.RowsAffected(), nil
}

// phoneForms are the ways in which one number may be written in a table: 923001234567, +923001234567, 00923001234567 and 03001234567.
func phoneForms(phone, country string) []string {
	n := NormPhone(phone, country)
	if len(n) < 5 {
		return nil
	}
	l := []string{n, "+" + n, "00" + n}
	if country != "" && strings.HasPrefix(n, country) {
		l = append(l, "0"+n[len(country):])
	}
	return l
}
