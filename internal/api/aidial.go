package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/ai"
	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/flow"
	"github.com/haroon218/call-b/internal/zones"
)

// The AI calls the people of a dialer campaign. The campaign says what the call should reach and what to ask. The outcome is one of the outcomes
// that agents use too, so lists, reports, callbacks and the do-not-call list work the same for people and for the AI.

// dialAsk is one question of a campaign.
type dialAsk struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Options string `json:"options,omitempty"` // of a choice: "Yes, No, Maybe"
	Need    bool   `json:"need"`
	Into    string `json:"into,omitempty"` // a field of the contact
}

type dialOutcome struct {
	ID    int64
	Name  string
	Kind  string
	Again int
}

type dialBrief struct {
	ID                         int64
	Name, Goal, Opening, Voice string // Voice is said to an answering machine
	TZ                         string
	Retry                      int
	Asks                       []dialAsk
	Outcomes                   []dialOutcome
	Before                     string // what came out of the last talk with this person
	test                       bool
	saved                      bool
}

var askKinds = []string{"text", "number", "yes_no", "choice", "date"}

// intoFields are the fields of a contact that an answer may fill, besides own fields.
var intoFields = []string{"email", "city", "organization", "address", "job_title"}

func (a *dialAsk) choices() []string { return splitList(a.Options) }

func splitList(v string) (out []string) {
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return
}

// questionRules checks the questions of a campaign.
func questionRules(h *hook) error {
	raw, ok := h.Vals["questions"].(string)
	if !ok {
		return nil
	}
	l := []dialAsk{}
	if json.Unmarshal([]byte(raw), &l) != nil || len(l) > 12 {
		return badField("questions", "Use at most 12 questions.")
	}
	own, err := h.S.customFields(h.R.Context(), h.Tx, h.ID.Company)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range l {
		a := &l[i]
		a.Name, a.Options = strings.TrimSpace(clean(a.Name)), strings.TrimSpace(clean(a.Options))
		low := strings.ToLower(a.Name)
		if n := len([]rune(a.Name)); n == 0 || n > 120 || seen[low] {
			return badField("questions", "Give every question its own words, up to 120 letters.")
		}
		seen[low] = true
		if !slices.Contains(askKinds, a.Kind) {
			return badField("questions", "Choose what kind of answer “"+a.Name+"” gets.")
		}
		if a.Kind != "choice" {
			a.Options = ""
		} else if n := len(a.choices()); n < 2 || n > 20 || len(a.Options) > 1000 {
			return badField("questions", "Write 2 to 20 choices for “"+a.Name+"”, with commas between them.")
		}
		if a.Into != "" && !slices.Contains(intoFields, a.Into) && !slices.ContainsFunc(own, func(c customField) bool {
			return c.Entity == "contacts" && "custom."+c.Key == a.Into && !slices.Contains([]string{"person", "record", "sum"}, c.Kind)
		}) {
			return badField("questions", "The field of the contact for “"+a.Name+"” does not exist.")
		}
	}
	b, _ := json.Marshal(l)
	h.Vals["questions"] = string(b)
	return nil
}

func (s *Server) dialBrief(ctx context.Context, company, id, contact int64, phone string) (*dialBrief, error) {
	b := &dialBrief{ID: id}
	if err := s.DB.Sys.QueryRow(ctx, "SELECT name,goal,opening,machine_text,timezone,retry_minutes,questions FROM campaigns WHERE id=$1 AND company_id=$2", id, company).Scan(&b.Name, &b.Goal, &b.Opening, &b.Voice, &b.TZ, &b.Retry, &b.Asks); err != nil {
		return nil, err
	}
	rows, err := s.DB.Sys.Query(ctx, "SELECT id,name,kind,again_minutes FROM dispositions WHERE company_id=$1 ORDER BY position,id LIMIT 40", company)
	if err != nil {
		return nil, err
	}
	if b.Outcomes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[dialOutcome]); err != nil {
		return nil, err
	}
	s.DB.Sys.QueryRow(ctx, "SELECT to_char(started_at,'YYYY-MM-DD')||': '||coalesce(nullif(note,''),summary) FROM ai_calls WHERE company_id=$1 AND campaign_id=$2 AND (contact_id=$3 OR phone=$4) AND coalesce(nullif(note,''),summary)<>'' ORDER BY id DESC LIMIT 1", company, id, null(contact), phone).Scan(&b.Before)
	return b, nil
}

