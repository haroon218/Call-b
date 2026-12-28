package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/hours"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// WhatsApp calls: which numbers take them, where they ring, who allows us to call back, and the encrypted line that Meta calls over.

func waCallResources() {
	define(&Resource{Name: "wa_permissions", Module: "meta+calls", Label: "Call permissions", One: "permission", Table: "wa_permissions", View: "inbox.view", Edit: "meta.edit", NoCreate: true, NoDelete: true, Search: []string{"peer"}, Order: "t.updated_at DESC",
		Empty:  "Before you call a customer on WhatsApp, they must allow it. Ask in the chat. Their answers appear here.",
		Extra:  "(SELECT v.id FROM conversations v WHERE v.account_id=t.account_id AND v.kind='dm' AND v.peer_id=t.peer LIMIT 1) AS conversation_id,(SELECT coalesce(k.name,nullif(v.peer_name,'')) FROM conversations v LEFT JOIN contacts k ON k.id=v.contact_id WHERE v.account_id=t.account_id AND v.kind='dm' AND v.peer_id=t.peer LIMIT 1) AS person,(SELECT name FROM users u WHERE u.id=t.asked_by) AS asked_name,t.status='permanent' OR t.status='temporary' AND t.until>now() AS open",
		Fields: []Field{f("peer", "Customer", "text").RO().L(), f("account_id", "WhatsApp number", "ref").To("meta_accounts").RO().L(), f("status", "Answer", "enum").E("none", "asked", "temporary", "permanent", "refused").RO().L(), f("until", "Allowed until", "ts").RO().L(), f("asked_at", "Asked", "ts").RO().L(), f("answered_at", "Answered", "ts").RO().L(), f("unanswered", "Not picked up", "int").RO().L()}})
}

func (s *Server) waCallRoutes() {
	h := s.handle
	h("GET /api/wa-calls", "meta.edit", s.waLines)
	h("PUT /api/wa-calls/{id}", "meta.edit", s.waLineSet)
	h("POST /api/wa-calls/{id}/check", "meta.edit", s.waLineCheck)
	h("GET /api/wa-chat/{id}/call", "inbox.view", s.waCallState)
	h("POST /api/wa-chat/{id}/call/ask", "inbox.reply", s.waCallAsk)
	h("GET /api/platform/phone-line", "super", s.lineGet)
	h("PUT /api/platform/phone-line", "super", s.lineSet)
	h("POST /api/platform/phone-line/test", "super", s.lineTest)
}

const waCallsOff = "WhatsApp calls need the modules Messages and Call centre."

// ── the numbers ──

type waLine struct {
	ID       int64    `json:"-"`
	Account  int64    `json:"-"`
	Trunk    *int64   `json:"-"`
	Number   string   `json:"number"`
	Enabled  bool     `json:"enabled"`
	DestType string   `json:"dest_type"`
	DestID   *int64   `json:"dest_id"`
	Max      int      `json:"max_channels"`
	Show     bool     `json:"show_button"`
	Lands    []string `json:"countries"`
	Schedule *int64   `json:"schedule_id"`
	AskBack  bool     `json:"ask_back"`
	Mail     bool     `json:"voicemail"`
	MailText string   `json:"voicemail_text"`
	MailLang string   `json:"voicemail_lang"`
	MailSecs int      `json:"voicemail_secs"`
	Missed   string   `json:"missed_text"`
	Template *int64   `json:"permission_template_id"`
	PerMin   float64  `json:"per_minute"`
	Currency string   `json:"currency"`
	State    string   `json:"state"`
	Problem  string   `json:"problem"`
	Meta     M        `json:"meta"`
	Synced   *time.Time
}

const waLineCols = "SELECT id,account_id,trunk_id,number,enabled,dest_type,dest_id,max_channels,show_button,countries,schedule_id,ask_back,voicemail,voicemail_text,voicemail_lang,voicemail_secs,missed_text,permission_template_id,per_minute::float8,currency,state,problem,meta,synced_at FROM wa_lines WHERE "

func (l *waLine) scan(r pgx.Row) error {
	return r.Scan(&l.ID, &l.Account, &l.Trunk, &l.Number, &l.Enabled, &l.DestType, &l.DestID, &l.Max, &l.Show, &l.Lands, &l.Schedule, &l.AskBack, &l.Mail, &l.MailText, &l.MailLang, &l.MailSecs, &l.Missed, &l.Template, &l.PerMin, &l.Currency, &l.State, &l.Problem, &l.Meta, &l.Synced)
}

func (s *Server) waLines(r *http.Request, id *Ident) (any, error) {
	if !id.moduleOn("meta+calls") {
		return nil, conflict(waCallsOff)
	}
	out := M{}
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["rows"], err = db.List(ctx, tx, `SELECT a.id,a.name,a.info->>'display_phone_number' AS phone,a.info->>'messaging_limit_tier' AS tier,a.enabled AS connected,to_jsonb(w)-'trunk_id'-'company_id' AS line,
			(SELECT count(*) FROM calls c WHERE c.trunk_id=w.trunk_id AND c.started_at>now()-interval '7 days') AS calls,(SELECT count(*) FROM calls c WHERE c.trunk_id=w.trunk_id AND c.status<>'ended') AS live
			FROM meta_accounts a LEFT JOIN wa_lines w ON w.account_id=a.id WHERE a.channel='whatsapp' ORDER BY a.name`); err != nil {
			return
		}
		out["templates"], err = db.List(ctx, tx, `SELECT id,account_id,name,language,status FROM wa_templates WHERE buttons @> '[{"type":"CALL_PERMISSION"}]' ORDER BY name`)
		return
	})
	ready, why := s.lineReady(r.Context())
	out["ready"], out["why"] = ready, why
	return out, err
}

// lineReady says whether Meta can reach our encrypted phone line.
func (s *Server) lineReady(ctx context.Context) (bool, string) {
	var ok bool
	var problem string
	s.DB.Sys.QueryRow(ctx, "SELECT loaded_at IS NOT NULL AND coalesce(not_after>now(),false),problem FROM sip_tls").Scan(&ok, &problem)
	if ok {
		return true, ""
	}
	return false, "The encrypted phone line of the platform is not ready yet. Your provider sets it up once for everybody."
}

