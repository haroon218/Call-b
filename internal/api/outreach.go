package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/mail"
	"github.com/haroon218/call-b/internal/pbx"
	"github.com/jackc/pgx/v5"
)

// Outreach: messages to many customers by email, SMS or robo call. A campaign goes to a group once or again and again, a reminder
// follows a date of each customer, and one on demand waits for the API, an automation or a message series.

// block is one part of an email.
type block struct {
	Type     string     `json:"type"`
	Text     string     `json:"text,omitempty"`
	URL      string     `json:"url,omitempty"`
	Link     string     `json:"link,omitempty"`  // where a picture leads
	Align    string     `json:"align,omitempty"` // center
	Tint     bool       `json:"tint,omitempty"`  // in a box
	From     string     `json:"from,omitempty"`  // which products
	IDs      []int64    `json:"ids,omitempty"`
	Count    int        `json:"count,omitempty"`
	Wide     int        `json:"wide,omitempty"` // products next to each other
	Category string     `json:"category,omitempty"`
	Cols     []blockCol `json:"cols,omitempty"`
	Group    int64      `json:"group,omitempty"`  // only for this customer group
	Unless   bool       `json:"unless,omitempty"` // or for everybody else
	Survey   int64      `json:"survey,omitempty"`
	Event    int64      `json:"event,omitempty"`
}

