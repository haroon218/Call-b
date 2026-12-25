package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/secure"
	"github.com/jackc/pgx/v5"
)

// Emit tells customer webhooks and automations that something happened. It never blocks a call.
func (s *Server) Emit(company int64, event string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		defer func() {
			if p := recover(); p != nil {
				slog.Error("event", "event", event, "err", p)
			}
		}()
		if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO webhook_deliveries(company_id,webhook_id,url,event,payload) SELECT company_id,id,url,$2::text,$3::jsonb FROM webhooks WHERE company_id=$1 AND enabled AND $2::text=ANY(events) AND (client_id IS NULL OR client_id::text=$3::jsonb->>'client_id')", company, event, b); err != nil {
			slog.Error("webhook", "err", err)
		}
		s.wakeWorker()
		if event == "call.started" {
			go s.crmCaller(context.WithoutCancel(ctx), company, b)
		}
		if event == "call.ended" {
			s.mailCall(ctx, company, b)
		}
		if !slices.Contains(loud, event) {
			s.automate(ctx, company, event, b)
		}
	}()
}

func (s *Server) wakeWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Server) callbackSecret(company int64) string {
	return "whsec_" + hex.EncodeToString(s.Box.Derive("order-callback:" + itoa(company)))[:48]
}

func (s *Server) callbackSecretGet(_ *http.Request, id *Ident) (any, error) {
	return M{"secret": s.callbackSecret(id.Company)}, nil
}

// Signature is sent as "X-Switchyard-Signature: t=<unix>,v1=<hex HMAC-SHA256 of t.body>".
func Signature(secret string, at int64, body []byte) string {
	t := strconv.FormatInt(at, 10)
	return "t=" + t + ",v1=" + secure.HMACHex(secret, append([]byte(t+"."), body...))
}

// Start runs the background work of the API: webhooks, broadcasts and ad sync.
func (s *Server) Start(ctx context.Context) {
	s.aiCallsBroken(ctx)
	go s.loop(ctx, 5*time.Second, s.wake, s.deliver)
	go s.loop(ctx, 10*time.Second, s.mailWake, s.mailTick)
	go s.loop(ctx, time.Minute, nil, s.taskMails)
	go s.loop(ctx, time.Minute, nil, s.stuckDeals)
	go s.loop(ctx, 4*time.Second, s.leadWake, s.leadTick)
	go s.loop(ctx, 5*time.Second, s.ticketWake, s.ticketTick)
	go s.loop(ctx, 3*time.Second, s.boxWake, s.boxTick)
	go s.loop(ctx, 4*time.Second, s.textWake, s.textTick)
	go s.loop(ctx, 20*time.Second, nil, s.meetingTick)
	go s.loop(ctx, 20*time.Second, nil, s.planTick)
	go s.loop(ctx, 5*time.Second, nil, s.alertTick)
	go s.loop(ctx, time.Minute, s.calWake, s.calendarTick)
	go s.loop(ctx, 2*time.Second, nil, s.broadcastTick)
	go s.loop(ctx, 2*time.Second, s.smsWake, s.smsTick)
	go s.loop(ctx, 2*time.Second, nil, s.outreachTick)
	go s.loop(ctx, 30*time.Second, nil, s.remindTick)
	go s.loop(ctx, 2*time.Second, nil, s.sequenceTick)
	go s.loop(ctx, time.Minute, nil, s.groupTick)
	go s.loop(ctx, time.Second, nil, s.aiTick)
	go s.loop(ctx, 10*time.Second, s.kbWake, s.kbTick)
	go s.loop(ctx, 5*time.Second, nil, s.postTick)
	go s.loop(ctx, 10*time.Second, s.shopWake, s.shopTick)
	go s.loop(ctx, 5*time.Second, s.orderWake, s.pushTick)
	go s.loop(ctx, 10*time.Second, nil, s.chatOrderTick)
	go s.loop(ctx, 10*time.Second, nil, s.payTick)
	go s.loop(ctx, 15*time.Second, s.parcelWake, s.parcelTick)
	go s.loop(ctx, time.Minute, nil, s.waCallTick)
	go s.loop(ctx, time.Hour, nil, s.socialTick)
	go s.loop(ctx, time.Hour, nil, s.adsTick)
	go s.loop(ctx, 5*time.Second, nil, s.audienceTick)
	go s.loop(ctx, 20*time.Second, nil, s.resultTick)
	go s.loop(ctx, 20*time.Second, nil, s.repMailTick)
	go s.loop(ctx, time.Minute, s.billWake, s.billTick)
	go s.loop(ctx, 20*time.Second, nil, s.newsTick)
	go s.loop(ctx, 2*time.Second, s.crmWake, s.crmTick)
	go s.loop(ctx, time.Hour, nil, s.cleanup)
}

