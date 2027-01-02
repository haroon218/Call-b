package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// The public side: a page where customers ask for their data, and the link to their copy. And how long data stays at all.

type askChoice struct {
	Key, Name, About string
	On               bool
}

var askChoices = []askChoice{{"copy", "A copy of my data", "Everything we have about you, in one file.", false}, {"correct", "Something is wrong", "Tell us what, and we correct it.", false}, {"delete", "Delete my data", "We delete everything that the law does not ask us to keep.", false}}

// dataPage is the address of the page, empty when the company does not use it.
func (s *Server) dataPage(ctx context.Context, company int64) string {
	if p, err := s.privacy(ctx, company); err == nil && p.On {
		return s.site(company) + "/your-data/" + p.Code
	}
	return ""
}

func (s *Server) privacyPages() {
	ask := func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		var company int64
		if s.DB.Sys.QueryRow(ctx, "SELECT p.company_id FROM privacy_setup p JOIN companies c ON c.id=p.company_id AND c.status<>'suspended' WHERE p.code=$1 AND p.page_on", r.PathValue("code")).Scan(&company) != nil {
			http.Error(w, "This page does not exist.", 404)
			return nil
		}
		set, err := s.privacy(ctx, company)
		if err != nil {
			return err
		}
		d := M{"Title": set.Title, "Text": set.Words, "Policy": set.Policy}
		kind := ""
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
			if r.ParseForm() != nil {
				return bad("The page could not be read.")
			}
			in := &dataRequest{Kind: r.PostForm.Get("kind"), Source: "page", Name: r.PostForm.Get("name"), Email: r.PostForm.Get("email"), Phone: r.PostForm.Get("phone"), Contacts: []int64{}}
			kind = in.Kind
			d["Email"], d["Name"], d["Phone"], d["Words"] = in.Email, in.Name, in.Phone, r.PostForm.Get("words")
			problem := func() error {
				if !slices.Contains(set.Kinds, in.Kind) {
					return bad("Choose what you want.")
				}
				if strings.TrimSpace(in.Email) == "" {
					return bad("Enter your email address.")
				}
				if err := s.checkRequest(ctx, company, in); err != nil {
					return err
				}
				if !s.limits.ok("yourdata:"+s.ip(r), 10, time.Hour) {
					return bad("Too many requests from here. Try again in an hour.")
				}
				return nil
			}()
			if problem == nil && r.PostForm.Get("website") == "" && s.limits.ok("yourdata:"+itoa(company)+in.Email, 3, 24*time.Hour) {
				problem = s.dataConfirm(ctx, company, in, r.PostForm.Get("words"))
			}
			var e *Err
			switch {
			case problem == nil: // the same words for everybody: the page does not tell who is a customer
				d["SavedTitle"], d["Saved"] = "Look into your mailbox", "We sent a link to "+strings.ToLower(in.Email)+". Your request starts when you open it. The link works for 7 days."
			case errors.As(problem, &e):
				d["Bad"] = e.Message
			default:
				slog.Error("data request", "err", problem)
				d["Bad"] = "This did not work. Try again later."
			}
		}
		l := []askChoice{}
		for _, c := range askChoices {
			if slices.Contains(set.Kinds, c.Key) {
				c.On = c.Key == kind
				l = append(l, c)
			}
		}
		d["Kinds"] = l
		return s.consentPage(w, r, "ask", company, d)
	}
	s.public("GET /your-data/{code}", ask)
	s.public("POST /your-data/{code}", ask)

	confirm := func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		sum := sha256.Sum256([]byte(r.PathValue("key")))
		var id, company int64
		var kind, status, email string
		var due time.Time
		if s.DB.Sys.QueryRow(ctx, "SELECT d.id,d.company_id,d.kind,d.status,d.email,d.due_on FROM data_requests d JOIN companies c ON c.id=d.company_id AND c.status<>'suspended' WHERE d.confirm_hash=$1", sum[:]).Scan(&id, &company, &kind, &status, &email, &due) != nil {
			http.Error(w, "This link does not exist, or it is too old.", 404)
			return nil
		}
		if r.Method == http.MethodPost && status == "confirm" { // programs that look at links in emails only open them
			set, err := s.privacy(ctx, company)
			if err != nil {
				return err
			}
			err = s.DB.Sys.QueryRow(ctx, `UPDATE data_requests d SET status='open',email_ok=true,created_at=now(),due_on=(now() AT TIME ZONE c.timezone)::date+$2::int,contacts=ARRAY(SELECT k.id FROM contacts k WHERE k.company_id=d.company_id AND lower(k.email)=d.email ORDER BY k.id LIMIT 20)
				FROM companies c WHERE c.id=d.company_id AND d.id=$1 AND d.status='confirm' RETURNING d.due_on`, id, set.Days).Scan(&due)
			if err == nil {
				status = "open"
				s.askedNow(company, id, kind, "page")
			} else if !db.NotFound(err) {
				return err
			}
		}
		d := M{"Title": "Is this your request?", "Text": map[string]string{"copy": "You want a copy of the data that we have about you.", "correct": "You want us to correct your data.", "delete": "You want us to delete your data."}[kind], "Button": "Yes, start it", "Small": "It is about " + email + ". You did not ask for this? Close this page, and nothing happens."}
		if status != "confirm" {
			d = M{"Title": "Thank you", "Text": "We have your request. You get our answer by email, by " + due.Format("2 January 2006") + " at the latest."}
			if status != "open" {
				d["Text"] = "This request is finished."
			}
		}
		return s.consentPage(w, r, "step", company, d)
	}
	s.public("GET /your-data/confirm/{key}", confirm)
	s.public("POST /your-data/confirm/{key}", confirm)

	get := func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		sum := sha256.Sum256([]byte(r.PathValue("key")))
		var id, company, size int64
		var file string
		var until time.Time
		if s.DB.Sys.QueryRow(ctx, "SELECT d.id,d.company_id,d.file,d.file_bytes,d.file_until FROM data_requests d JOIN companies c ON c.id=d.company_id AND c.status<>'suspended' WHERE d.file_key=$1 AND d.file<>'' AND d.file_until>now()", sum[:]).Scan(&id, &company, &file, &size, &until) != nil {
			http.Error(w, "This link does not exist, or its time is over.", 404)
			return nil
		}
		if r.Method == http.MethodPost {
			if !s.limits.ok("mydata:"+itoa(id), 20, time.Hour) {
				return &Err{429, "slow_down", "Too many downloads. Try again later.", ""}
			}
			s.DB.Sys.Exec(ctx, "UPDATE data_requests SET file_got_at=coalesce(file_got_at,now()) WHERE id=$1", id)
			s.privacyChanged(company)
			s.sendCopy(w, r, file)
			return nil
		}
		mb := fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
		if size < 1<<20 {
			mb = fmt.Sprintf("%d KB", size>>10+1)
		}
		return s.consentPage(w, r, "step", company, M{"Title": "Your data", "Text": "This is the copy of what we have about you. It is a ZIP file of " + mb + ". Open “Read me first” in it.", "Button": "Download", "Small": "This link works until " + until.Format("2 January 2006") + ". Do not give it to anybody."})
	}
	s.public("GET /my-data/{key}", get)
	s.public("POST /my-data/{key}", get)
}