func (s *Server) waLineSet(r *http.Request, id *Ident) (any, error) {
	if !id.moduleOn("meta+calls") {
		return nil, conflict(waCallsOff)
	}
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	if a.Channel != "whatsapp" {
		return nil, bad("Only WhatsApp numbers take calls.")
	}
	in := waLine{Max: 10, Show: true, AskBack: true, MailText: "STANDARD", MailLang: "en", MailSecs: 25, Lands: []string{}}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if in.Enabled && (in.DestType == "" || in.DestID == nil) {
		return nil, badField("dest_id", "Choose where these calls ring.")
	}
	if in.Max < 1 || in.Max > 1000 {
		return nil, badField("max_channels", "Between 1 and 1000 calls at the same time.")
	}
	for i, x := range in.Lands {
		if in.Lands[i] = strings.ToUpper(strings.TrimSpace(x)); !regexp.MustCompile(`^[A-Z]{2}$`).MatchString(in.Lands[i]) {
			return nil, badField("countries", "Use codes of two letters, for example PK or AE.")
		}
	}
	if !regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`).MatchString(in.MailLang) {
		return nil, badField("voicemail_lang", "Use a language code such as en or ar.")
	}
	if in.MailSecs < 0 || in.MailSecs > 30 {
		return nil, badField("voicemail_secs", "Between 0 and 30 seconds.")
	}
	if len([]rune(in.Missed)) > 1000 {
		return nil, badField("missed_text", "At most 1000 characters.")
	}
	if in.PerMin < 0 || in.PerMin > 100 || in.Currency != "" && !regexp.MustCompile(`^[A-Z]{3}$`).MatchString(in.Currency) {
		return nil, badField("per_minute", "Enter a price and a currency code such as USD.")
	}
	if in.Enabled {
		if ok, why := s.lineReady(r.Context()); !ok {
			return nil, conflict(why)
		}
	}
	var n int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		if in.DestType != "" && in.DestID != nil {
			t := map[string]string{"flow": "flows", "queue": "queues", "extension": "extensions", "group": "ring_groups", "ai": phoneAgents}[in.DestType]
			if t == "" {
				return badField("dest_type", "Choose where these calls ring.")
			}
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM "+t+" WHERE id=$1", *in.DestID).Scan(&ok) != nil {
				return badField("dest_id", "This no longer exists.")
			}
		}
		if in.Template != nil {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM wa_templates WHERE id=$1 AND account_id=$2", *in.Template, a.ID).Scan(&ok) != nil {
				return badField("permission_template_id", "Choose a template of this number.")
			}
		}
		if in.Schedule != nil {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM schedules WHERE id=$1", *in.Schedule).Scan(&ok) != nil {
				return badField("schedule_id", "These hours no longer exist.")
			}
		}
		return tx.QueryRow(ctx, `INSERT INTO wa_lines(company_id,account_id,enabled,dest_type,dest_id,max_channels,show_button,countries,schedule_id,ask_back,voicemail,voicemail_text,voicemail_lang,voicemail_secs,missed_text,permission_template_id,per_minute,currency)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
			ON CONFLICT (account_id) DO UPDATE SET enabled=excluded.enabled,dest_type=excluded.dest_type,dest_id=excluded.dest_id,max_channels=excluded.max_channels,show_button=excluded.show_button,countries=excluded.countries,schedule_id=excluded.schedule_id,ask_back=excluded.ask_back,
				voicemail=excluded.voicemail,voicemail_text=excluded.voicemail_text,voicemail_lang=excluded.voicemail_lang,voicemail_secs=excluded.voicemail_secs,missed_text=excluded.missed_text,permission_template_id=excluded.permission_template_id,per_minute=excluded.per_minute,currency=excluded.currency RETURNING id`,
			id.Company, a.ID, in.Enabled, in.DestType, in.DestID, in.Max, in.Show, in.Lands, in.Schedule, in.AskBack, in.Mail, in.MailText, in.MailLang, in.MailSecs, strings.TrimSpace(in.Missed), in.Template, in.PerMin, in.Currency).Scan(&n)
	})
	if err != nil {
		if e := (*pgconn.PgError)(nil); errors.As(err, &e) && e.ConstraintName == "wa_lines_number" {
			err = conflict("Another company on this system already takes the calls of this number.")
		}
		return nil, err
	}
	s.audit(r, id, "changed", "wa_lines", n, M{"enabled": in.Enabled})
	return nil, metaErr(s.waSync(r.Context(), a, n))
}

// waLineCheck reads the settings at Meta again and repeats what is missing.
func (s *Server) waLineCheck(r *http.Request, id *Ident) (any, error) {
	a, err := s.ownAccount(r, id, "id")
	if err != nil {
		return nil, err
	}
	var n int64
	if s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM wa_lines WHERE account_id=$1", a.ID).Scan(&n) != nil {
		return nil, conflict("Switch calls on for this number first.")
	}
	return nil, metaErr(s.waSync(r.Context(), a, n))
}

var weekDays = []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"}

// metaHours writes our opening hours the way Meta wants them: at most two times a day, none over midnight, 20 closed days.
func metaHours(tz string, weekly map[string][][2]string, holidays []string, now time.Time) (M, string) {
	type span struct{ from, to string }
	days := make([][]span, 7)
	hm := func(t string) string { return strings.ReplaceAll(t, ":", "") }
	for k, l := range weekly {
		d := int(atoi(k)) - 1
		if d < 0 || d > 6 {
			continue
		}
		for _, r := range l {
			from, to := hm(r[0]), hm(r[1])
			if to == "0000" || to >= "2400" {
				to = "2359"
			}
			if from < to {
				days[d] = append(days[d], span{from, to})
			} else if from > to { // over midnight
				days[d] = append(days[d], span{from, "2359"})
				days[(d+1)%7] = append(days[(d+1)%7], span{"0000", to})
			}
		}
	}
	out, note := []M{}, ""
	for i, l := range days {
		sort.Slice(l, func(a, b int) bool { return l[a].from < l[b].from })
		one := []span{}
		for _, x := range l { // times that touch become one
			if n := len(one); n > 0 && x.from <= one[n-1].to {
				one[n-1].to = max(one[n-1].to, x.to)
			} else {
				one = append(one, x)
			}
		}
		if len(one) > 2 {
			one[1].to, note = one[len(one)-1].to, "WhatsApp takes two times a day. Shorter breaks are shown as open there."
			one = one[:2]
		}
		for _, x := range one {
			out = append(out, M{"day_of_week": weekDays[i], "open_time": x.from, "close_time": x.to})
		}
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc, tz = time.UTC, "UTC"
	}
	closed := []M{}
	for h, d := hours.New(tz, weekly, holidays), now.In(loc); len(closed) < 20 && d.Before(now.AddDate(1, 0, 0)); d = d.AddDate(0, 0, 1) {
		if times, special := h.Day(d); special && len(times) == 0 {
			closed = append(closed, M{"date": d.Format("2006-01-02"), "start_time": "0000", "end_time": "2359"})
		} else if special {
			note = "Days with other times than usual are not sent to WhatsApp. Outside of them our side still answers as closed."
		}
	}
	return M{"status": "ENABLED", "timezone_id": tz, "weekly_operating_hours": out, "holiday_schedule": closed}, note
}

// waWish is what Meta should have for this number.
func (s *Server) waWish(ctx context.Context, l *waLine) (M, string, error) {
	if !l.Enabled {
		return M{"status": "DISABLED"}, "", nil
	}
	note, on := "", func(b bool) string { return map[bool]string{true: "ENABLED", false: "DISABLED"}[b] }
	times := M{"status": "DISABLED"}
	if l.Schedule != nil {
		var tz string
		var weekly map[string][][2]string
		var free []string
		if s.DB.Sys.QueryRow(ctx, "SELECT timezone,weekly,special_days(schedules) FROM schedules WHERE id=$1", *l.Schedule).Scan(&tz, &weekly, &free) == nil {
			if times, note = metaHours(tz, weekly, free, time.Now()); len(times["weekly_operating_hours"].([]M)) == 0 {
				return nil, "", conflict("These opening hours have no open day.")
			}
		}
	}
	icons := M{"restrict_to_user_countries": l.Lands}
	port := atoi(provision.SIPPort(s.Cfg))
	c := M{"status": "ENABLED", "call_icon_visibility": map[bool]string{true: "DEFAULT", false: "DISABLE_ALL"}[l.Show], "call_icons": icons, "call_hours": times, "callback_permission_status": on(l.AskBack), "srtp_key_exchange_protocol": "SDES",
		"sip": M{"status": "ENABLED", "webhook_delivery": "ENABLED", "servers": []M{{"hostname": s.sipDomain(ctx), "port": port}}}, "voicemail": M{"status": on(l.Mail)}}
	if l.Mail {
		c["voicemail"] = M{"status": "ENABLED", "triggers": []string{"REJECT", "TIMEOUT"}, "audio": M{"default": M{"announcement_source": "preset", "announcement_preset": l.MailText, "announcement_language": l.MailLang, "timeout_seconds": l.MailSecs}}}
	}
	return c, note, nil
}

func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// waSync brings Meta and Asterisk to what the settings say.
func (s *Server) waSync(ctx context.Context, a *metaAccount, n int64) (err error) {
	l := &waLine{}
	if err = l.scan(s.DB.Sys.QueryRow(ctx, waLineCols+"id=$1", n)); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			why := err.Error()
			if g := (*graphErr)(nil); errors.As(err, &g) {
				why = g.Error()
			}
			s.DB.Sys.Exec(ctx, "UPDATE wa_lines SET state=CASE WHEN enabled OR state<>'off' THEN 'problem' ELSE 'off' END,problem=$2,synced_at=now() WHERE id=$1", n, why)
		}
		s.Hub.ToPerm(a.Company, "meta.edit", "changed", M{"res": "wa_lines"})
	}()
	wish, note, err := s.waWish(ctx, l)
	if err != nil {
		return err
	}
	if !l.Enabled {
		if l.State == "off" {
			return nil
		}
		// First our side, so that nothing rings any more even when Meta cannot be reached.
		if err = s.waDrop(ctx, l); err != nil {
			return err
		}
		if err = s.g(ctx, a.Token, "POST", a.External+"/settings", nil, M{"calling": wish}, nil); err != nil {
			return err
		}
		_, err = s.DB.Sys.Exec(ctx, "UPDATE wa_lines SET state='off',problem='',synced_at=now(),meta='{}' WHERE id=$1", n)
		return err
	}
	var info M
	if err = s.g(ctx, a.Token, "GET", a.External, url.Values{"fields": {numberFields}}, nil, &info); err != nil {
		return err
	}
	s.keepInfo(ctx, a, info)
	number := regexp.MustCompile(`\D`).ReplaceAllString(fmt.Sprint(info["display_phone_number"]), "")
	if len(number) < 7 {
		return conflict("Meta did not tell us the phone number of this account.")
	}
	if err = s.g(ctx, a.Token, "POST", a.External+"/settings", nil, M{"calling": wish}, nil); err != nil {
		return err
	}
	var got struct {
		Calling struct {
			Status string `json:"status"`
			SIP    struct {
				Servers []struct {
					Host     string `json:"hostname"`
					Password string `json:"sip_user_password"`
				} `json:"servers"`
			} `json:"sip"`
			Limits struct {
				List []struct {
					Type, Reason string
					Until        any `json:"expiration"`
				} `json:"restrictions_list"`
			} `json:"restrictions"`
		} `json:"calling"`
	}
	if err = s.g(ctx, a.Token, "GET", a.External+"/settings", url.Values{"include_sip_credentials": {"true"}}, nil, &got); err != nil {
		return err
	}
	pw, domain := "", s.sipDomain(ctx)
	for _, x := range got.Calling.SIP.Servers {
		if x.Host == domain {
			pw = x.Password
		}
	}
	if pw == "" {
		return conflict("Meta did not send the password for the phone line. The access token needs the right whatsapp_business_management.")
	}
	limits := []M{}
	for _, x := range got.Calling.Limits.List {
		limits = append(limits, M{"type": x.Type, "reason": x.Reason, "until": x.Until})
	}
	err = pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if l.Number != "" && l.Number != number {
			if err := provision.DropWALine(ctx, tx, l.Number); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE wa_lines SET number=$2 WHERE id=$1", n, number); err != nil {
			return err
		}
		if l.Trunk == nil {
			l.Trunk = new(int64)
			if err := tx.QueryRow(ctx, "INSERT INTO trunks(company_id,name,host,port,mode,kind,transport,codecs) VALUES($1,$2,$3,5061,'ip','whatsapp','transport-tls','opus,alaw,ulaw') RETURNING id", a.Company, "WhatsApp +"+number, s.Cfg.WASIPHost).Scan(l.Trunk); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE trunks SET name=$2,host=$3,max_channels=$4,enabled=true WHERE id=$1", *l.Trunk, "WhatsApp +"+number, s.Cfg.WASIPHost, l.Max); err != nil {
			return err
		}
		if err := provision.SetWALine(ctx, tx, provision.WALine{Trunk: *l.Trunk, Company: a.Company, Number: number, Password: pw, Host: s.Cfg.WASIPHost, Via: s.Cfg.WASIPVia, Domain: domain}); err != nil {
			return err
		}
		m, _ := json.Marshal(M{"sent": digest(wish), "note": note, "limits": limits, "domain": domain})
		_, err := tx.Exec(ctx, "UPDATE wa_lines SET trunk_id=$2,state='on',problem='',synced_at=now(),meta=$3 WHERE id=$1", n, *l.Trunk, m)
		return err
	})
	if e := (*pgconn.PgError)(nil); errors.As(err, &e) && e.ConstraintName == "wa_lines_number" {
		err = conflict("Another company on this system already takes the calls of this number.")
	}
	return err
}

// waDrop takes a line out of Asterisk. The trunk row stays for the reports.
func (s *Server) waDrop(ctx context.Context, l *waLine) error {
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if l.Trunk != nil {
			if _, err := tx.Exec(ctx, "UPDATE trunks SET enabled=false,endpoint_id=NULL WHERE id=$1", *l.Trunk); err != nil {
				return err
			}
		}
		return provision.DropWALine(ctx, tx, l.Number)
	})
	if err == nil && l.Trunk != nil && s.PBX != nil {
		s.PBX.WAHangup(*l.Trunk)
	}
	return err
}

// waCallTick keeps the certificate fresh and repeats settings that changed or failed.
func (s *Server) waCallTick(ctx context.Context) {
	s.lineTick(ctx)
	// Lines whose WhatsApp account was deleted or whose company lost the module.
	rows, err := s.DB.Sys.Query(ctx, "SELECT t.id,coalesce(t.endpoint_id,'') FROM trunks t WHERE t.kind='whatsapp' AND t.enabled AND NOT EXISTS (SELECT 1 FROM wa_lines w JOIN companies c ON c.id=w.company_id WHERE w.trunk_id=t.id AND c.modules @> ARRAY['meta','calls'])")
	if err != nil {
		return
	}
	type gone struct {
		ID     int64
		Number string
	}
	lost, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[gone])
	for _, x := range lost {
		s.waDrop(ctx, &waLine{Trunk: &x.ID, Number: x.Number})
	}
	rows, err = s.DB.Sys.Query(ctx, "SELECT w.id,w.account_id FROM wa_lines w JOIN meta_accounts a ON a.id=w.account_id AND a.enabled JOIN companies c ON c.id=w.company_id AND c.status<>'suspended' AND c.modules @> ARRAY['meta','calls'] WHERE w.enabled AND w.synced_at<now()-interval '1 minute' OR w.state='problem' AND w.synced_at<now()-interval '10 minutes'")
	if err != nil {
		return
	}
	type due struct{ ID, Account int64 }
	todo, _ := pgx.CollectRows(rows, pgx.RowToStructByPos[due])
	for _, x := range todo {
		l := &waLine{}
		if l.scan(s.DB.Sys.QueryRow(ctx, waLineCols+"id=$1", x.ID)) != nil {
			continue
		}
		wish, _, err := s.waWish(ctx, l)
		same := err == nil && l.State == "on" && l.Meta["sent"] == digest(wish)
		if same || l.State == "problem" && l.Synced != nil && time.Since(*l.Synced) < 10*time.Minute {
			continue
		}
		if a, err := s.account(ctx, "a.id=$1", x.Account); err == nil {
			if err = s.waSync(ctx, a, x.ID); err != nil {
				slog.Warn("WhatsApp calls", "account", x.Account, "err", err)
			}
		}
	}
}

// ── may we call? ──

type waPermit struct {
	Status string     `json:"status"` // none, asked, temporary, permanent, refused
	Until  *time.Time `json:"until"`
	Asked  *time.Time `json:"asked_at"`
	Missed int        `json:"unanswered"`
	Call   bool       `json:"can_call"`
	Ask    bool       `json:"can_ask"`
}

func (s *Server) keepPermit(ctx context.Context, a *metaAccount, peer, status string, until *time.Time, source string) {
	s.DB.Sys.Exec(ctx, `INSERT INTO wa_permissions(company_id,account_id,peer,status,until,answered_at,source) VALUES($1,$2,$3,$4,$5,CASE WHEN $6<>'' THEN now() END,$6)
		ON CONFLICT (account_id,peer) DO UPDATE SET status=excluded.status,until=excluded.until,answered_at=coalesce(excluded.answered_at,wa_permissions.answered_at),source=coalesce(nullif(excluded.source,''),wa_permissions.source),unanswered=CASE WHEN excluded.source<>'' THEN 0 ELSE wa_permissions.unanswered END,updated_at=now()`,
		a.Company, a.ID, peer, status, until, source)
}

func unixTime(v any) *time.Time {
	n, _ := v.(json.Number)
	sec := atoi(first(n.String(), strings.TrimSuffix(fmt.Sprint(v), ".0")))
	if f, ok := v.(float64); ok {
		sec = int64(f)
	}
	if sec <= 0 {
		return nil
	}
	t := time.Unix(sec, 0)
	return &t
}

// permit asks Meta whether we may call this person now.
func (s *Server) permit(ctx context.Context, a *metaAccount, peer string) (*waPermit, error) {
	q := url.Values{"user_wa_id": {peer}}
	if waUser.MatchString(peer) {
		q = url.Values{"recipient": {peer}}
	}
	var v struct {
		Permission struct {
			Status string
			Until  any `json:"expiration_time"`
		}
		Actions []struct {
			Name string `json:"action_name"`
			OK   bool   `json:"can_perform_action"`
		}
	}
	if err := s.g(ctx, a.Token, "GET", a.External+"/call_permissions", q, nil, &v); err != nil {
		return nil, err
	}
	p := &waPermit{Status: "none"}
	old := ""
	s.DB.Sys.QueryRow(ctx, "SELECT status,asked_at,unanswered FROM wa_permissions WHERE account_id=$1 AND peer=$2", a.ID, peer).Scan(&old, &p.Asked, &p.Missed)
	switch v.Permission.Status {
	case "temporary", "permanent":
		p.Status, p.Until = v.Permission.Status, unixTime(v.Permission.Until)
	default:
		if old == "asked" || old == "refused" {
			p.Status = old
		}
	}
	for _, x := range v.Actions {
		switch x.Name {
		case "start_call":
			p.Call = x.OK
		case "send_call_permission_request":
			p.Ask = x.OK
		}
	}
	if p.Status != old && (old != "" || p.Status != "none") {
		s.keepPermit(ctx, a, peer, p.Status, p.Until, "")
	}
	return p, nil
}

// Meta does not let businesses with these numbers call out over WhatsApp.
var noOutgoing = []string{"1", "20", "84", "234"}

func (s *Server) waCallState(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	var state, number string
	var tpl *int64
	if c.kind != "dm" || a.Channel != "whatsapp" || !id.moduleOn("meta+calls") || s.DB.Sys.QueryRow(r.Context(), "SELECT state,number,permission_template_id FROM wa_lines WHERE account_id=$1 AND enabled", a.ID).Scan(&state, &number, &tpl) != nil || state != "on" {
		return M{"on": false}, nil
	}
	p, err := s.permit(r.Context(), a, c.peer)
	if err != nil {
		return nil, metaErr(err)
	}
	why := ""
	_, closed := c.window(a.Channel, true)
	for _, x := range noOutgoing {
		if strings.HasPrefix(number, x) {
			p.Call, p.Ask, why = false, false, "Meta does not allow calls from numbers of this country yet. Send a call button instead: then the customer calls you."
		}
	}
	return M{"on": true, "permission": p, "template": tpl, "open": closed == nil, "why": why, "phone": id.Can("agent.use")}, nil
}

func (s *Server) waCallAsk(r *http.Request, id *Ident) (any, error) {
	c, a, err := s.loadConv(r, id)
	if err != nil {
		return nil, err
	}
	var in struct{ Text string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	ctx := r.Context()
	var tpl *int64
	if a.Channel != "whatsapp" || c.kind != "dm" || s.DB.Sys.QueryRow(ctx, "SELECT permission_template_id FROM wa_lines WHERE account_id=$1 AND enabled AND state='on'", a.ID).Scan(&tpl) != nil {
		return nil, conflict("WhatsApp calls are not switched on for this number.")
	}
	in.Text = first(strings.TrimSpace(in.Text), "We would like to call you on WhatsApp. May we?")
	if len([]rune(in.Text)) > 1000 {
		return nil, badField("text", "Write at most 1000 characters.")
	}
	if _, closed := c.window(a.Channel, true); closed == nil {
		var ext string
		if ext, err = s.say(ctx, a, c, M{"type": "interactive", "interactive": M{"type": "call_permission_request", "action": M{"name": "call_permission_request"}, "body": M{"text": in.Text}}}, true); err != nil {
			return nil, metaErr(err)
		}
		err = s.addMessage(ctx, a.Company, c.id, "out", "call_ask", in.Text, ext, M{}, id.User)
	} else if tpl == nil {
		return nil, conflict("The customer last wrote more than 24 hours ago. Choose a template that asks for permission on the page WhatsApp calling, or wait until they write.")
	} else {
		t, e := s.template(ctx, id.Company, *tpl)
		if e != nil {
			return nil, conflict("The template that asks for permission no longer exists.")
		}
		var ext string
		vars := make([]string, TemplateVars(t.Body))
		if len(vars) > 0 {
			vars[0] = first(c.name, "-")
		}
		if ext, err = s.sendTpl(ctx, a, t, c.peer, vars, nil); err != nil {
			return nil, metaErr(err)
		}
		err = s.addMessage(ctx, a.Company, c.id, "out", "template", t.fill(vars), ext, s.tplMedia(ctx, t), id.User)
	}
	if err != nil {
		return nil, err
	}
	s.asked(ctx, a, c.peer, id.User)
	return nil, nil
}

// asked remembers that we asked for permission to call.
func (s *Server) asked(ctx context.Context, a *metaAccount, peer string, user int64) {
	s.DB.Sys.Exec(ctx, `INSERT INTO wa_permissions(company_id,account_id,peer,status,asked_at,asked_by,asks) VALUES($1,$2,$3,'asked',now(),nullif($4,0),1)
		ON CONFLICT (account_id,peer) DO UPDATE SET status=CASE WHEN wa_permissions.status='permanent' OR wa_permissions.status='temporary' AND wa_permissions.until>now() THEN wa_permissions.status ELSE 'asked' END,asked_at=now(),asked_by=excluded.asked_by,asks=wa_permissions.asks+1,updated_at=now()`, a.Company, a.ID, peer, user)
}

// permitReply keeps the answer that the customer gave in WhatsApp.
func (s *Server) permitReply(ctx context.Context, a *metaAccount, peer, response, source string, forever bool, until any) (string, M) {
	t := unixTime(until)
	status, text := "refused", "Does not want to be called."
	if response == "accept" {
		if status, text = "temporary", "You may call me."; forever {
			status, t = "permanent", nil
		}
	} else {
		t = nil
	}
	s.keepPermit(ctx, a, peer, status, t, first(source, "user_action"))
	s.Hub.ToPerm(a.Company, "inbox.view", "changed", M{"res": "wa_permissions"})
	s.Emit(a.Company, "whatsapp.call_permission", M{"phone": peer, "status": status, "until": t})
	return text, M{"answer": status, "until": t}
}

// mayCall stops a call that Meta would refuse.
func (s *Server) mayCall(ctx context.Context, company, conv int64) error {
	c, err := s.convByID(ctx, conv)
	if err != nil {
		return notFound()
	}
	a, err := s.account(ctx, "a.id=$1 AND a.enabled AND a.company_id=$2", c.account, company)
	if err != nil {
		return conflict("This account is switched off.")
	}
	p, err := s.permit(ctx, a, c.peer)
	if err != nil {
		return metaErr(err)
	}
	if !p.Call {
		if p.Status == "temporary" || p.Status == "permanent" {
			return conflict("WhatsApp does not allow another call to this customer today.")
		}
		return conflict("The customer has not allowed calls yet. Ask for permission first.")
	}
	return nil
}

// ── calls and their chats ──

// WAArrived finds or makes the chat and the contact of a caller.
func (s *Server) WAArrived(w *pbx.WACall) {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	a, err := s.account(ctx, "a.id=$1", w.Account)
	if err != nil {
		return
	}
	phone := w.Peer
	if waUser.MatchString(phone) {
		phone = ""
	}
	if w.Peer = s.waPeer(ctx, a, phone, w.User); w.Peer == "" {
		return
	}
	if w.Conv, err = s.talk(ctx, a, "dm", w.Peer, w.Name); err != nil {
		return
	}
	if w.User != "" {
		s.DB.Sys.Exec(ctx, "UPDATE conversations SET peer_user=$2 WHERE id=$1 AND peer_user=''", w.Conv, w.User)
	}
	var contact *int64
	s.DB.Sys.QueryRow(ctx, "SELECT contact_id FROM conversations WHERE id=$1", w.Conv).Scan(&contact)
	if contact == nil {
		if contact = s.newPerson(ctx, a, w.Peer, w.Name); contact != nil {
			s.DB.Sys.Exec(ctx, "UPDATE conversations SET contact_id=$2 WHERE id=$1", w.Conv, *contact)
		}
	}
	if w.Ref != "" { // a link or a button with a reference brought this call
		s.DB.Sys.Exec(ctx, "WITH l AS (UPDATE short_links SET calls=calls+1 WHERE account_id=$1 AND code=$2 RETURNING id) UPDATE conversations SET link_id=l.id,link_at=now() FROM l WHERE conversations.id=$3", a.ID, w.Ref, w.Conv)
	}
	if contact != nil {
		w.Contact = *contact
		s.DB.Sys.QueryRow(ctx, "SELECT name FROM contacts WHERE id=$1", w.Contact).Scan(&w.ContactName)
	}
}

func mmss(n int) string { return fmt.Sprintf("%d:%02d", n/60, n%60) }

// WAEnded writes the call into the chat.
func (s *Server) WAEnded(call int64, w *pbx.WACall, dir, result string, talk int, user int64) {
	if w.Conv == 0 {
		return
	}
	go func() {
		defer safe.Catch()

		ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		a, err := s.account(ctx, "a.id=$1", w.Account)
		if err != nil {
			return
		}
		answered := result == "answered" || talk > 0
		if dir == "outbound" {
			if answered {
				s.DB.Sys.Exec(ctx, "UPDATE wa_permissions SET unanswered=0,updated_at=now() WHERE account_id=$1 AND peer=$2", w.Account, w.Peer)
			} else if result == "no_answer" || result == "declined" { // after four in a row Meta takes the permission away
				s.DB.Sys.Exec(ctx, "UPDATE wa_permissions SET unanswered=unanswered+1,updated_at=now() WHERE account_id=$1 AND peer=$2", w.Account, w.Peer)
			}
		}
		if result == "blocked" {
			return
		}
		s.callEntry(ctx, a, w.Conv, call, dir, result, answered, talk, user)
	}()
}

func (s *Server) callEntry(ctx context.Context, a *metaAccount, conv, call int64, dir, result string, answered bool, talk int, user int64) {
	in := dir == "inbound"
	text := map[bool]string{true: "Missed WhatsApp call", false: "WhatsApp call, not answered"}[in]
	if answered {
		text = "WhatsApp call, " + mmss(talk)
	}
	var who any
	if user != 0 {
		who = user
	}
	media, _ := json.Marshal(M{"call_id": call, "result": result, "answered": answered, "seconds": talk})
	d := map[bool]string{true: "in", false: "out"}[in]
	tag, err := s.DB.Sys.Exec(ctx, "INSERT INTO messages(company_id,conversation_id,direction,kind,body,external_id,media,user_id) VALUES($1,$2,$3,'call',$4,$5,$6,$7) ON CONFLICT DO NOTHING", a.Company, conv, d, text, fmt.Sprintf("call:%d", call), media, who)
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	missed := in && !answered
	// A call opens the 24 hours for free answers, like a message does. A missed call needs somebody.
	s.DB.Sys.Exec(ctx, "UPDATE conversations SET last_text=$2,last_at=now(),last_inbound_at=CASE WHEN $3 THEN now() ELSE last_inbound_at END,unread=unread+CASE WHEN $4 THEN 1 ELSE 0 END,status=CASE WHEN $4 THEN 'open' ELSE status END,closed_at=CASE WHEN $4 THEN NULL ELSE closed_at END,snoozed_until=CASE WHEN $4 THEN NULL ELSE snoozed_until END WHERE id=$1", conv, text, in, missed)
	s.Hub.ToPerm(a.Company, "inbox.view", "inbox", M{"id": conv, "direction": d, "text": text})
	if !missed {
		return
	}
	var reply string
	s.DB.Sys.QueryRow(ctx, "SELECT missed_text FROM wa_lines WHERE account_id=$1", a.ID).Scan(&reply)
	if c, err := s.convByID(ctx, conv); err == nil && reply != "" {
		var again bool // someone who tries three times gets one message
		s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM messages WHERE conversation_id=$1 AND direction='out' AND body=$2 AND created_at>now()-interval '1 hour')", conv, reply).Scan(&again)
		if !again {
			if ext, err := s.sendText(ctx, a, c, reply, false); err == nil {
				s.addMessage(ctx, a.Company, conv, "out", "text", reply, ext, M{}, nil)
				s.DB.Sys.Exec(ctx, "UPDATE conversations SET unread=greatest(unread,1) WHERE id=$1", conv) // the text is no answer
			} else {
				slog.Warn("missed call text", "err", err)
			}
		}
	}
	var free bool
	if s.DB.Sys.QueryRow(ctx, "SELECT assignee_id IS NULL FROM conversations WHERE id=$1", conv).Scan(&free); free {
		s.assign(ctx, a, conv)
	}
}

// waCallEvent takes Meta's own notice about a call. We know our calls already; this finds those that never reached us.
func (s *Server) waCallEvent(ctx context.Context, via *metaAccount, raw json.RawMessage) error {
	var v struct {
		Meta struct {
			ID string `json:"phone_number_id"`
		} `json:"metadata"`
		Contacts []struct {
			WaID    string `json:"wa_id"`
			User    string `json:"user_id"`
			Profile struct{ Name, Username string }
		}
		Calls []struct {
			ID, From, To, Event, Direction string
			User                           string `json:"from_user_id"`
			Start                          any    `json:"start_time"`
			Timestamp                      any
		}
	}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	a := s.asset(ctx, via, "whatsapp", v.Meta.ID)
	if a == nil {
		return nil
	}
	for _, x := range v.Calls {
		if x.Event != "terminate" || x.Direction != "USER_INITIATED" || x.ID == "" {
			continue
		}
		var trunk int64
		var number string
		if s.DB.Sys.QueryRow(ctx, "SELECT coalesce(trunk_id,0),number FROM wa_lines WHERE account_id=$1 AND enabled", a.ID).Scan(&trunk, &number) != nil {
			continue // calls of this number are not ours
		}
		w := &pbx.WACall{Account: a.ID, Company: a.Company, User: x.User, Peer: strings.TrimPrefix(x.From, "+")}
		for _, c := range v.Contacts {
			w.Name, w.User = first(c.Profile.Name, c.Profile.Username), first(w.User, c.User)
		}
		if waUser.MatchString(w.Peer) {
			w.User, w.Peer = w.Peer, ""
		}
		w.Peer = first(w.Peer, w.User)
		var known, banned bool
		s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM calls WHERE company_id=$1 AND wacid=$2),exists(SELECT 1 FROM blocked_numbers WHERE company_id=$1 AND (phone=$3 OR right(phone,1)='*' AND starts_with($3,left(phone,-1))))", a.Company, x.ID, w.Peer).Scan(&known, &banned)
		if known || banned {
			continue
		}
		s.WAArrived(w)
		if w.Conv == 0 {
			continue
		}
		at := time.Now()
		if t := cmp.Or(unixTime(x.Start), unixTime(x.Timestamp)); t != nil {
			at = *t
		}
		var id int64
		shown := w.Peer
		if waUser.MatchString(shown) {
			shown = "anonymous"
		}
		if s.DB.Sys.QueryRow(ctx, `INSERT INTO calls(company_id,direction,source,from_number,to_number,status,result,contact_id,started_at,ended_at,trunk_id,via,wacid,conversation_id,hangup_by) VALUES($1,'inbound','trunk',$2,$3,'ended','not_reached',nullif($4,0),$5,now(),nullif($6,0),'whatsapp',$7,$8,'system') ON CONFLICT DO NOTHING RETURNING id`,
			a.Company, shown, number, w.Contact, at, trunk, x.ID, w.Conv).Scan(&id) != nil {
			continue
		}
		s.callEntry(ctx, a, w.Conv, id, "inbound", "not_reached", false, 0, 0)
		s.Hub.ToPerm(a.Company, "meta.edit", "notice", M{"text": "A WhatsApp call from " + first(w.ContactName, w.Name, shown) + " did not reach the phone system.", "kind": "error"})
	}
	return nil
}

// ── the encrypted line of the platform ──

func (s *Server) sipDomain(ctx context.Context) string {
	var d string
	s.DB.Sys.QueryRow(ctx, "SELECT domain FROM sip_tls").Scan(&d)
	return first(d, s.Cfg.SIPDomain)
}

// lineTick takes a new certificate as soon as there is one.
func (s *Server) lineTick(ctx context.Context) error {
	var mode, cert, sealed string
	var loaded *time.Time
	if err := s.DB.Sys.QueryRow(ctx, "SELECT mode,cert,key_enc,loaded_at FROM sip_tls").Scan(&mode, &cert, &sealed, &loaded); err != nil {
		return err
	}
	domain := s.sipDomain(ctx)
	fail := func(why string) error {
		s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET problem=$1,checked_at=now()", why)
		return conflict(why)
	}
	var chain, key []byte
	var err error
	if mode == "own" {
		if cert == "" {
			return fail("Add the certificate and its key.")
		}
		k, e := s.Box.Open(sealed)
		if e != nil {
			return fail("The key cannot be read. Add it again.")
		}
		chain, key = []byte(cert), []byte(k)
	} else {
		if s.Cfg.SIPCertFrom == "" {
			return fail("The folder with the certificate of the web server is not set (SIP_CERT_FROM). Set it, or paste a certificate.")
		}
		if chain, key, err = provision.FindCert(s.Cfg.SIPCertFrom, domain); err != nil {
			return fail(err.Error())
		}
	}
	c, err := provision.ReadCert(chain, key, domain)
	if c != nil {
		s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET names=$1,issuer=$2,not_after=$3,fingerprint=$4", c.Names, c.Issuer, c.NotAfter, c.Print)
	}
	if err != nil {
		return fail(err.Error())
	}
	changed, err := provision.UseCert(ctx, s.DB.Sys, s.Cfg, c)
	if err != nil {
		return fail("The certificate cannot be stored for the phone system: " + err.Error())
	}
	if (changed || loaded == nil) && s.PBX != nil {
		if err = s.PBX.ReloadModule(ctx, "res_pjsip.so"); err != nil {
			s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET loaded_at=NULL")
			return fail("The phone system did not load the certificate: " + err.Error())
		}
		time.Sleep(300 * time.Millisecond)
	}
	if s.PBX != nil { // Asterisk does not say when it could not open the port, so we knock
		if err = provision.TryTLS(ctx, s.Cfg, domain, s.lineHost()); err != nil {
			s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET loaded_at=NULL")
			return fail("The phone system does not answer on port " + provision.SIPPort(s.Cfg) + ": " + err.Error())
		}
		if changed || loaded == nil {
			s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET loaded_at=now()")
			s.trunksToLine(ctx)
		}
	}
	s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET problem='',checked_at=now()")
	return nil
}

func (s *Server) lineGet(r *http.Request, id *Ident) (any, error) {
	ctx := r.Context()
	out, err := db1(ctx, s, "SELECT domain,mode,names,issuer,not_after,fingerprint,problem,loaded_at,checked_at,cert<>'' AS has_own FROM sip_tls")
	if err != nil {
		return nil, err
	}
	lines, err := db.List(ctx, s.DB.Sys, "SELECT w.id,c.id AS company_id,c.name AS company,w.number,w.state,w.problem,w.synced_at,(SELECT count(*) FROM calls k WHERE k.trunk_id=w.trunk_id AND k.started_at>now()-interval '7 days') AS calls FROM wa_lines w JOIN companies c ON c.id=w.company_id WHERE w.enabled ORDER BY c.name")
	return M{"line": out, "domain": s.sipDomain(ctx), "default_domain": s.Cfg.SIPDomain, "port": provision.SIPPort(s.Cfg), "folder": s.Cfg.SIPCertFrom != "", "meta": s.Cfg.WASIPHost, "lines": lines}, err
}

func (s *Server) lineSet(r *http.Request, id *Ident) (any, error) {
	var in struct{ Domain, Mode, Cert, Key string }
	if err := body(r, &in); err != nil {
		return nil, err
	}
	in.Domain = strings.ToLower(strings.TrimSpace(in.Domain))
	if in.Domain != "" && !regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`).MatchString(in.Domain) {
		return nil, badField("domain", "Enter a domain name such as phone.example.com, without https://.")
	}
	if in.Mode != "auto" && in.Mode != "own" {
		return nil, badField("mode", "Choose where the certificate comes from.")
	}
	ctx := r.Context()
	if in.Mode == "own" && (in.Cert != "" || in.Key != "") {
		if _, err := provision.ReadCert([]byte(in.Cert), []byte(in.Key), first(in.Domain, s.Cfg.SIPDomain)); err != nil {
			return nil, badField("cert", err.Error())
		}
		if _, err := s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET cert=$1,key_enc=$2", in.Cert, s.Box.Seal(in.Key)); err != nil {
			return nil, err
		}
	}
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE sip_tls SET domain=$1,mode=$2,updated_at=now()", in.Domain, in.Mode); err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "sip_tls", 1, M{"domain": in.Domain, "mode": in.Mode})
	return nil, s.lineTick(ctx)
}

