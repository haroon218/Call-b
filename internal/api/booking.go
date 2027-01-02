package api

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// A booking page is a public page on which people choose a free time of somebody in the team.

var bookCode = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,58}[a-z0-9]$`)

type question struct {
	Name string `json:"name"`
	Need bool   `json:"need"`
}

func init() {
	define(&Resource{Name: "booking_pages", Label: "Booking pages", One: "booking page", Table: "booking_pages", Module: "crm", View: "contacts.view", Edit: "settings.edit", Search: []string{"name", "code"}, Order: "t.name", Empty: "Add a page on which customers choose a free time by themselves.",
		Extra: "(SELECT count(*) FROM meetings m WHERE m.page_id=t.id AND m.created_at>now()-interval '30 days') AS booked,(SELECT count(*) FROM meetings m WHERE m.page_id=t.id AND m.status='planned' AND m.starts_at>now()) AS coming",
		Fields: []Field{f("name", "Name", "text").R().L(), f("code", "Address", "text").H("The last part of the link. Leave it empty and one is made.").L(), f("intro", "Words at the top", "long"), f("enabled", "On", "bool").D(true).L(), f("people", "Who can be booked", "ints").D([]int{}).To("users"), f("how", "Who gets the meeting", "enum").E("turns", "guest").D("turns"),
			f("minutes", "Length in minutes", "int").D(30).B(5, 480).L(), f("step", "A new time every (minutes)", "int").D(30).B(5, 480), f("before_min", "Free time before", "int").D(0).B(0, 480), f("after_min", "Free time after", "int").D(0).B(0, 480),
			f("notice_min", "At the earliest in (minutes)", "int").D(120).B(0, 43200), f("days", "Days ahead", "int").D(30).B(1, 180), f("day_max", "Most meetings in a day for each person", "int").H("0 means no limit.").D(0).B(0, 100), f("schedule_id", "Hours", "ref").To("schedules"),
			f("place", "How you meet", "enum").E("phone", "video", "visit", "whatsapp").D("phone").L(), f("place_text", "Link or address", "text").H("Your meeting link or the street. The guest sees it in the email."), f("need_phone", "Ask for the phone number", "bool").D(true), f("need_email", "Ask for the email address", "bool").D(true), f("questions", "Your questions", "json").D([]any{}),
			f("remind", "Reminders (minutes before)", "ints").D([]int{1440, 60}), f("change_min", "Guests can change it until (minutes before)", "int").D(120).B(0, 43200), f("thanks", "Words after booking", "long"), f("redirect_url", "Then open this page", "text"), f("tag", "Tag for the contact", "text")},
		Before: func(h *hook) error {
			ctx := h.R.Context()
			if v, ok := h.Vals["code"].(string); ok && v != "" || h.New {
				v = strings.ToLower(strings.TrimSpace(v))
				if v == "" {
					v = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(h.str("name")), "-"), "-")
					v = strings.Trim(v[:min(len(v), 40)]+"-"+strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(secure.Token(6))), "-")
				}
				if !bookCode.MatchString(v) {
					return badField("code", "Use 3 to 60 small letters, digits and dashes.")
				}
				h.Vals["code"] = v
			}
			if v := h.str("people"); v != "" || h.New {
				var l []int64
				json.Unmarshal([]byte(v), &l)
				var n int
				if err := h.Tx.QueryRow(ctx, "SELECT count(*) FROM users WHERE id=ANY($1)", l).Scan(&n); err != nil {
					return err
				}
				if n == 0 || n != len(l) || n > 100 {
					return badField("people", "Choose at least one person.")
				}
			}
			if v := h.str("questions"); v != "" {
				var l []question
				if json.Unmarshal([]byte(v), &l) != nil || len(l) > 15 {
					return badField("questions", "At most 15 questions.")
				}
				out := []question{}
				for _, q := range l {
					if q.Name = strings.TrimSpace(q.Name); q.Name != "" && len(q.Name) <= 300 {
						out = append(out, q)
					}
				}
				b, _ := json.Marshal(out)
				h.Vals["questions"] = string(b)
			}
			if v := h.str("remind"); v != "" {
				var l []int
				if json.Unmarshal([]byte(v), &l) != nil || len(l) > 6 || slices.ContainsFunc(l, func(n int) bool { return n < 5 || n > 43200 }) {
					return badField("remind", "At most 6 reminders, from 5 minutes to 30 days before.")
				}
			}
			if v := h.str("redirect_url"); v != "" {
				if u, err := url.Parse(v); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
					return badField("redirect_url", "Enter a full address that starts with https://")
				}
			}
			h.together("booking_pages", "need_phone", "need_email", "place")
			if h.str("need_phone") == "false" && (h.str("need_email") == "false" || h.str("place") == "phone" || h.str("place") == "whatsapp") {
				return badField("need_phone", "Ask for the phone number, or nobody can be reached.")
			}
			return nil
		}})
}

type bookPage struct {
	ID, Company                                        int64
	Name, Code, Intro                                  string
	People                                             []int64
	How                                                string
	Minutes, Step, Before, After, Notice, Days, DayMax int
	Place, PlaceText                                   string
	NeedPhone, NeedEmail                               bool
	Questions                                          []question
	Change                                             int
	Thanks, Redirect, Tag                              string
	Zone                                               string
	Weekly                                             map[string][][2]string
	Holidays                                           []string
	Co                                                 string
	On                                                 bool
}

func (s *Server) bookPage(ctx context.Context, where string, arg any) (*bookPage, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT p.id,p.company_id,p.name,p.code,p.intro,ARRAY(SELECT u.id FROM users u WHERE u.id=ANY(p.people) AND u.status='active' ORDER BY u.name),p.how,p.minutes,p.step,p.before_min,p.after_min,p.notice_min,p.days,p.day_max,p.place,p.place_text,p.need_phone,p.need_email,p.questions,p.change_min,p.thanks,p.redirect_url,p.tag,
		coalesce(h.timezone,c.timezone),coalesce(h.weekly,'{"1":[["09:00","17:00"]],"2":[["09:00","17:00"]],"3":[["09:00","17:00"]],"4":[["09:00","17:00"]],"5":[["09:00","17:00"]]}'),coalesce(special_days(h),'[]'),c.name,p.enabled AND c.status IN ('active','trial') AND 'crm'=ANY(c.modules)
		FROM booking_pages p JOIN companies c ON c.id=p.company_id LEFT JOIN schedules h ON h.id=p.schedule_id WHERE `+where, arg)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[bookPage])
	return &p, err
}