func (s *Server) loop(ctx context.Context, every time.Duration, wake chan struct{}, fn func(context.Context)) {
	for {
		func() {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("background job", "err", p)
				}
			}()
			fn(ctx)
		}()
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(every):
		}
	}
}

func (s *Server) cleanup(ctx context.Context) {
	s.sweepFiles(ctx)
	s.textSweep(ctx)
	s.sweepRecordings(ctx)
	for _, q := range []string{
		"DELETE FROM sessions WHERE expires_at<now()-interval '1 day'",
		"DELETE FROM webhook_deliveries WHERE created_at<now()-interval '30 days'",
		"DELETE FROM emails WHERE created_at<now()-interval '180 days'",
		"DELETE FROM password_links WHERE expires_at<now()-interval '1 day'",
		"DELETE FROM call_events WHERE at<now()-interval '180 days'",
		"DELETE FROM queue_log WHERE at<now()-interval '180 days'",
		"DELETE FROM crm_log WHERE at<now()-interval '45 days'",
		"DELETE FROM api_replies WHERE created_at<now()-interval '2 days'",
		"DELETE FROM chat_drafts WHERE updated_at<now()-interval '60 days'",
		"DELETE FROM chat_rule_runs WHERE at<now()-interval '400 days'",
	} {
		if _, err := s.DB.Sys.Exec(ctx, q); err != nil {
			slog.Error("cleanup", "err", err)
		}
	}
}

var backoff = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour}

type delivery struct {
	ID       int64
	Company  int64
	URL      string
	Event    string
	Payload  json.RawMessage
	Attempts int
	Created  time.Time
	Secret   string
	Hook     *int64
	Format   string
}

// deliver sends waiting webhooks, up to 10 at the same time.
func (s *Server) deliver(ctx context.Context) {
	for {
		rows, err := s.DB.Sys.Query(ctx, `UPDATE webhook_deliveries d SET attempts=attempts+1, next_attempt_at=now()+interval '2 minutes' WHERE id = ANY(ARRAY(SELECT id FROM webhook_deliveries WHERE status='pending' AND next_attempt_at<=now() ORDER BY id LIMIT 50 FOR UPDATE SKIP LOCKED))
			RETURNING id,company_id,url,event,payload,attempts,created_at,coalesce((SELECT secret_enc FROM webhooks w WHERE w.id=d.webhook_id),''),webhook_id,coalesce((SELECT format FROM webhooks w WHERE w.id=d.webhook_id),'json')`)
		if err != nil {
			slog.Error("webhooks", "err", err)
			return
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[delivery])
		if err != nil || len(list) == 0 {
			return
		}
		sem := make(chan struct{}, 10)
		for _, d := range list {
			sem <- struct{}{}
			go func() { defer func() { <-sem }(); s.send(ctx, d) }()
		}
		for range cap(sem) {
			sem <- struct{}{}
		}
	}
}

