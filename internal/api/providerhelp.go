package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Help from the provider: a company writes to the platform, and both see the whole conversation.

const (
	helpPerm   = "provider.help"
	accessPerm = "provider.access"
	helpFile   = 20 << 20
)

// tellOne tells one person of a company something from the provider: in the panel, and by email when they are not there.
func (s *Server) tellOne(ctx context.Context, company, user int64, text, more, button, path string) {
	on := s.Hub.Online(user)
	s.Hub.ToUser(user, "notice", M{"text": text, "path": path})
	var to string
	if on || s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND company_id IS NOT DISTINCT FROM nullif($2::bigint,0) AND status='active'", user, company).Scan(&to) != nil {
		return
	}
	s.helpMail(ctx, company, to, user, text, more, button, path)
}

// helpMail writes to somebody of a company; 0 is the platform.
func (s *Server) helpMail(ctx context.Context, company int64, to string, user int64, text, more, button, path string) {
	if err := s.sellerMail(ctx, s.sellerOf(ctx, company), outMail{Kind: "help", To: to, User: user, Subject: cutRunes(text, 150), Text: strings.TrimSpace(text + "\n\n" + more), Button: button, Link: s.panelSite(ctx, company) + path}); err != nil && !errors.Is(err, errNoMail) {
		slog.Warn("email about help", "err", err)
	}
}

// tellPlatform tells the administrators of the platform about a company. With one person in mind, only that one.
func (s *Server) tellPlatform(ctx context.Context, one *int64, company int64, text, more, path string) {
	var name, box string
	if s.DB.Sys.QueryRow(ctx, "SELECT c.name,coalesce(nullif(p.email,''),(SELECT email FROM platform_setup)) FROM companies c CROSS JOIN prov_platform p WHERE c.id=$1", company).Scan(&name, &box) != nil {
		return
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM users WHERE is_super AND status='active' AND ($1::bigint IS NULL OR id=$1)", one)
	if err != nil {
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	text = name + " " + text
	for _, u := range l {
		if one == nil && box != "" { // the whole team reads its own mailbox
			s.Hub.ToUser(u, "notice", M{"text": text, "path": path})
		} else {
			s.tellOne(ctx, 0, u, text, more, "Open it", path)
		}
	}
	if one == nil && box != "" {
		s.helpMail(ctx, 0, box, 0, text, more, "Open it", path)
	}
}

// helpSeen: who may set up the company sees all of its requests, everybody else their own.
func helpAll(id *Ident) bool { return id.outside() || id.Can("settings.edit") || id.Can(accessPerm) }

func (s *Server) helpBadges(ctx context.Context, id *Ident, out M) {
	var n, a int
	if id.Can(helpPerm) && s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM prov_requests WHERE company_id=$1 AND status='answered' AND (seen_at IS NULL OR seen_at<changed_at) AND ($2 OR user_id=$3)", id.Company, helpAll(id), id.User).Scan(&n) == nil {
		out["provider-help"] = n
	}
	if id.Can(accessPerm) && s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM prov_access WHERE company_id=$1 AND state='asked'", id.Company).Scan(&a) == nil {
		out["provider-access"] = a
	}
}

type helpIn struct {
	Company int64   `json:"company_id"`
	Topic   string  `json:"topic"`
	Subject string  `json:"subject"`
	Text    string  `json:"text"`
	Page    string  `json:"page"`
	Urgent  bool    `json:"urgent"`
	Solved  bool    `json:"solved"`
	Files   []int64 `json:"files"`
}

func (in *helpIn) check(fresh bool) error {
	in.Topic, in.Subject = cutRunes(line(in.Topic), 60), line(in.Subject)
	in.Text, in.Page = strings.TrimSpace(clean(in.Text)), cutRunes(line(in.Page), 200)
	if !strings.HasPrefix(in.Page, "/") || strings.HasPrefix(in.Page, "//") {
		in.Page = ""
	}
	if fresh && (in.Subject == "" || len([]rune(in.Subject)) > 150) {
		return badField("subject", "Say in a few words what it is about.")
	}
	if in.Text == "" && (fresh || len(in.Files) == 0) {
		return badField("text", "Write a few words.")
	}
	if len([]rune(in.Text)) > 10000 {
		return badField("text", "At most 10,000 characters.")
	}
	if len(in.Files) > 10 {
		return badField("files", "At most 10 files in one message.")
	}
	return nil
}

