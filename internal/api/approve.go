package api

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
)

// Approval: a campaign, a broadcast or a post waits until somebody who may approve has seen it. After a change it needs a new approval.

// checkSQL reads the name of a thing, how many people it goes to, and a print of everything that the approval is about.
var checkSQL = map[string]string{
	"campaign":  `SELECT name,0,md5(concat_ws('|',channel,content::text,segment_id,everyone,topic_id,coupon_id,past_limit,again_of,repeat)) FROM outreach WHERE id=$1 AND company_id=$2`,
	"broadcast": `SELECT name,(SELECT count(*)::int FROM wa_recipients r WHERE r.broadcast_id=b.id),md5(concat_ws('|',account_id,template_id,variables::text,template_b_id,variables_b::text,segment_id,topic_id)) FROM wa_broadcasts b WHERE id=$1 AND company_id=$2`,
	"post":      `SELECT coalesce(nullif(left(body,90),''),'A '||kind),0,md5(concat_ws('|',kind,body,link,files::text,first_comment,(SELECT string_agg(coalesce(t.account_id::text,'c'||t.channel_id||t.options::text)||coalesce(t.body,''),'|' ORDER BY t.account_id,t.channel_id) FROM post_targets t WHERE t.post_id=p.id))) FROM posts p WHERE id=$1 AND company_id=$2`,
	"article":   `SELECT coalesce(nullif(coalesce(next->>'name',name),''),'An article'),0,md5(CASE WHEN next IS NOT NULL THEN next::text ELSE to_jsonb(ROW(name,slug,summary,body,picture,picture_alt,author_id,topic_id,tags,lang,twin_id,word,seo_title,seo_about,first_url,hidden,form_id,no_form))::text END||coalesce(extract(epoch FROM publish_at)::text,'')) FROM blog_posts WHERE id=$1 AND company_id=$2`,
}

func (s *Server) printOf(ctx context.Context, company int64, kind string, ref int64) (name string, people int, print string, err error) {
	err = s.DB.Sys.QueryRow(ctx, checkSQL[kind], ref, company).Scan(&name, &people, &print)
	return
}

// peopleOf counts who gets it, for the limit of the approval.
func (s *Server) peopleOf(ctx context.Context, company int64, kind string, ref int64) (n int, err error) {
	switch kind {
	case "campaign":
		l, err := s.outreachBy(ctx, "o.id=$1", ref)
		if err != nil || len(l) == 0 {
			return 0, err
		}
		err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
			where, args, err := l[0].who(ctx, tx, 1)
			if err != nil {
				return err
			}
			col, may := addressOf(l[0].Channel)
			return tx.QueryRow(ctx, "SELECT count(DISTINCT "+col+") FROM contacts k WHERE "+may+" AND "+where+l[0].quiet()+l[0].calm()+l[0].wanted(), args...).Scan(&n)
		})
		return n, err
	case "broadcast":
		err = s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
			var seg *int64
			if err := tx.QueryRow(ctx, "SELECT segment_id,(SELECT count(*) FROM wa_recipients r WHERE r.broadcast_id=b.id) FROM wa_broadcasts b WHERE id=$1", ref).Scan(&seg, &n); err != nil || seg == nil {
				return err
			}
			g, err := readSegment(ctx, tx, *seg)
			if err != nil {
				return err
			}
			where, args, err := segmentWhere(g.Match, g.Rules, 1)
			if err != nil {
				return err
			}
			var more int
			err = tx.QueryRow(ctx, "SELECT count(DISTINCT k.phone_norm) FROM contacts k WHERE "+reachable+wantsCast(itoa(ref))+" AND "+where+" AND NOT EXISTS (SELECT 1 FROM wa_recipients r WHERE r.broadcast_id="+itoa(ref)+" AND r.phone=k.phone_norm)", args...).Scan(&more)
			n += more
			return err
		})
	}
	return n, err
}