func (s *Server) send(ctx context.Context, d delivery) {
	secret := s.callbackSecret(d.Company)
	if d.Hook != nil {
		secret, _ = s.Box.Open(d.Secret)
	}
	b, _ := json.Marshal(M{"id": fmt.Sprintf("evt_%d", d.ID), "event": d.Event, "created_at": d.Created.UTC(), "data": d.Payload})
	if d.Format != "json" {
		b, _ = json.Marshal(chatBody(d.Format, d.Event, d.Payload))
	}
	code, reply, err := s.Out.Do(ctx, "POST", d.URL, []flow.Header{{Name: "X-Switchyard-Event", Value: d.Event}, {Name: "X-Switchyard-Signature", Value: Signature(secret, time.Now().Unix(), b)}}, string(b))
	text := strings.ToValidUTF8(string(reply), "")
	if err != nil {
		text = err.Error()
	}
	if len(text) > 1000 {
		text = strings.ToValidUTF8(text[:1000], "")
	}
	status, wait := "delivered", time.Duration(0)
	if code == http.StatusGone && d.Hook != nil { // the other side has ended the subscription
		s.DB.Sys.Exec(ctx, "UPDATE webhooks SET enabled=false WHERE id=$1", *d.Hook)
		d.Attempts = len(backoff) + 1
	}
	if err != nil || code < 200 || code > 299 {
		status = "failed"
		if d.Attempts <= len(backoff) {
			status, wait = "pending", backoff[d.Attempts-1]
		}
	}
	if _, err := s.DB.Sys.Exec(ctx, "UPDATE webhook_deliveries SET status=$2,response_code=$3,response=$4,next_attempt_at=now()+make_interval(secs=>$5) WHERE id=$1", d.ID, status, code, strings.ReplaceAll(text, "\x00", ""), wait.Seconds()); err != nil {
		slog.Error("webhooks", "err", err)
	}
}

// webhookTest sends an example of an event, so that the other system can be set up before something real happens.
func (s *Server) webhookTest(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct{ Event string }
	if err = body(r, &in); err != nil {
		return nil, err
	}
	data := M{"hello": "This is a test."}
	if in.Event == "" {
		in.Event = "test"
	} else if x, ok := eventInfo[in.Event]; ok {
		data = M{}
		for k, v := range x.Sample {
			data[k] = v
		}
		data["test"] = true
	} else {
		return nil, badField("event", "Unknown event.")
	}
	b, _ := json.Marshal(data)
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), "INSERT INTO webhook_deliveries(company_id,webhook_id,url,event,payload) SELECT company_id,id,url,$2::text,$3::jsonb FROM webhooks WHERE id=$1", n, in.Event, b)
		if err == nil && tag.RowsAffected() == 0 {
			err = notFound()
		}
		return err
	})
	s.wakeWorker()
	return nil, err
}

func (s *Server) deliveryRetry(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), "UPDATE webhook_deliveries SET status='pending', attempts=0, next_attempt_at=now() WHERE id=$1", n)
		return err
	})
	s.wakeWorker()
	return nil, err
}

// ── automations ──

type action struct {
	Type     string   `json:"type"`
	Text     string   `json:"text"`  // tag, task title, ticket subject or notice
	Stage    string   `json:"stage"` // contact stage
	StageID  int64    `json:"stage_id"`
	User     int64    `json:"user_id"`
	Campaign int64    `json:"campaign_id"`
	Template int64    `json:"template_id"`
	Vars     []string `json:"vars"`
	Minutes  int      `json:"minutes"`
	Amount   float64  `json:"amount"`
	Points   int      `json:"points"`
	Sequence int64    `json:"sequence_id"`
	Kind     int64    `json:"kind_id"` // category of a ticket
	To       string   `json:"to"`      // an email goes to: contact, person or address
	Address  string   `json:"address"`
	Subject  string   `json:"subject"`
	Outreach int64    `json:"outreach_id"`
}

