package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/haroon218/call-b/internal/db"
	"github.com/haroon218/call-b/internal/provision"
	"github.com/jackc/pgx/v5"
)

// The auto dialer: campaigns, the lists of people that they call, and the rules of the countries.

const (
	// leadAgain starts a person from the beginning.
	leadAgain = "status='pending', attempts=0, turn=0, tally='{}', next_attempt_at=now(), locked_by=NULL, waits=''"
	ofContact = "(SELECT k.%s FROM contacts k WHERE k.id=t.contact_id)"
)

func dialerResources() {
	nextCall := f("next_attempt_at", "Next call", "ts").X("CASE WHEN t.status='pending' AND t.campaign_id IS NOT NULL THEN greatest(t.next_attempt_at,now()) END").L()
	nextCall.Read = false
	define(&Resource{Name: "campaigns", Label: "Campaigns", One: "campaign", Table: "campaigns", View: "campaigns.view", Edit: "campaigns.edit", Search: []string{"name"}, Empty: "Create a campaign, load a list and start dialing.",
		Extra: `(SELECT json_build_object('total',count(*),'pending',count(*) FILTER (WHERE x.status='pending'),'dialing',count(*) FILTER (WHERE x.status='dialing'),'done',count(*) FILTER (WHERE x.status='done'),'failed',count(*) FILTER (WHERE x.status IN ('failed','dnc'))) FROM campaign_contacts x WHERE x.campaign_id=t.id) AS stats,(SELECT count(*) FROM dial_lists x WHERE x.campaign_id=t.id) AS lists`,
		Fields: []Field{f("name", "Name", "text").R().L(), f("mode", "Dialing", "enum").E("preview", "progressive", "power", "predictive", "broadcast", "ai").D("progressive").L(),
			f("status", "Status", "enum").E("draft", "running", "paused", "finished").RO().L(), f("agent_id", "AI agent", "ref").To("phone_agents").When("mode=ai").H("Its voice, knowledge and abilities are set under Phone agents."),
			f("goal", "What the call should reach", "long").When("mode=ai").H("Say it like to a new colleague: why you call, what to offer, and when the call was a success. You can use the columns of your file, for example {{City}}."),
			f("opening", "First words", "long").When("mode=ai").H("Say that an automated assistant calls. Many countries ask for it by law. Leave it empty and the AI finds its own words."),
			f("questions", "What the AI asks", "json").D([]any{}).When("mode=ai").H("The answers are counted, go into a file and, if you like, into the contact."),
			f("queue_id", "Agents from queue", "ref").To("queues").When("mode=preview|progressive|power|predictive|ai").H("With an AI agent: who wants a person goes to this queue."), f("flow_id", "Call flow", "ref").To("flows").When("mode=broadcast"),
			f("dial_ratio", "Calls per free agent", "num").D(1.5).B(1, 10).When("mode=power|predictive"), f("abandon_cap", "Abandon limit (%)", "num").D(3).B(0.1, 20).When("mode=predictive"), f("max_channels", "Most calls at once", "int").D(5).B(1, 500),
			f("priority", "Priority", "int").D(0).B(0, 100).H("When campaigns share agents, the one with the higher number calls first."), f("script", "Agent script", "long").When("mode=preview|progressive|power|predictive"),

			f("window_start", "Call from", "time").D("09:00"), f("window_end", "Call until", "time").D("20:00"), f("days", "Days", "ints").D([]int{1, 2, 3, 4, 5, 6}), f("by_zone", "Use the time where each person lives", "bool").D(true).H("The first digits of a phone number tell its time zone."),
			f("timezone", "Time zone", "text").D("UTC").H("For everybody else, and for the limits of a day."), f("schedule_id", "Only while you are open", "ref").To("schedules").H("Leave it empty to call at any time that is allowed above."), f("start_at", "Begins", "ts"), f("stop_at", "Ends", "ts"),

			f("lead_order", "Who comes first", "enum").E("fewest", "new", "old", "score", "random").D("fewest"), f("fresh_share", "Calls to people who were never called (%)", "int").D(0).B(0, 100).H("0: no fixed part. 70 means that 7 of 10 calls go to new people while there are some."),
			f("mix", "Several lists", "enum").E("together", "order", "share").D("together"), f("keep_open", "Stay on when everybody is called, and wait for new people", "bool").D(false).H("For forms on your website and ads: who comes in is called at once."), f("filter", "Conditions", "json").D([]any{}),

			f("max_attempts", "Tries per person", "int").D(3).B(1, 20), f("max_per_day", "Most calls to one person a day", "int").D(0).B(0, 50).H("0: no limit. All numbers of the person count together."), f("retry_minutes", "Wait between tries (minutes)", "int").D(60).B(1, 20160),
			f("recycle", "Wait by result (minutes)", "json").D(map[string]any{}).H("For example busy after 10, no answer after 120."), f("tries", "Most calls by result", "json").D(map[string]any{}).H("For example stop after 2 answering machines."), f("alt_mode", "Other numbers of the person", "enum").E("off", "next", "after").D("off"),

			f("caller_id", "Caller ID", "phone"), f("callers", "Several caller IDs", "tags").D([]string{}).H("The one with the fewest calls today is used."), f("caller_max", "Most calls a day with one caller ID", "int").D(0).B(0, 100000).H("0: no limit. Numbers that call too much are marked as spam by phone companies."), f("local_presence", "Use the caller ID closest to the customer's number", "bool").D(false),
			f("ring_seconds", "Ring for (seconds)", "int").D(25).B(10, 90), f("amd", "Hang up on answering machines", "bool").D(false), f("machine_audio_id", "Message for answering machines", "ref").To("audio_files").When("amd=true"), f("machine_text", "Words for answering machines", "long").When("mode=ai").H("The AI says this when it notices a recording. Leave it empty to hang up."),
			f("agent_wait_seconds", "Wait for an agent (seconds)", "int").D(10).B(1, 60).When("mode=progressive|power|predictive").H("Then the person hears that nobody is free. The United States ask for 2 seconds: agents must answer at once."), f("abandon_audio_id", "Message when no agent is free", "ref").To("audio_files")},
		Before: campaignRules})
	about := func(col string) string { return fmt.Sprintf(ofContact, col) }
	define(&Resource{Name: "campaign_contacts", Label: "People to call", One: "person", Table: "campaign_contacts", View: "campaigns.view", Edit: "campaigns.edit", Search: []string{"name", "phone"}, Find: []string{"array_to_string(t.alts,' ')"}, Order: "t.id DESC", Empty: "Add a file or contacts to a lead list.",
		Fields: []Field{f("name", "Name", "text").L(), f("phone", "Phone", "phone").R().O().L(), f("list_id", "Lead list", "ref").To("dial_lists").R().O().L(), f("campaign_id", "Campaign", "ref").To("campaigns").RO(), f("alts", "Other numbers", "tags").D([]string{}),
			f("status", "Status", "enum").E("pending", "dialing", "done", "failed", "dnc").D("pending").L(), f("result", "Last result", "text").RO().L(), f("calls", "Calls", "int").RO().L(), f("last_at", "Last call", "ts").RO().L(), nextCall, f("priority", "Priority", "int").D(0).B(-100, 100).H("Higher numbers are called first."),
			f("attempts", "Tries", "int").RO(), f("waits", "Waits because", "enum").E("day", "week", "talking").RO(), f("zone", "Time zone", "text").RO(), f("added_at", "Added", "ts").RO(), f("contact_id", "Contact", "ref").To("contacts").RO(),
			f("city", "City of the contact", "text").X("coalesce(" + about("city") + ",'')").RO(), f("stage", "Stage of the contact", "text").X("coalesce(" + about("status") + ",'')").RO(), f("tags", "Tags of the contact", "tags").X("coalesce(" + about("tags") + ",'{}')").RO(), f("score", "Score of the contact", "int").X("coalesce(" + about("score") + ",0)").RO(), f("owner_id", "Owner of the contact", "ref").To("users").X(about("owner_id")).RO(),
			f("data", "From the file", "json").RO()},
		Before: listPerson})
	define(&Resource{Name: "dial_lists", Label: "Lead lists", One: "lead list", Table: "dial_lists", View: "campaigns.view", Edit: "campaigns.edit", Search: []string{"name", "about"}, Order: "t.created_at DESC,t.id DESC", Empty: "A list of people to call. Add it to a campaign, move it, or switch it off at any time.",
		Extra: `(SELECT json_build_object('total',count(*),'pending',count(*) FILTER (WHERE x.status='pending' AND x.campaign_id IS NOT NULL),'called',count(*) FILTER (WHERE x.calls>0),'done',count(*) FILTER (WHERE x.status='done'),'failed',count(*) FILTER (WHERE x.status IN ('failed','dnc')),'double',count(*) FILTER (WHERE x.campaign_id IS NULL)) FROM campaign_contacts x WHERE x.list_id=t.id) AS stats`,
		Fields: []Field{f("name", "Name", "text").R().L(), f("about", "What it is", "text"), f("campaign_id", "Campaign", "ref").To("campaigns").L(), f("active", "Called", "bool").D(true).L(), f("share", "Share of the calls", "int").D(100).B(0, 100).H("When the campaign shares its calls between lists. 0: only when the others have nobody left."), f("position", "Place in the order", "int").D(0).B(0, 1000).H("When the campaign calls one list after the other."),
			f("expires_on", "Last day", "date").L().H("After this day nobody in this list is called."), f("caller_id", "Own caller ID", "phone"), f("script", "Own script", "long").H("Agents see it in place of the script of the campaign."), f("columns", "Columns", "json").D([]any{}).RO(), f("created_at", "Added", "ts").RO().L()},
		Before: func(h *hook) error {
			if !provision.ValidNumber(h.str("caller_id")) {
				return badField("caller_id", "Enter digits only, with an optional +.")
			}
			return nil
		}, Done: func(h *hook) error { h.S.Hub.ToPerm(h.ID.Company, "campaigns.view", "campaign", M{}); return nil }})
	define(&Resource{Name: "dial_rules", Label: "Calling rules", One: "calling rule", Table: "dial_rules", View: "campaigns.view", Edit: "campaigns.edit", Search: []string{"name"}, Order: "t.name", Empty: "Say when people may be called and how often, for all campaigns together. For example, the United States allow calls from 8 to 21 o’clock where the person lives.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("prefixes", "Numbers that begin with", "tags").D([]string{}).L().H("The country code, for example 1 or 44. Leave it empty for all numbers."), f("window_start", "Call from", "time").D("08:00").L(), f("window_end", "Call until", "time").D("21:00").L().H("In the time zone of the person."), f("days", "Days", "ints").D([]int{1, 2, 3, 4, 5, 6}),
			f("off_days", "Days without calls", "tags").D([]string{}).H("As 12-25 for every year, or 2027-04-05 for one day."), f("max_per_day", "Most calls to one number a day", "int").D(0).B(0, 50).L(), f("max_per_week", "Most calls to one number in 7 days", "int").D(0).B(0, 200).L().H("All campaigns count together. 0: no limit."), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			h.together("dial_rules", "window_start", "window_end")
			if a, b := h.str("window_start"), h.str("window_end"); a != "" && b != "" && a[:min(5, len(a))] >= b[:min(5, len(b))] {
				return badField("window_end", "The end must be after the start.")
			}
			var l []string
			if json.Unmarshal([]byte(first(h.str("prefixes"), "[]")), &l); slices.ContainsFunc(l, func(p string) bool {
				return p == "" || len(p) > 12 || strings.Trim(p, "0123456789") != "" || p[0] == '0'
			}) {
				return badField("prefixes", "Write the country code with digits only, for example 44 and not +44 or 0044.")
			}
			l = nil
			if json.Unmarshal([]byte(first(h.str("off_days"), "[]")), &l); slices.ContainsFunc(l, func(d string) bool { return !isDay(d) }) {
				return badField("off_days", "Write days as 12-25 or 2027-04-05.")
			}
			return nil
		}})
}

