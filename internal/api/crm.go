package api

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// lookup finds people and items for pickers.
func (s *Server) lookup(r *http.Request, id *Ident) (any, error) {
	res := s.resOf(r.Context(), id, r.PathValue("res"))
	if id.Client != 0 {
		return nil, forbidden()
	}
	if res == nil || res.Platform && !id.Super {
		return nil, notFound()
	}
	if !res.Platform && res.Name != "users" && !(id.Can(res.View) && id.hasRes(res)) && !(res.Name == "trunks" && id.Can("telephony.edit")) {
		return nil, forbidden()
	}
	col := "name"
	switch res.Table {
	case "deals", "records":
		col = "title"
	case "tickets":
		col = "subject"
	}
	extra := "''"
	switch res.Name {
	case "tickets":
		extra = ticketRef
	case "stages":
		extra = "(SELECT p.name FROM pipelines p WHERE p.id=t.pipeline_id)"
	case "organizations":
		extra = "t.city"
	case "contacts", "campaign_contacts":
		extra = "t.phone"
	case "extensions":
		extra = "t.number"
	case "meta_accounts":
		extra = "t.channel"
	case "wa_templates":
		extra = "t.language||' · '||t.status"
	case "campaigns":
		extra = "t.mode"
	case "dial_lists":
		extra = "(SELECT c.name FROM campaigns c WHERE c.id=t.campaign_id)"
	case "rate_decks":
		extra = "t.kind||' · '||t.currency"
	case "ring_groups":
		extra = "coalesce(t.number,'')"
	}
	if res.Table == "records" {
		if extra = "coalesce((SELECT k.name FROM contacts k WHERE k.id=t.contact_id),'')"; res.field("ref") != nil {
			extra = res.field("ref").sql() + "||coalesce(' · '||(SELECT k.name FROM contacts k WHERE k.id=t.contact_id),'')"
		}
	}
	w := "true"
	if res.Where != "" {
		w = res.Where
	}
	var out json.RawMessage
	err := s.within(r, id, res, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, fmt.Sprintf("SELECT t.id,t.%s AS label,%s AS hint FROM %s t WHERE %s AND (t.%s ILIKE '%%'||$1||'%%' OR %s ILIKE '%%'||$1||'%%' OR t.id::text=$1) ORDER BY t.%s LIMIT 30", col, extra, res.Table, w, col, extra, col), r.URL.Query().Get("q"))
		return
	})
	return out, err
}

func (s *Server) search(r *http.Request, id *Ident) (any, error) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		return []any{}, nil
	}
	parts := []string{}
	d := NormPhone(q, s.countryOf(r.Context(), id.Company))
	if len(d) < 3 {
		d = "\x01"
	}
	if id.Can("contacts.view") {
		parts = append(parts, "(SELECT 'contact' AS type,id,name AS label,phone AS hint FROM contacts WHERE name ILIKE $1 OR email ILIKE $1 OR phone ILIKE $1 OR phone_norm LIKE '%'||$2||'%' LIMIT 8)")
	}
	if id.Can("deals.view") {
		parts = append(parts, "(SELECT 'deal',id,title,amount::text FROM deals WHERE title ILIKE $1 LIMIT 5)")
	}
	if id.Can("tickets.view") {
		parts = append(parts, "(SELECT 'ticket',t.id,"+ticketRef+"||' '||t.subject,t.status FROM tickets t WHERE t.merged_into IS NULL AND (t.subject ILIKE $1 OR "+ticketRef+" ILIKE $1 OR t.email ILIKE $1) ORDER BY t.id DESC LIMIT 5)")
	}
	if id.Can("orders.view") {
		parts = append(parts, "(SELECT 'order',id,number||' '||customer_name,status FROM orders WHERE number ILIKE $1 OR customer_name ILIKE $1 OR phone ILIKE $1 LIMIT 5)")
	}
	types, _ := s.recordTypes(r.Context(), id.Company)
	for i := range types {
		if see, _ := types[i].may(id); see {
			res := types[i].resource(id)
			ref := "''"
			if f := res.field("ref"); f != nil {
				ref = f.sql()
			}
			parts = append(parts, "(SELECT "+sqlText(types[i].Key)+",t.id,t.title,"+sqlText(types[i].One)+"||' '||"+ref+" FROM records t WHERE "+res.Where+" AND (t.title ILIKE $1 OR "+ref+" ILIKE $1 OR t.custom::text ILIKE $1) ORDER BY t.id DESC LIMIT 5)")
		}
	}
	if len(parts) == 0 {
		return []any{}, nil
	}
	parts = append(parts, "(SELECT '',0,'','' WHERE $1=$2)")
	var out json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, strings.Join(parts, " UNION ALL "), "%"+q+"%", strings.ReplaceAll(d, "\x01", "none"))
		return
	})
	return out, err
}

