package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/ics"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

func init() {
	define(&Resource{Name: "meetings", Label: "Meetings", One: "meeting", Table: "meetings", Module: "crm", View: "contacts.view", Edit: "contacts.edit", Search: []string{"title", "place"}, Order: "t.starts_at DESC", Empty: "Meetings appear here when you add them, or when somebody books one.",
		Extra: "t.video,(SELECT k.phone FROM contacts k WHERE k.id=t.contact_id) AS contact_phone",
		Fields: []Field{f("title", "Title", "text").R().L(), f("kind", "How", "enum").E("phone", "video", "visit", "whatsapp", "busy").D("phone").L(), f("starts_at", "Starts", "ts").R().L(), f("ends_at", "Ends", "ts").R(), f("user_id", "Who", "ref").To("users").L(), f("others", "Also there", "ints").D([]int{}).To("users"),
			f("contact_id", "Contact", "ref").To("contacts").L(), f("deal_id", "Deal", "ref").To("deals"), f("place", "Place or link", "text"), f("notes", "Notes", "long"), f("status", "State", "enum").E("planned", "held", "missed", "cancelled").D("planned").L(),
			f("invite", "Send the contact an invitation by email", "bool").D(false), f("page_id", "Booked on", "ref").To("booking_pages").RO(), f("guest", "Guest", "json").RO(), f("created_at", "Added", "ts").RO()},
		Before: func(h *hook) error {
			h.together("meetings", "starts_at", "ends_at")
			ctx := h.R.Context()
			if h.New && h.Vals["user_id"] == nil {
				h.Vals["user_id"] = itoa(h.ID.User)
			} else if v, ok := h.Vals["user_id"]; ok && v == nil {
				return badField("user_id", "Choose a person.")
			}
			a, e1 := anyTime(h.str("starts_at"))
			b, e2 := anyTime(h.str("ends_at"))
			if e1 == nil && e2 == nil && (!b.After(a) || b.Sub(a) > 31*24*time.Hour) {
				return badField("ends_at", "The end must be after the start.")
			}
			if v := h.str("others"); v != "" {
				var l []int64
				json.Unmarshal([]byte(v), &l)
				var n int
				if err := h.Tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=ANY($1)", l).Scan(&n); err != nil {
					return err
				}
				if n != len(l) || n > 50 {
					return badField("others", "One of these people does not exist anymore.")
				}
			}
			if h.New {
				return nil
			}
			var was string
			err := h.Tx.QueryRow(ctx, "SELECT concat_ws('|',extract(epoch FROM starts_at),extract(epoch FROM ends_at),place,kind,user_id,status) FROM meetings WHERE id=$1", h.Row).Scan(&was)
			h.Vals["-was"] = was
			return err
		},
		After: func(h *hook) (err error) {
			ctx := h.R.Context()
			if h.New {
				if _, err = h.Tx.Exec(ctx, "UPDATE meetings SET created_by=$2 WHERE id=$1", h.Row, h.ID.User); err == nil {
					err = h.S.videoPlace(ctx, h.Tx, h.Row)
				}
				return err
			}
			if err = h.S.videoPlace(ctx, h.Tx, h.Row); err != nil {
				return err
			}
			_, err = h.Tx.Exec(ctx, "UPDATE meetings SET updated_at=now(),seq=seq+1,told=CASE WHEN extract(epoch FROM starts_at)::text<>split_part($2,'|',1) THEN '{}' ELSE told END WHERE id=$1", h.Row, h.Vals["-was"])
			return err
		},
		Remove: func(h *hook) error {
			if m, err := h.S.meetingBy(h.R.Context(), "m.id=$1 AND m.company_id=$2", h.Row, h.ID.Company); err == nil && m.Status == "planned" && m.Ends.After(time.Now()) {
				m.Status = "cancelled"
				h.S.meetingTell(h.R.Context(), m, "cancelled", h.ID.User)
			}
			return nil
		},
		Done: func(h *hook) error {
			if h.Vals == nil {
				return nil
			}
			ctx := h.R.Context()
			m, err := h.S.meetingBy(ctx, "m.id=$1", h.Row)
			if err != nil {
				return nil
			}
			was, _ := h.Vals["-was"].(string)
			delete(h.Vals, "-was")
			now := fmt.Sprintf("%s|%s", m.key, m.Status)
			switch {
			case h.New && m.Status == "planned":
				h.S.meetingTell(ctx, m, "booked", h.ID.User)
			case h.New || was == now:
			case strings.HasSuffix(was, "|cancelled") && m.Status == "planned":
				h.S.meetingTell(ctx, m, "booked", h.ID.User)
			case m.Status == "cancelled" && !strings.HasSuffix(was, "|cancelled"):
				h.S.meetingTell(ctx, m, "cancelled", h.ID.User)
			case m.Status == "missed" && !strings.HasSuffix(was, "|missed"):
				h.S.meetingEvent(m, "meeting.missed")
			case m.Status == "held" && !strings.HasSuffix(was, "|held"):
				h.S.meetingEvent(m, "meeting.held")
			case m.Status == "planned" && m.key != was[:max(0, strings.LastIndex(was, "|"))]:
				h.S.meetingTell(ctx, m, "moved", h.ID.User)
			}
			return nil
		}})
}