func isDay(d string) bool {
	if len(d) == 5 {
		d = "2028-" + d // has a 29 February
	}
	_, err := time.Parse("2006-01-02", d)
	return err == nil
}

// moment reads a time from the panel or from the database.
func moment(s string) time.Time {
	for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07", "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02T15:04"} {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func campaignRules(h *hook) error {
	if h.str("mode") == "ai" && !h.ID.moduleOn("ai") {
		return badField("mode", "The AI assistant is not part of your plan.")
	}
	h.together("campaigns", "mode", "agent_id", "flow_id", "queue_id")
	if h.New || h.str("mode") != "" {
		if h.str("mode") == "ai" {
			var ok bool
			if h.Tx.QueryRow(h.R.Context(), "SELECT true FROM ai_agents WHERE id=$1 AND kind='phone'", null(atoi(h.str("agent_id")))).Scan(&ok); !ok {
				return badField("agent_id", "Choose the AI agent that calls.")
			}
		}
		if h.str("mode") == "broadcast" && h.str("flow_id") == "" {
			return badField("flow_id", "A broadcast needs a call flow to play.")
		}
		if h.str("mode") != "broadcast" && h.str("mode") != "ai" && h.str("queue_id") == "" {
			return badField("queue_id", "Choose the queue whose agents take these calls.")
		}
	}
	if !provision.ValidNumber(h.str("caller_id")) {
		return badField("caller_id", "Enter digits only, with an optional +.")
	}
	if v, ok := h.Vals["callers"].(string); ok {
		var l []string
		if json.Unmarshal([]byte(v), &l); slices.ContainsFunc(l, func(x string) bool { return x == "" || !provision.ValidNumber(x) }) {
			return badField("callers", "Enter digits only, with an optional +.")
		}
	}
	if err := questionRules(h); err != nil {
		return err
	}
	for _, k := range []string{"recycle", "tries"} {
		if v, ok := h.Vals[k].(string); ok {
			var m map[string]int
			if json.Unmarshal([]byte(v), &m) != nil || len(m) > 20 {
				return badField(k, "Give a whole number for each result.")
			}
			for _, n := range m {
				if n < 0 || n > 100000 {
					return badField(k, "This number is too small or too large.")
				}
			}
		}
	}
	if v, ok := h.Vals["filter"].(string); ok {
		if _, _, err := h.S.LeadFilter(h.R.Context(), h.ID.Company, json.RawMessage(v), 1); err != nil {
			return badField("filter", explain(err).Message)
		}
	}
	h.together("campaigns", "start_at", "stop_at")
	if a, b := h.str("start_at"), h.str("stop_at"); a != "" && b != "" && !moment(a).Before(moment(b)) {
		return badField("stop_at", "The end must be after the start.")
	}
	return validTZ(h)
}

