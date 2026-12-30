package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/jackc/pgx/v5"
)

// The page of one ticket for the team, the pages for the customer, and the API for other systems.

func (s *Server) ticketRoutes() {
	h := s.handle
	h("GET /api/tickets/{id}", "tickets.view", s.ticketPage)
	h("POST /api/tickets/{id}/reply", "tickets.edit", s.ticketReply)
	h("POST /api/tickets/{id}/merge", "tickets.edit", s.ticketMerge)
	h("POST /api/tickets/{id}/here", "tickets.view", s.ticketHere)
	h("POST /api/tickets/{id}/ai", "tickets.edit", s.ticketAI)
	h("POST /api/tickets/new", "tickets.edit", s.ticketOpen)
	h("POST /api/tickets/files", "tickets.edit", func(r *http.Request, id *Ident) (any, error) { return s.takeFile(r, id, false) })
	h("GET /api/tickets/counts", "tickets.view", func(r *http.Request, id *Ident) (out any, err error) {
		m := resources["tickets"].Marks
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out, err = db.One(r.Context(), tx, "SELECT count(*) AS open,count(*) FILTER (WHERE t.assignee_id=$1) AS mine,count(*) FILTER (WHERE t.assignee_id IS NULL AND t.status='open') AS nobody,count(*) FILTER (WHERE "+m["asked"]+") AS asked,count(*) FILTER (WHERE "+m["soon"]+") AS soon,count(*) FILTER (WHERE "+m["late"]+") AS late FROM tickets t WHERE t.merged_into IS NULL AND t.status<>'resolved'", id.User)
			return
		})
		return
	})
	h("GET /api/ticket-setup", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		t, err := s.ticketSetup(r.Context(), s.DB.Sys, id.Company)
		return M{"setup": t, "standard": M{"confirm_text": confirmText, "solved_text": solvedText, "remind_text": remindText, "rate_text": rateText}}, err
	})
	h("PUT /api/ticket-setup", "settings.edit", s.ticketSetupSet)
	h("POST /api/ticket-boxes/{id}/test", "settings.edit", s.boxTest)
	s.public("POST /hooks/mail/{token}", s.mailHook)
	s.supportPages()
	s.ticketV1()
}

func (s *Server) ticketByPath(r *http.Request, id *Ident) (t *ticket, err error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		t, err = getTicket(r.Context(), tx, "t.id=$1", n)
		if db.NotFound(err) {
			err = notFound()
		}
		return err
	})
	return
}

func (s *Server) ticketPage(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	out := M{"inbox": id.Can("inbox.reply"), "ai": id.Can("ai.use")}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if out["ticket"], err = db.One(ctx, tx, strings.Replace(resources["tickets"].selectSQL(), "SELECT t.id", `SELECT t.id,t.cc,t.code,t.call_id,t.merged_into,(SELECT `+strings.ReplaceAll(ticketRef, "t.", "z.")+` FROM tickets z WHERE z.id=t.merged_into) AS merged_ref,t.follows,(SELECT `+strings.ReplaceAll(ticketRef, "t.", "z.")+` FROM tickets z WHERE z.id=t.follows) AS follows_ref,
			t.first_need,t.first_at,t.first_due,t.next_due,t.solve_due,t.status_at,t.worked,t.reopened,t.rating_text,t.rated_at,(SELECT g.name FROM ticket_targets g WHERE g.id=t.target_id) AS target,(SELECT b.name FROM ticket_boxes b WHERE b.id=t.box_id) AS box,(SELECT u.name FROM users u WHERE u.id=t.made_by) AS made_by,
			(SELECT k.email FROM contacts k WHERE k.id=t.contact_id) AS contact_email,(SELECT k.name FROM contacts k WHERE k.id=t.contact_id) AS contact_name`, 1)+" WHERE t.id=$1", t.ID); err != nil {
			return
		}
		if out["items"], err = db.List(ctx, tx, `SELECT i.id,i.kind,i.via,i.user_id,coalesce((SELECT u.name FROM users u WHERE u.id=i.user_id),i.who) AS who,i.address,i.cc,i.body,i.quoted,i.files,i.data,i.at,e.status AS mail,e.error AS mail_error,CASE WHEN i.kind='out' AND i.via='email' THEN e.to_email END AS mail_to
			FROM ticket_items i LEFT JOIN LATERAL (SELECT status,error,to_email FROM emails e WHERE e.ticket_id=i.ticket_id AND e.kind='ticket' AND e.id=(i.data->>'email')::bigint) e ON true WHERE i.ticket_id=$1 ORDER BY i.at,i.id LIMIT 1000`, t.ID); err != nil {
			return
		}
		if out["call"], err = db.One(ctx, tx, "SELECT c.id,c.started_at,c.direction,c.result,c.talk_seconds,(SELECT u.name FROM users u WHERE u.id=c.agent_id) AS agent,$2 OR coalesce(c.agent_id=$3,false) AS may FROM tickets t JOIN calls c ON c.id=t.call_id WHERE t.id=$1", t.ID, id.Can("calls.view"), id.User); err != nil && !db.NotFound(err) {
			return
		}
		out["chat"] = []any{}
		if t.Conv != nil && id.Can("inbox.view") {
			if out["chat"], err = db.List(ctx, tx, `SELECT * FROM (SELECT m.id,m.direction,coalesce(nullif(m.body,''),m.heard) AS body,m.kind,m.media,m.status,m.error,m.created_at AS at,CASE WHEN m.direction='in' THEN coalesce(nullif(v.peer_name,''),v.peer_id) WHEN m.ai THEN 'AI' ELSE coalesce((SELECT u.name FROM users u WHERE u.id=m.user_id),'') END AS who
				FROM messages m JOIN conversations v ON v.id=m.conversation_id WHERE m.conversation_id=$1 AND m.direction IN ('in','out') AND m.created_at>$2::timestamptz-interval '1 day' ORDER BY m.id DESC LIMIT 200) x ORDER BY id`, *t.Conv, t.Created); err != nil {
				return
			}
			if out["channel"], err = db.One(ctx, tx, "SELECT a.channel,a.name FROM conversations v JOIN meta_accounts a ON a.id=v.account_id WHERE v.id=$1", *t.Conv); err != nil {
				return
			}
		}
		if out["others"], err = db.List(ctx, tx, "SELECT t.id,"+ticketRef+" AS ref,t.subject,t.status,t.created_at,t.assignee_id=$3 AS mine FROM tickets t WHERE t.id<>$1 AND t.merged_into IS NULL AND (t.contact_id=$2 OR t.email<>'' AND lower(t.email)=lower($4)) ORDER BY t.status='resolved',t.id DESC LIMIT 20", t.ID, t.Contact, id.User, t.Email); err != nil {
			return
		}
		out["texts"], err = db.List(ctx, tx, "SELECT id,name,body FROM email_texts WHERE user_id IS NULL OR user_id=$1 ORDER BY name", id.User)
		return
	})
	if err != nil {
		return nil, err
	}
	set, err := s.ticketSetup(ctx, s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	_, _, _, err = s.ticketFrom(ctx, t)
	if out["mail"] = err == nil; err != nil && !errors.Is(err, errNoMail) {
		return nil, err
	}
	if err = s.tenant(r, id, func(tx pgx.Tx) (err error) { out["time"], err = s.timeOf(ctx, tx, id, t.ID, set); return }); err != nil {
		return nil, err
	}
	out["after"], out["page"] = set.After, s.ticketView(t)
	return out, nil
}

