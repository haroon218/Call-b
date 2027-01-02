package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/jackc/pgx/v5"
)

// Safe sending: is a domain trusted, which emails came back, whom to leave in peace, and when a campaign stops by itself.

func init() {
	define(&Resource{Name: "mail_blocked", Label: "Blocked addresses", One: "address", Table: "mail_blocked", View: "settings.edit|outreach.view", Edit: "settings.edit|outreach.edit", Search: []string{"address", "detail"}, Order: "t.blocked_at DESC", Where: "t.why<>''", Empty: "Nobody is blocked. Addresses that do not exist arrive here by themselves.",
		Fields: []Field{f("address", "Address", "email").R().O().L(), f("why", "Why", "enum").E("returned", "spam", "hand").RO().L(), f("detail", "Note", "text").L(), f("blocked_at", "Since", "ts").RO().L()},
		Before: func(h *hook) error {
			if !h.New {
				return nil
			}
			a, err := mail.Address(h.str("address"))
			if err != nil {
				return badField("address", "Enter one email address.")
			}
			// an address that only came back for a short time is known already
			if _, err = h.Tx.Exec(h.R.Context(), "DELETE FROM mail_blocked WHERE address=lower($1) AND why=''", a); err != nil {
				return err
			}
			h.Vals["address"], h.Vals["why"], h.Vals["blocked_at"] = strings.ToLower(a), "hand", time.Now().Format(time.RFC3339)
			return nil
		}})
}

// ── the domain ──

type mailDomain struct {
	ID        int64          `json:"id"`
	Company   int64          `json:"-"`
	Domain    string         `json:"domain"`
	Sign      bool           `json:"sign"`
	Selector  string         `json:"selector"`
	Public    string         `json:"-"`
	Service   string         `json:"service_selector"`
	State     string         `json:"state"`
	Findings  []mail.Finding `json:"findings"`
	Signs     bool           `json:"signs"`
	Problem   string         `json:"problem"`
	CheckedAt *time.Time     `json:"checked_at"`
	Senders   []string       `json:"senders"`
	Host      string         `json:"-"`
}

const domainCols = `SELECT d.id,coalesce(d.company_id,0),d.domain,d.sign,d.selector,d.public,d.service_selector,d.state,d.findings,d.signs,d.problem,d.checked_at,coalesce(array_agg(DISTINCT a.from_email) FILTER (WHERE a.id IS NOT NULL),'{}'),coalesce(max(a.host),'')
	FROM mail_domains d LEFT JOIN mail_accounts a ON a.company_id IS NOT DISTINCT FROM d.company_id AND a.enabled AND lower(split_part(a.from_email,'@',2))=d.domain WHERE `

func (s *Server) domainsBy(ctx context.Context, where string, args ...any) ([]mailDomain, error) {
	rows, err := s.DB.Sys.Query(ctx, domainCols+where+" GROUP BY d.id ORDER BY d.domain", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[mailDomain])
}

// domainsOf keeps one line for each domain that the mail servers send from. Company 0 is the platform.
func (s *Server) domainsOf(ctx context.Context, company int64) ([]mailDomain, error) {
	if _, err := s.DB.Sys.Exec(ctx, `INSERT INTO mail_domains(company_id,domain) SELECT DISTINCT nullif($1::bigint,0),lower(split_part(from_email,'@',2)) FROM mail_accounts WHERE company_id IS NOT DISTINCT FROM nullif($1::bigint,0) AND enabled AND from_email LIKE '%_@_%' ON CONFLICT DO NOTHING`, company); err != nil {
		return nil, err
	}
	l, err := s.domainsBy(ctx, "d.company_id IS NOT DISTINCT FROM nullif($1::bigint,0)", company)
	return slices.DeleteFunc(l, func(d mailDomain) bool { return len(d.Senders) == 0 }), err
}