// listPerson checks a person that is added or changed by hand.
func listPerson(h *hook) error {
	cc := h.S.country(h)
	if v, ok := h.Vals["phone"].(string); ok && h.New {
		if v = NormPhone(v, cc); len(v) < 5 || len(v) > 20 {
			return badField("phone", "This is not a phone number.")
		}
		h.Vals["phone"] = v
	}
	if v, ok := h.Vals["alts"].(string); ok {
		var l []string
		json.Unmarshal([]byte(v), &l)
		out := []string{}
		for _, x := range l {
			if x = NormPhone(x, cc); len(x) < 5 || len(x) > 20 {
				return badField("alts", "One of these is not a phone number.")
			}
			if !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
		if len(out) > 9 {
			return badField("alts", "Nine other numbers are enough.")
		}
		j, _ := json.Marshal(out)
		h.Vals["alts"] = string(j)
		if !h.New {
			h.Tx.Exec(h.R.Context(), "UPDATE campaign_contacts SET turn=0,zone=NULL WHERE id=$1", h.Row)
		}
	}
	if st, ok := h.Vals["status"].(string); ok && !h.New {
		if st == "dialing" {
			return badField("status", "Only the dialer can say this.")
		}
		var now string
		h.Tx.QueryRow(h.R.Context(), "SELECT status FROM campaign_contacts WHERE id=$1 FOR UPDATE", h.Row).Scan(&now)
		if now == "dialing" {
			return conflict("This person is on a call right now.")
		}
		if st == "pending" && now != "pending" {
			if _, err := h.Tx.Exec(h.R.Context(), "UPDATE campaign_contacts SET "+leadAgain+" WHERE id=$1", h.Row); err != nil {
				return err
			}
		}
	} else if ok {
		h.Vals["status"] = "pending"
	}
	return nil
}

// LeadFilter turns the conditions of a campaign into SQL on campaign_contacts t. The first value is number from.
func (s *Server) LeadFilter(ctx context.Context, company int64, conds json.RawMessage, from int) (string, []any, error) {
	l, err := parseConds(string(conds))
	if err != nil || len(l) == 0 {
		return "", nil, err
	}
	args := []any{}
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(from+len(args)-1) }
	parts, err := resources["campaign_contacts"].filter(l, nil, 0, s.zone(ctx, company), arg)
	if err != nil || len(parts) == 0 {
		return "", nil, err
	}
	return "coalesce(" + strings.Join(parts, " AND ") + ",false)", args, nil
}

