package api

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/haroon218/call-b/internal/pbx"
)

// Links at a call open another system (an ERP, a shop's admin, a booking tool) with the customer of the call already looked up.

var linkHole = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)
var linkWords = []string{"phone", "digits", "name", "first_name", "last_name", "email", "organization", "contact_id", "call_id", "queue", "number", "direction", "agent", "agent_email", "order"}

func init() {
	define(&Resource{Name: "call_links", Label: "Links at a call", One: "link", Table: "call_links", Module: "calls|dialer", View: "settings.edit", Edit: "settings.edit", Search: []string{"name", "url"}, Order: "t.position,t.id",
		Empty: "Open your own system with the right customer as soon as a call arrives.",
		Fields: []Field{f("name", "Name", "text").R().L().B(1, 60).H("Agents see it on the button, for example “Open in the ERP”."),
			f("url", "Address", "long").R().L().H("Where {{phone}} stands, the number of the customer goes in. There are also " + linkHoles(linkWords[1:]) + ", your own contact fields as {{own.key}}, and everything a call flow has saved."),
			f("opens", "Opens", "enum").E("button", "ring", "answer").D("button").L().H("Button: the agent opens it. Ring: by itself in a new window while it rings. Answer: when the agent answers."),
			f("direction", "Calls", "enum").E("both", "inbound", "outbound").D("both").L(), f("queues", "Only for these queues", "ints").To("queues").H("Empty: for every call."),
			f("position", "Order", "int").D(0), f("enabled", "On", "bool").D(true).L()},
		Before: func(h *hook) error {
			if v, ok := h.Vals["url"].(string); ok {
				return goodLink(v)
			}
			return nil
		}})
}

func linkHoles(l []string) string {
	out := make([]string, len(l))
	for i, x := range l {
		out[i] = "{{" + x + "}}"
	}
	return strings.Join(out, ", ")
}

// goodLink accepts only web addresses whose server is written out, so nothing a caller says can choose where it goes.
func goodLink(v string) error {
	v = strings.TrimSpace(v)
	u, err := url.Parse(linkHole.ReplaceAllString(v, "x"))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || len(v) > 2000 || strings.ContainsAny(v, " \n\t") && strings.ContainsAny(linkHole.ReplaceAllString(v, "x"), " \n\t") {
		return badField("url", "Enter a full web address, beginning with https://")
	}
	rest := v[strings.Index(v, "://")+3:]
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if strings.Contains(rest, "{{") {
		return badField("url", "Write the server out. Only the part behind it can be filled in.")
	}
	for _, m := range linkHole.FindAllStringSubmatch(v, -1) {
		if n := m[1]; !slices.Contains(linkWords, n) && !regexp.MustCompile(`^(own\.)?[A-Za-z0-9_.]{1,60}$`).MatchString(n) {
			return badField("url", "{{"+n+"}} cannot be filled in.")
		}
	}
	return nil
}

func fillLink(v string, vals map[string]string) string {
	return linkHole.ReplaceAllStringFunc(strings.TrimSpace(v), func(m string) string {
		return strings.ReplaceAll(url.QueryEscape(vals[linkHole.FindStringSubmatch(m)[1]]), "+", "%20")
	})
}