// askFirst says whether this has to wait for an approval. If so, the question is written down and the people who decide are told.
func (s *Server) askFirst(r *http.Request, id *Ident, kind string, ref int64) (bool, error) {
	ctx := r.Context()
	m, err := s.mktSetupOf(ctx, id.Company)
	if err != nil || !slices.Contains(m.Approve, kind) || id.system || id.Can("marketing.approve") && !m.Two {
		return false, err
	}
	name, people, print, err := s.printOf(ctx, id.Company, kind, ref)
	if err != nil {
		return false, err
	}
	var fine bool
	if s.DB.Sys.QueryRow(ctx, "SELECT state='approved' AND print=$4 FROM mkt_checks WHERE company_id=$1 AND kind=$2 AND ref=$3 ORDER BY id DESC LIMIT 1", id.Company, kind, ref, print).Scan(&fine); fine {
		return false, nil
	}
	if kind != "post" && kind != "article" {
		if people, err = s.peopleOf(ctx, id.Company, kind, ref); err != nil {
			return false, err
		}
		if people < m.From {
			return false, nil
		}
	}
	bosses := s.whoMay(ctx, id.Company, []string{"marketing.approve"}, id.User)
	if len(bosses) == 0 {
		return false, conflict("This needs an approval, but nobody else may approve it. An administrator can change that under Roles or Approvals.")
	}
	if _, err = s.DB.Sys.Exec(ctx, `INSERT INTO mkt_checks(company_id,kind,ref,name,people,print,asked_by) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (company_id,kind,ref) WHERE state='waiting' DO UPDATE SET name=$4,people=$5,print=$6,asked_by=$7,asked_at=now()`, id.Company, kind, ref, name, people, print, null(id.User)); err != nil {
		return false, err
	}
	s.audit(r, id, "asked for approval", map[string]string{"campaign": "outreach", "broadcast": "wa_broadcasts", "post": "posts", "article": "blog_posts"}[kind], ref, M{"name": name})
	s.tellPeople(ctx, id.Company, bosses, "plan", first(id.Name, "Somebody")+" asks you to approve “"+name+"”", "Look at it", "/approvals")
	s.Emit(id.Company, "marketing.check", M{"kind": kind, "id": ref, "name": name, "people": people, "state": "waiting", "by": id.Name})
	s.changed("mkt_checks", id.Company)
	return true, nil
}

// stillFine pauses what was changed after its approval while it was planned or running.
func (h *hook) stillFine(kind, table, on string) error {
	if h.New || h.ID.system {
		return nil
	}
	ctx := h.R.Context()
	m, err := h.S.mktSetupOf(ctx, h.ID.Company)
	if err != nil || !slices.Contains(m.Approve, kind) || h.ID.Can("marketing.approve") && !m.Two {
		return err
	}
	var name, print string
	var people int
	if err = h.Tx.QueryRow(ctx, checkSQL[kind], h.Row, h.ID.Company).Scan(&name, &people, &print); err != nil {
		return err
	}
	_, err = h.Tx.Exec(ctx, "UPDATE "+table+" SET status='paused' WHERE id=$1 AND status IN ("+on+") AND EXISTS (SELECT 1 FROM mkt_checks c WHERE c.kind=$2 AND c.ref=$1 AND c.state='approved') AND (SELECT print FROM mkt_checks c WHERE c.kind=$2 AND c.ref=$1 AND c.state='approved' ORDER BY id DESC LIMIT 1)<>$3", h.Row, kind, print)
	return err
}

const checkCols = `x.id,x.kind,x.ref,x.name,x.people,x.state,x.asked_at,x.note,x.at,x.answer,(SELECT name FROM users u WHERE u.id=x.asked_by) AS asked_by,x.asked_by AS asker,(SELECT name FROM users u WHERE u.id=x.by_id) AS by,CASE x.kind WHEN 'campaign' THEN (SELECT channel FROM outreach WHERE id=x.ref) ELSE x.kind END AS way,CASE x.kind WHEN 'campaign' THEN (SELECT send_at FROM outreach WHERE id=x.ref) WHEN 'broadcast' THEN (SELECT send_at FROM wa_broadcasts WHERE id=x.ref) WHEN 'article' THEN (SELECT publish_at FROM blog_posts WHERE id=x.ref) ELSE (SELECT publish_at FROM posts WHERE id=x.ref) END AS send_at`