// timeline shows everything that happened with a contact.
func (s *Server) timeline(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["contact"], err = db.One(ctx, tx, resources["contacts"].selectSQL()+" WHERE t.id=$1", n); err != nil {
			return
		}
		inbox := "false"
		if id.Can("inbox.view") {
			inbox = "true"
		}
		out["items"], err = db.List(ctx, tx, `SELECT * FROM (
			SELECT 'call' AS type,c.id,c.started_at AS at,c.direction AS a,c.result AS b,coalesce(nullif(c.notes,''),(SELECT t.summary FROM call_texts t WHERE t.call_id=c.id),'') AS text,(SELECT name FROM users u WHERE u.id=c.agent_id) AS by,c.talk_seconds AS n FROM calls c WHERE c.contact_id=$1
			UNION ALL SELECT 'note',t.id,t.created_at,'','',t.body,(SELECT name FROM users u WHERE u.id=t.user_id),0 FROM notes t WHERE t.contact_id=$1
			UNION ALL SELECT 'ticket',t.id,t.created_at,t.status,t.priority,`+ticketRef+`||' '||t.subject,(SELECT name FROM users u WHERE u.id=t.assignee_id),0 FROM tickets t WHERE t.merged_into IS NULL AND t.contact_id=$1
			UNION ALL SELECT 'email',e.id,coalesce(e.sent_at,CASE WHEN e.status='pending' AND e.attempts=0 THEN e.next_attempt_at END,e.created_at),CASE WHEN e.status='pending' AND e.attempts=0 AND e.next_attempt_at>now() THEN 'waiting' ELSE e.status END,e.subject,left(e.body,600),coalesce((SELECT name FROM users u WHERE u.id=e.by_user_id),''),0 FROM emails e WHERE e.contact_id=$1 AND e.kind IN ('personal','bulk','automation','meeting') AND (e.user_id IS NULL)
			UNION ALL SELECT 'sms',m.id,m.created_at,m.direction,m.status,m.text,(SELECT name FROM users u WHERE u.id=m.user_id),0 FROM sms m WHERE m.contact_id=$1
			UNION ALL SELECT 'meeting',m.id,m.starts_at,m.kind,m.status,m.title,(SELECT name FROM users u WHERE u.id=m.user_id),0 FROM meetings m WHERE m.contact_id=$1
			UNION ALL SELECT 'deal',d.id,d.created_at,(SELECT name FROM stages s WHERE s.id=d.stage_id),d.currency,d.title,(SELECT name FROM users u WHERE u.id=d.owner_id),d.amount FROM deals d WHERE d.contact_id=$1
			UNION ALL SELECT 'task',t.id,coalesce(t.done_at,t.due_at,t.created_at),t.kind,CASE WHEN t.done_at IS NULL THEN 'open' ELSE 'done' END,t.title,(SELECT name FROM users u WHERE u.id=t.assignee_id),0 FROM tasks t WHERE t.contact_id=$1
			UNION ALL SELECT 'order',o.id,o.created_at,o.status,o.currency,'Order '||o.number,'',o.amount FROM orders o WHERE o.kind='order' AND o.contact_id=$1
			UNION ALL SELECT 'survey',a.id,a.done_at,a.mood,coalesce(a.score::text,''),(SELECT v.name FROM surveys v WHERE v.id=a.survey_id)||CASE WHEN a.words<>'' THEN ': '||a.words ELSE '' END,'',0 FROM survey_answers a WHERE a.contact_id=$1 AND a.done_at IS NOT NULL
			UNION ALL SELECT 'event',e.id,CASE WHEN p.state='coming' THEN e.starts_at ELSE p.created_at END,CASE WHEN p.came_at IS NOT NULL THEN 'came' WHEN p.state='coming' AND e.ends_at<now() THEN 'missed' ELSE p.state END,'',e.name,'',p.guests FROM mkt_event_people p JOIN mkt_events e ON e.id=p.event_id WHERE p.contact_id=$1
			UNION ALL SELECT 'reward',v.id,v.at,v.kind,'',CASE WHEN v.points>0 THEN '+' ELSE '' END||v.points||' points'||CASE WHEN v.note<>'' THEN ': '||v.note ELSE '' END,'',0 FROM reward_moves v WHERE v.contact_id=$1 AND v.state='good' AND v.kind IN ('gift','hand','level','friend')
			UNION ALL SELECT 'message',m.id,m.created_at,m.direction,(SELECT channel FROM meta_accounts a WHERE a.id=v.account_id),m.body,'',v.id FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE v.contact_id=$1 AND m.direction<>'note' AND `+inbox+`
		) x ORDER BY at DESC LIMIT 200`, n)
		return
	})
	return out, err
}

func (s *Server) duplicates(r *http.Request, id *Ident) (any, error) {
	var out json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		out, err = db.List(r.Context(), tx, `SELECT why,value,people FROM (
			SELECT 'phone' AS why,phone_norm AS value,json_agg(json_build_object('id',id,'name',name,'phone',phone,'email',email,'created_at',created_at) ORDER BY id) AS people FROM contacts WHERE phone_norm<>'' GROUP BY phone_norm HAVING count(*)>1
			UNION ALL SELECT 'email',lower(email),json_agg(json_build_object('id',id,'name',name,'phone',phone,'email',email,'created_at',created_at) ORDER BY id) FROM contacts WHERE email<>'' GROUP BY lower(email) HAVING count(*)>1) x LIMIT 100`)
		return
	})
	return out, err
}

