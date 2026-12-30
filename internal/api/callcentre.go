package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/haroon218/call-b/internal/db"
	"github.com/jackc/pgx/v5"
)

// Ring groups, blocked callers, the phone book, forwarding, callbacks and missed calls.

func callbackBefore(h *hook) error {
	if v, ok := h.Vals["phone"].(string); ok {
		if v = NormPhone(v, h.S.country(h)); len(v) < 5 {
			return badField("phone", "Enter a phone number.")
		}
		h.Vals["phone"] = v
	}
	if h.New && h.str("queue_id") == "" && h.str("user_id") == "" {
		return badField("user_id", "Choose the person or the queue that calls back.")
	}
	return nil
}

// numberFree checks a number that colleagues dial. Extensions, queues, ring groups and conference rooms share them.
func numberFree(h *hook, table, n string) error {
	if !regexp.MustCompile(`^[1-9][0-9]{1,5}$`).MatchString(n) {
		return badField("number", "Use 2 to 6 digits that do not start with 0.")
	}
	for t, what := range map[string]string{"extensions": "an extension", "queues": "a queue", "ring_groups": "a ring group", "conference_rooms": "a conference room", "ai_agents": "an AI agent"} {
		var used bool
		h.Tx.QueryRow(h.R.Context(), "SELECT exists(SELECT 1 FROM "+t+" WHERE number=$1 AND NOT ($2 AND id=$3))", n, t == table, h.Row).Scan(&used)
		if used {
			return badField("number", n+" is already the number of "+what+".")
		}
	}
	return nil
}