func anyTime(v string) (time.Time, error) {
	for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05.999999-07:00"} {
		if t, err := time.Parse(f, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("not a time")
}

type guest struct {
	Name    string      `json:"name"`
	Email   string      `json:"email"`
	Phone   string      `json:"phone"`
	Zone    string      `json:"zone"`
	Answers [][2]string `json:"answers,omitempty"`
}

type meeting struct {
	ID, Company, User     int64
	Others                []int64
	Title, Kind, Place    string
	Notes, Status, Code   string
	Starts, Ends          time.Time
	Contact, Page         *int64
	Seq                   int
	Invite                bool
	Guest                 guest
	key                   string
	Host, HostMail        string
	KName, KPhone, KEmail string
	Co, Zone              string
}

func (s *Server) meetingBy(ctx context.Context, where string, args ...any) (*meeting, error) {
	m := &meeting{}
	err := s.DB.Sys.QueryRow(ctx, `SELECT m.id,m.company_id,m.user_id,m.others,m.title,m.kind,m.place,m.notes,m.status,m.code,m.starts_at,m.ends_at,m.contact_id,m.page_id,m.seq,m.invite,m.guest,concat_ws('|',extract(epoch FROM m.starts_at),extract(epoch FROM m.ends_at),m.place,m.kind,m.user_id),
		u.name,u.email,coalesce(k.name,''),coalesce(k.phone_norm,''),coalesce(k.email,''),c.name,c.timezone FROM meetings m JOIN users u ON u.id=m.user_id JOIN companies c ON c.id=m.company_id LEFT JOIN contacts k ON k.id=m.contact_id WHERE `+where, args...).
		Scan(&m.ID, &m.Company, &m.User, &m.Others, &m.Title, &m.Kind, &m.Place, &m.Notes, &m.Status, &m.Code, &m.Starts, &m.Ends, &m.Contact, &m.Page, &m.Seq, &m.Invite, &m.Guest, &m.key, &m.Host, &m.HostMail, &m.KName, &m.KPhone, &m.KEmail, &m.Co, &m.Zone)
	return m, err
}

func (m *meeting) who() string { return first(m.Guest.Name, m.KName) }

func (m *meeting) guestMail() string { return first(m.Guest.Email, m.KEmail) }

func (m *meeting) where() string {
	switch m.Kind {
	case "phone":
		if m.Page != nil || m.Invite {
			return first(m.Place, "By phone. We call you"+strings.TrimRight(" on "+first(m.Guest.Phone, m.KPhone), " on"))
		}
		return first(m.Place, "By phone")
	case "whatsapp":
		return first(m.Place, "On WhatsApp")
	}
	return m.Place
}

func when(t time.Time, zone string) string {
	return t.In(hours.Zone(zone)).Format("Monday, 2 January 2006, 15:04 (MST)")
}

func (s *Server) meetingICS(m *meeting, forGuest bool) string {
	method, title := "REQUEST", m.Title
	if m.Status == "cancelled" {
		method = "CANCEL"
	}
	link := s.Cfg.PublicURL + "/calendar"
	if forGuest {
		title = m.Co + ": " + m.Title
		link = s.site(m.Company) + "/booked/" + m.Code
		if m.Page == nil {
			link = ""
		}
	}
	e := ics.Event{UID: m.Code[:32] + "@switchyard", Title: title, Place: m.where(), From: m.Starts, To: m.Ends, Seq: m.Seq, Cancelled: m.Status == "cancelled", Host: m.Host, HostMail: m.HostMail, URL: link}
	if a, err := mail.Address(m.guestMail()); err == nil {
		e.Guest, e.GuestMail = m.who(), a
	}
	return string(ics.Write(method, "", []ics.Event{e}, time.Now()))
}

func (s *Server) meetingEvent(m *meeting, event string, more ...any) {
	d := M{"id": m.ID, "title": m.Title, "kind": m.Kind, "starts_at": m.Starts, "ends_at": m.Ends, "when": when(m.Starts, first(m.Guest.Zone, m.Zone)), "place": m.where(), "user_id": m.User, "user": m.Host, "contact_id": m.Contact, "name": m.who(), "phone": first(m.Guest.Phone, m.KPhone), "email": m.guestMail(), "status": m.Status, "page_id": m.Page}
	if m.Page != nil {
		d["link"] = s.site(m.Company) + "/booked/" + m.Code
	}
	for i := 0; i+1 < len(more); i += 2 {
		d[more[i].(string)] = more[i+1]
	}
	s.Emit(m.Company, event, d)
}

// meetingTell tells everybody about a new, moved or cancelled meeting. by is the person who did it, or 0 for the guest.
func (s *Server) meetingTell(ctx context.Context, m *meeting, what string, by int64) {
	if m.Kind == "busy" {
		return
	}
	s.meetingEvent(m, "meeting."+what, "by_guest", by == 0)
	if m.Ends.Before(time.Now()) {
		return
	}
	who := first(m.who(), m.Title)
	line := map[string]string{"booked": "New meeting", "moved": "Meeting moved", "cancelled": "Meeting cancelled"}[what]
	for _, u := range append([]int64{m.User}, m.Others...) {
		if u == by {
			continue
		}
		s.Hub.ToUser(u, "notice", M{"text": line + ": " + who + ", " + when(m.Starts, m.Zone), "contact_id": m.Contact, "about": "tasks"})
		var to string
		if s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND company_id=$2 AND status='active' AND coalesce(prefs->'notify'->>'meeting','true')='true'", u, m.Company).Scan(&to) != nil {
			continue
		}
		text := m.Title + "\n\nWhen: " + when(m.Starts, m.Zone) + "\nWith: " + strings.TrimSpace(who+" "+first(m.Guest.Phone, m.KPhone)+" "+m.guestMail()) + "\nHow: " + m.where()
		for _, a := range m.Guest.Answers {
			text += "\n\n" + a[0] + "\n" + a[1]
		}
		s.meetingMail(ctx, outMail{Company: m.Company, Kind: "meeting", To: to, User: u, Subject: line + ": " + who, Text: text, Button: "Open the calendar", Link: s.Cfg.PublicURL + "/calendar", Files: []mailFile{{Name: "meeting.ics", Calendar: s.meetingICS(m, false)}}})
	}
	if m.Page == nil && !m.Invite || m.guestMail() == "" {
		return
	}
	x := outMail{Company: m.Company, Kind: "meeting", To: m.guestMail(), Contact: deref(m.Contact), FromName: m.Host + " (" + m.Co + ")", Reply: m.HostMail, Files: []mailFile{{Name: "meeting.ics", Calendar: s.meetingICS(m, true)}}}
	zone := first(m.Guest.Zone, m.Zone)
	x.Subject = map[string]string{"booked": "Your meeting with ", "moved": "New time: your meeting with ", "cancelled": "Cancelled: your meeting with "}[what] + m.Co
	x.Text = map[string]string{"booked": "Your meeting is booked.", "moved": "Your meeting has a new time.", "cancelled": "This meeting does not take place."}[what] + "\n\n" + m.Title + "\nWhen: " + when(m.Starts, zone) + "\nWith: " + m.Host
	if w := m.where(); w != "" && what != "cancelled" {
		x.Text += "\nWhere: " + w
	}
	if m.Page != nil && what != "cancelled" {
		x.Button, x.Link = "Change or cancel", s.site(m.Company)+"/booked/"+m.Code
	}
	s.meetingMail(ctx, x)
}