// merge moves everything from one contact to another and deletes the first.
func (s *Server) merge(r *http.Request, id *Ident) (any, error) {
	var in struct{ Keep, Drop int64 }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Keep == in.Drop {
		return nil, bad("Choose two different contacts.")
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT 1 FROM contacts WHERE id IN ($1,$2) FOR UPDATE) x", in.Keep, in.Drop).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			return notFound()
		}
		if _, err := tx.Exec(ctx, "UPDATE sequence_people SET status='stopped',why='Two contacts were joined',ended_at=now() WHERE contact_id=$1 AND status='active'", in.Drop); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM product_waits w USING product_waits k WHERE w.contact_id=$2 AND k.contact_id=$1 AND k.item_id=w.item_id AND k.want=w.want AND k.told_at IS NULL AND w.told_at IS NULL", in.Keep, in.Drop); err != nil {
			return err
		}
		// One member with the lines of both. What everybody gets once is not there twice.
		for _, q := range []string{
			"UPDATE reward_moves d SET state='gone' WHERE d.contact_id=$2 AND d.kind='way' AND d.act IN ('join','first','news','profile') AND d.state='good' AND EXISTS (SELECT 1 FROM reward_moves k WHERE k.contact_id=$1 AND k.act=d.act AND k.state='good')",
			"DELETE FROM reward_members WHERE contact_id=$2 AND EXISTS (SELECT 1 FROM reward_members WHERE contact_id=$1)",
			"UPDATE reward_moves SET contact_id=$1 WHERE contact_id=$2", "UPDATE reward_members SET contact_id=$1 WHERE contact_id=$2",
			"UPDATE reward_friends SET contact_id=$1 WHERE contact_id=$2",
			"DELETE FROM reward_friends WHERE friend_id=$2 AND EXISTS (SELECT 1 FROM reward_friends WHERE friend_id=$1)", "UPDATE reward_friends SET friend_id=$1 WHERE friend_id=$2",
			"UPDATE reward_friends SET state='refused',why='Is the same person' WHERE contact_id=$1 AND friend_id=$1 AND $2::bigint>0", "UPDATE reward_setup SET run_at=NULL WHERE $1::bigint>0 AND $2::bigint>0"} {
			if _, err := tx.Exec(ctx, q, in.Keep, in.Drop); err != nil {
				return err
			}
		}
		for _, t := range []string{"sequence_people", "visitors", "carts", "site_sales", "survey_answers", "reviews", "chat_orders", "chat_form_answers", "calls", "deals", "tasks", "tickets", "notes", "orders", "conversations", "callbacks", "campaign_contacts", "quotes", "wa_recipients", "emails", "meetings", "payments", "parcels", "ai_calls", "ad_leads", "ad_results", "sms", "outreach_people", "records", "automation_runs", "touches", "consents", "push_people", "pushes", "mkt_event_people", "blog_leads", "coupon_codes", "coupon_uses", "product_waits", "record_files"} {
			if _, err := tx.Exec(ctx, "UPDATE "+t+" SET contact_id=$1 WHERE contact_id=$2", in.Keep, in.Drop); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO topic_choices(company_id,contact_id,topic_id,yes) SELECT company_id,$1,topic_id,yes FROM topic_choices WHERE contact_id=$2 ON CONFLICT(contact_id,topic_id) DO UPDATE SET yes=topic_choices.yes AND excluded.yes", in.Keep, in.Drop); err != nil {
			return err
		}
		if err := sayWhy(ctx, tx, because{Source: "merge", User: itoa(id.User)}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE crm_pairs p SET row_id=$1 WHERE p.entity='contacts' AND p.row_id=$2 AND NOT EXISTS (SELECT 1 FROM crm_pairs o WHERE o.link_id=p.link_id AND o.object=p.object AND o.row_id=$1)", in.Keep, in.Drop); err != nil {
			return err
		}
		for _, t := range []string{"records", "organizations", "deals", "tickets"} { // links in own fields
			if _, err := tx.Exec(ctx, "UPDATE "+t+" t SET custom=t.custom||jsonb_build_object(f.key,$1::bigint) FROM custom_fields f WHERE f.kind='record' AND f.target='contacts' AND t.custom->f.key=to_jsonb($2::bigint)", in.Keep, in.Drop); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE contacts k SET email=coalesce(nullif(k.email,''),d.email), phone=coalesce(nullif(k.phone,''),d.phone), phone_norm=coalesce(nullif(k.phone_norm,''),d.phone_norm), organization=coalesce(nullif(k.organization,''),d.organization), city=coalesce(nullif(k.city,''),d.city), address=coalesce(nullif(k.address,''),d.address),
			alt_phone=coalesce(nullif(k.alt_phone,''),nullif(d.phone,k.phone),''), score=greatest(-1000,least(1000,k.score+coalesce((SELECT hand FROM contact_scores WHERE contact_id=d.id),d.score))), marketing_off_at=coalesce(k.marketing_off_at,d.marketing_off_at), email_off_at=coalesce(k.email_off_at,d.email_off_at), sms_off_at=coalesce(k.sms_off_at,d.sms_off_at), email_on_at=CASE WHEN coalesce(k.email_off_at,d.email_off_at) IS NULL THEN coalesce(k.email_on_at,CASE WHEN lower(k.email) IN ('',lower(d.email)) THEN d.email_on_at END) END, sms_on_at=CASE WHEN coalesce(k.sms_off_at,d.sms_off_at) IS NULL THEN coalesce(k.sms_on_at,CASE WHEN k.phone_norm IN ('',d.phone_norm) THEN d.sms_on_at END) END, paused_until=greatest(k.paused_until,d.paused_until), custom=d.custom||k.custom, tags=ARRAY(SELECT DISTINCT unnest(k.tags||d.tags)) FROM contacts d WHERE k.id=$1 AND d.id=$2`, in.Keep, in.Drop); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM contacts WHERE id=$1", in.Drop)
		return err
	})
	if err == nil {
		s.audit(r, id, "merged", "contacts", in.Keep, M{"from": in.Drop})
	}
	return nil, err
}

var importCols = []string{"name", "phone", "email", "organization", "job_title", "city", "address", "alt_phone"}

type importReq struct {
	CSV    string            `json:"csv"`
	Map    map[string]string `json:"map"` // field -> column header
	Tag    string            `json:"tag"`
	Also   bool              `json:"contacts"` // campaign import: also create contacts
	Yes    []string          `json:"agreed"`   // ways over which these people agreed to get offers
	From   string            `json:"agreed_from"`
	Erased bool              `json:"erased_too"` // also people who asked to be deleted
}

func readCSV(text string, each func(get func(string) string, rest map[string]string) error) error {
	rd := csv.NewReader(strings.NewReader(strings.TrimPrefix(text, "\ufeff")))
	rd.FieldsPerRecord, rd.LazyQuotes = -1, true
	if first, _, _ := strings.Cut(text, "\n"); strings.Count(first, ";") > strings.Count(first, ",") {
		rd.Comma = ';'
	}
	head, err := rd.Read()
	if err != nil {
		return badField("csv", "The file is empty or is not a CSV file.")
	}
	for i := range head {
		head[i] = strings.TrimSpace(head[i])
	}
	for n := 1; ; n++ {
		row, err := rd.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return badField("csv", fmt.Sprintf("Row %d could not be read.", n+1))
		}
		if n > 50000 {
			return badField("csv", "Import at most 50,000 rows at once.")
		}
		m := map[string]string{}
		for i, h := range head {
			if i < len(row) {
				m[h] = strings.TrimSpace(row[i])
			}
		}
		if err = each(func(h string) string { return m[h] }, m); err != nil {
			return err
		}
	}
}

func (s *Server) importContacts(r *http.Request, id *Ident) (any, error) {
	in, err := importBody(r)
	if err != nil {
		return nil, err
	}
	if in.Map["name"] == "" && in.Map["phone"] == "" {
		return nil, badField("map", "Choose the column with the name or the phone number.")
	}
	yes := ""
	for _, w := range in.Yes {
		on, off := map[string]string{"email": "email_on_at", "sms": "sms_on_at", "whatsapp": "marketing_on_at"}[w], map[string]string{"email": "email_off_at", "sms": "sms_off_at", "whatsapp": "marketing_off_at"}[w]
		if on == "" {
			return nil, badField("agreed", "Choose email, sms or whatsapp.")
		}
		yes += "," + on + "=CASE WHEN " + off + " IS NULL THEN coalesce(" + on + ",now()) END" // who left before stays away
	}
	if in.From = strings.TrimSpace(in.From); yes != "" && in.From == "" {
		return nil, badField("agreed_from", "Write where and when these people agreed.")
	}
	cc := s.countryOf(r.Context(), id.Company)
	own, err := s.customFields(r.Context(), s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	added, updated, skipped, erased := 0, 0, 0, []string{}
	asked, err := s.erasedBefore(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if err := sayWhy(ctx, tx, because{Source: "import", Detail: cutRunes(in.From, 300), User: map[bool]string{false: itoa(id.User)}[id.Super]}); err != nil {
			return err
		}
		return readCSV(in.CSV, func(get func(string) string, rest map[string]string) error {
			v := map[string]string{}
			used := map[string]bool{}
			for _, c := range importCols {
				if h := in.Map[c]; h != "" {
					v[c] = get(h)
					used[h] = true
				}
			}
			phone := NormPhone(v["phone"], cc)
			if v["name"] == "" {
				v["name"] = v["phone"]
			}
			if v["name"] == "" {
				skipped++
				return nil
			}
			if !in.Erased && asked(phone, v["email"]) {
				erased = append(erased, s.mark(id.Company, phone), s.mark(id.Company, strings.ToLower(strings.TrimSpace(v["email"]))))
				return nil
			}
			extra := map[string]string{}
			for h, x := range rest {
				if !used[h] && h != "" && x != "" {
					extra[h] = x
				}
			}
			cj, _ := json.Marshal(importCustom(own, "contacts", extra))
			tags := []string{}
			if in.Tag != "" {
				tags = append(tags, in.Tag)
			}
			if phone != "" {
				tag, err := tx.Exec(ctx, `UPDATE contacts SET email=coalesce(nullif($2,''),email), organization=coalesce(nullif($3,''),organization), city=coalesce(nullif($4,''),city), address=coalesce(nullif($5,''),address), custom=custom||$6, tags=ARRAY(SELECT DISTINCT unnest(tags||$7::text[])), updated_at=now()`+yes+` WHERE id=(SELECT id FROM contacts WHERE phone_norm=$1 ORDER BY id LIMIT 1)`,
					phone, v["email"], v["organization"], v["city"], v["address"], cj, tags)
				if err != nil {
					return err
				}
				if tag.RowsAffected() > 0 {
					updated++
					return nil
				}
			}
			added++
			var n int64
			err := tx.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,email,organization,job_title,city,address,alt_phone,custom,tags,source,owner_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'import',$13) RETURNING id",
				id.Company, v["name"], v["phone"], phone, v["email"], v["organization"], v["job_title"], v["city"], v["address"], v["alt_phone"], cj, tags, owner(id)).Scan(&n)
			if err == nil && yes != "" {
				_, err = tx.Exec(ctx, "UPDATE contacts SET "+yes[1:]+" WHERE id=$1", n)
			}
			return err
		})
	})
	if err == nil {
		s.audit(r, id, "imported", "contacts", "", M{"added": added, "updated": updated})
	}
	if err == nil {
		s.cameBack(r.Context(), id.Company, erased)
	}
	return M{"added": added, "updated": updated, "skipped": skipped, "erased": len(erased) / 2}, err
}

func owner(id *Ident) any {
	if id.Super {
		return nil
	}
	return id.User
}

func importBody(r *http.Request) (*importReq, error) {
	in := &importReq{}
	return in, bigBody(r, in)
}

func bigBody(r *http.Request, in any) error {
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 20<<20))
	if err != nil {
		return badField("csv", "The file is too large. Use at most 20 MB.")
	}
	if json.Unmarshal(b, in) != nil {
		return bad("The request is not valid JSON.")
	}
	return nil
}

func csvSafe(v string) string { // stops spreadsheet programs from running cells as formulas
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) && !isPhone(v) {
		return "'" + v
	}
	return v
}

func isPhone(v string) bool { return strings.Trim(v, "+0123456789 -()") == "" }

func (s *Server) exportContacts(r *http.Request, id *Ident) (any, error) {
	s.audit(r, id, "exported", "contacts", "", nil)
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="contacts.csv"`)
		cw := csv.NewWriter(w)
		own := slices.DeleteFunc(must(s.customFields(r.Context(), s.DB.Sys, id.Company)), func(c customField) bool { return c.Entity != "contacts" })
		names, more := []string{}, ""
		for _, c := range own {
			names = append(names, c.Name)
			more += ",coalesce(CASE WHEN jsonb_typeof(custom->'" + c.Key + "')='array' THEN (SELECT string_agg(x,'|') FROM jsonb_array_elements_text(custom->'" + c.Key + "') x) ELSE custom->>'" + c.Key + "' END,'')"
		}
		cw.Write(append([]string{"name", "phone", "email", "organization", "job_title", "city", "address", "stage", "source", "tags", "created_at"}, names...))
		s.tenant(r, id, func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), "SELECT name,phone,email,organization,job_title,city,address,status,source,array_to_string(tags,'|'),to_char(created_at,'YYYY-MM-DD HH24:MI')"+more+" FROM contacts ORDER BY id")
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				v := make([]string, 11+len(own))
				p := make([]any, len(v))
				for i := range v {
					p[i] = &v[i]
				}
				if rows.Scan(p...) == nil {
					for i := range v {
						v[i] = csvSafe(v[i])
					}
					cw.Write(v)
				}
			}
			return nil
		})
		cw.Flush()
	}), nil
}