// dataConfirm keeps a request aside until the owner of the address confirms it.
func (s *Server) dataConfirm(ctx context.Context, company int64, d *dataRequest, text string) error {
	key := secure.Token(24)
	id, err := s.newRequest(ctx, company, d, text, "", 0)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(key))
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE data_requests SET status='confirm',confirm_hash=$2 WHERE id=$1", id, sum[:]); err != nil {
		return err
	}
	return s.mail(ctx, outMail{Company: company, Kind: "privacy", To: d.Email, Subject: "Confirm your request", Text: "Somebody asked us about the data of this email address. If it was you, press the button. If not, you do not have to do anything.", Button: "Yes, it was me", Link: s.site(company) + "/your-data/confirm/" + key})
}

// ── how long data stays ──

type keepRule struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	About string `json:"about"`
	Group string `json:"group"`
	Mod   string `json:"-"`
	Min   int    `json:"min"`
	what  string // SELECT of the ids that are too old: $1 is the company, $2 the days
	files string // tokens of files that go with them
	drop  []string
}

// noHold leaves out who must not be deleted for now, also where only the number or the address says who it is.
func noHold(phones, mail string) string {
	return " AND NOT EXISTS (SELECT 1 FROM contacts h WHERE h.company_id=t.company_id AND h.hold<>'' AND (h.id=t.contact_id OR h.phone_norm<>'' AND h.phone_norm IN (" + phones + ") OR h.email<>'' AND lower(h.email)=lower(" + mail + ")))"
}