type ticketAnswer struct {
	Text   string   `json:"text"`
	Note   bool     `json:"note"`
	Via    string   `json:"via"` // email or chat
	To     string   `json:"to"`
	CC     []string `json:"cc"`
	Files  []int64  `json:"files"`
	Status string   `json:"status"`
}

func (s *Server) ticketReply(r *http.Request, id *Ident) (any, error) {
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	var in ticketAnswer
	if err = body(r, &in); err != nil {
		return nil, err
	}
	return nil, s.ticketAnswer(r.Context(), t, id, &in)
}

func (s *Server) ticketAnswer(ctx context.Context, t *ticket, id *Ident, in *ticketAnswer) error {
	if t.Merged != nil {
		return conflict("This ticket was joined with another one. Answer there.")
	}
	in.Text = strings.TrimSpace(in.Text)
	if len(in.Text) > 100000 {
		return badField("text", "This text is too long.")
	}
	if in.Status != "" && !slices.Contains([]string{"open", "waiting", "hold", "resolved"}, in.Status) {
		return badField("status", "This status does not exist.")
	}
	if len(in.Files) > 10 {
		return badField("files", "At most 10 files.")
	}
	var files []mediaFile
	size := int64(0)
	for _, n := range in.Files {
		f, err := s.fileOf(ctx, t.Company, n)
		if err != nil {
			return badField("files", "One of the files does not exist anymore.")
		}
		size += f.Size
		files = append(files, *f)
	}
	if in.Text == "" && len(files) == 0 {
		return badField("text", "Write something first.")
	}
	it := ticketItem{Kind: "out", Via: "person", User: id.User, Who: id.Name, Body: in.Text, Files: files, Data: M{}}
	set, err := s.ticketSetup(ctx, s.DB.Sys, t.Company)
	if err != nil {
		return err
	}
	if in.Note {
		it.Kind = "note"
	} else {
		in.Status = first(in.Status, set.After)
		if in.Text == "" && in.Via != "chat" {
			return badField("text", "Write some words for the customer.")
		}
	}
	switch {
	case in.Note:
	case in.Via == "chat":
		if t.Conv == nil {
			return badField("via", "This ticket has no chat.")
		}
		if !id.Can("inbox.reply") {
			return forbidden()
		}
		if len([]rune(in.Text)) > 4000 || len(files) > 1 {
			return badField("text", "A chat message has at most 4000 characters and one file.")
		}
		c, err := s.convByID(ctx, *t.Conv)
		if err != nil {
			return err
		}
		a, err := s.account(ctx, "a.id=$1", c.account)
		if err != nil {
			return conflict("This account no longer exists.")
		}
		x := content{Text: in.Text}
		if len(files) > 0 {
			x.File = &files[0]
		}
		if err = s.post(ctx, a, c, x, "", null(id.User)); err != nil {
			return metaErr(err)
		}
	default:
		if in.To != "" {
			if in.To, err = mail.Address(in.To); err != nil {
				return badField("to", "Enter a full email address.")
			}
			t.Email = in.To
		}
		if t.Email == "" {
			t.Email = s.contactMail(ctx, t.Contact)
		}
		if t.Email == "" {
			return badField("to", "Enter the email address of the customer.")
		}
		if len(in.CC) > 20 {
			return badField("cc", "At most 20 people in copy.")
		}
		it.CC = []string{}
		for _, c := range in.CC {
			if c = strings.TrimSpace(c); c == "" {
				continue
			}
			a, err := mail.Address(c)
			if err != nil {
				return badField("cc", c+" is not an email address.")
			}
			it.CC = append(it.CC, strings.ToLower(a))
		}
		if size > 15<<20 {
			return badField("files", "The files are too large for an email. Together they may have 15 MB.")
		}
		text := in.Text
		if sign := ""; id.User != 0 && set.Sender == "person" {
			if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(prefs->>'signature','') FROM users WHERE id=$1", id.User).Scan(&sign); strings.TrimSpace(sign) != "" && !strings.Contains(text, strings.TrimSpace(sign)) {
				text += "\n\n" + strings.TrimSpace(sign)
			}
		}
		if in.Status == "resolved" && set.Rate {
			text += "\n\n" + first(set.RateTxt, rateText) + "\n" + s.ticketView(t)
		}
		it.Via = "email"
		if it.Message, err = s.ticketSend(ctx, t, set, id, text, it.CC, files); err != nil {
			return err
		}
		var n int64
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM emails WHERE message_id=$1 AND ticket_id=$2", it.Message, t.ID).Scan(&n) == nil {
			it.Data["email"] = n
		}
	}
	err = s.DB.Tenant(ctx, t.Company, func(tx pgx.Tx) error {
		if in.Via != "chat" || in.Note { // the chat itself keeps its messages
			if err := s.ticketWrite(ctx, tx, t.Company, t.ID, &it, nil); err != nil {
				return err
			}
		}
		if len(in.Files) > 0 {
			if _, err := tx.Exec(ctx, "UPDATE media_files SET ticket_id=$2 WHERE id=ANY($1) AND ticket_id IS NULL AND NOT library", in.Files, t.ID); err != nil {
				return err
			}
		}
		if it.Via == "email" {
			if _, err := tx.Exec(ctx, "UPDATE tickets SET email=$2,cc=$3 WHERE id=$1", t.ID, t.Email, it.CC); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('app.user_id',$1,true)", itoa(id.User)); err != nil {
			return err
		}
		if in.Status == "" || in.Status == t.Status {
			return nil
		}
		if in.Status == "resolved" {
			if err := s.needTime(ctx, tx, t.ID); err != nil {
				return err
			}
		}
		if in.Status == "resolved" && !in.Note { // the answer already says it
			if _, err := tx.Exec(ctx, "UPDATE tickets SET told=told||jsonb_build_object('solved:'||floor(extract(epoch FROM now()))::bigint,true) WHERE id=$1", t.ID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, "UPDATE tickets SET status=$2 WHERE id=$1", t.ID, in.Status)
		return err
	})
	if err != nil {
		return err
	}
	if t.Assignee == nil && id.User != 0 && !in.Note { // whoever answers first keeps it
		s.DB.Tenant(ctx, t.Company, func(tx pgx.Tx) error {
			tx.Exec(ctx, "SELECT set_config('app.user_id',$1,true),set_config('app.ticket_why','answered',true)", itoa(id.User))
			_, err := tx.Exec(ctx, "UPDATE tickets SET assignee_id=$2 WHERE id=$1 AND assignee_id IS NULL", t.ID, id.User)
			return err
		})
	}
	s.wakeTickets()
	s.ticketShow(t.Company, t.ID, id.User)
	if t.Assignee != nil && in.Note && *t.Assignee != id.User {
		s.ticketTell(ctx, t, *t.Assignee, id.Name+" wrote a note in "+t.ref()+" "+t.Subject)
	}
	if !in.Note {
		e := t.event()
		e["status"], e["text"], e["by"] = in.Status, cutRunes(in.Text, 5000), id.Name
		s.Emit(t.Company, "ticket.answered", e)
		if in.Status == "resolved" && t.Status != "resolved" {
			s.Emit(t.Company, "ticket.resolved", e)
		}
	}
	return nil
}