// ── campaigns ──

func (s *Server) campaignAct(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	act := r.PathValue("act")
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var st string
		if err := tx.QueryRow(ctx, "SELECT status FROM campaigns WHERE id=$1 FOR UPDATE", n).Scan(&st); err != nil {
			return err
		}
		switch act {
		case "start":
			var c int
			tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM campaign_contacts WHERE campaign_id=$1 AND status IN ('pending','dialing'))+(SELECT keep_open::int FROM campaigns WHERE id=$1)", n).Scan(&c)
			if c == 0 {
				return conflict("There is nobody left to call. Import a list or reset the results first.")
			}
			_, err := tx.Exec(ctx, "UPDATE campaigns SET status='running' WHERE id=$1", n)
			return err
		case "pause":
			_, err := tx.Exec(ctx, "UPDATE campaigns SET status='paused' WHERE id=$1 AND status='running'", n)
			return err
		case "reset":
			_, err := tx.Exec(ctx, "UPDATE campaign_contacts SET "+leadAgain+" WHERE campaign_id=$1 AND status IN ('failed','pending')", n)
			return err
		}
		return notFound()
	})
	if err == nil {
		s.audit(r, id, act, "campaigns", n, nil)
		s.Hub.ToPerm(id.Company, "agent.use", "campaign", M{"id": n})
	}
	return nil, err
}