func (s *Server) meetingMail(ctx context.Context, m outMail) {
	if err := s.mail(ctx, m); err != nil && !errors.Is(err, errNoMail) {
		slog.Warn("email about a meeting", "company", m.Company, "err", err)
	}
}

// meetingTick reminds guests by email and the team on the screen.
func (s *Server) meetingTick(ctx context.Context) {
	// 10 minutes before (kept as -10) the team is told. Reminders that were due before the meeting was made are left out.
	rows, err := s.DB.Sys.Query(ctx, `WITH d AS (SELECT m.id,array_agg(r.n ORDER BY r.n) AS due,bool_or(m.starts_at-make_interval(mins=>abs(r.n))>greatest(m.created_at,m.updated_at)-interval '1 minute' AND r.n>0) AS guest,min(r.n) FILTER (WHERE r.n>0) AS n
			FROM meetings m JOIN companies c ON c.id=m.company_id AND c.status IN ('active','trial') LEFT JOIN booking_pages p ON p.id=m.page_id CROSS JOIN LATERAL unnest(array_append(CASE WHEN p.id IS NOT NULL THEN p.remind WHEN m.invite THEN '{1440,60}'::int[] ELSE '{}' END,-10)) AS r(n)
			WHERE m.status='planned' AND m.kind<>'busy' AND m.starts_at>now() AND m.starts_at<now()+interval '31 days' AND m.starts_at-make_interval(mins=>abs(r.n))<=now() AND NOT r.n=ANY(m.told) GROUP BY m.id LIMIT 200)
		UPDATE meetings m SET told=told||d.due FROM d WHERE m.id=d.id RETURNING m.id,d.guest,coalesce(d.n,0),-10=ANY(d.due)`)
	if err != nil {
		slog.Error("meetings", "err", err)
		return
	}
	type due struct {
		ID    int64
		Guest bool
		Mins  int
		Team  bool
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	if err != nil {
		slog.Error("meetings", "err", err)
		return
	}
	for _, d := range list {
		m, err := s.meetingBy(ctx, "m.id=$1", d.ID)
		if err != nil {
			continue
		}
		if d.Team {
			n := int(time.Until(m.Starts).Minutes()) + 1
			for _, u := range append([]int64{m.User}, m.Others...) {
				s.Hub.ToUser(u, "notice", M{"text": fmt.Sprintf("In %d minutes: %s", n, strings.TrimSuffix(m.Title+" with "+m.who(), " with ")), "contact_id": m.Contact, "about": "tasks"})
			}
		}
		if !d.Guest {
			continue
		}
		s.meetingEvent(m, "meeting.soon", "minutes", d.Mins)
		if m.guestMail() == "" {
			continue
		}
		x := outMail{Company: m.Company, Kind: "meeting", To: m.guestMail(), Contact: deref(m.Contact), FromName: m.Host + " (" + m.Co + ")", Reply: m.HostMail, Subject: "Reminder: your meeting with " + m.Co, Text: "This is a reminder of your meeting.\n\n" + m.Title + "\nWhen: " + when(m.Starts, first(m.Guest.Zone, m.Zone)) + "\nWith: " + m.Host}
		if w := m.where(); w != "" {
			x.Text += "\nWhere: " + w
		}
		if m.Page != nil {
			x.Button, x.Link = "Change or cancel", s.site(m.Company)+"/booked/"+m.Code
		}
		s.meetingMail(ctx, x)
	}
}

// ── calendars kept elsewhere ──

func (s *Server) calendarTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, "UPDATE calendar_links SET next_at=now()+interval '10 minutes' WHERE id IN (SELECT id FROM calendar_links WHERE next_at<=now() ORDER BY next_at LIMIT 20) RETURNING id")
	if err != nil {
		slog.Error("calendars", "err", err)
		return
	}
	ids, _ := pgx.CollectRows(rows, pgx.RowTo[int64])
	for _, id := range ids {
		s.calendarRead(ctx, id)
	}
}