func (s *Server) automate(ctx context.Context, company int64, event string, data []byte) {
	type rule struct {
		ID      int64
		Conds   []struct{ Field, Op, Value string }
		Actions []action
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,conditions,actions FROM automations WHERE company_id=$1 AND event=$2 AND enabled ORDER BY id", company, event)
	if err != nil {
		return
	}
	rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rule])
	if err != nil {
		slog.Error("automations", "err", err)
		return
	}
	var series bool
	s.DB.Sys.QueryRow(ctx, "SELECT exists(SELECT 1 FROM sequences WHERE company_id=$1 AND enabled)", company).Scan(&series)
	if len(rules) == 0 && !series {
		return
	}
	vars, contact := s.eventVars(ctx, company, data)
	if series && contact != 0 {
		s.sequenceEvent(ctx, company, contact, event, vars)
	}
	for _, ru := range rules {
		if slices.ContainsFunc(ru.Conds, func(c struct{ Field, Op, Value string }) bool { return !flow.Compare(vars[c.Field], c.Op, c.Value) }) {
			continue
		}
		msg := ""
		for i, a := range ru.Actions {
			if err := s.runAction(ctx, company, contact, a, vars); err != nil {
				msg = fmt.Sprintf("Step %d (%s): %s", i+1, strings.ReplaceAll(a.Type, "_", " "), err)
				break
			}
		}
		s.DB.Sys.Exec(ctx, "UPDATE automations SET runs=runs+1,last_run_at=now(),last_error=$2 WHERE id=$1", ru.ID, msg)
	}
}

// eventVars flattens an event and adds the contact behind it.
func (s *Server) eventVars(ctx context.Context, company int64, data []byte) (map[string]string, int64) {
	var m map[string]any
	json.Unmarshal(data, &m)
	vars := map[string]string{}
	for k := range m {
		vars[k] = flow.Pick(m, k)
	}
	contact, _ := strconv.ParseInt(vars["contact_id"], 10, 64)
	if contact == 0 && vars["direction"]+vars["from"] != "" { // call events
		s.DB.Sys.QueryRow(ctx, "SELECT coalesce(contact_id,0) FROM calls WHERE id=$1::text::bigint AND company_id=$2", vars["id"], company).Scan(&contact)
	}
	if contact == 0 && vars["phone"] != "" {
		s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE company_id=$1 AND phone_norm=$2 ORDER BY id LIMIT 1", company, NormPhone(vars["phone"], s.countryOf(ctx, company))).Scan(&contact)
	}
	var name, phone, email, city, org, stage, source string
	var tags []string
	var score int
	if s.DB.Sys.QueryRow(ctx, "SELECT name,phone_norm,email,city,organization,status,source,tags,score FROM contacts WHERE id=$1 AND company_id=$2", contact, company).Scan(&name, &phone, &email, &city, &org, &stage, &source, &tags, &score) == nil {
		for k, v := range map[string]string{"name": name, "phone": phone, "email": email, "city": city, "organization": org, "stage": stage, "source": source, "tags": strings.Join(tags, ","), "score": strconv.Itoa(score)} {
			if vars[k] == "" {
				vars[k] = v
			}
		}
	} else {
		contact = 0
	}
	return vars, contact
}

var errNoContact = errors.New("this event has no contact")