type freeTime struct {
	At   time.Time
	Free []int64 // who has time then
}

// free gives the times of a booking page between from and to. except is a meeting that is about to move.
func (p *bookPage) free(ctx context.Context, q db.Querier, from, to time.Time, except int64) ([]freeTime, error) {
	now := time.Now()
	if t := now.Add(time.Duration(p.Notice) * time.Minute); from.Before(t) {
		from = t
	}
	if t := now.AddDate(0, 0, p.Days); to.After(t) {
		to = t
	}
	out := []freeTime{}
	if !from.Before(to) || len(p.People) == 0 {
		return out, nil
	}
	h := hours.New(p.Zone, p.Weekly, p.Holidays)
	long, before, after := time.Duration(p.Minutes)*time.Minute, time.Duration(p.Before)*time.Minute, time.Duration(p.After)*time.Minute
	taken, err := busy(ctx, q, p.People, from.Add(-24*time.Hour), to.Add(24*time.Hour), except)
	if err != nil {
		return nil, err
	}
	perDay := map[string]int{}
	if p.DayMax > 0 {
		rows, err := q.Query(ctx, "SELECT user_id,starts_at FROM meetings WHERE user_id=ANY($1) AND status='planned' AND kind<>'busy' AND id<>$2 AND starts_at>$3 AND starts_at<$4", p.People, except, from.Add(-48*time.Hour), to.Add(48*time.Hour))
		if err != nil {
			return nil, err
		}
		var u int64
		var t time.Time
		if _, err = pgx.ForEachRow(rows, []any{&u, &t}, func() error { perDay[itoa(u)+t.In(h.Loc).Format("|2006-01-02")]++; return nil }); err != nil {
			return nil, err
		}
	}
	for _, sp := range h.Spans(from.AddDate(0, 0, -1), to) {
		for t := sp.From; !t.Add(long).After(sp.To); t = t.Add(time.Duration(p.Step) * time.Minute) {
			if t.Before(from) || !t.Before(to) {
				continue
			}
			x := freeTime{At: t}
			for _, u := range p.People {
				if p.DayMax > 0 && perDay[itoa(u)+t.In(h.Loc).Format("|2006-01-02")] >= p.DayMax {
					continue
				}
				if !slices.ContainsFunc(taken[u], func(b hours.Span) bool { return b.From.Before(t.Add(long+after)) && b.To.After(t.Add(-before)) }) {
					x.Free = append(x.Free, u)
				}
			}
			if len(x.Free) > 0 {
				out = append(out, x)
			}
		}
	}
	return out, nil
}