type blockCol struct {
	Image string `json:"image,omitempty"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
	Word  string `json:"word,omitempty"` // on the button
	URL   string `json:"url,omitempty"`
}

type mailStyle struct {
	Accent string `json:"accent,omitempty"`
	Back   string `json:"back,omitempty"`
	Logo   string `json:"logo,omitempty"` // center, none
	Font   string `json:"font,omitempty"` // serif
}

type outContent struct {
	pbx.RoboScript
	Subject  string  `json:"subject,omitempty"`
	SubjectB string  `json:"subject_b,omitempty"`
	Preview  string  `json:"preview,omitempty"`
	Blocks   []block `json:"blocks,omitempty"`
	TextB    string  `json:"text_b,omitempty"`
	Service  int64   `json:"service_id,omitempty"`

	Style        mailStyle `json:"style,omitzero"`
	SubjectAgain string    `json:"subject_again,omitempty"`

	URL   string `json:"url,omitempty"` // a notification leads there
	Image string `json:"image,omitempty"`
	Stay  bool   `json:"stay,omitempty"`  // until somebody closes it
	Hours int    `json:"hours,omitempty"` // so long it is worth showing
	Site  int64  `json:"site_id,omitempty"`

	Bot    int64  `json:"bot_id,omitempty"` // 0: every Telegram bot
	Button string `json:"button,omitempty"`

	Rich *rcsRich `json:"rich,omitempty"` // an SMS for phones with RCS
}

const outStats = `(SELECT json_build_object('total',count(*),'pending',count(*) FILTER (WHERE status IN ('pending','working')),'sent',count(sent_at) FILTER (WHERE status NOT IN ('pending','failed','skipped')),'delivered',count(*) FILTER (WHERE status IN ('delivered','answered')),'opened',count(opened_at),'clicked',count(clicked_at),'replied',count(replied_at),
	'stopped',count(stopped_at),'failed',count(*) FILTER (WHERE status='failed'),'skipped',count(*) FILTER (WHERE status='skipped'),'returned',count(returned_at),'spam',count(spam_at),'no_answer',count(*) FILTER (WHERE status='no_answer'),'yes',count(*) FILTER (WHERE choice='yes'),'no',count(*) FILTER (WHERE choice='no'),'agent',count(*) FILTER (WHERE choice='agent'),'machine',count(*) FILTER (WHERE choice='machine')) FROM outreach_people x WHERE x.outreach_id=t.id AND x.turn NOT LIKE 'test%') AS stats`

var dateAbout = []string{"meeting", "booking", "payment", "quote", "deal", "joined"}
var ownDate = regexp.MustCompile(`^field:[a-z0-9_]{1,60}$`)

func outreachResources() {
	define(&Resource{Name: "outreach", Module: smsMod, Label: "Campaigns", One: "campaign", Table: "outreach", View: "outreach.view", Edit: "outreach.edit", Where: "t.kind<>'step'", Search: []string{"name"}, Order: "t.id DESC", Empty: "Reach many customers at once.",
		Extra: outStats + ",(SELECT json_build_object('id',y.id,'status',y.status) FROM outreach y WHERE y.again_of=t.id ORDER BY y.id LIMIT 1) AS again,(SELECT json_build_object('id',c.id,'state',c.state,'answer',c.answer,'at',coalesce(c.at,c.asked_at),'by',(SELECT name FROM users u WHERE u.id=coalesce(c.by_id,c.asked_by))) FROM mkt_checks c WHERE c.kind='campaign' AND c.ref=t.id ORDER BY c.id DESC LIMIT 1) AS approval,(SELECT p.plan_id FROM mkt_parts p WHERE p.kind='campaign' AND p.ref=t.id::text) AS plan_id,(SELECT p.name FROM mkt_parts y JOIN mkt_plans p ON p.id=y.plan_id WHERE y.kind='campaign' AND y.ref=t.id::text) AS plan_name,(SELECT count(*) FROM mkt_held h WHERE h.kind='campaign' AND h.ref=t.id) AS held,t.started_at,t.finished_at,t.test_until,t.winner,t.why",
		Fields: []Field{f("name", "Name", "text").R().L(), f("channel", "By", "enum").E("email", "sms", "push", "telegram", "call").R().O().L(), f("kind", "Kind", "enum").E("campaign", "reminder", "demand").D("campaign").O().L(), f("status", "Status", "enum").E("draft", "scheduled", "running", "paused", "finished").RO().L(),
			f("segment_id", "Customer group", "ref").To("segments").L(), f("everyone", "All contacts", "bool").D(false), f("content", "Content", "json").D(map[string]any{}), f("send_at", "Starts", "ts").L(), f("repeat", "Again every", "enum").E("", "day", "week", "month").D(""),
			f("from_hour", "From", "int").D(9).B(0, 23), f("to_hour", "Until", "int").D(20).B(0, 24), f("weekdays", "Days", "ints").D([]int{1, 2, 3, 4, 5, 6, 7}), f("quiet_days", "Leave out people who got one in the last days", "int").D(0).B(0, 90), f("per_hour", "At most in an hour", "int").D(0).B(0, 100000),
			f("topic_id", "Topic", "ref").To("topics").H("People who do not want this topic are left out."), f("coupon_id", "Coupon", "ref").To("coupons").H("Write {{coupon}} where the code belongs."), f("best_hour", "Each person in their best hour", "bool").D(false), f("again_days", "Once more after days", "int").D(0).B(0, 30), f("again_of", "Once more for", "ref").To("outreach").RO(), f("past_limit", "Also to people who reached the limit or never open", "bool").D(false), f("hold_share", "Leave out, to compare (%)", "int").D(0).B(0, 50), f("test_share", "Test with (%)", "int").D(0).B(0, 100), f("test_hours", "Decide after hours", "int").D(4).B(1, 72), f("about", "Date", "text"), f("offset_n", "Distance", "int").D(1).B(0, 1000), f("offset_unit", "Unit", "enum").E("minutes", "hours", "days").D("days"), f("offset_side", "Side", "enum").E("before", "after").D("before"), f("at_hour", "At", "int").D(10).B(0, 23), f("yearly", "Every year", "bool").D(false), f("created_at", "Created", "ts").RO().L()},
		Before: outreachBefore, After: func(h *hook) error { return h.stillFine("campaign", "outreach", "'scheduled','running'") }})
	mailResources()
	define(&Resource{Name: "outreach_people", Module: smsMod, Label: "People", One: "person", Table: "outreach_people", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, NoDelete: true, Search: []string{"name", "address"}, Order: "t.id DESC", Where: "t.turn NOT LIKE 'test%'", Empty: "Nobody is in this campaign yet.",
		Extra: "t.tries,t.next_at,t.turn",
		Fields: []Field{f("outreach_id", "Campaign", "ref").To("outreach").RO(), f("name", "Name", "text").RO().L(), f("contact_id", "Contact", "ref").To("contacts").RO(), f("address", "Address", "text").RO().L(), f("status", "Status", "enum").E("pending", "working", "sent", "delivered", "answered", "no_answer", "failed", "skipped").RO().L(), f("choice", "Choice", "enum").E("", "yes", "no", "agent", "sms", "stop", "machine").RO().L(), f("pressed", "Key", "text").RO().L(),
			f("sent_at", "Sent", "ts").RO().L(), f("opened_at", "Opened", "ts").RO().L(), f("clicked_at", "Clicked", "ts").RO().L(), f("replied_at", "Answered", "ts").RO().L(), f("stopped_at", "Wants no more", "ts").RO(), f("returned_at", "Came back", "ts").RO(), f("spam_at", "Marked as spam", "ts").RO(), f("call_id", "Call", "int").RO(), f("error", "Problem", "text").RO().L()}})
	define(&Resource{Name: "outreach_links", Module: smsMod, Label: "Links", One: "link", Table: "outreach_links", View: "outreach.view", Edit: "outreach.edit", NoCreate: true, NoDelete: true, Order: "t.people DESC,t.n", Empty: "No link was used.",
		Fields: []Field{f("outreach_id", "Campaign", "ref").To("outreach").RO(), f("url", "Address", "text").RO().L(), f("place", "Part", "text").RO(), f("clicks", "Clicks", "int").RO().L(), f("people", "People", "int").RO().L()}})
}

func outreachBefore(h *hook) error {
	ctx := h.R.Context()
	channel, kind, status := h.str("channel"), h.str("kind"), "draft"
	if !h.New {
		if err := h.Tx.QueryRow(ctx, "SELECT channel,kind,status FROM outreach WHERE id=$1", h.Row).Scan(&channel, &kind, &status); err != nil {
			return err
		}
	} else {
		h.Vals["created_by"] = h.ID.User
	}
	if status == "running" && kind == "campaign" && (h.Vals["segment_id"] != nil || h.Vals["send_at"] != nil) {
		return conflict("Pause the campaign first.")
	}
	if v, ok := h.Vals["content"].(string); ok {
		var c outContent
		if err := json.Unmarshal([]byte(v), &c); err != nil {
			return badField("content", "The content is not valid.")
		}
		if err := c.sane(channel); err != nil {
			return err
		}
		for q, id := range map[string]int64{"SELECT true FROM queues WHERE id=$1": c.Queue, "SELECT true FROM flows WHERE id=$1": c.Flow, "SELECT true FROM audio_files WHERE id=$1": c.Audio, "SELECT true FROM sms_services WHERE id=$1": c.Service, "SELECT true FROM sites WHERE id=$1": c.Site} {
			var ok bool
			if id != 0 && h.Tx.QueryRow(ctx, q, id).Scan(&ok) != nil {
				return badField("content", "Something that this campaign uses was deleted. Choose it again.")
			}
		}
	}
	if v, ok := h.Vals["about"].(string); ok && kind == "reminder" && !slices.Contains(dateAbout, v) && !ownDate.MatchString(v) {
		return badField("about", "Choose the date that this reminder follows.")
	}
	return nil
}

// sane refuses what could never work. A draft may still be incomplete.
func (c *outContent) sane(channel string) error {
	if len(c.Blocks) > 60 || utf8.RuneCountInString(c.Text) > 5000 || len(c.Subject) > 500 || len(c.SubjectB) > 500 {
		return badField("content", "This is too long.")
	}
	if channel == "sms" {
		if err := c.Rich.check(c.Text); err != nil {
			return err
		}
	}
	if channel == "push" {
		if utf8.RuneCountInString(c.Subject) > 120 || utf8.RuneCountInString(c.SubjectB) > 120 || utf8.RuneCountInString(c.Text) > 500 || utf8.RuneCountInString(c.TextB) > 500 {
			return badField("content", "Write a title of at most 120 characters and a text of at most 500.")
		}
		if u := strings.TrimSpace(c.URL); u != "" && !okLink.MatchString(u) || c.Image != "" && !strings.HasPrefix(c.Image, "/m/") && !httpAddr.MatchString(c.Image) {
			return badField("content", "Addresses start with https://")
		}
		if c.Hours < 0 || c.Hours > 24*28 {
			return badField("content", "Choose at most 28 days.")
		}
	}
	if channel == "telegram" {
		if most := map[bool]int{true: 1000, false: 4000}[c.Image != ""]; utf8.RuneCountInString(c.Text) > most || utf8.RuneCountInString(c.TextB) > most {
			return badField("content", fmt.Sprintf("Write at most %d characters%s.", most, map[bool]string{true: " below a picture"}[c.Image != ""]))
		}
		if u := strings.TrimSpace(c.URL); u != "" && !okLink.MatchString(u) || c.Image != "" && !strings.HasPrefix(c.Image, "/m/") && !httpAddr.MatchString(c.Image) {
			return badField("content", "Addresses start with https://")
		}
		if utf8.RuneCountInString(c.Button) > 60 {
			return badField("content", "Write at most 60 characters on the button.")
		}
	}
	if err := saneMail(c); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, k := range c.Keys {
		if len(k.Key) != 1 || !strings.Contains("0123456789*#", k.Key) || seen[k.Key] {
			return badField("content", "Each key can do one thing.")
		}
		if !slices.Contains(pbx.RoboActions, k.Action) {
			return badField("content", "Choose what each key does.")
		}
		seen[k.Key] = true
	}
	return nil
}

var boldText = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)

var okLink = regexp.MustCompile(`^(https?://[^\s<>"]+|\{\{\s*[a-z_0-9]+\s*\}\})$`)

// ready says what is missing before a campaign may start.
func (s *Server) outReady(ctx context.Context, o *outreach) error {
	c := &o.C
	if needs := couponWord.MatchString(o.words()); needs && o.Coupon == nil {
		return badField("coupon_id", "Choose the coupon for {{coupon}}.")
	} else if o.Coupon != nil && (!needs || o.Channel == "call") {
		return badField("coupon_id", map[bool]string{true: "Calls cannot tell a code.", false: "Write {{coupon}} where the code belongs, or take the coupon away."}[o.Channel == "call"])
	}
	switch o.Channel {
	case "email":
		if strings.TrimSpace(c.Subject) == "" {
			return badField("subject", "Write a subject.")
		}
		if err := s.mailReady(ctx, o); err != nil {
			return err
		}
		if o.Share > 0 && strings.TrimSpace(c.SubjectB) == "" {
			return badField("subject_b", "Write the second subject, or switch the test off.")
		}
		if _, _, err := s.mailFrom(ctx, o.Company, false); err != nil {
			return conflict("No mail server is set up yet. An administrator does that under Settings.")
		}
	case "telegram":
		if err := s.appReady(ctx, o); err != nil {
			return err
		}
	case "push":
		if strings.TrimSpace(c.Subject) == "" {
			return badField("subject", "Write a title.")
		}
		if o.Share > 0 && strings.TrimSpace(c.SubjectB) == "" && strings.TrimSpace(c.TextB) == "" {
			return badField("subject_b", "Write the second title or text, or switch the test off.")
		}
		var site bool
		if err := s.DB.Sys.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM sites WHERE company_id=$1 AND enabled)", o.Company).Scan(&site); err != nil {
			return err
		} else if !site {
			return conflict("Add your website first. Visitors allow notifications there.")
		}
	case "sms":
		if strings.TrimSpace(c.Text) == "" {
			return badField("text", "Write the text.")
		}
		if o.Share > 0 && strings.TrimSpace(c.TextB) == "" {
			return badField("text_b", "Write the second text, or switch the test off.")
		}
		if _, err := s.smsFrom(ctx, o.Company, c.Service); err != nil && s.rcsFor(ctx, o.Company, !c.Rich.empty()) == 0 {
			return conflict("No SMS service is set up yet. Connect one under SMS services.")
		}
	case "call":
		if c.Flow == 0 && c.Audio == 0 && strings.TrimSpace(c.Text) == "" {
			return badField("text", "Write what the call says, or choose a recording.")
		}
		for _, k := range c.Keys {
			if k.Action == "agent" && c.Queue == 0 {
				return badField("queue_id", "Choose the queue for people who want to talk to somebody.")
			}
			if k.Action == "sms" && strings.TrimSpace(k.Text) == "" {
				return badField("keys", "Write the text that key "+k.Key+" sends.")
			}
		}
		if o.From >= o.To {
			return badField("from_hour", "Robo calls need calling hours, for example from 9 to 20.")
		}
	}
	return nil
}

type outreach struct {
	ID, Company           int64
	Name, Channel, Kind   string
	Status                string
	Segment               *int64
	Everyone              bool
	C                     outContent
	SendAt                *time.Time
	Repeat                string
	From, To              int
	Days                  []int32
	Quiet, PerHour, Share int
	Hours                 int
	Until                 *time.Time
	Winner, About         string
	N                     int
	Unit, Side            string
	AtHour                int
	Yearly                bool
	Started               *time.Time
	Zone, CompanyName     string
	Past                  bool // in spite of the limits
	Topic                 *int64
	Coupon                *int64
	Best                  bool   // each person in their best hour
	Again                 *int64 // people who did not open that one
	Hold                  int    // so many percent get nothing, to compare
}

