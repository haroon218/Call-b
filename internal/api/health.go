package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// phoneHealth is everything the server knows about the state of the phone system. A company sees its own part.
func (s *Server) phoneHealth(r *http.Request, id *Ident) (any, error) {
	ctx, co := r.Context(), id.Company
	h := s.PBX.LastHealth()
	if h == nil || r.URL.Query().Get("fresh") == "1" {
		h = s.PBX.RunHealth(ctx)
	}
	if co != 0 {
		h = h.ForCompany(co)
	}
	out := M{"health": h}
	var err error
	q := func(k, sql string, a ...any) {
		if err == nil {
			out[k], err = db.List(ctx, s.DB.Sys, sql, a...)
		}
	}
	q("open", "SELECT key,started_at FROM health_events WHERE ended_at IS NULL AND ($1=0 OR company_id=$1)", co)
	q("history", "SELECT e.id,e.key,e.area,e.level,e.title,e.detail,e.started_at,e.ended_at,c.name AS company FROM health_events e LEFT JOIN companies c ON c.id=e.company_id WHERE ($1=0 OR e.company_id=$1) AND e.ended_at IS NOT NULL ORDER BY e.ended_at DESC LIMIT 60", co)
	q("failures", `SELECT k.id,k.started_at,k.to_number,k.from_number,k.result,k.hangup_cause,t.name AS trunk,c.name AS company FROM calls k LEFT JOIN trunks t ON t.id=k.trunk_id JOIN companies c ON c.id=k.company_id
		WHERE ($1=0 OR k.company_id=$1) AND k.direction='outbound' AND k.result IN ('failed','bad_number','no_balance','declined') AND k.started_at>now()-interval '7 days' ORDER BY k.id DESC LIMIT 25`, co)
	q("poor", `SELECT q.call_id,q.at,q.side,q.mos::float8,q.loss::float8,q.jitter_ms,q.rtt_ms,q.silent,u.name AS agent,t.name AS trunk,c.name AS company FROM call_quality q LEFT JOIN users u ON u.id=q.user_id LEFT JOIN trunks t ON t.id=q.trunk_id JOIN companies c ON c.id=q.company_id
		WHERE ($1=0 OR q.company_id=$1) AND (q.mos<3.6 OR q.silent) AND q.at>now()-interval '7 days' ORDER BY q.id DESC LIMIT 25`, co)
	q("hours", `SELECT h AS at,(SELECT count(*) FROM calls k WHERE k.started_at>=h AND k.started_at<h+interval '1 hour' AND ($1=0 OR k.company_id=$1)) AS calls,(SELECT count(*) FROM calls k WHERE k.started_at>=h AND k.started_at<h+interval '1 hour' AND k.result='failed' AND ($1=0 OR k.company_id=$1)) AS failed,
		(SELECT round(avg(mos),2)::float8 FROM call_quality q WHERE q.at>=h AND q.at<h+interval '1 hour' AND ($1=0 OR q.company_id=$1)) AS mos FROM generate_series(date_trunc('hour',now())-interval '23 hours',date_trunc('hour',now()),interval '1 hour') h ORDER BY h`, co)
	if err != nil {
		return nil, err
	}
	fs := []M{}
	json.Unmarshal(out["failures"].(json.RawMessage), &fs)
	for _, f := range fs {
		if n, ok := f["hangup_cause"].(float64); ok && f["result"] != "no_balance" {
			f["reason"] = pbx.CauseWords(int(n))
		}
	}
	out["failures"] = fs
	return out, nil
}

var formatting = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "", "/", "")

func dialable(n string) string { return formatting.Replace(strings.TrimSpace(n)) }

func sentence(t string) string {
	if t == "" {
		return t
	}
	return strings.TrimSuffix(strings.ToUpper(t[:1])+t[1:], ".") + "."
}

// healthRoute explains which way a call would take, without calling.
func (s *Server) healthRoute(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Company int64  `json:"company_id"`
		Number  string `json:"number"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if id.Company != 0 {
		in.Company = id.Company
	}
	if in.Company == 0 {
		return nil, badField("company_id", "Choose a company.")
	}
	out, err := s.PBX.TryRoute(r.Context(), in.Company, dialable(in.Number))
	if err != nil {
		return nil, badField("number", "Enter a phone number.")
	}
	return out, nil
}

// healthCall makes a real call over one trunk.
func (s *Server) healthCall(r *http.Request, id *Ident) (any, error) {
	var in struct {
		Trunk  int64  `json:"trunk_id"`
		Number string `json:"number"`
		Caller string `json:"caller_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if id.Company != 0 {
		err := s.tenant(r, id, func(tx pgx.Tx) error {
			var ok bool
			return tx.QueryRow(r.Context(), "SELECT true FROM trunks WHERE id=$1", in.Trunk).Scan(&ok)
		})
		if err != nil {
			return nil, notFound()
		}
		in.Caller = "" // the caller ID of the trunk, so nobody can pretend to be someone else
	}
	s.audit(r, id, "test_call", "trunks", in.Trunk, M{"number": in.Number})
	res, err := s.PBX.TestCall(r.Context(), id.Company, in.Trunk, dialable(in.Number), dialable(in.Caller))
	if errors.Is(err, pbx.ErrOffline) || errors.Is(err, pbx.ErrBalance) {
		return nil, s.pbxErr(err)
	}
	if err != nil {
		return nil, badField("number", sentence(err.Error()))
	}
	return res, nil
}

func (s *Server) healthEndLines(r *http.Request, id *Ident) (any, error) {
	n := s.PBX.EndStray(r.Context())
	s.audit(r, id, "end_lines", "asterisk", 0, M{"lines": n})
	return M{"ended": n}, nil
}

// liveQueues shows Asterisk's own queues of all companies, and its last log entries.
func (s *Server) liveQueues(r *http.Request, id *Ident) (any, error) {
	qs, err := s.PBX.LiveQueues(r.Context(), 0)
	if err != nil {
		return nil, bad("Asterisk's queues do not answer: " + err.Error())
	}
	log, err := db.List(r.Context(), s.DB.Sys, "SELECT l.id,l.at,l.event,l.call_id,coalesce(q.name,'') AS queue,coalesce(c.name,'') AS company,coalesce(u.name,'') AS agent,concat_ws(' | ',nullif(l.data1,''),nullif(l.data2,''),nullif(l.data3,''),nullif(l.data4,'')) AS data FROM queue_log l LEFT JOIN queues q ON q.id=l.queue_id LEFT JOIN companies c ON c.id=l.company_id LEFT JOIN users u ON u.id=l.user_id ORDER BY l.id DESC LIMIT 60")
	if err != nil {
		return nil, err
	}
	return M{"queues": qs, "log": log}, nil
}

func (s *Server) queueAction(r *http.Request, id *Ident) (any, error) {
	var in struct{ Op, Queue, Channel string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if err := s.PBX.QueueAction(r.Context(), in.Op, in.Queue, in.Channel); err != nil {
		return nil, bad(err.Error())
	}
	s.audit(r, id, "queue_"+in.Op, "asterisk", 0, M{"queue": in.Queue})
	return M{"ok": true}, nil
}