const old = "<now()-make_interval(days=>$2::int)"

var keepRules = []keepRule{
	{Key: "chats", Label: "Chats", About: "Counted from the last message. Pictures and voice messages go too.", Group: "Messages", Mod: "meta", Min: 30, what: "SELECT t.id FROM conversations t WHERE t.company_id=$1 AND coalesce(t.last_at,t.created_at)" + old + noHold("t.peer_id", "''"),
		files: "SELECT m.media->>'file' FROM messages m WHERE m.conversation_id=ANY($1) AND m.media->>'file'<>''", drop: []string{"DELETE FROM chat_form_answers WHERE conversation_id=ANY($1)", "DELETE FROM ai_questions WHERE conversation_id=ANY($1)", "DELETE FROM conversations WHERE id=ANY($1)"}},
	{Key: "sms", Label: "SMS", About: "Counted from the day it was sent or arrived.", Group: "Messages", Mod: smsMod, Min: 30, what: "SELECT t.id FROM sms t WHERE t.company_id=$1 AND t.created_at" + old + noHold("t.phone", "''"), drop: []string{"DELETE FROM sms WHERE id=ANY($1)"}},
	{Key: "mail_in", Label: "Emails in mailboxes of colleagues", About: "Only the copies here go. In the mailboxes themselves they stay.", Group: "Messages", Mod: "crm", Min: 30, what: "SELECT t.id FROM mail_in t WHERE t.company_id=$1 AND t.at" + old + noHold("''", "t.address"),
		files: "SELECT f.token FROM media_files f WHERE f.mail_id=ANY($1)", drop: []string{"DELETE FROM mail_in WHERE id=ANY($1)"}},
	{Key: "faxes", Label: "Faxes", About: "The pages and the line in the list. Reports lose them too.", Group: "Messages", Mod: faxMod, Min: 30, what: "SELECT t.id FROM faxes t WHERE t.company_id=$1 AND t.status NOT IN ('waiting','sending','receiving') AND t.created_at" + old + noHold("t.number", "''"),
		files: "SELECT m.token FROM media_files m JOIN faxes f ON m.id IN (f.file_id,f.picture_id) WHERE f.id=ANY($1)", drop: []string{"DELETE FROM faxes WHERE id=ANY($1)"}},
	{Key: "video", Label: "Video meetings", About: "Who was there, the chat, the recordings and the minutes.", Group: "Messages", Mod: videoMod, Min: 7, what: "SELECT t.id FROM video_meetings t WHERE t.company_id=$1 AND t.ended_at" + old + noHold("coalesce((SELECT phone_norm FROM contacts WHERE id=t.contact_id),'')", "''"),
		drop: []string{"DELETE FROM video_meetings WHERE id=ANY($1)"}},
	{Key: "emails", Label: "Sent emails", About: "They never stay longer than 180 days.", Group: "Messages", Min: 7, what: "SELECT t.id FROM emails t WHERE t.company_id=$1 AND t.status<>'pending' AND t.created_at" + old + noHold("''", "t.to_email"), drop: []string{"DELETE FROM emails WHERE id=ANY($1)"}},
	{Key: "tickets", Label: "Finished tickets", About: "Counted from the day they were solved. Open tickets stay.", Group: "Support", Mod: "crm", Min: 30, what: "SELECT t.id FROM tickets t WHERE t.company_id=$1 AND t.status IN ('resolved','closed') AND coalesce(t.resolved_at,t.updated_at)" + old + noHold("''", "t.email"),
		files: "SELECT f.token FROM media_files f WHERE f.ticket_id=ANY($1)", drop: []string{"DELETE FROM tickets WHERE id=ANY($1)"}},
	{Key: "texts", Label: "Written calls", About: "The text and the summary of calls, also of calls with the AI. The call stays in the list.", Group: "Calls", Mod: "calls|telephony|dialer", Min: 7, what: "SELECT t.id FROM calls t WHERE t.company_id=$1 AND t.started_at" + old + " AND (EXISTS (SELECT 1 FROM call_texts x WHERE x.call_id=t.id) OR EXISTS (SELECT 1 FROM ai_calls x WHERE x.call_id=t.id))" + noHold("t.from_number,t.to_number", "''"),
		drop: []string{"DELETE FROM call_lines WHERE call_id=ANY($1)", "DELETE FROM call_hits WHERE call_id=ANY($1)", "DELETE FROM call_texts WHERE call_id=ANY($1)", "DELETE FROM ai_calls WHERE call_id=ANY($1)"}},
	{Key: "calls", Label: "Numbers and notes in calls", About: "The number, the name and the notes go. Your reports keep their figures. A call with a recording waits until the recording is gone.", Group: "Calls", Mod: "calls|telephony|dialer|robocall", Min: 30,
		what: "SELECT t.id FROM calls t WHERE t.company_id=$1 AND t.started_at" + old + " AND (t.contact_id IS NOT NULL OR t.direction='inbound' AND t.from_number<>'' OR t.direction='outbound' AND t.to_number<>'') AND NOT EXISTS (SELECT 1 FROM recordings r WHERE r.call_id=t.id)" + noHold("t.from_number,t.to_number", "''"),
		drop: []string{"DELETE FROM cdr l USING calls t WHERE t.id=ANY($1) AND t.linkedid<>'' AND l.linkedid=t.linkedid", "DELETE FROM cel l USING calls t WHERE t.id=ANY($1) AND t.linkedid<>'' AND l.linkedid=t.linkedid", "UPDATE queue_log l SET data2='',data='' FROM calls t WHERE t.id=ANY($1) AND t.linkedid<>'' AND l.callid=t.linkedid AND l.event='ENTERQUEUE'", "UPDATE call_charges SET number='' WHERE call_id=ANY($1)", "DELETE FROM call_events WHERE call_id=ANY($1)",
			"UPDATE calls t SET from_number=CASE WHEN t.direction='inbound' THEN '' ELSE t.from_number END,to_number=CASE WHEN t.direction='outbound' THEN '' ELSE t.to_number END,notes='',variables='{}',contact_id=NULL WHERE t.id=ANY($1)"}},
	{Key: "orders", Label: "Names on finished orders", About: "Name, phone and address go. The items and the amount stay for your reports.", Group: "Orders", Mod: "robocall|meta", Min: 30,
		what: "SELECT t.id FROM orders t WHERE t.company_id=$1 AND t.phone<>'' AND t.status NOT IN ('pending','calling','review','agent','change_requested') AND t.created_at" + old + noHold("t.phone", "t.email"),
		drop: []string{"UPDATE orders SET customer_name='Deleted person',phone='',email='',address='',old_address='',note='',delivery_note='',variables='{}',contact_id=NULL,link=NULL WHERE id=ANY($1)"}},
	{Key: "leads", Label: "Leads from ads", About: "The answers in the form go. How many leads an ad brought stays.", Group: "Marketing", Mod: "meta|outreach", Min: 30, what: "SELECT t.id FROM ad_leads t WHERE t.company_id=$1 AND (t.phone<>'' OR t.email<>'' OR t.name<>'') AND t.filled_at" + old + noHold("t.phone", "t.email"),
		drop: []string{"UPDATE ad_leads SET name='',phone='',email='',answers='{}',click='',contact_id=NULL WHERE id=ANY($1)"}},
	{Key: "people", Label: "People who never bought", About: "Contacts without an order, a payment or a deal, when nothing happened with them for this long.", Group: "Customers", Mod: "crm|meta|outreach", Min: 90,
		what: "SELECT t.id FROM contacts t WHERE t.company_id=$1 AND t.hold='' AND t.updated_at" + old + " AND NOT EXISTS (SELECT 1 FROM orders x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM chat_orders x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM payments x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM deals x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM site_sales x WHERE x.contact_id=t.id) AND NOT EXISTS (SELECT 1 FROM quotes x WHERE x.contact_id=t.id)" +
			" AND NOT EXISTS (SELECT 1 FROM calls x WHERE x.contact_id=t.id AND x.started_at>=now()-make_interval(days=>$2::int)) AND NOT EXISTS (SELECT 1 FROM conversations x WHERE x.contact_id=t.id AND x.last_at>=now()-make_interval(days=>$2::int)) AND NOT EXISTS (SELECT 1 FROM tickets x WHERE x.contact_id=t.id AND (x.status NOT IN ('resolved','closed') OR x.updated_at>=now()-make_interval(days=>$2::int)))" +
			" AND NOT EXISTS (SELECT 1 FROM notes x WHERE x.contact_id=t.id AND x.created_at>=now()-make_interval(days=>$2::int)) AND NOT EXISTS (SELECT 1 FROM tasks x WHERE x.contact_id=t.id AND x.done_at IS NULL) AND NOT EXISTS (SELECT 1 FROM meetings x WHERE x.contact_id=t.id AND x.starts_at>=now()-make_interval(days=>$2::int)) AND NOT EXISTS (SELECT 1 FROM visitors x WHERE x.contact_id=t.id AND x.last_at>=now()-make_interval(days=>$2::int))",
		drop: []string{"DELETE FROM contacts WHERE id=ANY($1)"}},
	{Key: "talk", Label: "Team chat", About: "What your colleagues write to each other. Files go too.", Group: "Your team", Min: 30, what: "SELECT t.id FROM talk_messages t WHERE t.company_id=$1 AND t.at" + old,
		files: "SELECT m.token FROM talk_messages m WHERE m.id=ANY($1) AND m.token IS NOT NULL", drop: []string{"DELETE FROM talk_messages WHERE id=ANY($1)"}},
	{Key: "audit", Label: "Audit log", About: "Who changed what in this panel.", Group: "Your team", Min: 180, what: "SELECT t.id FROM audit_logs t WHERE t.company_id=$1 AND t.created_at" + old, drop: []string{"DELETE FROM audit_logs WHERE id=ANY($1)"}},
}