var errTaken = errors.New("this time was taken a moment ago")

// bookTime keeps a time for a guest, or moves the meeting old to it. who is the person that the guest chose, or 0.
func (s *Server) bookTime(ctx context.Context, p *bookPage, at time.Time, who int64, g guest, contact int64, old *meeting) (*meeting, error) {
	var n int64
	except := int64(0)
	if old != nil {
		except = old.ID
	}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('book'),$1::int)", int32(p.Company)); err != nil { // two guests never get the same time
			return err
		}
		l, err := p.free(ctx, tx, at.Add(-time.Minute), at.Add(time.Minute), except)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l, func(x freeTime) bool { return x.At.Equal(at) })
		if i < 0 || who != 0 && !slices.Contains(l[i].Free, who) {
			return errTaken
		}
		if old != nil {
			if who == 0 && slices.Contains(l[i].Free, old.User) {
				who = old.User
			}
		} else if who == 0 && contact != 0 { // the person who knows the customer
			tx.QueryRow(ctx, "SELECT coalesce(owner_id,0) FROM contacts WHERE id=$1 AND owner_id=ANY($2)", contact, l[i].Free).Scan(&who)
		}
		if who == 0 { // the one with the fewest meetings
			if err = tx.QueryRow(ctx, "SELECT u.id FROM unnest($1::bigint[]) WITH ORDINALITY u(id,n) ORDER BY (SELECT count(*) FROM meetings m WHERE m.user_id=u.id AND m.page_id=$2 AND m.status<>'cancelled' AND m.starts_at>now()-interval '30 days'),u.n LIMIT 1", l[i].Free, p.ID).Scan(&who); err != nil {
				return err
			}
		}
		end := at.Add(time.Duration(p.Minutes) * time.Minute)
		if old != nil {
			n = old.ID
			if _, err = tx.Exec(ctx, "UPDATE meetings SET starts_at=$2,ends_at=$3,user_id=$4,told='{}',seq=seq+1,updated_at=now() WHERE id=$1", n, at, end, who); err != nil {
				return err
			}
			return s.videoPlace(ctx, tx, n)
		}
		title := p.Name
		if g.Name != "" {
			title += ", " + g.Name
		}
		if err = tx.QueryRow(ctx, "INSERT INTO meetings(company_id,title,kind,starts_at,ends_at,user_id,contact_id,place,page_id,guest) VALUES($1,$2,$3,$4,$5,$6,nullif($7,0),$8,$9,$10) RETURNING id", p.Company, cutRunes(title, 300), p.Place, at, end, who, contact, p.PlaceText, p.ID, g).Scan(&n); err != nil {
			return err
		}
		return s.videoPlace(ctx, tx, n)
	})
	if err != nil {
		return nil, err
	}
	m, err := s.meetingBy(ctx, "m.id=$1", n)
	if err == nil {
		s.meetingTell(ctx, m, map[bool]string{true: "moved", false: "booked"}[old != nil], 0)
		s.changed("meetings", p.Company)
	}
	return m, err
}

// ── the page of the guest ──

