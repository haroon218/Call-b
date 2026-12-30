package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/haroon218/call-b/internal/safe"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hub"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// ws is the live event stream. The first message must be {"token":"...","company":"..."}.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) error {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true}) // authorised by token, not by cookie
	if err != nil {
		return nil
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn.SetReadLimit(4096)
	first, stop := context.WithTimeout(ctx, 10*time.Second)
	_, b, err := conn.Read(first)
	stop()
	var in struct{ Token, Company string }
	if err != nil || json.Unmarshal(b, &in) != nil {
		return nil
	}
	id, err := s.identToken(ctx, in.Token, in.Company)
	if err != nil || id.Company == 0 || id.Client != 0 || id.fromHere(s.ip(r)) != nil {
		conn.Close(4401, "sign in again")
		return nil
	}
	var cur atomic.Pointer[Ident] // other goroutines ask Can while this one refreshes it
	cur.Store(id)
	c := &hub.Client{Company: id.Company, User: id.User, Out: make(chan []byte, 256), Close: cancel, Can: func(p string) bool { return cur.Load().Can(p) }, May: func(typ string, data any, ask bool) (bool, bool) { return s.maySee(cur.Load(), typ, data, ask) }}
	s.Hub.Add(c)
	defer s.Hub.Remove(c)
	go func() { // the browser says only whether somebody looks at it
		defer safe.Catch()
		defer cancel()
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var in struct{ Seen *bool }
			if json.Unmarshal(b, &in) == nil && in.Seen != nil {
				c.Saw(*in.Seen)
			}
		}
	}()
	c.Out <- []byte(`{"type":"hello"}`)
	ping := time.NewTicker(20 * time.Second)
	check := time.NewTicker(time.Minute)
	defer ping.Stop()
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case m := <-c.Out:
			wctx, done := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wctx, websocket.MessageText, m)
			done()
			if err != nil {
				return nil
			}
		case <-ping.C:
			pctx, done := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			done()
			if err != nil {
				return nil
			}
		case <-check.C: // role changes and disabled accounts take effect on open connections
			n, err := s.loadIdent(ctx, id.User)
			if err == nil {
				if n.family, n.way = id.family, id.way; slices.Contains(n.ended, n.family) || n.fromHere(s.ip(r)) != nil {
					err = errAuth
				} else if !id.Dialer {
					err = s.settle(ctx, n)
				}
			}
			if err != nil {
				conn.Close(4401, "sign in again")
				return nil
			}
			if !n.Super && !id.Dialer {
				cur.Store(n)
			}
		}
	}
}

// sipWS passes the softphone's SIP connection to Asterisk, so browsers need only one address.
func (s *Server) sipWS(w http.ResponseWriter, r *http.Request) error {
	if !s.limits.ok("sip:"+s.ip(r), 600, time.Minute) {
		return &Err{429, "slow_down", "Too many connections.", ""}
	}
	in, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"sip"}, InsecureSkipVerify: true}) // SIP has its own sign-in
	if err != nil {
		return nil
	}
	defer in.CloseNow()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	out, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.Cfg.ARIURL, "http")+"/ws", &websocket.DialOptions{Subprotocols: []string{"sip"}, HTTPClient: &http.Client{Transport: &http.Transport{Proxy: nil}}})
	if err != nil {
		in.Close(websocket.StatusTryAgainLater, "phone system offline")
		return nil
	}
	defer out.CloseNow()
	in.SetReadLimit(256 << 10)
	out.SetReadLimit(256 << 10)
	pipe := func(a, b *websocket.Conn) {
		defer cancel()
		for {
			t, m, err := a.Read(ctx)
			if err != nil || b.Write(ctx, t, m) != nil {
				return
			}
		}
	}
	go func() { defer safe.Catch(); pipe(out, in) }()
	pipe(in, out)
	return nil
}

func (s *Server) pbxErr(err error) error {
	if err == nil {
		return nil
	}
	m := err.Error()
	return &Err{409, "phone", strings.ToUpper(m[:1]) + m[1:] + map[bool]string{true: "", false: "."}[strings.HasSuffix(m, ".")], ""}
}