func (s *Server) keepRoutes() {
	h := s.handle
	h("GET /api/data-keep", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		days, err := s.keepDays(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		type row struct {
			keepRule
			Days int   `json:"days"`
			All  int64 `json:"gone"`
		}
		out := []row{}
		for _, k := range keepRules {
			if allows(id.mods(), k.Mod) {
				x := row{keepRule: k, Days: days[k.Key]}
				s.DB.Sys.QueryRow(ctx, "SELECT coalesce(sum(n),0) FROM data_swept WHERE company_id=$1 AND kind=$2 AND day>current_date-30", id.Company, k.Key).Scan(&x.All)
				out = append(out, x)
			}
		}
		return M{"rules": out, "recordings": id.moduleOn("telephony") || id.moduleOn("calls"), "website": id.moduleOn("outreach") || id.moduleOn("meta")}, nil
	})
	// How much would go: asked before a rule is saved.
	h("GET /api/data-keep/{kind}/count", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		k, days, err := keepOf(r.PathValue("kind"), int(atoi(r.URL.Query().Get("days"))))
		if err != nil {
			return nil, err
		}
		var n int64
		if days > 0 {
			err = s.DB.Sys.QueryRow(r.Context(), "SELECT count(*) FROM ("+k.what+") x", id.Company, days).Scan(&n)
		}
		return M{"n": n}, err
	})
	h("PUT /api/data-keep/{kind}", privacyEdit, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Days int }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		k, days, err := keepOf(r.PathValue("kind"), in.Days)
		if err != nil {
			return nil, err
		}
		if days == 0 {
			_, err = s.DB.Sys.Exec(r.Context(), "DELETE FROM data_keep WHERE company_id=$1 AND kind=$2", id.Company, k.Key)
		} else {
			_, err = s.DB.Sys.Exec(r.Context(), "INSERT INTO data_keep(company_id,kind,days) VALUES($1,$2,$3) ON CONFLICT(company_id,kind) DO UPDATE SET days=excluded.days", id.Company, k.Key, days)
		}
		s.audit(r, id, "changed", "data_keep", k.Key, M{"days": days})
		return nil, err
	})
}