func (s *Server) checkDomain(ctx context.Context, d *mailDomain) error {
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	ask := mail.Asked{Domain: d.Domain, Host: strings.ToLower(d.Host)}
	if d.Service != "" {
		ask.Selectors = []string{d.Service}
	}
	if d.Sign {
		ask.Selector, ask.Public = d.Selector, d.Public
	}
	l, err := mail.CheckDomain(ctx, s.dns, ask)
	if err != nil {
		d.Problem = upper(err.Error()) + ". Try again in some minutes."
		_, err = s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE mail_domains SET problem=$2,checked_at=now() WHERE id=$1", d.ID, d.Problem)
		return err
	}
	was, now := d.State, time.Now()
	signed := d.Signs
	d.Signs = d.Sign && slices.ContainsFunc(l, func(f mail.Finding) bool { return f.Key == "dkim" && f.State == "ok" })
	d.State, d.Findings, d.Problem, d.CheckedAt = mail.Worst(l), l, "", &now
	b, _ := json.Marshal(l)
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE mail_domains SET state=$2,findings=$3,signs=$4,problem='',checked_at=now() WHERE id=$1", d.ID, d.State, b, d.Signs); err != nil {
		return err
	}
	if d.Company != 0 && d.State == "bad" && (was == "ok" || was == "warn") || signed && !d.Signs {
		s.Hub.ToPerm(d.Company, "settings.edit", "notice", M{"text": "Your domain " + d.Domain + " is no longer set up well for emails. Look at Sending domains.", "kind": "error"})
	}
	return nil
}

func (s *Server) domainTick(ctx context.Context) {
	l, err := s.domainsBy(ctx, "(d.checked_at IS NULL OR d.checked_at<now()-CASE WHEN d.state='ok' THEN interval '1 day' ELSE interval '1 hour' END) AND EXISTS (SELECT 1 FROM mail_accounts x WHERE x.company_id IS NOT DISTINCT FROM d.company_id AND x.enabled AND lower(split_part(x.from_email,'@',2))=d.domain)")
	if err != nil {
		slog.Error("domains", "err", err)
		return
	}
	for i := range l {
		if ctx.Err() != nil {
			return
		}
		if err := s.checkDomain(ctx, &l[i]); err != nil {
			slog.Error("domains", "domain", l[i].Domain, "err", err)
		}
	}
}

// signature is the key for emails of a sender, when its record was found.
func (s *Server) signature(ctx context.Context, account int64) *mail.Signature {
	var domain, selector, enc string
	if s.DB.Sys.QueryRow(ctx, "SELECT d.domain,d.selector,d.key_enc FROM mail_domains d JOIN mail_accounts a ON a.company_id IS NOT DISTINCT FROM d.company_id AND lower(split_part(a.from_email,'@',2))=d.domain WHERE a.id=$1 AND d.sign AND d.signs", account).Scan(&domain, &selector, &enc) != nil {
		return nil
	}
	secret, err := s.Box.Open(enc)
	if err != nil {
		return nil
	}
	k, err := mail.ReadKey(secret)
	if err != nil {
		return nil
	}
	return &mail.Signature{Domain: domain, Selector: selector, Key: k}
}

// ── what came back ──

type returnedMail struct {
	Company, Account int64 // of the mail server or mailbox that told us. Company 0: the platform
	IDs              []string
	mail.Returned
}