func (s *Server) calendarRead(ctx context.Context, id int64) string {
	var company, user int64
	var enc, zone string
	if s.DB.Sys.QueryRow(ctx, "SELECT l.company_id,l.user_id,l.url_enc,c.timezone FROM calendar_links l JOIN companies c ON c.id=l.company_id WHERE l.id=$1", id).Scan(&company, &user, &enc, &zone) != nil {
		return ""
	}
	now := time.Now()
	list, err := func() ([]ics.Event, error) {
		u, err := s.Box.Open(enc)
		if err != nil {
			return nil, err
		}
		c, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		code, b, err := s.Out.Get(c, u, 10<<20)
		if err != nil {
			var ue *url.Error
			if errors.As(err, &ue) { // without the secret address
				err = ue.Err
			}
			return nil, err
		}
		if code != 200 {
			return nil, fmt.Errorf("the calendar answered with the code %d", code)
		}
		return ics.Busy(b, hours.Zone(zone), now.Add(-24*time.Hour), now.AddDate(0, 6, 0))
	}()
	if err != nil {
		msg := shortErr(err)
		s.DB.Sys.Exec(ctx, "UPDATE calendar_links SET checked_at=now(),last_error=$2,next_at=now()+interval '30 minutes' WHERE id=$1", id, msg)
		return msg
	}
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM busy_times WHERE link_id=$1", id); err != nil {
			return err
		}
		var a, b []time.Time
		var names []string
		for _, e := range list {
			if !strings.HasSuffix(e.UID, "@switchyard") { // our own meetings come back this way
				a, b, names = append(a, e.From), append(b, e.To), append(names, cutRunes(strings.ReplaceAll(strings.ToValidUTF8(e.Title, ""), "\x00", ""), 200))
			}
		}
		if _, err := tx.Exec(ctx, "INSERT INTO busy_times(company_id,link_id,user_id,starts_at,ends_at,title) SELECT $1,$2,$3,* FROM unnest($4::timestamptz[],$5::timestamptz[],$6::text[])", company, id, user, a, b, names); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE calendar_links SET checked_at=now(),last_error='' WHERE id=$1", id)
		return err
	})
	if err != nil {
		slog.Error("calendars", "link", id, "err", err)
	}
	s.changed("meetings", company)
	return ""
}