func (s *Server) desk(r *http.Request, id *Ident) (any, error) {
	out := s.PBX.Desk(id.Company, id.User)
	out["recording"] = s.PBX.RecordRules(r.Context(), id.Company)
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["breaks"], err = db.List(ctx, tx, "SELECT id,name,max_minutes FROM break_reasons ORDER BY id"); err != nil {
			return
		}
		if out["dispositions"], err = db.List(ctx, tx, "SELECT id,name,kind FROM dispositions ORDER BY position,id"); err != nil {
			return
		}
		if out["callbacks"], err = db.List(ctx, tx, "SELECT b.id,b.phone,b.due_at,b.note,b.contact_id,k.name,b.due_at<=now() AS due FROM callbacks b LEFT JOIN contacts k ON k.id=b.contact_id WHERE b.user_id=$1 AND b.status='pending' ORDER BY b.due_at LIMIT 20", id.User); err != nil {
			return
		}
		if out["forwarding"], err = db.List(ctx, tx, "SELECT dnd,fwd_always,fwd_busy,fwd_no_answer,fwd_offline,also_ring,voicemail FROM extensions WHERE user_id=$1", id.User); err != nil {
			return
		}
		if out["queues"], err = db.List(ctx, tx, "SELECT q.id,q.name,q.number,q.script,q.wrapup_seconds,m.id IS NOT NULL AS member,coalesce(m.signed_in,false) AS signed_in FROM queues q LEFT JOIN queue_members m ON m.queue_id=q.id AND m.user_id=$1 WHERE (m.id IS NOT NULL OR q.open_join) AND q.enabled ORDER BY q.name", id.User); err != nil {
			return
		}
		if out["campaigns"], err = db.List(ctx, tx, "SELECT c.id,c.name,c.mode,c.script,(SELECT json_object_agg(l.id,l.script) FROM dial_lists l WHERE l.campaign_id=c.id AND l.script<>'') AS scripts FROM campaigns c WHERE c.status='running' AND c.mode<>'broadcast' AND (c.queue_id IS NULL OR EXISTS (SELECT 1 FROM queue_members m WHERE m.queue_id=c.queue_id AND m.user_id=$1)) ORDER BY c.name", id.User); err != nil {
			return
		}
		out["recent"], err = db.List(ctx, tx, `SELECT c.id,c.direction,c.from_number,c.to_number,c.result,c.started_at,c.talk_seconds,c.contact_id,coalesce(k.name,(SELECT nullif(w.name,'') FROM web_calls w WHERE w.call_id=c.id),(SELECT nullif(v.peer_name,'') FROM conversations v WHERE v.id=c.conversation_id)) AS name,c.via,c.conversation_id,c.disposition_id FROM calls c LEFT JOIN contacts k ON k.id=c.contact_id WHERE c.agent_id=$1 AND c.ended_at IS NOT NULL ORDER BY c.id DESC LIMIT 15`, id.User)
		return
	})
	return out, err
}

// phone gives the browser a fresh SIP sign-in.
func (s *Server) phone(r *http.Request, id *Ident) (any, error) {
	var ext int64
	var ep, number, kind string
	if err := s.DB.Sys.QueryRow(r.Context(), "SELECT id,endpoint_id,number,kind FROM extensions WHERE user_id=$1 AND company_id=$2 AND enabled", id.User, id.Company).Scan(&ext, &ep, &number, &kind); err != nil {
		return nil, &Err{404, "no_extension", "You have no extension yet. Ask an administrator to add one.", ""}
	}
	if kind != "webrtc" {
		return M{"kind": kind, "number": number}, nil
	}
	pw := secure.Token(24)
	if err := provision.SetPassword(r.Context(), s.DB.Sys, s.Box, ext, ep, pw); err != nil {
		return nil, err
	}
	return M{"kind": kind, "number": number, "user": ep, "password": pw, "realm": provision.Realm, "ice": s.ice(ep)}, nil
}