func (s *Server) runAction(ctx context.Context, company, contact int64, a action, vars map[string]string) error {
	text := flow.Fill(a.Text, vars)
	var user, cid any
	if a.User != 0 {
		user = a.User
	}
	if contact != 0 {
		cid = contact
	}
	switch a.Type {
	case "add_tag", "set_stage", "add_score", "add_to_campaign":
		if contact == 0 {
			return errNoContact
		}
	case "start_sequence":
		if contact == 0 {
			return errNoContact
		}
		return s.enroll(ctx, company, a.Sequence, contact, vars)
	case "notify":
		if a.User != 0 {
			var ok bool
			if s.DB.Sys.QueryRow(ctx, "SELECT true FROM users WHERE id=$1 AND company_id=$2", a.User, company).Scan(&ok); !ok {
				return errors.New("this person no longer exists")
			}
			s.Hub.ToUser(a.User, "notice", M{"text": text, "contact_id": cid})
		} else {
			s.Hub.ToPerm(company, "contacts.view", "notice", M{"text": text, "contact_id": cid})
		}
		return nil
	case "send_email":
		m := outMail{Company: company, Kind: "automation", Subject: flow.Fill(a.Subject, vars), Text: text}
		switch a.To {
		case "person":
			if s.DB.Sys.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND company_id=$2 AND status='active'", a.User, company).Scan(&m.To) != nil {
				return errors.New("this person no longer exists")
			}
			m.User = a.User
		case "address":
			m.To = a.Address
		default:
			if m.Contact = contact; contact == 0 {
				return errNoContact
			}
			var off bool
			s.DB.Sys.QueryRow(ctx, "SELECT email,email_off_at IS NOT NULL FROM contacts WHERE id=$1 AND company_id=$2", contact, company).Scan(&m.To, &off)
			if m.To == "" {
				return errors.New("this contact has no email address")
			}
			if off {
				return errors.New("this contact does not want automatic emails")
			}
		}
		return s.mail(ctx, m)
	case "send_sms":
		m := outSMS{Company: company, Source: "automation", Text: text, Marketing: true}
		if a.To == "address" {
			m.Phone = flow.Fill(a.Address, vars)
		} else if m.Contact, m.Phone = contact, vars["phone"]; contact == 0 {
			return errNoContact
		}
		_, err := s.sendSMS(ctx, m)
		return err
	case "robo_call":
		if contact == 0 {
			return errNoContact
		}
		_, err := s.outAdd(ctx, company, a.Outreach, contact, "", "", vars)
		return err
	case "send_template":
		vs := []string{}
		for _, v := range a.Vars {
			vs = append(vs, flow.Fill(v, vars))
		}
		phone := vars["phone"]
		if phone == "" {
			return errors.New("there is no phone number")
		}
		return s.SendTemplate(ctx, company, a.Template, phone, vs)
	}
	return s.DB.Tenant(ctx, company, func(tx pgx.Tx) error {
		if a.User != 0 {
			var ok bool
			if tx.QueryRow(ctx, "SELECT true FROM users WHERE id=$1", a.User).Scan(&ok); !ok {
				return errors.New("this person no longer exists")
			}
		}
		one := func(what, sql string, args ...any) error {
			tag, err := tx.Exec(ctx, sql, args...)
			if err == nil && tag.RowsAffected() == 0 && what != "" {
				err = errors.New(what)
			}
			return err
		}
		due := time.Now().Add(time.Duration(a.Minutes) * time.Minute)
		if text == "" {
			text = "Follow up"
		}
		switch a.Type {
		case "add_tag":
			return one("", "UPDATE contacts SET tags=array_append(tags,$2) WHERE id=$1 AND NOT $2=ANY(tags)", contact, text)
		case "set_stage":
			return one("", "UPDATE contacts SET status=$2 WHERE id=$1", contact, a.Stage)
		case "add_score":
			return one("", "UPDATE contacts SET score=greatest(-1000,least(1000,score+$2)) WHERE id=$1", contact, a.Points)
		case "create_task":
			return one("", "INSERT INTO tasks(company_id,title,kind,due_at,contact_id,assignee_id) VALUES($1,$2,'call',$3,$4,$5)", company, text, due, cid, user)
		case "create_ticket":
			return one("", "INSERT INTO tickets(company_id,subject,contact_id,assignee_id,source,kind_id) VALUES($1,$2,$3,$4,'automation',(SELECT id FROM ticket_kinds WHERE id=$5 AND company_id=$1))", company, text, cid, user, a.Kind)
		case "create_deal":
			cur := "USD"
			s.DB.Sys.QueryRow(ctx, "SELECT coalesce(nullif(settings->>'currency',''),'USD') FROM companies WHERE id=$1", company).Scan(&cur)
			return one("there is no such deal stage", "INSERT INTO deals(company_id,title,contact_id,stage_id,amount,owner_id,currency) SELECT $1,$2,$3,g.id,$4,$5,$7 FROM stages g JOIN pipelines p ON p.id=g.pipeline_id WHERE g.id=$6 OR $6=0 AND g.kind='open' ORDER BY p.position,p.id,g.position,g.id LIMIT 1", company, text, cid, a.Amount, user, a.StageID, cur)
		case "add_to_campaign":
			return one("", "INSERT INTO campaign_contacts(company_id,campaign_id,contact_id,name,phone) SELECT $1,c.id,k.id,k.name,k.phone_norm FROM campaigns c, contacts k WHERE c.id=$2 AND k.id=$3 AND k.phone_norm<>'' ON CONFLICT DO NOTHING", company, a.Campaign, contact)
		}
		return errors.New("unknown step")
	})
}
