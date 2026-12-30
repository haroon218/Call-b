package api

import (
	"context"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/secure"
)

// The pages of the rewards for customers: the own page of a member, the page where one asks for it, and the page a friend sees.

//go:embed rewards.html
var rewardFiles embed.FS
var rewardTmpl = template.Must(template.New("rewards.html").Funcs(template.FuncMap{"num": pointNum, "cap": upper}).ParseFS(rewardFiles, "rewards.html"))

func (s *Server) rewardHTML(w http.ResponseWriter, r *http.Request, u *rewardSetup, d M, code int) error {
	b := s.brand(r.Context(), u.Company)
	nonce, h := secure.Token(16), w.Header()
	d["Nonce"], d["U"], d["Look"], d["Company"] = nonce, u, b.page(), first(b.Customer, s.companyName(r.Context(), u.Company))
	d["My"], _ = s.acctOf(r, u.Company)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' https: data:; script-src 'nonce-"+nonce+"'; form-action 'self'; base-uri 'none'")
	w.WriteHeader(code)
	return rewardTmpl.Execute(w, d)
}

func (s *Server) rewardSlow(r *http.Request) error {
	if !s.limits.ok("rewards:"+s.ip(r), 60, time.Minute) {
		return &Err{429, "slow_down", "Too many requests. Wait a minute.", ""}
	}
	return nil
}

func gonePage(w http.ResponseWriter) error {
	http.Error(w, "This page does not exist any more.", 404)
	return nil
}

// friendCookie remembers in a browser whose page was open there. Whoever opens their own friend link in it is no friend.
const friendCookie = "sy_member"

type pageLevel struct {
	Name, Perks   string
	Starts, Times float64
	Bonus         int
	Mine          bool
}

type pageGift struct {
	ID          int64
	Name, Note  string
	Points      int
	Level       string
	Starts      *float64
	Most, Taken int
	Gives       string
	Can         bool
	Why         string
	Share       int
}

type pageMove struct {
	Kind, Act, State, Note, Code string
	Points                       int
	At                           time.Time
	Good                         *time.Time
	Until                        *time.Time
	Open, Used                   bool
	ID                           int64
	When, What, Extra            string
}

