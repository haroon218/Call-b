package api

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// An administrator of the platform is a guest in a company: inside only while the company allows it, and every visit is written down.

// entry says how somebody of the platform may be inside a company now.
type entry struct {
	Why    string // allowed, emergency, always, free or new; empty: not at all
	Level  string // look or change
	Until  *time.Time
	Access int64
	Mods   []string
}

// seller is the reseller that wants to come in; 0 is the platform. What a company allows one of them does not open the door for the other.
func (s *Server) entryOf(ctx context.Context, company, seller int64) (*entry, error) {
	e := &entry{Level: "change"}
	var rule, own, level *string
	var used, emergency bool
	var until *time.Time
	err := s.DB.Sys.QueryRow(ctx, `SELECT c.modules,p.entry,h.entry,EXISTS(SELECT 1 FROM users u WHERE u.company_id=c.id AND u.client_id IS NULL AND u.last_login_at IS NOT NULL),coalesce(a.id,0),a.level,a.until,coalesce(a.emergency,false)
		FROM companies c CROSS JOIN prov_platform p LEFT JOIN prov_setup h ON h.company_id=c.id LEFT JOIN prov_access a ON a.company_id=c.id AND a.state='live' AND a.until>now() AND coalesce(a.reseller_id,0)=$2 WHERE c.id=$1`, company, seller).
		Scan(&e.Mods, &rule, &own, &used, &e.Access, &level, &until, &emergency)
	if db.NotFound(err) {
		return nil, notFound()
	} else if err != nil {
		return nil, err
	}
	switch {
	case *rule == "free" && seller == 0:
		e.Why, e.Access = "free", 0
	case own != nil && *own == "always":
		e.Why, e.Access = "always", 0
	case !used: // nobody of the company has signed in yet: the platform sets it up
		e.Why, e.Access = "new", 0
	case e.Access != 0:
		e.Why, e.Level, e.Until = "allowed", *level, until
		if emergency {
			e.Why = "emergency"
		}
	}
	return e, nil
}

var errEntry = &Err{403, "need_access", "This company has to allow it first. Ask for access on its page.", ""}

// letIn puts somebody of the platform into a company, or refuses.
func (s *Server) letIn(ctx context.Context, id *Ident, company, seller int64) error {
	e, err := s.entryOf(ctx, company, seller)
	if err != nil {
		return err
	}
	if e.Why == "" {
		return errEntry
	}
	id.Company, id.Modules, id.guest, id.partner = company, set(e.Mods), e, seller
	return s.visit(ctx, id)
}

// visit writes down who was inside and how long. After half an hour without a request it is a new visit.
func (s *Server) visit(ctx context.Context, id *Ident) error {
	key := itoa(id.User) + ":" + itoa(id.Company) + ":" + itoa(id.guest.Access)
	if at, ok := s.visits.Load(key); ok && time.Since(at.(time.Time)) < 20*time.Second {
		return nil
	}
	e := id.guest
	tag, err := s.DB.Sys.Exec(ctx, `UPDATE prov_visits SET last_at=now() WHERE id=(SELECT id FROM prov_visits WHERE company_id=$1 AND user_id=$2 AND access_id IS NOT DISTINCT FROM nullif($3::bigint,0) AND level=$4 ORDER BY id DESC LIMIT 1) AND NOT over AND last_at>now()-interval '30 minutes'`, id.Company, id.User, e.Access, e.Level)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = s.DB.Sys.Exec(ctx, "INSERT INTO prov_visits(company_id,access_id,user_id,name,why,level,reseller_id) VALUES($1,nullif($2::bigint,0),$3,$4,$5,$6,nullif($7::bigint,0))", id.Company, e.Access, id.User, id.Name, e.Why, e.Level, id.partner)
		if s.Hub != nil {
			s.Hub.ToPerm(id.Company, accessPerm, "changed", M{"res": "provider_access"})
		}
	}
	if err == nil {
		s.visits.Store(key, time.Now())
	}
	return err
}