func (b *dialBrief) loc() *time.Location {
	if l, err := zones.Place(b.TZ); err == nil {
		return l
	}
	return time.UTC
}

// text tells the AI its task.
func (b *dialBrief) text(vars map[string]string) string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "You called this person for the campaign %q.", b.Name)
	if b.Goal != "" {
		fmt.Fprintf(w, "\nWhat this call should reach: %s\n", flow.Fill(b.Goal, vars))
	}
	if b.Before != "" {
		fmt.Fprintf(w, " You talked with them before. The note from %s.", b.Before)
	}
	w.WriteString("\nHow such a call goes:\n- In your first sentence say the name of the company and that you are its automated assistant, if this was not said yet. Say why you call, and ask if it is a good moment.\n- They did not ask for this call, so be short and polite. Never press. When they say no, accept it at once.\n")
	if len(b.Asks) > 0 {
		w.WriteString("- Find out these things, one at a time, and leave out what they already said:\n")
		for _, a := range b.Asks {
			fmt.Fprintf(w, "  - %s%s%s\n", a.Name, map[bool]string{true: " (" + strings.Join(a.choices(), ", ") + ")"}[a.Kind == "choice"], map[bool]string{true: " [needed]"}[a.Need])
		}
	}
	w.WriteString("- When it is a bad moment, ask when you may call again, and save that with the time.\n- When they do not want calls, say that you will not call again, and save that.\n- When you hear a recorded greeting, a voicemail or a beep and not a person, call voicemail_reached.\n- When you know how the call ended, call save_result. Then say goodbye and call end_call.")
	return w.String()
}

func (b *dialBrief) now() string {
	t := time.Now().In(b.loc())
	return " The time is " + t.Format("Monday 2006-01-02 15:04") + "."
}

func (b *dialBrief) key(i int) string { return "answer_" + strconv.Itoa(i+1) }

// props are the answers as fields of a tool.
func (b *dialBrief) props(m M) M {
	for i, a := range b.Asks {
		about := a.Name + ". What the person said, or empty"
		switch a.Kind {
		case "number":
			about = a.Name + ". Only the number in digits, or empty"
		case "date":
			about = a.Name + ". As YYYY-MM-DD, or empty"
		case "yes_no":
			m[b.key(i)] = M{"type": "string", "enum": []string{"yes", "no", ""}, "description": a.Name + ". Empty when they did not say"}
			continue
		case "choice":
			m[b.key(i)] = M{"type": "string", "enum": append(a.choices(), ""), "description": a.Name + ". Empty when they did not say"}
			continue
		}
		m[b.key(i)] = str(about)
	}
	return m
}

// replies reads the answers. What does not fit its kind is told back.
func (b *dialBrief) replies(raw map[string]any) (out M, open, wrong []string) {
	out = M{}
	for i, a := range b.Asks {
		v := strings.TrimSpace(plain(raw[b.key(i)]))
		if v == "" {
			if a.Need {
				open = append(open, a.Name)
			}
			continue
		}
		c := customField{Name: a.Name, Kind: a.Kind, Options: a.choices()}
		x, err := c.value(cutRunes(clean(v), 1000))
		if err != nil {
			wrong = append(wrong, explain(err).Message)
			continue
		}
		out[a.Name] = x
	}
	return
}

func (b *dialBrief) outcome(name string) *dialOutcome {
	for i := range b.Outcomes {
		if strings.EqualFold(b.Outcomes[i].Name, strings.TrimSpace(name)) {
			return &b.Outcomes[i]
		}
	}
	return nil
}

func (b *dialBrief) names() (out []string) {
	for _, o := range b.Outcomes {
		out = append(out, o.Name)
	}
	return
}