func (s *Server) campaignStats(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["results"], err = db.List(ctx, tx, "SELECT CASE WHEN ended_at IS NULL THEN 'live' ELSE result END AS result,count(*) AS n FROM calls WHERE campaign_id=$1 GROUP BY 1 ORDER BY 2 DESC", n); err != nil {
			return
		}
		if out["dispositions"], err = db.List(ctx, tx, "SELECT coalesce(d.name,'Not set') AS name,coalesce(d.kind,'') AS kind,count(*) AS n FROM calls c LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.campaign_id=$1 AND c.connected_at IS NOT NULL GROUP BY 1,2 ORDER BY 3 DESC", n); err != nil {
			return
		}
		if out["agents"], err = db.List(ctx, tx, "SELECT u.name,count(*) AS calls,coalesce(sum(c.talk_seconds),0) AS talk,count(*) FILTER (WHERE d.kind='success') AS wins FROM calls c JOIN users u ON u.id=c.agent_id LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.campaign_id=$1 AND c.connected_at IS NOT NULL GROUP BY 1 ORDER BY 4 DESC,2 DESC", n); err != nil {
			return
		}
		out["totals"], err = db.One(ctx, tx, `SELECT count(*) AS attempts,count(*) FILTER (WHERE result IN ('answered','abandoned','ivr')) AS people,count(*) FILTER (WHERE result='abandoned') AS abandoned,count(*) FILTER (WHERE ended_at IS NULL) AS live,coalesce(avg(talk_seconds) FILTER (WHERE connected_at IS NOT NULL),0)::int AS avg_talk FROM calls WHERE campaign_id=$1`, n)
		return
	})
	return out, err
}

func (s *Server) previewNext(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	v, err := s.PBX.NextPreview(id.Company, n, id.User)
	return v, s.pbxErr(err)
}

func (s *Server) previewSkip(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "entry")
	if err != nil {
		return nil, err
	}
	s.PBX.SkipPreview(id.Company, n, id.User)
	return nil, nil
}

// ── reports ──

type span struct {
	from, to time.Time
	tz       string
	step     string
	cur      string // currency of the company
}

func (s *Server) span(r *http.Request, id *Ident) span {
	sp := span{tz: "UTC", step: "day", cur: "USD"}
	s.DB.Sys.QueryRow(r.Context(), "SELECT timezone,coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=$1", id.Company).Scan(&sp.tz, &sp.cur)
	loc, err := time.LoadLocation(sp.tz)
	if err != nil {
		loc = time.UTC
	}
	q, now := r.URL.Query(), time.Now().In(loc)
	key := first(q.Get("range"), "7d")
	a, b, _, _, err := periodOf(key, q.Get("from"), q.Get("to"), now)
	if err != nil || key == "all" || b.Sub(a) > 800*24*time.Hour {
		a, b, _, _, _ = periodOf("7d", "", "", now)
	}
	sp.from, sp.to = a, b
	switch days := b.Sub(a).Hours() / 24; {
	case days < 1.5:
		sp.step = "hour"
	case days > 100:
		sp.step = "week"
	}
	return sp
}

// form is how a step of the time is written.
func (sp span) form() string {
	if sp.step == "hour" {
		return "YYYY-MM-DD HH24:00"
	}
	return "YYYY-MM-DD"
}