func (s *Server) callLinkRoutes() {
	s.handle("GET /api/calls/{id}/links", "agent.use|calls.view", s.callLinks)
	// What it would look like for a customer who exists, before agents get it.
	s.handle("POST /api/call-links/try", "settings.edit", func(r *http.Request, id *Ident) (any, error) {
		var in struct {
			URL string `json:"url"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if err := goodLink(in.URL); err != nil {
			return nil, err
		}
		vals := map[string]string{"phone": "+15550100", "digits": "15550100", "name": "Alex Example", "first_name": "Alex", "last_name": "Example", "email": "alex@example.com", "organization": "Example Ltd", "contact_id": "1", "call_id": "1", "queue": "Sales", "number": "+15550199", "direction": "inbound", "agent": id.Name, "agent_email": id.Email, "order": "1001"}
		empty := []string{}
		for _, m := range linkHole.FindAllStringSubmatch(in.URL, -1) {
			if _, ok := vals[m[1]]; !ok && !slices.Contains(empty, m[1]) {
				empty = append(empty, m[1])
			}
		}
		return M{"url": fillLink(in.URL, vals), "empty": empty}, nil
	})
}

func (s *Server) callLinks(r *http.Request, id *Ident) (any, error) {
	n, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	ctx, out := r.Context(), []M{}
	live, now := s.PBX.Desk(id.Company, id.User)["call"].(pbx.View) // rings at this person, or they talk
	now = now && live.ID == n
	err = s.tenant(r, id, func(tx pgx.Tx) error {
		var agent, contact *int64
		var dir, from, to, queue, name, mail, org, order string
		var qid *int64
		var vars, own map[string]any
		err := tx.QueryRow(ctx, `SELECT c.agent_id,c.contact_id,c.direction,c.from_number,c.to_number,c.queue_id,coalesce(q.name,''),coalesce(k.name,''),coalesce(k.email,''),coalesce(k.organization,''),coalesce(o.number,''),c.variables,coalesce(k.custom,'{}')
			FROM calls c LEFT JOIN queues q ON q.id=c.queue_id LEFT JOIN contacts k ON k.id=c.contact_id LEFT JOIN orders o ON o.id=c.order_id WHERE c.id=$1`, n).Scan(&agent, &contact, &dir, &from, &to, &qid, &queue, &name, &mail, &org, &order, &vars, &own)
		if err != nil {
			return err
		}
		if !id.Can("calls.view") && deref(agent) != id.User && !now {
			return forbidden()
		}
		if now { // the row in the table is behind while the call goes on
			dir = live.Dir
			if live.Queue > 0 {
				qid, queue = &live.Queue, live.QueueName
			}
		}
		rows, err := tx.Query(ctx, "SELECT id,name,url,opens FROM call_links WHERE enabled AND direction IN ('both',$1) AND (queues='{}' OR $2::bigint=ANY(queues)) ORDER BY position,id", dir, qid)
		if err != nil {
			return err
		}
		vals := map[string]string{}
		for k, v := range vars {
			vals[k] = plain(v)
		}
		if now {
			for _, m := range []map[string]string{live.Facts, live.Vars} {
				for k, v := range m {
					vals[k] = v
				}
			}
			name = first(name, live.Name)
		}
		for k, v := range own {
			vals["own."+k] = plain(v)
		}
		them, us := from, to
		if dir == "outbound" {
			them, us = to, from
		}
		if now {
			them = first(live.Phone, them)
		}
		f, l, _ := strings.Cut(name, " ")
		for k, v := range map[string]string{"phone": fullNumber(them), "digits": strings.TrimPrefix(them, "+"), "name": name, "first_name": f, "last_name": l, "email": mail, "organization": org, "contact_id": "", "call_id": itoa(n), "queue": queue, "number": fullNumber(us), "direction": dir, "agent": id.Name, "agent_email": id.Email, "order": order} {
			vals[k] = v
		}
		if contact != nil {
			vals["contact_id"] = itoa(*contact)
		}
		for rows.Next() {
			var i int64
			var name, u, opens string
			if err := rows.Scan(&i, &name, &u, &opens); err != nil {
				return err
			}
			out = append(out, M{"id": i, "name": name, "url": fillLink(u, vals), "opens": opens})
		}
		return rows.Err()
	})
	return M{"rows": out}, err
}

// fullNumber writes a full number the way other systems expect it. Short ones are extensions.
func fullNumber(n string) string {
	if d := digitsOnly.ReplaceAllString(n, ""); len(d) >= 8 && d == strings.TrimPrefix(n, "+") {
		return "+" + d
	}
	return n
}