func (s *Server) rewardPage(w http.ResponseWriter, r *http.Request) error {
	if err := s.rewardSlow(r); err != nil {
		return err
	}
	ctx, code := r.Context(), r.PathValue("code")
	var contact, company int64
	var name, friend, level string
	var have, wait int
	var counts float64
	var levelID *int64
	var birthday, last *time.Time
	var blocked bool
	err := s.DB.Sys.QueryRow(ctx, "SELECT m.contact_id,m.company_id,k.name,m.friend_code,m.balance,m.waiting,m.counts::float8,m.level_id,m.birthday::timestamptz,m.last_at,m.blocked FROM reward_members m JOIN contacts k ON k.id=m.contact_id WHERE m.code=$1", code).
		Scan(&contact, &company, &name, &friend, &have, &wait, &counts, &levelID, &birthday, &last, &blocked)
	if db.NotFound(err) {
		return gonePage(w)
	} else if err != nil {
		return err
	}
	u, err := s.rewardsOf(ctx, "r.company_id=$1", company)
	if err != nil || !u.Live {
		return gonePage(w)
	}
	if !u.On || blocked {
		return s.rewardHTML(w, r, u, M{"Page": "rest", "Blocked": blocked}, 200)
	}
	d := M{"Page": "member"}
	if r.Method == "POST" {
		if err := r.ParseForm(); err != nil {
			return bad("The form cannot be read.")
		}
		switch r.PostForm.Get("act") {
		case "take":
			g, err := s.rewardTake(ctx, u, contact, atoi(r.PostForm.Get("gift")), first(r.PostForm.Get("once"), secure.Token(8)), 0)
			var e *Err
			if errors.Is(err, errTwice) {
				http.Redirect(w, r, r.URL.Path+"#history", http.StatusSeeOther)
				return nil
			} else if errors.As(err, &e) {
				d["Bad"] = e.Message
			} else if err != nil {
				return err
			} else {
				http.Redirect(w, r, r.URL.Path+"?got="+itoa(g.ID), http.StatusSeeOther)
				return nil
			}
		case "birthday":
			t, err := time.Parse("2006-01-02", r.PostForm.Get("birthday"))
			if err != nil || t.After(time.Now().AddDate(-10, 0, 0)) || t.Year() < 1900 {
				d["Bad"] = "Please check the date."
				break
			}
			if _, err = s.DB.Sys.Exec(ctx, "UPDATE reward_members SET birthday=$2,birthday_at=now() WHERE contact_id=$1 AND birthday IS NULL", contact, t); err != nil {
				return err
			}
			s.touchRewards(ctx, company)
			http.Redirect(w, r, r.URL.Path+"?saved=1", http.StatusSeeOther)
			return nil
		}
	} else {
		s.DB.Sys.Exec(ctx, "UPDATE reward_members SET seen_at=now(),ip=$2 WHERE contact_id=$1", contact, s.ip(r))
	}
	http.SetCookie(w, &http.Cookie{Name: friendCookie, Value: friend, Path: "/friend/", MaxAge: 180 * 86400, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(s.site(company), "https")})

	levels, err := collect[pageLevel](s, ctx, "SELECT name,perks,starts::float8,times::float8,bonus,id=$2 FROM reward_levels WHERE company_id=$1 ORDER BY starts", company, deref(levelID))
	if err != nil {
		return err
	}
	high := -1.0
	for i, l := range levels {
		if l.Mine {
			level, high = l.Name, l.Starts
		}
		if l.Starts > counts && d["Next"] == nil {
			d["Next"], d["Left"] = l.Name, s.levelWords(u, l.Starts-counts)
			from := 0.0
			if i > 0 {
				from = levels[i-1].Starts
			}
			d["Way"] = int(max(2, min(100, 100*(counts-from)/max(1, l.Starts-from))))
		}
	}
	gifts, err := collect[pageGift](s, ctx, `SELECT g.id,g.name,g.note,g.points,coalesce(l.name,''),l.starts::float8,g.at_most,(SELECT count(*) FROM reward_moves v WHERE v.contact_id=$2 AND v.gift_id=g.id AND v.kind='gift' AND v.state='good')::int,'',false,'',0
		FROM reward_gifts g LEFT JOIN reward_levels l ON l.id=g.level_id LEFT JOIN coupons c ON c.id=g.coupon_id WHERE g.company_id=$1 AND g.enabled AND (g.by_hand OR c.enabled AND (c.ends_at IS NULL OR c.ends_at>now())) ORDER BY g.points,g.id`, company, contact)
	if err != nil {
		return err
	}
	for i := range gifts {
		g := &gifts[i]
		g.Share = int(min(100, 100*float64(have)/float64(g.Points)))
		switch {
		case g.Starts != nil && high < *g.Starts:
			g.Why = "For the level " + g.Level
		case g.Most > 0 && g.Taken >= g.Most:
			g.Why = "You had it already"
		case have < g.Points:
			g.Why = pointNum(g.Points-have) + " more"
		default:
			g.Can = true
		}
	}
	moves, err := collect[pageMove](s, ctx, `SELECT v.kind,v.act,v.state,v.note,v.code,v.points,v.at,v.good_at,v.until,v.open,v.code<>'' AND EXISTS (SELECT 1 FROM coupon_codes c WHERE c.contact_id=v.contact_id AND c.code=v.code AND c.used_at IS NOT NULL),v.id,'','',''
		FROM reward_moves v WHERE v.contact_id=$1 AND (v.state<>'gone' OR v.kind='order') ORDER BY v.at DESC,v.id DESC LIMIT 40`, contact)
	if err != nil {
		return err
	}
	for i := range moves {
		m := &moves[i]
		m.When, m.What = s.dayWords(ctx, company, &m.At), moveWords(m.Kind, m.Act)
		switch {
		case m.Kind == "gift" || m.Kind == "level" || m.Kind == "hand":
			m.What = first(m.Note, m.What)
		case m.Kind == "friend" && m.Note != "":
			m.What = firstName(m.Note) + " ordered"
		}
		switch {
		case m.State == "gone":
			m.Extra = "Cancelled"
		case m.State == "waiting" && m.Good != nil:
			m.Extra = "Counts from " + s.dayWords(ctx, company, m.Good)
		case m.State == "waiting" || m.State == "held":
			m.Extra = "Counts after the order arrived"
		case m.Used:
			m.Extra = "Used"
		case m.Until != nil && m.Until.Before(time.Now()):
			m.Extra = "Ended"
		case m.Until != nil:
			m.Extra = "Good until " + s.dayWords(ctx, company, m.Until)
		case m.Open:
			m.Extra = "We contact you about it"
		}
		if itoa(m.ID) == r.URL.Query().Get("got") {
			d["Got"] = m
		}
	}
	type line struct{ What, Get string }
	ways := []line{}
	if u.Points > 0 {
		ways = append(ways, line{"Every " + cash(u.Per, u.Money) + " that you spend", pointNum(u.Points)})
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT act,points FROM reward_ways WHERE company_id=$1 AND enabled ORDER BY points DESC", company)
	if err != nil {
		return err
	}
	for _, x := range must(pgx.CollectRows(rows, pgx.RowToStructByPos[struct {
		Act    string
		Points int
	}])) {
		if t := map[string]string{"first": "Your first order", "birthday": "Your birthday", "review": "A review of something you bought, good or bad", "survey": "An answer to our questions", "news": "Confirm your email address", "profile": "Your phone number, email, city and birthday are complete"}[x.Act]; t != "" {
			ways = append(ways, line{t, pointNum(x.Points)})
		}
		if x.Act == "birthday" || x.Act == "profile" {
			d["AskBirthday"] = birthday == nil
		}
	}
	if u.Months > 0 && have > 0 && last != nil {
		end := last.AddDate(0, u.Months, 0)
		d["Ends"] = s.dayWords(ctx, company, &end) + " " + end.Format("2006")
	}
	if u.FriendOn {
		link := s.site(company) + "/friend/" + friend
		d["Friend"], d["FriendGets"] = link, s.friendGets(ctx, u)
		d["Share"] = template.URL("https://wa.me/?text=" + url.QueryEscape(first(u.FriendWords, "I like this shop. With my link you get something for your first order:")+" "+link))
		d["Mail"] = template.URL("mailto:?subject=" + url.PathEscape(first(s.brand(ctx, company).Customer, s.companyName(ctx, company))) + "&body=" + url.PathEscape(first(u.FriendWords, "I like this shop. With my link you get something for your first order:")+" "+link))
		var n, good int
		s.DB.Sys.QueryRow(ctx, "SELECT count(*),count(*) FILTER (WHERE state='good') FROM reward_friends WHERE contact_id=$1 AND state<>'refused'", contact).Scan(&n, &good)
		d["Friends"], d["FriendsGood"], d["FriendFrom"] = n, good, cash(u.FriendMin, u.Money)
	}
	d["Name"], d["Have"], d["Wait"], d["Level"], d["Levels"], d["Gifts"], d["Moves"], d["Ways"], d["Saved"], d["Once"] = firstName(name), have, wait, level, levels, gifts, moves, ways, r.URL.Query().Get("saved") != "", secure.Token(8)
	return s.rewardHTML(w, r, u, d, 200)
}

func collect[T any](s *Server, ctx context.Context, q string, args ...any) ([]T, error) {
	rows, err := s.DB.Sys.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}

func (s *Server) levelWords(u *rewardSetup, n float64) string {
	if u.By == "points" {
		return pointNum(int(n)) + " " + u.Unit
	}
	return cash(n, u.Money)
}

func moveWords(kind, act string) string {
	if w := rewardWayOf(act); kind == "way" && w != nil {
		return map[string]string{"join": "Welcome", "first": "First order", "birthday": "Happy birthday", "review": "Your review", "survey": "Your answer", "news": "Email address confirmed", "profile": "Your details"}[act]
	}
	return map[string]string{"order": "Order", "back": "Order came back or was cancelled", "way": "Thank you", "friend": "A friend ordered", "level": "New level", "gift": "Gift", "hand": "From our team", "expired": "Not used in time"}[kind]
}

func (s *Server) friendGets(ctx context.Context, u *rewardSetup) string {
	if u.FriendCoupon == nil {
		return ""
	}
	c, err := s.couponOf(ctx, u.Company, *u.FriendCoupon)
	if err != nil || !c.On || c.Ends != nil && c.Ends.Before(time.Now()) {
		return ""
	}
	t := c.tells()
	if c.Min > 0 {
		t += ", from an order of " + cash(c.Min, first(c.Money, u.Money))
	}
	return t
}

// rewardAsk is the page of the program: who types an email address or phone number gets the link to their own page there.
// It never says if somebody is a customer.
func (s *Server) rewardAsk(w http.ResponseWriter, r *http.Request) error {
	if err := s.rewardSlow(r); err != nil {
		return err
	}
	ctx := r.Context()
	u, err := s.rewardsOf(ctx, "r.code=$1", r.PathValue("code"))
	if db.NotFound(err) || err == nil && !u.Live {
		return gonePage(w)
	} else if err != nil {
		return err
	}
	if !u.On {
		return s.rewardHTML(w, r, u, M{"Page": "rest"}, 200)
	}
	_, noSMS := s.smsFrom(ctx, u.Company, 0)
	d := M{"Page": "ask", "SMS": noSMS == nil, "Gifts": must(collect[pageGift](s, ctx, "SELECT g.id,g.name,g.note,g.points,'',NULL::float8,0,0,'',false,'',0 FROM reward_gifts g LEFT JOIN coupons c ON c.id=g.coupon_id WHERE g.company_id=$1 AND g.enabled AND (g.by_hand OR c.enabled) ORDER BY g.points LIMIT 6", u.Company))}
	if u.Points > 0 {
		d["Every"] = cash(u.Per, u.Money)
	}
	if r.Method != "POST" {
		d["Done"] = r.URL.Query().Get("sent") != ""
		return s.rewardHTML(w, r, u, d, 200)
	}
	if err := r.ParseForm(); err != nil {
		return bad("The form cannot be read.")
	}
	name, to := cutRunes(strings.TrimSpace(r.PostForm.Get("name")), 150), strings.TrimSpace(r.PostForm.Get("to"))
	d["To"], d["Name"] = to, name
	no := func(t string) error { d["Bad"] = t; return s.rewardHTML(w, r, u, d, 200) }
	if r.PostForm.Get("_website") != "" {
		http.Redirect(w, r, r.URL.Path+"?sent=1", http.StatusSeeOther)
		return nil
	}
	mail, phone := strings.ToLower(to), ""
	if !mailWord.MatchString(mail) {
		mail = ""
		if noSMS != nil {
			return no("This email address is not complete.")
		}
		if phone, err = s.cleanPhone(ctx, u.Company, to); err != nil || phone == "" {
			return no("Type a complete email address or phone number.")
		}
	}
	if !s.limits.ok("rewards-ask:"+s.ip(r), 6, time.Hour) || !s.limits.ok("rewards-to:"+itoa(u.Company)+":"+mail+phone, 3, time.Hour) {
		return no("That was often. Please try again in an hour.")
	}
	contact, _, err := s.rewardContact(ctx, u, name, phone, mail)
	if err != nil {
		return err
	}
	fresh, err := s.rewardJoin(ctx, u, contact, "page")
	if err != nil {
		return err
	}
	if err = s.rewardSend(ctx, u, contact, mail, phone, fresh); err != nil {
		slog.Warn("link to the rewards page", "company", u.Company, "err", err)
		return no("We cannot send you anything at the moment. Please try again later.")
	}
	http.Redirect(w, r, r.URL.Path+"?sent=1", http.StatusSeeOther)
	return nil
}

// rewardSend sends the own page to where somebody asked for it.
func (s *Server) rewardSend(ctx context.Context, u *rewardSetup, contact int64, mail, phone string, fresh bool) error {
	var code string
	if err := s.DB.Sys.QueryRow(ctx, "SELECT code FROM reward_members WHERE contact_id=$1", contact).Scan(&code); err != nil {
		return err
	}
	link := s.rewardLink(u, code)
	if mail == "" {
		_, err := s.sendSMS(ctx, outSMS{Company: u.Company, Phone: phone, Contact: contact, Source: "rewards", Text: u.Name + ": your own page " + link})
		return err
	}
	text := "here is your page with your " + u.Unit + ". Keep the link for yourself: who has it can use your " + u.Unit + "."
	if fresh {
		text = "welcome. This is your own page: you see your " + u.Unit + " and what you get for them. Keep the link for yourself: who has it can use your " + u.Unit + "."
	}
	return s.rewardMail(ctx, u, contact, mail, map[bool]string{true: "Welcome to " + u.Name, false: "Your page: " + u.Name}[fresh], "Hello {{first_name}},\n\n"+text, "Open my page", link, false)
}

func (s *Server) rewardContact(ctx context.Context, u *rewardSetup, name, phone, mail string) (id int64, fresh bool, err error) {
	err = s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND ($3<>'' AND lower(email)=$3 OR $3='' AND $2<>'' AND phone_norm=$2) ORDER BY id LIMIT 1", u.Company, phone, mail).Scan(&id)
	if db.NotFound(err) {
		fresh = true
		err = s.DB.Sys.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,email,source) VALUES($1,$2,$3,$3,$4,'rewards') RETURNING id", u.Company, first(name, mail, phone), phone, mail).Scan(&id)
		if err == nil {
			s.Emit(u.Company, "contact.created", M{"contact_id": id, "id": id, "name": first(name, mail, phone), "email": mail, "phone": phone, "source": "rewards"})
		}
	}
	return id, fresh, err
}