func (s *Server) reportData(r *http.Request, id *Ident) (any, error) {
	sp := s.span(r, id)
	kind := r.PathValue("kind")
	if m, ok := reportModule[kind]; !ok {
		return nil, notFound()
	} else if !id.moduleOn(m) {
		return nil, forbidden()
	}
	out := M{"from": sp.from, "to": sp.to, "step": sp.step}
	const window = " c.started_at>=$1 AND c.started_at<$2 "
	fm := sp.form()
	series := func(cols string) string {
		return `SELECT to_char(g,'` + fm + `') AS t,` + cols + ` FROM generate_series($1::timestamptz AT TIME ZONE $3,($2::timestamptz AT TIME ZONE $3)-interval '1 minute',interval '1 ` + sp.step + `') g LEFT JOIN calls c ON c.started_at>=(g AT TIME ZONE $3) AND c.started_at<((g+interval '1 ` + sp.step + `') AT TIME ZONE $3) AND c.started_at<$2 GROUP BY g ORDER BY g`
	}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		list := func(key, sql string, args ...any) {
			if err == nil {
				out[key], err = db.List(ctx, tx, sql, args...)
			}
		}
		one := func(key, sql string, args ...any) {
			if err == nil {
				out[key], err = db.One(ctx, tx, sql, args...)
			}
		}
		switch kind {
		case "calls":
			one("totals", `SELECT count(*) AS calls,count(*) FILTER (WHERE direction='inbound') AS inbound,count(*) FILTER (WHERE direction='outbound') AS outbound,count(connected_at) AS answered,count(*) FILTER (WHERE result='abandoned') AS abandoned,coalesce(sum(talk_seconds),0) AS talk,coalesce(avg(talk_seconds) FILTER (WHERE connected_at IS NOT NULL),0)::int AS avg_talk,coalesce(avg(wait_seconds) FILTER (WHERE queued_at IS NOT NULL),0)::int AS avg_wait FROM calls c WHERE`+window, sp.from, sp.to)
			one("before", `SELECT count(*) AS calls,count(connected_at) AS answered,count(*) FILTER (WHERE result='abandoned') AS abandoned,coalesce(avg(talk_seconds) FILTER (WHERE connected_at IS NOT NULL),0)::int AS avg_talk,coalesce(avg(wait_seconds) FILTER (WHERE queued_at IS NOT NULL),0)::int AS avg_wait FROM calls c WHERE`+window, sp.from.Add(sp.from.Sub(sp.to)), sp.from)
			list("series", series("count(c.id) FILTER (WHERE c.direction='inbound') AS inbound,count(c.id) FILTER (WHERE c.direction='outbound') AS outbound,count(c.connected_at) AS answered,count(c.id) FILTER (WHERE c.result='abandoned') AS abandoned"), sp.from, sp.to, sp.tz)
			list("heat", "SELECT extract(isodow FROM started_at AT TIME ZONE $3)::int AS day,extract(hour FROM started_at AT TIME ZONE $3)::int AS hour,count(*) AS n FROM calls c WHERE"+window+"GROUP BY 1,2", sp.from, sp.to, sp.tz)
			list("results", "SELECT result,count(*) AS n FROM calls c WHERE"+window+"AND ended_at IS NOT NULL GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
			list("dispositions", "SELECT d.name,d.kind,count(*) AS n FROM calls c JOIN dispositions d ON d.id=c.disposition_id WHERE"+window+"GROUP BY 1,2 ORDER BY 3 DESC", sp.from, sp.to)
		case "queues":
			list("rows", `SELECT q.id,q.name,q.sla_seconds,count(c.id) AS offered,count(c.connected_at) AS answered,count(c.id) FILTER (WHERE c.result='abandoned') AS abandoned,count(c.id) FILTER (WHERE c.connected_at IS NOT NULL AND c.wait_seconds<=q.sla_seconds) AS in_sla,coalesce(avg(c.wait_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::int AS avg_wait,coalesce(max(c.wait_seconds),0) AS max_wait,coalesce(avg(c.talk_seconds) FILTER (WHERE c.connected_at IS NOT NULL),0)::int AS avg_talk
				FROM queues q LEFT JOIN calls c ON c.queue_id=q.id AND c.queued_at IS NOT NULL AND`+window+"GROUP BY q.id ORDER BY 4 DESC", sp.from, sp.to)
			queue, _ := strconv.ParseInt(r.URL.Query().Get("queue"), 10, 64)
			steps := "(VALUES (1,0,10),(2,10,20),(3,20,30),(4,30,60),(5,60,120),(6,120,300),(7,300,1000000)) s(n,a,b)"
			list("waits", "SELECT s.a,s.b,count(c.id) FILTER (WHERE c.connected_at IS NOT NULL) AS answered,count(c.id) FILTER (WHERE c.result='abandoned') AS lost FROM "+steps+" LEFT JOIN calls c ON c.queued_at IS NOT NULL AND c.wait_seconds>=s.a AND c.wait_seconds<s.b AND ($3::bigint=0 OR c.queue_id=$3) AND"+window+"GROUP BY s.n,s.a,s.b ORDER BY s.n", sp.from, sp.to, queue)
			// Asterisk's own log knows what the calls do not: whose phone rang in vain, and how people left the queue
			log := " l.at>=$1 AND l.at<$2 AND ($3::bigint=0 OR l.queue_id=$3) "
			list("left", `SELECT CASE WHEN l.event IN ('CONNECT','ABANDON','EXITEMPTY') THEN l.event WHEN l.data4 IN ('callback','transferred','one agent','taken','timeout') THEN l.data4 WHEN l.event='EXITWITHTIMEOUT' THEN 'timeout' ELSE 'other' END AS name,count(*) AS n
				FROM queue_log l WHERE l.event IN ('CONNECT','ABANDON','EXITEMPTY','EXITWITHTIMEOUT','WITHDRAW') AND`+log+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to, queue)
			list("agents", `SELECT u.id,u.name,count(*) FILTER (WHERE l.event='CONNECT') AS answered,count(*) FILTER (WHERE l.event='RINGNOANSWER') AS missed,coalesce(round(avg(nullif(l.data3,'')::numeric) FILTER (WHERE l.event='CONNECT' AND l.data3 ~ '^[0-9]+$'),1),0) AS rang,
				coalesce(round(avg(l.data2::numeric) FILTER (WHERE l.event LIKE 'COMPLETE%' AND l.data2 ~ '^[0-9]+$')),0)::int AS talk,count(*) FILTER (WHERE l.event='COMPLETEAGENT') AS ended
				FROM queue_log l JOIN users u ON u.id=l.user_id WHERE`+log+"GROUP BY u.id HAVING count(*) FILTER (WHERE l.event IN ('CONNECT','RINGNOANSWER'))>0 ORDER BY 3 DESC", sp.from, sp.to, queue)
		case "agents":
			list("rows", `SELECT u.id,u.name,count(c.id) AS calls,count(c.id) FILTER (WHERE c.direction='inbound') AS inbound,count(c.id) FILTER (WHERE c.direction='outbound') AS outbound,coalesce(sum(c.talk_seconds),0) AS talk,coalesce(avg(c.talk_seconds),0)::int AS avg_talk,coalesce(sum(c.hold_seconds),0) AS hold,count(d.id) FILTER (WHERE d.kind='success') AS wins,
				(SELECT round(avg(score),1) FROM qa_reviews x WHERE x.agent_id=u.id AND x.created_at>=$1 AND x.created_at<$2) AS qa,
				(SELECT json_object_agg(state,secs) FROM (SELECT state,sum(extract(epoch FROM least(coalesce(ended_at,now()),$2)-greatest(started_at,$1)))::int AS secs FROM agent_state_log l WHERE l.user_id=u.id AND l.started_at<$2 AND coalesce(l.ended_at,now())>$1 GROUP BY 1) y) AS states
				FROM users u LEFT JOIN calls c ON c.agent_id=u.id AND c.connected_at IS NOT NULL AND`+window+"LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE u.status='active' GROUP BY u.id ORDER BY 3 DESC", sp.from, sp.to)
		case "sales":
			pipe, _ := strconv.ParseInt(r.URL.Query().Get("pipeline"), 10, 64)
			one("totals", "SELECT coalesce(sum(amount) FILTER (WHERE s.kind='won' AND closed_at>=$1 AND closed_at<$2),0) AS won,count(*) FILTER (WHERE s.kind='won' AND closed_at>=$1 AND closed_at<$2) AS won_n,count(*) FILTER (WHERE s.kind='lost' AND closed_at>=$1 AND closed_at<$2) AS lost_n,coalesce(sum(amount) FILTER (WHERE s.kind='open'),0) AS open,coalesce(round(sum(amount*s.chance/100.0) FILTER (WHERE s.kind='open'),2),0) AS likely,coalesce(avg(extract(epoch FROM closed_at-d.created_at)) FILTER (WHERE s.kind='won' AND closed_at>=$1 AND closed_at<$2),0)::bigint AS to_win FROM deals d JOIN stages s ON s.id=d.stage_id WHERE ($3::bigint=0 OR s.pipeline_id=$3)", sp.from, sp.to, pipe)
			list("stages", "SELECT p.name AS pipeline,s.name,s.kind,s.color,count(d.id) AS n,coalesce(sum(d.amount),0) AS amount FROM stages s JOIN pipelines p ON p.id=s.pipeline_id LEFT JOIN deals d ON d.stage_id=s.id WHERE ($1::bigint=0 OR s.pipeline_id=$1) GROUP BY s.id,p.id ORDER BY p.position,p.id,s.position,s.id", pipe)
			list("owners", "SELECT coalesce(u.name,'Nobody') AS name,count(*) AS n,coalesce(sum(d.amount),0) AS amount FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='won' LEFT JOIN users u ON u.id=d.owner_id WHERE d.closed_at>=$1 AND d.closed_at<$2 AND ($3::bigint=0 OR s.pipeline_id=$3) GROUP BY 1 ORDER BY 3 DESC", sp.from, sp.to, pipe)
			list("reasons", "SELECT coalesce(r.name,'No reason given') AS name,count(*) AS n,sum(d.amount) AS amount FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='lost' LEFT JOIN lost_reasons r ON r.id=d.lost_reason_id WHERE d.closed_at>=$1 AND d.closed_at<$2 AND ($3::bigint=0 OR s.pipeline_id=$3) GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to, pipe)
			list("steps", `SELECT p.name AS pipeline,s.name,s.kind,count(DISTINCT m.deal_id) AS came,count(DISTINCT m.deal_id) FILTER (WHERE EXISTS (SELECT 1 FROM deal_moves x JOIN stages w ON w.id=x.to_stage AND w.kind='won' WHERE x.deal_id=m.deal_id AND x.at>=m.at)) AS won,
				(SELECT coalesce(avg(x.seconds),0)::bigint FROM deal_moves x WHERE x.from_stage=s.id AND x.at>=$1 AND x.at<$2) AS stay FROM stages s JOIN pipelines p ON p.id=s.pipeline_id LEFT JOIN deal_moves m ON m.to_stage=s.id AND m.at>=$1 AND m.at<$2 WHERE s.kind='open' AND ($3::bigint=0 OR s.pipeline_id=$3) GROUP BY s.id,p.id ORDER BY p.position,p.id,s.position,s.id`, sp.from, sp.to, pipe)
			list("companies", "SELECT o.id,o.name,count(*) AS n,sum(d.amount) AS amount FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='won' JOIN organizations o ON o.id=d.org_id WHERE d.closed_at>=$1 AND d.closed_at<$2 AND ($3::bigint=0 OR s.pipeline_id=$3) GROUP BY o.id ORDER BY 4 DESC LIMIT 10", sp.from, sp.to, pipe)
			list("forecast", "SELECT to_char(expected_close,'YYYY-MM') AS month,sum(amount) AS amount,round(sum(amount*s.chance/100.0),2) AS likely,count(*) AS n FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='open' WHERE expected_close>=date_trunc('month',now()) AND ($1::bigint=0 OR s.pipeline_id=$1) GROUP BY 1 ORDER BY 1 LIMIT 6", pipe)
		case "credit":
			return s.creditReport(ctx, id.Company, sp, out, one, list)
		case "hours":
			return s.hoursReport(ctx, tx, id, sp, out)
		default:
			moduleReport(kind, out, sp, one, list, series)
		}
		return err
	})
	return out, err
}