func callcentreResources() {
	define(&Resource{Name: "conference_rooms", Module: "calls", Label: "Conference rooms", One: "conference room", Table: "conference_rooms", View: "queues.view", Edit: "callcentre.edit", Search: []string{"name", "number"}, Order: "t.name", Empty: "Colleagues and customers call one number and talk together.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("number", "Internal number", "text").L().H("2 to 6 digits, for example 800. Colleagues dial it. A phone number can lead here too, on the page Numbers."), f("pin", "Code for callers from outside", "text").H("3 to 10 digits. Empty: anyone who calls the phone number gets in."),
			f("max_people", "Most people at once", "int").D(20).B(2, 100).L(), f("record_calls", "Record every conference", "bool").D(false), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v := h.str("number"); v != "" {
				if err := numberFree(h, "conference_rooms", v); err != nil {
					return err
				}
			}
			if v := h.str("pin"); v != "" && !regexp.MustCompile(`^[0-9]{3,10}$`).MatchString(v) {
				return badField("pin", "Use 3 to 10 digits.")
			}
			return nil
		},
		Remove: func(h *hook) error {
			var n int
			h.Tx.QueryRow(h.R.Context(), "SELECT count(*) FROM numbers WHERE dest_type='room' AND dest_id=$1", h.Row).Scan(&n)
			if n > 0 {
				return conflict("A phone number leads to this room. Send it somewhere else first.")
			}
			return nil
		}})
	define(&Resource{Name: "ring_groups", Module: "calls", Label: "Ring groups", One: "ring group", Table: "ring_groups", View: "queues.view", Edit: "callcentre.edit", Search: []string{"name", "number"}, Order: "t.name", Empty: "Ring several people with one number, for example the front desk. For waiting lines with music and statistics use a queue.",
		Extra: "(SELECT count(*) FROM ring_group_members m WHERE m.group_id=t.id) AS people",
		Fields: []Field{f("name", "Name", "text").R().L(), f("number", "Internal number", "text").L().H("2 to 6 digits, for example 600. Colleagues dial it."), f("strategy", "Phones ring", "enum").E("all", "order", "random").D("all").L().H("all: together. order: one after the other. random: one after the other in a random order."),
			f("ring_seconds", "Ring for (seconds)", "int").D(20).B(5, 120).L(), f("record_calls", "Record calls", "bool").D(true), f("else_type", "When nobody answers", "enum").E("queue", "extension", "flow", "group", "ai", "number").H("Empty: the caller hears that nobody is available."),
			f("else_id", "Go to", "int").When("else_type=queue|extension|flow|group|ai"), f("else_number", "Call this number", "phone").When("else_type=number"), f("notify_emails", "Email these people about missed calls and voicemail", "tags").D([]string{}).H("One address each. Empty: nobody."), f("enabled", "Enabled", "bool").D(true).L()},
		Before: func(h *hook) error {
			if err := emailList(h, "notify_emails"); err != nil {
				return err
			}
			ctx := h.R.Context()
			if v, ok := h.Vals["number"].(string); ok && v != "" {
				if err := numberFree(h, "ring_groups", v); err != nil {
					return err
				}
			} else if ok {
				h.Vals["number"] = nil
			}
			h.together("ring_groups", "else_type", "else_id", "else_number")
			t := h.str("else_type")
			if tbl := map[string]string{"queue": "queues", "extension": "extensions", "flow": "flows", "group": "ring_groups", "ai": phoneAgents}[t]; tbl != "" {
				var there bool
				if h.Tx.QueryRow(ctx, "SELECT true FROM "+tbl+" WHERE id=$1::text::bigint AND ($2::text<>'ring_groups' OR id<>$3)", h.str("else_id"), tbl, h.Row).Scan(&there); !there {
					return badField("else_id", "Choose where the call goes when nobody answers.")
				}
			}
			if t == "number" && h.S.PBX != nil {
				if err := h.S.PBX.CheckForward(h.ID.Company, 0, cleanNumber(h.str("else_number"))); err != nil || h.str("else_number") == "" {
					return badField("else_number", "This number cannot be called.")
				}
				h.Vals["else_number"] = cleanNumber(h.str("else_number"))
			}
			return nil
		}})
	define(&Resource{Name: "ring_group_members", Module: "calls", Label: "Phones", One: "phone", Table: "ring_group_members", View: "queues.view", Edit: "callcentre.edit", Order: "t.position,t.id", Empty: "No phone rings yet.",
		Fields: []Field{f("group_id", "Ring group", "ref").To("ring_groups").R().O(), f("extension_id", "Extension", "ref").To("extensions").R().O().L(), f("position", "Order", "int").D(1).B(1, 100).L()}})
	define(&Resource{Name: "blocked_numbers", Module: "calls", Label: "Blocked callers", One: "blocked caller", Table: "blocked_numbers", View: "queues.view", Edit: "callcentre.edit", Search: []string{"phone", "reason"}, Empty: "Nobody is blocked.",
		Fields: []Field{f("phone", "Number", "text").R().L().H("A number, the beginning of numbers with a star such as 92300*, or the word anonymous for hidden callers."), f("action", "The caller", "enum").E("reject", "busy", "message").D("reject").L().H("reject: the call is refused. busy: hears the busy tone. message: hears that calls are not taken."),
			f("reason", "Reason", "text").L(), f("hits", "Calls stopped", "int").RO().L(), f("last_at", "Last call", "ts").RO().L()},
		Before: func(h *hook) error {
			v, ok := h.Vals["phone"].(string)
			if !ok {
				return nil
			}
			if strings.EqualFold(v, "anonymous") {
				h.Vals["phone"] = "anonymous"
				return nil
			}
			star := strings.HasSuffix(v, "*")
			n := NormPhone(strings.TrimSuffix(v, "*"), h.S.country(h))
			if star {
				n = digitsOnly.ReplaceAllString(v, "") + "*"
			}
			if len(n) < 3 {
				return badField("phone", "Enter at least 3 digits.")
			}
			h.Vals["phone"] = n
			return nil
		}})
	define(&Resource{Name: "phonebook", Module: "calls", Label: "Phone book", One: "entry", Table: "phonebook", View: "", Edit: "callcentre.edit", Search: []string{"name", "phone", "code"}, Order: "t.name", Empty: "Numbers that everybody needs: suppliers, couriers, the building. People find them in the dialer.",
		Fields: []Field{f("name", "Name", "text").R().L(), f("phone", "Number", "phone").R().L(), f("code", "Short code", "text").L().H("Up to 3 digits, 0 to 6 first. With 21, dialing *21 calls this number."), f("note", "Note", "text").L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["phone"].(string); ok {
				if v = cleanNumber(v); len(v) < 2 {
					return badField("phone", "Enter a phone number.")
				}
				h.Vals["phone"] = v
			}
			if v, ok := h.Vals["code"].(string); ok {
				if v = strings.TrimPrefix(v, "*"); v == "" {
					h.Vals["code"] = nil
				} else if !regexp.MustCompile(`^[0-6][0-9]{0,2}$`).MatchString(v) {
					return badField("code", "Use up to 3 digits. The first must be 0 to 6.")
				} else {
					h.Vals["code"] = v
				}
			}
			return nil
		}})
	x := resources["extensions"]
	x.Fields = append(x.Fields, f("dnd", "Do not disturb", "bool").D(false), f("fwd_always", "Forward all calls to", "phone").H("An extension, a queue, a ring group or an outside number."), f("fwd_busy", "Forward when busy to", "phone"), f("fwd_no_answer", "Forward when nobody answers to", "phone"),
		f("fwd_offline", "Forward when the phone is not connected to", "phone"), f("also_ring", "Ring this phone at the same time", "phone").H("For example a mobile. The person presses 1 to take the call."))
	before := x.Before
	x.Before = func(h *hook) error {
		if err := h.S.forwardCheck(h.ID.Company, h.Row, h.Vals); err != nil {
			return err
		}
		return before(h)
	}
}