// wentBack keeps what happened to one of our emails. Reports about emails that we did not send are left out: anybody can write such a report.
func (s *Server) wentBack(ctx context.Context, m returnedMail) (bool, error) {
	if len(m.IDs) == 0 && m.Address == "" {
		return false, nil
	}
	if m.IDs == nil {
		m.IDs = []string{}
	}
	var mailID, company, contact, person int64
	var to string
	err := s.DB.Sys.QueryRow(ctx, `SELECT id,coalesce(company_id,0),coalesce(contact_id,0),coalesce(person_id,0),lower(to_email) FROM emails WHERE created_at>now()-interval '60 days' AND (message_id<>'' AND message_id=ANY($1) OR $2<>'' AND lower(to_email)=$2) AND ($3=0 AND (company_id IS NULL OR shared) OR company_id=$3)
		ORDER BY message_id=ANY($1) DESC,id DESC LIMIT 1`, m.IDs, strings.ToLower(m.Address), m.Company).Scan(&mailID, &company, &contact, &person, &to)
	if db.NotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if m.Address != "" && to != strings.ToLower(m.Address) { // a copy, or an address that forwards: the one we wrote to counts
		m.Why = strings.TrimSpace(m.Address + ": " + m.Why)
	}
	why := cutRunes(first(strings.Join(strings.Fields(m.Why), " "), m.Status, "No reason given"), 300)
	said := map[bool]string{true: "spam", false: map[bool]string{true: "hard", false: "soft"}[m.Hard]}[m.Spam]
	if _, err = s.DB.Sys.Exec(ctx, "UPDATE emails SET returned=CASE WHEN returned IN ('hard','spam') THEN returned ELSE $2 END,error=CASE WHEN $3 THEN error ELSE $4 END WHERE id=$1", mailID, said, m.Spam, "Came back: "+why); err != nil {
		return false, err
	}
	if company == 0 {
		return true, nil
	}
	defer s.changed("mail_blocked", company)
	hard := m.Hard
	if m.Spam {
		if _, err = s.DB.Sys.Exec(ctx, "INSERT INTO mail_blocked(company_id,address,why,detail,blocked_at) VALUES($1,$2,'spam',$3,now()) ON CONFLICT(company_id,address) DO UPDATE SET why='spam',detail=excluded.detail,blocked_at=coalesce(mail_blocked.blocked_at,now()),seen_at=now()", company, to, why); err != nil {
			return false, err
		}
		s.agree(ctx, company, because{Source: "spam"}, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE contacts SET email_off_at=coalesce(email_off_at,now()),email_on_at=NULL WHERE lower(trim(email))=$1", to)
			return err
		})
	} else if err = s.DB.Sys.QueryRow(ctx, `INSERT INTO mail_blocked AS b(company_id,address,why,detail,soft,blocked_at) VALUES($1,$2,CASE WHEN $4 THEN 'returned' ELSE '' END,$3,CASE WHEN $4 THEN 0 ELSE 1 END,CASE WHEN $4 THEN now() END)
		ON CONFLICT(company_id,address) DO UPDATE SET seen_at=now(),soft=CASE WHEN $4 THEN b.soft WHEN b.seen_at<now()-interval '30 days' THEN 1 ELSE b.soft+1 END,detail=CASE WHEN b.why IN ('spam','hand') THEN b.detail ELSE excluded.detail END,
			why=CASE WHEN b.why<>'' THEN b.why WHEN $4 OR b.seen_at>=now()-interval '30 days' AND b.soft+1>=coalesce((SELECT soft_tries FROM sending_rules WHERE company_id=$1),5) THEN 'returned' ELSE '' END,
			blocked_at=CASE WHEN b.blocked_at IS NOT NULL THEN b.blocked_at WHEN $4 OR b.seen_at>=now()-interval '30 days' AND b.soft+1>=coalesce((SELECT soft_tries FROM sending_rules WHERE company_id=$1),5) THEN now() END RETURNING why='returned'`, company, to, why, m.Hard).Scan(&hard); err != nil {
		return false, err
	}
	if person != 0 {
		if m.Spam {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET spam_at=coalesce(spam_at,now()),stopped_at=coalesce(stopped_at,now()) WHERE id=$1", person)
		} else {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET returned_at=coalesce(returned_at,now()),status=CASE WHEN $3 THEN 'failed' ELSE status END,error=$2 WHERE id=$1", person, "Came back: "+why, m.Hard)
		}
		s.changed("outreach", company)
	}
	if m.Spam || hard {
		s.Emit(company, map[bool]string{true: "email.spam", false: "email.returned"}[m.Spam], M{"contact_id": contact, "email": to, "why": why})
	}
	return true, nil
}

// returnedIn takes what a report in a mailbox says.
func (s *Server) returnedIn(ctx context.Context, company, account int64, m *mail.Incoming) (n int) {
	for _, x := range m.Returned {
		if done, err := s.wentBack(ctx, returnedMail{Company: company, Account: account, IDs: m.References, Returned: x}); err != nil {
			slog.Error("returned email", "err", err)
		} else if done {
			n++
		}
	}
	return
}