// busy says when people have no time, between from and to. except is a meeting that is about to move.
func busy(ctx context.Context, q db.Querier, users []int64, from, to time.Time, except int64) (map[int64][]hours.Span, error) {
	rows, err := q.Query(ctx, `SELECT u.id,x.a,x.b FROM users u JOIN LATERAL (SELECT starts_at AS a,ends_at AS b FROM meetings m WHERE (m.user_id=u.id OR u.id=ANY(m.others)) AND m.company_id=u.company_id AND m.status='planned' AND m.starts_at<$3 AND m.ends_at>$2 AND m.id<>$4
		UNION ALL SELECT starts_at,ends_at FROM busy_times b WHERE b.user_id=u.id AND b.starts_at<$3 AND b.ends_at>$2 UNION ALL SELECT starts_at,ends_at FROM leaves l WHERE l.user_id=u.id AND l.state='approved' AND l.starts_at<$3 AND l.ends_at>$2) x ON true WHERE u.id=ANY($1)`, users, from, to, except)
	if err != nil {
		return nil, err
	}
	out := map[int64][]hours.Span{}
	var u int64
	var sp hours.Span
	_, err = pgx.ForEachRow(rows, []any{&u, &sp.From, &sp.To}, func() error { out[u] = append(out[u], sp); return nil })
	return out, err
}

// ── the calendar of the panel ──