func (s *Server) dialerRoutes() {
	h := s.handle
	h("POST /api/campaigns/{id}/import", "campaigns.edit", s.campaignImport)
	h("POST /api/lead-lists/{id}/import", "campaigns.edit", s.listImport)
	h("POST /api/lead-lists/{id}/fill", "campaigns.edit", s.listFill)
	h("POST /api/lead-lists/{id}/again", "campaigns.edit", s.listAgain)
	h("GET /api/lead-lists/{id}/stats", "campaigns.view", s.listStats)
	h("POST /api/dnc/import", "campaigns.edit", s.dncImport)
	h("GET /api/campaigns/{id}/state", "campaigns.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		out, err := s.PBX.CampaignState(id.Company, n)
		if err != nil {
			return nil, err
		}
		err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
			if out["lists"], err = db.List(r.Context(), tx, "SELECT t.id,t.name,t.active,t.share,t.position,t.expires_on,t.columns,"+resources["dial_lists"].Extra+" FROM dial_lists t WHERE t.campaign_id=$1 ORDER BY t.position,t.id", n); err != nil {
				return
			}
			// What the imported files know about people, to use in conditions.
			out["columns"], err = db.List(r.Context(), tx, "SELECT c->>'name' AS name,bool_and(c->>'kind'='number') AS number FROM dial_lists t,jsonb_array_elements(t.columns) c WHERE t.campaign_id=$1 GROUP BY 1 ORDER BY 1 LIMIT 100", n)
			return
		})
		return out, err
	})
	h("GET /api/campaigns/{id}/talks", "campaigns.view", s.campaignTalks)
	h("GET /api/campaigns/{id}/talks.csv", "campaigns.view", s.campaignTalksFile)
	h("POST /api/campaigns/{id}/people", "campaigns.view", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ Filter json.RawMessage }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		fit, all, err := s.PBX.LeadPeople(id.Company, n, in.Filter)
		return M{"fit": fit, "all": all}, err
	})
	h("POST /api/campaigns/{id}/test", "campaigns.edit", func(r *http.Request, id *Ident) (any, error) {
		n, err := pathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct{ Phone, Name string }
		if err = body(r, &in); err != nil {
			return nil, err
		}
		if !id.moduleOn("dialer") {
			return nil, forbidden()
		}
		phone := NormPhone(in.Phone, s.countryOf(r.Context(), id.Company))
		if len(phone) < 5 {
			return nil, badField("phone", "Enter the number that should ring.")
		}
		if err = s.PBX.TestCampaign(id.Company, n, phone, cutRunes(in.Name, 80)); err != nil {
			return nil, s.pbxErr(err)
		}
		s.audit(r, id, "tested", "campaigns", n, nil)
		return M{"phone": phone}, nil
	})
	h("POST /api/contacts/to-list", "campaigns.edit", s.contactsToList)
}