// backTick reads the mailboxes that returned emails arrive in. Everything else in them is left alone.
func (s *Server) backTick(ctx context.Context) {
	type box struct {
		ID, Company, Validity, UID int64
		Host                       string
		Port                       int
		Security, User, Pass, Name string
		Tries                      int
	}
	rows, err := s.DB.Sys.Query(ctx, `UPDATE mail_accounts SET back_next=now()+interval '5 minutes' WHERE id = ANY(ARRAY(SELECT a.id FROM mail_accounts a LEFT JOIN companies c ON c.id=a.company_id WHERE a.enabled AND a.user_id IS NULL AND a.back_host<>'' AND a.back_next<=now() AND (c.id IS NULL OR c.status<>'suspended') ORDER BY a.back_next LIMIT 20 FOR UPDATE OF a SKIP LOCKED))
		RETURNING id,coalesce(company_id,0),back_validity,back_uid,back_host,back_port,back_security,back_username,back_password_enc,name,back_tries`)
	if err != nil {
		slog.Error("returned emails", "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[box])
	if err != nil {
		slog.Error("returned emails", "err", err)
		return
	}
	for _, b := range list {
		err := func() error {
			ctx, stop := context.WithTimeout(ctx, 90*time.Second)
			defer stop()
			a := mail.Account{Host: b.Host, Port: b.Port, Security: b.Security, User: b.User}
			var err error
			if b.Pass != "" {
				if a.Password, err = s.Box.Open(b.Pass); err != nil {
					return err
				}
			}
			if b.Company != 0 {
				a.Dial = s.Out.Dial
			}
			m, err := mail.OpenBox(ctx, a, "INBOX")
			if err != nil {
				return err
			}
			defer m.Close()
			if b.Validity != int64(m.Validity) || b.UID == 0 { // a new mailbox: from now on
				b.UID = int64(m.Next)
				if _, err = s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET back_validity=$2,back_uid=$3 WHERE id=$1", b.ID, int64(m.Validity), b.UID); err != nil {
					return err
				}
			}
			l, err := m.Since(uint32(b.UID))
			if err != nil {
				return err
			}
			for _, n := range l[:min(len(l), 200)] {
				raw, err := m.Fetch(n, 2<<20)
				if err != nil && !errors.Is(err, mail.ErrLarge) {
					return err
				}
				if raw != nil {
					if in, err := mail.Read(raw); err == nil && len(in.Returned) > 0 && s.returnedIn(ctx, b.Company, b.ID, in) > 0 {
						s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET back_at=now() WHERE id=$1", b.ID)
					}
				}
				if _, err = s.DB.Sys.Exec(ctx, "UPDATE mail_accounts SET back_uid=$2 WHERE id=$1", b.ID, int64(n)+1); err != nil {
					return err
				}
			}
			return nil
		}()
		wait, problem := 5*time.Minute, ""
		if s.Cfg.AllowPrivateHTTP { // tests do not wait
			wait = 3 * time.Second
		}
		if err != nil {
			problem = shortErr(err)
			wait *= time.Duration(min(b.Tries+1, 12))
		}
		s.DB.Sys.Exec(context.WithoutCancel(ctx), "UPDATE mail_accounts SET back_error=$2,back_tries=CASE WHEN $2='' THEN 0 ELSE back_tries+1 END,back_next=now()+make_interval(secs=>$3) WHERE id=$1", b.ID, problem, wait.Seconds())
	}
}

// Kinds of the reports of mail services that mean "this address does not work".
var hardKinds = regexp.MustCompile(`(?i)^(permanent|hard|hard_?bounce|hardbounce|invalid_?email|bad_?email_?address|badaddress|10|30|90)$`)

type anyMap = map[string]any

func at(m anyMap, keys ...string) string {
	var v any = m
	for _, k := range keys {
		x, ok := v.(anyMap)
		if !ok {
			return ""
		}
		v = x[k]
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprint(x)
	case []any:
		if len(x) > 0 {
			if t, ok := x[0].(string); ok {
				return t
			}
		}
	}
	return ""
}

// readReturns understands what mail services send: Amazon SES, SendGrid, Mailgun, Postmark, Brevo, Mailjet, SparkPost, Resend, and a plain form of our own.
func readReturns(b []byte) (out []mail.Returned, confirm string) {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return
	}
	add := func(address, kind, why string, spam bool) {
		if a, err := mail.Address(address); err == nil && len(out) < 1000 {
			out = append(out, mail.Returned{Address: strings.ToLower(a), Why: why, Spam: spam, Hard: !spam && hardKinds.MatchString(kind)})
		}
	}
	var one func(m anyMap)
	one = func(m anyMap) {
		if t := at(m, "Type"); t == "SubscriptionConfirmation" {
			confirm = at(m, "SubscribeURL")
			return
		} else if t == "Notification" { // Amazon packs its report into a text
			var in anyMap
			if json.Unmarshal([]byte(at(m, "Message")), &in) == nil && in["Type"] == nil {
				one(in)
			}
			return
		}
		people := func(l any, kind string, spam bool) {
			list, _ := l.([]any)
			for _, x := range list {
				if p, ok := x.(anyMap); ok {
					add(at(p, "emailAddress"), kind, first(at(p, "diagnosticCode"), at(p, "status")), spam)
				}
			}
		}
		switch first(at(m, "notificationType"), at(m, "eventType")) {
		case "Bounce":
			x, _ := m["bounce"].(anyMap)
			people(x["bouncedRecipients"], at(x, "bounceType"), false)
			return
		case "Complaint":
			x, _ := m["complaint"].(anyMap)
			people(x["complainedRecipients"], "", true)
			return
		}
		switch at(m, "RecordType") {
		case "Bounce":
			add(at(m, "Email"), at(m, "Type"), first(at(m, "Details"), at(m, "Description")), false)
			return
		case "SpamComplaint":
			add(at(m, "Email"), "", at(m, "Details"), true)
			return
		}
		if d, ok := m["event-data"].(anyMap); ok { // Mailgun
			switch at(d, "event") {
			case "failed":
				add(at(d, "recipient"), at(d, "severity"), first(at(d, "delivery-status", "message"), at(d, "delivery-status", "description"), at(d, "reason")), false)
			case "complained":
				add(at(d, "recipient"), "", "", true)
			}
			return
		}
		if d, ok := m["msys"].(anyMap); ok { // SparkPost
			e, _ := d["message_event"].(anyMap)
			switch at(e, "type") {
			case "bounce", "out_of_band":
				add(at(e, "rcpt_to"), at(e, "bounce_class"), at(e, "reason"), false)
			case "spam_complaint":
				add(at(e, "rcpt_to"), "", "", true)
			}
			return
		}
		if d, ok := m["data"].(anyMap); ok { // Resend
			switch at(m, "type") {
			case "email.bounced":
				add(at(d, "to"), first(at(d, "bounce", "type"), "Permanent"), at(d, "bounce", "message"), false)
			case "email.complained":
				add(at(d, "to"), "", "", true)
			}
			return
		}
		to, why := first(at(m, "email"), at(m, "address")), first(at(m, "why"), at(m, "reason"), at(m, "error"), at(m, "response"))
		switch k := strings.ToLower(first(at(m, "kind"), at(m, "event"))); k {
		case "spamreport", "spam", "complaint", "complained":
			add(to, "", why, true)
		case "bounce": // SendGrid: type "blocked" is only for now. Mailjet says it in hard_bounce.
			hard, told := m["hard_bounce"].(bool)
			kind := "hard"
			if told && !hard || at(m, "type") == "blocked" {
				kind = "soft"
			}
			add(to, kind, why, false)
		case "hard", "hard_bounce", "invalid_email", "soft", "soft_bounce", "deferred_too_long":
			add(to, k, why, false)
		}
	}
	switch x := v.(type) {
	case anyMap:
		one(x)
	case []any:
		for _, y := range x {
			if m, ok := y.(anyMap); ok {
				one(m)
			}
		}
	}
	return
}