// justReads are requests that are sent like a change but only show something, or are about the guest alone.
var justReads = regexp.MustCompile(`^POST /api/(.*/(preview|count|seen)|report-run|flows/check|outreach-check|outreach-preview|own-reports/\{id\}/look)$|^[A-Z]+ /api/me(/|$)`)

// mayChange refuses changes of a guest who may only look.
func (id *Ident) mayChange(pattern, perm string) error {
	if id.guest == nil || id.guest.Level != "look" || perm == "super" || strings.HasPrefix(pattern, "GET ") || justReads.MatchString(pattern) {
		return nil
	}
	return &Err{403, "only_look", "The company lets you look, but not change anything.", ""}
}

// sendHome closes the panels of the platform inside a company, at the moment its permission ends.
func (s *Server) sendHome(company int64) {
	if _, err := s.DB.Sys.Exec(context.Background(), "UPDATE prov_visits SET over=true WHERE company_id=$1 AND NOT over", company); err != nil {
		slog.Error("provider access", "err", err)
	}
	s.visits.Range(func(k, _ any) bool {
		if strings.Contains(k.(string), ":"+itoa(company)+":") {
			s.visits.Delete(k)
		}
		return true
	})
	if s.Hub != nil {
		s.Hub.DropGuests(company)
	}
}

// accessTick ends what was allowed until now, and forgets questions that nobody answered for a month.
func (s *Server) accessTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE prov_access SET state='over',ended_at=until WHERE state='live' AND until<=now() RETURNING company_id")
	if err != nil {
		slog.Error("provider access", "err", err)
		return
	}
	l, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, c := range l {
		s.sendHome(c)
		s.Hub.ToPerm(c, accessPerm, "changed", M{"res": "provider_access"})
	}
	s.DB.Sys.Exec(ctx, "UPDATE prov_access SET state='withdrawn',ended_at=now() WHERE state='asked' AND at<now()-interval '30 days'")
	s.helpSweep(ctx)
}

// tellAccess reaches the people of a company who decide about it.
func (s *Server) tellAccess(ctx context.Context, company int64, text, more string) {
	for _, u := range s.withPerm(ctx, company, accessPerm) {
		s.tellOne(ctx, company, u, text, more, "Open the page", "/provider-access")
	}
}

type accessAsk struct {
	Level    string `json:"level"`
	Hours    int    `json:"hours"`
	Reason   string `json:"reason"`
	Answer   string `json:"answer"`
	Password string `json:"password"`
	Request  int64  `json:"request_id"`
}

func (a *accessAsk) check() error {
	if a.Level != "look" && a.Level != "change" {
		return badField("level", "Choose whether looking is enough.")
	}
	if a.Hours < 1 || a.Hours > 720 {
		return badField("hours", "Between one hour and 30 days.")
	}
	a.Reason, a.Answer = cutRunes(strings.TrimSpace(clean(a.Reason)), 1000), cutRunes(strings.TrimSpace(clean(a.Answer)), 1000)
	return nil
}

const accessCols = "SELECT a.id,a.state,a.level,a.hours,a.reason,a.emergency,a.asked_name,a.at,a.decided_name,a.decided_at,a.answer,CASE WHEN a.state='live' OR a.ended_at IS NULL THEN a.until ELSE a.ended_at END AS until,a.ended_name,a.ended_at,a.request_id,(SELECT subject FROM prov_requests r WHERE r.id=a.request_id) AS request FROM prov_access a WHERE a.company_id=$1 "

func hoursText(h int) string {
	if h%24 == 0 {
		return counted(h/24, "day")
	}
	return counted(h, "hour")
}

func counted(n int, one string) string {
	if n == 1 {
		return "one " + one
	}
	return itoa(int64(n)) + " " + one + "s"
}

func levelText(l string) string {
	return map[string]string{"look": "look, but change nothing", "change": "look and make changes"}[l]
}

