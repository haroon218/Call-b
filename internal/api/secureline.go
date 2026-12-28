package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/haroon218/call-b/internal/safe"
	"github.com/jackc/pgx/v5"
)

// ── encrypted lines to carriers ──

// trunkSaved writes a trunk for Asterisk, with the encrypted line it needs, and knocks at the carrier.
func (s *Server) trunkSaved(ctx context.Context, id int64) error {
	if _, err := provision.TrunkLine(ctx, s.DB.Sys, s.Cfg, id); err != nil {
		return err
	}
	if err := provision.Trunk(ctx, s.DB.Sys, s.Box, id); err != nil {
		return err
	}
	go func() {
		defer safe.Catch()
		ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		s.trunkCheck(ctx, id)
	}()
	return nil
}

// trunkCheck connects to the encrypted port of a carrier and keeps what it finds.
func (s *Server) trunkCheck(ctx context.Context, id int64) (M, error) {
	var host, ca string
	var port int
	var company *int64
	if err := s.DB.Sys.QueryRow(ctx, "SELECT host,port,ca,company_id FROM trunks WHERE id=$1 AND kind='sip' AND transport='transport-tls'", id).Scan(&host, &port, &ca, &company); err != nil {
		s.DB.Sys.Exec(ctx, "UPDATE trunks SET tls_ok=NULL,tls_problem='',tls_issuer='',tls_until=NULL,tls_at=NULL WHERE id=$1 AND tls_at IS NOT NULL", id)
		return nil, conflict("This connection is not encrypted.")
	}
	dial := (&net.Dialer{}).DialContext
	if company != nil { // a company must not use this to look around in our own network
		dial = s.Out.Dial
	}
	x, err := provision.TryCarrier(ctx, s.Cfg, dial, host, port, ca)
	if err != nil {
		_, e := s.DB.Sys.Exec(ctx, "UPDATE trunks SET tls_ok=false,tls_problem=$2,tls_issuer='',tls_until=NULL,tls_at=now() WHERE id=$1", id, err.Error())
		return M{"ok": false, "why": err.Error()}, e
	}
	_, err = s.DB.Sys.Exec(ctx, "UPDATE trunks SET tls_ok=true,tls_problem='',tls_issuer=$2,tls_until=$3,tls_at=now() WHERE id=$1", id, x.Issuer, x.Until)
	return M{"ok": true, "issuer": x.Issuer, "until": x.Until, "version": x.Version, "names": x.Names}, err
}

// trunkTick looks at every encrypted line now and then, so that a certificate which ends does not come as a surprise.
func (s *Server) trunkTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT id FROM trunks WHERE enabled AND kind='sip' AND transport='transport-tls' AND (tls_at IS NULL OR tls_at<now()-CASE WHEN tls_ok THEN interval '6 hours' ELSE interval '30 minutes' END) ORDER BY tls_at NULLS FIRST LIMIT 50")
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		s.trunkCheck(ctx, id)
	}
}

// trunksToLine moves the carriers to the encrypted line of the platform, once that has a certificate.
func (s *Server) trunksToLine(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "SELECT t.id FROM trunks t JOIN ps_endpoints e ON e.id=t.endpoint_id AND e.transport='transport-tls-out' WHERE t.kind='sip' AND t.transport='transport-tls' AND t.ca=''")
	if err != nil {
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		if err = provision.Trunk(ctx, s.DB.Sys, s.Box, id); err != nil {
			slog.Error("trunk", "id", id, "err", err)
		}
	}
	if len(ids) > 0 && s.PBX != nil {
		s.PBX.Changed("trunks", 0)
	}
}

func (s *Server) trunkTLS(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var ok bool
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM trunks WHERE id=$1 AND kind='sip' AND coalesce(company_id,0)=$2", n, id.Company).Scan(&ok); err != nil {
		return nil, notFound()
	}
	if !s.limits.ok("tls:"+itoa(id.Company), 20, 5*time.Minute) {
		return nil, &Err{429, "slow_down", "Too many checks. Wait a few minutes.", ""}
	}
	out, err := s.trunkCheck(r.Context(), n)
	return out, err
}

// ── recordings that pause for card details ──

func (s *Server) recRules(r *http.Request, id *Ident) (any, error) {
	return s.PBX.RecordRules(r.Context(), id.Company), nil
}

func (s *Server) recRulesSet(r *http.Request, id *Ident) (any, error) {
	in := s.PBX.RecordRules(r.Context(), id.Company)
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Max < 15 || in.Max > 900 {
		return nil, badField("max_seconds", "Enter between 15 and 900 seconds.")
	}
	pages := []string{}
	for _, p := range in.Pages {
		if p = cutRunes(strings.TrimSpace(p), 200); p != "" && !slices.Contains(pages, p) {
			if strings.Trim(p, "*/") == "" {
				return nil, badField("pages", "This would pause on every page. Enter a part of the address, such as /checkout.")
			}
			pages = append(pages, p)
		}
	}
	if in.Pages = pages; len(pages) > 30 {
		return nil, badField("pages", "At most 30 pages.")
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "INSERT INTO recording_rules(company_id,pause,stop,max_seconds,quiet,card_fields,pages) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(company_id) DO UPDATE SET pause=$2,stop=$3,max_seconds=$4,quiet=$5,card_fields=$6,pages=$7",
			id.Company, in.Pause, in.Stop, in.Max, in.Quiet, in.Fields, in.Pages)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.Hub.ToPerm(id.Company, "agent.use", "desk", M{})
	s.audit(r, id, "changed", "recording_rules", "", in)
	return in, nil
}