// say adds a message with its files to a request.
func (s *Server) helpSay(ctx context.Context, tx pgx.Tx, id *Ident, company, request int64, in *helpIn) error {
	var m int64
	if err := tx.QueryRow(ctx, "INSERT INTO prov_messages(company_id,request_id,provider,user_id,name,text) VALUES($1,$2,$3,$4,$5,$6) RETURNING id", company, request, id.provides(), id.User, id.Name, in.Text).Scan(&m); err != nil {
		return err
	}
	if len(in.Files) == 0 {
		return nil
	}
	slices.Sort(in.Files)
	in.Files = slices.Compact(in.Files)
	tag, err := tx.Exec(ctx, "UPDATE prov_files SET message_id=$1 WHERE id=ANY($2) AND company_id=$3 AND user_id=$4 AND message_id IS NULL", m, in.Files, company, id.User)
	if err == nil && tag.RowsAffected() != int64(len(in.Files)) {
		return badField("files", "A file is no longer there. Add it again.")
	}
	return err
}

const helpReqCols = `SELECT r.id,r.company_id,r.topic,r.subject,r.urgent,r.status,r.name,r.user_id,r.page,r.created_at,r.changed_at,r.answered_at,r.solved_at,r.happy,(SELECT cut.t FROM (SELECT left(m.text,140) AS t FROM prov_messages m WHERE m.request_id=r.id ORDER BY m.id DESC LIMIT 1) cut) AS last`

// oneM reads one row that gets more parts.
func (s *Server) oneM(ctx context.Context, sql string, args ...any) (M, error) {
	b, err := db.One(ctx, s.DB.Sys, sql, args...)
	if err != nil {
		return nil, err
	}
	out := M{}
	return out, json.Unmarshal(b, &out)
}

// helpOne is one conversation. The notes of the platform are only for the platform.
func (s *Server) helpOne(ctx context.Context, id *Ident, n int64) (M, error) {
	cols, where := helpReqCols+",r.status='answered' AND (r.seen_at IS NULL OR r.seen_at<r.changed_at) AS fresh", " WHERE r.id=$1 AND r.company_id=$2 AND ($3 OR r.user_id=$4)"
	args := []any{n, id.Company, helpAll(id), id.User}
	if id.provides() {
		cols, where, args = helpReqCols+",c.name AS company,c.status AS company_status,(SELECT name FROM plans p WHERE p.id=c.plan_id) AS plan,r.assigned_to,(SELECT name FROM users u WHERE u.id=r.assigned_to) AS person,(SELECT email FROM users u WHERE u.id=r.user_id) AS email", " JOIN companies c ON c.id=r.company_id WHERE r.id=$1 AND coalesce(r.reseller_id,0)=$2", []any{n, id.seller()}
	}
	out, err := s.oneM(ctx, cols+" FROM prov_requests r"+where, args...)
	if err != nil {
		return nil, err
	}
	if out["messages"], err = db.List(ctx, s.DB.Sys, `SELECT m.id,m.provider,m.name,m.text,m.at,m.user_id=$2 AS mine,coalesce((SELECT json_agg(json_build_object('id',f.id,'name',f.name,'mime',f.mime,'size',f.size) ORDER BY f.id) FROM prov_files f WHERE f.message_id=m.id),'[]') AS files FROM prov_messages m WHERE m.request_id=$1 ORDER BY m.id`, n, id.User); err != nil {
		return nil, err
	}
	if id.provides() {
		out["notes"], err = db.List(ctx, s.DB.Sys, "SELECT id,name,text,at FROM prov_notes WHERE request_id=$1 ORDER BY id", n)
	}
	return out, err
}

// helpChanged brings the pages of both sides up to date.
func (s *Server) helpChanged(company int64) {
	s.Hub.ToPerm(company, helpPerm, "changed", M{"res": "provider_help"})
}