// ── files and contacts into a list ──

type loader struct {
	erased          []string // marks of people who asked to be deleted
	tx              pgx.Tx
	company         int64
	list            int64
	skip            string // who stays out: "" already in this campaign, any: in any campaign, called: called in the last days
	days            int
	Added, Wrong    int
	Double, Blocked int
	Other           int
}

func (l *loader) put(ctx context.Context, phone string, alts []string, name string, contact *int64, data []byte) error {
	if len(phone) < 5 || len(phone) > 20 {
		l.Wrong++
		return nil
	}
	clean := []string{}
	for _, a := range alts {
		if len(a) >= 5 && len(a) <= 20 && a != phone && !slices.Contains(clean, a) {
			clean = append(clean, a)
		}
	}
	out := false
	switch l.skip {
	case "any":
		l.tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM campaign_contacts WHERE company_id=$1 AND phone=$2 AND list_id<>$3)", l.company, phone, l.list).Scan(&out)
	case "called":
		l.tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM calls WHERE company_id=$1 AND to_number=$2 AND campaign_id IS NOT NULL AND started_at>now()-make_interval(days=>$3))", l.company, phone, l.days).Scan(&out)
	}
	if out {
		l.Other++
		return nil
	}
	var no bool
	if l.tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM dnc WHERE phone=$1)", phone).Scan(&no); no {
		l.Blocked++
		return nil
	}
	tag, err := l.tx.Exec(ctx, "INSERT INTO campaign_contacts(company_id,list_id,contact_id,name,phone,alts,data) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING", l.company, l.list, contact, cutRunes(name, 200), phone, clean, data)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		l.Double++
	} else {
		l.Added++
	}
	return nil
}