// recPauses lists the pauses, newest first, with the ones that a person should look at.
func (s *Server) recPauses(r *http.Request, id *Ident) (any, error) {
	q := r.URL.Query()
	sp, out := s.span(r, id), M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		where, args := "p.started_at>=$1 AND p.started_at<$2 AND ($3=0 OR p.user_id=$3) AND ($4='' OR p.how=$4) AND (NOT $5 OR p.ended_by='limit')", []any{sp.from, sp.to, atoi(q.Get("user")), q.Get("how"), q.Get("limit") == "1"}
		if out["totals"], err = db.One(ctx, tx, "SELECT count(*) AS pauses,count(DISTINCT p.call_id) AS calls,coalesce(round(avg(extract(epoch FROM p.ended_at-p.started_at)))::int,0) AS seconds,count(*) FILTER (WHERE p.ended_by='limit') AS limits,count(*) FILTER (WHERE p.how='page') AS pages FROM recording_pauses p WHERE "+where, args...); err != nil {
			return
		}
		out["rows"], err = db.List(ctx, tx, `SELECT p.id,p.call_id,p.how,p.started_at,p.ended_at,p.ended_by,extract(epoch FROM p.ended_at-p.started_at)::int AS seconds,u.name AS agent,c.direction,CASE WHEN c.direction='outbound' THEN c.to_number ELSE c.from_number END AS phone,k.name AS contact,x.name AS queue
			FROM recording_pauses p JOIN calls c ON c.id=p.call_id LEFT JOIN users u ON u.id=p.user_id LEFT JOIN contacts k ON k.id=c.contact_id LEFT JOIN queues x ON x.id=c.queue_id WHERE `+where+` ORDER BY p.started_at DESC LIMIT 300`, args...)
		return
	})
	return out, err
}

// v1Recording pauses the recording of a live call from other software, for example while a payment page is open there.
func (s *Server) v1Recording(r *http.Request, k *apiKey) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Action string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	op := map[string]string{"pause": "rec_pause", "resume": "rec_resume"}[in.Action]
	if op == "" {
		return nil, badField("action", "Send pause or resume.")
	}
	var there bool
	if err = s.DB.Sys.QueryRow(r.Context(), "SELECT true FROM calls WHERE id=$1 AND company_id=$2", n, k.Company).Scan(&there); err != nil {
		return nil, notFound()
	}
	return nil, s.pbxErr(s.PBX.Act(k.Company, n, 0, op, pbx.Dest{How: "api"}, true))
}

// ── numbers that somebody said, silenced in the recording ──

// silence makes parts of a recording silent, in milliseconds. The file keeps its length and its kind.
func silence(ctx context.Context, path string, spans [][2]int) error {
	if len(spans) == 0 {
		return nil
	}
	f, at, done, err := phoneWAV(ctx, path)
	if err != nil {
		return err
	}
	own := f.Name() == path
	done()
	if own {
		w, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer w.Close()
		st, err := w.Stat()
		if err != nil {
			return err
		}
		for _, x := range spans {
			from, to := at+int64(max(x[0], 0))*phoneRate/1000*2, min(at+int64(max(x[1], 0))*phoneRate/1000*2, st.Size())
			if to > from {
				if _, err = w.WriteAt(make([]byte, to-from), from); err != nil {
					return err
				}
			}
		}
		return w.Sync()
	}
	cond := []string{}
	for _, x := range spans {
		cond = append(cond, "between(t,"+strconv.FormatFloat(float64(max(x[0], 0))/1000, 'f', 3, 64)+","+strconv.FormatFloat(float64(x[1])/1000, 'f', 3, 64)+")")
	}
	tmp := strings.TrimSuffix(path, filepath.Ext(path)) + "-quiet" + filepath.Ext(path)
	ctx, stop := context.WithTimeout(ctx, 3*time.Minute)
	defer stop()
	if b, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file", "-i", path, "-vn", "-af", "volume=enable='"+strings.Join(cond, "+")+"':volume=0", tmp).CombinedOutput(); err != nil {
		os.Remove(tmp)
		slog.Warn("silence", "err", err, "out", string(b))
		return err
	}
	return os.Rename(tmp, path)
}

// hideSound silences the numbers of a call in its recording and marks the places for the player.
func (s *Server) hideSound(ctx context.Context, rec int64, path string, spans [][2]int) {
	if len(spans) == 0 {
		return
	}
	if err := silence(ctx, path, spans); err != nil {
		slog.Error("numbers stay in the recording", "recording", rec, "err", err)
		s.DB.Sys.Exec(ctx, "INSERT INTO call_events(company_id,call_id,type,detail) SELECT company_id,call_id,'numbers_not_silenced','{}' FROM recordings WHERE id=$1", rec)
		return
	}
	l := [][3]any{}
	for _, x := range spans {
		l = append(l, [3]any{float64(max(x[0], 0)/100) / 10, float64(x[1]/100) / 10, "number"})
	}
	b, _ := json.Marshal(l)
	s.DB.Sys.Exec(ctx, "UPDATE recordings SET gaps=(SELECT coalesce(jsonb_agg(g ORDER BY (g->>0)::numeric),'[]') FROM (SELECT g FROM jsonb_array_elements(gaps) g WHERE g->>2<>'number' UNION ALL SELECT g FROM jsonb_array_elements($2::jsonb) g) x) WHERE id=$1", rec, b)
}