var amazon = regexp.MustCompile(`^sns\.[a-z0-9-]+\.amazonaws\.com(\.cn)?$`)

func (s *Server) returnHook(w http.ResponseWriter, r *http.Request) error {
	var account, company int64
	if s.DB.Sys.QueryRow(r.Context(), "SELECT id,coalesce(company_id,0) FROM mail_accounts WHERE hook=$1 AND enabled", r.PathValue("token")).Scan(&account, &company) != nil {
		return notFound()
	}
	if !s.limits.ok("returns:"+itoa(account), 3000, 10*time.Minute) {
		return &Err{429, "slow_down", "Too many reports. Try again in some minutes.", ""}
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		return bad("The report is too large.")
	}
	l, confirm := readReturns(b)
	if u, err := url.Parse(confirm); confirm != "" && err == nil && u.Scheme == "https" && amazon.MatchString(u.Hostname()) { // Amazon asks once whether the address is ours
		ctx, stop := context.WithTimeout(r.Context(), 15*time.Second)
		defer stop()
		s.Out.Get(ctx, confirm, 1<<16)
	}
	n := 0
	for _, x := range l {
		done, err := s.wentBack(r.Context(), returnedMail{Company: company, Account: account, Returned: x})
		if err != nil {
			return err
		}
		if done {
			n++
		}
	}
	s.DB.Sys.Exec(r.Context(), "UPDATE mail_accounts SET hook_at=now() WHERE id=$1", account)
	writeJSON(w, 200, M{"taken": n})
	return nil
}