func (s *Server) outreachBy(ctx context.Context, where string, args ...any) ([]*outreach, error) {
	rows, err := s.DB.Sys.Query(ctx, `SELECT o.id,o.company_id,o.name,o.channel,o.kind,o.status,o.segment_id,o.everyone,o.content,o.send_at,o.repeat,o.from_hour,o.to_hour,o.weekdays,o.quiet_days,o.per_hour,o.test_share,o.test_hours,o.test_until,o.winner,o.about,o.offset_n,o.offset_unit,o.offset_side,o.at_hour,o.yearly,o.started_at,c.timezone,c.name,o.past_limit,o.topic_id,o.coupon_id,o.best_hour,o.again_of,o.hold_share
		FROM outreach o JOIN companies c ON c.id=o.company_id AND c.status<>'suspended' AND 'outreach'=ANY(c.modules) WHERE `+where+" ORDER BY o.id", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*outreach, error) {
		o := &outreach{}
		var b []byte
		err := r.Scan(&o.ID, &o.Company, &o.Name, &o.Channel, &o.Kind, &o.Status, &o.Segment, &o.Everyone, &b, &o.SendAt, &o.Repeat, &o.From, &o.To, &o.Days, &o.Quiet, &o.PerHour, &o.Share, &o.Hours, &o.Until, &o.Winner, &o.About, &o.N, &o.Unit, &o.Side, &o.AtHour, &o.Yearly, &o.Started, &o.Zone, &o.CompanyName, &o.Past, &o.Topic, &o.Coupon, &o.Best, &o.Again, &o.Hold)
		json.Unmarshal(b, &o.C)
		return o, err
	})
}

// addressOf is where the channel reaches a contact, and which contacts it may reach.
func addressOf(channel string) (col, may string) {
	switch channel {
	case "email":
		return "lower(trim(k.email))", "k.email LIKE '%_@_%' AND k.email_off_at IS NULL AND NOT EXISTS (SELECT 1 FROM mail_blocked b WHERE b.company_id=k.company_id AND b.address=lower(trim(k.email)) AND b.why<>'')"
	case "sms":
		return "k.phone_norm", "length(k.phone_norm) BETWEEN 7 AND 15 AND k.sms_off_at IS NULL"
	}
	return "k.phone_norm", "length(k.phone_norm) BETWEEN 7 AND 15 AND NOT EXISTS (SELECT 1 FROM dnc d WHERE d.company_id=k.company_id AND d.phone=k.phone_norm)"
}

// quiet leaves out people who got something by the same channel lately.
func (o *outreach) quiet() string {
	if o.Quiet == 0 {
		return ""
	}
	return fmt.Sprintf(" AND NOT EXISTS (SELECT 1 FROM outreach_people y JOIN outreach z ON z.id=y.outreach_id AND z.channel='%s' WHERE y.contact_id=k.id AND y.outreach_id<>%d AND y.sent_at>now()-interval '%d days')", o.Channel, o.ID, o.Quiet)
}

// calm leaves out people who got enough offers lately, and people who never open. Reminders and single messages are no offers.
func (o *outreach) calm() string {
	if o.Past || o.Kind != "campaign" {
		return ""
	}
	return " AND may_touch(k.company_id,k.id)" + map[bool]string{true: " AND NOT mail_asleep(k.company_id,k.id)"}[o.Channel == "email"]
}

// wanted leaves out people who made a break, chose against the topic, or never said yes where that is needed. A reminder only looks at its topic.
func (o *outreach) wanted() string {
	way, topic := o.Channel, "NULL"
	if o.Topic != nil {
		topic = itoa(*o.Topic)
	}
	if o.Kind != "campaign" {
		if o.Topic == nil {
			return ""
		}
		way = ""
	}
	return " AND wants(k,'" + way + "'," + topic + "::bigint)"
}

// who is the condition on contacts k for the people of a campaign.
func (o *outreach) who(ctx context.Context, tx pgx.Tx, from int) (string, []any, error) {
	if o.Again != nil {
		return "EXISTS (SELECT 1 FROM outreach_people y WHERE y.outreach_id=$" + strconv.Itoa(from) + "::bigint AND y.contact_id=k.id AND y.turn NOT LIKE 'test%' AND y.status IN ('sent','delivered') AND y.opened_at IS NULL AND y.clicked_at IS NULL)", []any{*o.Again}, nil
	}
	if o.Everyone {
		return "true", nil, nil
	}
	if o.Segment == nil {
		return "false", nil, nil
	}
	g, err := readSegment(ctx, tx, *o.Segment)
	if err != nil {
		return "", nil, err
	}
	return segmentWhere(g.Match, g.Rules, from)
}

func (s *Server) outFill(ctx context.Context, tx pgx.Tx, o *outreach, turn string) (int64, error) {
	if o.Channel == "push" {
		return s.pushFill(ctx, tx, o, turn)
	} else if o.Channel == "telegram" {
		return s.appFill(ctx, tx, o, turn)
	}
	where, args, err := o.who(ctx, tx, 5)
	if err != nil {
		return 0, err
	}
	col, may := addressOf(o.Channel)
	if o.Hold > 0 && o.Kind == "campaign" && o.Again == nil { // some get nothing, to compare
		w, args, err := o.who(ctx, tx, 4)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO mkt_held(company_id,kind,ref,contact_id) SELECT $1,'campaign',$2::bigint,id FROM (SELECT DISTINCT ON ("+col+") k.id FROM contacts k WHERE k.company_id=$1 AND "+may+" AND "+w+o.quiet()+o.calm()+o.wanted()+" ORDER BY "+col+",k.id) x WHERE in_share(id,'campaign'||$2::bigint,$3::int) ON CONFLICT DO NOTHING", append([]any{o.Company, o.ID, o.Hold}, args...)...); err != nil {
			return 0, err
		}
		where += " AND NOT EXISTS (SELECT 1 FROM mkt_held h WHERE h.kind='campaign' AND h.ref=" + itoa(o.ID) + " AND h.contact_id=k.id)"
	}
	t, err := tx.Exec(ctx, `INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,name,variant) SELECT $1,$2,id,$3,address,name,CASE WHEN $4::int=0 THEN '' WHEN n*100<=$4*total THEN CASE WHEN n%2=1 THEN 'a' ELSE 'b' END ELSE '' END
		FROM (SELECT x.*,row_number() OVER (ORDER BY md5(x.id::text||($2::bigint)::text)) AS n,count(*) OVER () AS total FROM (SELECT DISTINCT ON (`+col+`) k.id,k.name,`+col+` AS address FROM contacts k WHERE k.company_id=$1 AND `+may+" AND "+where+o.quiet()+o.calm()+o.wanted()+` ORDER BY `+col+`,k.id) x) z ON CONFLICT DO NOTHING`, append([]any{o.Company, o.ID, turn, o.Share}, args...)...)
	if err == nil && o.Share == 0 {
		err = o.hours(ctx, tx)
	}
	return t.RowsAffected(), err
}

// ── the work in the background ──

func (s *Server) outreachTick(ctx context.Context) {
	s.outAgain(ctx)
	list, err := s.outreachBy(ctx, "o.status='scheduled' AND o.send_at<=now()")
	if err != nil {
		slog.Error("outreach", "err", err)
		return
	}
	for _, o := range list {
		if err := s.outStart(ctx, o); err != nil {
			slog.Error("outreach start", "id", o.ID, "err", err)
			s.DB.Sys.Exec(ctx, "UPDATE outreach SET status='paused' WHERE id=$1", o.ID)
			s.Hub.ToPerm(o.Company, "outreach.edit", "notice", M{"text": "“" + o.Name + "” did not start: " + asText(err), "kind": "error"})
		}
	}
	if list, err = s.outreachBy(ctx, "o.channel IN ('email','sms','push','telegram') AND (o.status='running' AND EXISTS (SELECT 1 FROM outreach_people p WHERE p.outreach_id=o.id AND p.status='pending' AND p.next_at<=now()) OR EXISTS (SELECT 1 FROM outreach_people p WHERE p.outreach_id=o.id AND p.status='pending' AND p.turn LIKE 'test%'))"); err != nil {
		slog.Error("outreach", "err", err)
		return
	}
	for _, o := range list {
		s.outSend(ctx, o)
	}
	s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='failed',error='It took too long.' WHERE status='working' AND next_at<now()-interval '1 day'")
	// A test is over, or everyone got it.
	if list, err = s.outreachBy(ctx, "o.status='running' AND o.kind='campaign' AND NOT EXISTS (SELECT 1 FROM outreach_people p WHERE p.outreach_id=o.id AND p.status IN ('pending','working') AND (p.variant<>'' OR o.test_share=0 OR o.winner<>''))"); err != nil {
		slog.Error("outreach", "err", err)
		return
	}
	for _, o := range list {
		s.outNext(ctx, o)
	}
}