func keepOf(key string, days int) (*keepRule, int, error) {
	i := slices.IndexFunc(keepRules, func(k keepRule) bool { return k.Key == key })
	if i < 0 {
		return nil, 0, notFound()
	}
	if k := &keepRules[i]; days == 0 || days >= k.Min && days <= 7300 {
		return k, days, nil
	} else {
		return nil, 0, badField("days", fmt.Sprintf("Between %d days and 20 years, or for ever.", k.Min))
	}
}

func (s *Server) keepDays(ctx context.Context, company int64) (map[string]int, error) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT kind,days FROM data_keep WHERE company_id=$1", company)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	var k string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { out[k] = n; return nil })
	return out, err
}

// keepSweep deletes what is older than the companies want to keep, and takes the names off orders whose years are over.
func (s *Server) keepSweep(ctx context.Context) {
	for _, x := range dataParts {
		if !x.Money {
			continue
		}
		rows, err := s.DB.Sys.Query(ctx, "SELECT company_id,array_agg(row_id) FROM erased_later WHERE part=$1 AND due_on<=current_date GROUP BY company_id", x.Key)
		if err != nil {
			slog.Error("names on old orders", "err", err)
			continue
		}
		by := map[int64][]int64{}
		var c int64
		var l []int64
		if _, err = pgx.ForEachRow(rows, []any{&c, &l}, func() error { by[c] = slices.Clone(l); return nil }); err != nil {
			slog.Error("names on old orders", "err", err)
		}
		for c, l := range by {
			p := &person{Company: c, Rows: l}
			if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
				for _, q := range x.Erase {
					if _, err := p.exec(ctx, tx, q); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(ctx, "DELETE FROM record_feed WHERE company_id=$1 AND at=now()", c); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, "DELETE FROM erased_later WHERE part=$1 AND row_id=ANY($2)", x.Key, l)
				return err
			}); err != nil {
				slog.Error("names on old orders", "company", c, "err", err)
			}
		}
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT company_id,kind,days FROM data_keep ORDER BY company_id,kind")
	if err != nil {
		slog.Error("how long data stays", "err", err)
		return
	}
	type rule struct {
		company int64
		kind    string
		days    int
	}
	l, _ := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x rule, err error) { err = r.Scan(&x.company, &x.kind, &x.days); return })
	for _, x := range l {
		k, _, err := keepOf(x.kind, x.days)
		if err != nil {
			continue
		}
		n, err := s.keepOne(ctx, x.company, k, x.days)
		if err != nil {
			slog.Error("how long data stays", "company", x.company, "kind", x.kind, "err", err)
		}
		if n > 0 {
			s.DB.Sys.Exec(ctx, "INSERT INTO data_swept(company_id,kind,day,n) VALUES($1,$2,current_date,$3) ON CONFLICT(company_id,kind,day) DO UPDATE SET n=data_swept.n+excluded.n", x.company, x.kind, n)
			s.DB.Sys.Exec(ctx, "INSERT INTO audit_logs(company_id,action,entity,detail) VALUES($1,'deleted by rule',$2,jsonb_build_object('count',$3::int,'days',$4::int))", x.company, x.kind, n, x.days)
		}
	}
}