// dialTools are the tools of a call for a campaign.
func (t *phoneTalk) dialTools() []ai.Tool {
	b, l := t.brief, []ai.Tool{}
	if names := b.names(); len(names) > 0 {
		l = append(l, ai.Tool{Name: "save_result", About: "Saves how this call ended and what the person said. Call it once you know, before you say goodbye. Call it again only when something changed.",
			Props: b.props(M{"outcome": M{"type": "string", "enum": names, "description": "how the call ended"}, "call_again": str("when they want to be called again: the time as YYYY-MM-DDTHH:MM, or empty"),
				"who": M{"type": "string", "enum": []string{"me", "colleague"}, "description": "who calls again: you, or a person of the company if they want to talk to a person"}, "note": str("one or two sentences for the team, in English")}),
			Run: func(ctx context.Context, in json.RawMessage) ([]ai.Part, error) {
				var raw map[string]any
				if err := json.Unmarshal(in, &raw); err != nil {
					return nil, err
				}
				said, err := t.saveResult(ctx, raw, false)
				return text(said), err
			}})
	}
	return append(l, ai.Tool{Name: "voicemail_reached", About: "Use it when a recording or an answering machine speaks, and not a person.", Props: M{}, Run: func(context.Context, json.RawMessage) ([]ai.Part, error) {
		t.x.Machine()
		t.mu.Lock()
		t.bye, b.saved = true, true
		t.mu.Unlock()
		if b.Voice != "" {
			return text("Noted. Say exactly this and nothing else: " + t.fill(b.Voice)), nil
		}
		return text("Noted. Say nothing more, the call ends now."), nil
	}})
}

// saveResult keeps the outcome of the call. late is true when it was read from the text after the call.
func (t *phoneTalk) saveResult(ctx context.Context, raw map[string]any, late bool) (string, error) {
	s, b, x := t.s, t.brief, t.x
	o := b.outcome(plain(raw["outcome"]))
	if o == nil {
		return "", errors.New("choose one of the outcomes")
	}
	replies, open, wrong := b.replies(raw)
	note, at := cutRunes(strings.TrimSpace(clean(plain(raw["note"]))), 1500), time.Time{}
	if o.Kind == "callback" {
		if v := strings.TrimSpace(plain(raw["call_again"])); v != "" {
			for _, f := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04"} {
				if p, err := time.ParseInLocation(f, v, b.loc()); err == nil {
					at = p
				}
			}
		}
		if at.Before(time.Now()) || at.After(time.Now().AddDate(0, 0, 90)) {
			if !late {
				return "Not saved. Ask for the day and the time when you may call again, in the next 90 days, and save it with call_again.", nil
			}
			at = time.Now().Add(time.Duration(max(b.Retry, 60)) * time.Minute)
		}
	}
	contact, _ := x.Who()
	company := x.Company
	if contact == 0 && len(replies) > 0 { // somebody who was only a number in a file
		contact = x.Contact
	}
	err := pgx.BeginFunc(ctx, s.DB.Sys, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE ai_calls SET replies=$2,result=$3,note=$4 WHERE id=$1", t.id, replies, o.Name, note); err != nil {
			return err
		}
		if b.test { // a test changes nothing else
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE calls SET disposition_id=$2,notes=$3 WHERE id=$1", x.ID, o.ID, note); err != nil {
			return err
		}
		if err := s.answersInto(ctx, tx, company, contact, b, replies); err != nil {
			return err
		}
		return s.afterOutcome(ctx, tx, &callOutcome{company: company, call: x.ID, contact: contact, campaign: b.ID, phone: NormPhone(x.Phone, s.countryOf(ctx, company)), kind: o.Kind, again: o.Again, at: at, note: note, robot: plain(raw["who"]) != "colleague"})
	})
	if err != nil {
		slog.Error("AI in a campaign", "call", x.ID, "err", err)
		return "", errors.New("this could not be saved now")
	}
	t.mu.Lock()
	b.saved = true
	t.mu.Unlock()
	if !b.test {
		s.changed("callbacks", company)
		s.Hub.ToPerm(company, "campaigns.view", "campaign", M{"id": b.ID})
	}
	out := "Saved."
	if len(wrong) > 0 {
		out += " These answers did not fit: " + strings.Join(wrong, " ") + " Ask again, and save again."
	}
	if len(open) > 0 && o.Kind == "success" {
		out += " Not known yet: " + strings.Join(open, ", ") + ". Ask for it if they still have a moment, and save again."
	}
	if o.Kind == "dnc" {
		out += " They will not be called again."
	}
	if !at.IsZero() {
		out += " The call is planned for " + at.In(b.loc()).Format("Monday 2 January at 15:04") + "."
	}
	return out + " Now say goodbye.", nil
}