// ticketOpen is a ticket that a person writes, and that may greet the customer with an email.
type originKey struct{}

// ticketOrigin checks that the person may see the chat or call which a ticket comes from, and finds its customer.
func (s *Server) ticketOrigin(r *http.Request, id *Ident, contact *int64, conv, call int64) error {
	return s.tenant(r, id, func(tx pgx.Tx) error {
		var k *int64
		if conv != 0 {
			if !id.Can("inbox.view") {
				return forbidden()
			}
			if err := tx.QueryRow(r.Context(), "SELECT contact_id FROM conversations WHERE id=$1", conv).Scan(&k); err != nil {
				return badField("conversation_id", "This chat does not exist.")
			}
		}
		if call != 0 {
			var agent *int64
			if err := tx.QueryRow(r.Context(), "SELECT contact_id,agent_id FROM calls WHERE id=$1", call).Scan(&k, &agent); err != nil {
				return badField("call_id", "This call does not exist.")
			}
			if !id.Can("calls.view") && deref(agent) != id.User {
				return forbidden()
			}
		}
		if *contact == 0 {
			*contact = deref(k)
		}
		return nil
	})
}

func (s *Server) ticketOpen(r *http.Request, id *Ident) (any, error) {
	var in struct {
		ticketAnswer
		Subject  string         `json:"subject"`
		Contact  int64          `json:"contact_id"`
		Kind     *int64         `json:"kind_id"`
		Team     *int64         `json:"team_id"`
		Person   *int64         `json:"assignee_id"`
		Priority string         `json:"priority"`
		Tags     []any          `json:"tags"`
		Custom   map[string]any `json:"custom"`
		Send     bool           `json:"send"` // the first text goes to the customer
		Conv     int64          `json:"conversation_id"`
		Call     int64          `json:"call_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Send && in.Text == "" {
		return nil, badField("text", "Write some words for the customer.")
	}
	vals := map[string]any{"subject": in.Subject, "priority": first(in.Priority, "normal"), "email": in.To}
	if !in.Send {
		vals["body"] = in.Text
	}
	if in.Conv != 0 || in.Call != 0 {
		if err := s.ticketOrigin(r, id, &in.Contact, in.Conv, in.Call); err != nil {
			return nil, err
		}
		r = r.WithContext(context.WithValue(r.Context(), originKey{}, [2]int64{in.Conv, in.Call}))
	}
	if in.Contact != 0 {
		vals["contact_id"] = float64(in.Contact)
	}
	for k, v := range map[string]*int64{"kind_id": in.Kind, "team_id": in.Team, "assignee_id": in.Person} {
		if v != nil && *v != 0 {
			vals[k] = float64(*v)
		}
	}
	if in.Tags != nil {
		vals["tags"] = in.Tags
	}
	if in.Custom != nil {
		vals["custom"] = in.Custom
	}
	if in.Send && in.To == "" && s.contactMail(r.Context(), &in.Contact) == "" {
		return nil, badField("to", "Enter the email address of the customer.")
	}
	out, err := s.saveRow(r, id, resources["tickets"], 0, vals)
	if err != nil {
		return nil, err
	}
	n := rowID(out)
	if in.Send {
		t, err := getTicket(r.Context(), s.DB.Sys, "t.id=$1 AND t.company_id=$2", n, id.Company)
		if err != nil {
			return nil, err
		}
		if err = s.ticketAnswer(r.Context(), t, id, &in.ticketAnswer); err != nil {
			s.DB.Sys.Exec(r.Context(), "DELETE FROM tickets WHERE id=$1 AND company_id=$2", n, id.Company) // nothing was sent, so nothing was opened
			return nil, err
		}
	} else if len(in.Files) > 0 && in.Text != "" {
		t, err := getTicket(r.Context(), s.DB.Sys, "t.id=$1 AND t.company_id=$2", n, id.Company)
		if err == nil {
			in.Note, in.ticketAnswer.Status = true, ""
			err = s.ticketAnswer(r.Context(), t, id, &in.ticketAnswer)
		}
		if err != nil {
			return nil, err
		}
	}
	return M{"id": n}, nil
}

// ticketMerge moves everything of this ticket into another one.
func (s *Server) ticketMerge(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Into int64 }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if t.Merged != nil {
		return nil, conflict("This ticket was already joined with another one.")
	}
	if in.Into == t.ID || in.Into == 0 {
		return nil, badField("into", "Choose another ticket.")
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		x, err := getTicket(ctx, tx, "t.id=$1 AND t.merged_into IS NULL FOR UPDATE OF t", in.Into)
		if db.NotFound(err) {
			return badField("into", "This ticket does not exist anymore, or it was joined itself.")
		} else if err != nil {
			return err
		}
		if t.Body != "" { // the words it began with
			if _, err = tx.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,user_id,body,at) SELECT company_id,$2,'note',made_by,body,created_at FROM tickets WHERE id=$1 AND NOT EXISTS (SELECT 1 FROM ticket_items WHERE ticket_id=$1 AND kind='in')", t.ID, x.ID); err != nil {
				return err
			}
		}
		for _, q := range []string{
			"UPDATE ticket_items SET ticket_id=$2 WHERE ticket_id=$1",
			"UPDATE media_files SET ticket_id=$2 WHERE ticket_id=$1",
			"UPDATE ticket_times SET ticket_id=$2 WHERE ticket_id=$1",
			"UPDATE tickets SET merged_into=$2 WHERE merged_into=$1",
			"SELECT set_config('app.user_id','" + itoa(id.User) + "',true),set_config('app.ticket_quiet','1',true) WHERE $1::bigint<>$2::bigint",
			"UPDATE tickets SET merged_into=$2,status='resolved',dirty=true WHERE id=$1",
			`UPDATE tickets x SET dirty=true,unread=x.unread OR t.unread,last_at=greatest(x.last_at,t.last_at),asked_at=least(x.asked_at,t.asked_at),conversation_id=coalesce(x.conversation_id,t.conversation_id),contact_id=coalesce(x.contact_id,t.contact_id),email=coalesce(nullif(x.email,''),t.email),
				cc=ARRAY(SELECT DISTINCT lower(c) FROM unnest(x.cc||t.cc||t.email) c WHERE c<>'' AND lower(c)<>lower(coalesce(nullif(x.email,''),t.email))),tags=ARRAY(SELECT DISTINCT g FROM unnest(x.tags||t.tags) g) FROM tickets t WHERE t.id=$1 AND x.id=$2`,
		} {
			if _, err = tx.Exec(ctx, q, t.ID, x.ID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,user_id,data) VALUES($1,$2,'event',nullif($3,0),jsonb_build_object('merged',$4::text))", id.Company, x.ID, id.User, t.ref()+" "+t.Subject)
		if err == nil {
			_, err = tx.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,user_id,data) VALUES($1,$2,'event',nullif($3,0),jsonb_build_object('into',$4::text))", id.Company, t.ID, id.User, x.ref()+" "+x.Subject)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.DB.Sys.Exec(ctx, "UPDATE emails SET ticket_id=$2 WHERE ticket_id=$1", t.ID, in.Into)
	s.audit(r, id, "joined", "tickets", t.ID, M{"into": in.Into})
	s.wakeTickets()
	s.ticketShow(id.Company, in.Into, id.User)
	return M{"id": in.Into}, nil
}

// ticketHere tells the others who looks at a ticket or writes an answer.
func (s *Server) ticketHere(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Writing bool `json:"writing"`
		Left    bool `json:"left"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var ok bool
		if tx.QueryRow(r.Context(), "SELECT true FROM tickets WHERE id=$1", n).Scan(&ok); !ok {
			return notFound()
		}
		if in.Left || !id.Can("tickets.edit") {
			return nil
		}
		t, err := tx.Exec(r.Context(), "UPDATE tickets SET unread=false WHERE id=$1 AND unread AND (assignee_id IS NULL OR assignee_id=$2)", n, id.User)
		if err == nil && t.RowsAffected() > 0 {
			s.changed("tickets", id.Company)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.Hub.ToPerm(id.Company, "tickets.view", "ticket_here", M{"id": n, "user": id.User, "name": id.Name, "writing": in.Writing, "left": in.Left})
	return nil, nil
}

// ── help of the AI ──

func (s *Server) ticketAI(r *http.Request, id *Ident) (any, error) {
	if !id.Can("ai.use") {
		return nil, forbidden()
	}
	ctx := r.Context()
	t, err := s.ticketByPath(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Do, Text string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(ctx, `SELECT kind,who,body FROM (SELECT i.at,i.kind,coalesce((SELECT u.name FROM users u WHERE u.id=i.user_id),nullif(i.who,''),i.address) AS who,i.body FROM ticket_items i WHERE i.ticket_id=$1 AND i.kind<>'event' AND i.body<>''
		UNION ALL SELECT m.created_at,m.direction,'',coalesce(nullif(m.body,''),m.heard) FROM messages m WHERE m.conversation_id=$2 AND m.direction IN ('in','out') AND m.created_at>$3::timestamptz-interval '1 day' ORDER BY 1 DESC LIMIT 60) x ORDER BY at`, t.ID, t.Conv, t.Created)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Ticket %s: %s\nStatus: %s\n", t.ref(), t.Subject, t.Status)
	var kind, who, text string
	said := false
	if _, err = pgx.ForEachRow(rows, []any{&kind, &who, &text}, func() error {
		said = true
		fmt.Fprintf(&b, "\n[%s%s]\n%s\n", map[string]string{"in": "Customer", "out": "Our team", "note": "Internal note, not known to the customer"}[kind], map[bool]string{true: " " + who, false: ""}[who != ""], cutRunes(text, 6000))
		return nil
	}); err != nil {
		return nil, err
	}
	if !said {
		fmt.Fprintf(&b, "\n[Written down by our team]\n%s\n", t.Body)
	}
	j := aiJob{company: id.Company, user: id.User, purpose: in.Do}
	req := ai.Request{Effort: "low"}
	switch in.Do {
	case "summary":
		req.System = "You summarise support tickets for colleagues who take over. Write in English: what the customer wants, what was done or promised, and what is still open. At most five short lines, each beginning with •. Use only the ticket."
	case "draft":
		l, err := s.agents(ctx, "a.company_id=$1 AND a.kind='chat' ORDER BY a.enabled DESC,a.id LIMIT 1", id.Company)
		if err != nil {
			return nil, err
		}
		g := &agent{Company: id.Company, Name: "Assistant", Tone: "friendly", Zone: "UTC"}
		if len(l) > 0 {
			g = &l[0]
			j.agent = g.ID
		}
		req.System = "You write the next email of the support team of " + s.companyName(ctx, t.Company) + " to a customer. A colleague checks it and sends it in their own name. Write only the text of the email, without a subject and without a signature, in the language of the customer. Search the knowledge base before you state facts about the company. Do not promise what neither the knowledge base nor a colleague says. If facts are missing, leave a gap in [square brackets]. Internal notes help you, but never quote them."
		w := &agentWork{s: s, g: g, dry: true}
		for _, x := range w.tools(ctx) {
			if x.Name == "search_knowledge" {
				req.Tools = append(req.Tools, x)
			}
		}
		if in.Text = strings.TrimSpace(in.Text); in.Text != "" {
			fmt.Fprintf(&b, "\n[What the colleague wants to say]\n%s\n", cutRunes(in.Text, 6000))
		}
	default:
		return nil, badField("do", "Choose draft or summary.")
	}
	req.Turns = []ai.Turn{{User: true, Parts: []ai.Part{{Text: b.String()}}}}
	res, err := s.aiRun(ctx, j, req)
	if err != nil {
		return nil, aiErr(err)
	}
	return M{"text": strings.TrimSpace(res.Text)}, nil
}

// ── pages for customers ──

//go:embed ticket.html
var ticketHTML string
var ticketTmpl = template.Must(template.New("ticket").Funcs(template.FuncMap{"seq": func(a, b int) (l []int) {
	for i := a; i <= b; i++ {
		l = append(l, i)
	}
	return
}}).Parse(ticketHTML))

func (s *Server) ticketHTML(w http.ResponseWriter, d M, code int) error {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; script-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'")
	if d["T"] != nil {
		h.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(code)
	return ticketTmpl.Execute(w, d)
}

// formFiles reads the files of a public form.
func formFiles(r *http.Request) (out []mail.File, err error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	for _, h := range r.MultipartForm.File["files"] {
		if h.Size == 0 {
			continue
		}
		if len(out) == 5 {
			return nil, errors.New("Send at most 5 files.")
		}
		if badFile.MatchString(h.Filename) {
			return nil, errors.New("This kind of file is not allowed: " + h.Filename)
		}
		f, err := h.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, mail.File{Name: h.Filename, Mime: strings.SplitN(h.Header.Get("Content-Type"), ";", 2)[0], Data: b})
	}
	return
}

func (s *Server) supportPages() {
	gone := func(w http.ResponseWriter) error { http.Error(w, "This page does not exist.", 404); return nil }
	form := func(w http.ResponseWriter, r *http.Request) error {
		r.Body = http.MaxBytesReader(w, r.Body, 21<<20)
		if err := r.ParseMultipartForm(4 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			return errors.New("The files are too large. Together they may have 20 MB.")
		}
		return nil
	}
	const live = "(SELECT status IN ('active','trial') AND 'crm'=ANY(modules) FROM companies c WHERE c.id=company_id)"
	support := func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		if !s.limits.ok("support:"+s.ip(r), 90, time.Minute) {
			return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
		}
		var co int64
		var name string
		if s.DB.Sys.QueryRow(ctx, "SELECT company_id,(SELECT name FROM companies c WHERE c.id=company_id) FROM ticket_setup WHERE page_code=$1 AND page AND "+live, r.PathValue("code")).Scan(&co, &name) != nil {
			return gone(w)
		}
		set, err := s.ticketSetup(ctx, s.DB.Sys, co)
		if err != nil {
			return err
		}
		type kind struct {
			ID   int64
			Name string
		}
		rows, err := s.DB.Sys.Query(ctx, "SELECT id,name FROM ticket_kinds WHERE company_id=$1 AND public AND enabled ORDER BY position,name", co)
		if err != nil {
			return err
		}
		kinds, err := pgx.CollectRows(rows, pgx.RowToStructByPos[kind])
		if err != nil {
			return err
		}
		v := map[string]string{}
		look := s.brand(ctx, co)
		d := M{"S": set, "Look": look.page(), "Company": first(look.Customer, name), "Kinds": kinds, "V": v}
		my, me := s.acctOf(r, co)
		if d["My"] = my; me == nil {
			d["Account"] = s.portalLink(ctx, co)
		}
		help, err := s.helpOf(ctx, co)
		if err != nil {
			return err
		}
		if help.Enabled { // answers while somebody writes
			d["Find"], d["Help"], d["Words"] = s.helpPath(help, hostOf(r))+"/find", s.helpAt(help), helpWords["en"]
		}
		if r.Method != http.MethodPost {
			if r.URL.Query().Get("help") != "" && !robotAgent.MatchString(r.UserAgent()) {
				s.helpWay(ctx, co, "asked")
			}
			v["email"], v["name"] = cutRunes(r.URL.Query().Get("email"), 200), cutRunes(r.URL.Query().Get("name"), 150)
			if me != nil {
				me.fill(v)
			}
			return s.ticketHTML(w, d, 200)
		}
		again := func(msg string) error { d["Bad"] = msg; return s.ticketHTML(w, d, 400) }
		if err = form(w, r); err != nil {
			return again(err.Error())
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		for _, k := range []string{"name", "email", "phone", "kind", "subject", "text", "_website"} {
			v[k] = strings.TrimSpace(r.FormValue(k))
		}
		if v["_website"] != "" { // a hidden field that only robots fill in
			d["Sent"] = true
			return s.ticketHTML(w, d, 200)
		}
		if !s.limits.ok("support-try:"+s.ip(r), 60, 10*time.Minute) {
			return again("Too many tries from here. Try again in some minutes.")
		}
		if v["name"] == "" {
			return again("Enter your name.")
		}
		if v["email"], err = mail.Address(v["email"]); err != nil {
			v["email"] = r.FormValue("email")
			return again("Enter a full email address. We answer there.")
		}
		phone := NormPhone(v["phone"], s.countryOf(ctx, co))
		if v["phone"] != "" && !numberOK.MatchString(phone) {
			return again("Check your phone number, or leave it empty.")
		}
		if v["subject"] == "" || v["text"] == "" {
			return again("Tell us what it is about, and what happened.")
		}
		if len(v["text"]) > 50000 {
			return again("This text is too long.")
		}
		k := atoi(v["kind"])
		if !slices.ContainsFunc(kinds, func(x kind) bool { return x.ID == k }) {
			if k = 0; len(kinds) > 0 {
				return again("Choose what it is about.")
			}
		}
		var files []mail.File
		if set.Files {
			if files, err = formFiles(r); err != nil {
				return again(err.Error())
			}
		}
		if !s.limits.ok("support-new:"+s.ip(r), 10, 10*time.Minute) || !s.limits.ok("support-page:"+itoa(co), 200, time.Hour) {
			return again("Too many messages from here. Try again in some minutes.")
		}
		contact, _, err := s.lead(ctx, co, "email", leadIn{Name: cutRunes(v["name"], 150), Email: v["email"], Phone: v["phone"]})
		var e *Err
		if errors.As(err, &e) {
			return again(e.Message)
		} else if err != nil {
			return err
		}
		t, err := s.ticketMake(ctx, newTicket{Company: co, Source: "page", Contact: contact, Kind: k, Subject: v["subject"], Email: v["email"]}, ticketItem{Kind: "in", Via: "page", Who: cutRunes(v["name"], 150), Address: v["email"], Body: v["text"]}, files)
		if err != nil {
			return err
		}
		if help.Enabled {
			s.helpWay(ctx, co, "wrote")
		}
		http.Redirect(w, r, "/ticket/"+t.Code+"?new=1", http.StatusSeeOther)
		return nil
	}
	s.public("GET /support/{code}", support)
	s.public("POST /support/{code}", support)

	page := func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		if !s.limits.ok("ticket:"+s.ip(r), 90, time.Minute) {
			return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
		}
		t, err := getTicket(ctx, s.DB.Sys, "t.code=$1 AND (SELECT c.status IN ('active','trial') AND 'crm'=ANY(c.modules) FROM companies c WHERE c.id=t.company_id)", r.PathValue("code"))
		if err != nil {
			return gone(w)
		}
		if t.Merged != nil { // on to the other ticket, if it is of the same customer
			if x, err := getTicket(ctx, s.DB.Sys, "t.id=$1", *t.Merged); err == nil && strings.EqualFold(x.Email, t.Email) && x.Email != "" {
				http.Redirect(w, r, "/ticket/"+x.Code, http.StatusSeeOther)
				return nil
			}
		}
		set, err := s.ticketSetup(ctx, s.DB.Sys, t.Company)
		if err != nil {
			return err
		}
		open := t.Merged == nil && (t.Status != "resolved" || t.Resolved == nil || time.Since(*t.Resolved) < time.Duration(set.Reopen)*24*time.Hour)
		look := s.brand(ctx, t.Company)
		d := M{"S": set, "Look": look.page(), "Company": first(look.Customer, s.companyName(ctx, t.Company)), "T": t, "Ref": t.ref(), "Open": open, "New": r.URL.Query().Get("new") != "", "Thanks": r.URL.Query().Get("thanks") != "", "Rate": t.Status == "resolved" && set.Rate && t.Rating == nil && t.Merged == nil, "V": map[string]string{}}
		d["My"], _ = s.acctOf(r, t.Company)
		if r.Method == http.MethodPost {
			err := form(w, r)
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			text := strings.TrimSpace(r.FormValue("text"))
			d["V"] = map[string]string{"text": text}
			if err == nil && !s.limits.ok("ticket-write:"+t.Code, 20, 10*time.Minute) {
				err = errors.New("Too many messages. Try again in some minutes.")
			}
			if err != nil {
				d["Bad"] = err.Error()
			} else if n := int(atoi(r.FormValue("rating"))); d["Rate"] == true && r.FormValue("rating") != "" {
				if n < 1 || n > 5 || len(text) > 5000 {
					d["Bad"] = "Choose 1 to 5."
				} else {
					if err = s.ticketRated(ctx, t, n, text); err != nil {
						return err
					}
					http.Redirect(w, r, "/ticket/"+t.Code+"?thanks=1", http.StatusSeeOther)
					return nil
				}
			} else if !open {
				d["Bad"] = "This request is closed."
			} else if files, err := formFiles(r); err != nil {
				d["Bad"] = err.Error()
			} else if text == "" && len(files) == 0 || len(text) > 50000 {
				d["Bad"] = "Write your message."
			} else {
				if err = s.ticketAdd(ctx, t, ticketItem{Kind: "in", Via: "page", Who: first(t.ContactName, t.Email), Address: t.Email, Body: text}, files); err != nil {
					return err
				}
				http.Redirect(w, r, "/ticket/"+t.Code+"?new=1", http.StatusSeeOther)
				return nil
			}
		}
		rows, err := s.DB.Sys.Query(ctx, "SELECT i.kind,CASE WHEN i.kind='in' THEN i.who ELSE coalesce((SELECT u.name FROM users u WHERE u.id=i.user_id),i.who) END,i.body,i.files,i.at FROM ticket_items i WHERE i.ticket_id=$1 AND i.kind IN ('in','out') ORDER BY i.at,i.id LIMIT 500", t.ID)
		if err != nil {
			return err
		}
		type entry struct {
			Kind, Who, Body string
			Files           []mediaFile
			At              time.Time
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
		if err != nil {
			return err
		}
		loc, items := hours.Zone(s.zone(ctx, t.Company)), []M{}
		for _, x := range list {
			if x.Kind == "out" && set.Sender == "company" {
				x.Who = s.companyName(ctx, t.Company)
			}
			items = append(items, M{"Us": x.Kind == "out", "Who": x.Who, "Body": x.Body, "Files": x.Files, "At": x.At.In(loc).Format("2 January 2006, 15:04")})
		}
		d["Items"] = items
		d["Status"] = map[string]string{"open": "We are working on it", "hold": "We are working on it", "waiting": "We wait for your answer", "resolved": "Solved"}[t.Status]
		return s.ticketHTML(w, d, map[bool]int{true: 400, false: 200}[d["Bad"] != nil])
	}
	s.public("GET /ticket/{code}", page)
	s.public("POST /ticket/{code}", page)
}

func (s *Server) ticketRated(ctx context.Context, t *ticket, n int, text string) error {
	tag, err := s.DB.Sys.Exec(ctx, "UPDATE tickets SET rating=$2,rating_text=$3,rated_at=now() WHERE id=$1 AND rating IS NULL", t.ID, n, text)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	s.DB.Sys.Exec(ctx, "INSERT INTO ticket_items(company_id,ticket_id,kind,body,data) VALUES($1,$2,'event','',jsonb_build_object('rating',$3::int,'text',$4::text))", t.Company, t.ID, n, text)
	e := t.event()
	e["rating"], e["text"] = n, text
	s.Emit(t.Company, "ticket.rated", e)
	s.ticketShow(t.Company, t.ID, 0)
	if n <= 2 { // somebody is not happy
		to := []int64{}
		var lead *int64
		if s.DB.Sys.QueryRow(ctx, "SELECT lead_id FROM ticket_teams WHERE id=$1", t.Team).Scan(&lead); lead != nil {
			to = append(to, *lead)
		}
		if t.Assignee != nil && (lead == nil || *lead != *t.Assignee) {
			to = append(to, *t.Assignee)
		}
		for _, u := range to {
			s.ticketTell(ctx, t, u, fmt.Sprintf("Bad rating (%d of 5) for %s %s", n, t.ref(), t.Subject))
		}
	}
	return nil
}

// ── for other systems ──

const v1Ticket = "SELECT t.id," + ticketRef + " AS number,t.subject,t.body AS text,t.status,t.priority,(SELECT k.name FROM ticket_kinds k WHERE k.id=t.kind_id) AS category,(SELECT m.name FROM ticket_teams m WHERE m.id=t.team_id) AS team,(SELECT u.email FROM users u WHERE u.id=t.assignee_id) AS assignee_email,t.contact_id,t.email,t.tags,t.source," + ticketDue + " AS due_at,cardinality(t.late)>0 AS late,t.rating,t.custom,t.created_at,t.last_at,t.resolved_at FROM tickets t WHERE t.merged_into IS NULL"

func (s *Server) ticketV1() {
	one := func(r *http.Request, k *apiKey, n int64) (any, error) {
		out, err := s.v1One(r, k, "ticket", v1Ticket+" AND t.id=$1", n)
		if err != nil {
			return nil, err
		}
		m := out.(M)
		items, err := s.v1List(r, k, "messages", "SELECT i.id,CASE i.kind WHEN 'in' THEN 'customer' WHEN 'out' THEN 'team' ELSE 'note' END AS written_by,coalesce((SELECT u.name FROM users u WHERE u.id=i.user_id),nullif(i.who,''),i.address) AS name,i.body AS text,(SELECT coalesce(json_agg(json_build_object('name',f->>'name','type',f->>'mime','url',$2||(f->>'token'))),'[]') FROM jsonb_array_elements(i.files) f) AS files,i.at FROM ticket_items i WHERE i.ticket_id=$1 AND i.kind<>'event' ORDER BY i.id LIMIT 500", n, s.Cfg.PublicURL+"/m/")
		m["messages"] = items["messages"]
		return m, err
	}
	s.v1("GET /v1/tickets", "tickets", func(r *http.Request, k *apiKey) (any, error) {
		n, q := max(1, qInt(r, "limit", 50, 200)), r.URL.Query()
		out, err := s.v1List(r, k, "tickets", v1Ticket+" AND t.id>$1 AND ($2='' OR t.status=$2) AND ($3='' OR lower(t.email)=lower($3)) AND ($4=0 OR t.contact_id=$4) ORDER BY t.id LIMIT "+itoa(n), qInt(r, "after", 0, 1<<62), q.Get("status"), q.Get("email"), qInt(r, "contact_id", 0, 1<<62))
		if err == nil {
			out["next"] = nextOf(out["tickets"].(json.RawMessage), n, "id")
		}
		return out, err
	})
	s.v1("GET /v1/tickets/{id}", "tickets", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return one(r, k, n)
	})
	s.v1("POST /v1/tickets", "tickets", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			Subject, Text, Name, Email, Phone, Category, Priority string
			Tags                                                  []string
			Custom                                                map[string]any
		}
		ctx := r.Context()
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Subject) == "" && strings.TrimSpace(in.Text) == "" {
			return nil, badField("subject", "Send a subject or a text.")
		}
		if in.Priority != "" && !slices.Contains(priorities, in.Priority) {
			return nil, badField("priority", "Use low, normal, high or urgent.")
		}
		n := newTicket{Company: k.Company, Source: "api", Subject: in.Subject, Priority: in.Priority, Tags: in.Tags}
		if in.Email != "" {
			a, err := mail.Address(in.Email)
			if err != nil {
				return nil, badField("email", "Send a full email address.")
			}
			n.Email = a
		}
		if in.Category != "" && s.DB.Sys.QueryRow(ctx, "SELECT id FROM ticket_kinds WHERE company_id=$1 AND lower(name)=lower($2)", k.Company, in.Category).Scan(&n.Kind) != nil {
			return nil, badField("category", "This category does not exist.")
		}
		if in.Email != "" || in.Phone != "" {
			var err error
			if n.Contact, _, err = s.lead(ctx, k.Company, "api", leadIn{Name: in.Name, Email: n.Email, Phone: in.Phone}); err != nil {
				return nil, err
			}
		}
		t, err := s.ticketMake(ctx, n, ticketItem{Kind: "in", Via: "api", Who: cutRunes(first(in.Name, n.Email, in.Phone), 150), Address: n.Email, Body: cutBytes(strings.TrimSpace(first(in.Text, in.Subject)), 200000)}, nil)
		if err != nil {
			return nil, err
		}
		if len(in.Custom) > 0 {
			own, err := s.customFields(ctx, s.DB.Sys, k.Company)
			if err != nil {
				return nil, err
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE tickets SET custom=$2 WHERE id=$1", t.ID, importCustom(own, "tickets", in.Custom)); err != nil {
				return nil, err
			}
		}
		s.changed("tickets", k.Company)
		return one(r, k, t.ID)
	})
	s.v1("PATCH /v1/tickets/{id}", "tickets", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		in := struct{ Status, Priority, Category, Assignee, Subject *string }{}
		var raw struct {
			Status   *string `json:"status"`
			Priority *string `json:"priority"`
			Category *string `json:"category"`
			Assignee *string `json:"assignee_email"`
			Subject  *string `json:"subject"`
		}
		if err = body(r, &raw); err != nil {
			return nil, err
		}
		in.Status, in.Priority, in.Category, in.Assignee, in.Subject = raw.Status, raw.Priority, raw.Category, raw.Assignee, raw.Subject
		vals := map[string]any{}
		for key, v := range map[string]*string{"status": in.Status, "priority": in.Priority, "subject": in.Subject} {
			if v != nil {
				vals[key] = *v
			}
		}
		for key, x := range map[string]struct {
			v       *string
			sql, no string
		}{"kind_id": {in.Category, "SELECT id FROM ticket_kinds WHERE company_id=$1 AND lower(name)=lower($2)", "This category does not exist."}, "assignee_id": {in.Assignee, "SELECT id FROM users WHERE company_id=$1 AND lower(email)=lower($2) AND status='active'", "There is no such person."}} {
			if x.v == nil {
				continue
			}
			if *x.v == "" {
				vals[key] = nil
				continue
			}
			var v int64
			if s.DB.Sys.QueryRow(r.Context(), x.sql, k.Company, *x.v).Scan(&v) != nil {
				return nil, badField(map[string]string{"kind_id": "category", "assignee_id": "assignee_email"}[key], x.no)
			}
			vals[key] = float64(v)
		}
		if len(vals) == 0 {
			return nil, bad("Send at least one value to change.")
		}
		if _, err = s.saveRow(r, k.ident(), resources["tickets"], n, vals); err != nil {
			return nil, err
		}
		return one(r, k, n)
	})
	s.v1("POST /v1/tickets/{id}/messages", "tickets", func(r *http.Request, k *apiKey) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Text   string `json:"text"`
			By     string `json:"written_by"`
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if in.Text = strings.TrimSpace(in.Text); in.Text == "" {
			return nil, badField("text", "Send a text.")
		}
		t, err := getTicket(r.Context(), s.DB.Sys, "t.id=$1 AND t.company_id=$2 AND t.merged_into IS NULL", n, k.Company)
		if err != nil {
			return nil, notFound()
		}
		id := k.ident()
		id.Name = cutRunes(first(in.Name, k.Name), 150)
		switch first(in.By, "team") {
		case "customer":
			err = s.ticketAdd(r.Context(), t, ticketItem{Kind: "in", Via: "api", Who: cutRunes(first(in.Name, t.ContactName, t.Email), 150), Address: t.Email, Body: cutBytes(in.Text, 200000)}, nil)
		case "team", "note":
			err = s.ticketAnswer(r.Context(), t, id, &ticketAnswer{Text: in.Text, Note: in.By == "note", Status: in.Status, CC: t.Cc})
		default:
			err = badField("written_by", "Use team, customer or note.")
		}
		if err != nil {
			return nil, err
		}
		return one(r, k, n)
	})
}

func rowID(v any) int64 {
	var x struct{ ID int64 }
	b, _ := json.Marshal(v)
	json.Unmarshal(b, &x)
	return x.ID
}