func (s *Server) home(r *http.Request, id *Ident) (any, error) {
	out := M{}
	sp := s.span(r, id)
	loc, _ := time.LoadLocation(sp.tz)
	if loc == nil {
		loc = time.UTC
	}
	n := time.Now().In(loc)
	day := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["me"], err = db.One(ctx, tx, "SELECT count(*) AS calls,coalesce(sum(talk_seconds),0) AS talk,count(*) FILTER (WHERE d.kind='success') AS wins FROM calls c LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.agent_id=$1 AND c.connected_at IS NOT NULL AND c.started_at>=$2", id.User, day); err != nil {
			return
		}
		if out["tasks"], err = db.List(ctx, tx, "SELECT t.id,t.title,t.kind,t.due_at,t.contact_id,c.name AS contact,c.phone FROM tasks t LEFT JOIN contacts c ON c.id=t.contact_id WHERE t.assignee_id=$1 AND t.done_at IS NULL ORDER BY t.due_at NULLS LAST LIMIT 8", id.User); err != nil {
			return
		}
		if id.Can("reports.view") {
			if out["team"], err = db.One(ctx, tx, "SELECT count(*) AS calls,count(connected_at) AS answered,count(*) FILTER (WHERE result='abandoned') AS abandoned,coalesce(avg(wait_seconds) FILTER (WHERE connected_at IS NOT NULL AND queued_at IS NOT NULL),0)::int AS avg_wait FROM calls WHERE started_at>=$1", day); err != nil {
				return
			}
			if out["hours"], err = db.List(ctx, tx, "SELECT h AS hour,count(c.id) FILTER (WHERE c.direction='inbound') AS inbound,count(c.id) FILTER (WHERE c.direction='outbound') AS outbound FROM generate_series(0,23) h LEFT JOIN calls c ON c.started_at>=$1 AND extract(hour FROM c.started_at AT TIME ZONE $2)=h GROUP BY h ORDER BY h", day, sp.tz); err != nil {
				return
			}
		}
		if id.Can("orders.view") {
			if out["orders"], err = db.One(ctx, tx, "SELECT count(*) AS today,count(*) FILTER (WHERE status='confirmed') AS confirmed,count(*) FILTER (WHERE status='cancelled') AS cancelled,count(*) FILTER (WHERE status IN ('agent','change_requested','review')) AS waiting FROM orders WHERE kind='order' AND created_at>=$1", day); err != nil {
				return
			}
		}
		if id.Can("deals.view") {
			if out["deals"], err = db.One(ctx, tx, "SELECT coalesce(sum(amount) FILTER (WHERE s.kind='open'),0) AS open,count(*) FILTER (WHERE s.kind='open') AS n,coalesce(sum(amount) FILTER (WHERE s.kind='won' AND closed_at>=date_trunc('month',now())),0) AS won FROM deals d JOIN stages s ON s.id=d.stage_id"); err != nil {
				return
			}
		}
		if id.moduleOn("crm") && id.Can("contacts.view") {
			if out["meetings"], err = db.List(ctx, tx, "SELECT m.id,m.title,m.kind,m.starts_at,m.ends_at,m.contact_id,coalesce(k.name,m.guest->>'name') AS contact FROM meetings m LEFT JOIN contacts k ON k.id=m.contact_id WHERE (m.user_id=$1 OR $1=ANY(m.others)) AND m.status='planned' AND m.ends_at>now() AND m.starts_at<date_trunc('day',now() AT TIME ZONE $2)::timestamp AT TIME ZONE $2+interval '2 days' ORDER BY m.starts_at LIMIT 6", id.User, s.zone(ctx, id.Company)); err != nil {
				return
			}
		}
		if id.moduleOn("crm") && id.Can("tickets.view") {
			if out["tickets"], err = db.List(ctx, tx, "SELECT t.id,"+ticketRef+" AS ref,t.subject,t.priority,"+ticketDue+" AS due_at,k.name AS contact FROM tickets t LEFT JOIN contacts k ON k.id=t.contact_id WHERE t.assignee_id=$1 AND t.merged_into IS NULL AND t.status='open' ORDER BY due_at NULLS LAST,t.last_at DESC LIMIT 5", id.User); err != nil {
				return
			}
		}
		out["targets"], err = s.targets(r, tx, id, day)
		return
	})
	return out, err
}