func (s *Server) setState(r *http.Request, id *Ident) (any, error) {
	var in struct{ State, Reason string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	user := id.User
	if r.PathValue("user") != "" {
		n, err := pathID(r, "user")
		if err != nil {
			return nil, err
		}
		var ok bool
		if s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM users WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&ok); !ok {
			return nil, notFound()
		}
		user = n
		s.audit(r, id, "set_agent_state", "users", n, M{"state": in.State})
	}
	if in.State == "end_wrapup" {
		s.PBX.EndWrap(user)
		return nil, nil
	}
	if in.State == "extend_wrapup" {
		s.PBX.ExtendWrap(user, 60*time.Second)
		return nil, nil
	}
	if in.State == "available" {
		if err := s.clockMust(r.Context(), id.Company, user, user == id.User); err != nil {
			return nil, err
		}
	}
	return nil, s.pbxErr(s.PBX.SetState(user, in.State, in.Reason))
}

func (s *Server) act(r *http.Request, id *Ident) (any, error) {
	call, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Op   string   `json:"op"`
		Dest pbx.Dest `json:"dest"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !id.Can("agent.use") && !id.Can("floor.control") {
		return nil, forbidden()
	}
	return nil, s.pbxErr(s.PBX.Act(id.Company, call, id.User, in.Op, in.Dest, id.Can("floor.control")))
}

func (s *Server) monitor(r *http.Request, id *Ident) (any, error) {
	call, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Mode string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if err = s.PBX.Monitor(id.Company, call, id.User, in.Mode); err != nil {
		return nil, s.pbxErr(err)
	}
	if in.Mode != "" {
		s.audit(r, id, "monitor_"+in.Mode, "calls", call, nil)
	}
	return nil, nil
}

func (s *Server) dial(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Number string
		Chat   int64 `json:"conversation_id"` // over WhatsApp, to the person of this chat
		Sure   bool  // the agent has read that this person does not want calls
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Chat == 0 && !in.Sure {
		if err := s.wantsNoCalls(r.Context(), id.Company, in.Number); err != nil {
			return nil, err
		}
	}
	if in.Chat != 0 {
		if !id.moduleOn("meta+calls") || !id.Can("inbox.view") {
			return nil, forbidden()
		}
		if err := s.mayCall(r.Context(), id.Company, in.Chat); err != nil {
			return nil, err
		}
	}
	return nil, s.pbxErr(s.PBX.ClickToCall(r.Context(), id.Company, id.User, cleanNumber(in.Number), in.Chat))
}

// wantsNoCalls stops a call to somebody on the “do not call” list, until the caller says that it is meant.
func (s *Server) wantsNoCalls(ctx context.Context, company int64, number string) error {
	var why string
	var at time.Time
	err := s.DB.Sys.QueryRow(ctx, "SELECT d.reason,d.created_at FROM dnc d WHERE d.company_id=$1 AND d.phone=ANY(ARRAY[$2,$3]) LIMIT 1", company, digitsOnly.ReplaceAllString(number, ""), NormPhone(number, s.countryOf(ctx, company))).Scan(&why, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	m := "This number is on your “do not call” list since " + at.Format("2 January 2006") + "."
	if why = strings.TrimRight(strings.TrimSpace(why), "."); why != "" {
		m += " " + why + "."
	}
	return &Err{409, "do_not_call", m, "number"}
}

func cleanNumber(n string) string {
	d := digitsOnly.ReplaceAllString(n, "")
	if strings.HasPrefix(strings.TrimSpace(n), "+") {
		return "+" + d
	}
	return d
}

func (s *Server) directory(r *http.Request, id *Ident) (any, error) {
	fl, err := s.PBX.Floor(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	people, queues := []M{}, []M{}
	for _, a := range fl.Agents {
		if a.User != id.User && a.Extension != "" {
			people = append(people, M{"user_id": a.User, "name": a.Name, "extension": a.Extension, "state": a.State, "registered": a.Registered})
		}
	}
	for _, q := range fl.Queues {
		queues = append(queues, M{"id": q.ID, "name": q.Name, "ready": q.Ready, "waiting": len(q.Waiting)})
	}
	var rooms, groups, book json.RawMessage
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if groups, err = db.List(r.Context(), tx, "SELECT id,name,number FROM ring_groups WHERE enabled ORDER BY name"); err != nil {
			return
		}
		if rooms, err = db.List(r.Context(), tx, "SELECT id,name,number FROM conference_rooms WHERE enabled ORDER BY name"); err != nil {
			return
		}
		book, err = db.List(r.Context(), tx, "SELECT id,name,phone,code,note FROM phonebook ORDER BY name LIMIT 500")
		return
	})
	return M{"people": people, "queues": queues, "groups": groups, "rooms": rooms, "phonebook": book}, err
}

// wrapup saves the outcome of a call.
func (s *Server) wrapup(r *http.Request, id *Ident) (any, error) {
	call, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Disposition *int64   `json:"disposition_id"`
		Notes       string   `json:"notes"`
		CallbackAt  string   `json:"callback_at"`
		Tags        []string `json:"tags"`
		Done        bool     `json:"done"`
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if len(in.Notes) > 20000 || len(in.Tags) > 20 {
		return nil, badField("notes", "The notes are too long.")
	}
	if in.Tags == nil {
		in.Tags = []string{}
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		var agent, contact, campaign *int64
		var outside string
		if err := tx.QueryRow(ctx, "SELECT agent_id,contact_id,campaign_id,CASE WHEN direction='inbound' THEN from_number ELSE to_number END FROM calls WHERE id=$1", call).Scan(&agent, &contact, &campaign, &outside); err != nil {
			return err
		}
		if (agent == nil || *agent != id.User) && !id.Can("floor.control") {
			return &Err{403, "forbidden", "This is not your call.", ""}
		}
		kind, again := "", 0
		if in.Disposition != nil {
			if err := tx.QueryRow(ctx, "SELECT kind,again_minutes FROM dispositions WHERE id=$1", *in.Disposition).Scan(&kind, &again); err != nil {
				return badField("disposition_id", "Choose an outcome from the list.")
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE calls SET disposition_id=$2, notes=$3, tags=$4 WHERE id=$1", call, in.Disposition, in.Notes, in.Tags); err != nil {
			return err
		}
		phone := NormPhone(outside, s.countryOf(ctx, id.Company))
		switch kind {
		case "dnc":
			if phone != "" {
				if _, err := tx.Exec(ctx, "INSERT INTO dnc(company_id,phone,reason) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", id.Company, phone, "Asked on call "+strconv.FormatInt(call, 10)); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, "UPDATE campaign_contacts SET status='dnc', result='do not call' WHERE (phone=$1 OR $1=ANY(alts) OR last_call_id=$2) AND status IN ('pending','dialing','done')", phone, call); err != nil {
					return err
				}
			}
		case "callback":
			at, err := time.Parse(time.RFC3339, in.CallbackAt)
			if err != nil || at.Before(time.Now().Add(-time.Minute)) {
				return badField("callback_at", "Choose when to call back.")
			}
			if _, err = tx.Exec(ctx, "INSERT INTO callbacks(company_id,phone,due_at,contact_id,user_id,note,call_id) VALUES($1,$2,$3,$4,$5,$6,$7)", id.Company, phone, at, contact, id.User, in.Notes, call); err != nil {
				return err
			}
			if campaign != nil {
				if _, err = tx.Exec(ctx, "UPDATE campaign_contacts SET status='pending', next_attempt_at=$3, attempts=greatest(attempts-1,0), result='callback', waits='' WHERE campaign_id=$1 AND last_call_id=$2", *campaign, call, at); err != nil {
					return err
				}
			}
		}
		if campaign != nil && again > 0 && kind != "dnc" && kind != "callback" { // the same person once more, some day
			if _, err := tx.Exec(ctx, "UPDATE campaign_contacts x SET status=CASE WHEN x.attempts>=c.max_attempts THEN 'failed' ELSE 'pending' END, next_attempt_at=now()+make_interval(mins=>$3), waits='' FROM campaigns c WHERE c.id=x.campaign_id AND x.campaign_id=$1 AND x.last_call_id=$2 AND x.status IN ('done','dialing')", *campaign, call, again); err != nil {
				return err
			}
		}
		if contact != nil && in.Notes != "" && in.Done {
			if _, err := tx.Exec(ctx, "INSERT INTO notes(company_id,contact_id,user_id,body) VALUES($1,$2,$3,$4)", id.Company, *contact, id.User, in.Notes); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && in.Done {
		s.PBX.EndWrap(id.User)
	}
	return nil, err
}

func (s *Server) countryOf(ctx context.Context, company int64) (c string) {
	s.DB.Sys.QueryRow(ctx, "SELECT country_code FROM companies WHERE id=$1", company).Scan(&c)
	return
}

func (s *Server) callList(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	w := []string{"true"}
	args := []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	if !id.Can("calls.view") { // agents see their own calls
		w = append(w, "c.agent_id="+arg(id.User))
	}
	for k, col := range map[string]string{"direction": "c.direction", "result": "c.result", "queue": "c.queue_id::text", "agent": "c.agent_id::text", "campaign": "c.campaign_id::text", "contact": "c.contact_id::text", "source": "c.source", "via": "c.via", "disposition": "c.disposition_id::text"} {
		if v := q.Get(k); v != "" {
			w = append(w, col+"="+arg(v))
		}
	}
	if v := q.Get("q"); v != "" {
		p := arg("%" + strings.NewReplacer("%", "", "_", "").Replace(v) + "%")
		w = append(w, "(c.from_number ILIKE "+p+" OR c.to_number ILIKE "+p+" OR k.name ILIKE "+p+" OR c.via='web' AND EXISTS (SELECT 1 FROM web_calls w WHERE w.call_id=c.id AND w.name ILIKE "+p+"))")
	}
	for k, op := range map[string]string{"from": ">=", "to": "<"} {
		if t, err := time.Parse(time.RFC3339, q.Get(k)); err == nil {
			w = append(w, "c.started_at"+op+arg(t))
		}
	}
	page, _ := strconv.Atoi(q.Get("page"))
	page = min(max(page, 1), 1_000_000)
	where := " FROM calls c LEFT JOIN contacts k ON k.id=c.contact_id WHERE " + strings.Join(w, " AND ")
	var total int64
	var rows json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		if err = tx.QueryRow(r.Context(), "SELECT count(*)"+where, args...).Scan(&total); err != nil {
			return
		}
		rows, err = db.List(r.Context(), tx, `SELECT c.id,c.direction,c.source,c.via,c.conversation_id,c.from_number,c.to_number,c.result,c.status,c.started_at,c.wait_seconds,c.talk_seconds,c.contact_id,coalesce(k.name,(SELECT nullif(w.name,'') FROM web_calls w WHERE w.call_id=c.id)) AS contact,c.agent_id,(SELECT name FROM users u WHERE u.id=c.agent_id) AS agent,
			(SELECT name FROM queues x WHERE x.id=c.queue_id) AS queue,(SELECT name FROM dispositions d WHERE d.id=c.disposition_id) AS disposition,c.tags,(SELECT count(*) FROM recordings x WHERE x.call_id=c.id) AS recordings,(SELECT max(score) FROM qa_reviews x WHERE x.call_id=c.id) AS score,(SELECT t.mood FROM call_texts t WHERE t.call_id=c.id) AS mood,(SELECT t.summary FROM call_texts t WHERE t.call_id=c.id) AS summary`+where+" ORDER BY c.id DESC LIMIT 50 OFFSET "+strconv.Itoa((page-1)*50), args...)
		return
	})
	return M{"rows": rows, "total": total}, err
}

func (s *Server) callGet(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	var linked string
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		var agent *int64
		if err = tx.QueryRow(ctx, "SELECT linkedid,agent_id FROM calls WHERE id=$1", n).Scan(&linked, &agent); err != nil {
			return
		}
		if !id.Can("calls.view") && (agent == nil || *agent != id.User) {
			return forbidden()
		}
		if out["call"], err = db.One(ctx, tx, `SELECT c.*,k.name AS contact,(SELECT name FROM users u WHERE u.id=c.agent_id) AS agent,(SELECT name FROM queues x WHERE x.id=c.queue_id) AS queue,(SELECT name FROM dispositions d WHERE d.id=c.disposition_id) AS disposition,(SELECT name FROM campaigns x WHERE x.id=c.campaign_id) AS campaign,CASE WHEN $2 THEN x.summary END AS summary,CASE WHEN $2 THEN x.mood END AS mood FROM calls c LEFT JOIN contacts k ON k.id=c.contact_id LEFT JOIN call_texts x ON x.call_id=c.id AND x.state='done' WHERE c.id=$1`, n, s.mayRead(r, id, agent)); err != nil {
			return
		}
		if out["web"], err = db.One(ctx, tx, `SELECT w.name,w.phone,w.email,w.topic,w.page,w.page_title AS title,w.proved,w.phone_ok AS sure,concat_ws(', ',nullif(w.browser,''),nullif(w.device,'')) AS device,(SELECT x.name FROM web_lines x WHERE x.id=w.line_id) AS line,w.contact_id,k.id AS maybe,k.name AS maybe_name
			FROM web_calls w LEFT JOIN LATERAL (SELECT k.id,k.name FROM contacts k WHERE w.contact_id IS NULL AND (w.email<>'' AND lower(k.email)=w.email OR w.phone<>'' AND k.phone_norm=w.phone) ORDER BY k.id LIMIT 1) k ON true WHERE w.call_id=$1`, n); err != nil && !db.NotFound(err) {
			return
		}
		if out["events"], err = db.List(ctx, tx, "SELECT type,detail,at FROM call_events WHERE call_id=$1 ORDER BY id", n); err != nil {
			return
		}
		if out["reviews"], err = db.List(ctx, tx, "SELECT r.id,r.form_id,r.agent_id,r.reviewer_id,r.scores,r.score,r.comment,r.created_at,r.by_ai,r.state,r.evidence,r.ai_scores,r.ai_score,r.fatal,r.target,r.dispute,r.disputed_at,r.answer,(SELECT name FROM users u WHERE u.id=r.reviewer_id) AS reviewer,(SELECT name FROM users u WHERE u.id=r.agent_id) AS agent,q.name AS form,coalesce(r.criteria,q.criteria) AS criteria FROM qa_reviews r JOIN qa_forms q ON q.id=r.form_id WHERE r.call_id=$1 AND ($2 OR NOT r.by_ai OR r.state<>'open') ORDER BY r.id", n, id.Can("calls.view") || s.ownCalls(ctx, id.Company)); err != nil {
			return
		}
		out["recordings"], err = db.List(ctx, tx, "SELECT id,kind,seconds,created_at,started_at,keep,gaps,words,gist,urgent FROM recordings WHERE call_id=$1 ORDER BY id", n)
		return
	})
	if err != nil {
		return nil, err
	}
	out["cel"] = []any{}
	if linked != "" { // the call was found under this company's row-level security, so its channel events are ours too
		out["cel"], err = db.List(r.Context(), s.DB.Sys, "SELECT eventtype,eventtime,channame,cid_num,exten,context,appname,peer,extra FROM cel WHERE linkedid=$1 ORDER BY eventtime,id LIMIT 500", linked)
	}
	return out, err
}

func (s *Server) recordingFile(r *http.Request, id *Ident) (string, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return "", err
	}
	var path, kind string
	var agent *int64
	var mine bool
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT r.path,r.kind,c.agent_id,"+myVoicemail+" FROM recordings r JOIN calls c ON c.id=r.call_id WHERE r.id=$1", n, id.User).Scan(&path, &kind, &agent, &mine)
	})
	if err != nil {
		return "", err
	}
	if !id.Can("recordings.listen") && !(kind == "voicemail" && mine) && !(kind == "call" && agent != nil && *agent == id.User && s.ownCalls(r.Context(), id.Company)) {
		return "", forbidden()
	}
	return filepath.Join(s.Cfg.RecordingsDir, filepath.Clean("/"+path)), nil
}

func (s *Server) recordingAudio(r *http.Request, id *Ident) (any, error) {
	p, err := s.recordingFile(r, id)
	if err != nil {
		return nil, err
	}
	fh, err := os.Open(p)
	if err != nil {
		return nil, &Err{404, "not_found", "The recording file is no longer stored.", ""}
	}
	s.audit(r, id, "played", "recordings", r.PathValue("id"), nil)
	s.DB.Sys.Exec(r.Context(), "UPDATE recordings SET heard_at=coalesce(heard_at,now()) WHERE id=$1::text::bigint AND company_id=$2", r.PathValue("id"), id.Company)
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		defer fh.Close()
		st, _ := fh.Stat()
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Cache-Control", "private, no-store")
		http.ServeContent(w, r, "call.wav", st.ModTime(), fh)
	}), nil
}

func (s *Server) recordingDelete(r *http.Request, id *Ident) (any, error) {
	p, err := s.recordingFile(r, id)
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "DELETE FROM recordings WHERE id=$1::text::bigint", r.PathValue("id"))
		return err
	})
	if err == nil {
		os.Remove(p)
		pbx.DropSides(p)
		s.audit(r, id, "deleted", "recordings", r.PathValue("id"), nil)
	}
	return nil, err
}

// ── audio files ──

func (s *Server) audioUpload(r *http.Request, id *Ident) (any, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 25<<20)
	if r.ParseMultipartForm(4<<20) != nil {
		return nil, bad("The file is too large. Use at most 25 MB.")
	}
	defer r.MultipartForm.RemoveAll()
	fh, _, err := r.FormFile("file")
	if err != nil {
		return nil, badField("file", "Choose an audio file.")
	}
	defer fh.Close()
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len(name) > 200 {
		return nil, badField("name", "Name is required.")
	}
	tmp, err := os.CreateTemp("", "sy-audio-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, fh)
	tmp.Close()
	if err != nil {
		return nil, err
	}
	rel := filepath.Join("c"+itoa(id.Company), "up-"+secure.Token(12))
	out := filepath.Join(s.Cfg.SoundsDir, rel+".wav")
	if err = os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return nil, err
	}
	if err = s.Convert(r.Context(), tmp.Name(), out); err != nil {
		return nil, badField("file", "This file could not be read as audio.")
	}
	return s.saveAudio(r, id, name, "upload", "", "", rel)
}

func (s *Server) saveAudio(r *http.Request, id *Ident, name, kind, text, lang, rel string) (any, error) {
	secs := s.AudioSeconds(filepath.Join(s.Cfg.SoundsDir, rel+".wav"))
	var n int64
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "INSERT INTO audio_files(company_id,name,kind,tts_text,tts_lang,path,seconds) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id", id.Company, name, kind, text, lang, rel, secs).Scan(&n)
	})
	return M{"id": n, "name": name, "seconds": secs}, err
}

func (s *Server) audioTTS(r *http.Request, id *Ident) (any, error) {
	var in struct{ Name, Text, Lang string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Name == "" {
		return nil, badField("name", "Name is required.")
	}
	p, err := s.PBX.TTS.Say(r.Context(), id.Company, in.Lang, in.Text)
	if err != nil {
		return nil, badField("text", "This text could not be spoken. Check the language.")
	}
	rel, _ := filepath.Rel(s.Cfg.SoundsDir, p)
	return s.saveAudio(r, id, in.Name, "tts", in.Text, in.Lang, rel)
}

func (s *Server) audioPlay(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var rel string
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT path FROM audio_files WHERE id=$1", n).Scan(&rel)
	}); err != nil {
		return nil, err
	}
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		http.ServeFile(w, r, filepath.Join(s.Cfg.SoundsDir, rel+".wav"))
	}), nil
}

// telephonyStatus tells which phones and trunks of the company Asterisk can reach now, by the ID of the row.
func (s *Server) telephonyStatus(r *http.Request, id *Ident) (any, error) {
	var eps []struct{ Resource, State string }
	if err := s.PBX.ARI.Do(r.Context(), "GET", "/endpoints/PJSIP", nil, nil, &eps); err != nil {
		return M{"online": false, "trunks": M{}, "extensions": M{}}, nil
	}
	state := map[string]string{}
	for _, e := range eps {
		state[e.Resource] = e.State
	}
	out := M{"online": true}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		for _, t := range []string{"trunks", "extensions", "desk_phones"} {
			rows, err := tx.Query(r.Context(), "SELECT id,endpoint_id FROM "+t+" WHERE endpoint_id IS NOT NULL")
			if err != nil {
				return err
			}
			m := map[string]string{}
			var n int64
			var ep string
			if _, err = pgx.ForEachRow(rows, []any{&n, &ep}, func() error { m[itoa(n)] = state[ep]; return nil }); err != nil {
				return err
			}
			out[t] = m
		}
		return nil
	})
}