func (l *loader) reply() M {
	notes := []string{}
	for _, x := range []struct {
		n    int
		text string
	}{{l.Double, "in this campaign already"}, {l.Other, map[string]string{"any": "in another list already", "called": "called not long ago"}[l.skip]}, {l.Blocked, "on the do-not-call list"}, {len(l.erased), "asked to be deleted"}, {l.Wrong, "without a right phone number"}} {
		if x.n > 0 {
			notes = append(notes, fmt.Sprintf("%d left out: %s.", x.n, x.text))
		}
	}
	return M{"added": l.Added, "problems": notes, "double": l.Double, "other": l.Other, "blocked": l.Blocked, "wrong": l.Wrong, "list_id": l.list}
}

type listReq struct {
	importReq
	List string `json:"list"` // name of a new list
	Skip string `json:"skip"`
	Days int    `json:"days"`
}

func (s *Server) campaignImport(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.loadFile(r, id, n, 0)
}

func (s *Server) listImport(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return s.loadFile(r, id, 0, n)
}

func (s *Server) loadFile(r *http.Request, id *Ident, campaign, list int64) (any, error) {
	in := &listReq{}
	if err := bigBody(r, in); err != nil {
		return nil, err
	}
	if in.Map["phone"] == "" {
		return nil, badField("map", "Choose the column with the phone number.")
	}
	cc := s.countryOf(r.Context(), id.Company)
	asked, err := s.erasedBefore(r.Context(), id.Company)
	if err != nil {
		return nil, err
	}
	l := &loader{company: id.Company, list: list, skip: in.Skip, days: min(max(in.Days, 1), 3650)}
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		l.tx = tx
		if err := l.open(ctx, campaign, strings.TrimSpace(in.List)); err != nil {
			return err
		}
		used := map[string]bool{}
		for _, h := range in.Map {
			used[h] = true
		}
		kinds, order := map[string]string{}, []string{}
		err := readCSV(in.CSV, func(get func(string) string, rest map[string]string) error {
			at := func(k string) string {
				if h := in.Map[k]; h != "" {
					return get(h)
				}
				return ""
			}
			phone, name := NormPhone(at("phone"), cc), at("name")
			alts := []string{NormPhone(at("phone_2"), cc), NormPhone(at("phone_3"), cc)}
			if phone == "" && len(alts[0]) >= 5 {
				phone = alts[0]
			}
			if !in.Erased && asked(phone, "") {
				l.erased = append(l.erased, s.mark(id.Company, phone))
				return nil
			}
			for h, v := range rest {
				if h == "" || v == "" || used[h] {
					continue
				}
				_, bad := strconv.ParseFloat(v, 64)
				if kinds[h] == "" {
					order = append(order, h)
				}
				if bad != nil || len(v) > 15 || kinds[h] == "text" {
					kinds[h] = "text"
				} else {
					kinds[h] = "number"
				}
			}
			for h := range used { // these have their own place
				delete(rest, h)
			}
			data, _ := json.Marshal(rest)
			var contact *int64
			if phone != "" {
				var c int64
				if tx.QueryRow(ctx, "SELECT id FROM contacts WHERE id=find_contact($1,$2)", id.Company, phone).Scan(&c) == nil {
					contact = &c
				} else if in.Also {
					if err := tx.QueryRow(ctx, "INSERT INTO contacts(company_id,name,phone,phone_norm,alt_phone,source,tags) VALUES($1,$2,$3,$3,$4,'import',$5) RETURNING id", id.Company, first(name, phone), phone, alts[0], tagList(in.Tag)).Scan(&c); err != nil {
						return err
					}
					contact = &c
				}
			}
			return l.put(ctx, phone, alts, name, contact, data)
		})
		if err != nil {
			return err
		}
		slices.Sort(order)
		cols := []M{}
		for _, h := range order {
			if len(cols) < 60 && len(h) <= 80 {
				cols = append(cols, M{"name": h, "kind": kinds[h]})
			}
		}
		j, _ := json.Marshal(cols)
		_, err = tx.Exec(ctx, "UPDATE dial_lists SET columns=columns||(SELECT coalesce(jsonb_agg(c),'[]') FROM jsonb_array_elements($2::jsonb) c WHERE NOT EXISTS (SELECT 1 FROM jsonb_array_elements(dial_lists.columns) d WHERE d->>'name'=c->>'name')) WHERE id=$1", l.list, string(j))
		return err
	})
	if err != nil {
		return nil, err
	}
	s.cameBack(r.Context(), id.Company, l.erased)
	s.audit(r, id, "imported", "dial_lists", l.list, M{"added": l.Added})
	s.Hub.ToPerm(id.Company, "campaigns.view", "campaign", M{"id": campaign})
	return l.reply(), nil
}