//go:embed book.html
var bookFiles embed.FS
var bookTmpl = template.Must(template.ParseFS(bookFiles, "book.html"))

// Zones that a guest can choose, when the browser does not tell its own.
var bookZones = []string{"Asia/Karachi", "Asia/Kolkata", "Asia/Dhaka", "Asia/Dubai", "Asia/Riyadh", "Europe/Istanbul", "Africa/Cairo", "Europe/London", "Europe/Paris", "Europe/Berlin", "America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles", "Asia/Singapore", "Asia/Tokyo", "Australia/Sydney", "UTC"}

func (s *Server) bookShow(w http.ResponseWriter, d M, code int) error {
	nonce := secure.Token(16)
	d["Nonce"] = nonce
	if p, ok := d["P"].(*bookPage); ok {
		b := s.brand(context.Background(), p.Company)
		d["Look"], d["Company"] = b.page(), first(b.Customer, p.Co)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; script-src 'nonce-"+nonce+"'; base-uri 'none'") // may be shown inside the website of the company
	if d["Meeting"] != nil {
		h.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(code)
	return bookTmpl.Execute(w, d)
}

var numberOK = regexp.MustCompile(`^\+?[0-9]{7,20}$`)

func zoneOK(z string) bool {
	if z == "" || z == "Local" || len(z) > 60 {
		return false
	}
	_, err := time.LoadLocation(z)
	return err == nil
}

// bookTimes fills the page with days and times. old is the meeting that gets a new time.
func (s *Server) bookTimes(r *http.Request, p *bookPage, old *meeting, d M) error {
	ctx := r.Context()
	zone := r.FormValue("tz")
	d["Ask"] = !zoneOK(zone) // the page asks the browser
	if !zoneOK(zone) {
		zone = p.Zone
		if old != nil && zoneOK(old.Guest.Zone) {
			zone, d["Ask"] = old.Guest.Zone, false
		}
	}
	loc := hours.Zone(zone)
	who := atoi(r.FormValue("with"))
	if p.How != "guest" || !slices.Contains(p.People, who) {
		who = 0
	}
	except := int64(0)
	if old != nil {
		except = old.ID
	}
	list, err := p.free(ctx, s.DB.Sys, time.Now(), time.Now().AddDate(0, 0, p.Days+1), except)
	if err != nil {
		return err
	}
	base := url.Values{"tz": {zone}}
	if who != 0 {
		base.Set("with", itoa(who))
	}
	href := func(k, v string) string {
		q := url.Values{}
		for a, b := range base {
			q[a] = b
		}
		q.Set(k, v)
		return "?" + q.Encode()
	}
	type dayRow struct {
		Key, Name, Date, Link string
		On                    bool
		N                     int
	}
	days, times := []dayRow{}, []M{}
	want := r.FormValue("day")
	for _, x := range list {
		if who != 0 && !slices.Contains(x.Free, who) {
			continue
		}
		t := x.At.In(loc)
		k := t.Format("2006-01-02")
		if len(days) == 0 || days[len(days)-1].Key != k {
			days = append(days, dayRow{Key: k, Name: t.Format("Mon"), Date: t.Format("2 Jan"), Link: href("day", k)})
		}
		days[len(days)-1].N++
	}
	at := slices.IndexFunc(days, func(x dayRow) bool { return x.Key == want })
	if at < 0 && len(days) > 0 {
		at = 0
	}
	if at >= 0 {
		days[at].On = true
		for _, x := range list {
			if t := x.At.In(loc); t.Format("2006-01-02") == days[at].Key && (who == 0 || slices.Contains(x.Free, who)) {
				q := href("at", x.At.UTC().Format(time.RFC3339))
				times = append(times, M{"Clock": t.Format("15:04"), "Link": q})
			}
		}
		d["DayName"] = hoursDay(days[at].Key, loc)
		const width = 7
		from := at / width * width
		if from > 0 {
			d["Earlier"] = days[from-1].Link
		}
		if from+width < len(days) {
			d["Later"] = days[from+width].Link
		}
		days = days[from:min(from+width, len(days))]
	}
	d["Days"], d["Times"], d["Zone"], d["ZoneName"] = days, times, zone, strings.ReplaceAll(zone, "_", " ")
	zones := []M{}
	for _, z := range append([]string{zone}, bookZones...) {
		if z == zone && len(zones) > 0 {
			continue
		}
		zones = append(zones, M{"ID": z, "Name": strings.ReplaceAll(z, "_", " "), "On": z == zone})
	}
	d["Zones"], d["With"] = zones, who
	if p.How == "guest" && old == nil && len(p.People) > 1 {
		rows, err := s.DB.Sys.Query(ctx, "SELECT id,name FROM users WHERE id=ANY($1) ORDER BY name", p.People)
		if err != nil {
			return err
		}
		people := []M{{"Name": "Anyone", "Link": "?" + url.Values{"tz": {zone}}.Encode(), "On": who == 0}}
		var n int64
		var name string
		if _, err = pgx.ForEachRow(rows, []any{&n, &name}, func() error {
			people = append(people, M{"Name": name, "Link": "?" + url.Values{"tz": {zone}, "with": {itoa(n)}}.Encode(), "On": who == n})
			return nil
		}); err != nil {
			return err
		}
		d["People"] = people
	}
	if t, err := time.Parse(time.RFC3339, r.FormValue("at")); err == nil {
		if slices.ContainsFunc(list, func(x freeTime) bool { return x.At.Equal(t) && (who == 0 || slices.Contains(x.Free, who)) }) {
			d["At"], d["AtName"] = t.UTC().Format(time.RFC3339), when(t, zone)
			d["Back"] = href("day", t.In(loc).Format("2006-01-02"))
		} else if d["Bad"] == nil {
			d["Bad"] = "This time was taken a moment ago. Choose another one."
		}
	}
	return nil
}

func hoursDay(key string, loc *time.Location) string {
	t, _ := time.ParseInLocation("2006-01-02", key, loc)
	return t.Format("Monday, 2 January")
}

func (s *Server) bookingRoutes() {
	gone := func(w http.ResponseWriter) error { http.Error(w, "This page does not exist.", 404); return nil }
	page := func(f func(w http.ResponseWriter, r *http.Request, p *bookPage, d M) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			if !s.limits.ok("book:"+s.ip(r), 90, time.Minute) {
				return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
			}
			p, err := s.bookPage(r.Context(), "p.code=$1", r.PathValue("code"))
			if err != nil || !p.On {
				return gone(w)
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			v := map[string]string{}
			my, me := s.acctOf(r, p.Company)
			me.fill(v)
			return f(w, r, p, M{"P": p, "Company": p.Co, "Phone": p.NeedPhone, "Mail": p.NeedEmail, "V": v, "My": my})
		}
	}
	s.public("GET /book/{code}", page(func(w http.ResponseWriter, r *http.Request, p *bookPage, d M) error {
		if err := s.bookTimes(r, p, nil, d); err != nil {
			return err
		}
		return s.bookShow(w, d, 200)
	}))
	s.public("POST /book/{code}", page(func(w http.ResponseWriter, r *http.Request, p *bookPage, d M) error {
		ctx := r.Context()
		vals := map[string]string{}
		if r.ParseForm() != nil {
			return bad("The form could not be read.")
		}
		for k := range r.PostForm {
			vals[k] = strings.TrimSpace(r.PostForm.Get(k))
		}
		d["V"] = vals
		again := func(msg string) error {
			d["Bad"] = msg
			if err := s.bookTimes(r, p, nil, d); err != nil {
				return err
			}
			return s.bookShow(w, d, 409)
		}
		if vals["_website"] != "" { // a hidden field that only robots fill in
			return s.bookShow(w, M{"P": p, "Company": p.Co, "Robot": true}, 200)
		}
		if !s.limits.ok("booking-try:"+s.ip(r), 60, 10*time.Minute) {
			return again("Too many tries from here. Try again in some minutes.")
		}
		at, err := time.Parse(time.RFC3339, vals["at"])
		if err != nil {
			return again("Choose a time.")
		}
		g := guest{Name: cutRunes(vals["name"], 150), Phone: vals["phone"], Email: vals["email"], Zone: p.Zone}
		if zoneOK(vals["tz"]) {
			g.Zone = vals["tz"]
		}
		if g.Name == "" {
			return again("Enter your name.")
		}
		if n := NormPhone(g.Phone, s.countryOf(ctx, p.Company)); p.NeedPhone && !numberOK.MatchString(n) {
			return again("Enter your phone number with the area code.")
		}
		if g.Email != "" || p.NeedEmail {
			if g.Email, err = mail.Address(g.Email); err != nil {
				return again("Enter a full email address.")
			}
		}
		for i, q := range p.Questions {
			v := vals[fmt.Sprintf("q%d", i)]
			if v == "" && q.Need {
				return again("Answer this question: " + q.Name)
			}
			if v != "" {
				g.Answers = append(g.Answers, [2]string{q.Name, cutRunes(v, 2000)})
			}
		}
		who := atoi(vals["with"])
		if p.How != "guest" || !slices.Contains(p.People, who) {
			who = 0
		}
		in := leadIn{Name: g.Name, Phone: g.Phone, Email: g.Email}
		if p.Tag != "" {
			in.Tags = []string{p.Tag}
		}
		// A time that is gone must not make a contact.
		if l, e := p.free(ctx, s.DB.Sys, at.Add(-time.Minute), at.Add(time.Minute), 0); e != nil {
			return e
		} else if len(l) == 0 {
			return again("This time was taken a moment ago. Choose another one.")
		}
		if !s.limits.ok("booking:"+s.ip(r), 10, 10*time.Minute) || !s.limits.ok("booking-page:"+itoa(p.ID), 200, time.Hour) { // mistakes in the form do not count
			return again("Too many bookings from here. Try again in some minutes.")
		}
		contact, fresh, err := s.lead(ctx, p.Company, "api", in)
		var e *Err
		if errors.As(err, &e) {
			return again(e.Message)
		} else if err != nil {
			return err
		}
		m, err := s.bookTime(ctx, p, at, who, g, contact, nil)
		if errors.Is(err, errTaken) {
			return again("This time was taken a moment ago. Choose another one.")
		} else if err != nil {
			return err
		}
		if fresh { // a new customer stays with the person of the meeting
			s.DB.Sys.Exec(ctx, "UPDATE contacts SET owner_id=$2 WHERE id=$1 AND owner_id IS NULL", contact, m.User)
		}
		http.Redirect(w, r, "/booked/"+m.Code+"?new=1", http.StatusSeeOther)
		return nil
	}))
	mine := func(f func(w http.ResponseWriter, r *http.Request, m *meeting, p *bookPage, d M) error) func(http.ResponseWriter, *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			if !s.limits.ok("book:"+s.ip(r), 90, time.Minute) {
				return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
			}
			m, err := s.meetingBy(r.Context(), "m.code=$1 AND m.page_id IS NOT NULL", r.PathValue("code"))
			if err != nil {
				return gone(w)
			}
			p, err := s.bookPage(r.Context(), "p.id=$1", *m.Page)
			if err != nil {
				return gone(w)
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			can := p.On && m.Status == "planned" && time.Until(m.Starts) > time.Duration(p.Change)*time.Minute
			d := M{"P": p, "Company": p.Co, "Meeting": m, "When": when(m.Starts, first(m.Guest.Zone, p.Zone)), "Where": m.where(), "Can": can, "Past": m.Starts.Before(time.Now()), "New": r.URL.Query().Get("new") != "", "V": map[string]string{}}
			d["My"], _ = s.acctOf(r, p.Company)
			return f(w, r, m, p, d)
		}
	}
	s.public("GET /booked/{code}", mine(func(w http.ResponseWriter, r *http.Request, m *meeting, p *bookPage, d M) error {
		return s.bookShow(w, d, 200)
	}))
	s.public("GET /booked/{code}/meeting.ics", mine(func(w http.ResponseWriter, r *http.Request, m *meeting, p *bookPage, d M) error {
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="meeting.ics"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(s.meetingICS(m, true)))
		return nil
	}))
	s.public("GET /booked/{code}/move", mine(func(w http.ResponseWriter, r *http.Request, m *meeting, p *bookPage, d M) error {
		if d["Can"] != true {
			http.Redirect(w, r, "/booked/"+m.Code, http.StatusSeeOther)
			return nil
		}
		d["Move"] = true
		if err := s.bookTimes(r, p, m, d); err != nil {
			return err
		}
		return s.bookShow(w, d, 200)
	}))
	s.public("POST /booked/{code}/move", mine(func(w http.ResponseWriter, r *http.Request, m *meeting, p *bookPage, d M) error {
		at, err := time.Parse(time.RFC3339, r.FormValue("at"))
		if d["Can"] == true && err == nil {
			who := int64(0)
			if p.How == "guest" {
				who = m.User
			}
			if _, err = s.bookTime(r.Context(), p, at, who, m.Guest, 0, m); errors.Is(err, errTaken) {
				d["Move"], d["Bad"] = true, "This time was taken a moment ago. Choose another one."
				if err := s.bookTimes(r, p, m, d); err != nil {
					return err
				}
				return s.bookShow(w, d, 409)
			} else if err != nil {
				return err
			}
		}
		http.Redirect(w, r, "/booked/"+m.Code, http.StatusSeeOther)
		return nil
	}))
	s.public("POST /booked/{code}/cancel", mine(func(w http.ResponseWriter, r *http.Request, m *meeting, p *bookPage, d M) error {
		if d["Can"] == true {
			tag, err := s.DB.Sys.Exec(r.Context(), "UPDATE meetings SET status='cancelled',seq=seq+1,updated_at=now() WHERE id=$1 AND status='planned'", m.ID)
			if err != nil {
				return err
			}
			if m.Status, m.Seq = "cancelled", m.Seq+1; tag.RowsAffected() == 1 {
				s.meetingTell(r.Context(), m, "cancelled", 0)
				s.changed("meetings", m.Company)
			}
		}
		http.Redirect(w, r, "/booked/"+m.Code, http.StatusSeeOther)
		return nil
	}))
	// The team books for a customer on the phone with the same free times.
	s.handle("GET /api/booking-pages/{id}/times", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		p, err := s.bookPage(r.Context(), "p.id=$1", n)
		if err != nil || p.Company != id.Company {
			return nil, notFound()
		}
		l, err := p.free(r.Context(), s.DB.Sys, time.Now(), time.Now().AddDate(0, 0, min(p.Days, 60)+1), 0)
		if err != nil {
			return nil, err
		}
		out := []M{}
		for _, x := range l {
			out = append(out, M{"at": x.At, "free": len(x.Free)})
		}
		return M{"times": out, "url": s.site(id.Company) + "/book/" + p.Code}, nil
	})
	s.handle("POST /api/booking-pages/{id}/book", "contacts.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			At      time.Time
			Contact int64 `json:"contact_id"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		p, err := s.bookPage(r.Context(), "p.id=$1", n)
		if err != nil || p.Company != id.Company || !p.On {
			return nil, notFound()
		}
		g := guest{Zone: p.Zone}
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), "SELECT name,phone_norm,email FROM contacts WHERE id=$1", in.Contact).Scan(&g.Name, &g.Phone, &g.Email)
		})
		if err != nil {
			return nil, badField("contact_id", "Choose a contact.")
		}
		m, err := s.bookTime(r.Context(), p, in.At, 0, g, in.Contact, nil)
		if errors.Is(err, errTaken) {
			return nil, conflict("This time was taken a moment ago. Choose another one.")
		} else if err != nil {
			return nil, err
		}
		s.DB.Sys.Exec(r.Context(), "UPDATE meetings SET created_by=$2 WHERE id=$1", m.ID, id.User)
		s.audit(r, id, "booked", "meetings", m.ID, nil)
		return M{"id": m.ID, "user": m.Host, "starts_at": m.Starts}, nil
	})
}