// accessList is what both sides see: now, before, and the visits with the number of changes. A provider sees its own, the company (-1) all.
func (s *Server) accessList(ctx context.Context, company, seller int64, out M) (err error) {
	if out["rows"], err = db.List(ctx, s.DB.Sys, accessCols+"AND $2::bigint IN (-1,coalesce(a.reseller_id,0)) ORDER BY a.id DESC LIMIT 50", company, seller); err != nil {
		return
	}
	out["visits"], err = db.List(ctx, s.DB.Sys, `SELECT v.id,v.name,v.why,v.level,v.at,v.last_at,NOT v.over AND v.last_at>now()-interval '1 minute' AS here,
		(SELECT count(*) FROM audit_logs l WHERE l.company_id=v.company_id AND l.user_id=v.user_id AND l.created_at BETWEEN v.at AND v.last_at+interval '1 minute' AND l.action<>'opened_company') AS changes FROM prov_visits v WHERE v.company_id=$1 AND $2::bigint IN (-1,coalesce(v.reseller_id,0)) ORDER BY v.id DESC LIMIT 50`, company, seller)
	return
}

func (s *Server) entryRoutes() {
	h := s.handle
	refuse := func(id *Ident) error { // a guest does not decide about guests
		if id.outside() {
			return &Err{403, "forbidden", "Only the company itself decides about this.", ""}
		}
		return nil
	}
	h("GET /api/provider-access", accessPerm, func(r *http.Request, id *Ident) (any, error) {
		out := M{}
		var rule, own string
		if err := s.DB.Sys.QueryRow(r.Context(), "SELECT entry,coalesce((SELECT entry FROM prov_setup WHERE company_id=$1),'ask') FROM prov_platform", id.Company).Scan(&rule, &own); err != nil {
			return nil, err
		}
		out["rule"], out["entry"] = rule, own
		out["by"] = s.brand(r.Context(), s.sellerOf(r.Context(), id.Company)).Customer
		return out, s.accessList(r.Context(), id.Company, -1, out)
	})
	h("PUT /api/provider-access", accessPerm, func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Entry string }
		if err := refuse(id); err != nil {
			return nil, err
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Entry != "ask" && in.Entry != "always" {
			return nil, badField("entry", "Choose how your provider comes in.")
		}
		if _, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO prov_setup(company_id,entry) VALUES($1,$2) ON CONFLICT(company_id) DO UPDATE SET entry=$2", id.Company, in.Entry); err != nil {
			return nil, err
		}
		s.audit(r, id, "changed", "provider_access", nil, M{"entry": in.Entry})
		s.sendHome(id.Company)
		return in, nil
	})
	// Before anybody asked: the company opens the door by itself.
	h("POST /api/provider-access", accessPerm, func(r *http.Request, id *Ident) (any, error) {
		var in accessAsk
		if err := refuse(id); err != nil {
			return nil, err
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := in.check(); err != nil {
			return nil, err
		}
		err := s.allowAccess(r, id, 0, &in)
		return nil, err
	})
	h("POST /api/provider-access/{id}/{do}", accessPerm, func(r *http.Request, id *Ident) (any, error) {
		if err := refuse(id); err != nil {
			return nil, err
		}
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in accessAsk
		if err = body(r, &in); err != nil {
			return nil, err
		}
		switch r.PathValue("do") {
		case "allow":
			if err = in.check(); err != nil {
				return nil, err
			}
			return nil, s.allowAccess(r, id, n, &in)
		case "refuse":
			in.Answer = cutRunes(strings.TrimSpace(clean(in.Answer)), 1000)
			var by *int64
			var seller int64
			if err = s.DB.Sys.QueryRow(r.Context(), "UPDATE prov_access SET state='refused',decided_by=$3,decided_name=$4,decided_at=now(),ended_at=now(),answer=$5 WHERE id=$1 AND company_id=$2 AND state='asked' RETURNING asked_by,coalesce(reseller_id,0)", n, id.Company, id.User, id.Name, in.Answer).Scan(&by, &seller); err != nil {
				return nil, gone(err)
			}
			s.audit(r, id, "refused", "provider_access", n, nil)
			s.tellProvider(r.Context(), by, seller, id.Company, "does not allow access now.", in.Answer, "/platform/companies/"+itoa(id.Company))
		case "end":
			var by *int64
			if err = s.DB.Sys.QueryRow(r.Context(), "UPDATE prov_access SET state='over',ended_at=now(),ended_name=$3 WHERE id=$1 AND company_id=$2 AND state='live' RETURNING asked_by", n, id.Company, id.Name).Scan(&by); err != nil {
				return nil, gone(err)
			}
			s.audit(r, id, "ended", "provider_access", n, nil)
			s.sendHome(id.Company)
		default:
			return nil, notFound()
		}
		s.Hub.ToPerm(id.Company, accessPerm, "changed", M{"res": "provider_access"})
		return nil, nil
	})

	s.both("GET /companies/{id}/entry", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		e, err := s.entryOf(r.Context(), n, id.seller())
		if err != nil {
			return nil, err
		}
		out := M{"why": e.Why, "level": e.Level, "until": e.Until}
		var emergency bool
		if err = s.DB.Sys.QueryRow(r.Context(), "SELECT emergency FROM prov_platform").Scan(&emergency); err != nil {
			return nil, err
		}
		out["emergency"] = emergency && id.seller() == 0
		out["deciders"], err = db.List(r.Context(), s.DB.Sys, "SELECT u.name FROM users u JOIN roles r ON r.id=u.role_id WHERE u.company_id=$1 AND u.status='active' AND $2=ANY(r.permissions) ORDER BY u.last_login_at DESC NULLS LAST LIMIT 5", n, accessPerm)
		if err != nil {
			return nil, err
		}
		return out, s.accessList(r.Context(), n, id.seller(), out)
	})
	s.both("POST /companies/{id}/entry/{do}", s.entryDo)
}