func (s *Server) keepOne(ctx context.Context, company int64, k *keepRule, days int) (all int, err error) {
	for range 200 {
		var ids []int64
		var files []string
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, k.what+" ORDER BY t.id LIMIT 500", company, days)
			if err != nil {
				return err
			}
			if ids, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil || len(ids) == 0 {
				return err
			}
			var tokens []string
			if k.files != "" {
				if rows, err = tx.Query(ctx, k.files, ids); err != nil {
					return err
				}
				if tokens, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
					return err
				}
			}
			for _, q := range k.drop {
				if _, err = tx.Exec(ctx, q, ids); err != nil {
					return err
				}
			}
			// Nobody has to hear that old data is gone, and nothing of it may wait in a queue.
			if _, err = tx.Exec(ctx, "DELETE FROM record_feed WHERE company_id=$1 AND at=now()", company); err != nil || len(tokens) == 0 {
				return err
			}
			rows, err = tx.Query(ctx, "DELETE FROM media_files f WHERE f.company_id=$1 AND f.token=ANY($2) AND NOT f.library AND NOT EXISTS (SELECT 1 FROM faxes x WHERE f.id IN (x.file_id,x.picture_id)) AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.company_id=$1 AND m.media->>'file'=f.token) RETURNING f.token", company, tokens)
			if err != nil {
				return err
			}
			files, err = pgx.CollectRows(rows, pgx.RowTo[string])
			return err
		})
		if err != nil || len(ids) == 0 {
			return
		}
		for _, f := range files { // what stays behind is found by the hourly look at the folder
			os.Remove(s.mediaPath(f))
		}
		if all += len(ids); len(ids) < 500 {
			return
		}
	}
	return
}