// ── how much may go out ──

// warmth is how many emails a new sender may send on a day: 50 at first, half as many more each day.
func warmth(from time.Time, now time.Time) int {
	days := math.Floor(now.Sub(from).Hours() / 24)
	return int(math.Min(1e7, 50*math.Pow(1.5, math.Max(0, days))))
}

type sendRoom struct {
	Account int64  `json:"-"`
	Name    string `json:"name"`
	Warm    bool   `json:"warm"`
	Limit   int    `json:"limit"` // 0: none
	Used    int    `json:"used"`
	Next    int    `json:"next"` // the limit of tomorrow while it grows
}

// mailRoom says how many emails of campaigns may still go out today.
func (s *Server) mailRoom(ctx context.Context, company int64) (r sendRoom, err error) {
	id, _, err := s.mailFor(ctx, company, "outreach")
	if err != nil {
		return
	}
	var limit int
	var from *time.Time
	r.Account = id
	if err = s.DB.Sys.QueryRow(ctx, "SELECT name,warm,day_limit,warm_from,(SELECT count(*) FROM emails e WHERE e.company_id=$2 AND e.account_id=$1 AND e.kind='outreach' AND e.created_at>now()-interval '1 day') FROM mail_accounts WHERE id=$1", id, company).Scan(&r.Name, &r.Warm, &limit, &from, &r.Used); err != nil {
		return
	}
	r.Limit = limit
	if r.Warm && from != nil {
		today := warmth(*from, time.Now())
		if today >= 50000 || limit > 0 && today >= limit {
			r.Warm = false
		} else {
			r.Limit, r.Next = today, warmth(*from, time.Now().Add(24*time.Hour))
			if limit > 0 {
				r.Next = min(r.Next, limit)
			}
		}
	}
	return
}