// helpFileAdd keeps files until the message with them is sent.
func (s *Server) helpFileAdd(r *http.Request, id *Ident, company int64) (any, error) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(nil, r.Body, 5*helpFile)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		return nil, badField("files", "Choose files of at most 20 MB each.")
	}
	defer r.MultipartForm.RemoveAll()
	list := r.MultipartForm.File["file"]
	if len(list) == 0 || len(list) > 10 {
		return nil, badField("files", "Choose up to 10 files.")
	}
	if !s.limits.ok("help-files:"+itoa(id.User), 60, time.Hour) {
		return nil, &Err{429, "slow_down", "That are many files. Wait a little and try again.", ""}
	}
	for _, h := range list {
		switch name := cleanName(h.Filename); {
		case h.Size > helpFile:
			return nil, badField("files", "“"+name+"” is too large. A file may have 20 MB.")
		case h.Size == 0:
			return nil, badField("files", "“"+name+"” is empty.")
		case badFile.MatchString(name):
			return nil, badField("files", "“"+name+"” is a program. Programs cannot be kept here.")
		}
	}
	if err := os.MkdirAll(s.Cfg.MediaDir, 0o750); err != nil {
		return nil, err
	}
	out := []M{}
	for _, h := range list {
		f, err := h.Open()
		if err != nil {
			return nil, err
		}
		start := make([]byte, 512)
		n, _ := io.ReadFull(f, start)
		mime, token, one := fileMime(h.Header.Get("Content-Type"), start[:n]), "", int64(0)
		if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO prov_files(company_id,user_id,name,mime,size) VALUES($1,$2,$3,$4,$5) RETURNING id,token", company, id.User, cleanName(h.Filename), mime, h.Size).Scan(&one, &token); err == nil {
			if _, err = f.Seek(0, io.SeekStart); err == nil {
				err = keepFile(s.mediaPath(token), f)
			}
			if err != nil {
				s.DB.Sys.Exec(context.WithoutCancel(ctx), "DELETE FROM prov_files WHERE id=$1", one)
				os.Remove(s.mediaPath(token))
			}
		}
		f.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, M{"id": one, "name": cleanName(h.Filename), "mime": mime, "size": h.Size})
	}
	return M{"files": out}, nil
}

// helpSweep removes files that never went out with a message.
func (s *Server) helpSweep(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "DELETE FROM prov_files WHERE message_id IS NULL AND at<now()-interval '1 day' RETURNING token")
	if err != nil {
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, t := range l {
		os.Remove(s.mediaPath(t))
	}
}

func (s *Server) provSetup(ctx context.Context) (M, error) {
	return s.oneM(ctx, "SELECT help_on,email,intro,topics,entry,emergency FROM prov_platform")
}

