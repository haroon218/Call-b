package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/haroon218/call-b/internal/safe"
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
	hops := 0
	if m, ok := data.(M); ok && m["_hops"] != nil {
		hops, _ = m["_hops"].(int)
		delete(m, "_hops")
	}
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
		s.touchEvent(company, event, b)
		if rewardEvents.MatchString(event) {
			s.touchRewards(ctx, company)
		}
		s.tellRaw(ctx, company, event, b)
		if event == "deal.won" {
			var d struct{ ID int64 }
			if json.Unmarshal(b, &d) == nil && d.ID != 0 {
				go func() { defer safe.Catch(); s.projectWon(context.WithoutCancel(ctx), company, d.ID) }()
			}
		}
		if event == "call.started" {
			go func() { defer safe.Catch(); s.crmCaller(context.WithoutCancel(ctx), company, b) }()
		}
		if event == "call.ended" {
			s.mailCall(ctx, company, b)
		}
		if event == "robo_call.ended" {
			var in struct{ ID int64 }
			if json.Unmarshal(b, &in) == nil {
				s.askCalled(ctx, company, in.ID)
			}
		}
		if !slices.Contains(loud, event) {
			s.automate(ctx, company, event, b, hops)
		}
	}()
}

// tell puts an event into the queue of every webhook that wants it.
func (s *Server) tell(ctx context.Context, company int64, event string, data any) {
	if b, err := json.Marshal(data); err == nil {
		s.tellRaw(ctx, company, event, b)
	}
}