func (s *Server) targets(r *http.Request, tx pgx.Tx, id *Ident, day time.Time) (any, error) {
	rows, err := tx.Query(r.Context(), "SELECT t.id,t.name,t.user_id,t.metric,t.period,t.goal::float8 FROM targets t WHERE t.user_id IS NULL OR t.user_id=$1 ORDER BY t.user_id NULLS LAST,t.id LIMIT 6", id.User)
	if err != nil {
		return nil, err
	}
	type tg struct {
		ID     int64   `json:"id"`
		Name   string  `json:"name"`
		User   *int64  `json:"user_id"`
		Metric string  `json:"metric"`
		Period string  `json:"period"`
		Goal   float64 `json:"goal"`
	}
	ts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tg])
	if err != nil {
		return nil, err
	}
	out := []M{}
	for _, t := range ts {
		from := day
		if t.Period == "week" {
			from = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		} else if t.Period == "month" {
			from = day.AddDate(0, 0, 1-day.Day())
		}
		sql := map[string]string{
			"won_amount":       "SELECT coalesce(sum(amount),0)::float8 FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='won' WHERE closed_at>=$1 AND ($2::bigint IS NULL OR owner_id=$2)",
			"won_deals":        "SELECT count(*)::float8 FROM deals d JOIN stages s ON s.id=d.stage_id AND s.kind='won' WHERE closed_at>=$1 AND ($2::bigint IS NULL OR owner_id=$2)",
			"calls":            "SELECT count(*)::float8 FROM calls WHERE connected_at IS NOT NULL AND started_at>=$1 AND ($2::bigint IS NULL OR agent_id=$2)",
			"talk_minutes":     "SELECT (coalesce(sum(talk_seconds),0)/60)::float8 FROM calls WHERE started_at>=$1 AND ($2::bigint IS NULL OR agent_id=$2)",
			"orders_confirmed": "SELECT count(*)::float8 FROM orders WHERE kind='order' AND status='confirmed' AND decided_at>=$1 AND ($2::bigint IS NULL OR true)",
		}[t.Metric]
		var v float64
		if err := tx.QueryRow(r.Context(), sql, from, t.User).Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, M{"id": t.ID, "name": t.Name, "metric": t.Metric, "period": t.Period, "goal": t.Goal, "value": v, "team": t.User == nil})
	}
	return out, nil
}