func (s *Server) provHelpRoutes() {
	h := s.handle
	guest := func(id *Ident) error {
		if id.outside() {
			return &Err{403, "forbidden", "This is the company's side. Answer from the platform.", ""}
		}
		return nil
	}
	h("GET /api/provider-help", helpPerm, func(r *http.Request, id *Ident) (any, error) {
		seller, out, err := s.helpSetup(r.Context(), id.Company)
		if err != nil {
			return nil, err
		}
		delete(out, "email")
		out["by"] = s.brand(r.Context(), seller).Customer
		out["all"] = helpAll(id)
		out["rows"], err = db.List(r.Context(), s.DB.Sys, helpReqCols+",r.status='answered' AND (r.seen_at IS NULL OR r.seen_at<r.changed_at) AS fresh FROM prov_requests r WHERE r.company_id=$1 AND ($2 OR r.user_id=$3) ORDER BY r.status='solved',r.changed_at DESC LIMIT 300", id.Company, helpAll(id), id.User)
		return out, err
	})
	h("POST /api/provider-help", helpPerm, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		var in helpIn
		if err := guest(id); err != nil {
			return nil, err
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := in.check(true); err != nil {
			return nil, err
		}
		seller, set, err := s.helpSetup(ctx, id.Company)
		if err != nil {
			return nil, err
		}
		topics, _ := set["topics"].([]any)
		if on, _ := set["help_on"].(bool); !on {
			return nil, conflict("Your provider does not take requests here.")
		}
		if in.Topic != "" && !slices.Contains(topics, any(in.Topic)) {
			return nil, badField("topic", "Choose a topic from the list.")
		}
		if !s.limits.ok("help:"+itoa(id.User), 20, time.Hour) {
			return nil, &Err{429, "slow_down", "That are many requests. Wait a little, or add to one that is open.", ""}
		}
		var n int64
		err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, "INSERT INTO prov_requests(company_id,user_id,name,topic,subject,urgent,page,seen_at,reseller_id) VALUES($1,$2,$3,$4,$5,$6,$7,now(),nullif($8::bigint,0)) RETURNING id", id.Company, id.User, id.Name, in.Topic, in.Subject, in.Urgent, in.Page, seller).Scan(&n); err != nil {
				return err
			}
			return s.helpSay(ctx, tx, id, id.Company, n, &in)
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "asked", "provider_help", n, M{"subject": in.Subject})
		s.helpChanged(id.Company)
		s.tellProvider(ctx, nil, seller, id.Company, map[bool]string{false: "asks for help: ", true: "needs help urgently: "}[in.Urgent]+in.Subject, id.Name+" wrote: "+in.Text, "/platform/help-requests/"+itoa(n))
		return M{"id": n}, nil
	})
	h("GET /api/provider-help/{id}", helpPerm, func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if id.outside() {
			c := *id
			c.Super, c.partner, c.User = false, 0, 0 // as the company sees it, without the notes
			id = &c
			id.Perms = map[string]bool{"settings.edit": true}
		}
		out, err := s.helpOne(r.Context(), id, n)
		if err == nil {
			var rule string
			s.DB.Sys.QueryRow(r.Context(), "SELECT CASE WHEN p.entry='free' THEN 'free' ELSE coalesce((SELECT entry FROM prov_setup WHERE company_id=$1),'ask') END FROM prov_platform p", id.Company).Scan(&rule)
			out["rule"] = rule
		}
		if err == nil && id.User != 0 {
			s.DB.Sys.Exec(r.Context(), "UPDATE prov_requests SET seen_at=now() WHERE id=$1", n)
		}
		return out, err
	})
	h("POST /api/provider-help/files", helpPerm, func(r *http.Request, id *Ident) (any, error) {
		if err := guest(id); err != nil {
			return nil, err
		}
		return s.helpFileAdd(r, id, id.Company)
	})
	file := func(r *http.Request, where string, args ...any) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		f := &recordFile{}
		if err = s.DB.Sys.QueryRow(r.Context(), "SELECT f.name,f.mime,f.token FROM prov_files f JOIN prov_messages m ON m.id=f.message_id JOIN prov_requests r ON r.id=m.request_id WHERE f.id=$1"+where, append([]any{n}, args...)...).Scan(&f.Name, &f.Mime, &f.Token); err != nil {
			if db.NotFound(err) {
				return nil, notFound()
			}
			return nil, err
		}
		return s.sendFile(f)
	}
	h("GET /api/provider-help/files/{id}", helpPerm, func(r *http.Request, id *Ident) (any, error) {
		return file(r, " AND r.company_id=$2 AND ($3 OR r.user_id=$4)", id.Company, helpAll(id), id.User)
	})
	s.both("GET /help-files/{id}", func(r *http.Request, id *Ident) (any, error) {
		return file(r, " AND coalesce(r.reseller_id,0)=$2", id.seller())
	})
	h("POST /api/provider-help/{id}/{do}", helpPerm, func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		if err := guest(id); err != nil {
			return nil, err
		}
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var subject, status string
		var to *int64
		var seller int64
		if err = s.DB.Sys.QueryRow(ctx, "SELECT subject,status,assigned_to,coalesce(reseller_id,0) FROM prov_requests WHERE id=$1 AND company_id=$2 AND ($3 OR user_id=$4)", n, id.Company, helpAll(id), id.User).Scan(&subject, &status, &to, &seller); err != nil {
			if db.NotFound(err) {
				return nil, notFound()
			}
			return nil, err
		}
		switch r.PathValue("do") {
		case "messages":
			var in helpIn
			if err = body(r, &in); err != nil {
				return nil, err
			}
			if err = in.check(false); err != nil {
				return nil, err
			}
			if !s.limits.ok("help-say:"+itoa(id.User), 120, time.Hour) {
				return nil, &Err{429, "slow_down", "That are many messages. Wait a little.", ""}
			}
			if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "UPDATE prov_requests SET status='open',changed_at=now(),seen_at=now(),solved_at=NULL WHERE id=$1", n); err != nil {
					return err
				}
				return s.helpSay(ctx, tx, id, id.Company, n, &in)
			}); err != nil {
				return nil, err
			}
			s.tellProvider(ctx, to, seller, id.Company, "answered: "+subject, id.Name+" wrote: "+in.Text, "/platform/help-requests/"+itoa(n))
		case "solved":
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE prov_requests SET status='solved',solved_at=now(),changed_at=now(),seen_at=now() WHERE id=$1 AND status<>'solved'", n); err != nil {
				return nil, err
			}
			s.audit(r, id, "solved", "provider_help", n, nil)
		case "happy":
			var in struct {
				Happy *bool `json:"happy"`
			}
			if err = body(r, &in); err != nil {
				return nil, err
			}
			if status != "solved" {
				return nil, conflict("This can be said when it is solved.")
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE prov_requests SET happy=$2 WHERE id=$1", n, in.Happy); err != nil {
				return nil, err
			}
		default:
			return nil, notFound()
		}
		s.helpChanged(id.Company)
		return nil, nil
	})
	s.helpDesk()
}

