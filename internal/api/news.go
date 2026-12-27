package api

import (
	"context"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Announcements of the platform: what is new, what changes, and when work is done on the server.
// They reach everybody, or the companies, plans and modules that are chosen. A banner stays above every page until it is closed.

func newsResources() {
	define(&Resource{Name: "news", Label: "Announcements", One: "announcement", Table: "news", Platform: true, Search: []string{"title", "body"}, Order: "t.starts_at DESC,t.id DESC", Empty: "Tell your customers what is new, or when you work on the server.",
		Extra: "t.mailed_at,t.told_at,t.made_by,(SELECT count(*) FROM news_seen v WHERE v.news_id=t.id) AS seen,(SELECT count(*) FROM users u JOIN companies c ON c.id=u.company_id LEFT JOIN roles r ON r.id=u.role_id WHERE u.status='active' AND u.client_id IS NULL AND " + newsFor("t") + ") AS reach,CASE WHEN NOT t.live THEN 'draft' WHEN t.starts_at>now() THEN 'planned' WHEN t.ends_at<now() THEN 'over' ELSE 'live' END AS state",
		Fields: []Field{f("title", "Title", "text").R().L(), f("body", "Text", "long").H("Write what it means for the people who read it."), f("kind", "Kind", "enum").E("new", "change", "maintenance", "problem").D("new").L(),
			f("live", "Published", "bool").L(), f("banner", "Show it as a banner above every page", "bool"), f("starts_at", "Show from", "ts").H("Empty: at once.").L(), f("ends_at", "Show until", "ts").L(),
			f("work_from", "Work starts", "ts").When("kind=maintenance"), f("work_to", "Work ends", "ts").When("kind=maintenance"),
			f("who", "Who sees it", "enum").E("everyone", "admins").D("everyone").L(), f("plans", "Only these plans", "ints").To("plans").D([]int{}), f("companies", "Only these companies", "ints").To("companies").D([]int{}), f("modules", "Only companies with one of these modules", "tags").D([]string{}),
			f("link", "Link", "text").H("A page of the panel such as /dialer, or a full address."), f("link_text", "Text of the link", "text"), f("by_email", "Send it to the administrators by email too", "bool")},
		Before: func(h *hook) error {
			if v, ok := h.Vals["starts_at"]; ok && (v == nil || v == "") {
				delete(h.Vals, "starts_at")
				if !h.New {
					if _, err := h.Tx.Exec(h.R.Context(), "UPDATE news SET starts_at=now() WHERE id=$1 AND starts_at>now()", h.Row); err != nil {
						return err
					}
				}
			}
			if l := strings.TrimSpace(h.str("link")); l != "" && !strings.HasPrefix(l, "/") && !webAddress.MatchString(l) || strings.HasPrefix(l, "//") {
				return badField("link", "Enter a page such as /dialer, or an address that starts with https://")
			}
			return nil
		},
		After: func(h *hook) error {
			if h.New {
				if _, err := h.Tx.Exec(h.R.Context(), "UPDATE news SET made_by=$2 WHERE id=$1", h.Row, h.ID.Name); err != nil {
					return err
				}
			}
			var ok bool
			if err := h.Tx.QueryRow(h.R.Context(), "SELECT (ends_at IS NULL OR ends_at>starts_at) AND (work_to IS NULL OR work_from IS NOT NULL AND work_to>work_from) FROM news WHERE id=$1", h.Row).Scan(&ok); err != nil {
				return err
			}
			if !ok {
				return bad("The end must be after the start.")
			}
			return nil
		},
		Done: func(h *hook) error {
			h.S.Hub.ToAll("news", M{}) // a change of an old one is shown at once too
			go func() { defer safe.Catch(); h.S.newsTick(context.WithoutCancel(h.R.Context())) }()
			return nil
		}})
}

// newsFor says which companies c and roles r an announcement is meant for.
func newsFor(n string) string {
	return "(cardinality(" + n + ".plans)=0 OR c.plan_id=ANY(" + n + ".plans)) AND (cardinality(" + n + ".companies)=0 OR c.id=ANY(" + n + ".companies)) AND (cardinality(" + n + ".modules)=0 OR c.modules&&" + n + ".modules) AND (" + n + ".who='everyone' OR 'settings.edit'=ANY(r.permissions))"
}

func (s *Server) newsRoutes() {
	h := s.handle
	h("GET /api/news", "self", func(r *http.Request, id *Ident) (any, error) {
		if id.Client != 0 {
			return M{"rows": []any{}, "unread": 0}, nil
		}
		rows, err := db.List(r.Context(), s.DB.Sys, `SELECT n.id,n.title,n.body,n.kind,n.banner,n.starts_at,n.work_from,n.work_to,n.link,n.link_text,v.user_id IS NOT NULL AS seen,coalesce(v.closed,false) AS closed FROM news n JOIN users u ON u.id=$1 LEFT JOIN roles r ON r.id=u.role_id LEFT JOIN companies c ON c.id=$2
			LEFT JOIN news_seen v ON v.news_id=n.id AND v.user_id=u.id WHERE n.live AND n.starts_at<=now() AND (n.ends_at IS NULL OR n.ends_at>now()) AND (u.company_id IS NULL OR `+newsFor("n")+`) ORDER BY n.starts_at DESC,n.id DESC LIMIT 60`, id.User, id.Company)
		return M{"rows": rows}, err
	})
	h("POST /api/news/seen", "self", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			IDs   []int64 `json:"ids"`
			Close bool    `json:"close"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if len(in.IDs) > 100 {
			return nil, bad("Too many at once.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO news_seen(news_id,user_id,closed) SELECT id,$1,$3 FROM news WHERE id=ANY($2) ON CONFLICT (news_id,user_id) DO UPDATE SET closed=news_seen.closed OR excluded.closed", id.User, in.IDs, in.Close)
		return nil, err
	})
}

// newsTick tells open pages about announcements whose time has come, and sends the emails.
func (s *Server) newsTick(ctx context.Context) {
	if t, err := s.DB.Sys.Exec(ctx, "UPDATE news SET told_at=now() WHERE live AND told_at IS NULL AND starts_at<=now()"); err == nil && t.RowsAffected() > 0 {
		s.Hub.ToAll("news", M{})
	}
	type item struct {
		ID                             int64
		Title, Body, Kind, Link, LText string
		From, To                       *time.Time
	}
	rows, err := s.DB.Sys.Query(ctx, "UPDATE news SET mailed_at=now() WHERE live AND by_email AND mailed_at IS NULL AND starts_at<=now() AND (ends_at IS NULL OR ends_at>now()) RETURNING id,title,body,kind,link,link_text,work_from,work_to")
	if err != nil {
		slog.Error("announcements", "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		slog.Error("announcements", "err", err)
		return
	}
	for _, n := range list {
		rows, err := s.DB.Sys.Query(ctx, "SELECT u.id,u.email,c.id,c.timezone FROM news n,users u JOIN companies c ON c.id=u.company_id LEFT JOIN roles r ON r.id=u.role_id WHERE n.id=$1 AND u.status='active' AND u.client_id IS NULL AND c.status<>'suspended' AND 'settings.edit'=ANY(r.permissions) AND "+newsFor("n")+" ORDER BY u.id", n.ID)
		if err != nil {
			slog.Error("announcements", "err", err)
			continue
		}
		type who struct {
			User    int64
			Email   string
			Company int64
			Zone    string
		}
		people, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[who])
		for _, p := range people {
			text := n.Body
			if n.From != nil {
				loc, err := time.LoadLocation(p.Zone)
				if err != nil {
					loc = time.UTC
				}
				when := n.From.In(loc).Format("Monday 2 January 2006, 15:04")
				if n.To != nil {
					when += " to " + n.To.In(loc).Format(map[bool]string{true: "15:04", false: "Monday 2 January 2006, 15:04"}[n.To.In(loc).YearDay() == n.From.In(loc).YearDay()])
				}
				text = "When: " + when + " (" + p.Zone + ")\n\n" + text
			}
			link := n.Link
			if link == "" || strings.HasPrefix(link, "/") {
				link = s.site(p.Company) + first(link, "/news")
			}
			if err := s.mail(ctx, outMail{Company: 0, Kind: "news", To: p.Email, Subject: n.Title, Text: text, Button: first(n.LText, "Open the panel"), Link: link, Once: "news:" + itoa(n.ID) + ":" + itoa(p.User)}); err != nil {
				if err != errNoMail {
					slog.Warn("announcement by email", "err", err)
				}
				break
			}
		}
	}
}