func (s *Server) outStart(ctx context.Context, o *outreach) error {
	if err := s.outReady(ctx, o); err != nil {
		return err
	}
	turn := ""
	if o.Repeat != "" {
		turn = time.Now().UTC().Format("2006-01-02 15:04")
	}
	err := s.DB.Tenant(ctx, o.Company, func(tx pgx.Tx) error {
		n, err := s.outFill(ctx, tx, o, turn)
		if err != nil {
			return err
		}
		if n == 0 && o.Repeat == "" && o.Kind == "campaign" {
			var any bool
			if tx.QueryRow(ctx, "SELECT exists(SELECT 1 FROM outreach_people WHERE outreach_id=$1 AND turn NOT LIKE 'test%')", o.ID).Scan(&any); !any {
				return errors.New("nobody in this group can be reached this way")
			}
		}
		_, err = tx.Exec(ctx, "UPDATE outreach SET status='running',started_at=coalesce(started_at,now()),finished_at=NULL,winner='',test_until=NULL WHERE id=$1", o.ID)
		return err
	})
	if err == nil {
		s.changed("outreach", o.Company)
	}
	return err
}

// outNext ends a campaign, plans its next round, or gives the winner of a test to the rest.
func (s *Server) outNext(ctx context.Context, o *outreach) {
	defer s.changed("outreach", o.Company)
	if o.Share > 0 && o.Winner == "" {
		if o.Until == nil {
			s.DB.Sys.Exec(ctx, "UPDATE outreach SET test_until=now()+make_interval(hours=>test_hours) WHERE id=$1", o.ID)
			return
		}
		if o.Until.After(time.Now()) {
			return
		}
		what := map[string]string{"email": "opened_at", "sms": "coalesce(clicked_at,replied_at)", "push": "clicked_at", "telegram": "coalesce(clicked_at,replied_at)"}[o.Channel]
		win := "a"
		s.DB.Sys.QueryRow(ctx, "SELECT variant FROM outreach_people WHERE outreach_id=$1 AND variant<>'' AND turn NOT LIKE 'test%' GROUP BY variant ORDER BY count("+what+")::float8/count(*) DESC,variant LIMIT 1", o.ID).Scan(&win)
		if err := s.DB.Tenant(ctx, o.Company, func(tx pgx.Tx) error {
			if err := o.hours(ctx, tx); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "UPDATE outreach SET winner=$2 WHERE id=$1", o.ID, win)
			return err
		}); err != nil {
			slog.Error("outreach", "id", o.ID, "err", err)
		}
		return
	}
	if o.Repeat != "" {
		loc, err := time.LoadLocation(o.Zone)
		if err != nil {
			loc = time.UTC
		}
		at := time.Now()
		if o.SendAt != nil {
			at = *o.SendAt
		}
		for at = at.In(loc); !at.After(time.Now()); {
			switch o.Repeat {
			case "day":
				at = at.AddDate(0, 0, 1)
			case "week":
				at = at.AddDate(0, 0, 7)
			default:
				at = at.AddDate(0, 1, 0)
			}
		}
		s.DB.Sys.Exec(ctx, "UPDATE outreach SET status='scheduled',send_at=$2 WHERE id=$1 AND status='running'", o.ID, at)
		return
	}
	s.DB.Sys.Exec(ctx, "UPDATE outreach SET status='finished',finished_at=now() WHERE id=$1 AND status='running'", o.ID)
}

type outPerson struct {
	ID                                    int64
	Contact                               *int64
	Turn, Address, Name, Variant, Code    string
	Vars                                  map[string]string
	Email, Phone, City, Organization, Tel string
	Custom                                map[string]any
	Off, Enough                           bool
}

func (o *outreach) open(now time.Time) bool {
	h := func(n int) string { return fmt.Sprintf("%02d:00", n) }
	return o.From == o.To || pbx.InWindow(now, o.Zone, h(o.From), h(o.To), o.Days)
}