// ── friends ──

// sameMail is an address without what somebody adds to make a second one of it.
func sameMail(m string) string {
	name, host, _ := strings.Cut(strings.ToLower(strings.TrimSpace(m)), "@")
	name, _, _ = strings.Cut(name, "+")
	if host == "gmail.com" || host == "googlemail.com" {
		name, host = strings.ReplaceAll(name, ".", ""), "gmail.com"
	}
	return name + "@" + host
}

var noLetters = regexp.MustCompile(`[^\p{L}]+`)

// friendSigns says what looks as if somebody brought themselves. One of them alone proves nothing, so a person decides.
func friendSigns(nameA, mailA, ipA, nameB, mailB, ipB string, device bool) []string {
	l := []string{}
	if device {
		l = append(l, "device")
	}
	if ipA != "" && ipA == ipB {
		l = append(l, "ip")
	}
	plain := func(t string) string { return strings.ToLower(noLetters.ReplaceAllString(t, "")) }
	if a, b := plain(nameA), plain(nameB); len(a) > 5 && a == b && !strings.Contains(nameB, "@") {
		l = append(l, "name")
	}
	a, _, _ := strings.Cut(sameMail(mailA), "@")
	b, _, _ := strings.Cut(sameMail(mailB), "@")
	if a, b = plain(a), plain(b); len(a) > 5 && a == b {
		l = append(l, "email")
	}
	return l
}