func (s *Server) tellRaw(ctx context.Context, company int64, event string, b []byte) {
	if _, err := s.DB.Sys.Exec(ctx, "INSERT INTO webhook_deliveries(company_id,webhook_id,url,event,payload) SELECT company_id,id,url,$2::text,$3::jsonb FROM webhooks WHERE company_id=$1 AND enabled AND $2::text=ANY(events) AND (client_id IS NULL OR client_id::text=$3::jsonb->>'client_id')", company, event, b); err != nil {
		slog.Error("webhook", "err", err)
	}
	s.wakeWorker()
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
	go s.loop(ctx, 15*time.Second, nil, s.accessTick)
	go s.loop(ctx, 20*time.Second, nil, s.noticeTick)
	go s.loop(ctx, time.Hour, nil, s.portalTick)
	go s.loop(ctx, time.Minute, nil, s.stuckDeals)
	go s.loop(ctx, 4*time.Second, s.leadWake, s.leadTick)
	go s.loop(ctx, 5*time.Second, s.ticketWake, s.ticketTick)
	go s.loop(ctx, 3*time.Second, s.boxWake, s.boxTick)
	go s.loop(ctx, 3*time.Second, nil, s.ownTick)
	go s.loop(ctx, 4*time.Second, s.textWake, s.textTick)
	go s.loop(ctx, 20*time.Second, nil, s.meetingTick)
	go s.loop(ctx, 15*time.Second, s.videoWake, s.videoTick)
	go s.loop(ctx, 20*time.Second, nil, s.planTick)
	go s.loop(ctx, 10*time.Second, nil, s.hourTick)
	go s.loop(ctx, 5*time.Minute, nil, s.clockOver)
	go s.loop(ctx, time.Minute, nil, s.commTick)
	go s.loop(ctx, time.Minute, nil, s.rateTick)
	go s.loop(ctx, 5*time.Second, nil, s.alertTick)
	go s.loop(ctx, time.Minute, s.calWake, s.calendarTick)
	go s.loop(ctx, 2*time.Second, nil, s.broadcastTick)
	go s.loop(ctx, 2*time.Second, s.smsWake, s.smsTick)
	go s.loop(ctx, 2*time.Second, s.pushWake, s.browserTick)
	go s.loop(ctx, 2*time.Second, nil, s.outreachTick)
	go s.loop(ctx, 5*time.Minute, nil, s.domainTick)
	go s.loop(ctx, 5*time.Minute, nil, s.trunkTick)
	go s.loop(ctx, time.Minute, nil, s.confirmTick)
	go s.loop(ctx, 20*time.Second, nil, s.cartTick)
	go s.loop(ctx, 15*time.Second, nil, s.webTick)
	go s.loop(ctx, 2*time.Second, nil, s.tgPull)
	go s.loop(ctx, 10*time.Minute, nil, s.tgWatch)
	go s.loop(ctx, 10*time.Minute, nil, s.botWatch)
	go s.loop(ctx, 30*time.Second, nil, s.webCallTick)
	go s.loop(ctx, time.Minute, nil, s.lookTick)
	go s.loop(ctx, 15*time.Second, nil, s.itemTick)
	go s.loop(ctx, time.Minute, nil, s.couponTick)
	go s.loop(ctx, 5*time.Second, s.touch.wake, s.pointsTick)
	go s.loop(ctx, time.Minute, nil, s.mktTick)
	go s.loop(ctx, 30*time.Second, nil, s.pageTestTick)
	go s.loop(ctx, 20*time.Second, nil, s.surveyTick)
	go s.loop(ctx, 20*time.Second, nil, s.evTick)
	go s.loop(ctx, 20*time.Second, nil, s.quoteTick)
	go s.loop(ctx, 20*time.Second, nil, s.paperTick)
	go s.loop(ctx, 20*time.Second, nil, s.customerBillTick)
	go s.loop(ctx, 15*time.Second, nil, s.blogTick)
	go s.loop(ctx, 10*time.Second, s.blogWake, s.blogBringTick)
	go s.loop(ctx, 20*time.Second, s.seoWake, s.seoTick)
	go s.loop(ctx, 15*time.Second, nil, s.tellTick)
	go s.loop(ctx, 20*time.Second, s.checkWake, s.checkTick)
	go s.loop(ctx, 15*time.Second, s.rewardWake, s.rewardsTick)
	go s.loop(ctx, 5*time.Minute, nil, s.mentionTick)
	go s.loop(ctx, 3*time.Second, nil, s.voicemailTick)
	go s.loop(ctx, time.Hour, nil, s.fileTick)
	go s.loop(ctx, time.Minute, nil, s.talkTick)
	go s.loop(ctx, 20*time.Minute, nil, s.binTick)
	go s.loop(ctx, time.Minute, nil, s.ticketTimeTick)
	go s.loop(ctx, 5*time.Second, nil, s.backTick)
	go s.loop(ctx, 10*time.Second, nil, s.riskTick)
	go s.loop(ctx, 30*time.Second, nil, s.remindTick)
	go s.loop(ctx, 2*time.Second, nil, s.sequenceTick)
	go s.loop(ctx, time.Minute, nil, s.groupTick)
	go s.loop(ctx, time.Second, nil, s.aiTick)
	go s.loop(ctx, 10*time.Second, s.kbWake, s.kbTick)
	go s.loop(ctx, 5*time.Second, nil, s.postTick)
	go s.loop(ctx, 10*time.Second, s.shopWake, s.shopTick)
	go s.loop(ctx, 10*time.Second, nil, s.storeTick)
	go s.loop(ctx, 5*time.Second, s.orderWake, s.pushTick)
	go s.loop(ctx, 10*time.Second, nil, s.chatOrderTick)
	go s.loop(ctx, 10*time.Second, nil, s.payTick)
	go s.loop(ctx, 15*time.Second, s.parcelWake, s.parcelTick)
	go s.loop(ctx, 10*time.Second, s.caseWake, s.caseTick)
	go s.loop(ctx, 30*time.Second, nil, s.returnTick)
	go s.loop(ctx, time.Minute, nil, s.waCallTick)
	go s.loop(ctx, time.Hour, nil, s.socialTick)
	go s.loop(ctx, time.Hour, nil, s.adsTick)
	go s.loop(ctx, 5*time.Second, nil, s.audienceTick)
	go s.loop(ctx, 20*time.Second, nil, s.resultTick)
	go s.loop(ctx, 15*time.Second, nil, s.netSalesTick)
	go s.loop(ctx, time.Minute, nil, s.signTick)
	go s.loop(ctx, 20*time.Second, nil, s.reviewTick)
	go s.loop(ctx, 20*time.Second, nil, s.repMailTick)
	go s.loop(ctx, time.Minute, nil, s.dataAskTick)
	go s.loop(ctx, time.Minute, s.drillWake, s.drillTick)
	go s.loop(ctx, time.Minute, s.journeyWake, s.journeyTick)
	go s.loop(ctx, time.Minute, s.visitWake, s.visitTick)
	go s.loop(ctx, time.Minute, s.projWake, s.projectTick)
	go s.loop(ctx, 5*time.Minute, s.callerWake, s.callerTick)
	go s.loop(ctx, time.Minute, s.billWake, s.billTick)
	go s.loop(ctx, 20*time.Second, nil, s.newsTick)
	go s.loop(ctx, 2*time.Second, s.crmWake, s.crmTick)
	s.DB.Sys.Exec(ctx, "UPDATE automation_runs SET status='ready' WHERE status='running'") // what the last stop interrupted
	go s.loop(ctx, 2*time.Second, s.autoWake, s.autoTick)
	go s.loop(ctx, time.Second, nil, s.feedTick)
	go s.loop(ctx, 15*time.Second, nil, s.clockTick)
	go s.loop(ctx, time.Minute, nil, s.privacyTick)
	go s.loop(ctx, time.Minute, nil, s.importTick)
	go s.loop(ctx, 20*time.Second, s.copyWake, s.copyTick)
	go s.loop(ctx, time.Hour, nil, s.keepSweep)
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
	s.siteSweep(ctx)
	s.sweepRecordings(ctx)
	s.sweepVideo(ctx)
	for _, q := range []string{
		"DELETE FROM sessions WHERE expires_at<now()-interval '1 day'",
		"DELETE FROM shop_states WHERE at<now()-interval '1 day'",
		"DELETE FROM store_skips WHERE at<now()-interval '60 days'",
		"DELETE FROM signin_states WHERE at<now()-interval '1 day'",
		"DELETE FROM user_devices WHERE last_at<now()-interval '400 days'",
		"DELETE FROM webhook_deliveries WHERE created_at<now()-interval '30 days'",
		"DELETE FROM emails WHERE created_at<now()-interval '180 days'",
		"DELETE FROM password_links WHERE expires_at<now()-interval '1 day'",
		"DELETE FROM help_finds WHERE day<current_date-400",
		"DELETE FROM call_events WHERE at<now()-interval '180 days'",
		"DELETE FROM queue_log WHERE at<now()-interval '180 days'",
		"DELETE FROM crm_log WHERE at<now()-interval '45 days'",
		"DELETE FROM api_replies WHERE created_at<now()-interval '2 days'",
		"DELETE FROM chat_drafts WHERE updated_at<now()-interval '60 days'",
		"DELETE FROM automation_runs WHERE ended_at<now()-interval '60 days'",
		"DELETE FROM automation_seen WHERE mark<>'' AND at<now()-interval '400 days'",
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
			go func() { defer safe.Catch(); defer func() { <-sem }(); s.send(ctx, d) }()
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
	Hours    int      `json:"hours"`
	Amount   float64  `json:"amount"`
	Points   int      `json:"points"`
	Sequence int64    `json:"sequence_id"`
	Kind     int64    `json:"kind_id"` // category of a ticket
	To       string   `json:"to"`      // an email goes to: contact, person or address
	Address  string   `json:"address"`
	Subject  string   `json:"subject"`
	Outreach int64    `json:"outreach_id"`
	Coupon   int64    `json:"coupon_id"`
	Room     int64    `json:"room_id,omitempty"` // of the team chat
	URL      string   `json:"url,omitempty"`     // of a notification, of a button, or the address that a web request goes to
	Image    string   `json:"image,omitempty"`
	Paper    int64    `json:"paper_id,omitempty"` // template of a document
	Way      string   `json:"way,omitempty"`      // how it goes out
	Fax      int64    `json:"fax_line_id,omitempty"`
	Days     int      `json:"days,omitempty"` // from today
}

// flatten gives nested values a name with dots: customer.address.city.
func flatten(prefix string, v any, vars map[string]string, deep int) {
	m, ok := v.(map[string]any)
	if !ok || deep > 5 || len(vars) > 400 {
		return
	}
	for k, x := range m {
		if _, more := x.(map[string]any); more {
			flatten(prefix+k+".", x, vars, deep+1)
		} else if l, isL := x.([]any); isL && len(l) > 0 {
			if f, ok := l[0].(map[string]any); ok { // the first one of a list
				flatten(prefix+k+".0.", f, vars, deep+1)
			}
		} else if prefix != "" {
			vars[prefix+k] = plain(x)
		}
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
	flatten("", m, vars, 0)
	contact, _ := strconv.ParseInt(vars["contact_id"], 10, 64)
	if contact == 0 && vars["direction"]+vars["from"] != "" { // call events
		s.DB.Sys.QueryRow(ctx, "SELECT coalesce(contact_id,0) FROM calls WHERE id=$1::text::bigint AND company_id=$2", vars["id"], company).Scan(&contact)
	}
	if contact == 0 && vars["phone"] != "" {
		s.DB.Sys.QueryRow(ctx, "SELECT id FROM contacts WHERE id=find_contact($1,$2)", company, NormPhone(vars["phone"], s.countryOf(ctx, company))).Scan(&contact)
	}
	var name, phone, email, city, org, stage, source, own string
	var tags []string
	var score int
	if s.DB.Sys.QueryRow(ctx, "SELECT k.name,k.phone_norm,k.email,k.city,k.organization,k.status,k.source,k.tags,k.score,c.name FROM contacts k JOIN companies c ON c.id=k.company_id WHERE k.id=$1 AND k.company_id=$2", contact, company).Scan(&name, &phone, &email, &city, &org, &stage, &source, &tags, &score, &own) == nil {
		for k, v := range map[string]string{"name": name, "first_name": firstName(name), "company": own, "phone": phone, "email": email, "city": city, "organization": org, "stage": stage, "source": source, "tags": strings.Join(tags, ","), "score": strconv.Itoa(score)} {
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
	if a.Coupon != 0 {
		var err error
		if vars, err = s.fillCoupon(ctx, company, a.Coupon, contact, "automation", vars, append([]string{a.Text, a.Subject}, a.Vars...)...); err != nil {
			return err
		}
	}
	vars = s.fillSurveys(ctx, company, contact, "automation", vars, append([]string{a.Text, a.Subject}, a.Vars...)...)
	vars = s.fillRewards(ctx, company, contact, vars, append([]string{a.Text, a.Subject}, a.Vars...)...)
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
	case "give_points":
		if contact == 0 {
			return errNoContact
		}
		u, err := s.rewardsOf(ctx, "r.company_id=$1", company)
		if err != nil || !u.On {
			return errors.New("the program for rewards is off")
		}
		if a.Points == 0 {
			return errors.New("say how many points")
		}
		if _, err = s.rewardJoin(ctx, u, contact, "automation"); err != nil {
			return err
		}
		return s.rewardGive(ctx, u, contact, a.Points, "automation", first(text, "Thank you"), "")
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
	case "team_chat":
		return s.talkSay(ctx, company, a.Room, contact, text)
	case "send_document":
		if contact == 0 {
			return errNoContact
		}
		var deal *int64
		if n := atoi(vars["deal_id"]); n != 0 && s.DB.Sys.QueryRow(ctx, "SELECT id FROM deals WHERE id=$1 AND company_id=$2", n, company).Scan(&deal) != nil {
			deal = nil
		}
		_, problems, err := s.paperFrom(ctx, company, a.Paper, contact, deal, nil, text, nil, a.Way, 0, "")
		if err == nil && len(problems) > 0 {
			err = errors.New(strings.Join(problems, " "))
		}
		return err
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
	case "send_push":
		if contact == 0 {
			return errNoContact
		}
		source := "automation"
		if vars["_series"] != "" {
			source = "series"
		}
		_, err := s.sendPush(ctx, outPush{Company: company, Contact: contact, Source: source, Title: cutRunes(flow.Fill(a.Subject, vars), 120), Text: cutRunes(text, 500), URL: strings.TrimSpace(flow.Fill(a.URL, vars)), Image: a.Image})
		return err
	case "send_video":
		return s.videoStep(ctx, company, contact, a, text, vars)
	case "start_project":
		return s.projectStepRun(ctx, company, contact, a, text)
	case "plan_visit":
		return s.visitStepRun(ctx, company, contact, a, text)
	case "send_fax":
		return s.faxStep(ctx, company, contact, a, text, vars)
	case "send_telegram":
		if contact == 0 {
			return errNoContact
		}
		u := strings.TrimSpace(flow.Fill(a.URL, vars))
		if u != "" && !httpAddr.MatchString(u) {
			u = ""
		}
		return s.appTo(ctx, company, contact, appOffer{Text: text, Image: a.Image, Label: cutRunes(flow.Fill(a.Subject, vars), 60), URL: u})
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
		if _, err := tx.Exec(ctx, "SELECT set_config('app.hops',$1,true)", strconv.Itoa(hopsOf(ctx))); err != nil {
			return err
		}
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