var forwardKeys = []string{"fwd_always", "fwd_busy", "fwd_no_answer", "fwd_offline", "also_ring"}

func (s *Server) forwardCheck(company, ext int64, v map[string]any) error {
	for _, k := range forwardKeys {
		n, ok := v[k].(string)
		if !ok {
			continue
		}
		n = cleanNumber(n)
		v[k] = n
		if n == "" || s.PBX == nil {
			continue
		}
		if k == "also_ring" && len(n) < 7 {
			return badField(k, "Enter an outside number.")
		}
		if err := s.PBX.CheckForward(company, ext, n); err != nil {
			return badField(k, err.Error())
		}
	}
	return nil
}

// forwarding lets people change what happens with their own calls.
func (s *Server) forwarding(r *http.Request, id *Ident) (any, error) {
	in := map[string]any{}
	if err := body(r, &in); err != nil {
		return nil, err
	}
	var ext int64
	if s.DB.Sys.QueryRow(r.Context(), "SELECT id FROM extensions WHERE user_id=$1 AND company_id=$2", id.User, id.Company).Scan(&ext) != nil {
		return nil, &Err{404, "no_extension", "You have no extension yet. Ask an administrator to add one.", ""}
	}
	if err := s.forwardCheck(id.Company, ext, in); err != nil {
		return nil, err
	}
	err := s.tenant(r, id, func(tx pgx.Tx) error {
		if v, ok := in["dnd"].(bool); ok {
			if _, err := tx.Exec(r.Context(), "UPDATE extensions SET dnd=$2 WHERE id=$1", ext, v); err != nil {
				return err
			}
		}
		for _, k := range forwardKeys {
			if v, ok := in[k].(string); ok {
				if _, err := tx.Exec(r.Context(), "UPDATE extensions SET "+k+"=$2 WHERE id=$1", ext, v); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.audit(r, id, "changed", "own forwarding", ext, in)
	s.Hub.ToUser(id.User, "forwarding", M{})
	return nil, nil
}

// missed lists callers that nobody spoke with, one line for each, and whether they were called back since.
func (s *Server) missed(r *http.Request, id *Ident) (any, error) {
	days := map[string]int{"today": 1, "30d": 30}[r.URL.Query().Get("range")]
	if days == 0 {
		days = 7
	}
	var rows json.RawMessage
	err := s.tenant(r, id, func(tx pgx.Tx) (err error) {
		rows, err = db.List(r.Context(), tx, `WITH m AS (SELECT CASE WHEN from_number='anonymous' THEN '' ELSE from_number END AS phone,(array_agg(via ORDER BY id DESC))[1] AS via,count(*) AS n,max(started_at) AS last_at,max(id) AS call_id,max(contact_id) AS contact_id,(array_agg(CASE WHEN via='whatsapp' THEN conversation_id END ORDER BY id DESC))[1] AS conversation_id FROM calls WHERE direction='inbound' AND connected_at IS NULL AND ended_at IS NOT NULL AND result NOT IN ('blocked','answered') AND (from_number<>'anonymous' OR contact_id IS NOT NULL AND via='web') AND started_at>now()-make_interval(days=>$1) GROUP BY from_number,CASE WHEN from_number='anonymous' THEN contact_id END)
			SELECT m.*,k.name,(SELECT q.name FROM calls c JOIN queues q ON q.id=c.queue_id WHERE c.id=m.call_id) AS queue,(SELECT result FROM calls c WHERE c.id=m.call_id) AS result,
			(SELECT min(c.started_at) FROM calls c WHERE c.started_at>m.last_at AND c.connected_at IS NOT NULL AND (c.to_number=m.phone OR c.from_number=m.phone OR (m.contact_id IS NOT NULL AND c.contact_id=m.contact_id))) AS spoken_at,
			(SELECT min(b.due_at) FROM callbacks b WHERE b.phone=m.phone AND b.status='pending') AS planned_at
			FROM m LEFT JOIN contacts k ON k.id=m.contact_id ORDER BY (SELECT 1 FROM calls c WHERE c.started_at>m.last_at AND c.connected_at IS NOT NULL AND (c.to_number=m.phone OR c.from_number=m.phone) LIMIT 1) NULLS FIRST,m.last_at DESC LIMIT 300`, days)
		return
	})
	return M{"rows": rows}, err
}