func (s *Server) calendar(r *http.Request, id *Ident) (any, error) {
	if !id.moduleOn("crm") {
		return nil, forbidden()
	}
	q := r.URL.Query()
	from, e1 := time.Parse(time.RFC3339, q.Get("from"))
	to, e2 := time.Parse(time.RFC3339, q.Get("to"))
	if e1 != nil || e2 != nil || !to.After(from) || to.Sub(from) > 100*24*time.Hour {
		return nil, bad("Give a start and an end, at most 100 days apart.")
	}
	who := id.User
	switch v := q.Get("user"); v {
	case "", "me":
	case "all":
		who = 0
	default:
		who = atoi(v)
	}
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["meetings"], err = db.List(ctx, tx, `SELECT m.id,m.title,m.kind,m.status,m.starts_at,m.ends_at,m.user_id,u.name AS person,m.others,m.contact_id,coalesce(k.name,m.guest->>'name') AS contact,m.place,m.page_id IS NOT NULL AS booked FROM meetings m JOIN users u ON u.id=m.user_id LEFT JOIN contacts k ON k.id=m.contact_id
			WHERE m.starts_at<$2 AND m.ends_at>$1 AND ($3::bigint=0 OR m.user_id=$3 OR $3=ANY(m.others)) ORDER BY m.starts_at LIMIT 2000`, from, to, who); err != nil {
			return
		}
		if out["tasks"], err = db.List(ctx, tx, `SELECT t.id,t.title,t.kind,t.due_at,t.done_at IS NOT NULL AS done,t.assignee_id AS user_id,u.name AS person,t.contact_id,k.name AS contact FROM tasks t LEFT JOIN users u ON u.id=t.assignee_id LEFT JOIN contacts k ON k.id=t.contact_id
			WHERE t.due_at>=$1 AND t.due_at<$2 AND ($3::bigint=0 OR t.assignee_id=$3) ORDER BY t.due_at LIMIT 2000`, from, to, who); err != nil {
			return
		}
		// What colleagues do in their private calendars stays private.
		if out["busy"], err = db.List(ctx, tx, `SELECT b.id,CASE WHEN b.user_id=$4 THEN b.title ELSE '' END AS title,b.starts_at,b.ends_at,b.user_id,u.name AS person FROM busy_times b JOIN users u ON u.id=b.user_id WHERE b.starts_at<$2 AND b.ends_at>$1 AND ($3::bigint=0 OR b.user_id=$3) ORDER BY b.starts_at LIMIT 2000`, from, to, who, id.User); err != nil {
			return
		}
		out["shifts"], err = db.List(ctx, tx, `SELECT x.id,x.starts_at,x.ends_at,x.user_id,u.name AS person FROM shifts x JOIN users u ON u.id=x.user_id WHERE NOT x.draft AND x.starts_at<$2 AND x.ends_at>$1 AND x.user_id=$3 ORDER BY x.starts_at LIMIT 200`, from, to, who)
		if err != nil {
			return
		}
		out["leaves"], err = db.List(ctx, tx, `SELECT l.id,CASE WHEN k.private AND l.user_id<>$4 THEN 'Away' ELSE coalesce(k.name,'Away') END AS title,l.starts_at,l.ends_at,l.whole,l.user_id,u.name AS person FROM leaves l JOIN users u ON u.id=l.user_id LEFT JOIN leave_kinds k ON k.id=l.kind_id WHERE l.state='approved' AND l.starts_at<$2 AND l.ends_at>$1 AND ($3::bigint=0 OR l.user_id=$3) ORDER BY l.starts_at LIMIT 500`, from, to, who, id.User)
		return
	})
	return out, err
}

func (s *Server) calendarURL(user int64, key string) string {
	return fmt.Sprintf("%s/cal/%d-%s.ics", s.Cfg.PublicURL, user, key)
}