// open finds the list that people go into: this one, a new one, or the main list of the campaign.
func (l *loader) open(ctx context.Context, campaign int64, name string) error {
	if l.list != 0 {
		var ok bool
		return l.tx.QueryRow(ctx, "SELECT true FROM dial_lists WHERE id=$1", l.list).Scan(&ok)
	}
	var title string
	if err := l.tx.QueryRow(ctx, "SELECT name FROM campaigns WHERE id=$1", campaign).Scan(&title); err != nil {
		return err
	}
	if name == "" {
		err := l.tx.QueryRow(ctx, "SELECT id FROM dial_lists WHERE campaign_id=$1 AND main ORDER BY id LIMIT 1", campaign).Scan(&l.list)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return l.tx.QueryRow(ctx, "INSERT INTO dial_lists(company_id,campaign_id,name,main,position) SELECT $1,$2,$3,$4,coalesce(max(position),0)+1 FROM dial_lists WHERE campaign_id=$2 RETURNING id", l.company, campaign, cutRunes(first(name, title+" list"), 80), name == "").Scan(&l.list)
}

func tagList(t string) []string {
	if t = strings.TrimSpace(t); t == "" {
		return []string{}
	}
	return []string{cutRunes(t, 60)}
}

// listFill adds everybody from the contacts who fits the conditions.
func (s *Server) listFill(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Conds []cond
		Skip  string
		Days  int
		Count bool // only tell how many
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	if !id.Can("contacts.view") {
		return nil, forbidden()
	}
	own, err := s.customFields(r.Context(), s.DB.Sys, id.Company)
	if err != nil {
		return nil, err
	}
	args := []any{}
	parts, err := resources["contacts"].filter(in.Conds, own, id.User, s.zone(r.Context(), id.Company), func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) })
	if err != nil {
		return nil, err
	}
	where := " FROM contacts t WHERE " + strings.Join(append(parts, "t.phone_norm<>''"), " AND ")
	if in.Count {
		var k int
		err = s.tenant(r, id, func(tx pgx.Tx) error { return tx.QueryRow(r.Context(), "SELECT count(*)"+where, args...).Scan(&k) })
		return M{"people": k}, err
	}
	l := &loader{company: id.Company, list: n, skip: in.Skip, days: min(max(in.Days, 1), 3650)}
	err = s.fromContacts(r, id, l, where, args)
	if err != nil {
		return nil, err
	}
	return l.reply(), nil
}

func (s *Server) fromContacts(r *http.Request, id *Ident, l *loader, where string, args []any) error {
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		ctx := r.Context()
		l.tx = tx
		if err := l.open(ctx, 0, ""); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT t.id,t.name,t.phone_norm"+where+" ORDER BY t.id LIMIT 100000", args...)
		if err != nil {
			return err
		}
		type p struct {
			ID          int64
			Name, Phone string
		}
		ps, err := pgx.CollectRows(rows, pgx.RowToStructByPos[p])
		if err != nil {
			return err
		}
		for _, x := range ps { // the second number comes from the contact by itself
			if err := l.put(ctx, x.Phone, nil, x.Name, &x.ID, []byte("{}")); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.audit(r, id, "filled", "dial_lists", l.list, M{"added": l.Added})
		s.Hub.ToPerm(id.Company, "campaigns.view", "campaign", M{})
	}
	return err
}

// contactsToList adds the chosen lines of the contact list.
func (s *Server) contactsToList(r *http.Request, id *Ident) (any, error) {
	var in struct {
		picked
		List int64 `json:"list_id"`
	}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	if !id.Can("contacts.view") {
		return nil, forbidden()
	}
	if in.List == 0 {
		return nil, badField("list_id", "Choose a lead list.")
	}
	ids, err := s.pick(r, id, resources["contacts"], &in.picked)
	if err != nil {
		return nil, err
	}
	l := &loader{company: id.Company, list: in.List}
	var none int
	if err = s.tenant(r, id, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), "SELECT count(*) FROM contacts WHERE id=ANY($1) AND phone_norm=''", ids).Scan(&none)
	}); err != nil {
		return nil, err
	}
	if err = s.fromContacts(r, id, l, " FROM contacts t WHERE t.id=ANY($1) AND t.phone_norm<>''", []any{ids}); err != nil {
		return nil, err
	}
	l.Wrong += none
	return l.reply(), nil
}