func (s *Server) checksShow(r *http.Request, id *Ident) (any, error) {
	m, err := s.mktSetupOf(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	out := M{"setup": m, "may": id.Can("marketing.approve"), "me": id.User}
	return out, s.tenant(r, id, func(tx pgx.Tx) error {
		if out["waiting"], err = db.List(r.Context(), tx, "SELECT "+checkCols+" FROM mkt_checks x WHERE x.state='waiting' ORDER BY x.asked_at"); err != nil {
			return err
		}
		out["done"], err = db.List(r.Context(), tx, "SELECT "+checkCols+" FROM mkt_checks x WHERE x.state<>'waiting' ORDER BY x.id DESC LIMIT 100")
		return err
	})
}

// checkShow is what somebody looks at before the decision, with the print of exactly this.
func (s *Server) checkShow(r *http.Request, id *Ident) (any, error) {
	ctx, n, out := r.Context(), atoi(r.PathValue("id")), M{}
	var c M
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		raw, err := db.One(ctx, tx, "SELECT "+checkCols+" FROM mkt_checks x WHERE x.id=$1", n)
		if err != nil {
			return err
		}
		c = mapsOf(raw)[0]
		out["check"] = c
		q := map[string]string{
			"campaign":  "SELECT o.id,o.channel,o.content,o.coupon_id,o.send_at,o.repeat,o.everyone,o.hold_share,(SELECT name FROM segments g WHERE g.id=o.segment_id) AS segment FROM outreach o WHERE o.id=$1",
			"broadcast": "SELECT b.id,b.send_at,b.variables,b.hold_share,t.name AS template,t.language,t.header,t.body,t.footer,t.buttons,(SELECT name FROM segments g WHERE g.id=b.segment_id) AS segment,(SELECT name FROM meta_accounts a WHERE a.id=b.account_id) AS account FROM wa_broadcasts b JOIN wa_templates t ON t.id=b.template_id WHERE b.id=$1",
			"article":   "SELECT p.id,p.publish_at AS send_at,p.state,p.next IS NOT NULL AS changed,coalesce(p.next->>'name',p.name) AS name,coalesce(p.next->>'summary',p.summary) AS summary,coalesce(p.next->>'body',p.body) AS body,coalesce(p.next->>'picture',p.picture) AS picture FROM blog_posts p WHERE p.id=$1",
			"post":      "SELECT p.id,p.kind,p.body AS text,p.link,p.first_comment,p.publish_at AS send_at," + targetList + "," + fileList + " FROM posts p WHERE p.id=$1",
		}[c["kind"].(string)]
		if out["thing"], err = db.One(ctx, tx, q, toInt(c["ref"])); db.NotFound(err) {
			out["thing"], err = nil, nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	_, _, print, _ := s.printOf(ctx, id.Company, c["kind"].(string), int64(toInt(c["ref"])))
	out["print"] = print
	return out, nil
}

func (s *Server) checkAct(r *http.Request, id *Ident) (any, error) {
	ctx, n, act := r.Context(), atoi(r.PathValue("id")), r.PathValue("act")
	var in struct{ Print, Answer string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if in.Answer = strings.TrimSpace(in.Answer); len(in.Answer) > 1000 {
		return nil, badField("answer", "This is too long.")
	}
	var kind, name string
	var ref int64
	var asker *int64
	if err := s.DB.Sys.QueryRow(ctx, "SELECT kind,ref,name,asked_by FROM mkt_checks WHERE id=$1 AND company_id=$2 AND state='waiting'", n, id.Company).Scan(&kind, &ref, &name, &asker); db.NotFound(err) {
		return nil, conflict("This was decided already.")
	} else if err != nil {
		return nil, err
	}
	mine := asker != nil && *asker == id.User
	set := func(state string) error {
		t, err := s.DB.Sys.Exec(ctx, "UPDATE mkt_checks SET state=$2,by_id=$3,at=now(),answer=$4,print=CASE WHEN $5='' THEN print ELSE $5 END WHERE id=$1 AND state='waiting'", n, state, null(id.User), in.Answer, in.Print)
		if err == nil && t.RowsAffected() == 0 {
			err = conflict("This was decided already.")
		}
		return err
	}
	if act == "withdraw" {
		if !mine && !id.Can("marketing.approve") {
			return nil, forbidden()
		}
		if err := set("withdrawn"); err != nil {
			return nil, err
		}
		s.changed("mkt_checks", id.Company)
		return nil, nil
	}
	if !id.Can("marketing.approve") {
		return nil, forbidden()
	}
	if m, err := s.mktSetupOf(ctx, id.Company); err != nil {
		return nil, err
	} else if mine && m.Two {
		return nil, conflict("You asked for this yourself. Somebody else has to decide.")
	}
	var state, say string
	switch act {
	case "return":
		if in.Answer == "" {
			return nil, badField("answer", "Say what should change.")
		}
		in.Print = ""
		if err := set("returned"); err != nil {
			return nil, err
		}
		state, say = "returned", "sent “"+name+"” back: "+in.Answer
	case "approve":
		_, _, now, err := s.printOf(ctx, id.Company, kind, ref)
		if db.NotFound(err) {
			return nil, conflict("This was deleted.")
		} else if err != nil {
			return nil, err
		}
		if in.Print != now {
			return nil, conflict("Somebody changed it just now. Look at it again.")
		}
		if err = set("approved"); err != nil {
			return nil, err
		}
		if err = s.begin(ctx, id.Company, kind, ref); err != nil { // it could not start: the question stays
			s.DB.Sys.Exec(ctx, "UPDATE mkt_checks SET state='waiting',by_id=NULL,at=NULL WHERE id=$1", n)
			return nil, err
		}
		state, say = "approved", "approved “"+name+"”"
	default:
		return nil, notFound()
	}
	s.audit(r, id, state, "mkt_checks", n, M{"name": name, "kind": kind})
	if asker != nil && !mine {
		s.tellPeople(ctx, id.Company, []int64{*asker}, "plan", first(id.Name, "Somebody")+" "+say, "Open it", map[string]string{"campaign": "/approvals", "broadcast": "/broadcasts", "post": "/posts", "article": "/articles/" + itoa(ref)}[kind])
	}
	s.Emit(id.Company, "marketing.check", M{"kind": kind, "id": ref, "name": name, "state": state, "by": id.Name, "text": in.Answer})
	s.changed("mkt_checks", id.Company)
	return nil, nil
}

// begin starts what was approved, at its time or at once.
func (s *Server) begin(ctx context.Context, company int64, kind string, ref int64) error {
	switch kind {
	case "campaign":
		l, err := s.outreachBy(ctx, "o.id=$1 AND o.company_id=$2", ref, company)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			return notFound()
		}
		if err = s.outReady(ctx, l[0]); err != nil {
			return err
		}
		return s.outBegin(ctx, l[0])
	case "broadcast":
		return s.DB.Tenant(ctx, company, func(tx pgx.Tx) error { return s.castBegin(ctx, tx, company, ref) })
	}
	if kind == "article" {
		return s.blogGo(ctx, company, ref)
	}
	return s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		var at time.Time
		if err := tx.QueryRow(ctx, "UPDATE posts SET draft=false,publish_at=greatest(publish_at,now()) WHERE id=$1 RETURNING publish_at", ref).Scan(&at); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE post_targets SET next_at=$2 WHERE post_id=$1 AND state='waiting'", ref, at)
		return err
	})
}

// tidyChecks forgets questions about things that are gone.
func (s *Server) tidyChecks(ctx context.Context) {
	if _, err := s.DB.Sys.Exec(ctx, `UPDATE mkt_checks c SET state='withdrawn',at=now() WHERE state='waiting' AND NOT CASE kind WHEN 'campaign' THEN EXISTS (SELECT 1 FROM outreach WHERE id=c.ref AND status IN ('draft','paused')) WHEN 'broadcast' THEN EXISTS (SELECT 1 FROM wa_broadcasts WHERE id=c.ref AND status IN ('draft','paused')) WHEN 'article' THEN EXISTS (SELECT 1 FROM blog_posts WHERE id=c.ref AND (state IN ('draft','off') OR next IS NOT NULL)) ELSE EXISTS (SELECT 1 FROM posts WHERE id=c.ref AND draft) END`); err != nil {
		slog.Error("approvals", "err", err)
	}
}