func (s *Server) meetingRoutes() {
	h := s.handle
	h("GET /api/calendar", "contacts.view", s.calendar)
	h("GET /api/me/calendars", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		var key string
		ctx := r.Context()
		if err := s.DB.Sys.QueryRow(ctx, "SELECT calendar_key FROM users WHERE id=$1", id.User).Scan(&key); err != nil {
			return nil, err
		}
		out := M{"address": ""}
		if key != "" {
			out["address"] = s.calendarURL(id.User, key)
		}
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			out["links"], err = db.List(ctx, tx, "SELECT l.id,l.name,l.checked_at,l.last_error,(SELECT count(*) FROM busy_times b WHERE b.link_id=l.id) AS times FROM calendar_links l WHERE l.user_id=$1 ORDER BY l.id", id.User)
			return
		})
		return out, err
	})
	h("POST /api/me/calendars/address", "contacts.view", func(r *http.Request, id *Ident) (any, error) { // a new address ends the old one
		key := secure.Token(18)
		key = strings.Map(func(c rune) rune {
			if c == '-' || c == '_' {
				return 'x'
			}
			return c
		}, key)
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET calendar_key=$2 WHERE id=$1", id.User, key)
		return M{"address": s.calendarURL(id.User, key)}, err
	})
	h("DELETE /api/me/calendars/address", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		_, err := s.DB.Sys.Exec(r.Context(), "UPDATE users SET calendar_key='' WHERE id=$1", id.User)
		return nil, err
	})
	h("POST /api/me/calendars", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		var in struct{ Name, URL string }
		if err := body(r, &in); err != nil {
			return nil, err
		}
		in.URL = strings.TrimSpace(in.URL)
		if v, ok := strings.CutPrefix(in.URL, "webcal://"); ok {
			in.URL = "https://" + v
		}
		u, err := url.Parse(in.URL)
		if err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && s.Cfg.AllowPrivateHTTP) || len(in.URL) > 2000 {
			return nil, badField("url", "Enter the secret address of your calendar. It starts with https:// and ends with .ics in most cases.")
		}
		if !s.limits.ok("calendar:"+itoa(id.User), 10, 10*time.Minute) {
			return nil, &Err{429, "slow_down", "Too many tries. Wait a few minutes.", ""}
		}
		var n int64
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			var have int
			if err := tx.QueryRow(r.Context(), "SELECT count(*) FROM calendar_links WHERE user_id=$1", id.User).Scan(&have); err != nil {
				return err
			}
			if have >= 5 {
				return bad("At most 5 calendars.")
			}
			return tx.QueryRow(r.Context(), "INSERT INTO calendar_links(company_id,user_id,name,url_enc,next_at) VALUES($1,$2,$3,$4,now()+interval '10 minutes') RETURNING id", id.Company, id.User, cutRunes(first(strings.TrimSpace(in.Name), u.Host), 80), s.Box.Seal(in.URL)).Scan(&n)
		})
		if err != nil {
			return nil, err
		}
		if msg := s.calendarRead(r.Context(), n); msg != "" { // a wrong address is not kept
			s.DB.Sys.Exec(r.Context(), "DELETE FROM calendar_links WHERE id=$1", n)
			return nil, badField("url", "The calendar could not be read: "+msg)
		}
		return M{"id": n}, nil
	})
	h("DELETE /api/me/calendars/{id}", "contacts.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return nil, s.tenant(r, id, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), "DELETE FROM calendar_links WHERE id=$1 AND user_id=$2", n, id.User)
			if err == nil && tag.RowsAffected() == 0 {
				return notFound()
			}
			return err
		})
	})
	s.public("GET /cal/{file}", func(w http.ResponseWriter, r *http.Request) error {
		n, key, _ := strings.Cut(strings.TrimSuffix(r.PathValue("file"), ".ics"), "-")
		var have, name string
		var company int64
		if !s.limits.ok("cal:"+s.ip(r), 60, time.Minute) {
			return &Err{429, "slow_down", "Too many requests.", ""}
		}
		if s.DB.Sys.QueryRow(r.Context(), "SELECT u.calendar_key,u.name,u.company_id FROM users u JOIN companies c ON c.id=u.company_id AND c.status<>'suspended' WHERE u.id=$1 AND u.status='active' AND u.calendar_key<>''", atoi(n)).Scan(&have, &name, &company) != nil || subtle.ConstantTimeCompare([]byte(have), []byte(key)) != 1 {
			http.Error(w, "This calendar does not exist.", 404)
			return nil
		}
		rows, err := s.DB.Sys.Query(r.Context(), `SELECT m.code,m.title,m.place,m.starts_at,m.ends_at,m.seq,m.status='cancelled',coalesce(k.name,m.guest->>'name',''),coalesce(k.phone,m.guest->>'phone',''),coalesce(m.contact_id,0) FROM meetings m LEFT JOIN contacts k ON k.id=m.contact_id
			WHERE m.company_id=$2 AND (m.user_id=$1 OR $1=ANY(m.others)) AND m.starts_at>now()-interval '60 days' AND m.starts_at<now()+interval '1 year' ORDER BY m.starts_at LIMIT 2000`, atoi(n), company)
		if err != nil {
			return err
		}
		list := []ics.Event{}
		var code, title, place, who, phone string
		var a, b time.Time
		var seq int
		var off bool
		var contact int64
		if _, err = pgx.ForEachRow(rows, []any{&code, &title, &place, &a, &b, &seq, &off, &who, &phone, &contact}, func() error {
			e := ics.Event{UID: code[:32] + "@switchyard", Title: title, Place: place, From: a, To: b, Seq: seq, Cancelled: off, Text: strings.TrimSpace(who + " " + phone)}
			if contact != 0 {
				e.URL = s.Cfg.PublicURL + "/contacts/" + itoa(contact)
			}
			list = append(list, e)
			return nil
		}); err != nil {
			return err
		}
		if rows, err = s.DB.Sys.Query(r.Context(), `SELECT 'shift-'||x.id,'Shift',x.note,x.starts_at,x.ends_at FROM shifts x WHERE x.company_id=$2 AND x.user_id=$1 AND NOT x.draft AND x.starts_at>now()-interval '60 days' UNION ALL
			SELECT 'leave-'||l.id,coalesce(k.name,'Leave'),'',l.starts_at,l.ends_at FROM leaves l LEFT JOIN leave_kinds k ON k.id=l.kind_id WHERE l.company_id=$2 AND l.user_id=$1 AND l.state='approved' AND l.ends_at>now()-interval '60 days' ORDER BY 4 LIMIT 1000`, atoi(n), company); err != nil {
			return err
		}
		if _, err = pgx.ForEachRow(rows, []any{&code, &title, &place, &a, &b}, func() error {
			list = append(list, ics.Event{UID: code + "@switchyard", Title: title, Text: place, From: a, To: b})
			return nil
		}); err != nil {
			return err
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(ics.Write("PUBLISH", name, list, time.Now()))
		return nil
	})
}