// lineHost is where Asterisk listens, seen from this server.
func (s *Server) lineHost() string {
	if u, err := url.Parse(s.Cfg.ARIURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "127.0.0.1"
}

// lineTest connects to the line like Meta does, from inside and over its public name.
func (s *Server) lineTest(r *http.Request, id *Ident) (any, error) {
	ctx, stop := context.WithTimeout(r.Context(), 12*time.Second)
	defer stop()
	if err := s.lineTick(ctx); err != nil {
		return nil, err
	}
	d := s.sipDomain(ctx)
	say := func(err error) M {
		if err == nil {
			return M{"ok": true}
		}
		return M{"ok": false, "why": err.Error()}
	}
	return M{"inside": say(provision.TryTLS(ctx, s.Cfg, d, s.lineHost())), "outside": say(provision.TryTLS(ctx, s.Cfg, d, d))}, nil
}

// sendCallButton sends a message with a button that calls us over WhatsApp. The call is free for both sides.
func (s *Server) sendCallButton(ctx context.Context, a *metaAccount, c *conv, text, words string, minutes int, ref string, user int64) error {
	var on bool
	if a.Channel != "whatsapp" || s.DB.Sys.QueryRow(ctx, "SELECT enabled AND state='on' FROM wa_lines WHERE account_id=$1", a.ID).Scan(&on) != nil || !on {
		return conflict("WhatsApp calls are not switched on for this number.")
	}
	if words = strings.TrimSpace(words); len([]rune(words)) > 20 {
		return badField("call_text", "At most 20 characters on the button.")
	}
	if minutes == 0 {
		minutes = 7 * 24 * 60
	}
	if minutes < 1 || minutes > 43200 {
		return badField("call_minutes", "The button works for 1 minute to 30 days.")
	}
	p := M{"display_text": words, "ttl_minutes": minutes}
	if ref != "" {
		p["payload"] = ref
	}
	ext, err := s.say(ctx, a, c, M{"type": "interactive", "interactive": M{"type": "voice_call", "body": M{"text": text}, "action": M{"name": "voice_call", "parameters": p}}}, true)
	if err != nil {
		return err
	}
	return s.addMessage(ctx, a.Company, c.id, "out", "text", text, ext, M{"call_button": words}, user)
}

func waCallReport(sp span, one, list query) {
	const in = "c.via='whatsapp' AND c.started_at>=$1 AND c.started_at<$2"
	const sums = "count(*) AS calls,count(*) FILTER (WHERE c.direction='inbound') AS inbound,count(*) FILTER (WHERE c.direction='inbound' AND c.connected_at IS NOT NULL) AS answered,count(*) FILTER (WHERE c.direction='inbound' AND c.connected_at IS NULL) AS missed,count(*) FILTER (WHERE c.direction='outbound') AS outbound,count(*) FILTER (WHERE c.direction='outbound' AND c.connected_at IS NOT NULL) AS out_answered,coalesce(sum(c.talk_seconds),0)::int AS talk"
	// Meta counts calls that we start in blocks of six seconds. Calls from customers are free.
	const cost = "coalesce(sum(CASE WHEN c.direction='outbound' AND c.talk_seconds>0 THEN ceil(c.talk_seconds/6.0)*6/60*w.per_minute END),0)::float8 AS cost"
	const from = " FROM calls c LEFT JOIN wa_lines w ON w.trunk_id=c.trunk_id WHERE " + in
	one("totals", "SELECT "+sums+","+cost+",coalesce(max(w.currency),'') AS currency,coalesce(round(avg(c.wait_seconds) FILTER (WHERE c.direction='inbound' AND c.connected_at IS NOT NULL)),0)::int AS wait"+from, sp.from, sp.to)
	list("series", "SELECT to_char(d,'YYYY-MM-DD') AS t,count(c.id) FILTER (WHERE c.connected_at IS NOT NULL) AS answered,count(c.id) FILTER (WHERE c.connected_at IS NULL) AS missed FROM generate_series(($1::timestamptz AT TIME ZONE $3)::date,(($2::timestamptz-interval '1 second') AT TIME ZONE $3)::date,interval '1 day') d LEFT JOIN calls c ON c.via='whatsapp' AND (c.started_at AT TIME ZONE $3)::date=d::date AND c.started_at>=$1 AND c.started_at<$2 GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	list("rows", "SELECT coalesce((SELECT name FROM trunks t WHERE t.id=c.trunk_id),'Removed number') AS name,"+sums+","+cost+from+" GROUP BY c.trunk_id ORDER BY calls DESC", sp.from, sp.to)
	list("agents", "SELECT u.name,count(*) FILTER (WHERE c.direction='inbound') AS inbound,count(*) FILTER (WHERE c.direction='outbound') AS outbound,coalesce(sum(c.talk_seconds),0)::int AS talk FROM calls c JOIN users u ON u.id=c.agent_id WHERE "+in+" AND c.connected_at IS NOT NULL GROUP BY 1 ORDER BY talk DESC", sp.from, sp.to)
	list("hours", "SELECT extract(hour FROM c.started_at AT TIME ZONE $3)::int AS hour,count(*) AS n,count(c.connected_at) AS people FROM calls c WHERE c.direction='inbound' AND "+in+" GROUP BY 1 ORDER BY 1", sp.from, sp.to, sp.tz)
	one("asked", "SELECT count(*) FILTER (WHERE asked_at>=$1 AND asked_at<$2) AS asked,count(*) FILTER (WHERE answered_at>=$1 AND answered_at<$2 AND status IN ('temporary','permanent')) AS allowed,count(*) FILTER (WHERE answered_at>=$1 AND answered_at<$2 AND status='refused') AS refused FROM wa_permissions", sp.from, sp.to)
	list("links", "SELECT name,clicks,calls FROM short_links WHERE opens='call' ORDER BY calls DESC,clicks DESC LIMIT 20")
}