func (s *Server) friendPage(w http.ResponseWriter, r *http.Request) error {
	if err := s.rewardSlow(r); err != nil {
		return err
	}
	ctx, code := r.Context(), strings.ToUpper(r.PathValue("code"))
	var by, company int64
	var name, mail, phone, ip string
	err := s.DB.Sys.QueryRow(ctx, "SELECT m.contact_id,m.company_id,k.name,k.email,k.phone_norm,m.ip FROM reward_members m JOIN contacts k ON k.id=m.contact_id WHERE m.friend_code=$1 AND NOT m.blocked ORDER BY m.id LIMIT 1", code).Scan(&by, &company, &name, &mail, &phone, &ip)
	if db.NotFound(err) {
		return gonePage(w)
	} else if err != nil {
		return err
	}
	u, err := s.rewardsOf(ctx, "r.company_id=$1", company)
	if err != nil || !u.Live || !u.On || !u.FriendOn {
		return gonePage(w)
	}
	d := M{"Page": "friend", "By": publicName(name), "Gets": s.friendGets(ctx, u), "Done": r.URL.Query().Get("sent") != ""}
	if u.FriendMin > 0 {
		d["From"] = cash(u.FriendMin, u.Money)
	}
	if r.Method != "POST" {
		return s.rewardHTML(w, r, u, d, 200)
	}
	if err := r.ParseForm(); err != nil {
		return bad("The form cannot be read.")
	}
	his, to := cutRunes(strings.TrimSpace(r.PostForm.Get("name")), 150), strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	d["To"], d["Name"] = to, his
	no := func(t string) error { d["Bad"] = t; return s.rewardHTML(w, r, u, d, 200) }
	if r.PostForm.Get("_website") != "" {
		http.Redirect(w, r, r.URL.Path+"?sent=1", http.StatusSeeOther)
		return nil
	}
	if !mailWord.MatchString(to) {
		return no("This email address is not complete.")
	}
	if !s.limits.ok("friend:"+s.ip(r), 6, time.Hour) || !s.limits.ok("friend-to:"+itoa(company)+":"+sameMail(to), 3, time.Hour) {
		return no("That was often. Please try again in an hour.")
	}
	cookie, _ := r.Cookie(friendCookie)
	if err := s.friendAdd(ctx, u, by, name, mail, ip, his, to, s.ip(r), cookie != nil && cookie.Value == code); err != nil {
		slog.Warn("friend", "company", company, "err", err)
		return no("We cannot send you anything at the moment. Please try again later.")
	}
	http.Redirect(w, r, r.URL.Path+"?sent=1", http.StatusSeeOther)
	return nil
}