func meetingReport(sp span, one, list query, grid func(cols, table, at, where string) string) {
	const w = " FROM meetings m WHERE m.kind<>'busy' AND m.starts_at>=$1 AND m.starts_at<$2 "
	const sums = "count(*) AS n,count(*) FILTER (WHERE m.status='held') AS held,count(*) FILTER (WHERE m.status='missed') AS missed,count(*) FILTER (WHERE m.status='cancelled') AS cancelled,count(*) FILTER (WHERE m.page_id IS NOT NULL) AS booked,count(*) FILTER (WHERE m.status='planned' AND m.ends_at<now()) AS open"
	one("totals", "SELECT "+sums+w, sp.from, sp.to)
	list("series", grid("count(x.id) FILTER (WHERE x.status<>'cancelled') AS n,count(x.id) FILTER (WHERE x.status='cancelled') AS cancelled", "meetings", "starts_at", " AND x.kind<>'busy'"), sp.from, sp.to, sp.tz)
	list("kinds", "SELECT m.kind AS name,count(*) AS n"+w+"GROUP BY 1 ORDER BY 2 DESC", sp.from, sp.to)
	list("rows", "SELECT (SELECT name FROM users u WHERE u.id=m.user_id) AS name,"+sums+w+"GROUP BY m.user_id ORDER BY 2 DESC", sp.from, sp.to)
	list("pages", "SELECT (SELECT name FROM booking_pages p WHERE p.id=m.page_id) AS name,"+sums+w+"AND m.page_id IS NOT NULL GROUP BY m.page_id ORDER BY 2 DESC", sp.from, sp.to)
}