// riskTick pauses email campaigns that harm the name of the sender: too many addresses that do not exist, or too many people who call it spam.
func (s *Server) riskTick(ctx context.Context) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT o.id,o.company_id,o.name,y.sent,y.back,y.spam,coalesce(r.stop_returned,8)::float8,coalesce(r.stop_spam,0.3)::float8 FROM outreach o LEFT JOIN sending_rules r ON r.company_id=o.company_id
		JOIN LATERAL (SELECT count(*) AS sent,count(*) FILTER (WHERE p.returned_at IS NOT NULL AND p.status='failed') AS back,count(p.spam_at) AS spam FROM outreach_people p WHERE p.outreach_id=o.id AND (p.sent_at IS NOT NULL OR p.returned_at IS NOT NULL) AND p.turn NOT LIKE 'test%') y ON y.sent>=30
		WHERE o.channel='email' AND o.kind='campaign' AND o.status='running' AND NOT o.risk_ok`)
	if err != nil {
		slog.Error("campaign risk", "err", err)
		return
	}
	type camp struct {
		ID, Company      int64
		Name             string
		Sent, Back, Spam int
		MaxBack, MaxSpam float64
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[camp])
	if err != nil {
		slog.Error("campaign risk", "err", err)
		return
	}
	for _, c := range list {
		why := ""
		if p := float64(c.Back) * 100 / float64(c.Sent); c.MaxBack > 0 && c.Back >= 3 && p > c.MaxBack {
			why = fmt.Sprintf("%.1f%% of the emails came back because the address does not exist. Your limit is %g%%. Clean the list before you go on.", p, c.MaxBack)
		}
		if p := float64(c.Spam) * 100 / float64(c.Sent); c.MaxSpam > 0 && c.Spam >= 2 && p > c.MaxSpam {
			why = fmt.Sprintf("%.1f%% of the people marked it as spam. Your limit is %g%%. Ask yourself whether these people agreed to get emails.", p, c.MaxSpam)
		}
		if why == "" {
			continue
		}
		if t, err := s.DB.Sys.Exec(ctx, "UPDATE outreach SET status='paused',why=$2 WHERE id=$1 AND status='running'", c.ID, why); err == nil && t.RowsAffected() > 0 {
			s.Hub.ToPerm(c.Company, "outreach.edit", "notice", M{"text": "“" + c.Name + "” paused by itself. " + why, "kind": "error"})
			s.changed("outreach", c.Company)
		}
	}
}

// touched notes an offer that a message series sent by another way than WhatsApp.
func (s *Server) touched(ctx context.Context, company, contact, series int64, step string) {
	if way := map[string]string{"send_email": "email", "send_sms": "sms", "send_push": "push", "send_telegram": "telegram", "robo_call": "call", "text": "whatsapp"}[step]; way != "" {
		s.DB.Sys.Exec(ctx, "INSERT INTO touches(company_id,contact_id,way,source,source_id) VALUES($1,$2,$3,'series',$4)", company, contact, way, series)
	}
}

func (s *Server) safeRoutes() {
	s.public("POST /hooks/returned/{token}", s.returnHook)
	const see, change = "settings.edit|outreach.view", "settings.edit"
	for _, x := range []struct {
		base, see, edit string
		own             bool
	}{{"/api/mail/domains", see, change, true}, {"/api/platform/mail/domains", "super", "super", false}} {
		co := func(id *Ident) int64 {
			if x.own {
				return id.Company
			}
			return 0
		}
		mine := func(r *http.Request, id *Ident) (*mailDomain, error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			l, err := s.domainsBy(r.Context(), "d.id=$1 AND d.company_id IS NOT DISTINCT FROM nullif($2::bigint,0)", n, co(id))
			if err == nil && len(l) == 0 {
				err = notFound()
			}
			if err != nil {
				return nil, err
			}
			return &l[0], nil
		}
		slow := func(id *Ident) error {
			if !s.limits.ok("domains:"+itoa(co(id)), 60, 10*time.Minute) {
				return &Err{429, "slow_down", "Too many checks. Wait some minutes.", ""}
			}
			return nil
		}
		s.handle("GET "+x.base, x.see, func(r *http.Request, id *Ident) (any, error) {
			l, err := s.domainsOf(r.Context(), co(id))
			if err != nil {
				return nil, err
			}
			for i := range l {
				if l[i].CheckedAt == nil && slow(id) == nil {
					s.checkDomain(r.Context(), &l[i])
				}
			}
			out := M{"domains": l}
			if x.own {
				var by string
				if a, shared, err := s.mailFrom(r.Context(), id.Company, false); err == nil && shared {
					s.DB.Sys.QueryRow(r.Context(), "SELECT from_email FROM mail_accounts WHERE id=$1", a).Scan(&by)
				}
				out["platform_from"] = by
			}
			return out, nil
		})
		s.handle("POST "+x.base+"/{id}/check", x.see, func(r *http.Request, id *Ident) (any, error) {
			d, err := mine(r, id)
			if err == nil {
				err = slow(id)
			}
			if err == nil {
				err = s.checkDomain(r.Context(), d)
			}
			return d, err
		})
		s.handle("PUT "+x.base+"/{id}", x.edit, func(r *http.Request, id *Ident) (any, error) {
			d, err := mine(r, id)
			if err != nil {
				return nil, err
			}
			var in struct {
				Sign    bool   `json:"sign"`
				Service string `json:"service_selector"`
			}
			if err = body(r, &in); err != nil {
				return nil, err
			}
			in.Service = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Service)), "._domainkey."+d.Domain)
			if in.Service != "" && !regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,60}[a-z0-9])?$`).MatchString(in.Service) {
				return nil, badField("service_selector", "Enter only the name, for example s1 or selector1.")
			}
			if in.Sign && d.Public == "" {
				secret, public, err := mail.NewKey()
				if err != nil {
					return nil, err
				}
				d.Selector, d.Public = "m"+time.Now().UTC().Format("200601"), public
				if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE mail_domains SET selector=$2,key_enc=$3,public=$4 WHERE id=$1", d.ID, d.Selector, s.Box.Seal(secret), public); err != nil {
					return nil, err
				}
			}
			if _, err = s.DB.Sys.Exec(r.Context(), "UPDATE mail_domains SET sign=$2,service_selector=$3,signs=signs AND $2 WHERE id=$1", d.ID, in.Sign, in.Service); err != nil {
				return nil, err
			}
			s.audit(r, id, "changed", "mail_domains", d.ID, M{"domain": d.Domain, "sign": in.Sign})
			d.Sign, d.Service = in.Sign, in.Service
			return d, s.checkDomain(r.Context(), d)
		})
	}
	// how returned emails reach us
	hook := func(own bool) handler {
		return func(r *http.Request, id *Ident) (any, error) {
			n, err := pathID(r, "id")
			if err != nil {
				return nil, err
			}
			co := int64(0)
			if own {
				co = id.Company
			}
			out, err := db1(r.Context(), s, "SELECT id,hook,hook_at,back_host<>'' AS mailbox,back_at,back_error FROM mail_accounts WHERE id=$1 AND company_id IS NOT DISTINCT FROM nullif($2::bigint,0) AND user_id IS NULL", n, co)
			if err != nil {
				return nil, err
			}
			var m M
			json.Unmarshal(out, &m)
			m["url"] = s.Cfg.PublicURL + "/hooks/returned/" + fmt.Sprint(m["hook"])
			delete(m, "hook")
			return m, nil
		}
	}
	s.handle("GET /api/mail/accounts/{id}/returns", "settings.edit", hook(true))
	s.handle("GET /api/platform/mail/accounts/{id}/returns", "super", hook(false))
	const rules = "SELECT cap_n,cap_days,sleep_after,stop_returned::float8,stop_spam::float8,soft_tries"
	s.handle("GET /api/sending-rules", "outreach.view|meta.edit", func(r *http.Request, id *Ident) (any, error) {
		var out M
		if _, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO sending_rules(company_id) VALUES($1) ON CONFLICT DO NOTHING", id.Company); err != nil {
			return nil, err
		}
		b, err := db1(r.Context(), s, rules+" FROM sending_rules WHERE company_id=$1", id.Company)
		if err != nil {
			return nil, err
		}
		json.Unmarshal(b, &out)
		if room, err := s.mailRoom(r.Context(), id.Company); err == nil {
			out["room"] = room
		}
		now, err := db1(r.Context(), s, `SELECT (SELECT count(*) FROM (SELECT 1 FROM touches t WHERE t.company_id=$1 AND t.at>now()-make_interval(days=>r.cap_days) GROUP BY t.contact_id HAVING r.cap_n>0 AND count(*)>=r.cap_n) x) AS full_now,
			(SELECT count(*) FROM contacts k WHERE k.company_id=$1 AND r.sleep_after>0 AND k.email<>'' AND mail_asleep($1,k.id)) AS asleep,(SELECT coalesce(max(n),0) FROM (SELECT count(*) AS n FROM touches t WHERE t.company_id=$1 AND t.at>now()-make_interval(days=>r.cap_days) GROUP BY t.contact_id) x) AS most,
			(SELECT count(*) FROM mail_blocked WHERE company_id=$1 AND why<>'') AS blocked FROM sending_rules r WHERE r.company_id=$1`, id.Company)
		json.Unmarshal(now, &out) // adds to it
		return out, err
	})
	s.handle("PUT /api/sending-rules", "outreach.edit|meta.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			N        int     `json:"cap_n"`
			Days     int     `json:"cap_days"`
			Sleep    int     `json:"sleep_after"`
			Returned float64 `json:"stop_returned"`
			Spam     float64 `json:"stop_spam"`
			Soft     int     `json:"soft_tries"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		switch {
		case in.N < 0 || in.N > 1000:
			return nil, badField("cap_n", "Between 0 and 1000 messages.")
		case in.Days < 1 || in.Days > 90:
			return nil, badField("cap_days", "Between 1 and 90 days.")
		case in.Sleep < 0 || in.Sleep > 100:
			return nil, badField("sleep_after", "Between 0 and 100 emails.")
		case in.Returned < 0 || in.Returned > 100 || in.Spam < 0 || in.Spam > 100:
			return nil, badField("stop_returned", "Between 0 and 100 percent.")
		case in.Soft < 1 || in.Soft > 20:
			return nil, badField("soft_tries", "Between 1 and 20 times.")
		}
		_, err := s.DB.Sys.Exec(r.Context(), "INSERT INTO sending_rules(company_id,cap_n,cap_days,sleep_after,stop_returned,stop_spam,soft_tries) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(company_id) DO UPDATE SET cap_n=$2,cap_days=$3,sleep_after=$4,stop_returned=$5,stop_spam=$6,soft_tries=$7", id.Company, in.N, in.Days, in.Sleep, in.Returned, in.Spam, in.Soft)
		s.audit(r, id, "changed", "sending_rules", id.Company, M{"cap_n": in.N, "cap_days": in.Days, "sleep_after": in.Sleep})
		return nil, err
	})
}