// answersInto writes answers into the contact. What was known before stays, except in own fields.
func (s *Server) answersInto(ctx context.Context, tx pgx.Tx, company, contact int64, b *dialBrief, replies M) error {
	if contact == 0 || len(replies) == 0 {
		return nil
	}
	own, err := s.customFields(ctx, tx, company)
	if err != nil {
		return err
	}
	add := M{}
	for _, a := range b.Asks {
		v, ok := replies[a.Name]
		if !ok || a.Into == "" {
			continue
		}
		if slices.Contains(intoFields, a.Into) {
			t := plain(v)
			if a.Into == "email" {
				if m, err := mail.ParseAddress(t); err != nil || m.Address != t {
					continue
				}
			}
			if _, err := tx.Exec(ctx, "UPDATE contacts SET "+a.Into+"=$3,updated_at=now() WHERE id=$1 AND company_id=$2 AND "+a.Into+"=''", contact, company, t); err != nil {
				return err
			}
			continue
		}
		for i := range own {
			if c := &own[i]; c.Entity == "contacts" && "custom."+c.Key == a.Into {
				if x, err := c.value(v); err == nil && x != nil {
					add[c.Key] = x
				}
			}
		}
	}
	if len(add) == 0 {
		return nil
	}
	_, err = tx.Exec(ctx, "UPDATE contacts SET custom=custom||$3,updated_at=now() WHERE id=$1 AND company_id=$2", contact, company, add)
	return err
}

// ── what an outcome does, for people and for the AI ──

type callOutcome struct {
	company, call, contact, campaign, user int64
	phone, kind, note                      string
	again                                  int
	at                                     time.Time
	robot                                  bool // the AI itself calls again, so no colleague has to
}

func (s *Server) afterOutcome(ctx context.Context, tx pgx.Tx, o *callOutcome) error {
	switch o.kind {
	case "dnc":
		if o.phone != "" {
			if _, err := tx.Exec(ctx, "INSERT INTO dnc(company_id,phone,reason) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", o.company, o.phone, "Asked on call "+strconv.FormatInt(o.call, 10)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "UPDATE campaign_contacts SET status='dnc', result='do not call' WHERE company_id=$3 AND (phone=$1 OR $1=ANY(alts) OR last_call_id=$2) AND status IN ('pending','dialing','done')", o.phone, o.call, o.company); err != nil {
				return err
			}
		}
	case "callback":
		if !o.robot || o.campaign == 0 {
			if _, err := tx.Exec(ctx, "INSERT INTO callbacks(company_id,phone,due_at,contact_id,user_id,note,call_id,queue_id) VALUES($1,$2,$3,$4,$5,$6,$7,CASE WHEN $5::bigint IS NULL THEN (SELECT queue_id FROM campaigns WHERE id=$8) END)", o.company, o.phone, o.at, null(o.contact), null(o.user), o.note, o.call, o.campaign); err != nil {
				return err
			}
			if o.user == 0 { // a colleague calls, so the campaign is done with this person
				return nil
			}
		}
		if o.campaign != 0 {
			if _, err := tx.Exec(ctx, "UPDATE campaign_contacts SET status='pending', next_attempt_at=$3, attempts=greatest(attempts-1,0), result='callback', waits='' WHERE campaign_id=$1 AND last_call_id=$2", o.campaign, o.call, o.at); err != nil {
				return err
			}
		}
	default:
		if o.campaign != 0 && o.again > 0 { // the same person once more, some day
			if _, err := tx.Exec(ctx, "UPDATE campaign_contacts x SET status=CASE WHEN x.attempts>=c.max_attempts THEN 'failed' ELSE 'pending' END, next_attempt_at=now()+make_interval(mins=>$3), waits='' FROM campaigns c WHERE c.id=x.campaign_id AND x.campaign_id=$1 AND x.last_call_id=$2 AND x.status IN ('done','dialing')", o.campaign, o.call, o.again); err != nil {
				return err
			}
		}
	}
	return nil
}

// ── what came out ──

const talksOf = " FROM ai_calls a JOIN calls c ON c.id=a.call_id WHERE a.campaign_id=$1"