// listAgain calls people of a list once more: those who were not reached, those with certain results, or everybody.
func (s *Server) listAgain(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Who     string
		Results []string
	}
	if err = body(r, &in); err != nil {
		return nil, err
	}
	where, args := " AND x.status='failed'", []any{n}
	switch in.Who {
	case "", "missed":
	case "all":
		where = " AND x.status IN ('failed','done')"
	case "results":
		if len(in.Results) == 0 {
			return nil, badField("results", "Choose at least one result.")
		}
		where, args = " AND x.status IN ('failed','done') AND (x.result=ANY($2) OR (SELECT d.name FROM calls c JOIN dispositions d ON d.id=c.disposition_id WHERE c.id=x.last_call_id)=ANY($2))", append(args, in.Results)
	default:
		return nil, badField("who", "Choose who is called again.")
	}
	var k int64
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), "UPDATE campaign_contacts x SET "+leadAgain+" WHERE x.list_id=$1"+where, args...)
		k = tag.RowsAffected()
		return err
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "restarted", "dial_lists", n, M{"people": k})
	s.Hub.ToPerm(id.Company, "campaigns.view", "campaign", M{})
	return M{"people": k}, nil
}

func (s *Server) listStats(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	out := M{}
	err = s.tenant(r, id, func(tx pgx.Tx) (err error) {
		ctx := r.Context()
		if out["list"], err = db.One(ctx, tx, resources["dial_lists"].selectSQL()+" WHERE t.id=$1", n); err != nil {
			return
		}
		if out["totals"], err = db.One(ctx, tx, `SELECT count(*) AS calls,count(*) FILTER (WHERE c.result IN ('answered','abandoned','ivr','ai')) AS people,count(c.connected_at) AS talks,count(*) FILTER (WHERE d.kind='success') AS wins,coalesce(sum(c.talk_seconds),0) AS talk,
			coalesce((SELECT sum(g.price) FROM call_charges g JOIN calls k ON k.id=g.call_id WHERE k.list_id=$1 AND g.status='done'),0)::float8 AS cost FROM calls c LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE c.list_id=$1`, n); err != nil {
			return
		}
		// What people ended with: the outcome that the agent chose, or the result of the last call.
		out["results"], err = db.List(ctx, tx, `SELECT coalesce(d.name,nullif(x.result,'')) AS name,d.id IS NOT NULL AS outcome,count(*) AS n FROM campaign_contacts x LEFT JOIN calls c ON c.id=x.last_call_id LEFT JOIN dispositions d ON d.id=c.disposition_id WHERE x.list_id=$1 AND x.calls>0 AND x.status<>'dialing' GROUP BY 1,2 HAVING coalesce(d.name,nullif(x.result,'')) IS NOT NULL ORDER BY 3 DESC LIMIT 30`, n)
		return
	})
	return out, err
}

// dncImport reads a file with numbers that nobody may call.
func (s *Server) dncImport(r *http.Request, id *Ident) (any, error) {
	in, err := importBody(r)
	if err != nil {
		return nil, err
	}
	if in.Map["phone"] == "" {
		return nil, badField("map", "Choose the column with the phone number.")
	}
	cc := s.countryOf(r.Context(), id.Company)
	added, double, wrong := 0, 0, 0
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		return readCSV(in.CSV, func(get func(string) string, _ map[string]string) error {
			phone, why := NormPhone(get(in.Map["phone"]), cc), "From a file"
			if h := in.Map["reason"]; h != "" && get(h) != "" {
				why = cutRunes(get(h), 200)
			}
			if len(phone) < 5 || len(phone) > 20 {
				wrong++
				return nil
			}
			tag, err := tx.Exec(r.Context(), "INSERT INTO dnc(company_id,phone,reason) VALUES($1,$2,$3) ON CONFLICT DO NOTHING", id.Company, phone, why)
			if err == nil && tag.RowsAffected() == 0 {
				double++
			} else if err == nil {
				added++
			}
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "imported", "dnc", "", M{"added": added})
	notes := []string{}
	if double > 0 {
		notes = append(notes, fmt.Sprintf("%d were on the list already.", double))
	}
	if wrong > 0 {
		notes = append(notes, fmt.Sprintf("%d lines have no right phone number.", wrong))
	}
	return M{"added": added, "problems": notes}, nil
}