func (s *Server) outSend(ctx context.Context, o *outreach) {
	real, room := "true", 40
	if o.Status != "running" || !o.open(time.Now()) {
		real = "false"
	} else if o.PerHour > 0 {
		var used int // from the moment somebody is taken, not when the message has left: next_at is that moment
		s.DB.Sys.QueryRow(ctx, "SELECT count(*) FROM outreach_people WHERE outreach_id=$1 AND status NOT IN ('pending','skipped') AND turn NOT LIKE 'test%' AND next_at>now()-interval '1 hour'", o.ID).Scan(&used)
		room = min(room, o.PerHour-used)
	}
	if o.Channel == "email" && real == "true" {
		if r, err := s.mailRoom(ctx, o.Company); err == nil && r.Limit > 0 {
			room = min(room, r.Limit-r.Used)
		}
	}
	if real == "false" || room <= 0 { // tests go out all the same
		real, room = "false", 5
	}
	var alive bool // a test waits for its winner
	s.DB.Sys.QueryRow(ctx, "SELECT test_share=0 OR winner<>'' FROM outreach WHERE id=$1", o.ID).Scan(&alive)
	off := map[string]string{"email": "k.email_off_at IS NOT NULL", "sms": "k.sms_off_at IS NOT NULL", "push": "false", "telegram": "false"}[o.Channel]
	rows, err := s.DB.Sys.Query(ctx, `WITH p AS (UPDATE outreach_people SET status='working',next_at=now(),variant=CASE WHEN variant='' THEN $4 ELSE variant END WHERE id = ANY(ARRAY(SELECT id FROM outreach_people WHERE outreach_id=$1 AND status='pending' AND next_at<=now() AND (turn LIKE 'test%' OR `+real+` AND ($3 OR variant<>'')) ORDER BY turn LIKE 'test%' DESC,id LIMIT $2 FOR UPDATE SKIP LOCKED)) RETURNING *)
		SELECT p.id,p.contact_id,p.turn,p.address,p.name,p.variant,p.code,p.vars,coalesce(k.email,''),coalesce(k.phone_norm,''),coalesce(k.city,''),coalesce(k.organization,''),coalesce(k.phone,''),coalesce(k.custom,'{}'),coalesce(`+off+`,false),NOT coalesce($5 OR may_touch(k.company_id,k.id),true) FROM p LEFT JOIN contacts k ON k.id=p.contact_id`, o.ID, room, alive, o.Winner, o.Past || o.Kind != "campaign")
	if err != nil {
		slog.Error("outreach", "id", o.ID, "err", err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[outPerson])
	if err != nil {
		slog.Error("outreach", "id", o.ID, "err", err)
		return
	}
	links := newLinks(s, o)
	if err = links.meet(ctx, list); err != nil {
		slog.Error("outreach", "id", o.ID, "err", err)
	}
	for i, p := range list {
		if p.Off && !strings.HasPrefix(p.Turn, "test") {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='skipped',error='Wants no more messages.' WHERE id=$1", p.ID)
			continue
		}
		if p.Enough && !strings.HasPrefix(p.Turn, "test") {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='skipped',error='Got enough offers lately.' WHERE id=$1", p.ID)
			continue
		}
		err := s.outOne(ctx, o, &p, links)
		var down *shopErr
		var slow *Err
		switch {
		case err == nil:
		case o.Channel == "telegram" && errors.As(err, &slow) && slow.Code == "slow_down": // all bots send at a certain speed, so the rest waits
			for _, q := range list[i:] {
				s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='pending',next_at=now()+interval '1 minute',error=$2 WHERE id=$1 AND status='working'", q.ID, asText(err))
			}
			s.changed("outreach", o.Company)
			return
		case errors.As(err, &down) && !down.final: // no code now, the shop does not answer
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='pending',next_at=now()+interval '10 minutes',error=$2 WHERE id=$1", p.ID, asText(err))
		case strings.Contains(err.Error(), "limit of emails"): // tomorrow, or over an own server
			for _, q := range list[i:] {
				s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='pending',next_at=now()+interval '30 minutes',error=$2 WHERE id=$1 AND status='working'", q.ID, asText(err))
			}
			s.changed("outreach", o.Company)
			return
		default:
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='failed',error=$2 WHERE id=$1", p.ID, asText(err))
		}
	}
	if len(list) > 0 {
		s.changed("outreach", o.Company)
	}
}

// vars are the values that a message can use for one person.
func (p *outPerson) vars(o *outreach, choice string) map[string]string {
	v := map[string]string{"name": p.Name, "first_name": firstName(p.Name), "email": p.Email, "phone": plus(p.Phone), "city": p.City, "organization": p.Organization, "company": o.CompanyName}
	for k, x := range p.Custom {
		if x != nil {
			v[k] = fmt.Sprint(x)
		}
	}
	if (o.Channel == "push" || o.Channel == "telegram" && p.Name == "Somebody in a chat app") && p.Contact == nil { // "Visitor, Chrome on a phone" is for our lists, nobody is greeted with it
		v["name"], v["first_name"] = "", ""
	}
	for k, x := range p.Vars {
		v[k] = x
	}
	v["choice_link"] = choice
	return v
}

// words is everything that a person may read.
func (o *outreach) words() string {
	c := &o.C
	l := []string{c.Subject, c.SubjectB, c.Preview, c.Text, c.TextB, c.URL, c.Button}
	for _, b := range c.Blocks {
		if l = append(l, b.Text, b.URL, b.Link); b.Type == "coupon" {
			l = append(l, "{{coupon}}")
		}
		for _, x := range b.Cols {
			l = append(l, x.Title, x.Text, x.Word, x.URL)
		}
	}
	return strings.Join(l, "\n")
}

func (s *Server) outOne(ctx context.Context, o *outreach, p *outPerson, links *linkBook) error {
	contact := int64(0)
	if p.Contact != nil {
		contact = *p.Contact
	}
	v := p.vars(o, s.choiceLink(o.Company, contact))
	if o.Coupon != nil && strings.HasPrefix(p.Turn, "test") { // a test uses no real code
		s.sampleCoupon(ctx, o.Company, *o.Coupon, v)
	} else if o.Coupon != nil {
		var err error
		if v, err = s.fillCoupon(ctx, o.Company, *o.Coupon, contact, "campaign", v, o.words()); errors.Is(err, errUsedCode) {
			s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='skipped',error='Has used this coupon already.' WHERE id=$1", p.ID)
			return nil
		} else if err != nil {
			return err
		}
	}
	if strings.HasPrefix(p.Turn, "test") {
		v = s.fillRewards(ctx, o.Company, 0, s.fillSurveys(ctx, o.Company, 0, "campaign", v, o.words()), o.words())
	} else if v = s.fillSurveys(ctx, o.Company, contact, "campaign", v, o.words()); contact != 0 { // a visitor without a name has no points, and the examples are for tests
		v = s.fillRewards(ctx, o.Company, contact, v, o.words())
	}
	if o.Channel == "push" {
		return s.pushSend(ctx, o, p, v, contact)
	}
	if o.Channel == "telegram" {
		return s.appCampaign(ctx, o, p, v, links)
	}
	if o.Channel == "sms" {
		text := o.C.Text
		if p.Variant == "b" {
			text = o.C.TextB
		}
		text = flow.Fill(links.short(ctx, text, p.Code), v)
		m := outSMS{Company: o.Company, Phone: p.Address, Text: text, Source: "campaign", Contact: contact, Person: p.ID, Service: o.C.Service}
		if !o.C.Rich.empty() {
			rich := rcsRich{Title: flow.Fill(o.C.Rich.Title, v), Image: o.C.Rich.Image}
			for _, b := range o.C.Rich.Buttons {
				b.Title = flow.Fill(b.Title, v)
				if b.URL = strings.TrimSpace(flow.Fill(b.URL, v)); b.URL != "" {
					b.URL = links.of(ctx, b.URL, p.Code, "button")
				}
				rich.Buttons = append(rich.Buttons, b)
			}
			m.Text, m.Rich = rich.plain(text), rich.message(text, s.Cfg.PublicURL)
		}
		_, err := s.sendSMS(ctx, m)
		return err
	}
	subject := o.C.Subject
	if p.Variant == "b" {
		subject = o.C.SubjectB
	}
	page, text := s.outHTML(ctx, o, v, contact, p.Code, links)
	if page == "" {
		s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='skipped',error='No part of the email is for this person.' WHERE id=$1", p.ID)
		return nil
	}
	if err := s.mail(ctx, outMail{Company: o.Company, Kind: "outreach", To: p.Address, Subject: flow.Fill(subject, v), Text: text, HTML: page, Contact: contact, Person: p.ID}); err != nil {
		return err
	}
	return nil
}

// ── links that count ──

type linkBook struct {
	s      *Server
	o      *outreach
	have   map[string]int
	items  map[string][]mailItem
	groups map[int64]map[int64]bool // customer group, and who of these people is in it
	marks  map[string]linkMark
}

func newLinks(s *Server, o *outreach) *linkBook { return &linkBook{s: s, o: o} }

func (l *linkBook) of(ctx context.Context, u, code, place string) string {
	if l.have == nil {
		l.have = map[string]int{}
		rows, err := l.s.DB.Sys.Query(ctx, "SELECT n,place||' '||url FROM outreach_links WHERE outreach_id=$1", l.o.ID)
		if err != nil {
			return u
		}
		var n int
		var x string
		pgx.ForEachRow(rows, []any{&n, &x}, func() error { l.have[x] = n; return nil })
	}
	n, ok := l.have[place+" "+u]
	if !ok {
		if l.s.DB.Sys.QueryRow(ctx, "INSERT INTO outreach_links(company_id,outreach_id,n,url,place) SELECT $1,$2,coalesce(max(n),0)+1,$3,$4 FROM outreach_links WHERE outreach_id=$2 RETURNING n", l.o.Company, l.o.ID, u, place).Scan(&n) != nil {
			return u
		}
		l.have[place+" "+u] = n
	}
	return l.s.site(l.o.Company) + "/e/" + code + "/" + strconv.Itoa(n)
}

// short swaps the web addresses in a text for short ones that count who opens them.
func (l *linkBook) short(ctx context.Context, text, code string) string {
	return webLink.ReplaceAllStringFunc(text, func(u string) string { return l.of(ctx, u, code, "") })
}

func (s *Server) outClick(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var id, company, link int64
	var contact *int64
	var to, name, first string
	var vars map[string]string
	if s.DB.Sys.QueryRow(ctx, "SELECT p.id,p.company_id,l.id,l.url,p.contact_id,p.name,coalesce(p.clicked_at::text,''),p.vars FROM outreach_people p JOIN outreach_links l ON l.outreach_id=p.outreach_id AND l.n=$2 WHERE p.code=$1", r.PathValue("code"), atoi(r.PathValue("n"))).Scan(&id, &company, &link, &to, &contact, &name, &first, &vars) != nil {
		http.Error(w, "This link does not exist.", 404)
		return nil
	}
	if contact != nil && surveyWord.MatchString(to) {
		vars = s.fillSurveys(ctx, company, *contact, "campaign", vars, to)
	}
	if contact != nil {
		vars = s.fillRewards(ctx, company, *contact, vars, to)
	}
	to = strings.TrimSpace(flow.Fill(to, vars))
	if !httpAddr.MatchString(to) {
		http.Error(w, "This link does not exist.", 404)
		return nil
	}
	if r.Method == http.MethodGet { // some programs only look
		one, _ := s.DB.Sys.Exec(ctx, "INSERT INTO outreach_clicks(company_id,link_id,person_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", company, link, id)
		s.DB.Sys.Exec(ctx, "UPDATE outreach_links SET clicks=clicks+1,people=people+$2 WHERE id=$1", link, one.RowsAffected())
		s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET clicked_at=coalesce(clicked_at,now()),opened_at=coalesce(opened_at,now()) WHERE id=$1", id)
		if first == "" {
			s.Emit(company, "link.clicked", M{"contact_id": contact, "name": name, "url": to})
		}
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.siteLink(ctx, company, to, r.PathValue("code")), http.StatusFound)
	return nil
}

var httpAddr = regexp.MustCompile(`^https?://[^\s<>"]+$`)
var dot = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x01D\x00;")

// ── reminders ──

// remindTick finds the customers whose date is near enough now.
func (s *Server) remindTick(ctx context.Context) {
	list, err := s.outreachBy(ctx, "o.status='running' AND o.kind='reminder'")
	if err != nil {
		slog.Error("reminders", "err", err)
		return
	}
	for _, o := range list {
		if n, err := s.remindDue(ctx, o); err != nil {
			slog.Error("reminders", "id", o.ID, "err", err)
		} else if n > 0 {
			s.changed("outreach", o.Company)
		}
	}
}

// Each date gives: key, contact, the moment, the day, and values for the text.
const (
	timed = "to_char(%[1]s AT TIME ZONE c.timezone,'FMDD Mon YYYY') AS d,to_char(%[1]s AT TIME ZONE c.timezone,'HH24:MI') AS t"
	dated = "to_char(%s,'FMDD Mon YYYY') AS d,'' AS t"
)

func (o *outreach) dates() string {
	at := func(from, key, contact, when, more string) string {
		return "SELECT " + key + " AS key," + contact + " AS contact," + when + " AS at,(" + when + " AT TIME ZONE c.timezone)::date AS day," + fmt.Sprintf(timed, when) + "," + more + " AS more FROM " + from
	}
	day := func(from, key, contact, when, more string) string {
		return "SELECT " + key + " AS key," + contact + " AS contact,(" + when + ")::timestamp AT TIME ZONE c.timezone AS at," + when + " AS day," + fmt.Sprintf(dated, when) + "," + more + " AS more FROM " + from
	}
	switch o.About {
	case "meeting":
		return at("meetings x JOIN zone c ON true WHERE x.company_id=$1 AND x.status NOT IN ('cancelled','done','missed')", "x.id::text", "x.contact_id", "x.starts_at", "jsonb_build_object('title',x.title,'place',x.place)")
	case "booking":
		return at("chat_orders x JOIN zone c ON true WHERE x.company_id=$1 AND x.starts_at IS NOT NULL AND x.status<>'cancelled'", "x.id::text", "x.contact_id", "x.starts_at", "jsonb_build_object('title',coalesce(x.items->0->>'name',''))")
	case "payment":
		return at("payments x JOIN zone c ON true WHERE x.company_id=$1 AND x.status IN ('open','expired') AND x.expires_at IS NOT NULL", "x.id::text", "x.contact_id", "x.expires_at", "jsonb_build_object('title',x.about,'amount',x.amount::float8::text||' '||x.currency,'pay',x.code)")
	case "quote":
		return day("quotes x JOIN zone c ON true WHERE x.company_id=$1 AND x.status='sent' AND x.valid_until IS NOT NULL", "x.id::text", "x.contact_id", "x.valid_until", "jsonb_build_object('title',x.title,'amount',x.total::float8::text||' '||x.currency)")
	case "deal":
		return day("deals x JOIN zone c ON true JOIN stages g ON g.id=x.stage_id AND g.kind='open' WHERE x.company_id=$1 AND x.expected_close IS NOT NULL", "x.id::text", "x.contact_id", "x.expected_close", "jsonb_build_object('title',x.title,'amount',x.amount::float8::text||' '||x.currency)")
	case "joined":
		if !o.Yearly {
			return at("contacts x JOIN zone c ON true WHERE x.company_id=$1", "x.id::text", "x.id", "x.created_at", "'{}'::jsonb")
		}
		return day("(SELECT x.id,x.company_id,"+o.thisYear("(x.created_at AT TIME ZONE z.timezone)::date")+" AS day,extract(year FROM x.created_at) AS y FROM contacts x JOIN zone z ON true WHERE x.company_id=$1) x JOIN zone c ON true WHERE extract(year FROM x.day)>x.y", "x.id::text", "x.id", "x.day", "'{}'::jsonb")
	}
	key := strings.TrimPrefix(o.About, "field:") // letters, digits and _ only
	d := "(left(x.custom->>'" + key + "',10))::date"
	if o.Yearly {
		d = o.thisYear(d)
	}
	return day("(SELECT x.id,x.company_id,"+d+" AS day FROM contacts x JOIN zone z ON true WHERE x.company_id=$1 AND pg_input_is_valid(left(x.custom->>'"+key+"',10),'date')) x JOIN zone c ON true WHERE true", "x.id::text", "x.id", "x.day", "'{}'::jsonb")
}

// thisYear moves a date, such as a birthday, into the year in which its reminder is due.
func (o *outreach) thisYear(d string) string {
	sign := map[string]string{"before": "+", "after": "-"}[o.Side]
	n := o.N
	if o.Unit != "days" {
		n = 0
	}
	return fmt.Sprintf("(%s+(extract(year FROM (now() AT TIME ZONE z.timezone)::date%s%d)-extract(year FROM %s))*interval '1 year')::date", d, sign, n, d)
}

func (s *Server) remindDue(ctx context.Context, o *outreach) (int64, error) {
	if !slices.Contains(dateAbout, o.About) && !ownDate.MatchString(o.About) {
		return 0, errors.New("unknown date")
	}
	sign := map[string]string{"before": "-", "after": "+"}[o.Side]
	due := fmt.Sprintf("(day%s%d)+make_interval(hours=>%d)", sign, o.N, o.AtHour)
	if o.Unit == "days" {
		due = "(" + due + ") AT TIME ZONE z.timezone"
	} else {
		due = fmt.Sprintf("at%smake_interval(%s=>%d)", sign, map[string]string{"minutes": "mins", "hours": "hours"}[o.Unit], o.N)
	}
	late := "" // nobody wants to hear of a meeting that has begun already
	if o.Unit != "days" && o.Side == "before" {
		late = " AND q.at>now()"
	}
	col, may := addressOf(o.Channel)
	var total int64
	err := s.DB.Tenant(ctx, o.Company, func(tx pgx.Tx) error {
		where, args := "true", []any(nil)
		if o.Segment != nil {
			var err error
			if where, args, err = o.who(ctx, tx, 5); err != nil {
				return err
			}
		}
		t, err := tx.Exec(ctx, `WITH zone AS (SELECT $4::text AS timezone) INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,name,vars) SELECT $1,$2,k.id,q.key||'@'||q.day,`+col+`,k.name,
			q.more-'pay'||jsonb_build_object('date',q.d,'time',q.t,'link',CASE WHEN q.more ? 'pay' THEN $3||'/pay/'||(q.more->>'pay') ELSE '' END)
			FROM (SELECT y.*,`+due+` AS due FROM (`+o.dates()+`) y, zone z) q JOIN contacts k ON k.id=q.contact WHERE q.due<=now() AND q.due>now()-interval '6 hours' AND q.due>=(SELECT started_at FROM outreach WHERE id=$2)`+late+` AND `+may+o.wanted()+" AND "+where+" ON CONFLICT DO NOTHING", append([]any{o.Company, o.ID, s.site(o.Company), o.Zone}, args...)...)
		total = t.RowsAffected()
		return err
	})
	return total, err
}

// ── on demand ──

// outAdd puts one person into a campaign on demand.
func (s *Server) outAdd(ctx context.Context, company, id, contact int64, address, name string, vars map[string]string) (person int64, err error) {
	l, err := s.outreachBy(ctx, "o.id=$1 AND o.company_id=$2 AND o.kind IN ('demand','step')", id, company)
	if err != nil {
		return 0, err
	}
	if len(l) == 0 {
		return 0, errors.New("there is no such campaign on demand")
	}
	o := l[0]
	if o.Status != "running" {
		return 0, errors.New("“" + o.Name + "” is switched off")
	}
	if contact != 0 {
		var mail, phone, n string
		if s.DB.Sys.QueryRow(ctx, "SELECT email,phone_norm,name FROM contacts WHERE id=$1 AND company_id=$2", contact, company).Scan(&mail, &phone, &n) != nil {
			return 0, errNoContact
		}
		name = first(name, n)
		if address == "" {
			address = map[bool]string{true: mail, false: phone}[o.Channel == "email"]
		}
	}
	if o.Channel == "push" {
		var sub int64
		if s.DB.Sys.QueryRow(ctx, "SELECT id FROM push_people WHERE company_id=$1 AND contact_id=$2 AND status='on' AND user_id IS NULL ORDER BY last_at DESC LIMIT 1", company, contact).Scan(&sub) != nil {
			return 0, errNoPush
		}
		address = itoa(sub)
	} else if o.Channel == "telegram" {
		if s.DB.Sys.QueryRow(ctx, "SELECT p.id::text FROM "+appFrom+" WHERE p.company_id=$1 AND v.contact_id=$2 AND "+o.appOn()+" ORDER BY p.last_at DESC LIMIT 1", company, contact).Scan(&address) != nil {
			return 0, errNoApp
		}
	} else if o.Channel == "email" {
		if address, err = mail.Address(address); err != nil {
			return 0, badField("to", "This is not an email address.")
		}
	} else if address = NormPhone(address, s.countryOf(ctx, company)); len(address) < 7 || len(address) > 15 {
		return 0, badField("to", "This is not a phone number.")
	}
	var no bool // somebody who wants no more messages gets none, whoever asks for it
	off := map[string]string{"email": "SELECT 1 FROM contacts WHERE company_id=$1 AND lower(trim(email))=lower($2) AND email_off_at IS NOT NULL", "sms": "SELECT 1 FROM contacts WHERE company_id=$1 AND phone_norm=$2 AND sms_off_at IS NOT NULL", "push": "SELECT 1 WHERE $1::bigint=0 AND $2::text=''", "telegram": "SELECT 1 WHERE $1::bigint=0 AND $2::text=''", "call": "SELECT 1 FROM dnc WHERE company_id=$1 AND phone=$2"}[o.Channel]
	if err = s.DB.Sys.QueryRow(ctx, "SELECT exists("+off+")", company, address).Scan(&no); err != nil {
		return 0, err
	} else if no {
		return 0, errors.New(map[string]string{"email": "this person wants no more emails", "sms": "this person wants no more texts", "call": "this number is on the do-not-call list"}[o.Channel])
	}
	if contact != 0 && o.Topic != nil {
		if s.DB.Sys.QueryRow(ctx, "SELECT wants(k,'',$2) FROM contacts k WHERE k.id=$1", contact, *o.Topic).Scan(&no) == nil && !no {
			return 0, errors.New("this person does not want this topic")
		}
	}
	b, _ := json.Marshal(vars)
	where := map[string]string{"email": "lower(email)=lower($4)", "push": "false", "telegram": "false"}[o.Channel]
	err = s.DB.Sys.QueryRow(ctx, "INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,name,vars) VALUES($1,$2,coalesce(nullif($3::bigint,0),(SELECT id FROM contacts WHERE company_id=$1 AND "+first(where, "phone_norm=$4")+" ORDER BY id LIMIT 1)),gen_random_uuid()::text,$4,$5,$6) RETURNING id", company, id, contact, address, name, b).Scan(&person)
	return
}

// ── the panel ──

// outBegin starts a campaign at its time or at once, goes on after a pause, or switches a reminder on.
func (s *Server) outBegin(ctx context.Context, o *outreach) (err error) {
	set := func(sql string, from ...string) error { return s.outSet(ctx, o, sql, from...) }
	switch {
	case o.Status == "paused" && o.Started != nil && (o.Kind != "campaign" || o.Repeat == ""):
		err = set("status='running',risk_ok=risk_ok OR why<>'',why=''", "paused")
	case o.Kind == "reminder" && o.About == "":
		err = badField("about", "Choose the date that this reminder follows.")
	case o.Kind != "campaign":
		err = set("status='running',started_at=now()", "draft", "paused", "finished")
	case o.Segment == nil && !o.Everyone && o.Again == nil:
		err = badField("segment_id", "Choose who gets it.")
	case o.SendAt != nil && o.SendAt.After(time.Now()):
		err = set("status='scheduled'", "draft", "paused")
	case !slices.Contains([]string{"draft", "paused"}, o.Status):
		err = conflict("This campaign was sent already. Make a copy to send it again.")
	default:
		if e := s.outStart(ctx, o); e != nil {
			var x *Err
			if err = e; !errors.As(e, &x) {
				err = conflict(asText(e))
			}
		} else if o.SendAt == nil {
			_, err = s.DB.Sys.Exec(ctx, "UPDATE outreach SET send_at=now() WHERE id=$1", o.ID)
		}
	}
	return err
}

// outSet changes the state of a campaign, if it is in one of these states.
func (s *Server) outSet(ctx context.Context, o *outreach, sql string, from ...string) error {
	if !slices.Contains(from, o.Status) {
		return conflict("This does not work now: the campaign is " + map[string]string{"draft": "a draft", "scheduled": "planned", "running": "running", "paused": "paused", "finished": "finished"}[o.Status] + ".")
	}
	_, err := s.DB.Sys.Exec(ctx, "UPDATE outreach SET "+sql+" WHERE id=$1", o.ID)
	return err
}

// copyCampaign makes a draft of campaign $1 for person $2.
const copyCampaign = `INSERT INTO outreach(company_id,name,channel,kind,segment_id,everyone,content,repeat,from_hour,to_hour,weekdays,quiet_days,per_hour,test_share,test_hours,about,offset_n,offset_unit,offset_side,at_hour,yearly,past_limit,topic_id,coupon_id,best_hour,again_days,again_of,hold_share,created_by)
	SELECT company_id,left('Copy of '||name,200),channel,kind,segment_id,everyone,content,repeat,from_hour,to_hour,weekdays,quiet_days,per_hour,test_share,test_hours,about,offset_n,offset_unit,offset_side,at_hour,yearly,past_limit,topic_id,coupon_id,best_hour,again_days,again_of,hold_share,$2 FROM outreach WHERE id=$1 RETURNING id`

func (s *Server) outreachRoutes() {
	h := s.handle
	mine := func(r *http.Request, id *Ident) (*outreach, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		if !id.moduleOn(smsMod) {
			return nil, forbidden()
		}
		l, err := s.outreachBy(r.Context(), "o.id=$1 AND o.company_id=$2", n, id.Company)
		if err == nil && len(l) == 0 {
			err = notFound()
		}
		if err != nil {
			return nil, err
		}
		return l[0], nil
	}
	// how many people a campaign would reach, also before it is saved
	reach := func(r *http.Request, id *Ident, o *outreach) (any, error) {
		out := M{}
		if o.Channel == "push" {
			o.Company = id.Company
			err := s.tenant(r, id, func(tx pgx.Tx) (err error) { out, err = s.pushReach(r.Context(), tx, o); return })
			return out, err
		} else if o.Channel == "telegram" {
			o.Company = id.Company
			err := s.tenant(r, id, func(tx pgx.Tx) (err error) { out, err = s.appReach(r.Context(), tx, o); return })
			return out, err
		}
		return out, s.tenant(r, id, func(tx pgx.Tx) error {
			where, args, err := o.who(r.Context(), tx, 1)
			if err != nil {
				return err
			}
			col, may := addressOf(o.Channel)
			has := map[string]string{"email": "k.email LIKE '%_@_%'"}[o.Channel]
			var people, able, none, enough, asleep, blocked, unwanted, held int
			if err = tx.QueryRow(r.Context(), "SELECT count(*),count(DISTINCT "+col+") FILTER (WHERE "+may+o.quiet()+o.calm()+o.wanted()+"),count(DISTINCT "+col+") FILTER (WHERE "+may+" AND NOT may_touch(k.company_id,k.id)),count(DISTINCT "+col+") FILTER (WHERE "+map[bool]string{true: may + " AND may_touch(k.company_id,k.id) AND mail_asleep(k.company_id,k.id)", false: "false"}[o.Channel == "email"]+"),count(*) FILTER (WHERE EXISTS (SELECT 1 FROM mail_blocked b WHERE b.company_id=k.company_id AND b.address=lower(trim(k.email)) AND b.why<>'')),count(*) FILTER (WHERE NOT ("+first(has, "length(k.phone_norm) BETWEEN 7 AND 15")+")),count(DISTINCT "+col+") FILTER (WHERE "+may+" AND NOT (true"+o.wanted()+") AND NOT held_back(k.company_id,k.id)),count(DISTINCT "+col+") FILTER (WHERE "+may+" AND held_back(k.company_id,k.id)) FROM contacts k WHERE "+where, args...).Scan(&people, &able, &enough, &asleep, &blocked, &none, &unwanted, &held); err != nil {
				return err
			}
			out["people"], out["reach"], out["no_address"], out["unwanted"] = people, able, none, unwanted
			if o.Kind == "campaign" {
				out["held"] = held
			}
			if o.Kind == "campaign" && !o.Past {
				out["enough"], out["asleep"] = enough, asleep
			}
			if o.Channel == "email" {
				out["blocked"] = blocked
				if r, err := s.mailRoom(r.Context(), id.Company); err == nil && r.Limit > 0 {
					out["room"] = r
				}
			}
			if o.Channel == "sms" {
				out["parts"] = smsParts(o.C.Rich.plain(o.C.Text))
			}
			return nil
		})
	}
	h("GET /api/outreach/{id}/reach", "outreach.view", func(r *http.Request, id *Ident) (any, error) {
		o, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		return reach(r, id, o)
	})
	h("POST /api/outreach-reach", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			ID       int64  `json:"id"`
			Channel  string `json:"channel"`
			Segment  *int64 `json:"segment_id"`
			Everyone bool   `json:"everyone"`
			Quiet    int    `json:"quiet_days"`
			Kind     string `json:"kind"`
			Past     bool   `json:"past_limit"`
			Topic    *int64 `json:"topic_id"`
			Again    *int64 `json:"again_of"`
			Site     int64  `json:"site_id"`
			Bot      int64  `json:"bot_id"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if !slices.Contains([]string{"email", "sms", "push", "telegram", "call"}, in.Channel) {
			return nil, bad("Choose email, sms, push, telegram or call.")
		}
		return reach(r, id, &outreach{ID: in.ID, Channel: in.Channel, Segment: in.Segment, Everyone: in.Everyone, Quiet: min(max(in.Quiet, 0), 90), Kind: first(in.Kind, "campaign"), Past: in.Past, Topic: in.Topic, Again: in.Again, C: outContent{Site: in.Site, Bot: in.Bot}})
	})
	h("POST /api/outreach/{id}/act/{act}", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		o, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		ctx, act := r.Context(), r.PathValue("act")
		set := func(sql string, from ...string) error { return s.outSet(ctx, o, sql, from...) }
		switch act {
		case "start":
			if err = s.outReady(ctx, o); err != nil {
				return nil, err
			}
			if wait, e := s.askFirst(r, id, "campaign", o.ID); e != nil {
				return nil, e
			} else if wait {
				s.changed("outreach", id.Company)
				return M{"waiting": true}, nil
			}
			err = s.outBegin(ctx, o)
		case "pause":
			err = set("status='paused'", "running", "scheduled")
		case "stop":
			if err = set("status='finished',finished_at=now(),again_days=0", "running", "scheduled", "paused"); err == nil {
				_, err = s.DB.Sys.Exec(ctx, "UPDATE outreach_people SET status='skipped',error='Stopped by your team.' WHERE outreach_id=$1 AND status='pending'", o.ID)
			}
		default:
			err = notFound()
		}
		if err == nil {
			s.audit(r, id, act, "outreach", o.ID, M{"name": o.Name})
			s.changed("outreach", id.Company)
		}
		return nil, err
	})
	h("POST /api/outreach/{id}/copy", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		o, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var n int64
		err = s.tenant(r, id, func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), copyCampaign, o.ID, id.User).Scan(&n)
		})
		return M{"id": n}, err
	})
	// A test goes to one address at once, also from a draft.
	h("POST /api/outreach/{id}/test", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		o, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var in struct {
			To      string `json:"to"`
			Variant string `json:"variant"`
		}
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if err = s.outReady(r.Context(), o); err != nil {
			return nil, err
		}
		if o.Channel == "push" { // the code of a browser of the team
			if s.DB.Sys.QueryRow(r.Context(), "SELECT id::text FROM push_people WHERE company_id=$1 AND code=$2 AND user_id IS NOT NULL AND status='on'", id.Company, in.To).Scan(&in.To) != nil {
				return nil, badField("to", "This browser does not take notifications yet.")
			}
		} else if o.Channel == "telegram" { // somebody of the team who wrote to the bot before
			var n int64
			if s.DB.Sys.QueryRow(r.Context(), "SELECT p.id FROM "+appFrom+" WHERE p.company_id=$1 AND lower($2) IN (lower(p.username),lower(p.name)) AND t.kind IN ('telegram','line','viber') AND p.gone_at IS NULL AND v.peer_id NOT LIKE 'biz-%' ORDER BY p.last_at DESC LIMIT 1", id.Company, strings.TrimPrefix(strings.TrimSpace(in.To), "@")).Scan(&n) != nil {
				return nil, badField("to", "Nobody with this name has started your bot. Open the bot in the app, write something, and try again.")
			}
			in.To = itoa(n)
		} else if o.Channel == "email" {
			if in.To, err = mail.Address(in.To); err != nil {
				return nil, badField("to", "This is not an email address.")
			}
		} else if in.To = NormPhone(in.To, s.countryOf(r.Context(), id.Company)); len(in.To) < 7 || len(in.To) > 15 {
			return nil, badField("to", "Enter a phone number with the country code.")
		}
		if !s.limits.ok("outtest:"+itoa(id.User), 20, 10*time.Minute) {
			return nil, &Err{429, "slow_down", "That were many tests. Wait some minutes.", ""}
		}
		if in.Variant != "b" {
			in.Variant = "a"
		}
		vars, _ := json.Marshal(map[string]string{"title": "Example", "date": time.Now().AddDate(0, 0, 1).Format("2 Jan 2006"), "time": "10:00", "amount": "100", "link": s.site(id.Company)})
		var n int64
		err = s.DB.Sys.QueryRow(r.Context(), "INSERT INTO outreach_people(company_id,outreach_id,contact_id,turn,address,name,variant,vars) VALUES($1,$2,(SELECT id FROM contacts WHERE company_id=$1 AND (phone_norm=$4 OR lower(email)=lower($4)) AND $7::boolean LIMIT 1),'test '||gen_random_uuid(),$4,$3,$5,$6) RETURNING id", id.Company, o.ID, id.Name, in.To, in.Variant, vars, o.Channel != "push" && o.Channel != "telegram").Scan(&n)
		return M{"id": n}, err
	})
	h("GET /api/outreach-people/{id}", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		return db1(r.Context(), s, "SELECT status,error,choice,pressed FROM outreach_people WHERE id=$1 AND company_id=$2", n, id.Company)
	})
	h("GET /api/outreach-dates", "outreach.view", func(r *http.Request, id *Ident) (any, error) {
		var rows json.RawMessage
		err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
			rows, err = db.List(r.Context(), tx, "SELECT 'field:'||key AS key,name FROM custom_fields WHERE entity='contacts' AND kind='date' ORDER BY position,id")
			return
		})
		return M{"fields": rows}, err
	})
	h("POST /api/outreach/{id}/people", "outreach.edit", func(r *http.Request, id *Ident) (any, error) {
		o, err := mine(r, id)
		if err != nil {
			return nil, err
		}
		var in outOne
		if err = body(r, &in); err != nil {
			return nil, err
		}
		n, err := s.outAdd(r.Context(), id.Company, o.ID, in.Contact, in.To, in.Name, in.Vars)
		return M{"id": n}, outErr(err)
	})
	// Everybody who wants no more messages by email or SMS.
	h("GET /api/unsubscribed", "outreach.view", func(r *http.Request, id *Ident) (any, error) {
		out := M{}
		return out, s.tenant(r, id, func(tx pgx.Tx) (err error) {
			q := "%" + strings.TrimSpace(r.URL.Query().Get("q")) + "%"
			if out["rows"], err = db.List(r.Context(), tx, "SELECT id,name,email,phone_norm AS phone,email_off_at,sms_off_at FROM contacts WHERE (email_off_at IS NOT NULL OR sms_off_at IS NOT NULL) AND (name ILIKE $1 OR email ILIKE $1 OR phone_norm ILIKE $1) ORDER BY greatest(email_off_at,sms_off_at) DESC LIMIT 500", q); err != nil {
				return
			}
			out["totals"], err = db.One(r.Context(), tx, "SELECT count(email_off_at) AS email,count(sms_off_at) AS sms,(SELECT count(*) FROM dnc) AS calls FROM contacts")
			return
		})
	})
	s.public("GET /e/{code}/dot.gif", func(w http.ResponseWriter, r *http.Request) error {
		var company, contact int64
		if s.DB.Sys.QueryRow(r.Context(), "UPDATE outreach_people SET opened_at=now() WHERE code=$1 AND opened_at IS NULL RETURNING company_id,coalesce(contact_id,0)", r.PathValue("code")).Scan(&company, &contact) == nil {
			s.didSomething(company, contact)
		}
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(dot)
		return nil
	})
	s.public("GET /e/{code}/view", s.outView)
	s.public("GET /e/{code}/{n}", s.outClick)
	s.emailRoutes(mine)
	// for other systems
	s.v1("POST /v1/campaigns/{id}/people", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		var in outOne
		if err := body(r, &in); err != nil {
			return nil, err
		}
		n, err := s.outAdd(r.Context(), k.Company, atoi(r.PathValue("id")), in.Contact, in.To, in.Name, in.Vars)
		return M{"id": n}, outErr(err)
	})
	s.v1("GET /v1/campaigns", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1List(r, k, "campaigns", "SELECT t.id,t.name,t.channel,t.kind,t.status,"+outStats+" FROM outreach t WHERE t.kind<>'step' ORDER BY t.id DESC LIMIT 200")
	})
	s.v1("GET /v1/campaign-people/{id}", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1One(r, k, "person", "SELECT id,outreach_id AS campaign_id,name,address,status,choice,pressed AS key,error,sent_at,opened_at,clicked_at,replied_at FROM outreach_people WHERE id=$1", atoi(r.PathValue("id")))
	})
	s.v1("POST /v1/sms", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		var in struct {
			To, Text string
			Rich     *rcsRich
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := in.Rich.check(in.Text); err != nil {
			return nil, err
		}
		m := outSMS{Company: k.Company, Phone: in.To, Text: in.Text, Source: "api"}
		if !in.Rich.empty() {
			m.Text, m.Rich = in.Rich.plain(in.Text), in.Rich.message(in.Text, s.Cfg.PublicURL)
		}
		n, err := s.sendSMS(r.Context(), m)
		return M{"id": n, "parts": smsParts(m.Text)}, outErr(err)
	})
	s.v1("GET /v1/sms/{id}", "outreach", func(r *http.Request, k *apiKey) (any, error) {
		return s.v1One(r, k, "text", "SELECT id,direction,phone,text,way,status,error,created_at,sent_at,delivered_at,read_at FROM sms WHERE id=$1", atoi(r.PathValue("id")))
	})
}

type outOne struct {
	To      string            `json:"to"`
	Contact int64             `json:"contact_id"`
	Name    string            `json:"name"`
	Vars    map[string]string `json:"values"`
}

func outErr(err error) error {
	var e *Err
	if err == nil || errors.As(err, &e) {
		return err
	}
	return conflict(asText(err))
}