// campaignTalks shows what people answered: for each question the numbers, and the last talks.
func (s *Server) campaignTalks(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		var asks []dialAsk
		if err = tx.QueryRow(ctx, "SELECT questions FROM campaigns WHERE id=$1", n).Scan(&asks); err != nil {
			return
		}
		if out["totals"], err = db.One(ctx, tx, "SELECT count(*) AS talks,count(*) FILTER (WHERE a.questions>0) AS spoke,count(*) FILTER (WHERE a.outcome='person') AS person,coalesce(avg(a.seconds) FILTER (WHERE a.questions>0),0)::int AS seconds,coalesce(sum(a.price),0)::float8 AS price,max(a.currency) AS currency,count(*) FILTER (WHERE a.ended_at IS NULL) AS live"+talksOf, n); err != nil {
			return
		}
		l := []M{}
		for _, a := range asks {
			q := M{"name": a.Name, "kind": a.Kind}
			if a.Kind == "number" {
				q["sum"], err = db.One(ctx, tx, "SELECT count(*) AS n,avg((a.replies->>$2)::numeric)::float8 AS avg,min((a.replies->>$2)::numeric)::float8 AS min,max((a.replies->>$2)::numeric)::float8 AS max"+talksOf+" AND jsonb_typeof(a.replies->$2)='number'", n, a.Name)
			} else if a.Kind != "text" {
				q["rows"], err = db.List(ctx, tx, "SELECT CASE a.replies->>$2 WHEN 'true' THEN 'Yes' WHEN 'false' THEN 'No' ELSE a.replies->>$2 END AS name,count(*) AS n"+talksOf+" AND a.replies ? $2 GROUP BY 1 ORDER BY 2 DESC,1 LIMIT 20", n, a.Name)
			} else {
				var k int
				err = tx.QueryRow(ctx, "SELECT count(*)"+talksOf+" AND a.replies ? $2", n, a.Name).Scan(&k)
				q["n"] = k
			}
			if err != nil {
				return
			}
			l = append(l, q)
		}
		out["questions"] = l
		out["rows"], err = db.List(ctx, tx, "SELECT a.id,a.call_id,a.name,a.phone,a.contact_id,a.started_at,a.seconds,a.outcome,a.result,(SELECT kind FROM dispositions d WHERE d.id=c.disposition_id) AS kind,coalesce(nullif(a.note,''),a.summary) AS note,a.replies,a.mood,c.result AS call_result"+talksOf+" ORDER BY a.id DESC LIMIT 50", n)
		return
	})
	return out, err
}

// campaignTalksFile gives all talks of a campaign as a file, one column for each question.
func (s *Server) campaignTalksFile(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "exported", "campaigns", n, nil)
	return fileReply(func(w http.ResponseWriter, r *http.Request) {
		if err := s.tenant(r, id, func(tx pgx.Tx) error { return s.talksFile(w, r, tx, n) }); err != nil {
			slog.Error("answers of a campaign", "campaign", n, "err", err)
		}
	}), nil
}

func (s *Server) talksFile(w http.ResponseWriter, r *http.Request, tx pgx.Tx, n int64) error {
	{
		ctx := r.Context()
		var name, tz string
		var asks []dialAsk
		if err := tx.QueryRow(ctx, "SELECT name,questions,timezone FROM campaigns WHERE id=$1", n).Scan(&name, &asks, &tz); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT to_char(a.started_at AT TIME ZONE $2,'YYYY-MM-DD HH24:MI'),a.name,a.phone,a.result,a.outcome,a.seconds,coalesce(nullif(a.note,''),a.summary),a.replies"+talksOf+" ORDER BY a.id", n, tz)
		if err != nil {
			return err
		}
		defer rows.Close()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="answers.csv"`)
		c := csv.NewWriter(w)
		defer c.Flush()
		w.Write([]byte("\ufeff"))
		head := []string{"Time", "Name", "Phone", "Outcome", "Ended", "Seconds", "Note"}
		for _, a := range asks {
			head = append(head, a.Name)
		}
		c.Write(head)
		for rows.Next() {
			var at, who, phone, result, end, note string
			var secs int
			var got map[string]any
			if err := rows.Scan(&at, &who, &phone, &result, &end, &secs, &note, &got); err != nil {
				return err
			}
			l := []string{at, csvSafe(who), phone, csvSafe(result), map[string]string{"done": "Finished by the AI", "person": "Passed to a person", "left": "They hung up", "fail": "The AI did not work"}[end], strconv.Itoa(secs), csvSafe(note)}
			for _, a := range asks {
				v := got[a.Name]
				if b, ok := v.(bool); ok {
					v = map[bool]string{true: "Yes", false: "No"}[b]
				}
				l = append(l, csvSafe(plain(v)))
			}
			c.Write(l)
		}
		return rows.Err()
	}
}