// friendAdd writes down who brought whom and sends the coupon. What goes wrong is only said in the email, so that the page tells nobody who is a customer.
func (s *Server) friendAdd(ctx context.Context, u *rewardSetup, by int64, byName, byMail, byIP, name, mail, ip string, device bool) error {
	sorry := func(contact int64, text string) error {
		return s.rewardMail(ctx, u, contact, mail, "About your invitation", "Hello,\n\n"+text, "Our program", s.site(u.Company)+"/rewards/in/"+u.Code, false)
	}
	if sameMail(mail) == sameMail(byMail) {
		return sorry(by, "this invitation is your own. It works for a friend who has not ordered from us yet.")
	}
	contact, _, err := s.rewardContact(ctx, u, name, "", mail)
	if err != nil {
		return err
	}
	var bought, twin bool // also under another spelling of the same address
	if err = s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM sale_states($1) e WHERE e.contact_id=$2 AND e.state<>'gone'),EXISTS (SELECT 1 FROM reward_friends f JOIN contacts k ON k.id=f.friend_id WHERE f.company_id=$1 AND f.friend_id<>$2 AND same_mail(k.email)=$3)", u.Company, contact, sameMail(mail)).Scan(&bought, &twin); err != nil {
		return err
	}
	if contact == by || bought || twin {
		return sorry(contact, "invitations are for people who order from us for the first time. You take part in our own program anyway: with every order you collect "+u.Unit+".")
	}
	signs := friendSigns(byName, byMail, byIP, name, mail, ip, device)
	var id, owner int64
	err = s.DB.Sys.QueryRow(ctx, "INSERT INTO reward_friends(company_id,contact_id,friend_id,ip,signs) VALUES($1,$2,$3,$4,$5) ON CONFLICT (company_id,friend_id) WHERE friend_id IS NOT NULL DO UPDATE SET friend_id=excluded.friend_id RETURNING id,contact_id", u.Company, by, contact, ip, signs).Scan(&id, &owner)
	if err != nil {
		return err
	}
	if gets := s.friendGets(ctx, u); gets != "" {
		g, err := s.giveCode(ctx, u.Company, *u.FriendCoupon, contact, "friend")
		if errors.Is(err, errUsedCode) {
			return sorry(contact, "you have used your invitation already. Thank you!")
		} else if err != nil {
			return err
		}
		s.DB.Sys.Exec(ctx, "UPDATE reward_friends SET code=$2,code_id=(SELECT id FROM coupon_codes WHERE company_id=$3 AND contact_id=$4 AND code=$2 AND NOT shared ORDER BY id DESC LIMIT 1) WHERE id=$1", id, g.Code, u.Company, contact)
		until := ""
		if g.Until != nil {
			until = " It is good until " + s.dayWords(ctx, u.Company, g.Until) + "."
		}
		err = s.rewardMail(ctx, u, contact, mail, "Your code: "+g.Code, "Hello {{first_name}},\n\n"+publicName(byName)+" invited you. Your code for the first order:\n\n**"+g.Code+"**\n\n"+upper(gets)+"."+until, "To the shop", u.Shop, false)
		if err != nil {
			return err
		}
	} else if err = s.rewardMail(ctx, u, contact, mail, "Welcome", "Hello {{first_name}},\n\n"+publicName(byName)+" invited you. We are glad that you are here.", "To the shop", u.Shop, false); err != nil {
		return err
	}
	s.Emit(u.Company, "friend.joined", M{"contact_id": contact, "name": name, "email": mail, "brought_by": owner, "friend_id": id})
	s.changed("reward_friends", u.Company)
	return nil
}