// helpDesk is the side of whoever answers: the platform, or a reseller for its own customers.
func (s *Server) helpDesk() {
	s.both("GET /help", func(r *http.Request, id *Ident) (any, error) {
		q := r.URL.Query()
		out, err := s.oneM(r.Context(), "SELECT count(*) FILTER (WHERE status='open') AS open,count(*) FILTER (WHERE status='answered') AS answered,count(*) FILTER (WHERE status='solved') AS solved,count(*) FILTER (WHERE status='open' AND assigned_to=$1) AS mine FROM prov_requests WHERE coalesce(reseller_id,0)=$2", id.User, id.seller())
		if err != nil {
			return nil, err
		}
		if out["people"], err = db.List(r.Context(), s.DB.Sys, "SELECT u.id,u.name FROM users u LEFT JOIN roles r ON r.id=u.role_id WHERE u.status='active' AND ($1=0 AND u.is_super OR u.company_id=$1 AND $2=ANY(r.permissions)) ORDER BY u.name", id.seller(), sellPerm); err != nil {
			return nil, err
		}
		out["rows"], err = db.List(r.Context(), s.DB.Sys, helpReqCols+`,c.name AS company,(SELECT name FROM users u WHERE u.id=r.assigned_to) AS person FROM prov_requests r JOIN companies c ON c.id=r.company_id
			WHERE ($1='' OR r.status=$1) AND ($2='' OR r.subject ILIKE '%'||$2||'%' OR c.name ILIKE '%'||$2||'%' OR EXISTS (SELECT 1 FROM prov_messages m WHERE m.request_id=r.id AND m.text ILIKE '%'||$2||'%')) AND ($3::bigint=0 OR r.company_id=$3) AND (NOT $4 OR r.assigned_to=$5) AND coalesce(r.reseller_id,0)=$6
			ORDER BY r.status='solved',r.status='answered',r.urgent DESC,CASE WHEN r.status='open' THEN r.changed_at END,r.changed_at DESC LIMIT 300`, q.Get("status"), likeIn(q.Get("q")), atoi(q.Get("company")), q.Get("mine") == "1", id.User, id.seller())
		return out, err
	})
	s.both("GET /help/{id}", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return s.helpOne(r.Context(), id, n)
	})
	s.both("POST /help", func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		var in helpIn
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := in.check(true); err != nil {
			return nil, err
		}
		if in.Company == 0 {
			return nil, badField("company_id", "Choose a company.")
		}
		var n int64
		err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, "INSERT INTO prov_requests(company_id,user_id,name,topic,subject,status,assigned_to,answered_at,reseller_id) SELECT id,NULL,$2,$3,$4,'answered',$5,now(),nullif($6::bigint,0) FROM companies WHERE id=$1 AND ($6=0 OR reseller_id=$6) RETURNING id", in.Company, id.Name, in.Topic, in.Subject, id.User, id.seller()).Scan(&n); err != nil {
				if db.NotFound(err) {
					return badField("company_id", "Choose a company.")
				}
				return err
			}
			return s.helpSay(ctx, tx, id, in.Company, n, &in)
		})
		if err != nil {
			return nil, err
		}
		s.audit(r, id, "wrote to", "companies", in.Company, M{"subject": in.Subject})
		for _, u := range s.withPerm(ctx, in.Company, accessPerm) {
			s.tellOne(ctx, in.Company, u, "Your provider wrote to you: "+in.Subject, in.Text, "Read it", "/provider-help/"+itoa(n))
		}
		s.helpChanged(in.Company)
		return M{"id": n}, nil
	})
	s.both("POST /companies/{id}/help-files", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err = db1(r.Context(), s, "SELECT id FROM companies WHERE id=$1", n); err != nil {
			return nil, err
		}
		return s.helpFileAdd(r, id, n)
	})
	s.both("PATCH /help/{id}", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			To     *int64 `json:"assigned_to"`
			Urgent *bool  `json:"urgent"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		var was *int64
		var company int64
		var subject string
		if err = s.DB.Sys.QueryRow(r.Context(), "SELECT assigned_to,company_id,subject FROM prov_requests WHERE id=$1 AND coalesce(reseller_id,0)=$2", n, id.seller()).Scan(&was, &company, &subject); err != nil {
			if db.NotFound(err) {
				return nil, notFound()
			}
			return nil, err
		}
		if in.To != nil && *in.To != 0 {
			var ok bool
			if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM users u LEFT JOIN roles r ON r.id=u.role_id WHERE u.id=$1 AND u.status='active' AND ($2=0 AND u.is_super OR u.company_id=$2 AND $3=ANY(r.permissions))", *in.To, id.seller(), sellPerm).Scan(&ok) != nil {
				return nil, badField("assigned_to", "Choose somebody of your team.")
			}
		}
		if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE prov_requests SET assigned_to=CASE WHEN $2::bigint IS NULL THEN assigned_to ELSE nullif($2,0) END,urgent=coalesce($3,urgent) WHERE id=$1", n, in.To, in.Urgent); err != nil {
			return nil, err
		}
		if in.To != nil && *in.To != 0 && *in.To != id.User && (was == nil || *was != *in.To) {
			s.tellProvider(r.Context(), in.To, id.seller(), company, "is yours now: "+subject, "", "/platform/help-requests/"+itoa(n))
		}
		return nil, nil
	})
	s.both("POST /help/{id}/{do}", func(r *http.Request, id *Ident) (any, error) {
		ctx := r.Context()
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var company int64
		var by *int64
		var subject string
		if err = s.DB.Sys.QueryRow(ctx, "SELECT company_id,user_id,subject FROM prov_requests WHERE id=$1 AND coalesce(reseller_id,0)=$2", n, id.seller()).Scan(&company, &by, &subject); err != nil {
			if db.NotFound(err) {
				return nil, notFound()
			}
			return nil, err
		}
		var in helpIn
		if err = body(r, &in); err != nil {
			return nil, err
		}
		do, text := r.PathValue("do"), ""
		switch do {
		case "messages":
			if err = in.check(false); err != nil {
				return nil, err
			}
			if err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "UPDATE prov_requests SET status=CASE WHEN $2 THEN 'solved' ELSE 'answered' END,solved_at=CASE WHEN $2 THEN now() END,changed_at=now(),answered_at=coalesce(answered_at,now()),assigned_to=coalesce(assigned_to,$3) WHERE id=$1", n, in.Solved, id.User); err != nil {
					return err
				}
				return s.helpSay(ctx, tx, id, company, n, &in)
			}); err != nil {
				return nil, err
			}
			text = "Your provider answered: " + subject
		case "notes":
			if in.Text = strings.TrimSpace(clean(in.Text)); in.Text == "" || len([]rune(in.Text)) > 10000 {
				return nil, badField("text", "Write a few words.")
			}
			_, err = s.DB.Sys.Exec(ctx, "INSERT INTO prov_notes(company_id,request_id,user_id,name,text) VALUES($1,$2,$3,$4,$5)", company, n, id.User, id.Name, in.Text)
			return nil, err
		case "solved":
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE prov_requests SET status='solved',solved_at=now(),changed_at=now(),assigned_to=coalesce(assigned_to,$2) WHERE id=$1 AND status<>'solved'", n, id.User); err != nil {
				return nil, err
			}
			text = "Your provider marked this as solved: " + subject
		case "again":
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE prov_requests SET status='open',solved_at=NULL,changed_at=now() WHERE id=$1 AND status='solved'", n); err != nil {
				return nil, err
			}
		default:
			return nil, notFound()
		}
		if text != "" {
			l := s.withPerm(ctx, company, accessPerm)
			if by != nil { // who asked hears it, the others find it on the page
				l = []int64{*by}
			}
			for _, u := range l {
				s.tellOne(ctx, company, u, text, in.Text, "Read it", "/provider-help/"+itoa(n))
			}
		}
		s.helpChanged(company)
		return nil, nil
	})
	h := s.handle
	h("GET /api/platform/help-setup", "super", func(r *http.Request, _ *Ident) (any, error) { return s.provSetup(r.Context()) })
	h("PUT /api/platform/help-setup", "super", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			On        bool     `json:"help_on"`
			Email     string   `json:"email"`
			Intro     string   `json:"intro"`
			Topics    []string `json:"topics"`
			Entry     string   `json:"entry"`
			Emergency bool     `json:"emergency"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.Email, in.Intro = strings.TrimSpace(in.Email), strings.TrimSpace(clean(in.Intro))
		if in.Email != "" && !goodMail(in.Email) {
			return nil, badField("email", "Enter a valid email address.")
		}
		if len([]rune(in.Intro)) > 1000 {
			return nil, badField("intro", "At most 1,000 characters.")
		}
		topics := []string{}
		for _, t := range in.Topics {
			if t = cutRunes(line(t), 60); t != "" && !slices.Contains(topics, t) {
				topics = append(topics, t)
			}
		}
		if len(topics) > 30 {
			return nil, badField("topics", "At most 30 topics.")
		}
		if in.Entry != "ask" && in.Entry != "free" {
			return nil, badField("entry", "Choose how the platform comes into a company.")
		}
		if _, err := s.DB.Sys.Exec(r.Context(), "UPDATE prov_platform SET help_on=$1,email=$2,intro=$3,topics=$4,entry=$5,emergency=$6", in.On, in.Email, in.Intro, topics, in.Entry, in.Emergency); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "prov_platform", nil, M{"entry": in.Entry, "emergency": in.Emergency, "help_on": in.On})
		return s.provSetup(r.Context())
	})
	h("GET /api/platform/help-report", "super", func(r *http.Request, _ *Ident) (any, error) {
		ctx := r.Context()
		n := atoi(r.URL.Query().Get("days"))
		if n < 1 || n > 730 {
			n = 30
		}
		const span = " FROM prov_requests r JOIN companies c ON c.id=r.company_id WHERE r.created_at>now()-make_interval(days=>$1) AND r.user_id IS NOT NULL AND r.reseller_id IS NULL"
		const sums = "count(*) AS n,count(*) FILTER (WHERE r.status='open') AS open,count(*) FILTER (WHERE r.status='solved') AS solved,percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM r.answered_at-r.created_at)) AS answer,percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM r.solved_at-r.created_at)) AS done,count(*) FILTER (WHERE r.happy) AS happy,count(*) FILTER (WHERE NOT r.happy) AS unhappy"
		out, err := s.oneM(ctx, "SELECT "+sums+",(SELECT count(*) FROM prov_visits WHERE reseller_id IS NULL AND at>now()-make_interval(days=>$1)) AS visits,(SELECT count(*) FROM prov_access WHERE emergency AND at>now()-make_interval(days=>$1)) AS emergencies"+span, n)
		if err != nil {
			return nil, err
		}
		for k, g := range map[string]string{"topics": "coalesce(nullif(r.topic,''),'No topic')", "companies": "c.name", "people": "coalesce((SELECT name FROM users u WHERE u.id=r.assigned_to),'Nobody')"} {
			if out[k], err = db.List(ctx, s.DB.Sys, "SELECT "+g+" AS name,"+sums+span+" GROUP BY 1 ORDER BY n DESC,1 LIMIT 50", n); err != nil {
				return nil, err
			}
		}
		out["days"], err = db.List(ctx, s.DB.Sys, "SELECT to_char(d,'YYYY-MM-DD') AS day,(SELECT count(*) FROM prov_requests r WHERE r.reseller_id IS NULL AND r.user_id IS NOT NULL AND r.created_at>=d AND r.created_at<d+interval '1 day') AS n,(SELECT count(*) FROM prov_requests r WHERE r.reseller_id IS NULL AND r.solved_at>=d AND r.solved_at<d+interval '1 day') AS solved FROM generate_series(current_date-($1-1),current_date,interval '1 day') d", n)
		return out, err
	})
}

// likeIn makes typed words safe for ILIKE.
func likeIn(v string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(v))
}