// gone: somebody else decided in the meantime.
func gone(err error) error {
	if db.NotFound(err) {
		return conflict("This is no longer open. Load the page again.")
	}
	return err
}

// allowAccess opens the door for a time. What was open before ends with it.
func (s *Server) allowAccess(r *http.Request, id *Ident, n int64, in *accessAsk) error {
	ctx := r.Context()
	var by *int64
	var seller int64
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT coalesce((SELECT CASE WHEN r.may_enter THEN r.company_id END FROM resellers r WHERE r.company_id=c.reseller_id),0) FROM companies c WHERE id=$1 FOR UPDATE", id.Company).Scan(&seller); err != nil {
			return err
		}
		if n != 0 {
			if err := tx.QueryRow(ctx, "SELECT coalesce(reseller_id,0) FROM prov_access WHERE id=$1 AND company_id=$2", n, id.Company).Scan(&seller); err != nil {
				return gone(err)
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE prov_access SET state='over',ended_at=now(),ended_name=$2 WHERE company_id=$1 AND state='live' AND coalesce(reseller_id,0)=$3", id.Company, id.Name, seller); err != nil {
			return err
		}
		if n == 0 {
			return tx.QueryRow(ctx, `INSERT INTO prov_access(company_id,state,level,hours,reason,decided_by,decided_name,decided_at,until,reseller_id,request_id) VALUES($1,'live',$2,$3,$4,$5,$6,now(),now()+make_interval(hours=>$3),nullif($8::bigint,0),
				(SELECT id FROM prov_requests WHERE id=$7 AND company_id=$1)) RETURNING id`, id.Company, in.Level, in.Hours, in.Reason, id.User, id.Name, in.Request, seller).Scan(&n)
		}
		return gone(tx.QueryRow(ctx, "UPDATE prov_access SET state='live',level=$3,hours=$4,answer=$5,decided_by=$6,decided_name=$7,decided_at=now(),until=now()+make_interval(hours=>$4) WHERE id=$1 AND company_id=$2 AND state='asked' RETURNING asked_by",
			n, id.Company, in.Level, in.Hours, in.Answer, id.User, id.Name).Scan(&by))
	})
	if err != nil {
		return err
	}
	s.audit(r, id, "allowed", "provider_access", n, M{"level": in.Level, "hours": in.Hours})
	s.sendHome(id.Company) // with other rights, they come in again
	s.Hub.ToPerm(id.Company, accessPerm, "changed", M{"res": "provider_access"})
	s.tellProvider(ctx, by, seller, id.Company, "lets you in for "+hoursText(in.Hours)+": you may "+levelText(in.Level)+".", in.Answer, "/platform/companies/"+itoa(id.Company))
	return nil
}

func (s *Server) entryDo(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	seller := id.seller()
	e, err := s.entryOf(ctx, n, seller)
	if err != nil {
		return nil, err
	}
	var in accessAsk
	if err = body(r, &in); err != nil {
		return nil, err
	}
	co := *id
	co.Company = n
	do := r.PathValue("do")
	switch do {
	case "ask", "emergency":
		if do == "emergency" {
			in.Level, in.Hours = "change", 1
		}
		if err = in.check(); err != nil {
			return nil, err
		}
		if in.Reason == "" {
			return nil, badField("reason", "Say why. The company reads it.")
		}
		if e.Why != "" && !(do == "ask" && e.Why == "allowed") { // more time or more rights can be asked for
			return nil, conflict("The door is open already.")
		}
	}
	switch do {
	case "ask":
		if len(s.withPerm(ctx, n, accessPerm)) == 0 {
			return nil, conflict("Nobody in this company may decide about it. Only the emergency entry is left.")
		}
		var a int64
		err = s.DB.Sys.QueryRow(ctx, `INSERT INTO prov_access(company_id,state,level,hours,reason,asked_by,asked_name,reseller_id,request_id) VALUES($1,'asked',$2,$3,$4,$5,$6,nullif($8::bigint,0),(SELECT id FROM prov_requests WHERE id=$7 AND company_id=$1)) RETURNING id`, n, in.Level, in.Hours, in.Reason, id.User, id.Name, in.Request, seller).Scan(&a)
		if dup(err) {
			return nil, conflict("The company was asked already. Take that question back first.")
		} else if err != nil {
			return nil, err
		}
		s.audit(r, &co, "asked", "provider_access", a, M{"level": in.Level, "hours": in.Hours, "reason": in.Reason})
		s.tellAccess(ctx, n, id.Name+" of your provider asks to come into your account for "+hoursText(in.Hours)+".", "They would "+levelText(in.Level)+". Reason: "+in.Reason)
	case "emergency":
		var on bool
		if err = s.DB.Sys.QueryRow(ctx, "SELECT emergency FROM prov_platform").Scan(&on); err != nil {
			return nil, err
		}
		if !on || seller != 0 {
			return nil, forbidden()
		}
		if err = s.askPassword(r, id, in.Password); err != nil {
			return nil, err
		}
		if _, err = s.DB.Sys.Exec(ctx, "UPDATE prov_access SET state='over',ended_at=until WHERE company_id=$1 AND state='live' AND until<=now() AND reseller_id IS NULL", n); err != nil {
			return nil, err
		}
		var a int64
		if err = s.DB.Sys.QueryRow(ctx, "INSERT INTO prov_access(company_id,state,level,hours,reason,emergency,asked_by,asked_name,until,request_id) VALUES($1,'live','change',1,$2,true,$3,$4,now()+interval '1 hour',(SELECT id FROM prov_requests WHERE id=$5 AND company_id=$1)) RETURNING id", n, in.Reason, id.User, id.Name, in.Request).Scan(&a); err != nil {
			return nil, err
		}
		s.audit(r, &co, "emergency_entry", "provider_access", a, M{"reason": in.Reason})
		s.tellAccess(ctx, n, id.Name+" of your provider came into your account without asking, for one hour.", "Reason: "+in.Reason+" You can end it at once, and you see there what was done.")
	case "withdraw", "end":
		to, from := "withdrawn", "asked"
		if do == "end" {
			to, from = "over", "live"
		}
		tag, err := s.DB.Sys.Exec(ctx, "UPDATE prov_access SET state=$3,ended_at=now(),ended_name=$4 WHERE company_id=$1 AND state=$2 AND coalesce(reseller_id,0)=$5", n, from, to, id.Name, seller)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, conflict("This is no longer open. Load the page again.")
		}
		s.audit(r, &co, map[string]string{"withdraw": "withdrew", "end": "ended"}[do], "provider_access", nil, nil)
		s.sendHome(n)
	default:
		return nil, notFound()
	}
	s.Hub.ToPerm(n, accessPerm, "changed", M{"res": "provider_access"})
	return nil, nil
}
